package main

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/keymap"
	"mterm/internal/model"
	"mterm/internal/store"
)

func TestShortcutRecorderUpdatesSettingAndPersists(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.store = st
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
	if got := sig.Peek().Accelerator(); got != "Ctrl+Alt+g" {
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
	got := st.Settings().Shortcuts[keymap.Search]
	if got != "Ctrl+Alt+g" {
		t.Fatalf("persisted shortcut = %q", got)
	}
}

func TestSaveSettingsRejectsDuplicateShortcutAndFallsBack(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.store = st
	a.openSettings()
	a.settingsForm.shortcuts[keymap.Search].Set(ui.KeyShortcut{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyC})
	saved := false
	ui.NewTester(func() {
		if !saved {
			saved = true
			a.saveSettingsForm()
		}
	}, 300, 200)
	got := st.Settings().Shortcuts[keymap.Search]
	if got != "Ctrl+Shift+f" {
		t.Fatalf("conflicting shortcut = %q, want fallback", got)
	}
	if st.Settings().Shortcuts[keymap.Copy] != "Ctrl+Shift+c" {
		t.Fatalf("copy shortcut = %q", st.Settings().Shortcuts[keymap.Copy])
	}
}

func TestSettingsJSONCarriesShortcutOverrides(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := model.DefaultSettings()
	s.Shortcuts = map[string]string{keymap.Search: "Ctrl+Alt+g"}
	if err := st.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	again, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Settings().Shortcuts[keymap.Search]; got != "Ctrl+Alt+g" {
		t.Fatalf("reloaded shortcut = %q", got)
	}
}
