// Package macro validates saved command shortcuts and dangerous commands.
package macro

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"mterm/internal/domain/model"
)

var shortcutPattern = regexp.MustCompile(`^(Ctrl|Alt|Shift|Super)(\+(Ctrl|Alt|Shift|Super))*\+[A-Za-z0-9=+\[\];',./\\-]+$`)
var dangerous = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|\r\n]\s*)rm\s+(-[^\s]*[rf][^\s]*\s+)+(\/|~|\$HOME)(\s|$)`),
	regexp.MustCompile(`(?i)\b(mkfs|fdisk|parted|shutdown|reboot|poweroff|halt)\b`),
	regexp.MustCompile(`(?i)\bdd\s+[^\n]*\bof=/dev/`),
	regexp.MustCompile(`(?i)\bchmod\s+-R\s+777\s+/(?:\s|$|[;&|])`),
	regexp.MustCompile(`:\(\)\s*\{\s*:\|:&\s*\};:`),
	regexp.MustCompile(`(?i)\b(userdel|groupdel|iptables\s+-F)\b`),
}

// Dangerous reports whether command should require confirmation.
func Dangerous(command string) bool {
	for _, re := range dangerous {
		if re.MatchString(command) {
			return true
		}
	}
	return false
}

// Validate checks required fields and shortcut syntax.
func Validate(m model.Macro) error {
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("宏名称不能为空")
	}
	if strings.TrimSpace(m.Command) == "" {
		return errors.New("宏命令不能为空")
	}
	if m.Shortcut != "" && !shortcutPattern.MatchString(m.Shortcut) {
		return errors.New("快捷键格式无效")
	}
	return nil
}

// Manager stores macros and enforces unique names, shortcuts and scopes.
type Manager struct{ items []model.Macro }

// New returns a manager with macros.
func New(items []model.Macro) *Manager { return &Manager{items: append([]model.Macro(nil), items...)} }

// List returns a copy of all macros.
func (m *Manager) List() []model.Macro { return append([]model.Macro(nil), m.items...) }

// Put creates or updates a macro. id == "" creates one.
func (m *Manager) Put(id string, v model.Macro) (model.Macro, error) {
	if err := Validate(v); err != nil {
		return model.Macro{}, err
	}
	v.Command = strings.TrimSpace(v.Command)
	v.Dangerous = Dangerous(v.Command)
	if v.ID != "" && id == "" {
		id = v.ID
	}
	v.ID = id
	if v.ID == "" {
		v.ID = "macro-" + strings.ToLower(strings.ReplaceAll(v.Name, " ", "-"))
		base := v.ID
		for n := 2; m.hasID(v.ID); n++ {
			v.ID = fmt.Sprintf("%s-%d", base, n)
		}
	}
	for _, other := range m.items {
		if other.ID != v.ID && strings.EqualFold(other.Name, v.Name) {
			return model.Macro{}, errors.New("宏名称已存在")
		}
		if v.Shortcut != "" && other.ID != v.ID && other.Shortcut == v.Shortcut && other.Scope == v.Scope {
			return model.Macro{}, errors.New("快捷键与已有宏冲突")
		}
	}
	for i := range m.items {
		if m.items[i].ID == v.ID {
			m.items[i] = v
			return v, nil
		}
	}
	m.items = append(m.items, v)
	return v, nil
}

func (m *Manager) hasID(id string) bool {
	for _, v := range m.items {
		if v.ID == id {
			return true
		}
	}
	return false
}

// Remove deletes a macro and reports whether it existed.
func (m *Manager) Remove(id string) bool {
	for i := range m.items {
		if m.items[i].ID == id {
			m.items = append(m.items[:i], m.items[i+1:]...)
			return true
		}
	}
	return false
}
