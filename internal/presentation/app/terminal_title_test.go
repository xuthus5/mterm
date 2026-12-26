package app

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

func imageDiffBelow(a, b *image.RGBA, top int) int {
	if a.Rect != b.Rect {
		return 1
	}
	n := 0
	for y := max(top, a.Rect.Min.Y); y < a.Rect.Max.Y; y++ {
		for x := a.Rect.Min.X; x < a.Rect.Max.X; x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				n++
			}
		}
	}
	return n
}

func TestTerminalProgramTitleDoesNotReplaceSessionTitle(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	cases := []struct {
		name  string
		split bool
	}{
		{name: "single pane"},
		{name: "split pane", split: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := uiAppFixture(t)
			panes := []string{"h1"}
			if tc.split {
				panes = []string{"h1", "h1#pane.1"}
			}
			a.tabs.Set([]tabItem{{
				key: "h1", title: "web-1", status: "connected", panes: panes,
			}})
			a.tabIdx.Set(0)
			a.refreshSessionTitles()

			terminals := make(map[string]*terminal.Terminal, len(panes))
			for _, key := range panes {
				key := key
				conn := newInputRecorder()
				term, err := terminal.New(terminal.Options{
					Conn:          conn,
					NoExitMessage: true,
					NoBlink:       true,
					OnTitle:       func(title string) { a.terminalTitleChanged(key, title) },
				})
				if err != nil {
					t.Fatal(err)
				}
				terminals[key] = term
				t.Cleanup(func() { _ = term.Close() })
				a.setTerminal(key, term)
				a.setPaneStatus("h1", key, "connected", "")
				term.Feed([]byte("\x1b[44mTERMINAL-CONTENT-SENTINEL\x1b[0m\r\n"))
			}

			tt := ui.NewTester(func() { a.terminalBody() }, 900, 520)
			defer tt.Close()
			tt.Frame()
			tt.Frame()
			before := tt.Image()
			if countImageColor(before, "#0451a5") == 0 {
				t.Fatal("terminal content was not rendered before the program title update")
			}

			rev, titleRev := a.rev.Peek(), a.titleRev.Peek()
			for _, key := range panes {
				terminals[key].Feed([]byte("\x1b]2;deploy@10.0.0.10:22\x07"))
			}
			tt.Frame()
			after := tt.Image()
			if a.rev.Peek() != rev || a.titleRev.Peek() != titleRev {
				t.Fatal("program title changed the session structure or title revision")
			}
			if diff := imageDiffBelow(before, after, 0); diff != 0 {
				t.Fatalf("program title re-rendered the terminal area: %d pixels differ", diff)
			}
			if got := a.tabs.Peek()[0].title; got != "web-1" {
				t.Fatalf("tab title = %q, want session name", got)
			}
			if tc.split {
				if got := a.paneTitles["h1"]; got != "web-1" {
					t.Fatalf("left pane title = %q, want web-1", got)
				}
				if got := a.paneTitles["h1#pane.1"]; got != "web-1 #2" {
					t.Fatalf("right pane title = %q, want web-1 #2", got)
				}
				if !tt.HasExactText("web-1 #2") {
					t.Fatalf("split pane did not show numbered session name: %v", tt.Texts())
				}
				return
			}

			beforeRename := tt.Image()
			a.beginRename("h1", "web-1")
			a.renameText.Set("renamed")
			a.submitRename()
			tt.Frame()
			if got := a.tabs.Peek()[0].title; got != "renamed" {
				t.Fatalf("renamed title = %q, want renamed", got)
			}
			if diff := imageDiffBelow(beforeRename, tt.Image(), 0); diff != 0 {
				t.Fatalf("rename re-rendered the terminal area: %d pixels differ", diff)
			}
			terminals["h1"].Feed([]byte("\x1b]2;root@10.0.0.10:/srv\x07"))
			tt.Frame()
			if got := a.tabs.Peek()[0].title; got != "renamed" {
				t.Fatalf("program title replaced manual rename: %q", got)
			}
		})
	}
}

func TestDuplicateSessionTabsUseNumberedSessionNames(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", panes: []string{"h1"}}})
	a.tabIdx.Set(0)
	a.refreshSessionTitles()

	a.duplicateTab("h1")
	tabs := a.tabs.Peek()
	if len(tabs) != 2 || tabs[0].title != "web-1" || tabs[1].title != "web-1 #2" {
		t.Fatalf("duplicated tab titles = %#v, want web-1 and web-1 #2", tabs)
	}
	secondKey := tabs[1].key
	if host, ok := a.hostByKey(secondKey); !ok || host.Label() != "web-1" {
		t.Fatalf("duplicate session host = %+v, %v", host, ok)
	}

	a.duplicateTab(secondKey)
	tabs = a.tabs.Peek()
	want := []string{"web-1", "web-1 #2", "web-1 #3"}
	if len(tabs) != len(want) {
		t.Fatalf("tab count = %d, want %d", len(tabs), len(want))
	}
	for i, title := range want {
		if tabs[i].title != title {
			t.Fatalf("tab %d title = %q, want %q", i, tabs[i].title, title)
		}
		a.terminalTitleChanged(tabs[i].key, "deploy@10.0.0.10:22")
	}
	for i, title := range want {
		if tabs[i].title != title {
			t.Fatalf("program title replaced tab %d: got %q, want %q", i, tabs[i].title, title)
		}
	}

	host, ok := a.hostByKey("h1")
	if !ok {
		t.Fatal("host h1 missing")
	}
	host.Name = "prod-web"
	if _, err := a.services.Hosts.Save(host); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	want = []string{"prod-web", "prod-web #2", "prod-web #3"}
	for i, title := range want {
		if got := a.tabs.Peek()[i].title; got != title {
			t.Fatalf("tab %d title after host rename = %q, want %q", i, got, title)
		}
	}

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	defer tt.Close()
	tt.Frame()
	for _, title := range want {
		if !tt.HasExactText(title) {
			t.Fatalf("tab strip is missing %q: %v", title, tt.Texts())
		}
	}

	a.closeTab(0)
	tabs = a.tabs.Peek()
	if len(tabs) != 2 || tabs[0].title != "prod-web" || tabs[1].title != "prod-web #2" {
		t.Fatalf("titles after closing first tab = %#v", tabs)
	}
	a.beginRename(tabs[0].key, tabs[0].title)
	a.renameText.Set("prod")
	a.submitRename()
	a.refreshStore()
	tabs = a.tabs.Peek()
	if tabs[0].title != "prod" || tabs[1].title != "prod-web #2" {
		t.Fatalf("manual rename changed numbering: %#v", tabs)
	}
}

func TestSplitAndClosePaneKeepNumberedSessionTitles(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", panes: []string{"h1"}}})
	a.tabIdx.Set(0)
	key := a.splitTab("h1")
	if key != "h1#pane.1" {
		t.Fatalf("split key = %q", key)
	}
	if a.paneTitles["h1"] != "web-1" || a.paneTitles[key] != "web-1 #2" {
		t.Fatalf("split pane titles = %#v", a.paneTitles)
	}

	tt := ui.NewTester(func() { a.terminalBody() }, 900, 520)
	defer tt.Close()
	tt.Frame()
	if !tt.HasExactText("web-1") || !tt.HasExactText("web-1 #2") {
		t.Fatalf("split pane headers = %v", tt.Texts())
	}

	a.terminalTitleChanged(key, "deploy@10.0.0.10:22")
	tt.Frame()
	if a.paneTitles[key] != "web-1 #2" || !tt.HasExactText("web-1 #2") {
		t.Fatalf("program title replaced split pane title: %#v", a.paneTitles)
	}

	a.closePane(key)
	if _, ok := a.paneTitles[key]; ok {
		t.Fatalf("closed pane title leaked: %#v", a.paneTitles)
	}
	if len(a.tabs.Peek()) != 1 || a.tabs.Peek()[0].title != "web-1" {
		t.Fatalf("tabs after closing split = %#v", a.tabs.Peek())
	}
}

func TestLocalShellTabsUseNumberedSessionNames(t *testing.T) {
	a := uiAppFixture(t)
	a.tabs.Set([]tabItem{
		{key: "local-1", title: uiT245, local: true, panes: []string{"local-1"}},
		{key: "local-2", title: uiT245, local: true, panes: []string{"local-2"}},
		{key: "local-3", title: uiT245, local: true, panes: []string{"local-3"}},
	})
	a.tabIdx.Set(0)
	a.refreshSessionTitles()

	want := []string{"本地 Shell", "本地 Shell #2", "本地 Shell #3"}
	tabs := a.tabs.Peek()
	for i, title := range want {
		if tabs[i].title != title {
			t.Fatalf("local shell tab %d title = %q, want %q", i, tabs[i].title, title)
		}
	}

	a.closeTab(0)
	tabs = a.tabs.Peek()
	if len(tabs) != 2 || tabs[0].title != "本地 Shell" || tabs[1].title != "本地 Shell #2" {
		t.Fatalf("local shell titles after closing first tab = %#v", tabs)
	}
}

func TestRestoredTitlesUseSessionNamesAndPreserveManualNames(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	a.restoreSessions([]model.SessionRecord{
		{ID: "r1", HostID: "h1", Title: "deploy@10.0.0.10:22"},
		{ID: "r2", HostID: "h2", Title: "custom", ManualTitle: true},
	}, 0)
	tabs := a.tabs.Peek()
	if len(tabs) != 2 || tabs[0].title != "web-1" || tabs[1].title != "custom" {
		t.Fatalf("restored titles = %#v", tabs)
	}

	host, ok := a.hostByKey("h1")
	if !ok {
		t.Fatal("host h1 missing")
	}
	host.Name = "prod-web"
	if _, err := a.services.Hosts.Save(host); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	tabs = a.tabs.Peek()
	if tabs[0].title != "prod-web" || tabs[1].title != "custom" {
		t.Fatalf("titles after host rename = %#v", tabs)
	}
}

type countingSessionRepository struct {
	application.SessionRepository
	saves int
	last  []model.SessionRecord
}

func (r *countingSessionRepository) SaveSessions(records []model.SessionRecord, active int) error {
	r.saves++
	r.last = append([]model.SessionRecord(nil), records...)
	return r.SessionRepository.SaveSessions(records, active)
}

func TestSessionTitlePersistenceIsCoalesced(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	repo := &countingSessionRepository{SessionRepository: h.store}
	a.services.Sessions = application.NewSessionService(repo)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", panes: []string{"h1"}}})
	a.tabIdx.Set(0)

	renameHost := func(name string) {
		host, err := h.store.Host("h1")
		if err != nil {
			t.Fatal(err)
		}
		host.Name = name
		if err := h.store.PutHost(host); err != nil {
			t.Fatal(err)
		}
		a.refreshStore()
	}
	renameHost("web-a")
	renameHost("web-b")
	renameHost("web-c")
	if repo.saves != 0 {
		t.Fatalf("title updates wrote immediately: %d saves", repo.saves)
	}
	if got := a.tabs.Peek()[0].title; got != "web-c" {
		t.Fatalf("live title = %q, want web-c", got)
	}

	deadline := time.Now().Add(2 * time.Second)
	for repo.saves == 0 && time.Now().Before(deadline) {
		h.main.pump()
		time.Sleep(5 * time.Millisecond)
	}
	if repo.saves != 1 {
		t.Fatalf("coalesced saves = %d, want 1", repo.saves)
	}
	if len(repo.last) != 1 || repo.last[0].Title != "web-c" {
		t.Fatalf("persisted sessions = %+v", repo.last)
	}
	h.main.pump()
	if repo.saves != 1 {
		t.Fatalf("coalesced title wrote again: %d saves", repo.saves)
	}

	renameHost("web-d")
	staleGen := a.sessionPersistGen
	a.persistSessions()
	if repo.saves != 2 || len(repo.last) != 1 || repo.last[0].Title != "web-d" {
		t.Fatalf("immediate persist = saves:%d records:%+v", repo.saves, repo.last)
	}
	if a.sessionPersistTimer != nil {
		t.Fatal("immediate persist did not cancel the pending title timer")
	}
	a.runScheduledSessionPersist(staleGen)
	if repo.saves != 2 {
		t.Fatalf("cancelled title timer wrote again: %d saves", repo.saves)
	}
}
