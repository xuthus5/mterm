package plugins

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"
)

func startFakeProcess(t *testing.T, id string, behavior fakeBehavior) *PluginProcess {
	t.Helper()
	cfg := fakePluginProcessConfig(t, id, "1.0.0", behavior)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p, err := StartProcess(ctx, cfg)
	if err != nil {
		t.Fatalf("start fake process: %v", err)
	}
	t.Cleanup(func() { _ = p.Stop(context.Background()) })
	return p
}

func TestPluginHandshakeAndStdoutPurity(t *testing.T) {
	p := startFakeProcess(t, "com.example.handshake", fakeBehavior{OpenText: "hello from plugin"})
	if p.PID() == 0 || p.InitializeResult().APIVersion != pluginapi.Version {
		t.Fatalf("handshake result = %+v pid=%d", p.InitializeResult(), p.PID())
	}
	healthy, message, err := p.Health(context.Background())
	if err != nil || !healthy || message != "ok" {
		t.Fatalf("health = %v %q %v", healthy, message, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	raw, err := p.Call(ctx, pluginapi.MethodUICall, pluginapi.UIRequest{Action: "open", EntryID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	var response pluginapi.UIResponse
	if err := json.Unmarshal(raw, &response); err != nil || response.View.Type != "page" {
		t.Fatalf("ui response = %s, %v", raw, err)
	}
	cfg := fakePluginProcessConfig(t, "com.example.badstdout", "1.0.0", fakeBehavior{MalformedStdout: true})
	badCtx, badCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer badCancel()
	if _, err := StartProcess(badCtx, cfg); err == nil {
		t.Fatal("malformed stdout plugin completed handshake")
	}
}

func TestPluginIncompatibleAndExtraContributionRejected(t *testing.T) {
	cases := []struct {
		name     string
		id       string
		behavior fakeBehavior
	}{
		{"invalid-api", "com.example.badapi", fakeBehavior{InvalidAPI: true}},
		{"extra-entry", "com.example.extra", fakeBehavior{ExtraEntry: true}},
		{"unhealthy", "com.example.unhealthy", fakeBehavior{Unhealthy: true}},
		{"crash-on-init", "com.example.crash", fakeBehavior{CrashOnInit: true}},
		{"handshake-timeout", "com.example.slow-init", fakeBehavior{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fakePluginProcessConfig(t, tc.id, "1.0.0", tc.behavior)
			if tc.name == "handshake-timeout" {
				cfg.HealthTimeout = 150 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			start := time.Now()
			p, err := StartProcess(ctx, cfg)
			if err == nil {
				_ = p.Stop(context.Background())
				t.Fatal("incompatible plugin was accepted")
			}
			if tc.name == "handshake-timeout" && time.Since(start) > 2*time.Second {
				t.Fatalf("handshake timeout took too long: %v", time.Since(start))
			}
		})
	}
}

func TestPluginProtocolLimitsAndMalformedFrames(t *testing.T) {
	if _, tooLong, _ := readProtocolLine(bufioReader(strings.Repeat("x", 100)+"\n"), 50); !tooLong {
		t.Fatal("oversized protocol line was not rejected")
	}
	if line, tooLong, err := readProtocolLine(bufioReader("{\"ok\":true}\n"), 100); err != nil || tooLong || string(line) != `{"ok":true}` {
		t.Fatalf("normal protocol line = %q tooLong=%t err=%v", line, tooLong, err)
	}
	p := &PluginProcess{cfg: ProcessConfig{MaxLogBytes: 4096}, pending: map[string]chan rpcReply{}, done: make(chan struct{}), hostPending: map[string]*hostRequestState{}}
	for _, raw := range [][]byte{[]byte("not json\n"), {0xff, 0xfe, '\n'}} {
		p.readStdout(bytes.NewReader(raw))
	}
	if len(p.Logs()) == 0 {
		t.Fatal("malformed stdout did not produce a bounded diagnostic log")
	}
	// A malformed or unknown response must not panic or resolve unrelated calls.
	reply := make(chan rpcReply, 1)
	p.pending["1"] = reply
	p.handleStdoutLine([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	select {
	case got := <-reply:
		if got.err != nil || !strings.Contains(string(got.result), "true") {
			t.Fatalf("valid response = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("valid response was not routed")
	}
	p.handleStdoutLine([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	p.handleStdoutLine([]byte(`{"jsonrpc":"2.0","id":999,"result":{}}`))
	p.handleStdoutLine([]byte(`{"jsonrpc":"1.0","id":2,"result":{}}`))
	p.handleStdoutLine([]byte(`{"jsonrpc":"2.0","id":3,"error":{"code":-32000,"message":"token=supersecret"}}`))
	// Duplicate inbound host request IDs get a bounded error without running
	// the handler twice.
	var stdin bytes.Buffer
	p.stdin = nopWriteCloser{Writer: &stdin}
	p.hostPending[`"dup"`] = &hostRequestState{}
	p.acceptHostRequest(json.RawMessage(`"dup"`), hostMethodStorageGet, json.RawMessage(`{}`))
	if !strings.Contains(stdin.String(), "重复的宿主请求 ID") {
		t.Fatalf("duplicate host request response = %q", stdin.String())
	}
}

func bufioReader(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func TestPluginConcurrentCallsAndLimits(t *testing.T) {
	cfg := fakePluginProcessConfig(t, "com.example.concurrent", "1.0.0", fakeBehavior{SlowOpenMs: 120})
	cfg.MaxInflight = 1
	cfg.MaxQueue = 2
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p, err := StartProcess(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop(context.Background())
	var wg sync.WaitGroup
	var mu sync.Mutex
	errorsSeen := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			callCtx, callCancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
			defer callCancel()
			_, callErr := p.Call(callCtx, pluginapi.MethodUICall, pluginapi.UIRequest{Action: "open", EntryID: "main"})
			if callErr != nil {
				mu.Lock()
				errorsSeen++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if errorsSeen == 0 {
		t.Fatal("concurrency queue accepted more calls than its hard limit")
	}
	p.mu.Lock()
	pending := len(p.pending)
	p.mu.Unlock()
	if pending > 0 {
		t.Fatalf("pending requests leaked after cancellation: %d", pending)
	}
	healthCtx, healthCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer healthCancel()
	if healthy, _, err := p.Health(healthCtx); err != nil || !healthy {
		t.Fatalf("plugin unhealthy after load: %v", err)
	}
}

func TestPluginCancelAndTimeoutPropagation(t *testing.T) {
	p := startFakeProcess(t, "com.example.cancel", fakeBehavior{SlowOpenMs: 300})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	start := time.Now()
	_, err := p.Call(ctx, pluginapi.MethodUICall, pluginapi.UIRequest{Action: "open", EntryID: "main"})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("call error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("timeout waited for slow plugin response: %v", elapsed)
	}
	p.mu.Lock()
	leaked := len(p.pending)
	p.mu.Unlock()
	if leaked != 0 {
		t.Fatalf("pending request leaked after cancellation: %d", leaked)
	}
	healthCtx, healthCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer healthCancel()
	if healthy, _, err := p.Health(healthCtx); err != nil || !healthy {
		t.Fatalf("plugin did not recover after cancelled request: %v", err)
	}
}

func TestPluginProcessEnvironmentSanitized(t *testing.T) {
	t.Setenv("MYGO_UPDATER_PRIVATE_KEY", "updater-secret")
	t.Setenv("GITHUB_TOKEN", "github-secret")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-secret")
	t.Setenv("MTERM_TEST_HOST_PASSWORD", "host-secret")
	env := safePluginEnv()
	joined := strings.Join(env, "\n")
	for _, secret := range []string{"updater-secret", "github-secret", "agent.sock", "aws-secret", "host-secret", "MYGO_UPDATER_PRIVATE_KEY", "GITHUB_TOKEN", "SSH_AUTH_SOCK"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("plugin environment leaked %q: %s", secret, joined)
		}
	}
	p := startFakeProcess(t, "com.example.env", fakeBehavior{})
	if len(p.cmd.Args) != 1 {
		t.Fatalf("plugin process received secret-bearing argv: %v", p.cmd.Args)
	}
	if p.cmd.Dir != p.cfg.DataDir {
		t.Fatalf("plugin working directory = %q, want private data dir", p.cmd.Dir)
	}
}

func TestPluginLogRedactionAndBoundedStorage(t *testing.T) {
	p := &PluginProcess{cfg: ProcessConfig{MaxLogBytes: 600}, done: make(chan struct{})}
	for i := 0; i < 80; i++ {
		p.recordLog("password=super-secret token=abc123 Authorization: Bearer bearer-value "+strings.Repeat("x", 120), true)
	}
	logs := strings.Join(p.Logs(), "\n")
	for _, secret := range []string{"super-secret", "abc123", "bearer-value"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("plugin log leaked %q", secret)
		}
	}
	if p.logBytes > 600 || len(p.Logs()) > 80 {
		t.Fatalf("plugin log ring exceeded bounds: bytes=%d lines=%d", p.logBytes, len(p.Logs()))
	}
}

func TestPluginSupervisorCleanup(t *testing.T) {
	p := startFakeProcess(t, "com.example.cleanup", fakeBehavior{IgnoreShutdown: true})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("stop process: %v", err)
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("done channel not closed after stop")
	}
	if _, err := p.Call(context.Background(), pluginapi.MethodHealth, map[string]any{}); err == nil {
		t.Fatal("stopped process accepted a call")
	}
}

func TestPluginSupervisorStopWithCanceledContextStillKills(t *testing.T) {
	p := startFakeProcess(t, "com.example.canceledstop", fakeBehavior{IgnoreShutdown: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("force stop with canceled context: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("force stop took %v", elapsed)
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("process still running after forced stop")
	}
}

func TestPluginCancelNotificationCancelsHostRequest(t *testing.T) {
	p := &PluginProcess{hostPending: map[string]*hostRequestState{}}
	ctx, cancel := context.WithCancel(context.Background())
	p.hostPending["7"] = &hostRequestState{cancel: cancel}
	p.handleNotification(pluginapi.MethodCancel, json.RawMessage(`{"id":7,"method":"host.action.request"}`))
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("plugin.cancel with numeric request ID did not cancel host request")
	}
}

func TestPluginHostUIEventNotification(t *testing.T) {
	events := make(chan pluginapi.UIEvent, 1)
	p := &PluginProcess{cfg: ProcessConfig{OnEvent: func(event pluginapi.UIEvent) { events <- event }}}
	p.handleNotification(pluginapi.HostEventUI, json.RawMessage(`{"eventId":"ev-1","kind":"status","action":"refresh"}`))
	select {
	case event := <-events:
		if event.EventID != "ev-1" || event.Kind != "status" || event.Action != "refresh" {
			t.Fatalf("host UI event = %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("host UI event notification was not delivered")
	}
}

var _ = os.Getpid
