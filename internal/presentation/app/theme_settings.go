package app

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/presentation/components/keymap"
	"mterm/internal/presentation/theme"
)

const (
	defaultSingleTerminalTheme = "Catppuccin Mocha"
	defaultLightTerminalTheme  = "Catppuccin Latte"
	defaultDarkTerminalTheme   = "Catppuccin Mocha"
)

type settingsAppearanceSnapshot struct {
	valid  bool
	preset string
	dark   bool
}

type settingsAppearanceValue struct {
	preset string
	dark   bool
}

type terminalThemePickerState struct {
	open     *ui.Signal[bool]
	slot     *ui.Signal[string]
	query    *ui.Signal[string]
	selected *ui.Signal[string]
	names    *ui.Signal[[]string]
	catalog  *theme.TerminalThemeCatalog
	list     *ui.ListElement[string, string]
}

func newTerminalThemePickerState() *terminalThemePickerState {
	return &terminalThemePickerState{
		open:     ui.NewSignal(false),
		slot:     ui.NewSignal(""),
		query:    ui.NewSignal(""),
		selected: ui.NewSignal(""),
		names:    ui.NewSignalFunc([]string(nil), slices.Equal[[]string]),
		catalog:  theme.NewTerminalThemeCatalog(),
	}
}

func (a *app) captureSettingsAppearance() {
	if a == nil {
		return
	}
	a.appearanceBefore = settingsAppearanceSnapshot{
		valid: true, preset: a.appTheme.Peek(), dark: a.dark.Peek(),
	}
}

func (a *app) syncSettingsAppearanceDraft() {
	if a == nil || a.settingsForm == nil {
		return
	}
	a.settingsForm.appTheme.Set(a.appTheme.Peek())
	a.settingsForm.appDark.Set(a.dark.Peek())
}

func (a *app) applyAppearancePreview(preset string, dark bool) {
	if a == nil {
		return
	}
	a.appTheme.Set(preset)
	a.dark.Set(dark)
	a.applyTheme()
}

func (a *app) restoreSettingsAppearance() {
	if a == nil || !a.appearanceBefore.valid {
		return
	}
	snapshot := a.appearanceBefore
	a.appearanceBefore.valid = false
	a.appTheme.Set(snapshot.preset)
	a.dark.Set(snapshot.dark)
	if a.settingsForm != nil {
		a.settingsForm.appTheme.Set(snapshot.preset)
		a.settingsForm.appDark.Set(snapshot.dark)
	}
	a.applyTheme()
}

func (a *app) discardSettingsPreview() {
	if a == nil {
		return
	}
	a.restoreSettingsAppearance()
	if a.settingsForm != nil && a.settingsForm.terminalPicker != nil {
		a.settingsForm.terminalPicker.open.Set(false)
	}
}

func (a *app) commitSettingsAppearance(preset string, dark bool) {
	a.appearanceBefore.valid = false
	a.appTheme.Set(preset)
	a.dark.Set(dark)
}

func settingsNeedStructuralRefresh(before, after model.Settings) bool {
	beforeShortcuts, _ := keymap.Resolve(before.Shortcuts, nil)
	afterShortcuts, _ := keymap.Resolve(after.Shortcuts, nil)
	before.ThemePreset, before.Dark, before.TerminalTheme = "", false, model.TerminalThemeSettings{}
	after.ThemePreset, after.Dark, after.TerminalTheme = "", false, model.TerminalThemeSettings{}
	before.Shortcuts, after.Shortcuts = nil, nil
	return !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeShortcuts, afterShortcuts)
}

func (a *app) loadThemeForm(settings model.Settings) {
	if a == nil || a.settingsForm == nil {
		return
	}
	f := a.settingsForm
	f.appTheme.Set(settings.ThemePreset)
	f.appDark.Set(settings.Dark)
	mode := strings.TrimSpace(settings.TerminalTheme.Mode)
	if mode != model.TerminalThemeFollowApp && mode != model.TerminalThemeSingle && mode != model.TerminalThemeDual {
		mode = model.TerminalThemeFollowApp
	}
	f.terminalThemeMode.Set(mode)
	f.terminalThemeLight.Set(model.NormalizeTerminalThemeName(settings.TerminalTheme.Light))
	f.terminalThemeDark.Set(model.NormalizeTerminalThemeName(settings.TerminalTheme.Dark))
}

func (a *app) ensureTerminalThemeModeDefaults(mode string) {
	if a == nil || a.settingsForm == nil {
		return
	}
	f := a.settingsForm
	switch mode {
	case model.TerminalThemeSingle:
		if model.NormalizeTerminalThemeName(f.terminalThemeLight.Peek()) == "" {
			f.terminalThemeLight.Set(defaultSingleTerminalTheme)
		}
	case model.TerminalThemeDual:
		if model.NormalizeTerminalThemeName(f.terminalThemeLight.Peek()) == "" {
			f.terminalThemeLight.Set(defaultLightTerminalTheme)
		}
		if model.NormalizeTerminalThemeName(f.terminalThemeDark.Peek()) == "" {
			f.terminalThemeDark.Set(defaultDarkTerminalTheme)
		}
	}
}

func (a *app) terminalThemeDraft() model.TerminalThemeSettings {
	f := a.settingsForm
	mode := f.terminalThemeMode.Peek()
	if mode != model.TerminalThemeSingle && mode != model.TerminalThemeDual {
		mode = model.TerminalThemeFollowApp
	}
	return model.TerminalThemeSettings{
		Mode:  mode,
		Light: model.NormalizeTerminalThemeName(f.terminalThemeLight.Peek()),
		Dark:  model.NormalizeTerminalThemeName(f.terminalThemeDark.Peek()),
	}
}

func (a *app) terminalThemeDraftValid() bool {
	if a == nil || a.settingsForm == nil {
		return true
	}
	draft := a.terminalThemeDraft()
	switch draft.Mode {
	case model.TerminalThemeSingle:
		return draft.Light != ""
	case model.TerminalThemeDual:
		return draft.Light != "" && draft.Dark != ""
	default:
		return true
	}
}

func (a *app) terminalThemeSummary() string {
	f := a.settingsForm
	mode := f.terminalThemeMode.Peek()
	light := model.NormalizeTerminalThemeName(f.terminalThemeLight.Peek())
	dark := model.NormalizeTerminalThemeName(f.terminalThemeDark.Peek())
	switch mode {
	case model.TerminalThemeSingle:
		if light == "" {
			light = uiT1215
		}
		return fmt.Sprintf(uiT1214, light)
	case model.TerminalThemeDual:
		if light == "" {
			light = uiT1215
		}
		if dark == "" {
			dark = uiT1215
		}
		return fmt.Sprintf(uiT1209, light, dark)
	default:
		return fmt.Sprintf(uiT1208, theme.AppThemeLabel(f.appTheme.Peek()))
	}
}

func (a *app) terminalThemeModeDescription() string {
	f := a.settingsForm
	switch f.terminalThemeMode.Peek() {
	case model.TerminalThemeSingle:
		return uiT1195
	case model.TerminalThemeDual:
		return uiT1196
	default:
		return fmt.Sprintf(uiT1194, theme.AppThemeLabel(f.appTheme.Peek()))
	}
}

func (a *app) terminalThemeDraftWarnings() []string {
	f := a.settingsForm
	if f == nil {
		return nil
	}
	resolved := theme.ResolveTerminalThemes(model.Settings{
		ThemePreset:   f.appTheme.Peek(),
		TerminalTheme: a.terminalThemeDraft(),
	})
	return resolved.Warnings
}

func (a *app) settingsAppearanceSection() {
	if a == nil || a.settingsForm == nil {
		return
	}
	f := a.settingsForm
	a.settingsSection(uiT1180, uiT1181,
		settingsRowView{
			label:       uiT1224,
			description: uiT1227,
			alignStart:  true,
			control: func() {
				ui.Column().Style(s.Gap(6), s.Align(s.Start)).Children(func() {
					ui.RadioGroup(func() {
						for _, preset := range theme.AppThemePresets() {
							ui.Radio(f.appTheme, preset.ID, preset.Name)
						}
					}).Label(uiT1180).Style(s.Direction(s.Horizontal), s.Gap(18), s.Align(s.Center))
					a.appThemePreviewCard()()
				})
			},
		},
		settingsRowView{
			label:       uiT1228,
			description: uiT1229,
			control: func() {
				ui.Button(func() string {
					if f.appDark.Get() {
						return uiT084
					}
					return uiT085
				}()).Style(s.Of(s.Height(30), s.Padding(0, 12), s.Radius(6), s.FontSize(12), s.NoShrink(true),
					s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
					s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)))).OnClick(func() {
					next := !f.appDark.Peek()
					f.appDark.Set(next)
					a.applyAppearancePreview(f.appTheme.Peek(), next)
				})
			},
		},
	)()
}

func (a *app) appThemePreviewCard() func() {
	return func() {
		ui.Dynamic(func() {
			f := a.settingsForm
			preset := f.appTheme.Get()
			dark := f.appDark.Get()
			resolved := theme.ResolveAppTheme(preset, dark)
			th := resolved.Theme
			tokens := resolved.Tokens
			ui.Column().Label(uiT1183).Style(s.Of(
				s.Width(360), s.Padding(6, 8), s.Gap(4), s.Background(th.Background),
				s.BorderWidth(1), s.BorderColor(th.Border), s.Radius(8))).Children(func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(theme.AppThemeLabel(preset)).Style(listCellStyle(s.Grow(1), s.MinWidth(0), s.FontSize(11),
						s.FontWeight(s.Medium), s.TextColor(th.Text))).Tooltip(uiT1183).TooltipTruncated()
					ui.Box().Style(s.Width(72), s.Height(28), s.Padding(0, 6), s.Direction(s.Horizontal),
						s.Align(s.Center), s.Background(th.Surface), s.BorderWidth(1), s.BorderColor(th.BorderStrong),
						s.Radius(4)).Children(func() {
						ui.Text(uiT1230).Style(listCellStyle(s.FontSize(9), s.TextColor(th.Text))).TooltipTruncated()
					})
					ui.Box().Style(s.Width(54), s.Height(28), s.Align(s.Center), s.Justify(s.Center),
						s.Background(th.Accent), s.Radius(4)).Tooltip(uiT1225).Children(func() {
						ui.Text(uiT1225).Style(listCellStyle(s.FontSize(9), s.TextColor(th.AccentText))).TooltipTruncated()
					})
					ui.Box().Style(s.Width(54), s.Height(28), s.Align(s.Center), s.Justify(s.Center),
						s.Background(th.Danger), s.Radius(4)).Tooltip(uiT1226).Children(func() {
						ui.Text(uiT1226).Style(listCellStyle(s.FontSize(9), s.TextColor(tokens.OnDanger))).TooltipTruncated()
					})
					ui.Box().Style(s.Width(22), s.Height(28), s.BorderWidth(2), s.BorderColor(th.Focus), s.Radius(4))
				})
				if len(resolved.Warnings) > 0 {
					ui.Text(fmt.Sprintf(uiT1186, preset)).Style(s.Of(
						s.FontSize(11), s.TextColor(th.Warning), s.Wrap(true)))
				}
			})
		})
	}
}

func (a *app) settingsTerminalThemeSection() {
	if a == nil || a.settingsForm == nil {
		return
	}
	f := a.settingsForm
	_ = f.terminalThemeMode.Get()
	_ = f.terminalThemeLight.Get()
	_ = f.terminalThemeDark.Get()
	_ = f.appTheme.Get()
	rows := []settingsRowView{
		{
			label:       uiT1189,
			description: uiT1188,
			alignStart:  true,
			control: func() {
				ui.RadioGroup(func() {
					ui.Radio(f.terminalThemeMode, model.TerminalThemeFollowApp, uiT1191)
					ui.Radio(f.terminalThemeMode, model.TerminalThemeSingle, uiT1192)
					ui.Radio(f.terminalThemeMode, model.TerminalThemeDual, uiT1193)
				}).Label(uiT1189).Style(s.Direction(s.Horizontal), s.Gap(16), s.Align(s.Center))
			},
		},
		{
			label:       uiT1197,
			description: a.terminalThemeModeDescription(),
			control: func() {
				summary := a.terminalThemeSummary()
				ui.Text(summary).Tooltip(summary).Style(listCellStyle(
					s.MaxWidth(220), s.FontSize(12), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
			},
		},
	}
	switch f.terminalThemeMode.Peek() {
	case model.TerminalThemeSingle:
		rows = append(rows, settingsRowView{
			label:       uiT1213,
			description: uiT1195,
			control:     a.terminalThemeSlotControl("single", uiT1190, f.terminalThemeLight, false),
		})
	case model.TerminalThemeDual:
		rows = append(rows,
			settingsRowView{
				label:       uiT1211,
				description: uiT1196,
				control:     a.terminalThemeSlotControl("light", uiT1199, f.terminalThemeLight, false),
			},
			settingsRowView{
				label:       uiT1212,
				description: uiT1196,
				control:     a.terminalThemeSlotControl("dark", uiT1200, f.terminalThemeDark, true),
			},
		)
	}
	if len(a.terminalThemeDraftWarnings()) > 0 {
		rows = append(rows, settingsRowView{
			label:       uiT1185,
			description: uiT1203,
			control: func() {
				ui.Icon(iconShield).Style(iconStyle(14), s.TextColor(s.Palette.Warning))
			},
		})
	}
	a.settingsSection(uiT1187, uiT1182, rows...)()
}

func (a *app) terminalThemeSlotControl(slot, buttonLabel string, value *ui.Signal[string], dark bool) func() {
	return func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10)).Children(func() {
			name := model.NormalizeTerminalThemeName(value.Peek())
			if name == "" {
				name = uiT1215
			}
			preview := theme.ResolveTerminalThemeName(value.Peek(), dark)
			swatch := s.Palette.TextMuted
			if preview.Theme != nil && preview.Theme.Background.A > 0 {
				swatch = preview.Theme.Background
			}
			ui.Box().Style(s.Width(14), s.Height(14), s.Background(swatch), s.BorderWidth(1),
				s.BorderColor(s.Palette.BorderStrong), s.Radius(3)).AccessHidden(true)
			ui.Text(name).Tooltip(name).Style(listCellStyle(s.MaxWidth(170), s.FontSize(12),
				s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
			ui.Button(buttonLabel).Style(s.Of(s.Height(30), s.Padding(0, 12), s.Radius(4), s.FontSize(11),
				s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
				s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))).OnClick(func() {
				a.openTerminalThemePicker(slot)
			})
		})
	}
}

func (a *app) openTerminalThemePicker(slot string) {
	f := a.settingsForm
	if f == nil || f.terminalPicker == nil {
		return
	}
	p := f.terminalPicker
	p.catalog = theme.NewTerminalThemeCatalog()
	names := p.catalog.Names()
	p.names.Set(names)
	p.slot.Set(slot)
	p.query.Set("")
	current := ""
	switch slot {
	case "single":
		current = f.terminalThemeLight.Peek()
	case "light":
		current = f.terminalThemeLight.Peek()
	case "dark":
		current = f.terminalThemeDark.Peek()
	}
	current = model.NormalizeTerminalThemeName(current)
	if current == "" || !slices.Contains(names, current) {
		current = ""
		if len(names) > 0 {
			current = names[0]
		}
	}
	p.selected.Set(current)
	p.open.Set(true)
}

func (p *terminalThemePickerState) filtered() []string {
	if p == nil {
		return nil
	}
	return theme.FilterTerminalThemeNames(p.names.Get(), p.query.Get())
}

func (p *terminalThemePickerState) visible() []string {
	if p == nil {
		return nil
	}
	return theme.FilterTerminalThemeNames(p.names.Peek(), p.query.Peek())
}

func (p *terminalThemePickerState) darkSlot() bool {
	return p != nil && p.slot.Peek() == "dark"
}

func (p *terminalThemePickerState) currentForSlot(a *app) string {
	if p == nil || a == nil || a.settingsForm == nil {
		return ""
	}
	switch p.slot.Peek() {
	case "single", "light":
		return a.settingsForm.terminalThemeLight.Peek()
	case "dark":
		return a.settingsForm.terminalThemeDark.Peek()
	default:
		return ""
	}
}

func (p *terminalThemePickerState) refresh(a *app) {
	if p == nil {
		return
	}
	p.catalog = theme.NewTerminalThemeCatalog()
	names := p.catalog.Refresh()
	p.names.Set(names)
	selected := p.selected.Peek()
	if !slices.Contains(names, selected) {
		selected = ""
		visible := p.visible()
		if len(visible) > 0 {
			selected = visible[0]
		} else if len(names) > 0 {
			selected = names[0]
		}
		p.selected.Set(selected)
	}
	if ctx := currentThemeContext(); ctx != nil {
		ctx.Toast(uiT1204)
	}
}

func (p *terminalThemePickerState) confirm(a *app) {
	if p == nil || a == nil || a.settingsForm == nil {
		return
	}
	visible := p.visible()
	selected := p.selected.Peek()
	if selected == "" || !slices.Contains(visible, selected) {
		if len(visible) == 0 {
			return
		}
		selected = visible[0]
	}
	selected = model.NormalizeTerminalThemeName(selected)
	if selected == "" {
		return
	}
	f := a.settingsForm
	switch p.slot.Peek() {
	case "single", "light":
		f.terminalThemeLight.Set(selected)
	case "dark":
		f.terminalThemeDark.Set(selected)
	}
	p.open.Set(false)
}

func (a *app) terminalThemePickerDialog() {
	if a == nil || a.settingsForm == nil || a.settingsForm.terminalPicker == nil {
		return
	}
	p := a.settingsForm.terminalPicker
	ui.Dialog(p.open, func(panel ui.Element) {
		panel.Style(a.dialogStyle(760), s.MaxHeight(660), s.Gap(12))
		ui.Text(func() string {
			switch p.slot.Get() {
			case "light":
				return uiT1199
			case "dark":
				return uiT1200
			default:
				return uiT1190
			}
		}()).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT1217).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		input := ui.TextInput(p.query)
		input.Search()
		input.Label(uiT1198)
		input.Placeholder(uiT1198)
		input.AutoFocus()
		input.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyDown:
				if selected := p.selected.Peek(); selected == "" || !slices.Contains(p.visible(), selected) {
					if visible := p.visible(); len(visible) > 0 {
						p.selected.Set(visible[0])
					}
				}
				if p.list != nil {
					p.list.Focus()
				}
				return true
			case ui.KeyEnter:
				p.confirm(a)
				return true
			}
			return false
		})
		input.Style(s.Width(s.Fill), s.Height(32))
		ui.Watch(func() string { return p.query.Get() }, func(_, _ string) {
			visible := p.visible()
			if len(visible) > 0 && !slices.Contains(visible, p.selected.Peek()) {
				p.selected.Set(visible[0])
			}
		})
		ui.Show(func() bool { return len(p.filtered()) == 0 }, func() {
			ui.Text(uiT1206).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(12), s.Height(380), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				list := ui.List(p.filtered, func(name string) string { return name }, func(name string, r ui.ListRow) {
					a.terminalThemePickerRow(p, name)
				}).Select(p.selected).RowHeight(32).RowLabel(func(name string) string { return name }).
					OnActivate(func(name string) { p.selected.Set(name); p.confirm(a) }).
					Label(uiT1201).RowStyle(listRowStyle(s.MinWidth(0), s.Overflow(s.ClipX)))
				list.Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Background(s.Palette.Background),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6))
				p.list = list
				ui.OnCleanup(func() {
					if p.list == list {
						p.list = nil
					}
				})
			})
			ui.Column().Label(uiT1218).Style(s.Width(286), s.NoShrink(true), s.Height(s.Fill), s.MinHeight(0), s.Gap(8)).Children(func() {
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Scrollbars(false).Children(func() {
					ui.Dynamic(func() {
						_ = p.names.Get()
						name := p.selected.Get()
						preview := p.catalog.Preview(name, p.darkSlot())
						if len(preview.Warnings) > 0 {
							ui.Text(uiT1203).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Warning), s.Wrap(true)))
						}
						a.terminalThemePreviewCard(name, preview)
					})
				})
			})
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button(uiT1202).Style(s.Of(s.Height(30), s.Padding(0, 12), s.Radius(4), s.FontSize(11),
				s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
				s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))).OnClick(func() {
				p.refresh(a)
			})
			ui.Spacer()
			a.outlineButton(uiT098, func() { p.open.Set(false) })
			ui.PrimaryButton(uiT1210).OnClick(func() { p.confirm(a) })
		})
	})
}

func (a *app) terminalThemePickerRow(p *terminalThemePickerState, name string) {
	preview := p.catalog.Preview(name, p.darkSlot())
	swatch := s.Palette.TextMuted
	if preview.Theme != nil && preview.Theme.Background.A > 0 {
		swatch = preview.Theme.Background
	}
	marked := name == p.currentForSlot(a)
	ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Height(32), s.Padding(0, 8), s.Direction(s.Horizontal),
		s.Align(s.Center), s.Gap(8))).Children(func() {
		ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.Background(swatch), s.BorderWidth(1),
			s.BorderColor(s.Palette.BorderStrong), s.Radius(3)).AccessHidden(true)
		ui.Text(name).Tooltip(name).Style(listGrowCellStyle(1, 0, s.FontSize(12),
			s.TextColor(s.Palette.Text))).TooltipTruncated()
		ui.Text(func() string {
			if marked {
				return uiT1216
			}
			return ""
		}()).Style(listFixedCellStyle(36, s.FontSize(10), s.TextColor(s.Palette.Accent)))
		if len(preview.Warnings) > 0 {
			ui.Text("!").Tooltip(uiT1203).Style(listFixedCellStyle(12, s.FontSize(11),
				s.FontWeight(s.Bold), s.TextColor(s.Palette.Warning)))
		} else {
			ui.Box().Style(listFixedCellStyle(12))
		}
	})
}

func (a *app) terminalThemePreviewCard(name string, preview theme.TerminalThemePreview) {
	colors := theme.PreviewColors(preview.Theme)
	display := model.NormalizeTerminalThemeName(name)
	if display == "" {
		display = uiT1215
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(8), s.Background(colors.Background),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8)).Children(func() {
		ui.Text(display).Tooltip(display).Style(listCellStyle(s.FontSize(12), s.FontWeight(s.Medium),
			s.TextColor(colors.Foreground))).TooltipTruncated()
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Background(colors.Background)).Children(func() {
			ui.Text("user@mterm:~$").Style(s.Of(mono, s.FontSize(10), s.TextColor(colors.Palette[2])))
			ui.Text("git status").Style(s.Of(mono, s.FontSize(10), s.TextColor(colors.Foreground)))
			ui.Box().Style(s.Width(7), s.Height(14), s.Background(colors.Cursor)).AccessHidden(true)
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(uiT1220).Style(s.Of(s.FontSize(10), s.TextColor(colors.Foreground)))
			ui.Box().Style(s.Width(14), s.Height(14), s.Background(colors.Cursor), s.BorderWidth(1),
				s.BorderColor(colors.Foreground), s.Radius(2)).AccessHidden(true)
			ui.Text(uiT1221).Style(s.Of(s.FontSize(10), s.TextColor(colors.Foreground)))
			ui.Box().Style(s.Width(14), s.Height(14), s.Background(colors.Selection), s.BorderWidth(1),
				s.BorderColor(colors.Foreground), s.Radius(2)).AccessHidden(true)
			ui.Text(uiT1222).Style(s.Of(s.FontSize(10), s.TextColor(colors.Foreground)))
			ui.Box().Style(s.Width(14), s.Height(14), s.Background(colors.Search), s.BorderWidth(1),
				s.BorderColor(colors.SearchSelected), s.Radius(2)).AccessHidden(true)
		})
		ui.Text(uiT1223).Style(s.Of(s.FontSize(10), s.TextColor(colors.Foreground)))
		for start := 0; start < 16; start += 8 {
			start := start
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3)).Children(func() {
				for i := start; i < start+8; i++ {
					i := i
					ui.Box().Style(s.Width(25), s.Height(18), s.Background(colors.Palette[i]), s.BorderWidth(1),
						s.BorderColor(colors.Foreground), s.Radius(2)).Tooltip(fmt.Sprintf("%d", i)).AccessHidden(true)
				}
			})
		}
	})
}
