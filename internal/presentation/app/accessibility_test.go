package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func TestReduceMotionSettingMapsToMyGoMotion(t *testing.T) {
	a, h := newHarnessApp(t)
	s := model.DefaultSettings()
	s.ReduceMotion = true
	if err := h.store.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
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
	a, _ := newHarnessApp(t)
	reduced := false
	ui.NewTesterWith(func() {
		a.applyTheme()
		reduced = ui.Current().Preferences().ReduceMotion
	}, 320, 200, ui.TesterOptions{ReduceMotion: true})
	if !reduced {
		t.Fatal("MotionSystem must follow the desktop's reduced-motion preference")
	}
}
