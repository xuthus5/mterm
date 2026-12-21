package application_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

func TestCopyMCPClientConfigDoesNotLogToken(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	token, err := f.ai.EnsureToken()
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	previousWriter := log.Writer()
	previousFlags := log.Flags()
	log.SetOutput(&logs)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
	}()

	snippet, err := f.ai.ClientConfig()
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}
	if !strings.Contains(snippet, "http://127.0.0.1:8765/mcp") || !strings.Contains(snippet, "Bearer "+token) {
		t.Fatalf("client config missing endpoint or current token: %s", snippet)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(snippet), &decoded); err != nil {
		t.Fatalf("client config is invalid JSON: %v", err)
	}
	if _, ok := decoded["mcpServers"]; !ok {
		t.Fatalf("client config missing mcpServers: %#v", decoded)
	}

	settingsJSON, err := json.Marshal(f.ai.CurrentConfig())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(settingsJSON, []byte(token)) {
		t.Fatal("token serialized into AI settings")
	}
	records, err := f.ai.AuditRecords(200)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		raw, _ := json.Marshal(record)
		if bytes.Contains(raw, []byte(token)) {
			t.Fatalf("token leaked into audit record: %s", raw)
		}
	}
	clipboard, err := f.ai.TokenForClipboard()
	if err != nil || clipboard != token {
		t.Fatalf("TokenForClipboard = %q, %v; want current token", clipboard, err)
	}
	if strings.Contains(logs.String(), token) {
		t.Fatalf("token leaked into logs: %s", logs.String())
	}
}

func TestOpsServiceDefenseInDepth(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	host := f.seedHost()
	ops := f.services.AI.Ops()
	ctx := context.Background()

	assertToolCode := func(t *testing.T, err error, want ai.ErrorCode) {
		t.Helper()
		if err == nil {
			t.Fatalf("expected %s error, got nil", want)
		}
		var callErr *application.ToolCallError
		if !errors.As(err, &callErr) || callErr.Code != want {
			t.Fatalf("error = %v, want code %s", err, want)
		}
	}

	_, err := ops.DeleteRemotePath(ctx, application.DeleteRemotePathArgs{HostID: host.ID, Path: "~", Confirm: true})
	assertToolCode(t, err, ai.ErrCodeInvalidArgument)
	if _, statErr := ops.StatRemotePath(ctx, application.StatRemotePathArgs{HostID: host.ID, Path: "/srv/app/readme.txt"}); statErr != nil {
		t.Fatalf("unsafe delete removed remote data: %v", statErr)
	}
	_, err = ops.DeleteRemotePath(ctx, application.DeleteRemotePathArgs{HostID: host.ID, Path: "/srv/app/readme.txt"})
	assertToolCode(t, err, ai.ErrCodeInvalidArgument)
	_, err = ops.WriteRemoteText(ctx, application.WriteRemoteTextArgs{
		HostID: host.ID, Path: "/srv/app/new.txt", Content: "x", Encoding: "rot13", Overwrite: true,
	})
	assertToolCode(t, err, ai.ErrCodeInvalidArgument)
	_, err = ops.RunRemoteCommand(ctx, application.RunRemoteCommandArgs{HostID: host.ID, Command: "vim /etc/hosts"})
	assertToolCode(t, err, ai.ErrCodeInteractiveRequired)
	if len(f.exec.Calls) != 0 {
		t.Fatalf("interactive command reached exec port: %+v", f.exec.Calls)
	}
	_, err = ops.DeleteHost(ctx, application.DeleteHostArgs{HostID: host.ID})
	assertToolCode(t, err, ai.ErrCodeInvalidArgument)
	if _, getErr := f.services.Hosts.Get(host.ID); getErr != nil {
		t.Fatalf("unconfirmed delete removed host: %v", getErr)
	}
}

func TestMCPRemoteExecTimeoutCancelAndConcurrency(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	for _, id := range []string{"h1", "h2", "h3", "h4", "h5"} {
		if _, err := f.services.Hosts.Save(model.Host{
			ID: id, Name: id, Addr: "127.0.0.1", Port: 2222, User: "ops", Auth: model.AuthAgent,
		}); err != nil {
			t.Fatal(err)
		}
	}

	started := make(chan string, 8)
	release := make(chan struct{})
	f.exec.ExecFunc = func(ctx context.Context, _ application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		started <- req.Command
		select {
		case <-release:
			return application.RemoteExecOutput{Stdout: []byte("ok"), StdoutBytes: 2, Encoding: "utf-8"}, nil
		case <-ctx.Done():
			return application.RemoteExecOutput{}, ctx.Err()
		}
	}

	call := func(ctx context.Context, hostID, command string) <-chan ai.ToolResult {
		out := make(chan ai.ToolResult, 1)
		raw, _ := json.Marshal(map[string]any{"host_id": hostID, "command": command, "timeout_secs": 120})
		go func() {
			out <- f.ai.ExecuteTool(ctx, application.ToolClient{
				AuthMode: model.AIAuthBearer, Client: "bearer:test", ConnectionID: "conn-" + hostID,
			}, ai.ToolRunRemoteCommand, raw)
		}()
		return out
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	results := []<-chan ai.ToolResult{
		call(ctx1, "h1", "block-h1"),
		call(context.Background(), "h2", "block-h2"),
		call(context.Background(), "h3", "block-h3"),
		call(context.Background(), "h4", "block-h4"),
	}
	for i := 0; i < 4; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("remote command did not start")
		}
	}

	limited := waitResult(t, call(context.Background(), "h5", "block-h5"))
	if limited.OK || limited.Error == nil || limited.Error.Code != ai.ErrCodeRateLimited {
		t.Fatalf("fifth concurrent command = %+v, want rate_limited", limited)
	}

	cancel1()
	cancelled := waitResult(t, results[0])
	if cancelled.OK || cancelled.Error == nil || cancelled.Error.Code != ai.ErrCodeCancelled {
		t.Fatalf("cancelled command = %+v, want cancelled", cancelled)
	}

	fifth := call(context.Background(), "h5", "block-h5")
	select {
	case command := <-started:
		if command != "block-h5" {
			t.Fatalf("started command = %q, want block-h5", command)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled command did not release remote concurrency slot")
	}
	close(release)
	for i, resultCh := range append(results[1:], fifth) {
		result := waitResult(t, resultCh)
		if !result.OK {
			t.Fatalf("command %d failed: %+v", i+2, result)
		}
	}

	var deadlineObserved atomic.Bool
	f.exec.ExecFunc = func(ctx context.Context, _ application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		<-ctx.Done()
		deadlineObserved.Store(errors.Is(ctx.Err(), context.DeadlineExceeded))
		return application.RemoteExecOutput{}, ctx.Err()
	}
	timeoutCall := make(chan ai.ToolResult, 1)
	go func() {
		raw, _ := json.Marshal(map[string]any{"host_id": "h1", "command": "sleep 100", "timeout_secs": 1})
		timeoutCall <- f.ai.ExecuteTool(context.Background(), application.ToolClient{
			AuthMode: model.AIAuthBearer, Client: "bearer:test", ConnectionID: "timeout-conn",
		}, ai.ToolRunRemoteCommand, raw)
	}()
	timedOut := waitResult(t, timeoutCall)
	if timedOut.OK || timedOut.Error == nil || timedOut.Error.Code != ai.ErrCodeRemoteTimeout || !deadlineObserved.Load() {
		t.Fatalf("timeout result = %+v deadline=%t", timedOut, deadlineObserved.Load())
	}

	f.ai.StopServer()
	if got := f.ai.Ops().BackgroundSessionCount(); got != 0 {
		t.Fatalf("background sessions after stop = %d, want 0", got)
	}
}

func TestMCPRemoteReadCancellationCleansPool(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	host := f.seedHost()
	f.sftp.BlockReadDirCh = make(chan struct{})
	f.sftp.ReadDirStarted = make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	raw, _ := json.Marshal(map[string]any{"host_id": host.ID, "path": "/srv/app"})
	resultCh := make(chan ai.ToolResult, 1)
	go func() {
		resultCh <- f.ai.ExecuteTool(ctx, application.ToolClient{
			AuthMode: model.AIAuthBearer, Client: "bearer:test", ConnectionID: "sftp-cancel",
		}, ai.ToolListRemoteDir, raw)
	}()
	select {
	case <-f.sftp.ReadDirStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("SFTP read did not start")
	}
	cancel()
	result := waitResult(t, resultCh)
	if result.OK || result.Error == nil || result.Error.Code != ai.ErrCodeCancelled {
		t.Fatalf("cancelled SFTP read = %+v, want cancelled", result)
	}
	if got := f.ai.Ops().BackgroundSessionCount(); got != 0 {
		t.Fatalf("background session survived cancelled SFTP read: %d", got)
	}
}

func TestOpsBackgroundSessionPoolGroupCascade(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	host := f.seedHost()
	group, err := f.services.Groups.Save(model.Group{Name: "cascade-pool"})
	if err != nil {
		t.Fatal(err)
	}
	host.GroupID = group.ID
	if _, err := f.services.Hosts.Save(host); err != nil {
		t.Fatal(err)
	}
	clients := f.trackSSHClients()
	if res := f.call(ai.ToolListRemoteDir, map[string]any{"host_id": host.ID, "path": "/srv/app"}); !res.OK {
		t.Fatalf("prime pool = %+v", res)
	}
	if f.ai.Ops().BackgroundSessionCount() != 1 {
		t.Fatalf("pool count = %d, want 1", f.ai.Ops().BackgroundSessionCount())
	}
	res := f.call(ai.ToolDeleteGroup, map[string]any{
		"group_id": group.ID, "delete_hosts": true, "confirm": true,
	})
	if !res.OK {
		t.Fatalf("group cascade delete = %+v", res)
	}
	snapshot := clients()
	if f.ai.Ops().BackgroundSessionCount() != 0 || len(snapshot) == 0 || !snapshot[len(snapshot)-1].Closed {
		t.Fatalf("group cascade did not close pooled clients: entries=%d clients=%+v",
			f.ai.Ops().BackgroundSessionCount(), snapshot)
	}
}

func TestAIConcurrentLifecycle(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	f.seedHost()
	f.ai.SetUIAvailable(true)

	const workers = 4
	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	run := func(fn func() error) {
		defer wg.Done()
		if err := fn(); err != nil {
			select {
			case errCh <- err:
			default:
			}
		}
	}

	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go run(func() error {
			raw := json.RawMessage(`{"limit":10}`)
			for i := 0; i < 20; i++ {
				result := f.ai.ExecuteTool(context.Background(), application.ToolClient{
					AuthMode: model.AIAuthBearer, Client: "bearer:test", ConnectionID: "concurrency",
				}, ai.ToolListHosts, raw)
				if !result.OK {
					code := ""
					if result.Error != nil {
						code = string(result.Error.Code)
					}
					switch ai.ErrorCode(code) {
					case ai.ErrCodeCancelled, ai.ErrCodeRemoteTimeout, ai.ErrCodeRateLimited:
						continue
					default:
						return errors.New("list_hosts failed during concurrent lifecycle: " + code)
					}
				}
			}
			return nil
		})
	}

	wg.Add(1)
	go run(func() error {
		for i := 0; i < 12; i++ {
			if err := f.ai.RotateToken(); err != nil {
				return err
			}
		}
		return nil
	})

	wg.Add(1)
	go run(func() error {
		for i := 0; i < 8; i++ {
			cfg := model.DefaultSettings()
			cfg.AI.Enabled = true
			cfg.AI.Port = 8765
			cfg.AI.AuthMode = model.AIAuthBearer
			cfg.AI.PolicyMode = model.AIPolicyYOLO
			if i%2 == 0 {
				cfg.AI.PolicyMode = model.AIPolicyApproval
			}
			if err := f.services.Settings.Save(cfg); err != nil {
				return err
			}
		}
		return nil
	})

	wg.Add(1)
	go run(func() error {
		for i := 0; i < 8; i++ {
			f.ai.StopServer()
			if err := f.ai.AutoStart(context.Background()); err != nil {
				return err
			}
		}
		return nil
	})

	wg.Add(1)
	go run(func() error {
		for i := 0; i < 8; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
			_, _ = f.ai.Approval().Request(ctx, application.PendingApproval{
				ID: "apr-concurrent-" + string(rune('a'+i)), Tool: ai.ToolRunRemoteCommand, Risk: ai.RiskL2,
			}, 5*time.Millisecond)
			cancel()
		}
		return nil
	})

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent lifecycle operations did not finish")
	}
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent lifecycle error: %v", err)
	}
	f.ai.StopServer()
	if pending := f.ai.Approval().Pending(); len(pending) != 0 {
		t.Fatalf("pending approvals left behind: %+v", pending)
	}
	if grants := f.ai.Policy().GrantCount(); grants != 0 {
		t.Fatalf("session grants left behind: %d", grants)
	}
}
