// Package keymap owns the user-customizable application shortcuts. It
// keeps parsing and conflict checks independent of the window so settings
// can reject a bad map before it is persisted.
package keymap

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	NextTab   = "tab.next"
	PrevTab   = "tab.prev"
	Search    = "terminal.search"
	Copy      = "terminal.copy"
	Paste     = "terminal.paste"
	Clear     = "terminal.clear"
	Split     = "terminal.split"
	SelectTab = "tab.select."
)

// Binding is one named action and its default accelerator.
type Binding struct {
	Action   string
	Label    string
	Default  string
	Recorder bool
}

// Defaults returns the fixed order used by settings and registration.
func Defaults() []Binding {
	out := []Binding{
		{Action: NextTab, Label: "下一个标签", Default: "Ctrl+Tab", Recorder: true},
		{Action: PrevTab, Label: "上一个标签", Default: "Ctrl+Shift+Tab", Recorder: true},
		{Action: Search, Label: "终端搜索", Default: "Ctrl+Shift+F", Recorder: true},
		{Action: Copy, Label: "复制终端选区", Default: "Ctrl+Shift+C", Recorder: true},
		{Action: Paste, Label: "粘贴到终端", Default: "Ctrl+Shift+V", Recorder: true},
		{Action: Clear, Label: "清空终端", Default: "Ctrl+Shift+L", Recorder: true},
		{Action: Split, Label: "向右分屏", Default: "Ctrl+Shift+D", Recorder: true},
	}
	for i := 1; i <= 9; i++ {
		out = append(out, Binding{Action: SelectTab + fmt.Sprint(i), Label: fmt.Sprintf("切换到标签 %d", i), Default: fmt.Sprintf("Ctrl+%d", i)})
	}
	return out
}

// Resolve merges overrides over defaults, parses every accelerator and
// rejects duplicates across application actions and macro shortcuts.
func Resolve(overrides map[string]string, macroShortcuts []string) (map[string]ui.KeyShortcut, []string) {
	out := make(map[string]ui.KeyShortcut, len(Defaults()))
	defaults := make(map[string]ui.KeyShortcut, len(Defaults()))
	reserved := make(map[ui.KeyShortcut]string, len(Defaults()))
	for _, b := range Defaults() {
		k, err := ui.ParseKeyShortcut(b.Default)
		if err == nil && !k.IsZero() {
			defaults[b.Action] = k
			reserved[k] = b.Action
		}
	}
	used := map[ui.KeyShortcut]string{}
	overrideSeen := map[ui.KeyShortcut]string{}
	var warnings []string
	for _, b := range Defaults() {
		raw := b.Default
		overridden := false
		if v, ok := overrides[b.Action]; ok {
			raw = strings.TrimSpace(v)
			overridden = true
		}
		k, err := ui.ParseKeyShortcut(raw)
		if err != nil || k.IsZero() {
			warnings = append(warnings, fmt.Sprintf("%s 使用默认值", b.Label))
			k = defaults[b.Action]
			overridden = false
		}
		if overridden {
			if other := reserved[k]; other != "" && other != b.Action {
				warnings = append(warnings, fmt.Sprintf("%s 与 %s 冲突，使用默认值", b.Label, other))
				k = defaults[b.Action]
			} else if other := overrideSeen[k]; other != "" && other != b.Action {
				warnings = append(warnings, fmt.Sprintf("%s 与 %s 冲突，使用默认值", b.Label, other))
				k = defaults[b.Action]
			} else {
				overrideSeen[k] = b.Action
			}
		}
		if prior, ok := used[k]; ok {
			warnings = append(warnings, fmt.Sprintf("%s 与 %s 冲突，使用默认值", b.Label, prior))
			k = defaults[b.Action]
		}
		if prior, ok := used[k]; ok && prior != b.Action {
			warnings = append(warnings, fmt.Sprintf("%s 的默认快捷键仍冲突", b.Label))
			continue
		}
		used[k] = b.Action
		out[b.Action] = k
	}
	for _, raw := range macroShortcuts {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		k, err := parseMacro(raw)
		if err != nil {
			warnings = append(warnings, "宏快捷键无法解析："+raw)
			continue
		}
		if action, ok := used[k]; ok {
			warnings = append(warnings, fmt.Sprintf("宏快捷键 %s 与 %s 冲突", raw, action))
		}
	}
	return out, warnings
}

// MacroBindings returns the macro shortcuts that do not collide with the
// resolved application shortcuts. A macro whose text cannot be parsed or
// collides is left unregistered and reported.
func MacroBindings(macros []struct{ ID, Shortcut string }, app map[string]ui.KeyShortcut) (map[string]ui.KeyShortcut, []string) {
	used := map[ui.KeyShortcut]string{}
	for action, k := range app {
		used[k] = action
	}
	out := map[string]ui.KeyShortcut{}
	var warnings []string
	for _, m := range macros {
		if strings.TrimSpace(m.Shortcut) == "" {
			continue
		}
		k, err := parseMacro(m.Shortcut)
		if err != nil || k.IsZero() {
			warnings = append(warnings, "宏快捷键无法解析："+m.Shortcut)
			continue
		}
		if action, ok := used[k]; ok {
			warnings = append(warnings, fmt.Sprintf("宏 %s 的快捷键 %s 与 %s 冲突", m.ID, m.Shortcut, action))
			continue
		}
		used[k] = m.ID
		out[m.ID] = k
	}
	return out, warnings
}

// AppShortcutConflict reports the built-in action currently using shortcut.
func AppShortcutConflict(overrides map[string]string, shortcut ui.KeyShortcut) (string, bool) {
	if shortcut.IsZero() {
		return "", false
	}
	values, _ := Resolve(overrides, nil)
	for _, binding := range Defaults() {
		if values[binding.Action] == shortcut {
			return binding.Label, true
		}
	}
	return "", false
}

// Validate returns a non-nil error when Resolve had to reject a shortcut.
func Validate(overrides map[string]string, macroShortcuts []string) error {
	_, warnings := Resolve(overrides, macroShortcuts)
	if len(warnings) == 0 {
		return nil
	}
	return fmt.Errorf("快捷键配置有冲突：%s", strings.Join(warnings, "；"))
}

// ParseMacro reads the display form used by existing macro records, such
// as "Ctrl+1" and the older "Ctrl 1".
func ParseMacro(raw string) (ui.KeyShortcut, error) { return parseMacro(raw) }

func parseMacro(raw string) (ui.KeyShortcut, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ui.KeyShortcut{}, nil
	}
	if !strings.Contains(raw, "+") && strings.Contains(raw, " ") {
		raw = strings.Join(strings.Fields(raw), "+")
	}
	return ui.ParseKeyShortcut(raw)
}

// Overrides converts resolved values back to the accelerator strings the
// settings file stores. It is sorted by action for stable JSON output.
func Overrides(values map[string]ui.KeyShortcut) map[string]string {
	actions := make([]string, 0, len(values))
	for action := range values {
		actions = append(actions, action)
	}
	sort.Strings(actions)
	out := make(map[string]string, len(values))
	for _, action := range actions {
		out[action] = values[action].Accelerator()
	}
	return out
}
