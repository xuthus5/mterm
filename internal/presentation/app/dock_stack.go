package app

import "strings"

const (
	dockModeFiles   = "files"
	dockModeHistory = "history"
	dockModeTunnel  = "tunnel"
	dockModeAI      = "ai"
	dockModePlugin  = "plugin:"
)

func dockPluginMode(pluginID string) string {
	return dockModePlugin + pluginID
}

func (a *app) ensureDockStack() {
	if a.dockStack == nil {
		a.dockStack = map[string][]string{}
	}
	if a.sessionDockMode == nil {
		a.sessionDockMode = map[string]string{}
	}
}

// dockModeAvailable reports whether a mode may remain in a pane's open stack.
// Stack membership is the source of truth for opened panels; the legacy open
// flags are kept in sync as mirrors for refresh and cleanup code.
func (a *app) dockModeAvailable(key, mode string) bool {
	switch mode {
	case dockModeFiles:
		p := a.filePanels[key]
		return p != nil && p.open
	case dockModeHistory:
		return a.historyDockOpen[key]
	case dockModeTunnel:
		return a.tunnelDockOpen[key]
	case dockModeAI:
		return a.aiDockOpen[key] && a.aiAssistantEnabled()
	default:
		if strings.HasPrefix(mode, dockModePlugin) {
			if a.plugins == nil {
				return false
			}
			return a.pluginContributionActive(strings.TrimPrefix(mode, dockModePlugin))
		}
		return false
	}
}

// normalizeDockStack prunes stale or duplicate entries and keeps
// sessionDockMode aligned with the stack top. A physically open file panel
// is represented at the bottom of the stack even if a test or legacy path set
// its open flag directly.
func (a *app) normalizeDockStack(key string) []string {
	if a == nil || key == "" {
		return nil
	}
	a.ensureDockStack()
	stack := a.dockStack[key]
	hasFiles := false
	for _, mode := range stack {
		if mode == dockModeFiles {
			hasFiles = true
			break
		}
	}
	if p := a.filePanels[key]; p != nil && p.open && !hasFiles {
		stack = append([]string{dockModeFiles}, stack...)
	}
	if len(stack) == 0 {
		delete(a.dockStack, key)
		delete(a.sessionDockMode, key)
		return nil
	}
	kept := make([]string, 0, len(stack))
	seen := make(map[string]bool, len(stack))
	for _, mode := range stack {
		if seen[mode] || !a.dockModeAvailable(key, mode) {
			continue
		}
		seen[mode] = true
		kept = append(kept, mode)
	}
	if len(kept) == 0 {
		delete(a.dockStack, key)
		delete(a.sessionDockMode, key)
		return nil
	}
	a.dockStack[key] = kept
	a.sessionDockMode[key] = kept[len(kept)-1]
	return kept
}

// pushDockMode activates mode for key. Re-activating an already open mode
// moves it to the top without duplicating it.
func (a *app) pushDockMode(key, mode string) {
	if a == nil || key == "" || mode == "" {
		return
	}
	a.ensureDockStack()
	stack := a.normalizeDockStack(key)
	next := make([]string, 0, len(stack)+1)
	for _, existing := range stack {
		if existing != mode {
			next = append(next, existing)
		}
	}
	next = append(next, mode)
	a.dockStack[key] = next
	a.sessionDockMode[key] = mode
	a.touchFilePanelLayout()
}

// removeDockMode closes only the requested mode. If it was the top of the
// stack the previous explicitly opened panel becomes current; otherwise the
// currently visible panel is unchanged. The stack remains independent of
// feature enablement, so closing one panel never opens unrelated panels.
func (a *app) removeDockMode(key, mode string) bool {
	if a == nil || key == "" || mode == "" {
		return false
	}
	a.ensureDockStack()
	switch mode {
	case dockModeFiles:
		if p := a.filePanels[key]; p != nil {
			p.open = false
		}
	case dockModeHistory:
		delete(a.historyDockOpen, key)
	case dockModeTunnel:
		delete(a.tunnelDockOpen, key)
	case dockModeAI:
		delete(a.aiDockOpen, key)
	}
	stack := a.dockStack[key]
	kept := stack[:0]
	removed := false
	for _, existing := range stack {
		if existing == mode {
			removed = true
			continue
		}
		kept = append(kept, existing)
	}
	if len(kept) == 0 {
		delete(a.dockStack, key)
	} else {
		a.dockStack[key] = append([]string(nil), kept...)
	}
	a.normalizeDockStack(key)
	a.touchFilePanelLayout()
	return removed
}

func (a *app) dockModeInStack(key, mode string) bool {
	for _, existing := range a.dockStack[key] {
		if existing == mode {
			return true
		}
	}
	return false
}

func (a *app) closeCurrentDock(key string) {
	mode := a.activeDockMode(key)
	if mode == "" {
		return
	}
	switch {
	case strings.HasPrefix(mode, dockModePlugin):
		a.closePluginDock(key)
	case mode == dockModeTunnel:
		a.closeTunnelDock(key)
	case mode == dockModeHistory:
		a.closeHistoryDock(key)
	case mode == dockModeAI:
		a.closeAIDock(key)
	case mode == dockModeFiles:
		a.hideFilePanel(key)
	}
}
