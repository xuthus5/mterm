package app

import (
	"log"
	"strings"

	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
	"mterm/internal/presentation/components/keymap"
)

// refreshMacroBindings snapshots the current macro shortcuts for terminal
// OnKey dispatch. Macro shortcuts are terminal-only and are intentionally not
// registered as window Shortcuts, so fields and non-terminal pages keep their
// normal keyboard behavior.
func (a *app) refreshMacroBindings() {
	if a == nil || a.services == nil || a.services.Macros == nil {
		return
	}
	items, err := a.services.Macros.List()
	if err != nil {
		log.Printf("load macro shortcuts: %v", err)
		return
	}
	if items == nil {
		items = []model.Macro{}
	}
	a.macroList.Set(append([]model.Macro(nil), items...))
	a.refreshMacroGroups()
	next := make(map[ui.KeyShortcut]model.Macro, len(items))
	for _, item := range items {
		if strings.TrimSpace(item.Command) == "" {
			continue
		}
		key, err := keymap.ParseMacro(item.Shortcut)
		if err != nil || key.IsZero() {
			continue
		}
		if _, exists := next[key]; exists {
			continue
		}
		next[key] = item
	}
	a.mu.Lock()
	a.macroKeys = next
	a.mu.Unlock()
}

// handleMacroTerminalKey runs before terminal keybinds and the remote shell.
// Returning true consumes the key so the terminal never receives it.
func (a *app) handleMacroTerminalKey(event application.TerminalKeyEvent) bool {
	if a == nil {
		return false
	}
	key := ui.KeyShortcut{Mods: ui.Modifiers(event.Modifiers), Key: ui.Key(event.Key)}
	a.mu.Lock()
	macro, ok := a.macroKeys[key]
	a.mu.Unlock()
	if !ok || strings.TrimSpace(macro.Command) == "" {
		return false
	}
	a.confirmMacroRun(macro.Command)
	return true
}
