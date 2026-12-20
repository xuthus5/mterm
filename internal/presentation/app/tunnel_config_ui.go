package app

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
	domaintunnel "mterm/internal/domain/tunnel"
)

func (a *app) openTunnelConfig() {
	a.overview.Set(2)
	if a.tunnelEditID == "" && strings.TrimSpace(a.tunnelCfgName.Peek()) == "" {
		a.newTunnelConfigForm()
	}
	a.refreshTunnelProfiles()
}

func (a *app) refreshTunnelProfiles() {
	if a == nil || a.services == nil || a.services.TunnelProfiles == nil {
		return
	}
	items, err := a.services.TunnelProfiles.List()
	if err != nil {
		a.tunnelConfigErr.Set(err.Error())
		return
	}
	a.tunnelProfiles.Set(items)
	if strings.TrimSpace(a.tunnelCfgHost.Peek()) == "" {
		hosts := a.hosts.Peek()
		if len(hosts) > 0 {
			a.tunnelCfgHost.Set(tunnelHostOption(hosts[0], hosts))
		}
	}
}

func (a *app) newTunnelConfigForm() {
	a.tunnelEditID = ""
	a.tunnelCfgName.Set("")
	a.tunnelCfgProto.Set(tunnelProtocolLabel(domaintunnel.ProtocolLocal))
	a.tunnelCfgListen.Set("127.0.0.1:8080")
	a.tunnelCfgTarget.Set("127.0.0.1:80")
	hosts := a.hosts.Peek()
	if len(hosts) > 0 {
		a.tunnelCfgHost.Set(tunnelHostOption(hosts[0], hosts))
	} else {
		a.tunnelCfgHost.Set("")
	}
	a.tunnelConfigErr.Set("")
}

func (a *app) editTunnelConfigForm(profile model.TunnelProfile) {
	a.tunnelEditID = profile.ID
	a.tunnelCfgName.Set(profile.Name)
	hosts := a.hosts.Peek()
	hostLabel := ""
	for _, host := range hosts {
		if host.ID == profile.HostID {
			hostLabel = tunnelHostOption(host, hosts)
			break
		}
	}
	a.tunnelCfgHost.Set(hostLabel)
	a.tunnelCfgProto.Set(tunnelProtocolLabel(profile.Protocol))
	a.tunnelCfgListen.Set(formatTunnelAddress(profile.ListenHost, profile.ListenPort))
	if profile.Protocol == domaintunnel.ProtocolSOCKS5 {
		a.tunnelCfgTarget.Set("")
	} else {
		a.tunnelCfgTarget.Set(formatTunnelAddress(profile.TargetHost, profile.TargetPort))
	}
	a.tunnelConfigErr.Set("")
}

func (a *app) saveTunnelConfig() {
	if a.services == nil || a.services.TunnelProfiles == nil {
		a.tunnelConfigErr.Set(uiT218)
		return
	}
	host, ok := a.tunnelHostByOption(a.tunnelCfgHost.Peek())
	if !ok {
		a.tunnelConfigErr.Set(uiT812)
		return
	}
	protocol := tunnelProtocolCode(a.tunnelCfgProto.Peek())
	listenHost, listenPort, err := parseHostPort(a.tunnelCfgListen.Peek(), "8080")
	if err != nil {
		a.tunnelConfigErr.Set(uiT280 + err.Error())
		return
	}
	targetHost, targetPort := "", 0
	if protocol != domaintunnel.ProtocolSOCKS5 {
		targetHost, targetPort, err = parseHostPort(a.tunnelCfgTarget.Peek(), "80")
		if err != nil {
			a.tunnelConfigErr.Set(uiT283 + err.Error())
			return
		}
	}
	saved, err := a.services.TunnelProfiles.Save(model.TunnelProfile{
		ID: a.tunnelEditID, Name: strings.TrimSpace(a.tunnelCfgName.Peek()), HostID: host.ID,
		Protocol: protocol, ListenHost: listenHost, ListenPort: listenPort,
		TargetHost: targetHost, TargetPort: targetPort,
	})
	if err != nil {
		a.tunnelConfigErr.Set(err.Error())
		return
	}
	a.refreshTunnelProfiles()
	a.editTunnelConfigForm(saved)
	ui.Current().Toast(uiT813)
}

func (a *app) duplicateTunnelConfig(id string) {
	if a.services == nil || a.services.TunnelProfiles == nil {
		return
	}
	saved, err := a.services.TunnelProfiles.Duplicate(id)
	if err != nil {
		a.tunnelConfigErr.Set(err.Error())
		return
	}
	a.refreshTunnelProfiles()
	a.editTunnelConfigForm(saved)
}

func (a *app) askDeleteTunnelConfig(profile model.TunnelProfile) {
	a.tunnelDeleteID = profile.ID
	a.tunnelDeleteName = profile.Name
	a.tunnelDeleteOpen.Set(true)
}

func (a *app) confirmDeleteTunnelConfig() {
	id := a.tunnelDeleteID
	a.tunnelDeleteOpen.Set(false)
	if id == "" || a.services == nil || a.services.TunnelProfiles == nil {
		return
	}
	if err := a.services.TunnelProfiles.Remove(id); err != nil {
		a.tunnelConfigErr.Set(err.Error())
		return
	}
	if a.tunnelEditID == id {
		a.newTunnelConfigForm()
	}
	a.refreshTunnelProfiles()
	ui.Current().Toast(uiT814)
}

func (a *app) tunnelDeleteDialog() {
	title := func() string {
		a.tunnelDeleteOpen.Get()
		return uiT804
	}
	message := func() string {
		a.tunnelDeleteOpen.Get()
		return fmt.Sprintf(uiT805, a.tunnelDeleteName)
	}
	ui.AlertDialog(a.tunnelDeleteOpen, title, message,
		ui.AlertButton{Label: uiT098},
		ui.AlertButton{Label: uiT088, Destructive: true, OnClick: a.confirmDeleteTunnelConfig},
	)
}

func tunnelHostOption(host model.Host, hosts []model.Host) string {
	label := host.Label()
	for _, other := range hosts {
		if other.ID != host.ID && other.Label() == label {
			return fmt.Sprintf("%s (%s)", label, host.ID)
		}
	}
	return label
}

func (a *app) tunnelHostByOption(option string) (model.Host, bool) {
	hosts := a.hosts.Peek()
	for _, host := range hosts {
		if tunnelHostOption(host, hosts) == option {
			return host, true
		}
	}
	return model.Host{}, false
}

func (a *app) tunnelHostName(hostID string) string {
	for _, host := range a.hosts.Peek() {
		if host.ID == hostID {
			return host.Label()
		}
	}
	return hostID
}

func tunnelProtocolLabel(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case domaintunnel.ProtocolRemote:
		return uiT798
	case domaintunnel.ProtocolSOCKS5:
		return uiT799
	default:
		return uiT797
	}
}

func tunnelProtocolCode(label string) string {
	switch strings.TrimSpace(label) {
	case uiT798:
		return domaintunnel.ProtocolRemote
	case uiT799:
		return domaintunnel.ProtocolSOCKS5
	default:
		return domaintunnel.ProtocolLocal
	}
}

func tunnelProtocolShort(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case domaintunnel.ProtocolRemote:
		return uiT824
	case domaintunnel.ProtocolSOCKS5:
		return uiT825
	default:
		return uiT823
	}
}

func formatTunnelAddress(host string, port int) string {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" && port <= 0 {
		return ""
	}
	if port <= 0 {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func tunnelTargetText(profile model.TunnelProfile) string {
	if profile.Protocol == domaintunnel.ProtocolSOCKS5 {
		return uiT816
	}
	return formatTunnelAddress(profile.TargetHost, profile.TargetPort)
}

const (
	tunnelRuntimeSessionColWidth  float32 = 110
	tunnelRuntimeProtocolColWidth float32 = 52
	tunnelRuntimeStateColWidth    float32 = 52
)

type tunnelRuntimeEntry struct {
	paneKey  string
	session  string
	snapshot application.TunnelSnapshot
}

func (a *app) tunnelRuntimeEntries() []tunnelRuntimeEntry {
	if a.services == nil || a.services.Tunnels == nil {
		return nil
	}
	byPane := a.services.Tunnels.AllSnapshots()
	if len(byPane) == 0 {
		return nil
	}
	panes := make([]string, 0, len(byPane))
	for paneKey := range byPane {
		panes = append(panes, paneKey)
	}
	sort.Strings(panes)
	out := make([]tunnelRuntimeEntry, 0)
	for _, paneKey := range panes {
		tabKey := tabOf(paneKey)
		session := tabKey
		if host, ok := a.hostByKey(tabKey); ok {
			session = host.Label()
		}
		for _, snapshot := range byPane[paneKey] {
			out = append(out, tunnelRuntimeEntry{paneKey: paneKey, session: session, snapshot: snapshot})
		}
	}
	return out
}

func tunnelRuntimeTarget(snapshot application.TunnelSnapshot) string {
	if strings.EqualFold(snapshot.Protocol, domaintunnel.ProtocolSOCKS5) {
		return uiT816
	}
	return snapshot.Target
}

func tunnelRuntimeStateTone(state string) s.Color {
	switch state {
	case "running":
		return s.Palette.Success
	case "error":
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

func (a *app) tunnelRuntimeOverview(entries []tunnelRuntimeEntry) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(0, 24, 10, 24), s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Icon(iconTunnel).Style(iconStyle(13), s.TextColor(s.Palette.Accent))
			ui.Text(uiT834).Style(s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text)))
			ui.Spacer()
			if len(entries) > 0 {
				a.outlineButton(uiT062, a.stopAllRuntimeTunnels)
			}
		})
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
			if len(entries) == 0 {
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Align(s.Center)).Children(func() {
					ui.Text(uiT835).Style(muted12)
				})
				return
			}
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(190)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
					a.tunnelRuntimeOverviewHeader()
					for _, entry := range entries {
						entry := entry
						a.tunnelRuntimeOverviewRow(entry)
					}
				})
			})
		})
	})
}

func (a *app) tunnelRuntimeOverviewHeader() {
	ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Height(28),
		s.Padding(0, 8), s.NoShrink(true), s.Background(s.Palette.Background),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))).Children(func() {
		ui.Text(uiT044).Style(listFixedCellStyle(tunnelRuntimeSessionColWidth, s.FontSize(10),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT558).Style(listFixedCellStyle(tunnelRuntimeProtocolColWidth, s.FontSize(10),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT103).Style(listGrowCellStyle(1, 0, s.FontSize(10),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT833).Style(listFixedCellStyle(tunnelRuntimeStateColWidth, s.FontSize(10),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Row().Style(s.Width(tunnelActionColWidth), s.NoShrink(true), s.Justify(s.End)).Children(func() {
			ui.Text(uiT703).Style(listCellStyle(s.FontSize(10), s.FontWeight(s.Medium),
				s.TextColor(s.Palette.TextMuted)))
		})
	})
}

func (a *app) tunnelRuntimeOverviewRow(entry tunnelRuntimeEntry) {
	snapshot := entry.snapshot
	name := snapshot.Name
	if name == "" {
		name = snapshot.Listen
	}
	state := tunnelStateLabel(snapshot.State)
	tone := tunnelRuntimeStateTone(snapshot.State)
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(6, 8), s.Gap(4),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
			ui.Text(entry.session).Style(listFixedCellStyle(tunnelRuntimeSessionColWidth, s.FontSize(11),
				s.TextColor(s.Palette.Text))).Tooltip(entry.session)
			ui.Text(tunnelProtocolShort(snapshot.Protocol)).Style(listFixedCellStyle(tunnelRuntimeProtocolColWidth,
				s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(tunnelProtocolLabel(snapshot.Protocol))
			ui.Text(name).Style(listGrowCellStyle(1, 0, s.FontSize(11), s.FontWeight(s.Medium),
				s.TextColor(s.Palette.Text))).Tooltip(name)
			ui.Text(state).Style(listFixedCellStyle(tunnelRuntimeStateColWidth, s.FontSize(9), s.TextColor(tone)))
			ui.Row().Style(s.Width(tunnelActionColWidth), s.NoShrink(true), s.Justify(s.End)).Children(func() {
				a.tunnelStopButton(fmt.Sprintf("%s %s %s", uiT827, entry.session, name),
					func() { a.stopTunnelByID(entry.paneKey, snapshot.ID) })
			})
		})
		bind := snapshot.Listen + " → " + tunnelRuntimeTarget(snapshot)
		ui.Text(bind).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono, s.FontSize(10),
			s.TextColor(s.Palette.TextMuted))).Tooltip(bind)
		if snapshot.Error != "" {
			ui.Text(snapshot.Error).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), s.FontSize(10),
				s.TextColor(s.Palette.Danger))).Tooltip(snapshot.Error)
		}
	})
}

func (a *app) stopAllRuntimeTunnels() {
	var errs []error
	if a.services != nil && a.services.Tunnels != nil {
		snapshots := a.services.Tunnels.AllSnapshots()
		panes := make([]string, 0, len(snapshots))
		for paneKey := range snapshots {
			panes = append(panes, paneKey)
		}
		sort.Strings(panes)
		for _, paneKey := range panes {
			if err := a.services.Tunnels.Stop(paneKey); err != nil {
				errs = append(errs, err)
			}
		}
	}
	a.tunnelVersion.Set(a.tunnelVersion.Peek() + 1)
	if len(errs) > 0 {
		ui.Current().Toast(errors.Join(errs...).Error())
		return
	}
	ui.Current().Toast(uiT393)
}

func (a *app) tunnelConfigPage() {
	ui.Dynamic(func() {
		_ = a.rev.Get()
		a.tunnelVersion.Get()
		profiles := a.tunnelProfiles.Get()
		hosts := a.hosts.Get()
		_ = a.tunnelConfigErr.Get()
		query := strings.TrimSpace(a.tunnelQuery.Get())
		visible := filterTunnelProfiles(profiles, hosts, query)
		availableWidth := a.winW.Get()
		if !a.collapsed.Get() {
			availableWidth -= a.sideW.Get()
		}
		compact := availableWidth < 900
		stacked := availableWidth < 760
		runtimeEntries := a.tunnelRuntimeEntries()

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(20, 24, 10, 24)).Children(func() {
				ui.Column().Style(s.Gap(3)).Children(func() {
					ui.Text(uiT395).Style(s.Of(s.FontSize(20), s.FontWeight(s.Bold)))
					ui.Text(uiT792).Style(muted12)
				})
				ui.Spacer()
				a.outlineButton(uiT094, a.refreshTunnelProfiles)
				a.outlineButton(uiT793, func() { a.newTunnelConfigForm() })
			})
			a.tunnelRuntimeOverview(runtimeEntries)
			if stacked {
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(4, 24, 24, 24), s.Gap(12)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(200), s.NoShrink(true)).Children(func() {
						a.tunnelConfigListPane(profiles, hosts, visible, compact)
					})
					a.tunnelConfigEditor(true)
				})
			} else {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Stretch), s.Grow(1), s.MinHeight(0),
					s.Padding(4, 24, 24, 24), s.Gap(16)).Children(func() {
					a.tunnelConfigListPane(profiles, hosts, visible, compact)
					a.tunnelConfigEditor(false)
				})
			}
		})
	})
}

func (a *app) tunnelConfigListPane(profiles []model.TunnelProfile, hosts []model.Host, visible []model.TunnelProfile, compact bool) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Gap(10)).Children(func() {
		ui.SearchField(a.tunnelQuery).Placeholder(uiT830).Label(uiT830).Style(s.Of(
			s.Width(s.Fill), s.Height(30), s.FontSize(12), s.Padding(4, 26, 4, 28),
			s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong), s.Radius(3)))
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
			a.tunnelConfigListHeader(compact)
			ui.Divider()
			if len(profiles) == 0 {
				a.tunnelConfigEmptyState(uiT795, uiT796)
				return
			}
			if len(visible) == 0 {
				a.tunnelConfigEmptyState(uiT819, uiT796)
				return
			}
			ui.List[model.TunnelProfile, string](visible, func(profile model.TunnelProfile) string { return profile.ID },
				func(profile model.TunnelProfile, row ui.ListRow) {
					a.tunnelConfigRow(profile, hosts, compact, row)
				}).RowHeight(44).
				RowLabel(func(profile model.TunnelProfile) string { return profile.Name }).
				RowStyle(listRowStyle(s.Of(
					s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Padding(0, 10),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				))).
				Label(uiT395).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		})
	})
}

func (a *app) tunnelConfigListHeader(compact bool) {
	ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Height(30),
		s.Padding(0, 10), s.NoShrink(true), s.Background(s.Palette.Background))).Children(func() {
		ui.Text(uiT103).Style(s.Of(listGrowCellStyle(1.0, 0), s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		if !compact {
			ui.Text(uiT039).Style(s.Of(listGrowCellStyle(0.8, 0), s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		}
		ui.Text(uiT558).Style(listFixedCellStyle(76, s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT821).Style(listFixedCellStyle(130, s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		if !compact {
			ui.Text(uiT822).Style(s.Of(listGrowCellStyle(1.1, 0), s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		}
	})
}

func (a *app) tunnelConfigRow(profile model.TunnelProfile, hosts []model.Host, compact bool, row ui.ListRow) {
	hostName := profile.HostID
	for _, host := range hosts {
		if host.ID == profile.HostID {
			hostName = host.Label()
			break
		}
	}
	listen := formatTunnelAddress(profile.ListenHost, profile.ListenPort)
	target := tunnelTargetText(profile)
	row.Element().OnClick(func() { a.editTunnelConfigForm(profile) })
	row.Element().ContextMenu(func(menu *ui.Menu) {
		menu.Item(uiT319).OnClick(func() { a.editTunnelConfigForm(profile) })
		menu.Item(uiT826).OnClick(func() { a.duplicateTunnelConfig(profile.ID) })
		menu.Separator()
		menu.Item(uiT088).Danger().OnClick(func() { a.askDeleteTunnelConfig(profile) })
	})
	ui.Text(profile.Name).Style(listGrowCellStyle(1.0, 0, s.FontSize(12), s.FontWeight(s.Medium),
		s.TextColor(s.Palette.Text))).Tooltip(profile.Name)
	if !compact {
		ui.Text(hostName).Style(listGrowCellStyle(0.8, 0, s.FontSize(11),
			s.TextColor(s.Palette.TextMuted))).Tooltip(hostName)
	}
	ui.Text(tunnelProtocolShort(profile.Protocol)).Style(listFixedCellStyle(76, s.FontSize(11),
		s.TextColor(s.Palette.TextMuted))).Tooltip(tunnelProtocolLabel(profile.Protocol))
	ui.Text(listen).Style(listFixedCellStyle(130, mono, s.FontSize(10),
		s.TextColor(s.Palette.Text))).Tooltip(listen)
	if !compact {
		ui.Text(target).Style(listGrowCellStyle(1.1, 0, mono, s.FontSize(10),
			s.TextColor(s.Palette.TextMuted))).Tooltip(target)
	}
}

func (a *app) tunnelConfigEmptyState(title, description string) {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(20)).Children(func() {
		ui.Icon(iconTunnel).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.TextMuted))
		ui.Text(title).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium)))
		ui.Text(description).Style(muted12)
	})
}

func (a *app) tunnelConfigEditor(stacked bool) {
	ui.Dynamic(func() {
		hosts := a.hosts.Get()
		hostOptions := make([]string, 0, len(hosts))
		for _, host := range hosts {
			hostOptions = append(hostOptions, tunnelHostOption(host, hosts))
		}
		protocolLabel := a.tunnelCfgProto.Get()
		listen := a.tunnelCfgListen.Get()
		target := a.tunnelCfgTarget.Get()
		errMsg := a.tunnelConfigErr.Get()
		editing := a.tunnelEditID != ""

		attrs := []s.Attr{s.Width(float32(350)), s.NoShrink(true), s.Height(s.Fill), s.MinHeight(0),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)}
		if stacked {
			attrs = []s.Attr{s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)}
		}
		ui.Column().Style(attrs...).Children(func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(14), s.Gap(10)).Children(func() {
					title := uiT793
					if editing {
						title = uiT794
					}
					ui.Text(title).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
					if len(hosts) == 0 {
						ui.Text(uiT812).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Warning)))
						return
					}
					tunnelField(uiT103, func() {
						ui.TextInput(a.tunnelCfgName).Placeholder(uiT103).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12)).Label(uiT103)
					})
					ui.Column().Style(s.Gap(4)).Children(func() {
						ui.Text(uiT039).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
						ui.Select(a.tunnelCfgHost, hostOptions).Label(uiT039).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
					})
					ui.Column().Style(s.Gap(4)).Children(func() {
						ui.Text(uiT558).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
						ui.Select(a.tunnelCfgProto, []string{uiT797, uiT798, uiT799}).Label(uiT558).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
					})
					tunnelField(uiT800, func() {
						ui.TextInput(a.tunnelCfgListen).Placeholder("127.0.0.1:8080").Style(s.Width(s.Fill), s.Height(30), s.FontSize(12)).Label(uiT800)
					})
					protocol := tunnelProtocolCode(protocolLabel)
					if protocol == domaintunnel.ProtocolSOCKS5 {
						ui.Text(uiT802).Style(muted12)
					} else {
						tunnelField(uiT801, func() {
							ui.TextInput(a.tunnelCfgTarget).Placeholder("127.0.0.1:80").Style(s.Width(s.Fill), s.Height(30), s.FontSize(12)).Label(uiT801)
						})
					}
					if host, port, err := parseHostPort(listen, "8080"); err == nil && domaintunnel.IsExposed(host) {
						ui.Text(fmt.Sprintf(uiT803, formatTunnelAddress(host, port))).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Warning)))
					}
					if preview := tunnelConfigPreview(protocol, listen, target); preview != "" {
						ui.Text(preview).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono, s.FontSize(10),
							s.TextColor(s.Palette.TextMuted))).Tooltip(preview)
					}
					if errMsg != "" {
						ui.Text(errMsg).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
					}
					ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
						if editing {
							a.outlineButton(uiT826, func() { a.duplicateTunnelConfig(a.tunnelEditID) })
							a.outlineButton(uiT088, func() {
								for _, profile := range a.tunnelProfiles.Peek() {
									if profile.ID == a.tunnelEditID {
										a.askDeleteTunnelConfig(profile)
										return
									}
								}
							})
						}
						ui.Spacer()
						label := uiT050
						if editing {
							label = uiT052
						}
						ui.PrimaryButton(label).OnClick(a.saveTunnelConfig)
					})
				})
			})
		})
	})
}

func tunnelField(label string, build func()) {
	ui.Column().Style(s.Gap(4)).Children(func() {
		ui.Text(label).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
		build()
	})
}

func tunnelConfigPreview(protocol, listen, target string) string {
	lh, lp, err := parseHostPort(listen, "8080")
	if err != nil {
		return ""
	}
	listenAddr := formatTunnelAddress(lh, lp)
	switch protocol {
	case domaintunnel.ProtocolSOCKS5:
		return "-D " + listenAddr
	case domaintunnel.ProtocolRemote:
		th, tp, err := parseHostPort(target, "80")
		if err != nil {
			return ""
		}
		return "-R " + listenAddr + " → " + formatTunnelAddress(th, tp)
	default:
		th, tp, err := parseHostPort(target, "80")
		if err != nil {
			return ""
		}
		return "-L " + listenAddr + " → " + formatTunnelAddress(th, tp)
	}
}

func filterTunnelProfiles(items []model.TunnelProfile, hosts []model.Host, query string) []model.TunnelProfile {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return items
	}
	hostNames := make(map[string]string, len(hosts))
	for _, host := range hosts {
		hostNames[host.ID] = host.Label()
	}
	out := make([]model.TunnelProfile, 0, len(items))
	for _, item := range items {
		text := strings.ToLower(strings.Join([]string{
			item.Name, hostNames[item.HostID], item.HostID, item.Protocol,
			tunnelProtocolShort(item.Protocol), tunnelProtocolLabel(item.Protocol),
			formatTunnelAddress(item.ListenHost, item.ListenPort), tunnelTargetText(item),
		}, " "))
		if strings.Contains(text, query) {
			out = append(out, item)
		}
	}
	return out
}
