package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
	infratransfer "mterm/internal/infrastructure/transfer"
)

type fakeMCPServerPort struct {
	mu         sync.Mutex
	running    bool
	endpoint   string
	lastError  string
	ipcReady   bool
	startCalls int
	stopCalls  int
	configs    []application.MCPServerConfig
	startErr   error
	startFunc  func(application.MCPServerConfig) (string, error)
}

func (f *fakeMCPServerPort) Start(ctx context.Context, cfg application.MCPServerConfig) (string, error) {
	f.mu.Lock()
	f.startCalls++
	f.configs = append(f.configs, cfg)
	fn := f.startFunc
	err := f.startErr
	f.mu.Unlock()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	if fn != nil {
		endpoint, fnErr := fn(cfg)
		f.mu.Lock()
		if fnErr != nil {
			f.running = false
			f.lastError = fnErr.Error()
			f.ipcReady = false
		} else {
			f.running = true
			f.endpoint = endpoint
			f.lastError = ""
			f.ipcReady = cfg.IPCConfigPath != ""
		}
		f.mu.Unlock()
		return endpoint, fnErr
	}
	if err != nil {
		f.mu.Lock()
		f.running = false
		f.lastError = err.Error()
		f.ipcReady = false
		f.mu.Unlock()
		return "", err
	}
	endpoint := fmt.Sprintf("http://%s:%d/mcp", cfg.Host, cfg.Port)
	f.mu.Lock()
	f.running = true
	f.endpoint = endpoint
	f.lastError = ""
	f.ipcReady = cfg.IPCConfigPath != ""
	f.mu.Unlock()
	return endpoint, nil
}

func (f *fakeMCPServerPort) Stop(ctx context.Context) error {
	f.mu.Lock()
	f.stopCalls++
	f.running = false
	f.endpoint = ""
	f.ipcReady = false
	f.mu.Unlock()
	return nil
}

func (f *fakeMCPServerPort) Status() application.MCPServerStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return application.MCPServerStatus{
		Running: f.running, Endpoint: f.endpoint, Error: f.lastError, IPCReady: f.ipcReady,
	}
}

func (f *fakeMCPServerPort) SetStartError(err error) {
	f.mu.Lock()
	f.startErr = err
	f.mu.Unlock()
}

func (f *fakeMCPServerPort) Counts() (start, stop int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.startCalls, f.stopCalls
}

func (f *fakeMCPServerPort) Configs() []application.MCPServerConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]application.MCPServerConfig(nil), f.configs...)
}

type aiTestFixture struct {
	t              *testing.T
	store          *fakes.Store
	keyring        *fakes.Keyring
	hostKeys       *fakes.HostKeyStore
	ssh            *fakes.SSH
	terminals      *fakes.TerminalPort
	exec           *fakes.RemoteExec
	sftp           *fakes.MemorySFTP
	tunnelPort     *fakes.TunnelPortFake
	assistantModel *fakes.AssistantModel
	runtime        *fakeMCPServerPort
	services       *application.Services
	ai             *application.AIService
	ipcPath        string
}

func newAITestFixture(t *testing.T) *aiTestFixture {
	t.Helper()
	store := fakes.NewStore()
	keyring := fakes.NewKeyring()
	hostKeys := &fakes.HostKeyStore{Status: model.HostKeyMatch}
	ssh := &fakes.SSH{}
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
			return &fakes.SSHClient{}, nil
		}
	}
	ssh.DialFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHConn, error) {
		return nil, errors.New("terminal SSH dial must not be used by MCP operations")
	}
	terminals := &fakes.TerminalPort{}
	exec := &fakes.RemoteExec{}
	exec.ExecFunc = func(ctx context.Context, transport application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		return application.RemoteExecOutput{
			Stdout: []byte("out"), Stderr: []byte("err"), StdoutBytes: 3, StderrBytes: 3,
			Encoding: "utf-8", Duration: time.Millisecond,
		}, nil
	}
	sftp := fakes.NewMemorySFTP()
	sftp.SeedFile("/etc/hosts", []byte("127.0.0.1 localhost\n"), 0o644)
	sftp.SeedDir("/srv/app")
	sftp.SeedFile("/srv/app/readme.txt", []byte("hello world"), 0o644)
	tunnelPort := &fakes.TunnelPortFake{}
	assistantModel := fakes.NewAssistantModel()
	ipcPath := filepath.Join(t.TempDir(), "mcp-ipc.json")
	services := application.NewServices(application.ServicesDeps{
		Hosts: store, Groups: store, Identities: store, Settings: store, Sessions: store,
		History: store, Macros: store, Tunnels: store, Credentials: store, Imports: store,
		Audit: store, Keyring: keyring, KeyFiles: fakes.NewKeyFiles(), SSH: ssh, Terminal: terminals,
		SFTP: sftp, Transfer: infratransfer.NewPortAdapter(), Tunnel: tunnelPort, RemoteExec: exec,
		AssistantModel: assistantModel,
		HostKeyStore:   hostKeys, Shell: fakes.Shell{},
	})
	if services == nil || services.AI == nil {
		t.Fatal("application services did not initialize")
	}
	runtime := &fakeMCPServerPort{}
	services.AI.SetMCPServerRuntime(runtime)
	services.AI.SetIPCConfigPath(ipcPath)
	fixture := &aiTestFixture{
		t: t, store: store, keyring: keyring, hostKeys: hostKeys, ssh: ssh, terminals: terminals,
		exec: exec, sftp: sftp, tunnelPort: tunnelPort, runtime: runtime,
		assistantModel: assistantModel,
		services:       services, ai: services.AI, ipcPath: ipcPath,
	}
	t.Cleanup(func() { services.AI.Close() })
	return fixture
}

func (f *aiTestFixture) enableAI(mutate func(*model.AISettings)) {
	f.t.Helper()
	cfg, err := f.services.Settings.Get()
	if err != nil {
		f.t.Fatalf("load settings: %v", err)
	}
	cfg.AI = model.DefaultAISettings()
	cfg.AI.Enabled = true
	cfg.AI.Port = 8765
	if mutate != nil {
		mutate(&cfg.AI)
	}
	if err := f.services.Settings.Save(cfg); err != nil {
		f.t.Fatalf("save AI settings: %v", err)
	}
}

func (f *aiTestFixture) saveAssistant(mutate func(*model.AssistantSettings)) {
	f.t.Helper()
	cfg, err := f.services.Settings.Get()
	if err != nil {
		f.t.Fatalf("load settings: %v", err)
	}
	if mutate != nil {
		mutate(&cfg.Assistant)
	}
	if err := f.services.Settings.Save(cfg); err != nil {
		f.t.Fatalf("save assistant settings: %v", err)
	}
}

func (f *aiTestFixture) saveAI(mutate func(*model.AISettings)) {
	f.t.Helper()
	cfg := model.DefaultSettings()
	cfg.AI = f.ai.CurrentConfig()
	if mutate != nil {
		mutate(&cfg.AI)
	}
	if err := f.services.Settings.Save(cfg); err != nil {
		f.t.Fatalf("save AI settings: %v", err)
	}
}

func (f *aiTestFixture) seedHost() model.Host {
	f.t.Helper()
	host, err := f.services.Hosts.Save(model.Host{
		ID: "h1", Name: "prod-web", Addr: "127.0.0.1", Port: 2222, User: "deploy",
		Auth: model.AuthPassword, KeyPath: "/home/deploy/.ssh/id_ed25519",
		Tags: []string{"prod", "web"}, Environment: "production", Project: "checkout",
	})
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.services.Credentials.Set(host.ID+"#password", "super-secret-password"); err != nil {
		f.t.Fatal(err)
	}
	return host
}

func (f *aiTestFixture) call(tool string, args any) ai.ToolResult {
	f.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.callRaw(tool, raw)
}

func (f *aiTestFixture) callRaw(tool string, raw json.RawMessage) ai.ToolResult {
	f.t.Helper()
	return f.ai.ExecuteTool(context.Background(), application.ToolClient{
		AuthMode: model.AIAuthBearer, Client: "bearer:test", ConnectionID: "conn-1",
	}, tool, raw)
}

func (f *aiTestFixture) decode(result ai.ToolResult, target any) {
	f.t.Helper()
	raw, err := json.Marshal(result.Data)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		f.t.Fatalf("decode data %s: %v", raw, err)
	}
}

func (f *aiTestFixture) records() []model.AIAuditRecord {
	f.t.Helper()
	records, err := f.ai.AuditRecords(200)
	if err != nil {
		f.t.Fatal(err)
	}
	return records
}

func (f *aiTestFixture) waitPending(count int) []application.PendingApproval {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		pending := f.ai.Approval().Pending()
		if len(pending) >= count {
			return pending
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for %d pending approvals; got %+v", count, pending)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitResult(t *testing.T, result <-chan ai.ToolResult) ai.ToolResult {
	t.Helper()
	select {
	case res := <-result:
		return res
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for tool result")
		return ai.ToolResult{}
	}
}

func freeAIPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}
