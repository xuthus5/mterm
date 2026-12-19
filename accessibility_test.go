package main

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/model"
	"mterm/internal/store"
)

func TestReduceMotionSettingMapsToMyGoMotion(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := model.DefaultSettings()
	s.ReduceMotion = true
	if err := st.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.store = st
	reduced := false
	ui.NewTester(func() {
		a.applyTheme()
		reduced = ui.Current().Preferences().ReduceMotion
	}, 320, 200)
	if !reduced {
		t.Fatal("ReduceMotion setting did not reach MyGo Preferences")
	}
}

func TestReduceMotionOffFollowsDesktopPreference(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.store = st
	reduced := false
	ui.NewTesterWith(func() {
		a.applyTheme()
		reduced = ui.Current().Preferences().ReduceMotion
	}, 320, 200, ui.TesterOptions{ReduceMotion: true})
	if !reduced {
		t.Fatal("MotionSystem must follow the desktop's reduced-motion preference")
	}
}
