package app

import (
	"log"

	"github.com/egoist/mygo"

	"mterm/internal/domain/model"
)

// appTray is the small part of mygo.Tray the app owns. Tests replace the
// factory with a fake so tray lifecycle can be verified without a desktop
// session.
type appTray interface {
	Destroy()
}

func (a *app) setQuitting(v bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.quitting = v
	a.mu.Unlock()
}

func (a *app) isQuitting() bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.quitting
}

func (a *app) currentCloseBehavior() string {
	if a == nil {
		return model.CloseBehaviorQuit
	}
	if a.settings().CloseBehavior == model.CloseBehaviorTray {
		return model.CloseBehaviorTray
	}
	return model.CloseBehaviorQuit
}

// handleMainWindowClose intercepts a user close request when the configured
// behavior is minimize-to-tray. It returns true when the close was prevented.
// If the tray cannot be created, it returns false so the normal close/quits
// path remains reachable and the app never becomes invisible without a way
// back.
func (a *app) handleMainWindowClose(prevent, hide func()) bool {
	if a == nil || a.isQuitting() || a.currentCloseBehavior() != model.CloseBehaviorTray {
		return false
	}
	if !a.ensureTray() {
		log.Printf("event=tray.close fallback=quit reason=create_failed")
		return false
	}
	if prevent != nil {
		prevent()
	}
	if hide != nil {
		hide()
	}
	a.hideSettingsWindow()
	return true
}

func (a *app) syncTrayForCloseBehavior(behavior string) {
	if a == nil {
		return
	}
	if behavior == model.CloseBehaviorTray {
		if a.win != nil {
			_ = a.ensureTray()
		}
		return
	}
	a.destroyTray()
}

func (a *app) ensureTray() bool {
	if a == nil {
		return false
	}
	a.trayMu.Lock()
	if a.tray != nil {
		a.trayMu.Unlock()
		return true
	}
	factory := a.newTray
	a.trayMu.Unlock()
	if factory == nil {
		factory = func(opts mygo.TrayOptions) (appTray, error) {
			return mygo.NewTray(opts)
		}
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{ID: "mterm.show", Label: uiT1168, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.onMain(a.showMainWindow)
		}},
		mygo.Separator(),
		{ID: "mterm.quit", Label: uiT1169, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.quitFromTray()
		}},
	})
	tray, err := factory(mygo.TrayOptions{
		ID:      "mterm-main",
		Icon:    appIconPNG(),
		ToolTip: "mterm",
		Menu:    menu,
	})
	if err != nil {
		log.Printf("event=tray.create err=%v", err)
		return false
	}
	a.trayMu.Lock()
	if a.tray != nil {
		a.trayMu.Unlock()
		tray.Destroy()
		return true
	}
	a.tray = tray
	a.trayMu.Unlock()
	return true
}

func (a *app) destroyTray() {
	if a == nil {
		return
	}
	a.trayMu.Lock()
	tray := a.tray
	a.tray = nil
	a.trayMu.Unlock()
	if tray != nil {
		tray.Destroy()
	}
}

func (a *app) showMainWindow() {
	if a == nil || a.win == nil {
		return
	}
	if a.win.IsMinimized() {
		a.win.Restore()
	}
	a.win.Show()
	a.win.Focus()
}

func (a *app) quitFromTray() {
	a.setQuitting(true)
	a.destroyTray()
	if a.quitApp != nil {
		a.quitApp()
		return
	}
	mygo.App.Quit()
}
