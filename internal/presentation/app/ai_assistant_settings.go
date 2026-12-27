package app

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

type aiAssistantForm struct {
	enabled           *ui.Signal[bool]
	editingID         *ui.Signal[string]
	name              *ui.Signal[string]
	protocol          *ui.Signal[string]
	baseURL           *ui.Signal[string]
	allowInsecureHTTP *ui.Signal[bool]
	model             *ui.Signal[string]
	streaming         *ui.Signal[bool]
	timeout           *ui.Signal[string]
	maxOutput         *ui.Signal[string]
	maxToolRounds     *ui.Signal[string]
	apiKey            *ui.Signal[string]
	notice            *ui.Signal[string]
}

func newAIAssistantForm() *aiAssistantForm {
	def := model.DefaultAssistantProviderProfile(model.AssistantProtocolOpenAIChat)
	return &aiAssistantForm{
		enabled:           ui.NewSignal(false),
		editingID:         ui.NewSignal(""),
		name:              ui.NewSignal(""),
		protocol:          ui.NewSignal(aiProtocolLabel(def.Protocol)),
		baseURL:           ui.NewSignal(def.BaseURL),
		allowInsecureHTTP: ui.NewSignal(def.AllowInsecureHTTP),
		model:             ui.NewSignal(""),
		streaming:         ui.NewSignal(model.AssistantStreamingEnabled(def)),
		timeout:           ui.NewSignal(fmt.Sprint(def.TimeoutSecs)),
		maxOutput:         ui.NewSignal(fmt.Sprint(def.MaxOutput)),
		maxToolRounds:     ui.NewSignal(fmt.Sprint(def.MaxToolRounds)),
		apiKey:            ui.NewSignal(""),
		notice:            ui.NewSignal(""),
	}
}

func aiProtocolLabel(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case model.AssistantProtocolOpenAIResponses:
		return uiT1083
	case model.AssistantProtocolAnthropic:
		return uiT1084
	case model.AssistantProtocolGemini:
		return uiT1085
	default:
		return uiT1082
	}
}

func aiProtocolFromLabel(label string) string {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case strings.ToLower(uiT1083), model.AssistantProtocolOpenAIResponses:
		return model.AssistantProtocolOpenAIResponses
	case strings.ToLower(uiT1084), model.AssistantProtocolAnthropic:
		return model.AssistantProtocolAnthropic
	case strings.ToLower(uiT1085), model.AssistantProtocolGemini:
		return model.AssistantProtocolGemini
	default:
		return model.AssistantProtocolOpenAIChat
	}
}

func aiProtocolOptions() []string {
	return []string{uiT1082, uiT1083, uiT1084, uiT1085}
}

func aiDefaultBaseURLForProtocol(protocol string) string {
	switch protocol {
	case model.AssistantProtocolOpenAIResponses, model.AssistantProtocolOpenAIChat:
		return model.DefaultAssistantBaseURLOpenAI
	case model.AssistantProtocolAnthropic:
		return model.DefaultAssistantBaseURLAnthropic
	case model.AssistantProtocolGemini:
		return model.DefaultAssistantBaseURLGemini
	default:
		return model.DefaultAssistantBaseURLOpenAI
	}
}

func aiAssistantProviderStatusByID(status application.AssistantStatus, id string) (application.AssistantProviderStatus, bool) {
	for _, provider := range status.Providers {
		if provider.ID == id {
			return provider, true
		}
	}
	return application.AssistantProviderStatus{}, false
}

func assistantProviderOption(provider application.AssistantProviderStatus) string {
	name := strings.TrimSpace(provider.Name)
	if name == "" {
		name = provider.ID
	}
	modelName := strings.TrimSpace(provider.Model)
	if modelName == "" {
		modelName = uiT1024
	}
	return fmt.Sprintf(uiT1097, name, modelName)
}

func assistantProviderOptions(providers []application.AssistantProviderStatus) ([]string, map[string]string) {
	counts := make(map[string]int, len(providers))
	for _, provider := range providers {
		counts[assistantProviderOption(provider)]++
	}
	options := make([]string, 0, len(providers))
	byOption := make(map[string]string, len(providers))
	for _, provider := range providers {
		option := assistantProviderOption(provider)
		if counts[option] > 1 {
			option = option + " (" + provider.ID + ")"
		}
		options = append(options, option)
		byOption[option] = provider.ID
	}
	return options, byOption
}

func (a *app) refreshAssistantStatus() {
	if a == nil || a.assistantStatus == nil {
		return
	}
	if a.services == nil || a.services.Assistant == nil {
		a.assistantStatus.Set(application.AssistantStatus{})
		if a.assistantProviderPick != nil {
			a.assistantProviderPick.Set("")
		}
		return
	}
	status := a.services.Assistant.Status()
	a.assistantStatus.Set(status)
	if a.assistantProviderPick == nil {
		return
	}
	options, byOption := assistantProviderOptions(status.Providers)
	pick := ""
	for _, option := range options {
		if byOption[option] == status.ActiveProviderID {
			pick = option
			break
		}
	}
	a.assistantProviderPick.Set(pick)
}

func (a *app) loadAssistantForm(cfg model.AssistantSettings) {
	if a == nil || a.assistantForm == nil {
		return
	}
	a.assistantForm.enabled.Set(cfg.BuiltinAssistantEnabled)
	a.assistantForm.notice.Set("")
	a.resetAssistantProviderEditor(model.DefaultAssistantProviderProfile(model.AssistantProtocolOpenAIChat))
}

func (a *app) resetAssistantProviderEditor(profile model.AssistantProviderProfile) {
	f := a.assistantForm
	if f == nil {
		return
	}
	f.editingID.Set("")
	f.name.Set(profile.Name)
	f.protocol.Set(aiProtocolLabel(profile.Protocol))
	f.baseURL.Set(profile.BaseURL)
	f.allowInsecureHTTP.Set(profile.AllowInsecureHTTP)
	f.model.Set(profile.Model)
	f.streaming.Set(model.AssistantStreamingEnabled(profile))
	f.timeout.Set(fmt.Sprint(profile.TimeoutSecs))
	f.maxOutput.Set(fmt.Sprint(profile.MaxOutput))
	f.maxToolRounds.Set(fmt.Sprint(profile.MaxToolRounds))
	f.apiKey.Set("")
}

func (a *app) newAssistantProvider() {
	if a.assistantForm == nil {
		return
	}
	a.resetAssistantProviderEditor(model.DefaultAssistantProviderProfile(model.AssistantProtocolOpenAIChat))
	a.assistantForm.notice.Set("")
}

func (a *app) editAssistantProvider(id string) {
	if a == nil || a.assistantForm == nil {
		return
	}
	status := a.assistantStatus.Peek()
	provider, ok := aiAssistantProviderStatusByID(status, strings.TrimSpace(id))
	if !ok {
		a.refreshAssistantStatus()
		status = a.assistantStatus.Peek()
		provider, ok = aiAssistantProviderStatusByID(status, strings.TrimSpace(id))
	}
	if !ok {
		a.assistantForm.notice.Set(uiT1101 + uiT1073)
		return
	}
	f := a.assistantForm
	f.editingID.Set(provider.ID)
	f.name.Set(provider.Name)
	f.protocol.Set(aiProtocolLabel(provider.Protocol))
	f.baseURL.Set(provider.BaseURL)
	f.allowInsecureHTTP.Set(provider.AllowInsecureHTTP)
	f.model.Set(provider.Model)
	f.streaming.Set(provider.Streaming)
	timeout := provider.TimeoutSecs
	if timeout <= 0 {
		timeout = model.DefaultAssistantTimeoutSecs
	}
	maxOutput := provider.MaxOutput
	if maxOutput <= 0 {
		maxOutput = model.DefaultAssistantMaxOutput
	}
	maxRounds := provider.MaxToolRounds
	if maxRounds <= 0 {
		maxRounds = model.DefaultAssistantMaxToolRounds
	}
	f.timeout.Set(fmt.Sprint(timeout))
	f.maxOutput.Set(fmt.Sprint(maxOutput))
	f.maxToolRounds.Set(fmt.Sprint(maxRounds))
	f.apiKey.Set("")
	f.notice.Set("")
}

func (a *app) copyAssistantProvider() {
	f := a.assistantForm
	if f == nil {
		return
	}
	switch f.editingID.Peek() {
	case "":
		f.notice.Set(uiT1101 + uiT1073)
		return
	}
	oldID := f.editingID.Peek()
	name := strings.TrimSpace(f.name.Peek())
	if name == "" {
		name = oldID
	}
	f.editingID.Set("")
	f.name.Set(fmt.Sprintf(uiT1113, name))
	f.apiKey.Set("")
	f.notice.Set(uiT1114)
}

func parseAssistantFormInt(sig *ui.Signal[string]) int {
	n, err := strconv.Atoi(strings.TrimSpace(sig.Peek()))
	if err != nil {
		return -1
	}
	return n
}

func (a *app) saveAssistantProvider() {
	if a == nil || a.assistantForm == nil || a.services == nil || a.services.Assistant == nil {
		return
	}
	f := a.assistantForm
	profile := model.AssistantProviderProfile{
		ID:                strings.TrimSpace(f.editingID.Peek()),
		Name:              strings.TrimSpace(f.name.Peek()),
		Protocol:          aiProtocolFromLabel(f.protocol.Peek()),
		BaseURL:           strings.TrimSpace(f.baseURL.Peek()),
		AllowInsecureHTTP: f.allowInsecureHTTP.Peek(),
		Model:             strings.TrimSpace(f.model.Peek()),
		Streaming:         model.AssistantBoolPtr(f.streaming.Peek()),
		TimeoutSecs:       parseAssistantFormInt(f.timeout),
		MaxOutput:         parseAssistantFormInt(f.maxOutput),
		MaxToolRounds:     parseAssistantFormInt(f.maxToolRounds),
	}
	saved, err := a.services.Assistant.SaveProvider(profile)
	if err != nil {
		f.notice.Set(uiT1101 + err.Error())
		return
	}
	a.refreshAssistantStatus()
	a.editAssistantProvider(saved.ID)
	f.notice.Set(uiT1075)
}

func (a *app) selectAssistantProvider(id string) {
	if a == nil || a.services == nil || a.services.Assistant == nil {
		return
	}
	id = strings.TrimSpace(id)
	if id == "" || id == a.assistantStatus.Peek().ActiveProviderID {
		return
	}
	if err := a.services.Assistant.SetActiveProvider(id); err != nil {
		a.assistantForm.notice.Set(uiT1101 + err.Error())
		return
	}
	a.refreshAssistantStatus()
	if a.assistantForm != nil {
		a.assistantForm.notice.Set(uiT1077)
	}
}

func (a *app) requestDeleteAssistantProvider() {
	if a == nil || a.assistantForm == nil {
		return
	}
	id := strings.TrimSpace(a.assistantForm.editingID.Peek())
	if id == "" {
		return
	}
	provider, ok := aiAssistantProviderStatusByID(a.assistantStatus.Peek(), id)
	if !ok {
		a.assistantForm.notice.Set(uiT1101 + uiT1073)
		return
	}
	a.aiProviderDeleteID = id
	a.aiProviderDeleteName = provider.Name
	if a.aiProviderDeleteName == "" {
		a.aiProviderDeleteName = id
	}
	a.aiProviderDeleteOpen.Set(true)
}

func (a *app) confirmDeleteAssistantProvider() {
	a.aiProviderDeleteOpen.Set(false)
	id := strings.TrimSpace(a.aiProviderDeleteID)
	a.aiProviderDeleteID = ""
	if id == "" || a.services == nil || a.services.Assistant == nil {
		return
	}
	if err := a.services.Assistant.DeleteProvider(id); err != nil {
		if a.assistantForm != nil {
			a.assistantForm.notice.Set(uiT1101 + err.Error())
		}
		return
	}
	a.refreshAssistantStatus()
	if a.assistantForm != nil {
		if a.assistantForm.editingID.Peek() == id {
			a.resetAssistantProviderEditor(model.DefaultAssistantProviderProfile(model.AssistantProtocolOpenAIChat))
		}
		a.assistantForm.notice.Set(uiT1076)
	}
}

func (a *app) cancelDeleteAssistantProvider() {
	a.aiProviderDeleteOpen.Set(false)
	a.aiProviderDeleteID = ""
	a.aiProviderDeleteName = ""
}

func (a *app) saveAssistantProviderKey() {
	if a == nil || a.assistantForm == nil || a.services == nil || a.services.Assistant == nil {
		return
	}
	f := a.assistantForm
	id := strings.TrimSpace(f.editingID.Peek())
	if id == "" {
		return
	}
	value := strings.TrimSpace(f.apiKey.Peek())
	if value == "" {
		f.notice.Set(uiT1115)
		return
	}
	if err := a.services.Assistant.SetProviderAPIKey(id, value); err != nil {
		f.notice.Set(uiT1101 + err.Error())
		return
	}
	f.apiKey.Set("")
	a.refreshAssistantStatus()
	f.notice.Set(uiT1078)
}

func (a *app) clearAssistantProviderKey() {
	if a == nil || a.assistantForm == nil || a.services == nil || a.services.Assistant == nil {
		return
	}
	f := a.assistantForm
	id := strings.TrimSpace(f.editingID.Peek())
	if id == "" {
		return
	}
	if err := a.services.Assistant.ClearProviderAPIKey(id); err != nil {
		f.notice.Set(uiT1101 + err.Error())
		return
	}
	f.apiKey.Set("")
	a.refreshAssistantStatus()
	f.notice.Set(uiT1079)
}

func (a *app) aiProviderConfirmDialog() {
	ui.AlertDialog(a.aiProviderDeleteOpen,
		func() string {
			a.aiProviderDeleteOpen.Get()
			return uiT1087
		},
		func() string {
			a.aiProviderDeleteOpen.Get()
			return fmt.Sprintf(uiT1088, a.aiProviderDeleteName)
		},
		ui.AlertButton{Label: uiT098, OnClick: a.cancelDeleteAssistantProvider},
		ui.AlertButton{Label: uiT1117, Destructive: true, OnClick: a.confirmDeleteAssistantProvider},
	)
}

const (
	aiProviderListGap       float32 = 6
	aiProviderDotWidth      float32 = 18
	aiProviderProtocolWidth float32 = 96
	aiProviderStreamWidth   float32 = 36
	aiProviderKeyWidth      float32 = 44
	aiProviderEditWidth     float32 = 48
)

func aiProviderHeaderCell(text string, style s.Attr) {
	ui.Text(text).Style(style)
}

func aiProviderSmallButton(label string, fn func()) {
	ui.Button(label).Label(label).Tooltip(label).Style(s.Of(s.Height(24), s.Padding(0, 6), s.Radius(4),
		s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.TextColor(s.Palette.TextMuted), s.FontSize(10), s.NoShrink(true), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))).OnClick(fn)
}

func (a *app) assistantProviderListHeader() {
	base := s.Of(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
	ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Gap(aiProviderListGap), s.Height(28), s.Padding(0, 8), s.NoShrink(true),
		s.Background(s.Palette.Background))).Children(func() {
		ui.Row().Style(s.Width(aiProviderDotWidth), s.NoShrink(true))
		aiProviderHeaderCell(uiT103, listGrowCellStyle(1, 0, base))
		aiProviderHeaderCell(uiT1060, listFixedCellStyle(aiProviderProtocolWidth, base))
		aiProviderHeaderCell(uiT1090, listGrowCellStyle(1, 0, base))
		aiProviderHeaderCell(uiT1091, listFixedCellStyle(aiProviderStreamWidth, base))
		aiProviderHeaderCell(uiT698, listFixedCellStyle(aiProviderKeyWidth, base))
		ui.Row().Style(s.Width(aiProviderEditWidth), s.NoShrink(true))
	})
}

func (a *app) assistantProviderRow(provider application.AssistantProviderStatus, active bool) {
	name := provider.Name
	if strings.TrimSpace(name) == "" {
		name = provider.ID
	}
	modelName := provider.Model
	if strings.TrimSpace(modelName) == "" {
		modelName = uiT1024
	}
	protocolTooltip := aiProtocolLabel(provider.Protocol)
	streamingLabel := uiT1044
	if provider.Streaming {
		streamingLabel = uiT1043
	}
	keyLabel := uiT1024
	if provider.KeyConfigured {
		keyLabel = uiT1081
	}
	dotColor := s.Palette.Border
	if active {
		dotColor = s.Palette.Accent
	}
	ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Gap(aiProviderListGap))).Children(func() {
		ui.Row().Style(s.Width(aiProviderDotWidth), s.NoShrink(true), s.Justify(s.Center)).Children(func() {
			ui.Text("●").Style(s.FontSize(9), s.TextColor(dotColor))
		})
		ui.Text(name).Tooltip(name).Style(listGrowCellStyle(1, 0,
			s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))).TooltipTruncated()
		ui.Text(provider.Protocol).Tooltip(protocolTooltip).Style(listFixedCellStyle(aiProviderProtocolWidth,
			mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
		ui.Text(modelName).Tooltip(modelName).Style(listGrowCellStyle(1, 0,
			mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
		ui.Text(streamingLabel).Tooltip(uiT1063).Style(listFixedCellStyle(aiProviderStreamWidth,
			s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
		ui.Text(keyLabel).Tooltip(uiT1067).Style(listFixedCellStyle(aiProviderKeyWidth,
			s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
		ui.Row().Style(s.Width(aiProviderEditWidth), s.NoShrink(true), s.Justify(s.End)).Children(func() {
			aiProviderSmallButton(uiT1055, func() { a.editAssistantProvider(provider.ID) })
		})
	})
}

func (a *app) assistantProviderList() {
	ui.Dynamic(func() {
		status := a.assistantStatus.Get()
		if len(status.Providers) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Background(s.Palette.Surface),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
				ui.Text(uiT1072).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium)))
				ui.Text(uiT1073).Style(muted12)
			})
			return
		}
		items := append([]application.AssistantProviderStatus(nil), status.Providers...)
		ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.Surface), s.BorderWidth(1),
			s.BorderColor(s.Palette.Border), s.Radius(10), s.Overflow(s.Clip)).Children(func() {
			a.assistantProviderListHeader()
			ui.Divider()
			ui.List[application.AssistantProviderStatus, string](items, func(row application.AssistantProviderStatus) string { return row.ID },
				func(row application.AssistantProviderStatus, _ ui.ListRow) {
					a.assistantProviderRow(row, row.ID == status.ActiveProviderID)
				}).
				RowHeight(32).
				RowLabel(func(row application.AssistantProviderStatus) string { return row.ID + " " + row.Name }).
				RowStyle(listRowStyle(s.Of(s.Width(s.Fill), s.Padding(0, 8), s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(s.Palette.Border))))
		})
	})
}

func aiAssistantField(label string, control func()) {
	ui.Column().Style(s.Grow(1), s.MinWidth(180), s.MaxWidth(340), s.Gap(4)).Children(func() {
		ui.Text(label).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		control()
	})
}

func (a *app) assistantProviderEditor() {
	f := a.assistantForm
	ui.Dynamic(func() {
		editingID := f.editingID.Get()
		notice := f.notice.Get()
		status := a.assistantStatus.Get()
		provider, hasProvider := aiAssistantProviderStatusByID(status, editingID)
		title := uiT1112
		if editingID != "" {
			title = uiT1111
		}
		ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.Surface), s.BorderWidth(1),
			s.BorderColor(s.Palette.Border), s.Radius(10), s.Padding(14), s.Gap(12)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(title).Style(s.Of(s.FontSize(13), s.FontWeight(s.Semibold)))
				if editingID != "" {
					ui.Text(editingID).Tooltip(editingID).Style(listFixedCellStyle(180,
						mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
				}
				ui.Spacer()
				if editingID != "" {
					if hasProvider && editingID != status.ActiveProviderID {
						aiProviderSmallButton(uiT1086, func() { a.selectAssistantProvider(editingID) })
					}
					aiProviderSmallButton(uiT1056, a.copyAssistantProvider)
					aiProviderSmallButton(uiT088, a.requestDeleteAssistantProvider)
				}
			})
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(12), s.Wrap(true)).Children(func() {
				aiAssistantField(uiT1059, func() {
					ui.TextInput(f.name).Placeholder(uiT1059).Label(uiT1059).Style(s.Width(s.Fill), s.Height(32))
				})
				aiAssistantField(uiT1060, func() {
					ui.Select(f.protocol, aiProtocolOptions()).Label(uiT1060).OnChange(func() {
						protocol := aiProtocolFromLabel(f.protocol.Peek())
						base := strings.TrimSpace(f.baseURL.Peek())
						if base == "" || base == model.DefaultAssistantBaseURLOpenAI ||
							base == model.DefaultAssistantBaseURLAnthropic ||
							base == model.DefaultAssistantBaseURLGemini {
							f.baseURL.Set(aiDefaultBaseURLForProtocol(protocol))
						}
					}).Style(s.Width(s.Fill), s.Height(32))
				})
				aiAssistantField(uiT1061, func() {
					ui.TextInput(f.baseURL).Placeholder(aiDefaultBaseURLForProtocol(aiProtocolFromLabel(f.protocol.Peek()))).
						Label(uiT1061).Style(s.Width(s.Fill), s.Height(32))
				})
				aiAssistantField(uiT1062, func() {
					ui.TextInput(f.model).Placeholder("gpt-4.1").Label(uiT1062).Style(s.Width(s.Fill), s.Height(32))
				})
			})
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
				ui.Column().Style(s.Gap(4), s.MinWidth(140)).Children(func() {
					ui.Text(uiT1063).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
					ui.Switch(f.streaming, uiT1063).Label(uiT1063)
				})
				ui.Column().Style(s.Gap(4), s.MinWidth(200), s.MaxWidth(340)).Children(func() {
					ui.Text(uiT1258).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
					ui.Switch(f.allowInsecureHTTP, uiT1258).Label(uiT1258).Tooltip(uiT1259)
				})
				aiAssistantField(uiT1064, func() {
					ui.TextInput(f.timeout).Label(uiT1064).Style(s.Width(s.Fill), s.Height(32))
				})
				aiAssistantField(uiT1065, func() {
					ui.TextInput(f.maxOutput).Label(uiT1065).Style(s.Width(s.Fill), s.Height(32))
				})
				aiAssistantField(uiT1066, func() {
					ui.TextInput(f.maxToolRounds).Label(uiT1066).Style(s.Width(s.Fill), s.Height(32))
				})
			})
			ui.Dynamic(func() {
				if f.allowInsecureHTTP.Get() {
					aiBanner(uiT1259, s.Palette.Warning, iconShield)
				}
			})
			ui.Text(uiT1074).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
			if editingID == "" {
				ui.Text(uiT1073).Style(muted12)
			} else {
				keyConfigured := hasProvider && provider.KeyConfigured
				keyState := uiT1071
				if keyConfigured {
					keyState = uiT1070
				}
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text(uiT1067).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
					ui.TextInput(f.apiKey).Password(true).Placeholder(uiT1067).Label(uiT1067).
						Style(s.Width(s.Fill), s.Height(32))
					ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						a.outlineButton(uiT1068, a.saveAssistantProviderKey)
						a.outlineButton(uiT1069, a.clearAssistantProviderKey)
						ui.Text(keyState).Style(listCellStyle(s.MaxWidth(360), s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(keyState)
					})
				})
			}
			if notice != "" {
				ui.Text(notice).Tooltip(notice).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
			}
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.PrimaryButton(uiT1057).OnClick(a.saveAssistantProvider)
				if editingID != "" {
					a.outlineButton(uiT1058, a.newAssistantProvider)
				}
			})
		})
	})
}

func (a *app) settingsAIAssistantPage() {
	f := a.assistantForm
	settingsPageHeader(uiT1045, uiT1046)()
	ui.Dynamic(func() {
		status := a.assistantStatus.Get()
		if status.ActiveProviderID != "" && status.ActiveConfigError != "" {
			aiBanner(uiT1080+status.ActiveConfigError, s.Palette.Danger, iconShield)
		}
	})
	a.settingsSection(uiT1047, "",
		settingsRowView{
			label: uiT1048, description: uiT1049,
			control: func() { ui.Switch(f.enabled, uiT1048).Label(uiT1048) },
		},
	)()
	a.settingsSection(uiT1040, uiT1041,
		settingsRowView{
			label: uiT1118, description: "",
			control: func() {
				ui.Dynamic(func() {
					status := a.aiStatus.Get()
					policy := aiPolicyLabel(status.PolicyMode)
					audit := uiT1044
					if status.AuditEnabled {
						audit = uiT1043
					}
					text := fmt.Sprintf(uiT1042, policy, status.ApprovalTimeoutSecs, audit)
					ui.Text(text).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
				})
			},
		},
	)()
	a.settingsSection(uiT1050, uiT1051,
		settingsRowView{
			label: uiT1052, description: uiT1053,
			control: func() {
				ui.Dynamic(func() {
					status := a.assistantStatus.Get()
					options, byOption := assistantProviderOptions(status.Providers)
					if len(options) == 0 {
						ui.Text(uiT1072).Style(muted12)
						return
					}
					ui.Select(a.assistantProviderPick, options).Label(uiT1053).OnChange(func() {
						selected := a.assistantProviderPick.Peek()
						if id, ok := byOption[selected]; ok {
							a.selectAssistantProvider(id)
						}
					}).Style(s.Width(280), s.Height(32))
				})
			},
		},
	)()
	ui.Column().Style(s.Gap(10)).Children(func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center)).Children(func() {
			ui.Text(uiT1089).Style(s.Of(s.FontSize(13), s.FontWeight(s.Semibold)))
			ui.Spacer()
			a.outlineButton(uiT1054, a.newAssistantProvider)
		})
		a.assistantProviderList()
		a.assistantProviderEditor()
	})
}
