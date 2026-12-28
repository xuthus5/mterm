package app

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
	domaintunnel "mterm/internal/domain/tunnel"
)

func parseHostPort(v, defPort string) (string, int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", 0, fmt.Errorf(uiT117)
	}
	host, portText, err := net.SplitHostPort(v)
	if err != nil {
		host = v
		portText = defPort
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf(uiT305)
	}
	return host, port, nil
}

func (a *app) activeDockMode(key string) string {
	if a == nil {
		return ""
	}
	if a.sessionDockMode[key] == "history" && a.historyDockOpen[key] {
		return "history"
	}
	if a.sessionDockMode[key] == "ai" && a.aiDockOpen[key] && a.aiAssistantEnabled() {
		return "ai"
	}
	if a.sessionDockMode[key] == "tunnel" && a.tunnelDockOpen[key] {
		return "tunnel"
	}
	if mode := a.sessionDockMode[key]; strings.HasPrefix(mode, "plugin:") {
		if a.pluginContributionActive(strings.TrimPrefix(mode, "plugin:")) {
			return mode
		}
		return ""
	}
	if p := a.filePanels[key]; p != nil && p.open {
		return "files"
	}
	return ""
}

func (a *app) sessionDockOpenForKey(key string) bool {
	return a.activeDockMode(key) != ""
}

func (a *app) openTools(kind string) {
	switch kind {
	case "sftp":
		a.openSFTP()
	case "tunnel":
		a.openTunnel()
	}
}

func (a *app) openTunnel() {
	_, key, ok := a.currentPane()
	if !ok {
		ui.Current().Toast(uiT338)
		return
	}
	a.openTunnelForPane(key)
}

func (a *app) openTunnelForPane(key string) {
	if a.activeDockMode(key) == "tunnel" {
		a.closeTunnelDock(key)
		return
	}
	a.showTunnelDock(key)
}

func (a *app) showTunnelDock(key string) {
	if a.activeDockMode(key) == "tunnel" {
		return
	}
	a.pluginPauseDock(key)
	if a.connections() == nil || !a.connections().HasTransport(key) {
		ui.Current().Toast(uiT179)
		return
	}
	a.tunnelDockOpen[key] = true
	a.sessionDockMode[key] = "tunnel"
	if a.tunnelFormPane != key {
		a.resetTunnelForm()
		a.tunnelFormPane = key
	}
	a.refreshTunnelProfiles()
	a.touchFilePanelLayout()
}

func (a *app) closeTunnelDock(key string) {
	delete(a.tunnelDockOpen, key)
	if a.sessionDockMode[key] == "tunnel" {
		if a.aiDockOpen[key] && a.aiAssistantEnabled() {
			a.sessionDockMode[key] = "ai"
		} else if a.filePanelOpenForKey(key) {
			a.sessionDockMode[key] = "files"
		} else if a.historyDockOpen[key] {
			a.sessionDockMode[key] = "history"
		} else {
			delete(a.sessionDockMode, key)
		}
	}
	a.touchFilePanelLayout()
}

func (a *app) resetTunnelForm() {
	a.tunnelProto.Set(tunnelProtocolLabel(domaintunnel.ProtocolLocal))
	a.tunnelListen.Set("127.0.0.1:8080")
	a.tunnelTarget.Set("127.0.0.1:80")
	a.tunnelConfirm.Set(false)
	a.tunnelMsg.Set("")
}

func (a *app) sessionDock() {
	ui.Dynamic(func() {
		a.filePanelOpenRev.Get()
		a.filePanelW.Get()
		if a.plugins != nil {
			a.plugins.dockRev.Get()
		}
		_, key, ok := a.currentPane()
		if !ok {
			return
		}
		mode := a.activeDockMode(key)
		if mode == "" {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
			s.Background(s.Palette.Surface), s.BorderWidth(0, 0, 0, 1), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(32), s.Padding(0, 8), s.Gap(2),
				s.NoShrink(true), s.Background(s.Palette.Surface), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.ScrollView().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.ScrollX)).Scrollbars(false).Children(func() {
					ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2), s.NoWrap(true), s.NoShrink(true)).Children(func() {
						a.sessionDockTab(uiT817, uiT531, iconFiles, mode == "files", func() { a.showFilesDock(key) })
						a.sessionDockTab(uiT112, uiT1257, iconHistory, mode == "history", func() { a.showHistoryDock(key) })
						a.sessionDockTab(uiT818, uiT307, iconTunnel, mode == "tunnel", func() { a.showTunnelDock(key) })
						if a.aiAssistantEnabled() {
							a.sessionDockTab(uiT973, uiT1005, iconAI, mode == "ai", func() { a.showAIAssistantDock(key) })
						}
						if strings.HasPrefix(mode, "plugin:") {
							a.pluginSessionDockTab(key, strings.TrimPrefix(mode, "plugin:"))
						}
					})
				})
			})
			switch {
			case strings.HasPrefix(mode, "plugin:"):
				a.pluginDockPanel(key, strings.TrimPrefix(mode, "plugin:"))
			case mode == "tunnel":
				a.tunnelSessionPanel(key)
			case mode == "ai":
				a.aiAssistantPanel(key)
			case mode == "history":
				a.historyPanel(key)
			default:
				a.sftpPanel()
			}
		})
	})
}

func (a *app) sessionDockTab(label, visible string, icon *ui.SVG, active bool, onClick func()) {
	attrs := []s.Attr{s.Height(24), s.Padding(0, 7), s.Gap(4), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Radius(4), s.BorderWidth(0), s.FontSize(11), s.NoShrink(true), s.Cursor(s.CursorPointer)}
	if active {
		attrs = append(attrs, s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text))
	} else {
		attrs = append(attrs, s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.Hover(s.Background(s.Palette.SurfaceHover)))
	}
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(attrs...)).OnClick(onClick).Children(func() {
		ui.Icon(icon).Style(iconStyle(11))
		ui.Text(visible).Style(s.FontSize(11))
	})
}

func (a *app) showFilesDock(key string) {
	a.pluginPauseDock(key)
	if p := a.filePanels[key]; p != nil && p.open {
		if a.sessionDockMode[key] != "files" {
			a.sessionDockMode[key] = "files"
			a.touchFilePanelLayout()
		}
		return
	}
	a.openSFTPForPane(key)
}

func (a *app) tunnelSnapshotsForPane(key string) []application.TunnelSnapshot {
	if a.services == nil || a.services.Tunnels == nil {
		return nil
	}
	return a.services.Tunnels.Snapshots(key)
}

const (
	tunnelProtocolColWidth float32 = 46
	tunnelStateColWidth    float32 = 42
	tunnelActionColWidth   float32 = 78
)

func tunnelListHeader() {
	ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Height(26),
		s.Padding(0, 8), s.NoShrink(true), s.Background(s.Palette.Background),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))).Children(func() {
		ui.Text(uiT558).Style(listFixedCellStyle(tunnelProtocolColWidth, s.FontSize(10),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT103).Style(listGrowCellStyle(1, 0, s.FontSize(10),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT833).Style(listFixedCellStyle(tunnelStateColWidth, s.FontSize(10),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Row().Style(s.Width(tunnelActionColWidth), s.NoShrink(true), s.Justify(s.End)).Children(func() {
			ui.Text(uiT703).Style(listCellStyle(s.FontSize(10), s.FontWeight(s.Medium),
				s.TextColor(s.Palette.TextMuted)))
		})
	})
}

func (a *app) tunnelStopButton(accessLabel string, fn func()) {
	ui.Button(uiT832).Label(accessLabel).Tooltip(accessLabel).Style(s.Of(
		s.Height(24), s.Padding(0, 8), s.Radius(4), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.TextColor(s.Palette.Danger),
		s.FontSize(10), s.NoShrink(true), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)).OnClick(fn)
}

func (a *app) tunnelSessionPanel(key string) {
	if a.services == nil || a.services.Tunnels == nil {
		return
	}
	ui.Dynamic(func() {
		a.rev.Get()
		a.hosts.Get()
		a.tunnelVersion.Get()
		a.tunnelProto.Get()
		a.tunnelListen.Get()
		a.tunnelTarget.Get()
		a.tunnelConfirm.Get()
		a.tunnelMsg.Get()
		tabKey := tabOf(key)
		host, hasHost := a.hostByKey(tabKey)
		connected := a.connections() != nil && a.connections().HasTransport(key)
		profiles := a.tunnelProfiles.Get()
		snapshots := a.tunnelSnapshotsForPane(key)
		profileStates := make(map[string]string, len(snapshots))
		for _, snapshot := range snapshots {
			if snapshot.ProfileID != "" {
				profileStates[snapshot.ProfileID] = snapshot.State
			}
		}
		saved := make([]model.TunnelProfile, 0)
		for _, profile := range profiles {
			if hasHost && profile.HostID == host.ID {
				saved = append(saved, profile)
			}
		}

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(36), s.Width(s.Fill), s.Padding(0, 10),
				s.Gap(6), s.NoShrink(true), s.Background(s.Palette.Surface), s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Icon(iconTunnel).Style(iconStyle(13), s.TextColor(s.Palette.Accent))
				ui.Text(uiT307).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.NoShrink(true)))
				ui.Spacer()
				if len(snapshots) > 0 {
					a.outlineButton(uiT062, func() { a.stopAllTunnels(key) })
				}
				a.smallIconButton(iconX, uiT067, func() { a.closeTunnelDock(key) })
			})
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(12)).Children(func() {
					if !connected {
						ui.Text(uiT176).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Warning)))
					}

					ui.Text(uiT808).Style(s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
					if len(snapshots) == 0 {
						ui.Text(uiT809).Style(muted12)
					} else {
						ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Background(s.Palette.Surface),
							s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
							tunnelListHeader()
							for _, snapshot := range snapshots {
								snapshot := snapshot
								a.tunnelSessionRow(key, snapshot)
							}
						})
					}

					if hasHost {
						ui.Text(uiT810).Style(s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
						if len(saved) == 0 {
							ui.Text(uiT811).Style(muted12)
						} else {
							ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Background(s.Palette.Surface),
								s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
								tunnelListHeader()
								for _, profile := range saved {
									profile := profile
									a.tunnelSavedProfileRow(key, profile, profileStates[profile.ID], connected)
								}
							})
						}
					}

					ui.Text(uiT807).Style(s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
					ui.Select(a.tunnelProto, []string{uiT797, uiT798, uiT799}).Label(uiT558).Style(s.Width(s.Fill), s.Height(28), s.FontSize(11))
					ui.TextInput(a.tunnelListen).Placeholder("127.0.0.1:8080").Style(s.Width(s.Fill), s.Height(28), s.FontSize(11)).Label(uiT800)
					proto := tunnelProtocolCode(a.tunnelProto.Get())
					if proto == domaintunnel.ProtocolSOCKS5 {
						ui.Text(uiT802).Style(muted)
					} else {
						ui.TextInput(a.tunnelTarget).Placeholder("127.0.0.1:80").Style(s.Width(s.Fill), s.Height(28), s.FontSize(11)).Label(uiT801)
					}
					if host, port, err := parseHostPort(a.tunnelListen.Get(), "8080"); err == nil && domaintunnel.IsExposed(host) {
						ui.Text(fmt.Sprintf(uiT803, formatTunnelAddress(host, port))).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.Warning)))
						ui.Switch(a.tunnelConfirm, uiT057)
					}
					ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
						ui.PrimaryButton(uiT108).Disabled(func() bool { return !connected }).OnClick(func() { a.startTemporaryTunnel(key) })
					})
					if message := a.tunnelMsg.Get(); message != "" {
						ui.Text(message).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
					}
				})
			})
		})
	})
}

func (a *app) tunnelSessionRow(key string, snapshot application.TunnelSnapshot) {
	target := snapshot.Target
	if snapshot.Protocol == domaintunnel.ProtocolSOCKS5 {
		target = uiT816
	}
	name := snapshot.Name
	if name == "" {
		name = snapshot.Listen
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(6, 8), s.Gap(4),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
			ui.Text(tunnelProtocolShort(snapshot.Protocol)).Style(listFixedCellStyle(tunnelProtocolColWidth,
				s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(tunnelProtocolLabel(snapshot.Protocol))
			ui.Text(name).Style(listGrowCellStyle(1, 0, s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))).Tooltip(name)
			state := tunnelStateLabel(snapshot.State)
			color := s.Palette.Success
			if snapshot.State == "error" {
				color = s.Palette.Danger
			}
			ui.Text(state).Style(listFixedCellStyle(tunnelStateColWidth, s.FontSize(9), s.TextColor(color)))
			ui.Row().Style(s.Width(tunnelActionColWidth), s.NoShrink(true), s.Justify(s.End)).Children(func() {
				a.tunnelStopButton(fmt.Sprintf("%s %s", uiT827, name), func() { a.stopTunnelByID(key, snapshot.ID) })
			})
		})
		bind := snapshot.Listen + " → " + target
		ui.Text(bind).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono, s.FontSize(10),
			s.TextColor(s.Palette.TextMuted))).Tooltip(bind)
		if snapshot.Error != "" {
			ui.Text(snapshot.Error).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), s.FontSize(10),
				s.TextColor(s.Palette.Danger))).Tooltip(snapshot.Error)
		}
	})
}

func (a *app) tunnelSavedProfileRow(key string, profile model.TunnelProfile, state string, connected bool) {
	stateText := uiT829
	tone := s.Palette.TextMuted
	switch state {
	case "running":
		stateText = uiT808
		tone = s.Palette.Success
	case "error":
		stateText = uiT828
		tone = s.Palette.Danger
	case "stopped":
		stateText = uiT829
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(6, 8), s.Gap(4),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
			ui.Text(profile.Name).Style(listGrowCellStyle(1, 0, s.FontSize(11), s.FontWeight(s.Medium),
				s.TextColor(s.Palette.Text))).Tooltip(profile.Name)
			ui.Text(tunnelProtocolShort(profile.Protocol)).Style(listFixedCellStyle(tunnelProtocolColWidth,
				s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(tunnelProtocolLabel(profile.Protocol))
			ui.Text(stateText).Style(listFixedCellStyle(tunnelStateColWidth, s.FontSize(9), s.TextColor(tone)))
			ui.Row().Style(s.Width(tunnelActionColWidth), s.NoShrink(true), s.Justify(s.End)).Children(func() {
				if state != "" {
					a.tunnelStopButton(fmt.Sprintf("%s %s", uiT832, profile.Name),
						func() { a.stopTunnelByID(key, profile.ID) })
					return
				}
				ui.PrimaryButton(uiT806).Label(fmt.Sprintf("%s %s", uiT806, profile.Name)).
					Style(s.Height(24), s.Padding(0, 6), s.FontSize(10)).
					Disabled(func() bool { return !connected }).OnClick(func() { a.startSavedTunnel(key, profile) })
			})
		})
		bind := formatTunnelAddress(profile.ListenHost, profile.ListenPort) + " → " + tunnelTargetText(profile)
		ui.Text(bind).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono, s.FontSize(10),
			s.TextColor(s.Palette.TextMuted))).Tooltip(bind)
	})
}

func tunnelStateLabel(state string) string {
	switch state {
	case "running":
		return uiT808
	case "error":
		return uiT828
	case "stopped":
		return uiT829
	default:
		return state
	}
}

func (a *app) startTemporaryTunnel(key string) {
	if a.connections() == nil || !a.connections().HasTransport(key) {
		a.tunnelMsg.Set(uiT176)
		return
	}
	protocol := tunnelProtocolCode(a.tunnelProto.Peek())
	listenHost, listenPort, err := parseHostPort(a.tunnelListen.Peek(), "8080")
	if err != nil {
		a.tunnelMsg.Set(uiT280 + err.Error())
		return
	}
	targetHost, targetPort := "", 0
	if protocol != domaintunnel.ProtocolSOCKS5 {
		targetHost, targetPort, err = parseHostPort(a.tunnelTarget.Peek(), "80")
		if err != nil {
			a.tunnelMsg.Set(uiT283 + err.Error())
			return
		}
	}
	exposed := domaintunnel.IsExposed(listenHost)
	if exposed && !a.tunnelConfirm.Peek() {
		a.tunnelMsg.Set(fmt.Sprintf(uiT803, formatTunnelAddress(listenHost, listenPort)))
		return
	}
	cfg := application.TunnelConfig{
		Name: formatTunnelAddress(listenHost, listenPort), Protocol: protocol,
		ListenHost: listenHost, ListenPort: listenPort, TargetHost: targetHost, TargetPort: targetPort,
		ConfirmExposed: exposed && a.tunnelConfirm.Peek(),
	}
	a.runTunnelStart(key, cfg)
}

func (a *app) startSavedTunnel(key string, profile model.TunnelProfile) {
	if a.connections() == nil || !a.connections().HasTransport(key) {
		a.tunnelMsg.Set(uiT176)
		return
	}
	if domaintunnel.IsExposed(profile.ListenHost) {
		a.tunnelStartPane = key
		a.tunnelStartProfileID = profile.ID
		a.tunnelStartConfirmOpen.Set(true)
		return
	}
	a.runTunnelStart(key, tunnelConfigFromProfile(profile, false))
}

func tunnelConfigFromProfile(profile model.TunnelProfile, confirmExposed bool) application.TunnelConfig {
	return application.TunnelConfig{
		ID: profile.ID, ProfileID: profile.ID, Name: profile.Name, Protocol: profile.Protocol,
		ListenHost: profile.ListenHost, ListenPort: profile.ListenPort,
		TargetHost: profile.TargetHost, TargetPort: profile.TargetPort, ConfirmExposed: confirmExposed,
	}
}

func (a *app) runTunnelStart(key string, cfg application.TunnelConfig) bool {
	if a.services == nil || a.services.Tunnels == nil {
		a.tunnelMsg.Set(uiT176)
		return false
	}
	if _, err := a.services.Tunnels.Start(context.Background(), key, cfg); err != nil {
		a.tunnelMsg.Set(err.Error())
		a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
		ui.Current().Toast(err.Error())
		return false
	}
	a.tunnelMsg.Set("")
	a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
	ui.Current().Toast(uiT394)
	return true
}

func (a *app) stopTunnelByID(key, id string) {
	if a.services != nil && a.services.Tunnels != nil {
		if err := a.services.Tunnels.StopTunnel(key, id); err != nil {
			a.tunnelMsg.Set(err.Error())
			ui.Current().Toast(err.Error())
		} else {
			a.tunnelMsg.Set("")
			ui.Current().Toast(uiT393)
		}
	}
	a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
}

func (a *app) stopAllTunnels(key string) {
	if a.services != nil && a.services.Tunnels != nil {
		_ = a.services.Tunnels.Stop(key)
	}
	a.tunnelMsg.Set("")
	a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
	ui.Current().Toast(uiT393)
}

func (a *app) stopTunnelsFor(key string) {
	if a.services != nil && a.services.Tunnels != nil {
		_ = a.services.Tunnels.Stop(key)
	}
	delete(a.tunnelDockOpen, key)
	if a.sessionDockMode[key] == "tunnel" {
		if a.aiDockOpen[key] && a.aiAssistantEnabled() {
			a.sessionDockMode[key] = "ai"
		} else {
			delete(a.sessionDockMode, key)
		}
	}
	a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
}

func (a *app) tunnelStartConfirmDialog() {
	message := func() string {
		a.tunnelStartConfirmOpen.Get()
		for _, profile := range a.tunnelProfiles.Get() {
			if profile.ID == a.tunnelStartProfileID {
				return fmt.Sprintf(uiT803, formatTunnelAddress(profile.ListenHost, profile.ListenPort))
			}
		}
		return uiT176
	}
	ui.AlertDialog(a.tunnelStartConfirmOpen, uiT307, message,
		ui.AlertButton{Label: uiT098, OnClick: func() { a.tunnelStartConfirmOpen.Set(false) }},
		ui.AlertButton{Label: uiT831, Destructive: true, OnClick: func() {
			a.tunnelStartConfirmOpen.Set(false)
			for _, profile := range a.tunnelProfiles.Peek() {
				if profile.ID == a.tunnelStartProfileID {
					a.runTunnelStart(a.tunnelStartPane, tunnelConfigFromProfile(profile, true))
					return
				}
			}
		}})
}
