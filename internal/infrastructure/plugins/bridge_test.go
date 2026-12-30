package plugins

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
	"mterm/internal/domain/plugin"
	infratransfer "mterm/internal/infrastructure/transfer"
)

func newBridgeFixture(t *testing.T) (*application.Services, *HostBridge) {
	t.Helper()
	store := fakes.NewStore()
	ssh := &fakes.SSH{}
	ssh.DialClientFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
		return &fakes.SSHClient{}, nil
	}
	exec := &fakes.RemoteExec{}
	exec.ExecFunc = func(ctx context.Context, transport application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		return application.RemoteExecOutput{Stdout: []byte("ok"), StdoutBytes: 2, Encoding: "utf-8"}, nil
	}
	services := application.NewServices(application.ServicesDeps{
		Hosts: store, Groups: store, Identities: store, Settings: store, Sessions: store,
		History: store, Macros: store, Tunnels: store, Credentials: store, Imports: store,
		Audit: store, Keyring: fakes.NewKeyring(), KeyFiles: fakes.NewKeyFiles(), SSH: ssh,
		Terminal: &fakes.TerminalPort{}, SFTP: fakes.NewMemorySFTP(), Transfer: infratransfer.NewPortAdapter(),
		Tunnel: &fakes.TunnelPortFake{}, RemoteExec: exec, AssistantModel: fakes.NewAssistantModel(),
		HostKeyStore: &fakes.HostKeyStore{Status: model.HostKeyMatch}, Shell: fakes.Shell{},
	})
	if services == nil || services.AI == nil {
		t.Fatal("failed to build application services")
	}
	services.AI.SetUIAvailable(true)
	t.Cleanup(func() {
		services.AI.Close()
		services.History.Close()
	})
	return services, NewHostBridge(services.AI, services.SessionRead, services.TerminalInsert)
}

func bridgeCaller(id string, permissions ...string) application.PluginHostCaller {
	return application.PluginHostCaller{
		PluginID: id, PluginVersion: "1.2.3", PackageDigest: strings.Repeat("a", 64),
		Trust: plugin.TrustThirdParty, GrantedPermissions: permissions,
	}
}

func TestPluginHostBridgeUsesCorePolicyAndAudit(t *testing.T) {
	services, bridge := newBridgeFixture(t)
	if _, err := services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy", Auth: model.AuthPassword}); err != nil {
		t.Fatal(err)
	}
	if err := services.Credentials.Set("h1#password", "bridge-test-password"); err != nil {
		t.Fatal(err)
	}
	caller := bridgeCaller("com.example.bridge", plugin.PermissionHostsRead, plugin.PermissionSSHExecute, plugin.PermissionExternalAction)
	result, err := bridge.Invoke(context.Background(), caller, "hosts.list", json.RawMessage(`{"limit":10}`))
	if err != nil {
		t.Fatalf("hosts.list failed: %v", err)
	}
	if _, ok := result.(map[string]any); !ok {
		t.Fatalf("hosts.list result type = %T", result)
	}
	// Missing permission is rejected by the bridge even if the caller reaches
	// it directly.
	_, err = bridge.Invoke(context.Background(), bridgeCaller("com.example.bridge"), "ssh.execute", json.RawMessage(`{"host_id":"h1","command":"uptime"}`))
	requireHostError(t, err, hostErrPermission, "permission_denied")

	// Remote command goes through core approval; the plugin cannot bypass it.
	execDone := make(chan error, 1)
	go func() {
		_, execErr := bridge.Invoke(context.Background(), caller, "ssh.execute", json.RawMessage(`{"host_id":"h1","command":"uptime"}`))
		execDone <- execErr
	}()
	var pending []application.PendingApproval
	waitFor(t, 2*time.Second, func() bool {
		pending = services.AI.Approval().Pending()
		return len(pending) == 1
	}, "core approval was not requested for plugin ssh action")
	if pending[0].Risk != ai.RiskL2 || pending[0].Client != "plugin:com.example.bridge" {
		t.Fatalf("pending plugin approval = %+v", pending[0])
	}
	if !services.AI.Approval().Resolve(pending[0].ID, ai.ApprovalAllowOnce) {
		t.Fatal("failed to approve plugin action")
	}
	select {
	case err := <-execDone:
		if err != nil {
			t.Fatalf("approved remote command failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("approved remote command did not complete")
	}

	// External action request always requires host approval and issues a lease.
	actionDone := make(chan error, 1)
	var lease pluginapi.ActionLease
	go func() {
		var actionErr error
		lease, actionErr = bridge.RequestAction(context.Background(), caller, pluginapi.ActionRequest{
			Action: "scale", Summary: "scale deployment", Parameters: json.RawMessage(`{"replicas":3}`),
		})
		actionDone <- actionErr
	}()
	waitFor(t, 2*time.Second, func() bool {
		pending = services.AI.Approval().Pending()
		return len(pending) == 1
	}, "external action did not request approval")
	if !services.AI.Approval().Resolve(pending[0].ID, ai.ApprovalAllowOnce) {
		t.Fatal("failed to approve external action")
	}
	if err := <-actionDone; err != nil || lease.ID == "" || lease.ExpiresAt == "" {
		t.Fatalf("action lease = %+v, %v", lease, err)
	}
	audits, err := services.AI.Audit().Recent(50)
	if err != nil {
		t.Fatal(err)
	}
	foundExec, foundAction := false, false
	for _, record := range audits {
		if record.PluginID != caller.PluginID || record.PluginVersion != caller.PluginVersion || record.PackageDigest != caller.PackageDigest {
			continue
		}
		if record.Tool == ai.ToolRunRemoteCommand && record.Status == model.AuditStatusSuccess && record.Risk == string(ai.RiskL2) && record.ApprovalMode == ai.ApprovalApprovedOnce {
			foundExec = true
		}
		if strings.HasPrefix(record.Tool, "plugin.external_action.") && record.Status == model.AuditStatusSuccess && record.Risk == string(ai.RiskL3) {
			foundAction = true
		}
		if len(record.GrantedPermissions) == 0 {
			t.Fatalf("audit row missing granted permissions: %+v", record)
		}
	}
	if !foundExec || !foundAction {
		t.Fatalf("plugin action audits missing: exec=%t action=%t records=%+v", foundExec, foundAction, audits)
	}

	// Read-only policy fails closed before any approval prompt.
	settings, _ := services.Settings.Get()
	settings.AI.PolicyMode = model.AIPolicyReadOnly
	if err := services.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	_, err = bridge.RequestAction(context.Background(), caller, pluginapi.ActionRequest{Action: "delete", Summary: "delete pod"})
	requireHostError(t, err, hostErrDenied, "policy_denied")
	if len(services.AI.Approval().Pending()) != 0 {
		t.Fatal("read-only policy still queued an approval")
	}
}

func TestPluginAuditRedactionAndEventPersistence(t *testing.T) {
	services, bridge := newBridgeFixture(t)
	bridge.Audit(context.Background(), application.PluginAuditEvent{
		PluginID: "com.example.audit", PluginVersion: "1.0.0", PackageDigest: "digest",
		PublisherFingerprint: "sha256:audit-fp", Source: "offline",
		Operation: "host_api", Action: "host.ssh.execute", Risk: "high", Status: "error",
		ArgumentsSummary: "password=super-secret token=abc", Error: "failed password=super-secret", ErrorCode: "host_error",
		GrantedPermissions: []string{plugin.PermissionSSHExecute},
	})
	records, err := services.AI.Audit().Recent(10)
	if err != nil || len(records) != 1 {
		t.Fatalf("audit records = %+v, %v", records, err)
	}
	raw, _ := json.Marshal(records[0])
	if strings.Contains(string(raw), "super-secret") || !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("plugin audit was not redacted: %s", raw)
	}
	if records[0].PluginID != "com.example.audit" || records[0].PackageDigest != "digest" || records[0].Status != model.AuditStatusError {
		t.Fatalf("plugin audit provenance = %+v", records[0])
	}
	if records[0].PluginPublisherFingerprint != "sha256:audit-fp" || records[0].PluginSource != "offline" {
		t.Fatalf("plugin audit source provenance lost: %+v", records[0])
	}
}
