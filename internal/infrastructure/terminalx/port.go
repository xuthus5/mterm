package terminalx

import (
	"errors"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

// NativePort implements application.TerminalPort with MyGo's native
// terminal widget. The theme resolver is supplied by the composition root so
// the infrastructure adapter does not depend on presentation.
type NativePort struct {
	Themes func(model.Settings) (light, dark *terminal.Theme, warnings []string)
}

var _ application.TerminalPort = (*NativePort)(nil)

func NewNativePort(themes func(model.Settings) (light, dark *terminal.Theme, warnings []string)) *NativePort {
	return &NativePort{Themes: themes}
}

func (p *NativePort) Create(spec application.TerminalSpec) (application.Terminal, error) {
	if p == nil {
		return nil, errors.New("终端适配器未配置")
	}
	return terminal.New(p.options(spec))
}

func (p *NativePort) options(spec application.TerminalSpec) terminal.Options {
	s := spec.Settings
	var lightTheme, darkTheme *terminal.Theme
	if p.Themes != nil {
		lightTheme, darkTheme, _ = p.Themes(s)
	}
	options := Options(Policy{
		Settings:      s,
		Theme:         lightTheme,
		DarkTheme:     darkTheme,
		Font:          terminal.Font{Family: s.FontFamily, Size: s.FontSize},
		NoExitMessage: spec.NoExitMessage,
		Conn:          spec.Conn,
		Command:       spec.Command,
		OnTitle:       spec.OnTitle,
		OnDirChange:   spec.OnDirChange,
		OnExit:        spec.OnExit,
		OnFocus:       spec.OnFocus,
		OnCopy: func(text string, source terminal.CopySource) {
			if spec.OnCopy != nil {
				spec.OnCopy(source == terminal.CopyProgram)
			}
		},
		OpenLink: spec.OpenLink,
		OnSearch: func(status terminal.SearchStatus) {
			if spec.OnSearch != nil {
				spec.OnSearch(application.TerminalSearchStatus{
					Text: status.Text, Total: status.Total, Selected: status.Selected, Searching: status.Searching,
				})
			}
		},
		OnClipboardRequest: func(req terminal.ClipboardRequest) {
			if spec.OnOSC52Read == nil {
				req.Deny()
				return
			}
			spec.OnOSC52Read(application.OSC52Request{
				Mimes: append([]string(nil), req.Mimes...), List: req.List, Primary: req.Primary, Text: req.Text,
				Allow: req.Allow, Deny: req.Deny,
			})
		},
	})
	if spec.OnKey != nil {
		options.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
			return spec.OnKey(application.TerminalKeyEvent{Modifiers: uint32(mods), Key: uint32(key)})
		}
	}
	return options
}
