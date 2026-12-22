package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/domain/security"
)

type aiSettingsForm struct {
	enabled         *ui.Signal[bool]
	bindHost        *ui.Signal[string]
	port            *ui.Signal[string]
	auth            *ui.Signal[string]
	policy          *ui.Signal[string]
	approvalTimeout *ui.Signal[string]
	auditEnabled    *ui.Signal[bool]
	auditRetention  *ui.Signal[string]
}

func newAISettingsForm() *aiSettingsForm {
	def := model.DefaultAISettings()
	return &aiSettingsForm{
		enabled:         ui.NewSignal(def.Enabled),
		bindHost:        ui.NewSignal(def.BindHost),
		port:            ui.NewSignal(fmt.Sprint(def.Port)),
		auth:            ui.NewSignal(aiAuthLabel(def.AuthMode)),
		policy:          ui.NewSignal(aiPolicyLabel(def.PolicyMode)),
		approvalTimeout: ui.NewSignal(fmt.Sprint(def.ApprovalTimeoutSecs)),
		auditEnabled:    ui.NewSignal(def.AuditEnabled),
		auditRetention:  ui.NewSignal(fmt.Sprint(def.AuditRetentionDays)),
	}
}

func aiAuthLabel(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), model.AIAuthAnonymous) {
		return uiT885
	}
	return uiT884
}

func aiAuthMode(label string) string {
	if strings.EqualFold(strings.TrimSpace(label), uiT885) || strings.EqualFold(strings.TrimSpace(label), model.AIAuthAnonymous) {
		return model.AIAuthAnonymous
	}
	return model.AIAuthBearer
}

func aiPolicyLabel(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case model.AIPolicyReadOnly:
		return uiT896
	case model.AIPolicyYOLO:
		return "YOLO"
	default:
		return uiT897
	}
}

func aiPolicyMode(label string) string {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case strings.ToLower(uiT896), model.AIPolicyReadOnly:
		return model.AIPolicyReadOnly
	case "yolo":
		return model.AIPolicyYOLO
	default:
		return model.AIPolicyApproval
	}
}

func aiPolicyOptions() []string { return []string{uiT896, uiT897, "YOLO"} }
func aiAuthOptions() []string   { return []string{uiT884, uiT885} }

func (a *app) loadAIForm() {
	cfg := a.settings().AI
	f := a.aiForm
	f.enabled.Set(cfg.Enabled)
	f.bindHost.Set(cfg.BindHost)
	f.port.Set(fmt.Sprint(cfg.Port))
	f.auth.Set(aiAuthLabel(cfg.AuthMode))
	f.policy.Set(aiPolicyLabel(cfg.PolicyMode))
	f.approvalTimeout.Set(fmt.Sprint(cfg.ApprovalTimeoutSecs))
	f.auditEnabled.Set(cfg.AuditEnabled)
	f.auditRetention.Set(fmt.Sprint(cfg.AuditRetentionDays))
	a.loadAssistantForm(a.settings().Assistant)
	a.refreshAIStatus()
	a.refreshAssistantStatus()
	a.refreshAIAuditRecords()
}

func (a *app) aiSettingsFromForm() model.AISettings {
	f := a.aiForm
	host := strings.TrimSpace(f.bindHost.Peek())
	if host == "" {
		host = model.DefaultAIBindHost
	}
	return model.AISettings{
		Enabled:             f.enabled.Peek(),
		BindHost:            host,
		Port:                intValue(f.port, model.DefaultAIPort, 1, 65535),
		AuthMode:            aiAuthMode(f.auth.Peek()),
		PolicyMode:          aiPolicyMode(f.policy.Peek()),
		ApprovalTimeoutSecs: intValue(f.approvalTimeout, model.DefaultAIApprovalTimeoutSecs, model.MinAIApprovalTimeoutSecs, model.MaxAIApprovalTimeoutSecs),
		AuditEnabled:        f.auditEnabled.Peek(),
		AuditRetentionDays:  intValue(f.auditRetention, model.DefaultAIAuditRetentionDays, model.MinAIAuditRetentionDays, model.MaxAIAuditRetentionDays),
	}
}

func (a *app) refreshAIStatus() {
	if a == nil || a.services == nil || a.services.AI == nil {
		return
	}
	a.aiStatus.Set(a.services.AI.Status())
}

func (a *app) refreshAIAuditRecords() {
	if a == nil || a.services == nil || a.services.AI == nil {
		a.aiAuditRecords.Set(nil)
		a.aiAuditErr.Set("")
		return
	}
	records, err := a.services.AI.AuditRecords(50)
	if err != nil {
		a.aiAuditRecords.Set(nil)
		a.aiAuditErr.Set(err.Error())
		return
	}
	a.aiAuditErr.Set("")
	a.aiAuditRecords.Set(records)
}

func (a *app) writeClipboard(text string) {
	if a != nil && a.copyText != nil {
		a.copyText(text)
		return
	}
	mygo.Clipboard.WriteText(text)
}

func (a *app) copyAIToken() {
	if a == nil || a.services == nil || a.services.AI == nil {
		ui.Current().Toast(uiT943 + uiT789)
		return
	}
	token, err := a.services.AI.TokenForClipboard()
	if err != nil {
		ui.Current().Toast(uiT943 + err.Error())
		return
	}
	a.writeClipboard(token)
	ui.Current().Toast(uiT926)
	a.refreshAIStatus()
}

func (a *app) rotateAIToken() {
	if a == nil || a.services == nil || a.services.AI == nil {
		ui.Current().Toast(uiT945 + uiT789)
		return
	}
	if err := a.services.AI.RotateToken(); err != nil {
		ui.Current().Toast(uiT945 + err.Error())
		return
	}
	ui.Current().Toast(uiT928)
	a.refreshAIStatus()
	a.refreshAIAuditRecords()
}

func (a *app) copyAIClientConfig() {
	if a == nil || a.services == nil || a.services.AI == nil {
		ui.Current().Toast(uiT944 + uiT789)
		return
	}
	snippet, err := a.services.AI.ClientConfig()
	if err != nil {
		ui.Current().Toast(uiT944 + err.Error())
		return
	}
	a.writeClipboard(snippet)
	ui.Current().Toast(uiT927)
}

func aiStateLabel(state string) string {
	switch state {
	case "running":
		return uiT921
	case "error":
		return uiT922
	case "stopped":
		return uiT920
	default:
		return uiT923
	}
}

func aiStatusColor(state string) s.Color {
	switch state {
	case "running":
		return s.Palette.Success
	case "error":
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

func aiBanner(text string, color s.Color, icon *ui.SVG) {
	if text == "" {
		return
	}
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(10, 12),
		s.Radius(8), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(color)).Children(func() {
		ui.Icon(icon).Style(iconStyle(14), s.TextColor(color))
		ui.Text(text).Style(s.Of(s.FontSize(12), s.TextColor(color), s.Grow(1), s.Wrap(true)))
	})
}

func (a *app) aiStatusControl() {
	ui.Dynamic(func() {
		status := a.aiStatus.Get()
		state := aiStateLabel(status.State)
		endpoint := status.Endpoint
		if endpoint == "" {
			endpoint = model.AIEndpointURL(status.BindHost, status.Port)
		}
		ui.Column().Style(s.Gap(3), s.Align(s.End)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Box().Style(dot(aiStatusColor(status.State)))
				ui.Text(state).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(aiStatusColor(status.State))))
			})
			if status.Endpoint != "" || status.State == "stopped" || status.State == "error" {
				ui.Text(endpoint).Style(listCellStyle(s.MaxWidth(260), mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(endpoint)
			}
			if status.Error != "" {
				ui.Text(status.Error).Style(listCellStyle(s.MaxWidth(300), s.FontSize(11), s.TextColor(s.Palette.Danger))).Tooltip(status.Error)
			}
		})
	})
}

func (a *app) aiTokenControl() {
	ui.Dynamic(func() {
		status := a.aiStatus.Get()
		masked := status.TokenMasked
		if masked == "" {
			masked = uiT889
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(masked).Style(s.Of(mono, s.FontSize(11), s.TextColor(s.Palette.TextMuted))).Label(uiT887)
			a.outlineButton(uiT890, a.copyAIToken)
			a.outlineButton(uiT891, a.rotateAIToken)
		})
	})
}

func (a *app) aiPolicyHint() string {
	switch aiPolicyMode(a.aiForm.policy.Peek()) {
	case model.AIPolicyReadOnly:
		return uiT899
	case model.AIPolicyYOLO:
		if aiAuthMode(a.aiForm.auth.Peek()) == model.AIAuthAnonymous {
			return uiT903
		}
		return uiT901 + "\n" + uiT902
	default:
		return uiT900
	}
}

func (a *app) aiPolicyHintControl() {
	ui.Dynamic(func() {
		text := a.aiPolicyHint()
		ui.Text(text).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.MaxWidth(320), s.Wrap(true)))
	})
}

func (a *app) aiAuditHeader() {
	cell := func(text string, style s.Attr) {
		ui.Text(text).Style(style)
	}
	base := s.Of(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
	ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Gap(aiAuditGap), s.Height(28), s.Padding(0, 8), s.NoShrink(true),
		s.Background(s.Palette.Background))).Children(func() {
		cell(uiT1006, listFixedCellStyle(aiAuditTimeWidth, base))
		cell(uiT1011, listFixedCellStyle(aiAuditClientWidth, base))
		cell(uiT1007, listFixedCellStyle(aiAuditToolWidth, base))
		cell(uiT1010, listGrowCellStyle(1, 0, base))
		cell(uiT1008, listFixedCellStyle(aiAuditResultWidth, base))
		cell(uiT1009, listFixedCellStyle(aiAuditDurationWidth, base))
	})
}

func aiAuditResult(record model.AIAuditRecord) (string, s.Color) {
	switch record.Status {
	case model.AuditStatusSuccess:
		return uiT1013, s.Palette.Success
	case model.AuditStatusDenied:
		if record.ErrorCode == "approval_timeout" || record.ErrorCode == "remote_timeout" {
			return uiT1016, s.Palette.Warning
		}
		return uiT1015, s.Palette.Warning
	case model.AuditStatusTimeout:
		return uiT1016, s.Palette.Warning
	case model.AuditStatusCancelled:
		return uiT1017, s.Palette.TextMuted
	case model.AuditStatusExecuting:
		return uiT1018, s.Palette.Accent
	case model.AuditStatusError:
		if record.ErrorCode == "policy_denied" {
			return uiT1015, s.Palette.Warning
		}
		return uiT1014, s.Palette.Danger
	default:
		if record.Decision == "config" {
			return uiT1013, s.Palette.Success
		}
		return uiT1012, s.Palette.TextMuted
	}
}

func (a *app) aiAuditRow(record model.AIAuditRecord) {
	result, resultColor := aiAuditResult(record)
	at := record.At.Local().Format("15:04:05")
	if record.At.IsZero() {
		at = "-"
	}
	target := security.Redact(strings.TrimSpace(record.TargetType + ":" + record.TargetID + " " + record.ArgumentsSummary))
	if target == "" {
		target = "-"
	}
	client := security.Redact(record.Client)
	if client == "" {
		client = "-"
	}
	tool := security.Redact(record.Tool)
	if tool == "" {
		tool = "-"
	}
	ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Gap(aiAuditGap))).Children(func() {
		ui.Text(at).Tooltip(record.At.Local().Format(time.RFC3339)).Style(listFixedCellStyle(aiAuditTimeWidth,
			mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
		ui.Text(client).Tooltip(client).Style(listFixedCellStyle(aiAuditClientWidth,
			s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
		ui.Text(tool).Tooltip(tool).Style(listFixedCellStyle(aiAuditToolWidth,
			mono, s.FontSize(10), s.TextColor(s.Palette.Text)))
		ui.Text(target).Tooltip(target).Style(listGrowCellStyle(1, 0,
			mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
		ui.Text(result).Tooltip(strings.TrimSpace(result + " " + record.ErrorCode)).Style(listFixedCellStyle(aiAuditResultWidth,
			s.FontSize(10), s.TextColor(resultColor)))
		ui.Text(fmt.Sprintf("%dms", record.DurationMS)).Tooltip(uiT1009).Style(listFixedCellStyle(aiAuditDurationWidth,
			mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.TextAlign(s.End)))
	})
}

const (
	aiAuditGap           = 6
	aiAuditTimeWidth     = 72
	aiAuditClientWidth   = 104
	aiAuditToolWidth     = 112
	aiAuditResultWidth   = 78
	aiAuditDurationWidth = 58
)

func (a *app) aiAuditSection() {
	ui.Column().Style(s.Gap(6)).Children(func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center)).Children(func() {
			ui.Text(uiT909).Style(s.Of(s.FontSize(13), s.FontWeight(s.Semibold)))
			ui.Spacer()
			a.outlineButton(uiT910, func() {
				a.refreshAIAuditRecords()
				if ui.Current() != nil {
					ui.Current().Toast(uiT941)
				}
			})
		})
		ui.Dynamic(func() {
			errMsg := a.aiAuditErr.Get()
			if errMsg != "" {
				aiBanner(uiT942+errMsg, s.Palette.Danger, iconShield)
			}
			records := a.aiAuditRecords.Get()
			if len(records) > 10 {
				records = records[:10]
			}
			if len(records) == 0 {
				if errMsg == "" {
					ui.Text(uiT911).Style(muted12)
				}
				return
			}
			items := append([]model.AIAuditRecord(nil), records...)
			for i := range items {
				if items[i].ID == "" {
					items[i].ID = fmt.Sprintf("row-%d", i)
				}
			}
			ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.Surface), s.BorderWidth(1),
				s.BorderColor(s.Palette.Border), s.Radius(8), s.Overflow(s.Clip)).Children(func() {
				a.aiAuditHeader()
				ui.Divider()
				ui.List[model.AIAuditRecord, string](items, func(row model.AIAuditRecord) string { return row.ID },
					func(row model.AIAuditRecord, _ ui.ListRow) { a.aiAuditRow(row) }).
					RowHeight(30).
					RowLabel(func(row model.AIAuditRecord) string { return row.Tool + " " + row.ID }).
					RowStyle(listRowStyle(s.Of(s.Width(s.Fill), s.Padding(0, 8), s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(s.Palette.Border))))
			})
		})
	})
}

func (a *app) settingsMCPPage() {
	f := a.aiForm
	settingsPageHeader(uiT1038, uiT1039)()
	ui.Dynamic(func() {
		status := a.aiStatus.Get()
		if status.State == "error" && status.Error != "" {
			aiBanner(uiT947+": "+status.Error, s.Palette.Danger, iconShield)
		}
		policy := aiPolicyMode(f.policy.Get())
		auth := aiAuthMode(f.auth.Get())
		if policy == model.AIPolicyYOLO {
			if auth == model.AIAuthAnonymous {
				aiBanner(uiT903, s.Palette.Danger, iconShield)
			} else {
				aiBanner(uiT902, s.Palette.Warning, iconShield)
			}
		} else if auth == model.AIAuthAnonymous {
			aiBanner(uiT930, s.Palette.Warning, iconShield)
		}
	})
	a.settingsSection(uiT870, "",
		settingsRowView{
			label: uiT871, description: uiT872,
			control: func() { ui.Switch(f.enabled, uiT871).Label(uiT871) },
		},
		settingsRowView{
			label: uiT873, description: uiT946,
			control: a.aiStatusControl,
		},
		settingsRowView{
			label: uiT875, description: uiT876,
			control: func() {
				ui.TextInput(f.bindHost).Placeholder("127.0.0.1").Label(uiT875).Style(s.Width(180), s.Height(32))
			},
		},
		settingsRowView{
			label: uiT877, description: uiT878,
			control: func() {
				ui.TextInput(f.port).Label(uiT877).Style(s.Width(110), s.Height(32))
			},
		},
		settingsRowView{
			label: uiT879, description: uiT881,
			control: func() { a.outlineButton(uiT880, a.copyAIClientConfig) },
		},
	)()
	a.settingsSection(uiT882, "",
		settingsRowView{
			label: uiT883, description: uiT886,
			control: func() {
				ui.Select(f.auth, aiAuthOptions()).Label(uiT883).Style(s.Width(180), s.Height(32))
			},
		},
		settingsRowView{
			label: uiT887, description: uiT892 + " " + uiT1119,
			control: a.aiTokenControl,
		},
	)()
	a.settingsSection(uiT894, uiT1041,
		settingsRowView{
			label: uiT895, description: uiT904,
			control: func() {
				ui.Select(f.policy, aiPolicyOptions()).Label(uiT895).Style(s.Width(180), s.Height(32))
			},
		},
		settingsRowView{
			label: uiT898, description: uiT904,
			control: func() {
				ui.TextInput(f.approvalTimeout).Label(uiT898).Style(s.Width(110), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT1022,
			description: "",
			control:     a.aiPolicyHintControl,
		},
	)()
	a.settingsSection(uiT905, uiT1041+" "+uiT908,
		settingsRowView{
			label:   uiT906,
			control: func() { ui.Switch(f.auditEnabled, uiT906).Label(uiT906) },
		},
		settingsRowView{
			label: uiT907,
			control: func() {
				ui.TextInput(f.auditRetention).Label(uiT907).Style(s.Width(110), s.Height(32))
			},
		},
	)()
	a.aiAuditSection()
	a.settingsSection(uiT912, "",
		settingsRowView{
			label: uiT913, description: uiT916,
			control: func() {
				ui.Dynamic(func() {
					status := a.aiStatus.Get()
					text := uiT915
					tone := s.Palette.TextMuted
					if status.Running && status.IPCReady {
						text = uiT914
						tone = s.Palette.Success
					}
					ui.Text(text).Style(listCellStyle(s.MaxWidth(240), s.FontSize(11), s.TextColor(tone))).Tooltip(text)
				})
			},
		},
	)()
}

func aiRiskKind(old, new model.AISettings) string {
	oldCombo := old.AuthMode == model.AIAuthAnonymous && old.PolicyMode == model.AIPolicyYOLO
	newCombo := new.AuthMode == model.AIAuthAnonymous && new.PolicyMode == model.AIPolicyYOLO
	if newCombo && !oldCombo {
		return "anonymous_yolo"
	}
	if new.AuthMode == model.AIAuthAnonymous && old.AuthMode != model.AIAuthAnonymous {
		return "anonymous"
	}
	if new.PolicyMode == model.AIPolicyYOLO && old.PolicyMode != model.AIPolicyYOLO {
		return "yolo"
	}
	return ""
}

func (a *app) openAIConfirm(old, candidate model.AISettings) bool {
	kind := aiRiskKind(old, candidate)
	if kind == "" {
		return false
	}
	a.aiConfirmKind = kind
	switch kind {
	case "anonymous_yolo":
		a.aiConfirmTitle = uiT933
		a.aiConfirmMessage = uiT934
	case "anonymous":
		a.aiConfirmTitle = uiT929
		a.aiConfirmMessage = uiT930
	default:
		a.aiConfirmTitle = uiT931
		a.aiConfirmMessage = uiT932
	}
	a.aiConfirmSettings = candidate
	a.aiConfirmOldAuth = aiAuthLabel(old.AuthMode)
	a.aiConfirmOldPolicy = aiPolicyLabel(old.PolicyMode)
	a.aiConfirmOpen.Set(true)
	return true
}

func (a *app) confirmAIConfirm() {
	kind := a.aiConfirmKind
	candidate := a.aiConfirmSettings
	a.aiConfirmOpen.Set(false)
	if a.services != nil && a.services.AI != nil && kind != "" {
		a.services.AI.RecordHighRiskConfirmation(kind, true)
	}
	f := a.aiForm
	f.enabled.Set(candidate.Enabled)
	f.bindHost.Set(candidate.BindHost)
	f.port.Set(fmt.Sprint(candidate.Port))
	f.auth.Set(aiAuthLabel(candidate.AuthMode))
	f.policy.Set(aiPolicyLabel(candidate.PolicyMode))
	f.approvalTimeout.Set(fmt.Sprint(candidate.ApprovalTimeoutSecs))
	f.auditEnabled.Set(candidate.AuditEnabled)
	f.auditRetention.Set(fmt.Sprint(candidate.AuditRetentionDays))
	switch kind {
	case "anonymous_yolo":
		ui.Current().Toast(uiT939)
	case "anonymous":
		ui.Current().Toast(uiT937)
	case "yolo":
		ui.Current().Toast(uiT938)
	}
	a.aiConfirmKind = ""
	a.saveSettingsFormConfirmed(&candidate)
}

func (a *app) cancelAIConfirm() {
	kind := a.aiConfirmKind
	a.aiConfirmOpen.Set(false)
	if a.services != nil && a.services.AI != nil && kind != "" {
		a.services.AI.RecordHighRiskConfirmation(kind, false)
	}
	if a.aiForm != nil {
		if a.aiConfirmOldAuth != "" {
			a.aiForm.auth.Set(a.aiConfirmOldAuth)
		}
		if a.aiConfirmOldPolicy != "" {
			a.aiForm.policy.Set(a.aiConfirmOldPolicy)
		}
	}
	a.aiConfirmKind = ""
	if ui.Current() != nil {
		ui.Current().Toast(uiT940)
	}
}

func (a *app) aiHighRiskConfirmDialog() {
	ui.AlertDialog(a.aiConfirmOpen,
		func() string {
			a.aiConfirmOpen.Get()
			return a.aiConfirmTitle
		},
		func() string {
			a.aiConfirmOpen.Get()
			return a.aiConfirmMessage
		},
		ui.AlertButton{Label: uiT936, OnClick: a.cancelAIConfirm},
		ui.AlertButton{Label: uiT935, Destructive: true, OnClick: a.confirmAIConfirm},
	)
}
