package app

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
)

func (a *app) bindAIServices() {
	for _, unsubscribe := range a.aiUnsubs {
		if unsubscribe != nil {
			unsubscribe()
		}
	}
	a.aiUnsubs = nil
	if a == nil || a.services == nil || a.services.AI == nil {
		return
	}
	service := a.services.AI
	service.SetUIAvailable(true)
	a.aiStatus.Set(service.Status())
	a.refreshAssistantStatus()
	a.applyPendingApprovals(service.Approval().Pending())
	unsubStatus := service.SubscribeStatus(func(status application.AIStatus) {
		a.onMain(func() {
			a.aiStatus.Set(status)
			a.refreshAssistantStatus()
		})
	})
	unsubApproval := service.Approval().Subscribe(func(pending []application.PendingApproval) {
		a.onMain(func() { a.applyPendingApprovals(pending) })
	})
	a.aiUnsubs = append(a.aiUnsubs, unsubStatus, unsubApproval)
}

func (a *app) applyPendingApprovals(pending []application.PendingApproval) {
	if a == nil {
		return
	}
	items := append([]application.PendingApproval(nil), pending...)
	wasEmpty := len(a.aiPending.Peek()) == 0
	a.aiPending.Set(items)
	if len(items) == 0 {
		a.aiSelected.Set("")
		return
	}
	selected := a.aiSelected.Peek()
	found := false
	for _, item := range items {
		if item.ID == selected {
			found = true
			break
		}
	}
	if !found {
		a.aiSelected.Set(items[0].ID)
	}
	if wasEmpty && a.win != nil {
		if a.win.IsMinimized() {
			a.win.Restore()
		}
		a.win.Show()
		a.win.Focus()
	}
}

func aiApprovalRemaining(deadline time.Time) int {
	if deadline.IsZero() {
		return 0
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0
	}
	seconds := int(remaining / time.Second)
	if remaining%time.Second != 0 {
		seconds++
	}
	return seconds
}

func aiRiskTone(risk ai.RiskLevel) s.Color {
	switch risk {
	case ai.RiskL3:
		return s.Palette.Danger
	case ai.RiskL2:
		return s.Palette.Warning
	case ai.RiskL1:
		return s.Palette.Accent
	default:
		return s.Palette.TextMuted
	}
}

func (a *app) resolveAIApproval(id string, decision ai.ApprovalDecision) {
	if a == nil || a.services == nil || a.services.AI == nil {
		return
	}
	if !a.services.AI.Approval().Resolve(id, decision) {
		ui.Current().Toast(uiT972)
		a.applyPendingApprovals(a.services.AI.Approval().Pending())
		return
	}
	switch decision {
	case ai.ApprovalDeny:
		ui.Current().Toast(uiT967)
	case ai.ApprovalAllowOnce:
		ui.Current().Toast(uiT968)
	case ai.ApprovalAllowSession:
		ui.Current().Toast(uiT969)
	}
	a.applyPendingApprovals(a.services.AI.Approval().Pending())
}

func (a *app) aiApprovalDialog() {
	ui.Show(func() bool { return len(a.aiPending.Get()) > 0 }, func() {
		ui.Overlay(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center),
				s.Padding(24), s.Background(a.appTokens().Scrim)).Modal().Children(func() {
				ui.Dynamic(func() {
					pending := a.aiPending.Get()
					if len(pending) == 0 {
						return
					}
					selected := pending[0]
					selectedID := a.aiSelected.Get()
					for _, item := range pending {
						if item.ID == selectedID {
							selected = item
							break
						}
					}
					if !a.aiCountdownArmed {
						a.aiCountdownArmed = true
						ui.Current().After(time.Second, func() {
							a.aiCountdownArmed = false
							if len(a.aiPending.Peek()) > 0 {
								a.aiCountdown.Set(a.aiCountdown.Peek() + 1)
							}
						})
					}
					ui.Column().Role(ui.RoleDialog).Label(uiT950).Style(
						s.Width(760), s.MaxWidth(s.Fill), s.MaxHeight(700), s.Padding(20), s.Gap(12),
						s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
						s.Radius(10), s.Shadow(s.BoxShadow{Y: 12, Blur: 40, Color: a.appTokens().ShadowStrong}),
					).Children(func() {
						ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center)).Children(func() {
							ui.Text(uiT950).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
							ui.Spacer()
							ui.Text(fmt.Sprintf(uiT951, len(pending))).Style(mono, s.FontSize(11), s.TextColor(s.Palette.TextMuted))
						})
						ui.Text(uiT961).Style(muted12)

						if len(pending) > 1 {
							ui.Column().Style(s.Gap(4)).Children(func() {
								ui.Text(uiT962).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium)))
								ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(124), s.Background(s.Palette.Background),
									s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
									ui.Column().Style(s.Width(s.Fill), s.Padding(4), s.Gap(2)).Children(func() {
										for _, item := range pending {
											item := item
											active := item.ID == selected.ID
											attrs := []s.Attr{s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(8),
												s.Direction(s.Horizontal), s.Align(s.Center), s.Radius(4), s.BorderWidth(0),
												s.FontSize(11), s.Cursor(s.CursorPointer)}
											if active {
												attrs = append(attrs, s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text))
											} else {
												attrs = append(attrs, s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted),
													s.Hover(s.Background(s.Palette.SurfaceHover)))
											}
											label := fmt.Sprintf("%s  %s  %s", item.ID, item.Tool, item.Client)
											ui.Button(label).Label(uiT963 + " " + item.ID).Tooltip(label).Checked(func() bool { return active }).
												Style(s.Of(attrs...)).OnClick(func() { a.aiSelected.Set(item.ID) }).Children(func() {
												ui.Text(item.Risk).Style(listFixedCellStyle(34, mono, s.FontSize(10), s.TextColor(aiRiskTone(item.Risk))))
												ui.Text(item.Tool).Style(listGrowCellStyle(1, 0, s.FontSize(11), s.TextColor(s.Palette.Text)))
												ui.Text(item.Client).Style(listFixedCellStyle(170, mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
											})
										}
									})
								})
							})
							ui.Divider()
						}

						metaRow := func(label, value string) {
							ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8))).Children(func() {
								ui.Text(label).Style(listFixedCellStyle(92, s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
								ui.Text(value).Tooltip(value).Style(listGrowCellStyle(1, 0, mono, s.FontSize(11), s.TextColor(s.Palette.Text))).TooltipTruncated()
							})
						}
						metaRow(uiT952, selected.ID+" / "+selected.RequestID)
						metaRow(uiT953, selected.Client+" ("+selected.AuthMode+")")
						metaRow(uiT954, selected.Tool)
						ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8))).Children(func() {
							ui.Text(uiT955).Style(listFixedCellStyle(92, s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
							ui.Text(string(selected.Risk)).Style(listGrowCellStyle(1, 0, mono, s.FontSize(11), s.TextColor(aiRiskTone(selected.Risk))))
						})
						target := selected.TargetType + ":" + selected.TargetID
						if selected.TargetType == "" && selected.TargetID == "" {
							target = "-"
						}
						metaRow(uiT956, target)

						ui.Text(uiT957).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium)))
						ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(220), s.Padding(8),
							s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
							s.Radius(6)).Children(func() {
							ui.Text(selected.Arguments).Style(s.Of(mono, s.FontSize(11), s.TextColor(s.Palette.Text), s.Wrap(true)))
						})
						ui.Text(func() string {
							a.aiCountdown.Get()
							return fmt.Sprintf(uiT958, aiApprovalRemaining(selected.Deadline))
						}).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Warning)))

						ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Gap(8)).Children(func() {
							a.outlineButton(uiT209, func() { a.resolveAIApproval(selected.ID, ai.ApprovalDeny) })
							a.outlineButton(uiT960, func() { a.resolveAIApproval(selected.ID, ai.ApprovalAllowSession) })
							ui.PrimaryButton(uiT959).OnClick(func() {
								a.resolveAIApproval(selected.ID, ai.ApprovalAllowOnce)
							})
						})
					})
				})
			})
		})
	})
}
