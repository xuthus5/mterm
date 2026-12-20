package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestLocalShellButtonOpensTerminalTabDirectly(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	a := uiAppFixture(t)
	t.Setenv("SHELL", "/bin/sh")
	before := len(a.tabs.Peek())
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	if err := tt.Click(uiT246); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	tabs := a.tabs.Peek()
	if len(tabs) != before+1 {
		t.Fatalf("tabs after local shell button = %d, want %d", len(tabs), before+1)
	}
	tab := tabs[len(tabs)-1]
	if !tab.local {
		t.Fatal("local shell did not open as a local terminal tab")
	}
	if a.tabIdx.Peek() != len(tabs)-1 {
		t.Fatalf("active tab = %d, want local shell tab %d", a.tabIdx.Peek(), len(tabs)-1)
	}
	if a.terminal(tab.key) == nil {
		t.Fatal("local shell terminal was not attached to the tab")
	}
	if _, ok := tt.Find("Terminal"); !ok {
		t.Fatal("local shell tab does not render the terminal view directly")
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			t.Fatalf("local shell button opened a dialog instead of a terminal tab: %+v", info)
		}
	}
	a.closeTabByKey(tab.key)
	if _, ok := a.tabByKey(tab.key); ok {
		t.Fatal("closing the local shell tab did not remove the tab")
	}
	if a.terminal(tab.key) != nil {
		t.Fatal("closing the local shell tab did not release the terminal")
	}
}

func TestLocalShellButtonCreatesIndependentTerminals(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	a := uiAppFixture(t)
	t.Setenv("SHELL", "/bin/sh")
	before := len(a.tabs.Peek())
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	clickLocalShell := func() {
		bounds, ok := topToolbarBounds(tt, uiT246)
		if !ok {
			t.Fatal("top toolbar is missing the local shell button")
		}
		tt.ClickAt(bounds.Center())
		tt.Frame()
	}

	clickLocalShell()
	first := a.tabs.Peek()[len(a.tabs.Peek())-1]
	clickLocalShell()
	tabs := a.tabs.Peek()
	if len(tabs) != before+2 {
		t.Fatalf("tabs after two local shell clicks = %d, want %d", len(tabs), before+2)
	}
	second := tabs[len(tabs)-1]
	if first.key == second.key {
		t.Fatalf("both local shell clicks reused tab key %q", first.key)
	}
	if a.terminal(first.key) == nil || a.terminal(second.key) == nil {
		t.Fatal("local shell clicks did not open independent terminal processes")
	}
	if a.terminal(first.key) == a.terminal(second.key) {
		t.Fatal("local shell clicks shared one terminal instance")
	}
	t.Cleanup(func() {
		a.closeTabByKey(second.key)
		a.closeTabByKey(first.key)
	})
}

func TestLocalShellRunsInNativePTYFromTab(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	a := uiAppFixture(t)
	t.Setenv("SHELL", "/bin/sh")
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if err := tt.Click(uiT246); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	tabs := a.tabs.Peek()
	tab := tabs[len(tabs)-1]
	term := a.termFor(tab.key)
	if term == nil {
		t.Fatal("local shell terminal did not start")
	}
	t.Cleanup(func() { a.closeTabByKey(tab.key) })
	term.Focus()
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatalf("local terminal did not take focus; texts: %v", tt.Texts())
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && strings.TrimSpace(term.Text()) == "" {
		select {
		case <-term.Done():
			t.Fatalf("local shell exited before showing a prompt (code %d)", term.ExitCode())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.TrimSpace(term.Text()) == "" {
		t.Fatal("local shell did not produce a prompt")
	}
	tt.Type("printf 'MTERM_%s' LOCAL_PTY_OK")
	tt.Key(0, ui.KeyEnter)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(term.Text(), "MTERM_LOCAL_PTY_OK") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("local shell did not prove an interactive PTY; screen:\n%s", term.Text())
}
