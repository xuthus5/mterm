package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/presentation/pages"
)

const (
	trustedColumnGap       = 10
	trustedHostGrow        = 1.2
	trustedHostMaxWidth    = 280
	trustedSessionGrow     = 1.15
	trustedAlgorithmWidth  = 112
	trustedFingerprintGrow = 2.0
	trustedActionWidth     = 30
	trustedCompactMaxWidth = 760
)

type trustedHostRow = pages.TrustedHostRow
type trustedHostEndpoint = pages.TrustedHostEndpoint

func (a *app) openTrustedHosts() {
	a.overview.Set(3)
	a.trustedQuery.Set("")
	a.refreshTrustedHosts()
}

func (a *app) refreshTrustedHosts() {
	if a.services == nil {
		a.trustedEntries.Set(nil)
		a.trustedErr.Set(uiT027)
		return
	}
	entries, err := a.services.HostKeys.List()
	if err != nil {
		a.trustedEntries.Set(nil)
		a.trustedErr.Set(err.Error())
		return
	}
	a.trustedErr.Set("")
	a.trustedEntries.Set(entries)
}

func (a *app) trustedHostsPage() {
	ui.Dynamic(func() {
		entries := a.trustedEntries.Get()
		query := a.trustedQuery.Get()
		hosts := a.hosts.Get()
		groups := a.groups.Get()
		errMsg := a.trustedErr.Get()

		groupNames := make(map[string]string, len(groups))
		for _, group := range groups {
			groupNames[group.ID] = group.Name
		}
		rows := groupTrustedHostRows(entries)
		for i := range rows {
			rows[i].Sessions = matchTrustedHostSessions(rows[i].Host, hosts)
		}
		visible := filterTrustedHostRows(rows, groupNames, query)
		visibleEntries := 0
		for _, row := range visible {
			visibleEntries += row.EntryCount
		}

		availableWidth := a.winW.Get()
		if !a.collapsed.Get() {
			availableWidth -= a.sideW.Get()
		}
		compact := availableWidth < trustedCompactMaxWidth

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
			a.trustedHostsPageHeader()
			ui.Column().Style(s.Padding(4, 24, 24, 24), s.Grow(1), s.MinHeight(0), s.Gap(10)).Children(func() {
				if errMsg != "" {
					a.trustedHostsErrorBanner(errMsg)
				}
				if len(entries) == 0 {
					if errMsg == "" {
						trustedHostsEmptyState(iconShield, uiT361, uiT775)
					}
					return
				}

				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MaxWidth(420), s.MinWidth(0)).Children(func() {
						ui.SearchField(a.trustedQuery).Placeholder(uiT770).Label(uiT770).Style(s.Of(
							s.Width(s.Fill), s.Height(30), s.FontSize(12), s.Padding(4, 26, 4, 28),
							s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong), s.Radius(3)))
					})
					ui.Spacer()
					ui.Text(fmt.Sprintf(uiT777, visibleEntries)).Style(s.Of(
						s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
				})

				if len(visible) == 0 {
					trustedHostsEmptyState(iconSearch, uiT776, uiT213)
					return
				}

				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(s.Palette.Surface),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
					trustedHostsHeader(compact)
					ui.Divider()
					ui.List[trustedHostRow, string](visible, func(row trustedHostRow) string { return row.Host }, func(row trustedHostRow, listRow ui.ListRow) {
						a.trustedHostRowView(row, groupNames, compact)
					}).RowHeight(54).
						RowLabel(func(row trustedHostRow) string { return row.Host }).
						RowStyle(listRowStyle(s.Of(
							s.Direction(s.Horizontal),
							s.Align(s.Center),
							s.Gap(trustedColumnGap),
							s.Padding(0, 10),
							s.BorderWidth(0, 0, 1, 0),
							s.BorderColor(s.Palette.Border),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						))).
						Label(uiT159).
						Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
				})
			})
		})
	})
}

func (a *app) trustedHostsPageHeader() {
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(12), s.Padding(20, 24, 10, 24)).Children(func() {
		ui.Icon(iconShield).Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.Accent), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(uiT159).Style(s.Of(s.FontSize(20), s.FontWeight(s.Bold)))
			ui.Text(uiT251).Style(muted12)
		})
		a.outlineButton(uiT094, a.refreshTrustedHosts)
	})
}

func (a *app) trustedHostsErrorBanner(message string) {
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(10, 12),
		s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Danger)).Children(func() {
		ui.Icon(iconInfo).Style(iconStyle(14), s.TextColor(s.Palette.Danger), s.NoShrink(true))
		ui.Text(message).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.Danger), s.Grow(1), s.MinWidth(0)))
		a.outlineButton(uiT389, a.refreshTrustedHosts)
	})
}

func trustedHostsEmptyState(icon *ui.SVG, title, description string) {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
		s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Icon(icon).Style(s.Width(30), s.Height(30), s.TextColor(s.Palette.TextMuted))
		ui.Text(title).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
		if description != "" {
			ui.Text(description).Style(muted12)
		}
	})
}

func trustedHostsHeader(compact bool) {
	ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(trustedColumnGap), s.Height(30),
		s.Padding(0, 10), s.NoShrink(true), s.Background(s.Palette.Background))).Children(func() {
		headerText := func(text string, attrs ...s.Attr) {
			all := []s.Attr{s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)}
			all = append(all, attrs...)
			ui.Text(text).Style(s.Of(all...))
		}
		headerText(uiT039, trustedClipStyle(trustedHostGrow, trustedHostMaxWidth))
		if !compact {
			headerText(uiT771, trustedClipStyle(trustedSessionGrow, 0))
			headerText(uiT772, listFixedCellStyle(trustedAlgorithmWidth))
		}
		headerText(uiT773, trustedClipStyle(trustedFingerprintGrow, 0))
		headerText(uiT703, listFixedCellStyle(trustedActionWidth))
	})
}

func (a *app) trustedHostRowView(row trustedHostRow, groupNames map[string]string, compact bool) {
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6),
		trustedFlexStyle(trustedHostGrow, trustedHostMaxWidth)).Children(func() {
		ui.Text(row.Host).Tooltip(row.Host).Style(listGrowCellStyle(1, 0,
			mono, s.FontSize(11), s.TextColor(s.Palette.Text)))
		if marker := strings.Join(row.Markers, " "); marker != "" {
			ui.Badge(marker).Tooltip(marker).Style(s.Of(s.FontSize(9), s.Padding(1, 5), s.NoShrink(true)))
		}
	})

	if !compact {
		ui.Column().Style(trustedFlexStyle(trustedSessionGrow, 0), s.Gap(1)).Children(func() {
			if len(row.Sessions) == 0 {
				ui.Text(uiT774).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0),
					s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				return
			}
			first := row.Sessions[0]
			ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4))).Children(func() {
				label := first.Label()
				ui.Text(label).Tooltip(label).Style(listGrowCellStyle(1, 0,
					s.FontSize(12), s.FontWeight(s.Medium)))
				if len(row.Sessions) > 1 {
					ui.Text(fmt.Sprintf("+%d", len(row.Sessions)-1)).Style(s.Of(
						s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
				}
			})
			detail := trustedSessionDetail(first, groupNames)
			ui.Text(detail).Tooltip(trustedSessionsTooltip(row.Sessions, groupNames)).Style(listCellStyle(
				s.Width(s.Fill), s.MinWidth(0), s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
		})

		algorithm := strings.Join(row.Algorithms, ", ")
		ui.Text(algorithm).Tooltip(algorithm).Style(listFixedCellStyle(trustedAlgorithmWidth,
			s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
	}

	ui.Column().Style(trustedFlexStyle(trustedFingerprintGrow, 0), s.Gap(1)).Children(func() {
		if len(row.Fingerprints) == 0 {
			ui.Text("-").Style(s.Of(mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
			return
		}
		shown := row.Fingerprints
		if len(shown) > 2 {
			shown = shown[:2]
		}
		for _, fingerprint := range shown {
			ui.Text(fingerprint).Tooltip(strings.Join(row.Fingerprints, "\n")).Style(listCellStyle(
				s.Width(s.Fill), s.MinWidth(0), mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
		}
		if extra := len(row.Fingerprints) - len(shown); extra > 0 {
			ui.Text(fmt.Sprintf("+%d", extra)).Style(s.Of(
				s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
		}
	})

	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End),
		s.Width(trustedActionWidth), s.NoShrink(true)).Children(func() {
		a.smallIconButton(iconTrash, fmt.Sprintf("%s %s", uiT088, row.Host), func() {
			a.askDeleteTrustedHost(row)
		})
	})
}

func (a *app) askDeleteTrustedHost(row trustedHostRow) {
	if strings.TrimSpace(row.Host) == "" {
		return
	}
	a.trustedDeleteHost = row.Host
	a.trustedDeleteOpen.Set(true)
}

func (a *app) trustedHostDeleteDialog() {
	title := func() string {
		if host := a.trustedDeleteHost; host != "" {
			return fmt.Sprintf(uiT779, host)
		}
		return uiT778
	}
	message := func() string {
		host := a.trustedDeleteHost
		if host == "" {
			return uiT251
		}
		count := 0
		for _, entry := range a.trustedEntries.Get() {
			if entry.Host == host {
				count++
			}
		}
		if count == 0 {
			return uiT251
		}
		return fmt.Sprintf(uiT780, host, count)
	}
	ui.AlertDialog(a.trustedDeleteOpen, title, message,
		ui.AlertButton{Label: uiT423, OnClick: func() { a.trustedDeleteHost = "" }},
		ui.AlertButton{Label: uiT422, Destructive: true, OnClick: a.confirmDeleteTrustedHost},
	)
}

func (a *app) confirmDeleteTrustedHost() {
	host := a.trustedDeleteHost
	if host == "" {
		a.trustedDeleteOpen.Set(false)
		return
	}
	if a.services == nil {
		ui.Current().Toast(uiT027)
		a.trustedDeleteHost = ""
		a.trustedDeleteOpen.Set(false)
		return
	}
	n, err := a.services.HostKeys.RemoveHost(host)
	if err != nil {
		ui.Current().Toast(err.Error())
		a.trustedDeleteHost = ""
		return
	}
	a.trustedDeleteHost = ""
	a.trustedDeleteOpen.Set(false)
	a.refreshTrustedHosts()
	if n > 0 {
		ui.Current().Toast(fmt.Sprintf(uiT161, n, host))
	}
}

func groupTrustedHostRows(entries []model.TrustedHostEntry) []trustedHostRow {
	return pages.GroupTrustedHostRows(entries)
}

func matchTrustedHostSessions(hostField string, sessions []model.Host) []model.Host {
	return pages.MatchTrustedHostSessions(hostField, sessions)
}

func trustedHostFieldMatchesSession(hostField string, session model.Host) bool {
	return pages.TrustedHostFieldMatchesSession(hostField, session)
}

func parseTrustedHostEndpoint(raw string) (trustedHostEndpoint, bool) {
	return pages.ParseTrustedHostEndpoint(raw)
}

func normalizeTrustedHostName(value string) string { return pages.NormalizeTrustedHostName(value) }

func trustedHostPatternMatches(pattern, address string) bool {
	return pages.TrustedHostPatternMatches(pattern, address)
}

func filterTrustedHostRows(rows []trustedHostRow, groupNames map[string]string, query string) []trustedHostRow {
	return pages.FilterTrustedHostRows(rows, groupNames, query)
}

func trustedHostRowSearchText(row trustedHostRow, groupNames map[string]string) string {
	return pages.TrustedHostRowSearchText(row, groupNames)
}

func trustedSessionDetail(session model.Host, groupNames map[string]string) string {
	return pages.TrustedSessionDetail(session, groupNames, uiT244)
}

func trustedSessionsTooltip(sessions []model.Host, groupNames map[string]string) string {
	return pages.TrustedSessionsTooltip(sessions, groupNames, uiT244)
}

func trustedFlexStyle(grow, maxWidth float32) s.Attr {
	return listGrowStyle(grow, maxWidth)
}

func trustedClipStyle(grow, maxWidth float32) s.Attr {
	return listGrowCellStyle(grow, maxWidth)
}
