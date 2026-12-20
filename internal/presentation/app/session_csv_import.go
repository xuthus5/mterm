package app

import (
	"fmt"
	"log"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/domain/sessionimport"
)

const (
	sessionCSVConflictSkip      = "skip"
	sessionCSVConflictOverwrite = "overwrite"
)

type sessionCSVImportState struct {
	open     *ui.Signal[bool]
	path     *ui.Signal[string]
	provider *ui.Signal[string]
	preview  *ui.Signal[*sessionimport.Preview]
	policy   *ui.Signal[string]
	summary  *ui.Signal[*sessionimport.Summary]
	notice   *ui.Signal[string]
	err      *ui.Signal[string]
	mapping  map[sessionimport.Field]*ui.Signal[string]
	defaults map[sessionimport.Field]*ui.Signal[string]
}

func newSessionCSVImportState() *sessionCSVImportState {
	value := &sessionCSVImportState{
		open:     ui.NewSignal(false),
		path:     ui.NewSignal(""),
		provider: ui.NewSignal(sessionCSVProviderLabel(sessionimport.ProviderCustom)),
		preview:  ui.NewSignal[*sessionimport.Preview](nil),
		policy:   ui.NewSignal(uiT654),
		summary:  ui.NewSignal[*sessionimport.Summary](nil),
		notice:   ui.NewSignal(""),
		err:      ui.NewSignal(""),
		mapping:  make(map[sessionimport.Field]*ui.Signal[string], len(sessionimport.Fields)),
		defaults: make(map[sessionimport.Field]*ui.Signal[string], len(sessionimport.Fields)),
	}
	defaults := sessionimport.DefaultValues()
	for _, spec := range sessionimport.Fields {
		value.mapping[spec.Key] = ui.NewSignal(uiT649)
		value.defaults[spec.Key] = ui.NewSignal(defaults[spec.Key])
	}
	return value
}

func sessionCSVProviderLabel(provider sessionimport.Provider) string {
	switch provider {
	case sessionimport.ProviderMSSH:
		return "MSSH"
	case sessionimport.ProviderPuTTY:
		return "PuTTY"
	case sessionimport.ProviderSecureCRT:
		return "SecureCRT"
	case sessionimport.ProviderMobaXterm:
		return "MobaXterm"
	case sessionimport.ProviderMterm:
		return uiT683
	default:
		return uiT682
	}
}

func sessionCSVProviderFromLabel(label string) sessionimport.Provider {
	switch label {
	case "MSSH":
		return sessionimport.ProviderMSSH
	case "PuTTY":
		return sessionimport.ProviderPuTTY
	case "SecureCRT":
		return sessionimport.ProviderSecureCRT
	case "MobaXterm":
		return sessionimport.ProviderMobaXterm
	case uiT683:
		return sessionimport.ProviderMterm
	default:
		return sessionimport.ProviderCustom
	}
}

func sessionCSVProviderLabels() []string {
	out := make([]string, 0, len(sessionimport.Providers))
	for _, provider := range sessionimport.Providers {
		out = append(out, sessionCSVProviderLabel(provider))
	}
	return out
}

func sessionCSVFieldLabel(field sessionimport.Field) string {
	switch field {
	case sessionimport.FieldName:
		return uiT667
	case sessionimport.FieldHost:
		return uiT668
	case sessionimport.FieldPort:
		return uiT304
	case sessionimport.FieldUsername:
		return uiT669
	case sessionimport.FieldAuthMethod:
		return uiT670
	case sessionimport.FieldPassword:
		return uiT671
	case sessionimport.FieldKeyName:
		return uiT672
	case sessionimport.FieldKeyPublicKey:
		return uiT673
	case sessionimport.FieldFolderPath:
		return uiT674
	case sessionimport.FieldEnvironment:
		return uiT675
	case sessionimport.FieldProject:
		return uiT676
	case sessionimport.FieldTags:
		return uiT677
	case sessionimport.FieldNotes:
		return uiT678
	case sessionimport.FieldKeepAlive:
		return uiT679
	case sessionimport.FieldTermType:
		return uiT680
	case sessionimport.FieldProxyJump:
		return uiT681
	default:
		return string(field)
	}
}

func (a *app) openSessionCSVImport() {
	st := a.sessionCSV
	a.resetSessionCSVImport()
	st.open.Set(true)
}

func (a *app) resetSessionCSVImport() {
	st := a.sessionCSV
	st.path.Set("")
	st.provider.Set(sessionCSVProviderLabel(sessionimport.ProviderCustom))
	st.preview.Set(nil)
	st.policy.Set(uiT654)
	st.summary.Set(nil)
	st.notice.Set("")
	st.err.Set("")
	defaults := sessionimport.DefaultValues()
	for _, spec := range sessionimport.Fields {
		st.mapping[spec.Key].Set(uiT649)
		st.defaults[spec.Key].Set(defaults[spec.Key])
	}
}

func (a *app) chooseSessionCSVFile() {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:   uiT639,
		Filters: []mygo.FileFilter{{Name: "CSV", Extensions: []string{"csv"}}},
	})
	if err != nil {
		a.sessionCSV.err.Set(uiT662 + err.Error())
		return
	}
	if len(paths) == 0 {
		return
	}
	a.loadSessionCSVFile(paths[0])
}

func (a *app) loadSessionCSVFile(path string) {
	st := a.sessionCSV
	path = strings.TrimSpace(path)
	if path == "" {
		st.err.Set(uiT692)
		return
	}
	if a.services == nil {
		st.err.Set(uiT218)
		return
	}
	preview, err := a.services.Imports.PreviewSessionCSV(path)
	if err != nil {
		st.err.Set(uiT662 + err.Error())
		return
	}
	st.path.Set(path)
	st.preview.Set(&preview)
	st.summary.Set(nil)
	st.notice.Set("")
	st.err.Set("")
	st.policy.Set(uiT654)
	st.provider.Set(sessionCSVProviderLabel(preview.Provider))
	a.applySessionCSVProvider()
}

func (a *app) loadSessionCSVPathInput() {
	a.loadSessionCSVFile(a.sessionCSV.path.Peek())
}

func (a *app) applySessionCSVProvider() {
	st := a.sessionCSV
	preview := st.preview.Peek()
	if preview == nil {
		return
	}
	mapping := sessionimport.BuildMapping(sessionCSVProviderFromLabel(st.provider.Peek()), preview.Headers)
	for _, spec := range sessionimport.Fields {
		source := mapping[spec.Key]
		if source == "" {
			source = uiT649
		}
		st.mapping[spec.Key].Set(source)
	}
}

func (a *app) sessionCSVMappingOptions(field sessionimport.Field) []string {
	st := a.sessionCSV
	options := []string{uiT649}
	preview := st.preview.Peek()
	if preview == nil {
		return options
	}
	used := make(map[string]bool, len(sessionimport.Fields))
	for _, spec := range sessionimport.Fields {
		if spec.Key == field {
			continue
		}
		if value := st.mapping[spec.Key].Peek(); value != "" && value != uiT649 {
			used[value] = true
		}
	}
	for _, header := range preview.Headers {
		if !used[header] {
			options = append(options, header)
		}
	}
	return options
}

func (a *app) normalizeSessionCSVMapping(field sessionimport.Field) {
	st := a.sessionCSV
	chosen := st.mapping[field].Peek()
	if chosen == "" || chosen == uiT649 {
		return
	}
	for _, spec := range sessionimport.Fields {
		if spec.Key != field && st.mapping[spec.Key].Peek() == chosen {
			st.mapping[spec.Key].Set(uiT649)
		}
	}
}

func (a *app) sessionCSVMappingValues(reactive bool) map[sessionimport.Field]string {
	out := make(map[sessionimport.Field]string, len(sessionimport.Fields))
	for _, spec := range sessionimport.Fields {
		var value string
		if reactive {
			value = a.sessionCSV.mapping[spec.Key].Get()
		} else {
			value = a.sessionCSV.mapping[spec.Key].Peek()
		}
		if value == uiT649 {
			value = ""
		}
		out[spec.Key] = value
	}
	return out
}

func (a *app) sessionCSVDefaultValues(reactive bool) map[sessionimport.Field]string {
	out := make(map[sessionimport.Field]string, len(sessionimport.Fields))
	for _, spec := range sessionimport.Fields {
		if reactive {
			out[spec.Key] = a.sessionCSV.defaults[spec.Key].Get()
		} else {
			out[spec.Key] = a.sessionCSV.defaults[spec.Key].Peek()
		}
	}
	return out
}

func (a *app) missingSessionCSVFields(reactive bool) []sessionimport.Field {
	return sessionimport.MissingRequired(a.sessionCSVMappingValues(reactive), a.sessionCSVDefaultValues(reactive))
}

func (a *app) sessionCSVFieldSample(field sessionimport.Field) string {
	st := a.sessionCSV
	source := st.mapping[field].Get()
	if source == "" || source == uiT649 {
		return uiT651
	}
	preview := st.preview.Get()
	if preview == nil {
		return uiT650
	}
	index := -1
	for i, header := range preview.Headers {
		if header == source {
			index = i
			break
		}
	}
	if index < 0 {
		return uiT650
	}
	for _, row := range preview.SampleRows {
		if index < len(row) && strings.TrimSpace(row[index]) != "" {
			return row[index]
		}
	}
	return uiT650
}

func (a *app) sessionCSVImportDialog() {
	st := a.sessionCSV
	ui.Dialog(st.open, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(880), s.MaxHeight(760))
		ui.Dynamic(func() {
			if summary := st.summary.Get(); summary != nil {
				a.sessionCSVImportSummary(summary)
				return
			}
			ui.Text(uiT638).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
			ui.Text(uiT642).Style(muted12)

			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.TextInput(st.path).Placeholder(uiT685).OnSubmit(a.loadSessionCSVPathInput).
					Style(s.Grow(1), s.Height(30), s.FontSize(12))
				a.outlineButton(uiT640, a.chooseSessionCSVFile)
				a.outlineButton(uiT697, a.loadSessionCSVPathInput)
			})
			if message := st.err.Get(); message != "" {
				ui.Text(message).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
			}

			preview := st.preview.Get()
			if preview == nil {
				ui.Text(uiT684).Style(muted12)
				ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End)).Children(func() {
					a.outlineButton(uiT067, func() { st.open.Set(false) })
				})
				return
			}

			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Text(fmt.Sprintf(uiT666, preview.TotalRows, len(preview.SampleRows))).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				ui.Text(uiT643).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.Select(st.provider, sessionCSVProviderLabels()).OnChange(a.applySessionCSVProvider).
					Style(s.Width(150), s.Height(28), s.FontSize(11))
				ui.Text(uiT653).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.Select(st.policy, []string{uiT654, uiT655}).Style(s.Width(150), s.Height(28), s.FontSize(11))
			})
			ui.Text(uiT656).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted)))

			ui.Column().Style(s.Padding(10), s.Gap(5), s.Radius(5), s.Background(s.Palette.Background),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Text(uiT644).Style(s.Of(s.FontSize(12), s.FontWeight(s.Semibold)))
				ui.Text(uiT652).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
				ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Gap(8), s.Padding(0, 4))).Children(func() {
					ui.Text(uiT645).Style(listFixedCellStyle(150, s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
					ui.Text(uiT646).Style(listFixedCellStyle(210, s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
					ui.Text(uiT647).Style(listFixedCellStyle(170, s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
					ui.Text(uiT648).Style(listGrowCellStyle(1, 0, s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
				})
				ui.ScrollView().Style(s.MaxHeight(300), s.Width(s.Fill)).Children(func() {
					ui.Column().Style(s.Gap(4)).Children(func() {
						for _, spec := range sessionimport.Fields {
							spec := spec
							ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8))).Children(func() {
								ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3), s.Width(150), s.NoShrink(true)).Children(func() {
									ui.Text(sessionCSVFieldLabel(spec.Key)).Style(listGrowCellStyle(1, 0, s.FontSize(11), s.TextColor(s.Palette.Text)))
									if spec.Required {
										ui.Text("*").Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger), s.NoShrink(true)))
									}
								})
								ui.Select(st.mapping[spec.Key], func() []string { return a.sessionCSVMappingOptions(spec.Key) }).
									OnChange(func() { a.normalizeSessionCSVMapping(spec.Key) }).
									Style(s.Width(210), s.Height(28), s.FontSize(11), s.NoShrink(true))
								ui.TextInput(st.defaults[spec.Key]).Style(s.Width(170), s.Height(28), s.FontSize(11), s.NoShrink(true))
								ui.Text(func() string { return a.sessionCSVFieldSample(spec.Key) }).
									Style(listGrowCellStyle(1, 0, mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
							})
						}
					})
				})
			})

			ui.Show(func() bool { return len(a.missingSessionCSVFields(true)) > 0 }, func() {
				ui.Text(func() string {
					missing := a.missingSessionCSVFields(true)
					labels := make([]string, 0, len(missing))
					for _, field := range missing {
						labels = append(labels, sessionCSVFieldLabel(field))
					}
					return fmt.Sprintf(uiT657, strings.Join(labels, ", "))
				}).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
			})
			ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
				a.outlineButton(uiT098, func() { st.open.Set(false) })
				ui.PrimaryButton(uiT288).Disabled(func() bool {
					return len(a.missingSessionCSVFields(true)) > 0
				}).OnClick(a.commitSessionCSVImport)
			})
		})
	})
}

func (a *app) sessionCSVImportSummary(summary *sessionimport.Summary) {
	ui.Text(uiT658).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
	ui.Text(fmt.Sprintf(uiT659, summary.Total, summary.Imported, summary.Updated, summary.Skipped, summary.Failed)).
		Style(muted12)
	if notice := a.sessionCSV.notice.Get(); notice != "" {
		ui.Text(notice).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Warning)))
	}
	ui.Text(uiT660).Style(s.Of(s.FontSize(12), s.FontWeight(s.Semibold)))
	ui.ScrollView().Style(s.MaxHeight(360), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Gap(4)).Children(func() {
			limit := len(summary.Results)
			if limit > 200 {
				limit = 200
			}
			for _, result := range summary.Results[:limit] {
				result := result
				ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(5, 7),
					s.Radius(4), s.Background(s.Palette.Background))).Children(func() {
					ui.Badge(sessionCSVResultLabel(result.Status)).Style(s.Of(s.FontSize(9), s.Padding(1, 5), s.Width(46),
						s.Background(sessionCSVResultBackground(result.Status)), s.TextColor(sessionCSVResultColor(result.Status))))
					detail := result.Name
					if result.Host != "" {
						detail += "  " + result.Host
					}
					if result.Error != "" {
						detail = result.Error
					}
					ui.Text(fmt.Sprintf(uiT661, result.Row, detail)).Style(listGrowCellStyle(1, 0,
						s.FontSize(11), s.TextColor(s.Palette.Text))).TooltipTruncated()
				})
			}
			if len(summary.Results) > limit {
				ui.Text(fmt.Sprintf(uiT616, len(summary.Results)-limit)).Style(muted)
			}
		})
	})
	ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End)).Children(func() {
		ui.PrimaryButton(uiT067).OnClick(func() { a.sessionCSV.open.Set(false) })
	})
}

func sessionCSVResultLabel(status string) string {
	switch status {
	case sessionimport.StatusImported:
		return uiT687
	case sessionimport.StatusUpdated:
		return uiT688
	case sessionimport.StatusSkipped:
		return uiT689
	default:
		return uiT690
	}
}

func sessionCSVResultColor(status string) s.Color {
	switch status {
	case sessionimport.StatusImported:
		return s.Palette.Success
	case sessionimport.StatusUpdated:
		return s.Palette.Accent
	case sessionimport.StatusSkipped:
		return s.Palette.TextMuted
	default:
		return s.Palette.Danger
	}
}

func sessionCSVResultBackground(status string) s.Color {
	return s.Palette.Surface
}

func (a *app) commitSessionCSVImport() {
	st := a.sessionCSV
	if a.services == nil {
		st.err.Set(uiT218)
		return
	}
	if st.preview.Peek() == nil {
		st.err.Set(uiT692)
		return
	}
	rows, err := a.services.Imports.ParseSessionCSV(st.path.Peek(), a.sessionCSVMappingValues(false), a.sessionCSVDefaultValues(false))
	if err != nil {
		st.err.Set(uiT663 + err.Error())
		return
	}
	skipDuplicates := st.policy.Peek() != uiT655
	summary, keyringWarnings := a.applySessionCSVImport(rows, skipDuplicates)
	st.err.Set("")
	if keyringWarnings > 0 {
		st.notice.Set(fmt.Sprintf(uiT665, keyringWarnings))
	} else {
		st.notice.Set("")
	}
	st.summary.Set(&summary)
	a.refreshStore()
	ui.Current().Toast(fmt.Sprintf(uiT686, summary.Total, summary.Imported, summary.Updated, summary.Skipped))
}

func (a *app) applySessionCSVImport(rows []sessionimport.ParsedRow, skipDuplicates bool) (sessionimport.Summary, int) {
	if a.services == nil {
		return sessionimport.Summary{Total: len(rows)}, 0
	}
	summary, warnings, err := a.services.Imports.ApplySessionCSV(rows, skipDuplicates)
	if err != nil {
		log.Printf("session CSV import: %v", err)
		return summary, warnings
	}
	a.refreshStore()
	return summary, warnings
}

func authModeLabel(auth model.AuthMode) string {
	switch auth {
	case model.AuthAgent:
		return uiT699
	case model.AuthKey:
		return uiT698
	case model.AuthPassword:
		return uiT700
	case model.AuthKeyboardExec:
		return uiT701
	default:
		return string(auth)
	}
}
