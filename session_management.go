package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/model"
)

const (
	sessionColumnGap       = 10
	sessionLeadingWidth    = 32
	sessionAuthWidth       = 70
	sessionActionWidth     = 100
	sessionNameGrow        = 1.2
	sessionEndpointGrow    = 1.8
	sessionGroupGrow       = 1.0
	sessionNameMaxWidth    = 320
	sessionCompactMaxWidth = 640
)

func sessionColumnStyle(grow, maxWidth float32) s.Attr {
	return listGrowCellStyle(grow, maxWidth)
}

func (a *app) sessionManagementList() {
	ui.Dynamic(func() {
		hosts := slices.Clone(a.hosts.Get())
		groups := slices.Clone(a.groups.Get())
		_ = a.tabs.Get()
		if len(hosts) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
				s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Icon(iconServer).Style(s.Width(30), s.Height(30), s.TextColor(s.Palette.TextMuted))
				ui.Text(uiT704).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
				ui.Text(uiT705).Style(muted12)
			})
			return
		}

		groupNames := make(map[string]string, len(groups))
		groupOrder := make(map[string]int, len(groups))
		for i, group := range groups {
			groupNames[group.ID] = group.Name
			groupOrder[group.ID] = i
		}
		sort.SliceStable(hosts, func(i, j int) bool {
			left, right := hosts[i], hosts[j]
			leftOrder, leftOK := groupOrder[left.GroupID]
			rightOrder, rightOK := groupOrder[right.GroupID]
			if left.GroupID == "" {
				leftOrder, leftOK = len(groups), true
			}
			if right.GroupID == "" {
				rightOrder, rightOK = len(groups), true
			}
			if leftOK != rightOK {
				return leftOK
			}
			if leftOrder != rightOrder {
				return leftOrder < rightOrder
			}
			if left.Sort != right.Sort {
				return left.Sort < right.Sort
			}
			return strings.Compare(strings.ToLower(left.Label()), strings.ToLower(right.Label())) < 0
		})

		availableWidth := a.winW.Get()
		if !a.collapsed.Get() {
			availableWidth -= a.sideW.Get()
		}
		compact := availableWidth < sessionCompactMaxWidth
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
			a.sessionManagementHeader(compact)
			ui.Divider()
			ui.List[model.Host, string](hosts, func(host model.Host) string { return host.ID }, func(host model.Host, row ui.ListRow) {
				a.sessionManagementRow(host, groupNames[host.GroupID], row, compact)
			}).RowHeight(46).
				RowLabel(func(host model.Host) string { return host.Label() }).
				RowStyle(listRowStyle(s.Of(
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.Gap(sessionColumnGap),
					s.Padding(0, 10),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(s.Palette.Border),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				))).
				Label(uiT045).
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		})
	})
}

func (a *app) sessionManagementHeader(compact bool) {
	muted := listCellStyle(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(sessionColumnGap), s.Height(30), s.Padding(0, 10),
		s.NoShrink(true), s.Background(s.Palette.Background))).Children(func() {
		ui.Box().Style(s.Width(sessionLeadingWidth), s.NoShrink(true))
		ui.Text(uiT044).Style(s.Of(sessionColumnStyle(sessionNameGrow, sessionNameMaxWidth), s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT702).Style(s.Of(sessionColumnStyle(sessionEndpointGrow, 0), s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		if !compact {
			ui.Text(uiT079).Style(s.Of(sessionColumnStyle(sessionGroupGrow, 0), s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
			ui.Text(uiT022).Style(muted, s.Width(sessionAuthWidth))
		}
		ui.Text(uiT703).Style(muted, s.Width(sessionActionWidth))
	})
}

func (a *app) sessionManagementRow(host model.Host, groupName string, row ui.ListRow, compact bool) {
	if groupName == "" {
		groupName = uiT244
	}
	endpoint := fmt.Sprintf("%s@%s", host.User, host.Address())
	status := a.tabState(host.ID).status
	row.Element().Label(host.Label())
	row.Element().OnClick(func() { a.openManagedHost(host.ID) })
	row.Element().ContextMenu(func(menu *ui.Menu) {
		menu.Item(uiT195).OnClick(func() { a.openManagedHost(host.ID) })
		menu.Item(uiT120).OnClick(func() { a.duplicateHost(host) })
		menu.Separator()
		menu.Item(uiT321).OnClick(func() { a.openHostForm(&host) })
		menu.Item(uiT090).OnClick(func() { a.deleteHost(host.ID) })
	})

	ui.Box().Style(s.Width(8), s.Height(8), s.Radius(999), s.NoShrink(true), s.Background(func() s.Color {
		switch status {
		case "connected":
			return s.Palette.Success
		case "connecting":
			return s.Palette.Warning
		case "failed":
			return s.Palette.Danger
		default:
			return s.Palette.TextMuted
		}
	}()))
	ui.Icon(iconServer).Style(iconStyle(14), s.TextColor(s.Palette.TextMuted))
	ui.Text(host.Label()).Tooltip(host.Label()).Style(s.Of(sessionColumnStyle(sessionNameGrow, sessionNameMaxWidth), s.FontSize(12), s.FontWeight(s.Medium)))
	ui.Text(endpoint).Tooltip(endpoint).Style(s.Of(sessionColumnStyle(sessionEndpointGrow, 0), mono, s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
	if !compact {
		ui.Text(groupName).Tooltip(groupName).Style(s.Of(sessionColumnStyle(sessionGroupGrow, 0), s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
		ui.Text(authModeLabel(host.Auth)).Style(listFixedCellStyle(sessionAuthWidth,
			s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
	}
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(3), s.Width(sessionActionWidth), s.NoShrink(true)).Children(func() {
		a.smallIconButton(iconTerminal, fmt.Sprintf("%s %s", uiT372, host.Label()), func() { a.openManagedHost(host.ID) })
		a.smallIconButton(iconPencil, fmt.Sprintf("%s %s", uiT321, host.Label()), func() { a.openHostForm(&host) })
		a.smallIconButton(iconCopy, fmt.Sprintf("%s %s", uiT120, host.Label()), func() { a.duplicateHost(host) })
		a.smallIconButton(iconTrash, fmt.Sprintf("%s %s", uiT090, host.Label()), func() { a.deleteHost(host.ID) })
	})
}

func (a *app) openManagedHost(id string) {
	a.openHost(id)
	a.nav.Set(1)
}

func (a *app) duplicateHost(host model.Host) {
	if a.store == nil {
		ui.Current().Toast(uiT218)
		return
	}
	duplicate := host
	duplicate.ID = ""
	duplicate.Name = host.Label() + uiT001
	duplicate.CreatedAt = time.Time{}
	duplicate.UpdatedAt = time.Time{}
	duplicate.LastConnectedAt = time.Time{}
	duplicate.Sort = 0
	if _, err := a.store.AddHost(duplicate); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
	ui.Current().Toast(uiT164 + host.Label())
}
