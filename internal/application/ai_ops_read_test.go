package application_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

func assertNoSecrets(t *testing.T, result ai.ToolResult, secrets ...string) {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if secret != "" && bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("tool result leaked secret %q: %s", secret, raw)
		}
	}
}

func TestMCPReadOnlyTools(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyReadOnly })
	group, err := f.services.Groups.Save(model.Group{Name: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	h1, err := f.services.Hosts.Save(model.Host{
		ID: "h1", Name: "prod-web", Addr: "10.0.0.10", Port: 2222, User: "deploy",
		Auth: model.AuthPassword, GroupID: group.ID, KeyPath: "/home/deploy/.ssh/id_ed25519",
		Startup: "echo startup-secret", Notes: "primary",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.services.Hosts.Save(model.Host{ID: "h2", Name: "db", Addr: "10.0.0.11", User: "dba"}); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Credentials.Set("h1#password", "super-secret-password"); err != nil {
		t.Fatal(err)
	}
	// Real key file ensures list_identities inspects metadata without leaking content.
	keyDir := t.TempDir()
	privatePath, _, publicKey, err := (fakes.KeyFiles{}).GenerateEd25519(keyDir, "id_test", "mterm-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.services.Identities.Upsert(model.Identity{Name: "test-key", Path: privatePath, PublicKey: publicKey}); err != nil {
		t.Fatal(err)
	}
	keyBytes, _ := os.ReadFile(privatePath)
	if _, err := f.services.History.Append(model.HistoryEntry{HostID: "h2", Command: "echo token=history-secret ok", Source: "user"}, true); err != nil {
		t.Fatal(err)
	}
	f.hostKeys.Entries = []model.TrustedHostEntry{{
		Host: "10.0.0.10", Type: "ssh-ed25519", Fingerprint: "SHA256:trusted-fp",
	}}
	profile, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "web-local", HostID: "h1", Protocol: "local",
		ListenHost: "127.0.0.1", ListenPort: 18080, TargetHost: "127.0.0.1", TargetPort: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.services.Connections.SetStatus("h2", "connected", "")

	secretToken, _ := f.ai.EnsureToken()
	allSecrets := []string{"super-secret-password", secretToken, "history-secret", "PRIVATE KEY", string(keyBytes), "startup-secret"}

	calls := []struct {
		tool string
		args any
	}{
		{ai.ToolListHosts, map[string]any{"query": "prod", "group_id": group.ID, "limit": 10}},
		{ai.ToolGetHost, map[string]any{"host_id": h1.ID}},
		{ai.ToolListGroups, map[string]any{}},
		{ai.ToolListIdentities, map[string]any{}},
		{ai.ToolListSessions, map[string]any{}},
		{ai.ToolGetConnectionState, map[string]any{"session_key": "h2"}},
		{ai.ToolGetConnectionState, map[string]any{"host_id": "h1"}},
		{ai.ToolListTunnels, map[string]any{"host_id": "h1"}},
		{ai.ToolSearchHistory, map[string]any{"host_id": "h2", "prefix": "echo", "limit": 10}},
		{ai.ToolListTrustedHosts, map[string]any{"query": "10.0.0.10"}},
	}
	for _, call := range calls {
		result := f.call(call.tool, call.args)
		if !result.OK || result.Error != nil {
			t.Fatalf("%s failed: %+v", call.tool, result)
		}
		assertNoSecrets(t, result, allSecrets...)
	}

	listHosts := f.call(ai.ToolListHosts, map[string]any{"query": "prod", "group_id": group.ID})
	var hostData struct {
		Hosts []map[string]any `json:"hosts"`
	}
	f.decode(listHosts, &hostData)
	if len(hostData.Hosts) != 1 || hostData.Hosts[0]["id"] != "h1" {
		t.Fatalf("filtered hosts = %#v", hostData.Hosts)
	}
	if _, leaked := hostData.Hosts[0]["keyPath"]; leaked {
		t.Fatal("host summary exposed key path field")
	}
	listTunnels := f.call(ai.ToolListTunnels, map[string]any{"host_id": "h1"})
	var tunnelData struct {
		Tunnels []map[string]any `json:"tunnels"`
	}
	f.decode(listTunnels, &tunnelData)
	if len(tunnelData.Tunnels) != 1 || tunnelData.Tunnels[0]["id"] != profile.ID {
		t.Fatalf("tunnels = %#v", tunnelData.Tunnels)
	}
	historyResult := f.call(ai.ToolSearchHistory, map[string]any{"host_id": "h2"})
	var historyData struct {
		History []map[string]any `json:"history"`
	}
	f.decode(historyResult, &historyData)
	if len(historyData.History) != 1 || !strings.Contains(historyData.History[0]["command"].(string), "[REDACTED]") {
		t.Fatalf("history redaction = %#v", historyData.History)
	}
	state := f.call(ai.ToolGetConnectionState, map[string]any{"session_key": "h2"})
	var stateData map[string]any
	f.decode(state, &stateData)
	if stateData["status"] != "connected" || stateData["connected"] != true {
		t.Fatalf("connection state = %#v", stateData)
	}
}

func TestMCPResourcesRead(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyReadOnly })
	f.seedHost()
	if _, err := f.services.Hosts.Save(model.Host{ID: "h2", Name: "db", Addr: "10.0.0.2", User: "dba"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "web", HostID: "h1", Protocol: "local",
		ListenHost: "127.0.0.1", ListenPort: 18081, TargetHost: "127.0.0.1", TargetPort: 80,
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = f.services.History.Append(model.HistoryEntry{HostID: "h1", Command: "echo password=local-secret", Source: "user"}, true)
	client := application.ToolClient{AuthMode: model.AIAuthBearer, Client: "bearer:test", ConnectionID: "conn"}
	uris := []string{
		"mterm://hosts?limit=1&offset=0",
		"mterm://groups",
		"mterm://sessions",
		"mterm://tunnels?host_id=h1",
		"mterm://history/recent?host_id=h1&limit=10",
		"mterm://audit/recent?limit=5",
	}
	for _, uri := range uris {
		result := f.ai.ReadResource(context.Background(), client, uri)
		if !result.OK || result.RequestID == "" {
			t.Fatalf("resource %s = %+v", uri, result)
		}
		assertNoSecrets(t, result, "local-secret", "super-secret-password")
	}
	hosts := f.ai.ReadResource(context.Background(), client, "mterm://hosts?limit=1")
	var data struct {
		Hosts []any `json:"hosts"`
	}
	f.decode(hosts, &data)
	if len(data.Hosts) != 1 || !hosts.Meta.HasMore || !hosts.Meta.Truncated || hosts.Meta.Total < 2 {
		t.Fatalf("host resource paging = %+v data=%#v", hosts.Meta, data)
	}
	unknown := f.ai.ReadResource(context.Background(), client, "mterm://does-not-exist")
	if unknown.OK || unknown.Error == nil || unknown.Error.Code != ai.ErrCodeNotFound {
		t.Fatalf("unknown resource = %+v", unknown)
	}
}

func TestMCPRemoteReadOnlyTools(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyReadOnly })
	f.seedHost()
	f.sftp.SeedFile("/srv/app/b.txt", []byte("second"), 0o644)
	f.sftp.SeedFile("/home/user/home.txt", []byte("home"), 0o600)
	f.sftp.SeedFile("/srv/app/invalid.bin", []byte{0xff, 0xfe, 'a'}, 0o644)

	list := f.call(ai.ToolListRemoteDir, map[string]any{"host_id": "h1", "path": "/srv/app", "limit": 1})
	if !list.OK || !list.Meta.Truncated || list.Meta.Total != 3 {
		t.Fatalf("list_remote_dir = %+v", list)
	}
	stat := f.call(ai.ToolStatRemotePath, map[string]any{"host_id": "h1", "path": "/srv/app/readme.txt"})
	if !stat.OK {
		t.Fatalf("stat_remote_path = %+v", stat)
	}
	var statData map[string]any
	f.decode(stat, &statData)
	if statData["type"] != "file" || statData["size"].(float64) != 11 {
		t.Fatalf("stat data = %#v", statData)
	}
	truncated := f.call(ai.ToolReadRemoteText, map[string]any{"host_id": "h1", "path": "/srv/app/readme.txt", "max_bytes": 5})
	if !truncated.OK || !truncated.Meta.Truncated {
		t.Fatalf("truncated read = %+v", truncated)
	}
	var textData map[string]any
	f.decode(truncated, &textData)
	if textData["content"] != "hello" || textData["bytes_read"].(float64) != 5 {
		t.Fatalf("truncated text = %#v", textData)
	}
	homeRead := f.call(ai.ToolReadRemoteText, map[string]any{"host_id": "h1", "path": "~/home.txt"})
	if !homeRead.OK {
		t.Fatalf("home read = %+v", homeRead)
	}
	invalid := f.call(ai.ToolReadRemoteText, map[string]any{"host_id": "h1", "path": "/srv/app/invalid.bin"})
	var invalidData map[string]any
	f.decode(invalid, &invalidData)
	if !invalid.OK || invalidData["non_utf8_replaced"] != true || invalidData["encoding"] != "utf-8-replaced" ||
		!strings.Contains(invalidData["content"].(string), "\uFFFD") {
		t.Fatalf("non-UTF8 read = %+v data=%#v", invalid, invalidData)
	}
	if dirRead := f.call(ai.ToolReadRemoteText, map[string]any{"host_id": "h1", "path": "/srv/app"}); dirRead.OK ||
		dirRead.Error == nil || dirRead.Error.Code != ai.ErrCodeInvalidArgument {
		t.Fatalf("directory read = %+v", dirRead)
	}
	for _, path := range []string{"../secret", "/srv/../etc/hosts", "~/../../etc/passwd", "bad\x00path"} {
		res := f.call(ai.ToolStatRemotePath, map[string]any{"host_id": "h1", "path": path})
		if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeInvalidArgument {
			t.Fatalf("unsafe remote path %q = %+v", path, res)
		}
	}
	assertNoSecrets(t, truncated, "super-secret-password")
}

func TestRunRemoteCommandNonPTY(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	f.seedHost()
	f.exec.ExecFunc = func(ctx context.Context, transport application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		if transport == nil {
			return application.RemoteExecOutput{}, errors.New("missing transport")
		}
		return application.RemoteExecOutput{
			ExitCode: 7, Stdout: []byte("stdout-data"), Stderr: []byte("stderr-data"),
			StdoutBytes: 11, StderrBytes: 11, Encoding: "utf-8", Duration: 12 * time.Millisecond,
		}, nil
	}
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{
		"host_id": "h1", "command": "printf data", "workdir": "/srv/app", "timeout_secs": 15,
	})
	if !res.OK || res.Meta.Approval != ai.ApprovalYOLO {
		t.Fatalf("run_remote_command = %+v", res)
	}
	var data map[string]any
	f.decode(res, &data)
	if data["exit_code"].(float64) != 7 || data["stdout"] != "stdout-data" || data["stderr"] != "stderr-data" ||
		data["workdir"] != "/srv/app" || data["duration_ms"].(float64) < 1 {
		t.Fatalf("remote command data = %#v", data)
	}
	if len(f.terminals.Created) != 0 || len(f.ssh.DialCalls) != 0 {
		t.Fatalf("MCP command touched terminal path: terminals=%d dial=%d", len(f.terminals.Created), len(f.ssh.DialCalls))
	}
	if len(f.ssh.ClientCalls) != 1 || len(f.exec.Calls) != 1 {
		t.Fatalf("background client/exec calls = %d/%d", len(f.ssh.ClientCalls), len(f.exec.Calls))
	}
	req := f.exec.Calls[0]
	if req.Command != "printf data" || req.WorkDir != "/srv/app" || req.Timeout != 15*time.Second ||
		req.MaxStdoutBytes != 64<<10 || req.MaxStderrBytes != 64<<10 {
		t.Fatalf("exec request = %+v", req)
	}
}

func TestMCPInteractiveCommandGuidance(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	f.seedHost()
	for _, command := range []string{"vim /etc/hosts", "sudo systemctl restart nginx", "bash", "python3"} {
		res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": command})
		if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeInteractiveRequired ||
			!strings.Contains(res.Error.Message, "mterm") || !strings.Contains(res.Error.Message, "终端") {
			t.Fatalf("interactive command %q = %+v", command, res)
		}
	}
	if len(f.exec.Calls) != 0 {
		t.Fatalf("interactive commands were executed: %+v", f.exec.Calls)
	}
	for _, command := range []string{"sudo -n systemctl status nginx", "bash -c 'echo ok'", "python3 -c 'print(1)'"} {
		res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": command})
		if !res.OK {
			t.Fatalf("non-interactive command %q rejected: %+v", command, res)
		}
	}
}

func TestMCPOutputAndListLimits(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	f.seedHost()
	bigOut := bytes.Repeat([]byte("O"), 200<<10)
	bigErr := bytes.Repeat([]byte("E"), 100<<10)
	f.exec.ExecFunc = func(context.Context, application.SSHTransport, application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		return application.RemoteExecOutput{
			Stdout: bigOut, Stderr: bigErr, StdoutBytes: int64(len(bigOut)), StderrBytes: int64(len(bigErr)),
			Encoding: "utf-8",
		}, nil
	}
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "cat big"})
	if !res.OK || !res.Meta.Truncated || !res.Meta.StdoutTruncated || !res.Meta.StderrTruncated || res.Meta.OutputBytes != int64(len(bigOut)+len(bigErr)) {
		t.Fatalf("bounded output meta = %+v", res.Meta)
	}
	var cmdData struct {
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	}
	f.decode(res, &cmdData)
	if len(cmdData.Stdout) > 64<<10 || len(cmdData.Stderr) > 64<<10 {
		t.Fatalf("unbounded command output: stdout=%d stderr=%d", len(cmdData.Stdout), len(cmdData.Stderr))
	}

	for i := 0; i < 250; i++ {
		if _, err := f.services.Hosts.Save(model.Host{
			ID: fmt.Sprintf("bulk-%03d", i), Name: fmt.Sprintf("bulk-%03d", i),
			Addr: fmt.Sprintf("10.1.0.%d", i%250+1), User: "ops",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.services.History.Append(model.HistoryEntry{
			HostID: "h1", Command: fmt.Sprintf("echo history-%03d", i), Source: "user",
		}, true); err != nil {
			t.Fatal(err)
		}
	}
	hosts := f.call(ai.ToolListHosts, map[string]any{"limit": 999})
	var hostData struct {
		Hosts []any `json:"hosts"`
	}
	f.decode(hosts, &hostData)
	if len(hostData.Hosts) != 200 || !hosts.Meta.HasMore || !hosts.Meta.Truncated || hosts.Meta.NextOffset != 200 || hosts.Meta.Total != 251 {
		t.Fatalf("bounded host list = len=%d meta=%+v", len(hostData.Hosts), hosts.Meta)
	}
	historyRes := f.call(ai.ToolSearchHistory, map[string]any{"limit": 999})
	var historyData struct {
		History []any `json:"history"`
	}
	f.decode(historyRes, &historyData)
	if len(historyData.History) != 200 || !historyRes.Meta.HasMore {
		t.Fatalf("bounded history = len=%d meta=%+v", len(historyData.History), historyRes.Meta)
	}
	for i := 0; i < 600; i++ {
		f.sftp.SeedFile(fmt.Sprintf("/big/file-%04d.txt", i), []byte("x"), 0o644)
	}
	dirRes := f.call(ai.ToolListRemoteDir, map[string]any{"host_id": "h1", "path": "/big", "limit": 999})
	if !dirRes.OK || !dirRes.Meta.Truncated || dirRes.Meta.Total != 600 {
		t.Fatalf("bounded remote dir = %+v", dirRes)
	}
	var dirData struct {
		Entries []any `json:"entries"`
	}
	f.decode(dirRes, &dirData)
	if len(dirData.Entries) != 500 {
		t.Fatalf("remote dir returned %d entries, want 500", len(dirData.Entries))
	}
	f.sftp.SeedFile("/big/huge.txt", bytes.Repeat([]byte("a"), 300<<10), 0o644)
	textRes := f.call(ai.ToolReadRemoteText, map[string]any{"host_id": "h1", "path": "/big/huge.txt", "max_bytes": 1 << 30})
	if !textRes.OK || !textRes.Meta.Truncated {
		t.Fatalf("bounded remote text = %+v", textRes)
	}
	var textData struct {
		Content string `json:"content"`
	}
	f.decode(textRes, &textData)
	if len(textData.Content) != 256<<10 {
		t.Fatalf("remote text bytes = %d, want 262144", len(textData.Content))
	}
}
