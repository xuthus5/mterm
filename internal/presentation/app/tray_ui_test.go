package app

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo"

	"mterm/internal/domain/model"
)

type fakeTray struct {
	destroyed atomic.Int32
}

func (t *fakeTray) Destroy() { t.destroyed.Add(1) }

func setCloseBehaviorForTest(t *testing.T, a *app, behavior string) {
	t.Helper()
	cfg := a.settings()
	cfg.CloseBehavior = behavior
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestCloseToTrayInterceptsAndTrayMenuQuits(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	setCloseBehaviorForTest(t, a, model.CloseBehaviorTray)
	tray := &fakeTray{}
	var opts mygo.TrayOptions
	a.newTray = func(o mygo.TrayOptions) (appTray, error) {
		opts = o
		return tray, nil
	}
	var quitCalled bool
	a.quitApp = func() { quitCalled = true }

	prevented, hidden := false, false
	if !a.handleMainWindowClose(func() { prevented = true }, func() { hidden = true }) {
		t.Fatal("tray close was not intercepted")
	}
	if !prevented || !hidden {
		t.Fatalf("tray close prevent=%t hide=%t", prevented, hidden)
	}
	if opts.ID != "mterm-main" || opts.ToolTip != "mterm" || len(opts.Icon) == 0 || opts.Menu == nil {
		t.Fatalf("tray options = %+v", opts)
	}
	items := opts.Menu.Items()
	var showLabel, quitLabel string
	for _, item := range items {
		switch item.ID {
		case "mterm.show":
			showLabel = item.Label
		case "mterm.quit":
			quitLabel = item.Label
			if item.Click == nil {
				t.Fatal("tray quit item has no click handler")
			}
		}
	}
	if showLabel != uiT1168 || quitLabel != uiT1169 {
		t.Fatalf("tray labels show=%q quit=%q", showLabel, quitLabel)
	}
	for _, item := range items {
		if item.ID == "mterm.quit" {
			item.Click(nil, nil)
		}
	}
	if !quitCalled || !a.isQuitting() || tray.destroyed.Load() != 1 {
		t.Fatalf("tray quit called=%t quitting=%t destroyed=%d", quitCalled, a.isQuitting(), tray.destroyed.Load())
	}
}

func TestCloseToTrayFallsBackWhenTrayUnavailable(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	setCloseBehaviorForTest(t, a, model.CloseBehaviorTray)
	a.newTray = func(mygo.TrayOptions) (appTray, error) {
		return nil, errors.New("tray unavailable")
	}
	prevented, hidden := false, false
	if a.handleMainWindowClose(func() { prevented = true }, func() { hidden = true }) {
		t.Fatal("close was intercepted without a tray")
	}
	if prevented || hidden {
		t.Fatalf("failed tray fallback still prevented/hid: prevent=%t hide=%t", prevented, hidden)
	}
}

func TestCloseBehaviorDirectAndQuittingDoNotIntercept(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	setCloseBehaviorForTest(t, a, model.CloseBehaviorQuit)
	prevented, hidden := false, false
	if a.handleMainWindowClose(func() { prevented = true }, func() { hidden = true }) {
		t.Fatal("direct-quit behavior intercepted window close")
	}
	setCloseBehaviorForTest(t, a, model.CloseBehaviorTray)
	a.setQuitting(true)
	if a.handleMainWindowClose(func() { prevented = true }, func() { hidden = true }) {
		t.Fatal("quitting app intercepted window close")
	}
	if prevented || hidden {
		t.Fatalf("non-intercepted close still prevented/hid: prevent=%t hide=%t", prevented, hidden)
	}
}

func TestCloseBehaviorSwitchDestroysTray(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	setCloseBehaviorForTest(t, a, model.CloseBehaviorTray)
	tray := &fakeTray{}
	a.newTray = func(mygo.TrayOptions) (appTray, error) { return tray, nil }
	if !a.ensureTray() {
		t.Fatal("tray was not created")
	}
	if !a.ensureTray() || tray.destroyed.Load() != 0 {
		t.Fatal("ensureTray recreated an existing tray")
	}
	a.syncTrayForCloseBehavior(model.CloseBehaviorQuit)
	if tray.destroyed.Load() != 1 || a.tray != nil {
		t.Fatalf("switching to direct quit left tray: destroyed=%d tray=%v", tray.destroyed.Load(), a.tray)
	}
}
