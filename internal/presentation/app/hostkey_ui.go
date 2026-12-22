package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func hostKeyRequestStatus(req *hostKeyRequest) model.HostKeyStatus {
	if req == nil || req.status == "" {
		return model.HostKeyUnknown
	}
	return req.status
}

func hostKeyDialogTitle(req *hostKeyRequest) string {
	if hostKeyRequestStatus(req) == model.HostKeyChanged {
		return uiT1158
	}
	return uiT285
}

func hostKeyFingerprintLine(keyType, fingerprint string) string {
	return strings.TrimSpace(strings.TrimSpace(keyType) + "  " + strings.TrimSpace(fingerprint))
}

func hostKeyFingerprintText(text string, emphasized bool) {
	tone := s.Palette.TextMuted
	if emphasized {
		tone = s.Palette.Text
	}
	ui.Text(text).Tooltip(text).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0),
		mono, s.FontSize(10), s.TextColor(tone))).TooltipTruncated()
}

func hostKeySectionLabel(text string) {
	ui.Text(text).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
}

func (a *app) hostKeyDangerButton(label string, fn func()) {
	onDanger := a.appTokens().OnDanger
	ui.Button(label).Style(s.Of(
		s.Height(32), s.Padding(0, 14), s.Radius(6), s.FontSize(12), s.NoShrink(true),
		s.Background(s.Palette.Danger), s.BorderWidth(0), s.TextColor(onDanger),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.Danger), s.TextColor(onDanger)),
	)).OnClick(fn)
}

func (a *app) hostKeyDialog() {
	ui.DialogFor(a.hkPrompt, func(req *hostKeyRequest, panel ui.Element) {
		changed := hostKeyRequestStatus(req) == model.HostKeyChanged
		accent := s.Palette.Warning
		border := s.Palette.Border
		if changed {
			accent = s.Palette.Danger
			border = s.Palette.Danger
		}
		panel.Style(s.Width(480), s.Padding(20), s.Gap(12), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(border), s.Radius(8),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: a.appTokens().Shadow}))

		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Icon(iconShield).Style(iconStyle(18), s.TextColor(accent))
			ui.Text(hostKeyDialogTitle(req)).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		})
		ui.Column().Style(s.Gap(3), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			hostKeySectionLabel(uiT039)
			ui.Text(req.host).Tooltip(req.host).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0),
				mono, s.FontSize(11), s.TextColor(s.Palette.Text))).TooltipTruncated()
		})

		warning := uiT336
		if changed {
			warning = uiT1159
		}
		ui.Text(warning).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))

		if changed {
			ui.Column().Style(s.Gap(3), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
				hostKeySectionLabel(uiT1160)
				if len(req.known) == 0 {
					ui.Text(uiT1162).Style(muted12)
					return
				}
				for _, entry := range req.known {
					hostKeyFingerprintText(hostKeyFingerprintLine(entry.Type, entry.Fingerprint), false)
				}
			})
		}

		ui.Column().Style(s.Gap(3), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			hostKeySectionLabel(uiT1161)
			hostKeyFingerprintText(hostKeyFingerprintLine(req.key.Type, req.key.Fingerprint), true)
		})

		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Align(s.Center), s.Gap(8), s.Width(s.Fill)).Children(func() {
			if changed {
				a.outlineButton(uiT098, func() { a.answerHostKey(req, false) })
				a.hostKeyDangerButton(uiT1163, func() { a.answerHostKey(req, true) })
				return
			}
			a.outlineButton(uiT209, func() { a.answerHostKey(req, false) })
			ui.PrimaryButton(uiT054).OnClick(func() { a.answerHostKey(req, true) })
		})
	})
}
