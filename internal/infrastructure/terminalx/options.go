// Package terminalx turns mterm's settings and callbacks into the options
// accepted by MyGo's native terminal. It keeps terminal policy out of the
// application shell.
package terminalx

import (
	"io"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"

	"mterm/internal/domain/model"
)

// Policy is the application-side configuration for one terminal.
type Policy struct {
	Settings           model.Settings
	Theme              *terminal.Theme
	DarkTheme          *terminal.Theme
	Font               terminal.Font
	OnTitle            func(string)
	OnDirChange        func(string)
	OnExit             func(int)
	OnCopy             func(string, terminal.CopySource)
	OnFocus            func(bool)
	OpenLink           func(string) bool
	NoExitMessage      bool
	OnSearch           func(terminal.SearchStatus)
	OnClipboardRequest func(terminal.ClipboardRequest)
	Conn               io.ReadWriteCloser
	Command            []string
}

// Options builds terminal.Options from p. Unknown or empty settings are
// treated as the safe defaults; program clipboard reads are denied unless
// the user explicitly chose otherwise.
func Options(p Policy) terminal.Options {
	s := p.Settings
	opts := terminal.Options{
		Theme:              p.Theme,
		DarkTheme:          p.DarkTheme,
		Font:               p.Font,
		Scrollback:         s.Scrollback,
		Cursor:             cursorStyle(s.CursorStyle),
		NoBlink:            !s.CursorBlink,
		Padding:            terminal.Padding{X: float32(s.PaddingX), Y: float32(s.PaddingY)},
		CopyOnSelect:       terminal.CopyOnSelectNone,
		RightClick:         rightClickAction(s.RightClickAction),
		NoClipboardWrite:   s.OSC52Write != model.OSC52Allow,
		ClipboardRead:      clipboardRead(s.OSC52Read),
		OnTitle:            p.OnTitle,
		OnDirChange:        p.OnDirChange,
		OnExit:             p.OnExit,
		OnCopy:             p.OnCopy,
		OnFocus:            p.OnFocus,
		OpenLink:           p.OpenLink,
		NoExitMessage:      p.NoExitMessage,
		OnSearch:           p.OnSearch,
		OnClipboardRequest: p.OnClipboardRequest,
		Conn:               p.Conn,
		Command:            p.Command,
	}
	if s.CopyOnSelect {
		opts.CopyOnSelect = terminal.CopyOnSelectClipboard
	}
	if opts.OpenLink == nil {
		opts.OpenLink = func(string) bool { return false }
	}
	return opts
}

func cursorStyle(v string) terminal.CursorStyle {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "bar":
		return terminal.CursorBar
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBlock
	}
}

func clipboardRead(v string) terminal.ClipboardAccess {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case model.OSC52Allow:
		return terminal.ClipboardAllow
	case model.OSC52Ask:
		return terminal.ClipboardAsk
	default:
		return terminal.ClipboardDeny
	}
}

func rightClickAction(v string) terminal.RightClickAction {
	if strings.EqualFold(strings.TrimSpace(v), model.RightClickPaste) {
		return terminal.RightClickPaste
	}
	return terminal.RightClickContextMenu
}
