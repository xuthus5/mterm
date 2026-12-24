package app

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func TestMacroSidebarStartsEmptyWithoutPresetCommands(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(2)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()

	for _, preset := range []string{
		"查看容器状态", "Nginx 日志", "磁盘使用率", "实时应用日志",
		"docker compose ps", "journalctl -u nginx", "df -h", "tail -f /var/log/app.log",
	} {
		if _, ok := tt.Find(preset); ok {
			t.Fatalf("fresh macro sidebar still shows preset %q", preset)
		}
	}
	if _, ok := tt.Find(uiT228); !ok {
		t.Fatal("macro sidebar is missing the new-macro action")
	}
	macros, err := a.services.Macros.List()
	if err != nil || len(macros) != 0 {
		t.Fatalf("fresh macro list = %#v, %v; want empty", macros, err)
	}
	a.openMacroForm("")
	if a.macroName.Peek() != "" || a.macroCommand.Peek() != "" || !a.macroShortcut.Peek().IsZero() {
		t.Fatalf("new macro form has preset values: name=%q command=%q shortcut=%q",
			a.macroName.Peek(), a.macroCommand.Peek(), a.macroShortcut.Peek().Accelerator())
	}
}

func TestLegacyDefaultMacrosPurgeKeepsUserMacros(t *testing.T) {
	a := uiAppFixture(t)
	if err := a.services.Macros.Replace([]model.Macro{
		{ID: "builtin-1", Name: "查看容器状态", Command: "docker compose ps", Shortcut: "Ctrl+Alt+1", Scope: "session"},
		{ID: "builtin-2", Name: "Nginx 日志", Command: "journalctl -u nginx -n 50 --no-pager", Shortcut: "Ctrl+Alt+2", Scope: "session"},
		{ID: "builtin-3", Name: "磁盘使用率", Command: "df -h", Shortcut: "Ctrl+Alt+3", Scope: "session"},
		{ID: "builtin-4", Name: "实时应用日志", Command: "tail -f /var/log/app.log", Shortcut: "Ctrl+Alt+4", Scope: "session"},
		{ID: "builtin-custom", Name: "用户宏", Command: "ls -la", Scope: "session"},
		{ID: "builtin-4-edited", Name: "已编辑", Command: "echo kept", Scope: "session"},
	}); err != nil {
		t.Fatal(err)
	}
	a.purgeLegacyDefaultMacros()
	macros, err := a.services.Macros.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(macros) != 2 || macros[0].ID != "builtin-custom" || macros[1].ID != "builtin-4-edited" {
		t.Fatalf("macros after legacy purge = %#v", macros)
	}
}

func TestMacroDialogWarnsWhenShortcutOverridesBuiltin(t *testing.T) {
	a := uiAppFixture(t)
	a.openMacroForm("")
	a.macroName.Set("search-ls")
	a.macroCommand.Set("ls")
	a.macroShortcut.Set(ui.KeyShortcut{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyF})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	if _, ok := tt.Find(fmt.Sprintf(uiT790, "终端搜索")); !ok {
		t.Fatal("macro dialog did not warn about an overridden built-in shortcut")
	}
}

func TestMacroCommandSupportsMultilineAndDragResize(t *testing.T) {
	a := uiAppFixture(t)
	a.openMacroForm("")
	a.macroName.Set("multi-line")
	tt := ui.NewTester(func() { a.macroDialog() }, 900, 700)
	tt.Frame()
	defer tt.Close()

	command, ok := tt.AccessByRole(ui.RoleTextField, uiT111)
	if !ok {
		t.Fatal("macro command text area is missing")
	}
	tt.ClickAt(command.Bounds.Center())
	tt.Type("echo first")
	tt.Key(0, ui.KeyEnter)
	tt.Type("echo second")
	if got := a.macroCommand.Peek(); got != "echo first\necho second" {
		t.Fatalf("macro command after Enter = %q", got)
	}

	grip, ok := tt.AccessByRole(ui.RoleSplitter, uiT1236)
	if !ok {
		t.Fatal("macro command resize grip is missing")
	}
	before := a.macroCommandHeight.Peek()
	point := grip.Bounds.Center()
	tt.Drag(point, ui.Point{X: point.X, Y: point.Y + 32})
	if got, want := a.macroCommandHeight.Peek(), before+32; got != want {
		t.Fatalf("macro command height after drag = %.0f, want %.0f", got, want)
	}

	a.saveMacroForm()
	items, err := a.services.Macros.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Command != "echo first\necho second" {
		t.Fatalf("saved multiline macro = %#v", items)
	}
}

func TestMacroSidebarRefreshesImmediatelyAfterCreateEditDelete(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(2)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()

	a.openMacroForm("")
	a.macroName.Set("即时刷新")
	a.macroCommand.Set("echo one")
	a.macroShortcut.Set(ui.KeyShortcut{Mods: ui.Ctrl | ui.Alt, Key: ui.Key1})
	a.saveMacroForm()
	tt.Frame()
	if _, ok := tt.Find("即时刷新"); !ok {
		t.Fatal("new macro did not appear in the sidebar immediately")
	}

	items, err := a.services.Macros.List()
	if err != nil || len(items) != 1 {
		t.Fatalf("macros = %#v, %v", items, err)
	}
	a.openMacroForm(items[0].ID)
	a.macroName.Set("已更新宏")
	a.macroCommand.Set("echo two")
	a.saveMacroForm()
	tt.Frame()
	if _, ok := tt.Find("已更新宏"); !ok {
		t.Fatal("edited macro did not appear in the sidebar immediately")
	}
	if _, ok := tt.Find("即时刷新"); ok {
		t.Fatal("old macro name remained in the sidebar after edit")
	}

	a.removeMacro(items[0].ID)
	tt.Frame()
	if _, ok := tt.Find("已更新宏"); ok {
		t.Fatal("deleted macro remained in the sidebar immediately")
	}
}

func TestMacroShortcutRecorderCapturesAndValidatesKeyboardInput(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(2)
	a.openMacroForm("")
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	if err := tt.Click(uiT186); err != nil {
		t.Fatalf("shortcut recorder field is not clickable: %v", err)
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.Key1)
	tt.Frame()
	if got := a.macroShortcut.Peek().Accelerator(); got != "Ctrl+Alt+1" {
		t.Fatalf("recorded shortcut = %q, want Ctrl+Alt+1", got)
	}
	a.macroName.Set("录制宏")
	a.macroCommand.Set("echo recorded")
	a.saveMacroForm()
	items, err := a.services.Macros.List()
	if err != nil || len(items) != 1 || items[0].Shortcut != "Ctrl+Alt+1" {
		t.Fatalf("saved macro = %#v, %v", items, err)
	}

	a.openMacroForm("")
	tt.Frame()
	if err := tt.Click(uiT186); err != nil {
		t.Fatalf("shortcut recorder field is not clickable: %v", err)
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.Key1)
	tt.Frame()
	if !a.macroShortcut.Peek().IsZero() {
		t.Fatalf("duplicate macro shortcut was accepted: %q", a.macroShortcut.Peek().Accelerator())
	}
}
