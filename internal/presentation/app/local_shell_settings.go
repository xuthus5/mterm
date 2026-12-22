package app

import (
	"fmt"
	"runtime"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

func localShellCandidateOption(candidate application.LocalShellCandidate) string {
	name := strings.TrimSpace(candidate.Name)
	if name == "" {
		name = candidate.Path
	}
	return fmt.Sprintf(uiT1177, name, candidate.Path)
}

func localShellPlaceholder() string {
	if runtime.GOOS == "windows" {
		return `C:\Program Files\Git\bin\bash.exe`
	}
	return "/bin/zsh"
}

func validLocalShellPath(path string) bool {
	return path != "" && len(path) <= 4096 && !strings.ContainsFunc(path, unicode.IsControl)
}

func (a *app) loadLocalShellForm(settings model.Settings) {
	if a == nil || a.settingsForm == nil || a.services == nil {
		return
	}
	a.localShells = nil
	a.localShellDefault = ""
	if a.services.Shell != nil {
		a.localShells = a.services.Shell.DetectShells()
		a.localShellDefault = strings.TrimSpace(a.services.Shell.DefaultShell())
	}
	f := a.settingsForm
	configured := strings.TrimSpace(settings.LocalShell)
	if configured == "" {
		f.localShellOption.Set(uiT1170)
		f.localShellPath.Set("")
		return
	}
	for _, candidate := range a.localShells {
		if candidate.Path == configured {
			f.localShellOption.Set(localShellCandidateOption(candidate))
			f.localShellPath.Set(candidate.Path)
			return
		}
	}
	f.localShellOption.Set(uiT1171)
	f.localShellPath.Set(configured)
}

func (a *app) localShellOptions() ([]string, map[string]string) {
	options := make([]string, 0, len(a.localShells)+2)
	seen := map[string]bool{uiT1170: true, uiT1171: true}
	options = append(options, uiT1170)
	byOption := make(map[string]string, len(a.localShells))
	for _, candidate := range a.localShells {
		path := strings.TrimSpace(candidate.Path)
		if path == "" {
			continue
		}
		option := localShellCandidateOption(candidate)
		if seen[option] {
			continue
		}
		seen[option] = true
		options = append(options, option)
		byOption[option] = path
	}
	options = append(options, uiT1171)
	return options, byOption
}

func (a *app) localShellFromForm() (string, bool) {
	if a == nil || a.settingsForm == nil {
		return "", true
	}
	f := a.settingsForm
	option := f.localShellOption.Peek()
	if option == "" || option == uiT1170 {
		return "", true
	}
	if option == uiT1171 {
		path := strings.TrimSpace(f.localShellPath.Peek())
		return path, validLocalShellPath(path)
	}
	_, byOption := a.localShellOptions()
	if path, ok := byOption[option]; ok {
		return path, true
	}
	path := strings.TrimSpace(f.localShellPath.Peek())
	return path, validLocalShellPath(path)
}

func (a *app) localShellPreviewValue(option, manualPath string) string {
	if option == uiT1171 {
		if path := strings.TrimSpace(manualPath); path != "" {
			return path
		}
		return uiT1024
	}
	if option == "" || option == uiT1170 {
		if a.localShellDefault != "" {
			return a.localShellDefault
		}
		return uiT1024
	}
	_, byOption := a.localShellOptions()
	if path, ok := byOption[option]; ok {
		return path
	}
	if a.localShellDefault != "" {
		return a.localShellDefault
	}
	return uiT1024
}

func (a *app) localShellPreview() string {
	if a == nil || a.settingsForm == nil {
		return ""
	}
	return a.localShellPreviewValue(a.settingsForm.localShellOption.Peek(), a.settingsForm.localShellPath.Peek())
}

func (a *app) localShellControl() {
	f := a.settingsForm
	ui.Column().Style(s.Width(340), s.Gap(4), s.MinWidth(0)).Children(func() {
		options, byOption := a.localShellOptions()
		ui.Select(f.localShellOption, options).Label(uiT1174).
			Tooltip(func() string { return a.localShellPreview() }).
			OnChange(func() {
				option := f.localShellOption.Peek()
				if option == uiT1171 {
					if strings.TrimSpace(f.localShellPath.Peek()) == "" && a.localShellDefault != "" {
						f.localShellPath.Set(a.localShellDefault)
					}
					return
				}
				if option == "" || option == uiT1170 {
					f.localShellPath.Set("")
					return
				}
				if path, ok := byOption[option]; ok {
					f.localShellPath.Set(path)
				}
			}).Style(s.Width(s.Fill), s.Height(32))
		ui.Dynamic(func() {
			option := f.localShellOption.Get()
			if option == uiT1171 {
				ui.TextInput(f.localShellPath).Placeholder(localShellPlaceholder()).
					Label(uiT1176).Style(s.Width(s.Fill), s.Height(32))
			}
			preview := a.localShellPreviewValue(option, f.localShellPath.Get())
			ui.Text(fmt.Sprintf(uiT1175, preview)).Tooltip(preview).
				Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono, s.FontSize(10),
					s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
			if len(a.localShells) == 0 {
				ui.Text(uiT1179).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
			}
		})
	})
}

func (a *app) localShellSettingsSection() {
	a.settingsSection(uiT1172, uiT1173,
		settingsRowView{
			label:   uiT1174,
			control: a.localShellControl,
		},
	)()
}
