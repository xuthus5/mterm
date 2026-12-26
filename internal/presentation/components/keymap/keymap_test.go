package keymap

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestResolveDefaultsAndOverride(t *testing.T) {
	got, warnings := Resolve(map[string]string{Search: "Ctrl+Alt+F"}, nil)
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}
	if got[Search].Accelerator() != "Ctrl+Alt+F" {
		t.Fatalf("search = %q", got[Search].Accelerator())
	}
	if got[NextTab].Accelerator() != "Ctrl+Tab" {
		t.Fatalf("next tab = %q", got[NextTab].Accelerator())
	}
}

func TestResolveRejectsDuplicatesAndFallsBack(t *testing.T) {
	got, warnings := Resolve(map[string]string{Search: "Ctrl+Shift+C"}, nil)
	if len(warnings) == 0 || !strings.Contains(strings.Join(warnings, " "), "冲突") {
		t.Fatalf("warnings = %v", warnings)
	}
	if got[Search].Accelerator() != "Ctrl+Shift+F" {
		t.Fatalf("search did not fall back: %q", got[Search].Accelerator())
	}
	if err := Validate(map[string]string{Search: "Ctrl+Shift+C"}, nil); err == nil {
		t.Fatal("duplicate override accepted")
	}
}

func TestResolveMacroConflictAndRegistration(t *testing.T) {
	_, warnings := Resolve(nil, []string{"Ctrl+Shift+F"})
	if len(warnings) == 0 || !strings.Contains(strings.Join(warnings, " "), "宏快捷键") {
		t.Fatalf("warnings = %v", warnings)
	}
	app, _ := Resolve(nil, nil)
	binds, warnings := MacroBindings([]struct{ ID, Shortcut string }{
		{ID: "m1", Shortcut: "Ctrl+Alt+1"},
		{ID: "m2", Shortcut: "Ctrl+Shift+F"},
		{ID: "m3", Shortcut: "banana"},
	}, app)
	if _, ok := binds["m1"]; !ok {
		t.Fatal("valid macro shortcut not registered")
	}
	if _, ok := binds["m2"]; ok {
		t.Fatal("conflicting macro shortcut registered")
	}
	if len(warnings) != 2 {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestParseMacroAcceptsLegacySpace(t *testing.T) {
	k, err := ParseMacro("Ctrl 1")
	if err != nil {
		t.Fatal(err)
	}
	if k.Accelerator() != "Ctrl+1" || k == (ui.KeyShortcut{}) {
		t.Fatalf("shortcut = %#v", k)
	}
}

func TestAppShortcutConflictReportsBuiltinAction(t *testing.T) {
	k, err := ParseMacro("Ctrl+Shift+F")
	if err != nil {
		t.Fatal(err)
	}
	label, ok := AppShortcutConflict(nil, k)
	if !ok || label != "终端搜索" {
		t.Fatalf("conflict = %q, %v; want 终端搜索", label, ok)
	}
	other, _ := ParseMacro("Ctrl+Alt+1")
	if _, ok := AppShortcutConflict(nil, other); ok {
		t.Fatal("non-conflicting macro shortcut reported a built-in action")
	}
}
