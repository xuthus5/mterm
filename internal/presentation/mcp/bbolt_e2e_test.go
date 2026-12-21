package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
	bboltstore "mterm/internal/infrastructure/store/bbolt"
	infratransfer "mterm/internal/infrastructure/transfer"
	"mterm/internal/localipc"
	mcpapp "mterm/internal/presentation/mcp"
)

type persistentMCPEnv struct {
	store    *bboltstore.Store
	keyring  *fakes.Keyring
	hostKeys *fakes.HostKeyStore
	ssh      *fakes.SSH
	exec     *fakes.RemoteExec
	sftp     *fakes.MemorySFTP
	services *application.Services
	runtime  *mcpapp.Server
	ipcPath  string
}

func newPersistentMCPEnv(t *testing.T, dbPath, ipcPath string, keyring *fakes.Keyring) *persistentMCPEnv {
	t.Helper()
	st, err := bboltstore.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	hostKeys := &fakes.HostKeyStore{Status: model.HostKeyMatch}
	ssh := &fakes.SSH{}
	ssh.DialClientFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
		if req.HostKey != nil {
			if err := req.HostKey.Verify(ctx, req.Host.Address(), model.HostKeyMaterial{
				Type: "ssh-ed25519", Fingerprint: "SHA256:e2e",
			}); err != nil {
				return nil, err
			}
		}
		return &fakes.SSHClient{}, nil
	}
	exec := &fakes.RemoteExec{}
	sftp := fakes.NewMemorySFTP()
	sftp.SeedDir("/srv/app")
	services := application.NewServices(application.ServicesDeps{
		Hosts: st, Groups: st, Identities: st, Settings: st, Sessions: st,
		History: st, Macros: st, Tunnels: st, Credentials: st, Imports: st,
		Audit: st, Keyring: keyring, KeyFiles: fakes.NewKeyFiles(), SSH: ssh, SFTP: sftp,
		Transfer: infratransfer.NewPortAdapter(), Tunnel: &fakes.TunnelPortFake{}, RemoteExec: exec,
		HostKeyStore: hostKeys, Shell: fakes.Shell{},
	})
	if services == nil || services.AI == nil {
		_ = st.Close()
		t.Fatal("persistent services did not initialize")
	}
	runtime := mcpapp.New(services.AI,
		mcpapp.WithVersion("e2e"),
		mcpapp.WithIPCConfigPath(ipcPath),
		mcpapp.WithLimits(1000, 1000, 32, 1<<20),
		mcpapp.WithSessionTimeout(10*time.Minute),
	)
	services.AI.SetMCPServerRuntime(runtime)
	services.AI.SetIPCConfigPath(ipcPath)
	env := &persistentMCPEnv{
		store: st, keyring: keyring, hostKeys: hostKeys, ssh: ssh, exec: exec,
		sftp: sftp, services: services, runtime: runtime, ipcPath: ipcPath,
	}
	t.Cleanup(func() {
		services.AI.Close()
		_ = st.Close()
	})
	return env
}

func connectPersistentClient(t *testing.T, endpoint, token string) *sdk.ClientSession {
	t.Helper()
	headers := map[string]string{}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "mterm-e2e-client", Version: "1.0.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	httpClient := &http.Client{
		Transport: staticHeaderTransport{base: &http.Transport{Proxy: nil}, headers: headers},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint:             endpoint,
		HTTPClient:           httpClient,
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestMCPBboltEndToEndPersistenceAndSecurity(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mterm.db")
	ipcPath := filepath.Join(dir, localipc.DefaultFileName)
	port := freeTCPPort(t)
	keyring := fakes.NewKeyring()
	keyring.AvailableFlag = false

	env := newPersistentMCPEnv(t, dbPath, ipcPath, keyring)
	cfg := model.DefaultSettings()
	cfg.AI = model.DefaultAISettings()
	cfg.AI.Enabled = true
	cfg.AI.Port = port
	cfg.AI.AuthMode = model.AIAuthBearer
	cfg.AI.PolicyMode = model.AIPolicyYOLO
	cfg.AI.AuditEnabled = true
	if err := env.services.Settings.Save(cfg); err != nil {
		t.Fatalf("enable MCP service: %v", err)
	}
	status := env.services.AI.Status()
	if !status.Running || status.Endpoint != fmt.Sprintf("http://127.0.0.1:%d/mcp", port) {
		t.Fatalf("initial MCP status = %+v", status)
	}
	if !status.TokenConfigured || status.TokenStorage != application.MCPTokenStorageCredentials {
		t.Fatalf("token status = %+v", status)
	}
	token, err := env.services.AI.EnsureToken()
	if err != nil {
		t.Fatal(err)
	}
	storedToken, err := env.store.Credential("mcp#server_token")
	if err != nil || storedToken != token {
		t.Fatalf("bbolt token = %q, %v", storedToken, err)
	}
	if got, ok := keyring.Values["mterm/mcp#server_token"]; ok && got != "" {
		t.Fatalf("MCP token was written to the OS keyring: %q", got)
	}
	storedSettings, err := env.store.Settings()
	if err != nil {
		t.Fatal(err)
	}
	settingsJSON, _ := json.Marshal(storedSettings.AI)
	if strings.Contains(string(settingsJSON), token) {
		t.Fatalf("settings/ai JSON leaked token: %s", settingsJSON)
	}
	if _, err := localipc.ReadFile(ipcPath); err != nil {
		t.Fatalf("IPC descriptor was not written: %v", err)
	}

	if _, err := env.services.Hosts.Save(model.Host{
		ID: "h1", Name: "e2e-host", Addr: "127.0.0.1", Port: 2222, User: "ops", Auth: model.AuthPassword,
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.services.Credentials.Set("h1#password", "e2e-password"); err != nil {
		t.Fatal(err)
	}
	env.exec.ExecFunc = func(context.Context, application.SSHTransport, application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		stdout := strings.Repeat("O", 100<<10)
		stderr := strings.Repeat("E", 100<<10)
		return application.RemoteExecOutput{
			ExitCode: 0, Stdout: []byte(stdout), Stderr: []byte(stderr),
			StdoutBytes: int64(len(stdout)), StderrBytes: int64(len(stderr)), Encoding: "utf-8",
		}, nil
	}

	session := connectPersistentClient(t, status.Endpoint, token)
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name: ai.ToolListHosts, Arguments: map[string]any{"limit": 1},
	})
	if err != nil {
		t.Fatalf("bearer list_hosts: %v", err)
	}
	decoded, _ := decodeResult(t, res)
	if !decoded.OK {
		t.Fatalf("bearer list_hosts result = %+v", decoded)
	}
	run, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      ai.ToolRunRemoteCommand,
		Arguments: map[string]any{"host_id": "h1", "command": "cat big", "timeout_secs": 10},
	})
	if err != nil {
		t.Fatalf("YOLO run_remote_command: %v", err)
	}
	runResult, runData := decodeResult(t, run)
	if !runResult.OK || !runResult.Meta.Truncated || !runResult.Meta.StdoutTruncated || !runResult.Meta.StderrTruncated {
		t.Fatalf("truncated command result = %+v", runResult)
	}
	if stdout, _ := runData["stdout"].(string); len(stdout) > 64<<10 {
		t.Fatalf("unbounded stdout = %d bytes", len(stdout))
	}

	before := len(env.exec.Calls)
	env.services.AI.Ops().InvalidateHosts([]string{"h1"})
	env.hostKeys.Status = model.HostKeyChanged
	hostKeyRes, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      ai.ToolRunRemoteCommand,
		Arguments: map[string]any{"host_id": "h1", "command": "echo blocked"},
	})
	if err != nil {
		t.Fatalf("host key changed protocol call: %v", err)
	}
	hostKeyDecoded, _ := decodeResult(t, hostKeyRes)
	if hostKeyDecoded.OK || hostKeyDecoded.Error == nil || hostKeyDecoded.Error.Code != ai.ErrCodeHostKeyChanged {
		t.Fatalf("host key changed result = %+v", hostKeyDecoded)
	}
	if len(env.exec.Calls) != before {
		t.Fatal("YOLO executed command after host key change")
	}
	env.hostKeys.Status = model.HostKeyMatch

	records, err := env.store.AuditRecords(200)
	if err != nil || len(records) == 0 {
		t.Fatalf("persisted audit records = %d, %v", len(records), err)
	}
	foundBearer := false
	for _, record := range records {
		if record.Tool == ai.ToolListHosts && record.AuthMode == model.AIAuthBearer &&
			strings.HasPrefix(record.Client, "bearer:") && record.Status == model.AuditStatusSuccess {
			foundBearer = true
		}
	}
	if !foundBearer {
		t.Fatalf("bearer audit record missing: %+v", records)
	}

	if err := session.Close(); err != nil {
		t.Fatalf("close first session: %v", err)
	}
	env.services.AI.Close()
	if err := env.store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ipcPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("IPC descriptor survived close: %v", err)
	}

	keyring2 := fakes.NewKeyring()
	keyring2.AvailableFlag = false
	env2 := newPersistentMCPEnv(t, dbPath, ipcPath, keyring2)
	if err := env2.services.AI.AutoStart(context.Background()); err != nil {
		t.Fatalf("AutoStart after restart: %v", err)
	}
	status2 := env2.services.AI.Status()
	if !status2.Running || status2.Endpoint != status.Endpoint || status2.PolicyMode != model.AIPolicyYOLO {
		t.Fatalf("restarted MCP status = %+v", status2)
	}
	restartedToken, err := env2.services.AI.EnsureToken()
	if err != nil || restartedToken != token {
		t.Fatalf("restarted token = %q, %v; want persisted token", restartedToken, err)
	}
	restartedConfig := env2.services.AI.CurrentConfig()
	if restartedConfig.Enabled != true || restartedConfig.Port != port || restartedConfig.AuthMode != model.AIAuthBearer ||
		restartedConfig.PolicyMode != model.AIPolicyYOLO {
		t.Fatalf("restarted AI config = %+v", restartedConfig)
	}
	records2, err := env2.store.AuditRecords(200)
	if err != nil || len(records2) < len(records) {
		t.Fatalf("audit records after restart = %d, %v; before=%d", len(records2), err, len(records))
	}

	// Auth mode changes are hot-applied without rebuilding the listener and
	// anonymous requests are audited as anonymous.
	cfg2 := model.DefaultSettings()
	cfg2.AI = env2.services.AI.CurrentConfig()
	cfg2.AI.AuthMode = model.AIAuthAnonymous
	if err := env2.services.Settings.Save(cfg2); err != nil {
		t.Fatal(err)
	}
	if got := env2.services.AI.Status().Endpoint; got != status.Endpoint {
		t.Fatalf("auth mode change rebuilt listener: endpoint %q -> %q", status.Endpoint, got)
	}
	anonSession := connectPersistentClient(t, status.Endpoint, "")
	anonRes, err := anonSession.CallTool(context.Background(), &sdk.CallToolParams{
		Name: ai.ToolListHosts, Arguments: map[string]any{"limit": 1},
	})
	if err != nil {
		t.Fatalf("anonymous list_hosts: %v", err)
	}
	if anonDecoded, _ := decodeResult(t, anonRes); !anonDecoded.OK {
		t.Fatalf("anonymous list_hosts result = %+v", anonDecoded)
	}
	waitForAuditRecords(t, env2.store, func(record model.AIAuditRecord) bool {
		return record.Tool == ai.ToolListHosts && record.AuthMode == model.AIAuthAnonymous && record.Client == "anonymous"
	})
	_ = anonSession.Close()

	// Return to bearer + approval mode and verify allow/deny behavior plus
	// persisted audit rows through the real bbolt-backed services.
	cfg3 := model.DefaultSettings()
	cfg3.AI = env2.services.AI.CurrentConfig()
	cfg3.AI.AuthMode = model.AIAuthBearer
	cfg3.AI.PolicyMode = model.AIPolicyApproval
	if err := env2.services.Settings.Save(cfg3); err != nil {
		t.Fatal(err)
	}
	env2.services.AI.SetUIAvailable(true)
	env2.exec.ExecFunc = func(context.Context, application.SSHTransport, application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		return application.RemoteExecOutput{Stdout: []byte("ok"), StdoutBytes: 2, Encoding: "utf-8"}, nil
	}
	approvalSession := connectPersistentClient(t, status.Endpoint, token)
	type approvalCall struct {
		result *sdk.CallToolResult
		err    error
	}
	runApproval := func(command string) <-chan approvalCall {
		done := make(chan approvalCall, 1)
		go func() {
			result, err := approvalSession.CallTool(context.Background(), &sdk.CallToolParams{
				Name:      ai.ToolRunRemoteCommand,
				Arguments: map[string]any{"host_id": "h1", "command": command},
			})
			done <- approvalCall{result: result, err: err}
		}()
		return done
	}
	allowDone := runApproval("echo allowed")
	allowPending := waitPersistentPending(t, env2.services.AI)
	if !env2.services.AI.Approval().Resolve(allowPending[0].ID, ai.ApprovalAllowOnce) {
		t.Fatal("resolve allow failed")
	}
	allowCall := <-allowDone
	if allowCall.err != nil {
		t.Fatalf("approved call error: %v", allowCall.err)
	}
	if allowDecoded, _ := decodeResult(t, allowCall.result); !allowDecoded.OK || allowDecoded.Meta.Approval != ai.ApprovalApprovedOnce {
		t.Fatalf("approved call result = %+v", allowDecoded)
	}
	denyDone := runApproval("echo denied")
	denyPending := waitPersistentPending(t, env2.services.AI)
	if !env2.services.AI.Approval().Resolve(denyPending[0].ID, ai.ApprovalDeny) {
		t.Fatal("resolve deny failed")
	}
	denyCall := <-denyDone
	if denyCall.err != nil {
		t.Fatalf("denied call protocol error: %v", denyCall.err)
	}
	if denyDecoded, _ := decodeResult(t, denyCall.result); denyDecoded.OK || denyDecoded.Error == nil ||
		denyDecoded.Error.Code != ai.ErrCodeApprovalDenied {
		t.Fatalf("denied call result = %+v", denyDecoded)
	}
	if records, err := env2.store.AuditRecords(200); err != nil || !hasAuditCode(records, ai.ErrCodeApprovalDenied) {
		t.Fatalf("approval denial audit missing: %+v, %v", records, err)
	}
	_ = approvalSession.Close()
}

func waitPersistentPending(t *testing.T, service *application.AIService) []application.PendingApproval {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		pending := service.Approval().Pending()
		if len(pending) > 0 {
			return pending
		}
		if time.Now().After(deadline) {
			t.Fatal("approval request was not queued")
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForAuditRecords(t *testing.T, store *bboltstore.Store, match func(model.AIAuditRecord) bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		records, err := store.AuditRecords(200)
		if err == nil {
			for _, record := range records {
				if match(record) {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("audit record not found before timeout: %+v, %v", records, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func hasAuditCode(records []model.AIAuditRecord, code ai.ErrorCode) bool {
	for _, record := range records {
		if record.ErrorCode == string(code) {
			return true
		}
	}
	return false
}
