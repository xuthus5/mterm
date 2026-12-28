package app

import (
	"github.com/egoist/mygo/ui"

	"mterm/internal/presentation/components/keymap"
)

// installTabShortcuts registers the browser-style tab navigation users
// expect. Each action is idempotent and leaves the terminal object intact,
// so switching tabs never reconnects or rebuilds a session.
func (a *app) installTabShortcuts() {
	values, _ := keymap.Resolve(a.settings().Shortcuts, nil)
	used := make(map[ui.KeyShortcut]bool, len(values))
	for _, b := range keymap.Defaults() {
		k := values[b.Action]
		if k.IsZero() || used[k] {
			continue
		}
		used[k] = true
		action := b.Action
		ui.Shortcut(k.Mods, k.Key, func() { a.runShortcutAction(action) })
	}
}

func (a *app) runShortcutAction(action string) {
	switch action {
	case keymap.NextTab:
		a.stepTab(1)
	case keymap.PrevTab:
		a.stepTab(-1)
	case keymap.Search:
		a.searchTerminal()
	case keymap.Copy:
		a.copyTerminalSelection()
	case keymap.Paste:
		a.pasteIntoTerminal()
	case keymap.Clear:
		a.clearActiveTerminal()
	case keymap.Split:
		a.splitCurrentTab()
	default:
		for i := 1; i <= 9; i++ {
			if action == keymap.SelectTab+string(rune('0'+i)) {
				a.selectTab(i - 1)
				return
			}
		}
	}
}

func (a *app) stepTab(delta int) {
	tabs := a.tabs.Peek()
	if len(tabs) < 2 {
		return
	}
	i := (a.tabIdx.Peek() + delta) % len(tabs)
	if i < 0 {
		i += len(tabs)
	}
	a.selectTab(i)
}

func (a *app) selectTab(i int) {
	tabs := a.tabs.Peek()
	if i < 0 || i >= len(tabs) {
		return
	}
	a.tabIdx.Set(i)
	a.selected.Set(tabs[i].key)
	a.tabScroll.ScrollTo(float32(i)*tabStep, 0)
	a.persistSessions()
	a.refreshVisibleHistory()
	if term := a.terminal(tabs[i].activePane()); term != nil {
		term.Focus()
	}
	a.syncPluginDockActivity()
}
