package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/model"
)

func splitFixture(t *testing.T) *app {
	t.Helper()
	a := uiAppFixture(t)
	tab := tabItem{key: "h1", title: "web-1", status: "connected", panes: []string{"h1", "h1#pane.1"}, paneIdx: 0}
	a.tabs.Set([]tabItem{tab})
	a.paneW.Set(50)
	a.paneStates["h1#pane.1"] = connState{status: "disconnected", err: "演示：第二窗格等待重试"}
	return a
}

func TestSplitTabCreatesIndependentSecondPane(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "disconnected", err: "演示：等待重试"}})
	key := a.splitTab("h1")
	t.Cleanup(func() { a.cancelAttempt(key) })
	if key != "h1#pane.1" {
		t.Fatalf("split key = %q", key)
	}
	tabs := a.tabs.Peek()
	if len(tabs) != 1 || len(tabs[0].panes) != 2 {
		t.Fatalf("tabs after split = %#v", tabs)
	}
	if got := tabs[0].paneIdx; got != 1 {
		t.Fatalf("active pane = %d, want second", got)
	}
	if !a.connections().Attempting(key) {
		t.Fatal("split pane did not start a connection attempt")
	}
	a.setActivePane("h1")
	if got := a.tabs.Peek()[0].paneIdx; got != 0 {
		t.Fatalf("active pane after focus = %d, want first", got)
	}
}

func TestSplitPaneShowsHostKeyConfirmation(t *testing.T) {
	a := splitFixture(t)
	key := "h1#pane.1"
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	req := &hostKeyRequest{host: "127.0.0.1:22", key: model.HostKeyMaterial{Type: publicKey.Type(), Fingerprint: ssh.FingerprintSHA256(publicKey), Raw: publicKey.Marshal()}, tabKey: key, result: make(chan bool, 1)}
	a.mu.Lock()
	a.hostKeys[key] = req
	a.mu.Unlock()
	a.hkPrompt.Set(req)
	a.paneStates[key] = connState{status: "connecting"}

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	for _, label := range []string{uiT285, req.host, req.key.Type + "  " + req.key.Fingerprint, uiT054, uiT209} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("split pane host-key confirmation is missing %q", label)
		}
	}
	if err := tt.Click(uiT054); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-req.result:
		if !got {
			t.Fatal("host-key confirmation returned false")
		}
	default:
		t.Fatal("host-key confirmation did not submit an answer")
	}
}

func TestSplitRendersBothPanesAndPaneActions(t *testing.T) {
	a := splitFixture(t)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	for _, name := range []string{"激活左侧窗格", "激活右侧窗格", "关闭左侧窗格", "关闭右侧窗格"} {
		if _, ok := tt.Find(name); !ok {
			t.Fatalf("split view is missing %q", name)
		}
	}
	if err := tt.Click("激活右侧窗格"); err != nil {
		t.Fatal(err)
	}
	if got := a.tabs.Peek()[0].paneIdx; got != 1 {
		t.Fatalf("clicked pane = %d, want second", got)
	}
	if _, key, ok := a.currentPane(); !ok || key != "h1#pane.1" {
		t.Fatalf("current pane = %q, %v", key, ok)
	}
	if err := tt.Click("关闭右侧窗格"); err != nil {
		t.Fatal(err)
	}
	if got := len(a.tabs.Peek()[0].paneKeys()); got != 1 {
		t.Fatalf("panes after closing the right pane = %d", got)
	}
}

func TestClosingSplitTabReleasesBothPanes(t *testing.T) {
	a := splitFixture(t)
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	for _, key := range []string{"h1", "h1#pane.1"} {
		conn := newInputRecorder()
		term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
		if err != nil {
			t.Fatal(err)
		}
		a.setTerminal(key, term)
		a.services.Credentials.MemorySet(key, "secret")
		a.paneTitles[key] = "pane-title"
	}
	a.closeTab(0)
	if len(a.tabs.Peek()) != 0 {
		t.Fatalf("tabs after close = %#v", a.tabs.Peek())
	}
	for _, key := range []string{"h1", "h1#pane.1"} {
		if a.terminal(key) != nil || a.services.Credentials.MemoryGet(key) != "" || a.paneTitles[key] != "" {
			t.Fatalf("pane %s leaked state: terms=%v secret=%q title=%q", key, a.terminal(key), a.services.Credentials.MemoryGet(key), a.paneTitles[key])
		}
	}
	if _, ok := a.paneStates["h1#pane.1"]; ok {
		t.Fatal("pane state leaked after closing the tab")
	}
}

func TestClosingSecondPaneKeepsFirstTerminal(t *testing.T) {
	a := splitFixture(t)
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	conn := newInputRecorder()
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	a.setTerminal("h1", term)
	a.closePane("h1#pane.1")
	tabs := a.tabs.Peek()
	if len(tabs) != 1 || len(tabs[0].paneKeys()) != 1 || tabs[0].paneKeys()[0] != "h1" {
		t.Fatalf("tabs after closing one pane = %#v", tabs)
	}
	if a.terminal("h1") != term {
		t.Fatal("closing the second pane released the first pane's terminal")
	}
	a.closeTab(0)
}

func TestPaneReconnectStateIsIndependent(t *testing.T) {
	a := splitFixture(t)
	cfg, err := a.services.Settings.Get()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Reconnect = true
	cfg.ReconnectMax = 2
	cfg.ReconnectBaseSecs = 30
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	a.paneStates["h1#pane.1"] = connState{status: "connected", latency: 12}
	a.setTabStatus("h1", "connected", "")
	if got := a.tabState("h1").status; got != "connected" {
		t.Fatalf("first pane status = %q", got)
	}
	a.scheduleReconnect("h1#pane.1")
	defer a.stopReconnect("h1#pane.1")
	if got := a.tabState("h1").status; got != "connected" {
		t.Fatalf("second pane reconnect changed first pane to %q", got)
	}
	if got := a.tabState("h1#pane.1"); got.status != "connecting" || got.err == "" {
		t.Fatalf("second pane reconnect state = %+v", got)
	}
}

func TestPersistingSplitTabsDoesNotDuplicateRestoredTabs(t *testing.T) {
	a := splitFixture(t)
	if err := a.services.Sessions.Save([]model.SessionRecord{{ID: "h1", HostID: "h1", Title: "web-1"}}, 0); err != nil {
		t.Fatal(err)
	}
	a.persistSessions()
	records := appSessions(a)
	if len(records) != 1 {
		t.Fatalf("persisted sessions = %#v", records)
	}
}
