package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
)

func TestMacroShortcutRunsInTerminalBeforeTerminalInput(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	a := uiAppFixture(t)
	if _, err := a.services.Macros.Upsert("m1", model.Macro{
		Name: "macro", Command: "echo macro-ok", Shortcut: "Ctrl+Shift+F", Scope: "session",
	}); err != nil {
		t.Fatal(err)
	}
	a.refreshMacroBindings()

	conn := newInputRecorder()
	created, err := (testTerminalPort{}).Create(application.TerminalSpec{
		Key: "h1", Conn: conn, Settings: model.DefaultSettings(), NoExitMessage: true,
		OnKey: a.handleMacroTerminalKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	term := created.(*terminal.Terminal)
	defer term.Close()
	a.setTerminal("h1", term)
	a.setPaneStatus("h1", "h1", "connected", "")
	term.Focus()

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatal("terminal did not take focus")
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyF)
	waitInput(t, conn, "echo macro-ok\n")
	if a.searchOpen.Peek() {
		t.Fatal("macro shortcut did not take priority over terminal search")
	}
}

func TestMacroShortcutBindingRefreshesAfterSaveAndUpdate(t *testing.T) {
	a := uiAppFixture(t)
	term := fakes.NewTerminal()
	a.setTerminal("h1", term)
	a.macroEditID = ""
	a.macroName.Set("echo")
	a.macroCommand.Set("echo updated")
	a.macroShortcut.Set(ui.KeyShortcut{Mods: ui.Ctrl | ui.Alt, Key: ui.Key1})
	a.saveMacroForm()

	if !a.handleMacroTerminalKey(application.TerminalKeyEvent{Key: uint32(ui.Key1), Modifiers: uint32(ui.Ctrl | ui.Alt)}) {
		t.Fatal("new macro shortcut was not active after save")
	}
	if got := string(term.Input); !strings.Contains(got, "echo updated\n") {
		t.Fatalf("macro input = %q", got)
	}

	items, err := a.services.Macros.List()
	if err != nil || len(items) != 1 {
		t.Fatalf("macros = %#v, %v", items, err)
	}
	if _, err := a.services.Macros.Upsert(items[0].ID, model.Macro{
		Name: items[0].Name, Command: items[0].Command, Shortcut: "Ctrl+Alt+2", Scope: "session",
	}); err != nil {
		t.Fatal(err)
	}
	a.refreshMacroBindings()
	if a.handleMacroTerminalKey(application.TerminalKeyEvent{Key: uint32(ui.Key1), Modifiers: uint32(ui.Ctrl | ui.Alt)}) {
		t.Fatal("old macro shortcut stayed active after update")
	}
	if !a.handleMacroTerminalKey(application.TerminalKeyEvent{Key: uint32(ui.Key2), Modifiers: uint32(ui.Ctrl | ui.Alt)}) {
		t.Fatal("updated macro shortcut is not active")
	}
}

func TestDangerousMacroShortcutWaitsForConfirmation(t *testing.T) {
	a := uiAppFixture(t)
	a.setTerminal("h1", fakes.NewTerminal())
	if _, err := a.services.Macros.Upsert("danger", model.Macro{
		Name: "danger", Command: "rm -rf /", Shortcut: "Ctrl+Alt+3", Scope: "session",
	}); err != nil {
		t.Fatal(err)
	}
	a.refreshMacroBindings()
	if !a.handleMacroTerminalKey(application.TerminalKeyEvent{Key: uint32(ui.Key3), Modifiers: uint32(ui.Ctrl | ui.Alt)}) {
		t.Fatal("dangerous macro shortcut was not consumed")
	}
	if !a.macroConfirm.Peek() || a.macroConfirmCmd != "rm -rf /" {
		t.Fatalf("dangerous macro confirmation = open:%v command:%q", a.macroConfirm.Peek(), a.macroConfirmCmd)
	}
}

func TestMacroClickRefocusesActiveTerminal(t *testing.T) {
	a := uiAppFixture(t)
	term, conn := terminalInputFixture(t)
	defer term.Close()
	a.setTerminal("h1", term)
	a.setPaneStatus("h1", "h1", "connected", "")
	if _, err := a.services.Macros.Upsert("", model.Macro{
		Name: "focus-macro", Command: "echo focus-macro", Scope: "session",
	}); err != nil {
		t.Fatal(err)
	}
	a.refreshMacroBindings()
	a.nav.Set(2)
	term.Focus()

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatal("terminal did not start focused")
	}
	if err := tt.Click("focus-macro"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatal("clicking a macro did not return focus to the terminal")
	}
	waitInput(t, conn, "echo focus-macro\n")
}

func TestDangerousMacroConfirmationRefocusesActiveTerminal(t *testing.T) {
	a := uiAppFixture(t)
	term, conn := terminalInputFixture(t)
	defer term.Close()
	a.setTerminal("h1", term)
	a.setPaneStatus("h1", "h1", "connected", "")
	if _, err := a.services.Macros.Upsert("", model.Macro{
		Name: "danger-focus", Command: "rm -rf /", Scope: "session",
	}); err != nil {
		t.Fatal(err)
	}
	a.refreshMacroBindings()
	a.nav.Set(2)
	term.Focus()

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	if err := tt.Click("danger-focus"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.macroConfirm.Peek() {
		t.Fatal("dangerous macro did not open confirmation")
	}
	if err := tt.Click(uiT042); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.macroConfirm.Peek() {
		t.Fatal("dangerous macro confirmation did not close")
	}
	if !tt.Focused("Terminal") {
		t.Fatal("confirming a dangerous macro did not return focus to the terminal")
	}
	waitInput(t, conn, "rm -rf /\n")
}
