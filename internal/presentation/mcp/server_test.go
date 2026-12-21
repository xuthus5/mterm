package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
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
	infratransfer "mterm/internal/infrastructure/transfer"
	"mterm/internal/localipc"
	mcpapp "mterm/internal/presentation/mcp"
)

type mcpTestEnv struct {
	t          *testing.T
	store      *fakes.Store
	ssh        *fakes.SSH
	exec       *fakes.RemoteExec
	sftp       *fakes.MemorySFTP
	tunnelPort *fakes.TunnelPortFake
	keyring    *fakes.Keyring
	hostKeys   *fakes.HostKeyStore
	services   *application.Services
	server     *mcpapp.Server
	endpoint   string
	token      string
	ipcPath    string
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func newMCPTestEnv(t *testing.T, configure func(*model.AISettings), extra ...mcpapp.Option) *mcpTestEnv {
	t.Helper()
	store := fakes.NewStore()
	keyring := fakes.NewKeyring()
	hostKeys := &fakes.HostKeyStore{Status: model.HostKeyMatch}
	ssh := &fakes.SSH{}
	client := &fakes.SSHClient{}
	ssh.DialClientFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
		if req.HostKey != nil {
			if err := req.HostKey.Verify(ctx, req.Host.Address(), model.HostKeyMaterial{
				Type: "ssh-ed25519", Fingerprint: "SHA256:test",
			}); err != nil {
				return nil, err
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
			return client, nil
		}
	}
	exec := &fakes.RemoteExec{}
	exec.ExecFunc = func(ctx context.Context, transport application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		return application.RemoteExecOutput{
			Stdout: []byte("out:" + req.Command), Stderr: []byte("err:" + req.Command),
			StdoutBytes: int64(len(req.Command) + 4), StderrBytes: int64(len(req.Command) + 4),
			Encoding: "utf-8", Duration: time.Millisecond,
		}, nil
	}
	sftp := fakes.NewMemorySFTP()
	sftp.SeedFile("/etc/hosts", []byte("127.0.0.1 localhost\n"), 0o644)
	sftp.SeedDir("/srv/app")
	sftp.SeedFile("/srv/app/readme.txt", []byte("hello world"), 0o644)
	tunnelPort := &fakes.TunnelPortFake{}
	ipcPath := filepath.Join(t.TempDir(), localipc.DefaultFileName)
	services := application.NewServices(application.ServicesDeps{
		Hosts: store, Groups: store, Identities: store, Settings: store, Sessions: store,
		History: store, Macros: store, Tunnels: store, Credentials: store, Imports: store,
		Audit: store, Keyring: keyring, KeyFiles: fakes.NewKeyFiles(), SSH: ssh, SFTP: sftp,
		Transfer: infratransfer.NewPortAdapter(), Tunnel: tunnelPort, RemoteExec: exec,
		HostKeyStore: hostKeys, Shell: fakes.Shell{},
	})
	if services == nil || services.AI == nil {
		t.Fatal("services did not initialize")
	}
	options := []mcpapp.Option{
		mcpapp.WithVersion("test"),
		mcpapp.WithIPCConfigPath(ipcPath),
		mcpapp.WithLimits(1000, 1000, 32, 1<<20),
		mcpapp.WithSessionTimeout(10 * time.Minute),
	}
	options = append(options, extra...)
	runtime := mcpapp.New(services.AI, options...)
	services.AI.SetMCPServerRuntime(runtime)
	services.AI.SetIPCConfigPath(ipcPath)

	cfg := model.DefaultSettings()
	cfg.AI.Enabled = true
	cfg.AI.Port = freeTCPPort(t)
	cfg.AI.AuthMode = model.AIAuthBearer
	cfg.AI.PolicyMode = model.AIPolicyApproval
	if configure != nil {
		configure(&cfg.AI)
	}
	if err := services.Settings.Save(cfg); err != nil {
		t.Fatalf("save AI settings: %v", err)
	}
	status := services.AI.Status()
	if !status.Running {
		t.Fatalf("MCP server did not start: %+v", status)
	}
	token, err := services.AI.TokenForClipboard()
	if err != nil {
		t.Fatal(err)
	}
	env := &mcpTestEnv{
		t: t, store: store, ssh: ssh, exec: exec, sftp: sftp, tunnelPort: tunnelPort,
		keyring: keyring, hostKeys: hostKeys, services: services, server: runtime,
		endpoint: status.Endpoint, token: token, ipcPath: ipcPath,
	}
	t.Cleanup(func() {
		services.AI.Close()
	})
	return env
}

func (e *mcpTestEnv) seedHostAndTunnel() (model.Host, model.TunnelProfile) {
	e.t.Helper()
	host, err := e.services.Hosts.Save(model.Host{
		ID: "h1", Name: "prod-web", Addr: "127.0.0.1", Port: 2222, User: "deploy",
		Auth: model.AuthPassword, KeyPath: "/home/deploy/.ssh/id_ed25519",
		Tags: []string{"prod", "web"}, Project: "checkout",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.services.Credentials.Set("h1#password", "super-secret-password"); err != nil {
		e.t.Fatal(err)
	}
	profile, err := e.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "web-local", HostID: host.ID, Protocol: "local",
		ListenHost: "127.0.0.1", ListenPort: freeTCPPort(e.t),
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return host, profile
}

type staticHeaderTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t staticHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	for key, value := range t.headers {
		clone.Header.Set(key, value)
	}
	if t.base == nil {
		return (&http.Transport{Proxy: nil}).RoundTrip(clone)
	}
	return t.base.RoundTrip(clone)
}

func (e *mcpTestEnv) httpClient(headers map[string]string) *http.Client {
	return &http.Client{
		Transport: staticHeaderTransport{base: &http.Transport{Proxy: nil}, headers: headers},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (e *mcpTestEnv) connect(token string) *sdk.ClientSession {
	e.t.Helper()
	headers := map[string]string{}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "mterm-test-client", Version: "1.0.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint: e.endpoint, HTTPClient: e.httpClient(headers),
		DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		e.t.Fatalf("connect MCP client: %v", err)
	}
	e.t.Cleanup(func() {
		_ = session.Close()
	})
	return session
}

func decodeResult(t *testing.T, res *sdk.CallToolResult) (ai.ToolResult, map[string]any) {
	t.Helper()
	if res == nil {
		t.Fatal("nil tool result")
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var result ai.ToolResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode tool result %s: %v", raw, err)
	}
	data := map[string]any{}
	if result.Data != nil {
		dataRaw, _ := json.Marshal(result.Data)
		_ = json.Unmarshal(dataRaw, &data)
	}
	return result, data
}

func rawHTTP(t *testing.T, method, url string, body []byte, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	for key, value := range headers {
		if strings.EqualFold(key, "Host") {
			req.Host = value
			continue
		}
		req.Header.Set(key, value)
	}
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func waitInitialized(t *testing.T, server *mcpapp.Server) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for server.InitializedCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("notifications/initialized handler was not invoked")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestEmbeddedMCPServerLifecycle(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	env.seedHostAndTunnel()
	if status := env.server.Status(); !status.Running || status.Endpoint != env.endpoint || !status.IPCReady {
		t.Fatalf("server status = %+v", status)
	}
	if _, err := localipc.ReadFile(env.ipcPath); err != nil {
		t.Fatalf("IPC descriptor not written securely: %v", err)
	}
	session := env.connect(env.token)
	init := session.InitializeResult()
	if init == nil || init.ServerInfo == nil || init.ServerInfo.Name != "mterm" {
		t.Fatalf("initialize result = %+v", init)
	}
	if init.ProtocolVersion != "2025-11-25" {
		t.Fatalf("negotiated protocol = %q, want 2025-11-25", init.ProtocolVersion)
	}
	if init.Instructions == "" {
		t.Fatal("server instructions are empty")
	}
	if init.Capabilities == nil || init.Capabilities.Tools == nil || init.Capabilities.Resources == nil {
		t.Fatalf("server capabilities = %+v", init.Capabilities)
	}
	waitInitialized(t, env.server)
	if err := session.Ping(context.Background(), nil); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if env.server.TrackedSessionCount() == 0 {
		t.Fatal("MCP session ID was not tracked")
	}

	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := map[string]bool{}
	for _, tool := range tools.Tools {
		names[tool.Name] = true
		if tool.InputSchema == nil || tool.Annotations == nil {
			t.Fatalf("tool %s missing schema or annotations", tool.Name)
		}
	}
	for _, required := range []string{"list_hosts", "get_host", "run_remote_command", "write_remote_text", "delete_remote_path", "save_host", "delete_host", "save_group", "delete_group"} {
		if !names[required] {
			t.Fatalf("required tool %s missing", required)
		}
	}

	// Turning the service off must stop the listener and keep status stopped.
	cfg := model.DefaultSettings()
	cfg.AI = env.services.AI.CurrentConfig()
	cfg.AI.Enabled = false
	if err := env.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	status := env.services.AI.Status()
	if status.Running || status.State != "stopped" {
		t.Fatalf("status after disable = %+v", status)
	}
	if _, err := os.Stat(env.ipcPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("IPC descriptor survived stop: %v", err)
	}
	if env.server.TrackedSessionCount() != 0 {
		t.Fatalf("tracked sessions after stop = %d", env.server.TrackedSessionCount())
	}
}

func TestMCPBearerAuthentication(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	env.seedHostAndTunnel()
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`)
	resp, data := rawHTTP(t, http.MethodPost, env.endpoint, body, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d body=%s", resp.StatusCode, data)
	}
	waitForAudit(t, env, func(record model.AIAuditRecord) bool {
		return record.Tool == "http_request" && record.AuthMode == model.AIAuthBearer &&
			record.ErrorCode == string(ai.ErrCodeAuthRequired)
	})
	if strings.Contains(string(data), env.token) {
		t.Fatal("401 response leaked token")
	}
	resp, _ = rawHTTP(t, http.MethodPost, env.endpoint, body, map[string]string{"Authorization": "Bearer wrong"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", resp.StatusCode)
	}
	resp, data = rawHTTP(t, http.MethodPost, env.endpoint, body, map[string]string{"Authorization": "Bearer " + env.token})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid token status = %d body=%s", resp.StatusCode, data)
	}
	if sessionID := resp.Header.Get("Mcp-Session-Id"); sessionID == "" {
		t.Fatal("initialize response missing Mcp-Session-Id")
	}
	session := env.connect(env.token)
	if _, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "list_hosts", Arguments: map[string]any{}}); err != nil {
		t.Fatalf("authorized call failed: %v", err)
	}

	// Rotation invalidates the old token immediately.
	if err := env.services.AI.RotateToken(); err != nil {
		t.Fatal(err)
	}
	resp, _ = rawHTTP(t, http.MethodPost, env.endpoint, body, map[string]string{"Authorization": "Bearer " + env.token})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old token after rotation status = %d, want 401", resp.StatusCode)
	}
	newToken, err := env.services.AI.TokenForClipboard()
	if err != nil {
		t.Fatal(err)
	}
	resp, _ = rawHTTP(t, http.MethodPost, env.endpoint, body, map[string]string{"Authorization": "Bearer " + newToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotated token status = %d", resp.StatusCode)
	}
}

func TestMCPAnonymousAuthentication(t *testing.T) {
	env := newMCPTestEnv(t, func(cfg *model.AISettings) {
		cfg.AuthMode = model.AIAuthAnonymous
	})
	env.seedHostAndTunnel()
	session := env.connect("")
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "list_hosts", Arguments: map[string]any{"limit": 1}})
	if err != nil {
		t.Fatalf("anonymous call failed: %v", err)
	}
	result, data := decodeResult(t, res)
	if !result.OK || res.IsError {
		t.Fatalf("anonymous list_hosts result = %+v", result)
	}
	hosts, _ := data["hosts"].([]any)
	if len(hosts) != 1 {
		t.Fatalf("hosts data = %#v", data)
	}
	records, err := env.services.AI.AuditRecords(20)
	if err != nil {
		t.Fatal(err)
	}
	foundAnonymous := false
	for _, record := range records {
		if record.AuthMode == model.AIAuthAnonymous && record.Client == "anonymous" && record.Tool == "list_hosts" {
			foundAnonymous = true
		}
	}
	if !foundAnonymous {
		t.Fatalf("anonymous audit entry missing: %+v", records)
	}
}
