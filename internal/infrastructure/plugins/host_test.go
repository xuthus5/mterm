package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain"
	"mterm/internal/domain/plugin"
)

func hostCall(t *testing.T, f *pluginFixture, item plugin.Installation, ctx context.Context, method string, params any) (any, error) {
	t.Helper()
	raw := json.RawMessage(mustJSONString(params))
	if params == nil {
		raw = json.RawMessage(`{}`)
	}
	return f.manager.handleHostCall(ctx, item, method, raw)
}

func requireHostError(t *testing.T, err error, code int, contains string) {
	t.Helper()
	var hostErr *HostError
	if !errors.As(err, &hostErr) {
		t.Fatalf("error = %v, want *HostError", err)
	}
	if hostErr.Code != code {
		t.Fatalf("host error code = %d, want %d (%s)", hostErr.Code, code, hostErr.Message)
	}
	if contains != "" && !strings.Contains(hostErr.Message, contains) {
		t.Fatalf("host error message = %q, want substring %q", hostErr.Message, contains)
	}
}

func TestPluginDefaultDenyPermissions(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.deny", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionHostsRead, plugin.PermissionStorageSelf}
	})
	pkg := buildFakePlugin(t, f, manifest, nil)
	preview, _ := f.manager.Inspect(context.Background(), pkg.Output)
	installed, err := f.manager.Install(context.Background(), application.PluginInstallRequest{
		Path: pkg.Output, PublisherKey: preview.PublisherKey, Trust: plugin.TrustThirdParty, Source: "test",
		GrantedPermissions: []string{plugin.PermissionStorageSelf}, ConfirmedPublisher: true, ConfirmedPermissions: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(installed.GrantedPermissions) != 1 || installed.GrantedPermissions[0] != plugin.PermissionStorageSelf {
		t.Fatalf("granted = %v", installed.GrantedPermissions)
	}
	if _, err := hostCall(t, f, installed, context.Background(), hostMethodHostsList, nil); err == nil {
		t.Fatal("unconfirmed permission was granted")
	}
	// A plugin declaring no permissions gets no host capability.
	none := processManifest("com.example.none", "1.0.0")
	noneInstalled, _ := installFakePlugin(t, f, none, fakeBehavior{})
	if len(noneInstalled.GrantedPermissions) != 0 {
		t.Fatalf("permissionless plugin grants = %v", noneInstalled.GrantedPermissions)
	}
	_, err = hostCall(t, f, noneInstalled, context.Background(), hostMethodStorageGet, map[string]any{"namespace": "default", "key": "x"})
	requireHostError(t, err, hostErrPermission, "permission_denied")
}

func TestPluginHostRejectsTrailingJSON(t *testing.T) {
	f := newPluginFixture(t)
	item := plugin.Installation{
		ID: "com.example.trailing", ActiveVersion: "1.0.0", Permissions: []string{plugin.PermissionStorageSelf, plugin.PermissionSecretsSelf},
		GrantedPermissions: []string{plugin.PermissionStorageSelf, plugin.PermissionSecretsSelf},
	}
	for _, method := range []string{hostMethodStorageSet, hostMethodSecretsSet} {
		params := json.RawMessage(`{"namespace":"prefs","key":"x","value":"ok"}{"namespace":"other"}`)
		if method == hostMethodSecretsSet {
			params = json.RawMessage(`{"key":"x","value":"ok"}{"key":"other"}`)
		}
		if _, err := f.manager.handleHostCall(context.Background(), item, method, params); err == nil {
			t.Fatalf("%s accepted trailing JSON", method)
		}
	}
}

func TestPluginHostAPIPermissionChecks(t *testing.T) {
	f := newPluginFixture(t)
	permissions := []string{
		plugin.PermissionHostsRead, plugin.PermissionSessionContext, plugin.PermissionSSHExecute,
		plugin.PermissionSFTPRead, plugin.PermissionSFTPWrite, plugin.PermissionTunnelsManage,
		plugin.PermissionStorageSelf, plugin.PermissionSecretsSelf, plugin.PermissionNotifications,
		plugin.PermissionClipboardWrite, plugin.PermissionLinksOpen, plugin.PermissionExternalAction,
	}
	manifest := processManifest("com.example.hostapi", "1.0.0", func(m *plugin.Manifest) { m.Permissions = permissions })
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	denied := processManifest("com.example.noperms", "1.0.0")
	deniedInstalled, _ := installFakePlugin(t, f, denied, fakeBehavior{})
	_, err := hostCall(t, f, deniedInstalled, context.Background(), hostMethodHostsList, nil)
	requireHostError(t, err, hostErrPermission, "permission_denied")
	if len(f.host.invokes) != 0 {
		t.Fatal("denied host call still reached the core bridge")
	}
	if _, err := hostCall(t, f, installed, context.Background(), "host.credentials.read", map[string]any{"host_id": "h1"}); err == nil {
		t.Fatal("hard-denied credential API succeeded")
	} else {
		requireHostError(t, err, hostErrPermission, "permission_denied")
	}
	for _, method := range []string{"host.terminal.read", "host.settings.get", "host.updater.private-key", "host.db.query"} {
		_, err := hostCall(t, f, installed, context.Background(), method, nil)
		requireHostError(t, err, hostErrPermission, "permission_denied")
	}
	f.host.result = map[string]any{"hosts": []map[string]any{{"id": "h1", "name": "web", "addr": "10.0.0.1"}}}
	result, err := hostCall(t, f, installed, context.Background(), hostMethodHostsList, map[string]any{"query": "web"})
	if err != nil || result == nil || len(f.host.invokes) != 1 || f.host.invokes[0].Operation != "hosts.list" {
		t.Fatalf("hosts list = %#v, %v invokes=%+v", result, err, f.host.invokes)
	}
	caller := f.host.invokes[0].Caller
	if caller.PluginID != installed.ID || caller.PluginVersion != installed.ActiveVersion || caller.PackageDigest != installed.InstalledDigest || len(caller.GrantedPermissions) == 0 {
		t.Fatalf("host caller identity = %+v", caller)
	}
	for _, method := range []string{hostMethodSSHExecute, hostMethodSFTPRead, hostMethodSFTPWrite, hostMethodTunnelsList, hostMethodTunnelsStart, hostMethodTunnelsStop} {
		before := len(f.host.invokes)
		if _, err := hostCall(t, f, installed, context.Background(), method, map[string]any{"host_id": "h1"}); err != nil {
			t.Fatalf("%s failed: %v", method, err)
		}
		if len(f.host.invokes) != before+1 {
			t.Fatalf("%s did not reach core bridge", method)
		}
	}
}

func TestPluginSelfSecretsAndStateIsolation(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.isolation", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf, plugin.PermissionSecretsSelf}
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	ctx := context.Background()
	// State belongs only to this plugin and namespace.
	if _, err := hostCall(t, f, installed, ctx, hostMethodStorageSet, map[string]any{"namespace": "prefs", "key": "theme", "value": map[string]any{"dark": true}}); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.PutPluginState("com.example.other", "data/prefs/theme", []byte(`"other"`)); err != nil {
		t.Fatal(err)
	}
	got, err := hostCall(t, f, installed, ctx, hostMethodStorageGet, map[string]any{"namespace": "prefs", "key": "theme"})
	if err != nil || !strings.Contains(mustJSONString(got), `"dark":true`) {
		t.Fatalf("storage get = %#v, %v", got, err)
	}
	keys, err := hostCall(t, f, installed, ctx, hostMethodStorageList, map[string]any{"namespace": "prefs"})
	if err != nil || !strings.Contains(mustJSONString(keys), `"theme"`) || strings.Contains(mustJSONString(keys), "other") {
		t.Fatalf("storage list = %#v, %v", keys, err)
	}
	for _, params := range []map[string]any{
		{"namespace": "../escape", "key": "x"},
		{"namespace": "prefs", "key": "bad/key"},
		{"namespace": "prefs", "key": "big", "value": strings.Repeat("x", plugin.MaxConfigBytes+1)},
		{"namespace": "prefs", "key": "ctrl", "value": "bad\u0000value"},
	} {
		if _, err := hostCall(t, f, installed, ctx, hostMethodStorageSet, params); err == nil {
			t.Fatalf("invalid storage params accepted: %#v", params)
		}
	}
	if _, err := hostCall(t, f, installed, ctx, hostMethodStorageDelete, map[string]any{"namespace": "prefs", "key": "theme"}); err != nil {
		t.Fatal(err)
	}
	if _, err := hostCall(t, f, installed, ctx, hostMethodStorageGet, map[string]any{"namespace": "prefs", "key": "theme"}); err == nil {
		t.Fatal("deleted storage entry still readable")
	}
	// Secrets are confined to plugin#<id># and never touch host credentials.
	if err := f.repo.SetCredential("h1#password", "host-secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := hostCall(t, f, installed, ctx, hostMethodSecretsSet, map[string]any{"key": "token", "value": "plugin-token"}); err != nil {
		t.Fatal(err)
	}
	secret, err := hostCall(t, f, installed, ctx, hostMethodSecretsGet, map[string]any{"key": "token"})
	if err != nil || !strings.Contains(mustJSONString(secret), "plugin-token") {
		t.Fatalf("secret get = %#v, %v", secret, err)
	}
	if got, _ := f.repo.Credential("plugin#com.example.isolation#token"); got != "plugin-token" {
		t.Fatalf("stored secret account = %q", got)
	}
	for _, key := range []string{"../host#password", "h1#password", "plugin#other#token", ""} {
		if _, err := hostCall(t, f, installed, ctx, hostMethodSecretsGet, map[string]any{"key": key}); err == nil {
			t.Fatalf("cross-namespace secret key %q accepted", key)
		}
	}
	if _, err := hostCall(t, f, installed, ctx, hostMethodSecretsDelete, map[string]any{"key": "token"}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.Credential("h1#password"); err != nil || got != "host-secret" {
		t.Fatalf("host credential damaged: %q, %v", got, err)
	}
	f.mu.Lock()
	audits := append([]application.PluginAuditEvent(nil), f.audits...)
	f.mu.Unlock()
	for _, event := range audits {
		if strings.Contains(event.ArgumentsSummary, "plugin-token") {
			t.Fatalf("host audit leaked plugin secret: %+v", event)
		}
	}
}

func TestPluginHostReadAPIRedactionAndPrivacy(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.privacy", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionHostsRead, plugin.PermissionSessionContext}
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	f.manager.rememberSession(installed.ID, application.PluginSession{
		Key: "pane-1", TabKey: "tab-1", PaneKey: "pane-1", Title: "prod\x00terminal",
		HostID: "h1", HostName: "web\x1b[31m", Connected: true,
	})
	result, err := hostCall(t, f, installed, context.Background(), hostMethodSessionGet, map[string]any{"key": "pane-1"})
	if err != nil {
		t.Fatal(err)
	}
	raw := mustJSONString(result)
	if strings.Contains(raw, "terminalBuffer") || strings.Contains(raw, "password") || strings.Contains(raw, `\u0000`) || strings.Contains(raw, `\u001b`) {
		t.Fatalf("session response leaked unsafe data: %s", raw)
	}
	if !strings.Contains(raw, `"hostId":"h1"`) || !strings.Contains(raw, `"title":"prodterminal"`) {
		t.Fatalf("sanitized session = %s", raw)
	}
	// Another plugin cannot read this plugin's cached session snapshot.
	f.manager.rememberSession("com.example.other", application.PluginSession{Key: "pane-1", Title: "other"})
	other, err := hostCall(t, f, installed, context.Background(), hostMethodSessionGet, map[string]any{"key": "pane-1"})
	if err != nil || strings.Contains(mustJSONString(other), "other") {
		t.Fatalf("cross-plugin session leaked: %#v, %v", other, err)
	}
}

func TestPluginNotificationAndClipboardConsent(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.interactive", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionNotifications, plugin.PermissionClipboardWrite, plugin.PermissionLinksOpen}
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	background := context.Background()
	_, err := hostCall(t, f, installed, background, hostMethodNotify, map[string]any{"title": "hijack", "body": "background"})
	requireHostError(t, err, hostErrDenied, "permission_denied")
	_, err = hostCall(t, f, installed, background, hostMethodClipboardWrite, map[string]any{"text": "secret"})
	requireHostError(t, err, hostErrDenied, "permission_denied")
	interactive := WithHostInteractive(context.Background())
	if _, err := hostCall(t, f, installed, interactive, hostMethodNotify, map[string]any{"title": "hello", "body": "from plugin", "tone": "info"}); err != nil {
		t.Fatal(err)
	}
	if len(f.notified) != 1 || !strings.HasPrefix(f.notified[0], installed.ID+":") {
		t.Fatalf("attributed notification = %v", f.notified)
	}
	if _, err := hostCall(t, f, installed, interactive, hostMethodClipboardWrite, map[string]any{"text": "copied"}); err != nil {
		t.Fatal(err)
	}
	if len(f.clipboard) != 1 || f.clipboard[0] != installed.ID+":copied" {
		t.Fatalf("attributed clipboard = %v", f.clipboard)
	}
	f.mu.Lock()
	audits := append([]application.PluginAuditEvent(nil), f.audits...)
	f.mu.Unlock()
	for _, event := range audits {
		if event.Action == hostMethodClipboardWrite && strings.Contains(event.ArgumentsSummary, "copied") {
			t.Fatalf("clipboard audit leaked contents: %+v", event)
		}
	}
	if _, err := hostCall(t, f, installed, interactive, hostMethodLinksOpen, map[string]any{"url": "https://example.com/docs"}); err != nil {
		t.Fatal(err)
	}
	if len(f.urls) != 1 || f.urls[0] != "https://example.com/docs" {
		t.Fatalf("opened urls = %v", f.urls)
	}
	for _, url := range []string{"javascript:alert(1)", "file:///etc/passwd", "http://user:pass@example.com"} {
		if _, err := hostCall(t, f, installed, interactive, hostMethodLinksOpen, map[string]any{"url": url}); err == nil {
			t.Fatalf("unsafe link %q accepted", url)
		}
	}
}

func TestPluginActionsUseCorePolicyAndAudit(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.actions", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionSSHExecute, plugin.PermissionExternalAction}
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	ctx := context.Background()
	f.host.lease = pluginapi.ActionLease{ID: "lease-abc", ExpiresAt: time.Now().UTC().Add(time.Minute).Format(time.RFC3339)}
	leaseResult, err := hostCall(t, f, installed, ctx, hostMethodActionRequest, map[string]any{
		"action": "scale", "summary": "scale deployment", "parameters": map[string]any{"replicas": 2},
	})
	if err != nil || !strings.Contains(mustJSONString(leaseResult), "lease-abc") {
		t.Fatalf("action lease = %#v, %v", leaseResult, err)
	}
	if len(f.host.leases) != 1 || f.host.leases[0].Action != "scale" {
		t.Fatalf("approval request = %+v", f.host.leases)
	}
	if _, err := hostCall(t, f, installed, ctx, hostMethodActionComplete, map[string]any{"id": "lease-abc", "status": "success"}); err != nil {
		t.Fatalf("complete lease: %v", err)
	}
	_, err = hostCall(t, f, installed, ctx, hostMethodActionComplete, map[string]any{"id": "lease-abc", "status": "success"})
	requireHostError(t, err, hostErrDenied, "action_denied")
	f.host.actionErr = errors.New("user denied action")
	_, err = hostCall(t, f, installed, ctx, hostMethodActionRequest, map[string]any{"action": "delete", "summary": "delete pod"})
	requireHostError(t, err, hostErrDenied, "action_denied")
	f.host.actionErr = nil
	// Core actions are delegated to the bridge, which owns policy, approval,
	// and audit. A denial is returned as a structured host error.
	f.host.result = map[string]any{"stdout": "ok"}
	if _, err := hostCall(t, f, installed, ctx, hostMethodSSHExecute, map[string]any{"host_id": "h1", "command": "uptime"}); err != nil {
		t.Fatal(err)
	}
	last := f.host.invokes[len(f.host.invokes)-1]
	if last.Operation != "ssh.execute" || last.Caller.PluginID != installed.ID {
		t.Fatalf("delegated action = %+v", last)
	}
	f.host.invokeErr = errors.New("policy denied: password=supersecret")
	_, err = hostCall(t, f, installed, ctx, hostMethodSSHExecute, map[string]any{"host_id": "h1", "command": "rm -rf /", "password": "supersecret"})
	requireHostError(t, err, hostErrDenied, "operation_denied")
	if strings.Contains(mustJSONString(f.audits), "supersecret") || strings.Contains(mustJSONString(f.host.audits), "supersecret") {
		t.Fatal("audit leaked secret from host action error/params")
	}
	foundActionAudit := false
	for _, event := range f.audits {
		if event.PluginID == installed.ID && event.Action == hostMethodActionRequest && event.TargetHost == "" {
			foundActionAudit = true
			if event.PluginVersion == "" || event.PackageDigest == "" || event.Risk != "high" || event.PolicyResult == "" || event.Status == "" {
				t.Fatalf("incomplete action audit: %+v", event)
			}
		}
	}
	if !foundActionAudit {
		t.Fatal("action request audit missing")
	}
}

func TestPluginConfigSchemaFormValidation(t *testing.T) {
	f := newPluginFixture(t)
	schema := []byte(`{
      "type":"object","additionalProperties":false,"required":["path","refresh"],
      "properties":{
        "path":{"type":"string","title":"Path","minLength":1,"maxLength":512,"default":"/tmp/default"},
        "refresh":{"type":"integer","title":"Refresh","minimum":5,"maximum":120,"default":15}
      }
    }`)
	manifest := processManifest("com.example.config", "1.0.0", func(m *plugin.Manifest) {
		m.Config = &plugin.ConfigSpec{Schema: "config.schema.json"}
	})
	installed, _ := installFakePluginWithExtra(t, f, manifest, map[string][]byte{"config.schema.json": schema}, fakeBehavior{})
	ctx := context.Background()
	defaults, err := f.manager.Config(ctx, installed.ID)
	if err != nil || !strings.Contains(string(defaults), "/tmp/default") {
		t.Fatalf("default config = %s, %v", defaults, err)
	}
	for _, invalid := range []string{
		`{"path":"/tmp/k","refresh":3}`,
		`{"path":"/tmp/k","refresh":15,"extra":true}`,
		`{"path":"","refresh":15}`,
	} {
		if err := f.manager.SetConfig(ctx, installed.ID, json.RawMessage(invalid)); err == nil {
			t.Fatalf("invalid config accepted: %s", invalid)
		}
	}
	valid := json.RawMessage(`{"path":"/tmp/kubeconfig","refresh":30}`)
	if err := f.manager.SetConfig(ctx, installed.ID, valid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.PluginState(installed.ID, "config"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("host config leaked into plugin-owned namespace: %v", err)
	}
	if got, err := f.manager.Config(ctx, installed.ID); err != nil || !strings.Contains(string(got), "/tmp/kubeconfig") {
		t.Fatalf("stored config = %s, %v", got, err)
	}
	if err := f.manager.Enable(ctx, installed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(ctx, installed.ID, "main", application.PluginSession{}); err != nil {
		t.Fatal(err)
	}
	next := json.RawMessage(`{"path":"/tmp/kubeconfig2","refresh":60}`)
	if err := f.manager.SetConfig(ctx, installed.ID, next); err != nil {
		t.Fatalf("running plugin rejected config RPC: %v", err)
	}
	writeBehavior(t, f, installed.ID, fakeBehavior{ConfigReject: true})
	if err := f.manager.Restart(ctx, installed.ID); err != nil {
		t.Fatal(err)
	}
	rejected := json.RawMessage(`{"path":"/tmp/kubeconfig3","refresh":90}`)
	if err := f.manager.SetConfig(ctx, installed.ID, rejected); err == nil {
		t.Fatal("plugin RPC config rejection was ignored")
	}
	if got, err := f.manager.Config(ctx, installed.ID); err != nil || !strings.Contains(string(got), "/tmp/kubeconfig2") {
		t.Fatalf("config was not rolled back after RPC rejection: %s, %v", got, err)
	}
}

func TestPluginHostCallEndToEndInteractiveAndInvalidUI(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.endtoend", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionNotifications}
	})
	behavior := fakeBehavior{HostCall: hostMethodNotify, HostParams: json.RawMessage(`{"title":"from fake","body":"interactive"}`)}
	installFakePlugin(t, f, manifest, behavior)
	writeBehavior(t, f, manifest.ID, behavior)
	if err := f.manager.Enable(context.Background(), manifest.ID); err != nil {
		t.Fatal(err)
	}
	response, err := f.manager.Open(context.Background(), manifest.ID, "main", application.PluginSession{Key: "s1"})
	if err != nil {
		t.Fatalf("interactive host call failed: %v", err)
	}
	if raw := mustJSONString(response.View); !strings.Contains(raw, "ok") || !strings.Contains(raw, "true") {
		t.Fatalf("host call result was not returned to plugin: %s", mustJSONString(response.View))
	}
	if len(f.notified) != 1 || !strings.HasPrefix(f.notified[0], manifest.ID+":") {
		t.Fatalf("plugin notification = %v", f.notified)
	}
	badManifest := processManifest("com.example.badui", "1.0.0")
	installFakePlugin(t, f, badManifest, fakeBehavior{BadUI: true})
	writeBehavior(t, f, badManifest.ID, fakeBehavior{BadUI: true})
	if err := f.manager.Enable(context.Background(), badManifest.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), badManifest.ID, "main", application.PluginSession{}); err == nil {
		t.Fatal("invalid declarative UI component was accepted")
	}
}
