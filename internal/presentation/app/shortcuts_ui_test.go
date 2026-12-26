package app

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/presentation/components/keymap"
)

func TestShortcutRecorderUpdatesSettingAndPersists(t *testing.T) {
	a, _ := newHarnessApp(t)
	a.openSettings()
	sig := ui.NewSignal(ui.KeyShortcut{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyF})
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Padding(20)).Children(func() {
			ui.ShortcutRecorder(sig).Label("终端搜索快捷键")
		})
	}, 300, 100)
	if err := tt.Click("终端搜索快捷键"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyG)
	if got := sig.Peek().Accelerator(); got != "Ctrl+Alt+G" {
		t.Fatalf("recorded shortcut = %q", got)
	}
	a.settingsForm.shortcuts[keymap.Search].Set(sig.Peek())
	saved := false
	ui.NewTester(func() {
		if !saved {
			saved = true
			a.saveSettingsForm()
		}
	}, 300, 200)
	cfg, err := a.services.Settings.Get()
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Shortcuts[keymap.Search]
	if got != "Ctrl+Alt+G" {
		t.Fatalf("persisted shortcut = %q", got)
	}
}

func TestSaveSettingsRejectsDuplicateShortcutAndFallsBack(t *testing.T) {
	a, _ := newHarnessApp(t)
	a.openSettings()
	a.settingsForm.shortcuts[keymap.Search].Set(ui.KeyShortcut{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyC})
	saved := false
	ui.NewTester(func() {
		if !saved {
			saved = true
			a.saveSettingsForm()
		}
	}, 300, 200)
	cfg, err := a.services.Settings.Get()
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Shortcuts[keymap.Search]
	if got != "Ctrl+Shift+F" {
		t.Fatalf("conflicting shortcut = %q, want fallback", got)
	}
	if cfg.Shortcuts[keymap.Copy] != "Ctrl+Shift+C" {
		t.Fatalf("copy shortcut = %q", cfg.Shortcuts[keymap.Copy])
	}
}

func TestSettingsJSONCarriesShortcutOverrides(t *testing.T) {
	a, h := newHarnessApp(t)
	s := model.DefaultSettings()
	s.Shortcuts = map[string]string{keymap.Search: "Ctrl+Alt+g"}
	if err := h.store.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	again, err := a.services.Settings.Get()
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Shortcuts[keymap.Search]; got != "Ctrl+Alt+g" {
		t.Fatalf("reloaded shortcut = %q", got)
	}
}
