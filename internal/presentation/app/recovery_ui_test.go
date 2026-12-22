package app

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func TestRestoreSessionsKeepsTabsAndFocusAfterRestart(t *testing.T) {
	a := uiAppFixture(t)
	records := []model.SessionRecord{
		{ID: "s1", HostID: "h1", Title: "web-1", Status: "connected"},
		{ID: "s2", HostID: "h2", Title: "db-1", Status: "connecting"},
	}
	a.restoreSessions(records, 1)
	tabs := a.tabs.Peek()
	if len(tabs) != 2 || tabs[0].key != "h1" || tabs[1].key != "h2" {
		t.Fatalf("restored tabs = %#v", tabs)
	}
	if a.tabIdx.Peek() != 1 || a.selected.Peek() != "h2" {
		t.Fatalf("focus = idx %d selected %q", a.tabIdx.Peek(), a.selected.Peek())
	}
	for _, tab := range tabs {
		if tab.status != "disconnected" || tab.err != uiT173 {
			t.Fatalf("restored tab = %#v", tab)
		}
	}
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if !tt.Focused("") {
		_ = tt
	}
	if err := tt.Focus("重试"); err != nil {
		t.Fatalf("restored tab has no keyboard retry action: %v", err)
	}
}

func TestTransientDisconnectKeepsTerminalBufferDuringReconnect(t *testing.T) {
	a := uiAppFixture(t)
	cfg, err := a.services.Settings.Get()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Reconnect = true
	cfg.ReconnectMax = 1
	cfg.ReconnectBaseSecs = 30
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	conn := newInputRecorder()
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	term.Feed([]byte("MTERM_BUFFER_SENTINEL\r\n"))
	a.setTerminal("h1", term)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	_ = term.Close()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-term.Done():
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
	h, _ := a.hostByKey("h1")
	a.terminalEnded("h1", term, h)
	if a.terminal("h1") != term {
		t.Fatal("terminal buffer was dropped while automatic reconnect is armed")
	}
	if got := a.tabState("h1").status; got != "connecting" {
		t.Fatalf("status = %q, want connecting", got)
	}
	a.stopReconnect("h1")
	cfg.Reconnect = false
	_ = a.services.Settings.Save(cfg)
	a.setTabStatus("h1", "disconnected", "offline")
	a.terminalEnded("h1", term, h)
	if a.terminal("h1") != nil {
		t.Fatal("terminal buffer should be released when reconnect is disabled")
	}
	term.Close()
}

func TestTerminalSnapshotPreservesScreenTextAcrossReconnect(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	const sentinel = "MTERM_RECONNECT_SENTINEL"
	old, err := terminal.New(terminal.Options{Conn: newInputRecorder(), NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	old.Feed([]byte(sentinel + "\r\n"))
	snapshot := old.Snapshot()
	if len(snapshot) == 0 {
		t.Fatal("terminal snapshot is empty")
	}
	next, err := terminal.New(terminal.Options{Conn: newInputRecorder(), NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.Feed(snapshot)
	if !strings.Contains(next.Text(), sentinel) {
		t.Fatalf("new terminal text %q does not contain preserved sentinel", next.Text())
	}
}

func TestSixtyFourSessionObjectsDoNotLeakGoroutines(t *testing.T) {
	if testing.Short() {
		t.Skip("resource pressure test")
	}
	a := uiAppFixture(t)
	beforeFDs, _ := os.ReadDir("/proc/self/fd")
	before := runtime.NumGoroutine()
	hosts := make([]model.Host, 64)
	tabs := make([]tabItem, 64)
	for i := 0; i < 64; i++ {
		key := fmt.Sprintf("h-%02d", i)
		hosts[i] = model.Host{ID: key, Name: fmt.Sprintf("host-%02d", i)}
		tabs[i] = tabItem{key: key, title: hosts[i].Name}
	}
	a.hosts.Set(hosts)
	a.tabs.Set(tabs)
	a.tabIdx.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	for i := 0; i < 128; i++ {
		a.selectTab(i % len(tabs))
		tt.Frame()
	}
	runtime.GC()
	afterFDs, _ := os.ReadDir("/proc/self/fd")
	after := runtime.NumGoroutine()
	if delta := after - before; delta > 4 {
		t.Fatalf("goroutines grew by %d without sessions", delta)
	}
	if delta := len(afterFDs) - len(beforeFDs); delta > 4 {
		t.Fatalf("file descriptors grew by %d without sessions", delta)
	}
}
