package mcpbridge_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
	infratransfer "mterm/internal/infrastructure/transfer"
	"mterm/internal/localipc"
	"mterm/internal/mcpbridge"
	mcpapp "mterm/internal/presentation/mcp"
)

func freeBridgePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

type bridgeMCPEnv struct {
	store    *fakes.Store
	services *application.Services
	server   *mcpapp.Server
	ipcPath  string
	token    string
}

func newBridgeMCPEnv(t *testing.T) *bridgeMCPEnv {
	t.Helper()
	store := fakes.NewStore()
	keyring := fakes.NewKeyring()
	hostKeys := &fakes.HostKeyStore{Status: model.HostKeyMatch}
	ssh := &fakes.SSH{}
	ssh.DialClientFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
		if req.HostKey != nil {
			if err := req.HostKey.Verify(ctx, req.Host.Address(), model.HostKeyMaterial{
				Type: "ssh-ed25519", Fingerprint: "SHA256:bridge-test",
			}); err != nil {
				return nil, err
			}
		}
		return &fakes.SSHClient{}, nil
	}
	exec := &fakes.RemoteExec{}
	sftp := fakes.NewMemorySFTP()
	tunnel := &fakes.TunnelPortFake{}
	services := application.NewServices(application.ServicesDeps{
		Hosts: store, Groups: store, Identities: store, Settings: store, Sessions: store,
		History: store, Macros: store, Tunnels: store, Credentials: store, Imports: store,
		Audit: store, Keyring: keyring, KeyFiles: fakes.NewKeyFiles(), SSH: ssh, SFTP: sftp,
		Transfer: infratransfer.NewPortAdapter(), Tunnel: tunnel, RemoteExec: exec,
		HostKeyStore: hostKeys, Shell: fakes.Shell{},
	})
	if services == nil || services.AI == nil {
		t.Fatal("services did not initialize")
	}
	ipcPath := filepath.Join(t.TempDir(), localipc.DefaultFileName)
	runtime := mcpapp.New(services.AI,
		mcpapp.WithVersion("bridge-test"),
		mcpapp.WithIPCConfigPath(ipcPath),
		mcpapp.WithLimits(1000, 1000, 32, 1<<20),
		mcpapp.WithSessionTimeout(10*time.Minute),
	)
	services.AI.SetMCPServerRuntime(runtime)
	services.AI.SetIPCConfigPath(ipcPath)
	if _, err := services.Hosts.Save(model.Host{
		ID: "h1", Name: "bridge-host", Addr: "127.0.0.1", Port: 2222, User: "ops", Auth: model.AuthAgent,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := model.DefaultSettings()
	cfg.AI = model.DefaultAISettings()
	cfg.AI.Enabled = true
	cfg.AI.Port = freeBridgePort(t)
	cfg.AI.AuthMode = model.AIAuthBearer
	cfg.AI.PolicyMode = model.AIPolicyYOLO
	if err := services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	status := services.AI.Status()
	if !status.Running {
		t.Fatalf("MCP server did not start: %+v", status)
	}
	token, err := services.AI.TokenForClipboard()
	if err != nil {
		t.Fatal(err)
	}
	env := &bridgeMCPEnv{store: store, services: services, server: runtime, ipcPath: ipcPath, token: token}
	t.Cleanup(func() { services.AI.Close() })
	return env
}

func TestMCPStdioBridge(t *testing.T) {
	env := newBridgeMCPEnv(t)
	descriptor, err := localipc.ReadFile(env.ipcPath)
	if err != nil {
		t.Fatalf("read IPC descriptor: %v", err)
	}
	if descriptor.Token == env.token {
		t.Fatal("IPC token must be independent from the MCP bearer token")
	}

	// If the bridge ever tried to open mterm.db it would fail because this path
	// is deliberately a directory. The bridge must only use its IPC descriptor.
	blockedDBDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(blockedDBDir, "mterm.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MTERM_USER_DATA", blockedDBDir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	runDone := make(chan error, 1)
	bridge := mcpbridge.New(mcpbridge.Config{IPCFile: env.ipcPath, Stderr: io.Discard})
	go func() {
		err := bridge.Run(ctx, inR, outW)
		_ = outW.Close()
		runDone <- err
	}()

	lines := make(chan []byte, 32)
	go func() {
		scanner := bufio.NewScanner(outR)
		scanner.Buffer(make([]byte, 64<<10), 4<<20)
		for scanner.Scan() {
			lines <- append([]byte(nil), scanner.Bytes()...)
		}
		close(lines)
	}()

	send := func(frame string) {
		t.Helper()
		if _, err := io.WriteString(inW, frame+"\n"); err != nil {
			t.Fatalf("write bridge stdin: %v", err)
		}
	}
	readResponse := func(wantID int) map[string]any {
		t.Helper()
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatal("bridge stdout closed before response")
				}
				var envelope map[string]any
				if err := json.Unmarshal(line, &envelope); err != nil {
					t.Fatalf("decode bridge response %q: %v", line, err)
				}
				id, _ := envelope["id"].(float64)
				if int(id) == wantID {
					return envelope
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for response id %d", wantID)
			}
		}
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"bridge-test","version":"1"}}}`)
	initResp := readResponse(1)
	result, _ := initResp["result"].(map[string]any)
	if result == nil || result["protocolVersion"] != "2025-11-25" {
		t.Fatalf("initialize response = %#v", initResp)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"ping","params":{}}`)
	pingResp := readResponse(2)
	if pingResp["error"] != nil {
		t.Fatalf("ping error = %#v", pingResp["error"])
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_hosts","arguments":{"limit":5}}}`)
	listResp := readResponse(3)
	if listResp["error"] != nil {
		t.Fatalf("list_hosts protocol error = %#v", listResp["error"])
	}
	callResult, _ := listResp["result"].(map[string]any)
	structured, _ := callResult["structuredContent"].(map[string]any)
	if structured == nil || structured["ok"] != true {
		t.Fatalf("list_hosts structured result = %#v", listResp)
	}

	waitForBridgeAudit(t, env.store, func(record model.AIAuditRecord) bool {
		return record.Tool == "list_hosts" && record.AuthMode == "ipc" && strings.HasPrefix(record.Client, "ipc:")
	})

	_ = inW.Close()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("bridge Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bridge did not exit after stdin closed")
	}
	if info, err := os.Stat(filepath.Join(blockedDBDir, "mterm.db")); err != nil || !info.IsDir() {
		t.Fatalf("bridge touched the blocked database path: %+v, %v", info, err)
	}
}

func TestMCPStdioBridgeRejectsStaleIPC(t *testing.T) {
	path := filepath.Join(t.TempDir(), localipc.DefaultFileName)
	bridge := mcpbridge.New(mcpbridge.Config{IPCFile: path, Stderr: io.Discard})
	err := bridge.Run(context.Background(), strings.NewReader("{}\n"), io.Discard)
	if !errors.Is(err, localipc.ErrStale) {
		t.Fatalf("missing IPC error = %v, want ErrStale", err)
	}
}

func TestMCPStdioBridgeHasNoDatabaseOrSSHImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{
		"go.etcd.io/bbolt", "mterm/internal/infrastructure", "mterm/internal/application",
		"github.com/pkg/sftp", "golang.org/x/crypto/ssh",
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imported := range file.Imports {
			path, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatalf("import path %s: %v", imported.Path.Value, err)
			}
			for _, prefix := range forbidden {
				if path == prefix || strings.HasPrefix(path, prefix+"/") {
					t.Fatalf("bridge source %s imports forbidden package %s", name, path)
				}
			}
		}
	}
}

func waitForBridgeAudit(t *testing.T, store *fakes.Store, match func(model.AIAuditRecord) bool) {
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
			t.Fatalf("bridge audit record not found before timeout: %+v, %v", records, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
