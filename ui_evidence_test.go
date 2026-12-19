package main

import (
	"bytes"
	"fmt"
	"image"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/history"
	"mterm/internal/macro"
	"mterm/internal/model"
	"mterm/internal/store"
)

func uiAppFixture(t *testing.T) *app {
	t.Helper()
	a := newApp()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	a.store = st
	a.historyStore = history.New(filepath.Join(dir, "history.json"), 100)
	a.winW.Set(1280)
	a.winH.Set(800)
	hosts := []model.Host{
		{ID: "h1", Name: "web-1", Addr: "127.0.0.1", Port: 1, User: "deploy"},
		{ID: "h2", Name: "db-1", Addr: "127.0.0.2", Port: 1, User: "deploy"},
	}
	for _, h := range hosts {
		if _, err := st.AddHost(h); err != nil {
			t.Fatal(err)
		}
	}
	a.refreshStore()
	a.nav.Set(1)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1"}, {key: "h2", title: "db-1"}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	return a
}

func TestKeyboardOnlySearchTabsAndNewSession(t *testing.T) {
	a := uiAppFixture(t)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if err := tt.Focus("搜索会话"); err != nil {
		t.Fatal(err)
	}
	tt.Type("web")
	if got := a.query.Peek(); got != "web" {
		t.Fatalf("search query = %q", got)
	}
	tt.Key(ui.Ctrl, ui.KeyTab)
	if got := a.tabIdx.Peek(); got != 1 {
		t.Fatalf("active tab = %d, want 1", got)
	}
	if err := tt.Focus("web-1"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	if got := a.tabIdx.Peek(); got != 0 {
		t.Fatalf("keyboard-activated tree row left active tab = %d, want 0", got)
	}
	if err := tt.Focus("关闭 web-1"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	if got := len(a.tabs.Peek()); got != 1 {
		t.Fatalf("tabs after keyboard close = %d", got)
	}
	if err := tt.Focus("新建会话"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	if !a.form.open.Peek() {
		t.Fatal("keyboard activation did not open the new-session form")
	}
}

func TestFocusRingChangesPixelsAndControlsAreNamed(t *testing.T) {
	a := uiAppFixture(t)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	before := tt.Image()
	if err := tt.Focus("搜索会话"); err != nil {
		t.Fatal(err)
	}
	if !tt.Focused("搜索会话") {
		t.Fatal("search field did not take keyboard focus")
	}
	after := tt.Image()
	if imageDiff(before, after) == 0 {
		t.Fatal("focusing the search field did not visibly change pixels")
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "" {
			t.Fatalf("unnamed button at %+v", info.Bounds)
		}
	}
}

func imageDiff(a, b *image.RGBA) int {
	if a.Rect != b.Rect {
		return 1
	}
	n := 0
	for i := 0; i < len(a.Pix) && i < len(b.Pix); i += 4 {
		if !bytes.Equal(a.Pix[i:i+4], b.Pix[i:i+4]) {
			n++
		}
	}
	return n
}

func TestOverviewKeyCountUsesRealInventory(t *testing.T) {
	a := uiAppFixture(t)
	a.keyVault.dir = t.TempDir()
	for _, p := range []string{"/home/u/.ssh/id_a", "/home/u/.ssh/id_b"} {
		if _, err := a.store.PutIdentity(model.Identity{Name: fmt.Sprint("key-", p[len(p)-1:]), Path: p}); err != nil {
			t.Fatal(err)
		}
	}
	if got := a.keyCount(); got != 2 {
		t.Fatalf("overview key count = %d, want 2", got)
	}
}

func TestMacroModeKeepsTerminalWorkspaceWithoutBatchPage(t *testing.T) {
	a := uiAppFixture(t)
	a.macroMgr = macro.New([]model.Macro{{ID: "m1", Name: "查看磁盘", Command: "df -h", Scope: "session"}})
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "disconnected", err: uiT173}})
	a.nav.Set(2)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	if _, ok := tt.Find(uiT389); !ok {
		t.Fatal("macro mode does not keep the terminal workspace")
	}
	if _, ok := tt.Find("查看磁盘"); !ok {
		t.Fatal("macro mode does not keep the sidebar macro list")
	}
	if _, ok := tt.Find("批量操作"); ok {
		t.Fatal("macro mode still renders batch operations")
	}
	if _, ok := tt.Find("宏与快捷命令"); ok {
		t.Fatal("macro mode still renders the standalone macro page")
	}
}
