package app

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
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
	sessionGroupLeadWidth  = 20
	sessionGroupCountWidth = 84
	sessionGroupActionW    = 104
	ungroupedGroupID       = "__loose"
	ungroupedTreeKey       = "f:" + ungroupedGroupID
)

func sessionColumnStyle(grow, maxWidth float32) s.Attr {
	return listGrowCellStyle(grow, maxWidth)
}

func (a *app) sessionCreateMenuButton() {
	ui.Button("").Label(uiT837).Tooltip(uiT837).Style(s.Of(
		s.Height(30), s.Padding(0, 10), s.Gap(4), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Radius(3), s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
		s.TextColor(s.Palette.TextMuted), s.FontSize(11), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)).PopoverMenuButton(func(menu *ui.Menu) {
		menu.Item(uiT227).OnClick(a.openNewSessionFromCurrentFilter)
		menu.Item(uiT838).OnClick(a.openGroupCreateDialog)
	}).Children(func() {
		ui.Icon(iconPlus).Style(iconStyle(12))
		ui.Text(uiT837).Style(s.FontSize(11))
	})
}

func (a *app) sessionAssetTabs() {
	ui.Dynamic(func() {
		hosts := a.hosts.Get()
		groups := a.groups.Get()
		groupCount := len(groups)
		for _, host := range hosts {
			if host.GroupID == "" {
				groupCount++
				break
			}
		}
		active := a.sessionAssetTab.Get()
		ui.Row().Style(s.Width(s.Fill), s.Height(34), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(2),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			a.sessionAssetTabButton(0, uiT044, uiT850, len(hosts), active == 0)
			a.sessionAssetTabButton(1, uiT079, uiT851, groupCount, active == 1)
		})
	})
}

func (a *app) sessionAssetTabButton(index int, label, accessLabel string, count int, active bool) {
	attrs := []s.Attr{s.Height(34), s.Padding(0, 10), s.Gap(6), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0, 0, 2, 0), s.BorderColor(s.Transparent), s.FontSize(12),
		s.Cursor(s.CursorPointer), s.NoShrink(true), s.Hover(s.TextColor(s.Palette.Text))}
	if active {
		attrs = append(attrs, s.BorderColor(s.Palette.Accent), s.TextColor(s.Palette.Text))
	} else {
		attrs = append(attrs, s.TextColor(s.Palette.TextMuted))
	}
	ui.Button("").Label(accessLabel).Tooltip(accessLabel).Checked(func() bool { return active }).
		Style(s.Of(attrs...)).OnClick(func() { a.sessionAssetTab.Set(index) }).Children(func() {
		ui.Text(label).Style(s.FontSize(12))
		ui.Badge(strconv.Itoa(count)).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
			s.Background(s.Palette.Background), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
	})
}

func (a *app) sessionManagementList() {
	ui.Dynamic(func() {
		hosts := slices.Clone(a.hosts.Get())
		groups := slices.Clone(a.groups.Get())
		_ = a.tabs.Get()
		filterID := a.sessionGroupFilter.Get()
		var filterGroup model.Group
		hasFilter := false
		if filterID == ungroupedGroupID {
			filterGroup = model.Group{ID: ungroupedGroupID, Name: uiT244}
			hasFilter = true
		} else {
			for _, group := range groups {
				if filterID != "" && group.ID == filterID {
					filterGroup, hasFilter = group, true
					break
				}
			}
		}
		if !hasFilter && len(hosts) == 0 {
			a.sessionManagementEmptyState()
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
		if hasFilter {
			display := make([]model.Host, 0, len(hosts))
			for _, host := range hosts {
				if (filterGroup.ID == ungroupedGroupID && host.GroupID == "") ||
					(filterGroup.ID != ungroupedGroupID && host.GroupID == filterGroup.ID) {
					display = append(display, host)
				}
			}
			if len(display) == 0 {
				a.sessionFilteredEmptyState(filterGroup)
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(6)).Children(func() {
				a.sessionGroupFilterBreadcrumb(filterGroup)
				a.sessionManagementTable(display, groupNames, compact)
			})
			return
		}
		a.sessionManagementTable(hosts, groupNames, compact)
	})
}

func (a *app) sessionManagementEmptyState() {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
		s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Icon(iconServer).Style(s.Width(30), s.Height(30), s.TextColor(s.Palette.TextMuted))
		ui.Text(uiT704).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
		ui.Text(uiT705).Style(muted12)
	})
}

func (a *app) sessionManagementTable(hosts []model.Host, groupNames map[string]string, compact bool) {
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
}

func (a *app) sessionGroupFilterBreadcrumb(group model.Group) {
	ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 10), s.Direction(s.Horizontal),
		s.Align(s.Center), s.Gap(4)).Children(func() {
		ui.Button(uiT841).Label(uiT841).Tooltip(uiT843).Style(s.Of(
			s.Height(22), s.Padding(0, 4), s.Radius(3), s.Background(s.Transparent), s.BorderWidth(0),
			s.FontSize(11), s.TextColor(s.Palette.Accent), s.NoShrink(true), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		)).OnClick(func() { a.sessionGroupFilter.Set("") })
		ui.Text(">").Style(s.Of(s.Width(8), s.NoShrink(true), s.FontSize(10), s.TextAlign(s.Center),
			s.TextColor(s.Palette.TextMuted)))
		ui.Text(group.Name).Style(listCellStyle(s.FontSize(11), s.FontWeight(s.Medium),
			s.TextColor(s.Palette.Text))).Tooltip(group.Name)
	})
}

func (a *app) sessionFilteredEmptyState(group model.Group) {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center),
		s.Gap(8), s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Icon(iconFolder).Style(s.Width(30), s.Height(30), s.TextColor(s.Palette.TextMuted))
		ui.Text(uiT842).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
		ui.Text(group.Name).Style(muted12)
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.PrimaryButton(uiT227).OnClick(a.openNewSessionFromCurrentFilter)
			a.outlineButton(uiT843, func() { a.sessionGroupFilter.Set("") })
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
	a.openHostAndReconnect(id)
	a.nav.Set(1)
}

func (a *app) duplicateHost(host model.Host) {
	if a.services == nil {
		ui.Current().Toast(uiT218)
		return
	}
	_, err := a.services.Hosts.Duplicate(host.ID)
	if err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
	ui.Current().Toast(uiT164 + host.Label())
}

func (a *app) sessionGroupList() {
	ui.Dynamic(func() {
		groups := slices.Clone(a.groups.Get())
		hosts := a.hosts.Get()
		counts := make(map[string]int, len(groups))
		ungrouped := 0
		for _, host := range hosts {
			if host.GroupID == "" {
				ungrouped++
				continue
			}
			counts[host.GroupID]++
		}
		displayGroups := slices.Clone(groups)
		if ungrouped > 0 {
			displayGroups = append(displayGroups, model.Group{ID: ungroupedGroupID, Name: uiT244})
			counts[ungroupedGroupID] = ungrouped
		}
		if len(displayGroups) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
				s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Icon(iconFolder).Style(s.Width(30), s.Height(30), s.TextColor(s.Palette.TextMuted))
				ui.Text(uiT362).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold)))
				ui.Text(uiT849).Style(muted12)
				ui.PrimaryButton(uiT838).OnClick(a.openGroupCreateDialog)
			})
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
			a.sessionGroupListHeader()
			ui.Divider()
			ui.List[model.Group, string](displayGroups, func(group model.Group) string { return group.ID }, func(group model.Group, row ui.ListRow) {
				a.sessionGroupRow(group, counts[group.ID], row)
			}).RowHeight(44).
				RowLabel(func(group model.Group) string { return group.Name }).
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
				Label(uiT079).
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		})
	})
}

func (a *app) sessionGroupListHeader() {
	muted := listCellStyle(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(sessionColumnGap), s.Height(30),
		s.Padding(0, 10), s.NoShrink(true), s.Background(s.Palette.Background))).Children(func() {
		ui.Box().Style(s.Width(sessionGroupLeadWidth), s.NoShrink(true))
		ui.Text(uiT840).Style(s.Of(sessionColumnStyle(1.0, 0), s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT844).Style(listFixedCellStyle(sessionGroupCountWidth, s.FontSize(10), s.FontWeight(s.Medium),
			s.TextColor(s.Palette.TextMuted), s.TextAlign(s.End)))
		ui.Row().Style(s.Width(sessionGroupActionW), s.NoShrink(true), s.Justify(s.End)).Children(func() {
			ui.Text(uiT703).Style(muted)
		})
	})
}

func (a *app) sessionGroupRow(group model.Group, count int, row ui.ListRow) {
	row.Element().Label(group.Name)
	row.Element().OnClick(func() { a.openGroupSessions(group.ID) })
	ui.Box().Style(s.Width(sessionGroupLeadWidth), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(iconFolder).Style(iconStyle(13), s.TextColor(s.Palette.TextMuted))
	})
	ui.Row().Style(listGrowCellStyle(1, 0, s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
		ui.Text(group.Name).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.FontWeight(s.Medium),
			s.TextColor(s.Palette.Text))).Tooltip(group.Name)
		if group.IsDefault {
			ui.Badge(uiT853).Tooltip(uiT856).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
				s.Background(s.Palette.Background), s.TextColor(s.Palette.Accent), s.NoShrink(true)))
		}
	})
	ui.Text(strconv.Itoa(count)).Style(listFixedCellStyle(sessionGroupCountWidth, s.FontSize(11),
		s.TextColor(s.Palette.TextMuted), s.TextAlign(s.End)))
	ui.Row().Style(s.Width(sessionGroupActionW), s.NoShrink(true), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Justify(s.End), s.Gap(6)).Children(func() {
		if group.ID == ungroupedGroupID {
			return
		}
		if !group.IsDefault {
			a.groupRowActionButton(iconStar, fmt.Sprintf("%s %s", uiT854, group.Name), false, false,
				func() { a.setDefaultGroup(group.ID) })
		}
		a.groupRowActionButton(iconPencil, fmt.Sprintf("%s %s", uiT385, group.Name), false, false,
			func() { a.openGroupRenameDialog(group) })
		a.groupRowActionButton(iconTrash, fmt.Sprintf("%s %s", uiT092, group.Name), true,
			group.IsDefault,
			func() { a.askDeleteGroup(group) })
	})
}

func (a *app) groupRowActionButton(icon *ui.SVG, accessLabel string, danger, disabled bool, fn func()) {
	color := s.Palette.TextMuted
	if danger && !disabled {
		color = s.Palette.Danger
	}
	attrs := []s.Attr{
		s.Width(26), s.Height(26), s.Padding(0), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(color), s.NoShrink(true),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
	}
	if disabled {
		attrs = append(attrs, s.Cursor(s.CursorDefault), s.Opacity(0.45))
	}
	button := ui.Button("").Label(accessLabel).Tooltip(accessLabel).Disabled(disabled).Style(s.Of(attrs...)).
		Children(func() { ui.Icon(icon).Style(iconStyle(14)) })
	if disabled {
		button = button.Tooltip(uiT856)
	}
	button.OnClick(fn)
}

func (a *app) openGroupCreateDialog() {
	a.groupFormEditID = ""
	a.groupFormName.Set("")
	a.groupFormErr.Set("")
	a.groupFormOpen.Set(true)
}

func (a *app) openGroupRenameDialog(group model.Group) {
	a.groupFormEditID = group.ID
	a.groupFormName.Set(group.Name)
	a.groupFormErr.Set("")
	a.groupFormOpen.Set(true)
}

func (a *app) closeGroupFormDialog() {
	a.groupFormOpen.Set(false)
	a.groupFormEditID = ""
	a.groupFormName.Set("")
	a.groupFormErr.Set("")
}

func (a *app) saveGroupForm() {
	if a.services == nil || a.services.Groups == nil {
		a.groupFormErr.Set(uiT218)
		return
	}
	name := strings.TrimSpace(a.groupFormName.Peek())
	if name == "" {
		a.groupFormErr.Set(uiT080)
		return
	}
	creating := a.groupFormEditID == ""
	group := model.Group{ID: a.groupFormEditID, Name: name}
	if !creating {
		for _, existing := range a.groups.Peek() {
			if existing.ID == group.ID {
				group = existing
				group.Name = name
				break
			}
		}
	}
	if _, err := a.services.Groups.Save(group); err != nil {
		a.groupFormErr.Set(err.Error())
		return
	}
	a.closeGroupFormDialog()
	a.refreshStore()
	if creating {
		a.sessionAssetTab.Set(1)
		ui.Current().Toast(uiT845)
		return
	}
	ui.Current().Toast(uiT846)
}

func (a *app) groupFormDialog() {
	ui.Dialog(a.groupFormOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(420))
		editing := a.groupFormEditID != ""
		title := uiT838
		action := uiT837
		if editing {
			title = uiT385
			action = uiT050
		}
		ui.Text(title).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT839).Style(muted12)
		ui.TextInput(a.groupFormName).Placeholder(uiT222).OnSubmit(a.saveGroupForm).
			Style(s.Width(s.Fill), s.Height(30), s.FontSize(12)).Label(uiT840)
		ui.Show(func() bool { return a.groupFormErr.Get() != "" }, func() {
			ui.Text(a.groupFormErr.Get()).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, a.closeGroupFormDialog)
			ui.PrimaryButton(action).OnClick(a.saveGroupForm)
		})
	})
}

func (a *app) openGroupSessions(id string) {
	if id == "" {
		return
	}
	a.sessionGroupFilter.Set(id)
	a.sessionAssetTab.Set(0)
}

func (a *app) filteredGroupName() string {
	id := a.sessionGroupFilter.Peek()
	if id == "" {
		return ""
	}
	if id == ungroupedGroupID {
		return uiT244
	}
	for _, group := range a.groups.Peek() {
		if group.ID == id {
			return group.Name
		}
	}
	return ""
}

func (a *app) openNewSessionFromCurrentFilter() {
	groupName := a.filteredGroupName()
	a.openHostForm(nil)
	if groupName != "" {
		a.form.group.Set(groupName)
	}
}

func (a *app) askDeleteGroup(group model.Group) {
	a.openGroupDeleteDialog(group.ID)
}

func (a *app) openGroupDeleteDialog(id string) {
	groups := a.groups.Peek()
	var target model.Group
	found := false
	for _, group := range groups {
		if group.ID == id {
			target, found = group, true
			break
		}
	}
	if !found {
		return
	}
	if target.IsDefault {
		ui.Current().Toast(uiT856)
		return
	}
	a.groupDeleteID = id
	if _, ok := defaultGroupFrom(groups); ok {
		a.groupDeleteMode.Set(uiT862)
	} else {
		a.groupDeleteMode.Set(uiT863)
	}
	a.groupDeleteOpen.Set(true)
}

func defaultGroupFrom(groups []model.Group) (model.Group, bool) {
	for _, group := range groups {
		if group.IsDefault {
			return group, true
		}
	}
	for _, group := range groups {
		if group.ID == model.DefaultGroupID {
			return group, true
		}
	}
	return model.Group{}, false
}

func (a *app) defaultGroup() (model.Group, bool) {
	return defaultGroupFrom(a.groups.Peek())
}

func (a *app) hostGroupOptions() []string {
	groups := a.groups.Peek()
	options := make([]string, 0, len(groups)+1)
	for _, group := range groups {
		options = append(options, group.Name)
	}
	options = append(options, uiT244)
	return options
}

func (a *app) setDefaultGroup(id string) {
	if a.services == nil || a.services.Groups == nil {
		ui.Current().Toast(uiT218)
		return
	}
	if err := a.services.Groups.SetDefault(id); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
	ui.Current().Toast(uiT857)
}

func (a *app) removeGroupAndRefresh(id, targetID string) {
	if a.services == nil || a.services.Groups == nil {
		return
	}
	if err := a.services.Groups.RemoveWithMove(id, targetID); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.groupDeleteOpen.Set(false)
	if a.sessionGroupFilter.Peek() == id {
		a.sessionGroupFilter.Set("")
	}
	a.refreshStore()
}

func (a *app) removeGroupAndDeleteSessions(id string) {
	if a.services == nil || a.services.Groups == nil {
		return
	}
	removed, err := a.services.Groups.RemoveWithDelete(id)
	if err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.groupDeleteOpen.Set(false)
	if a.sessionGroupFilter.Peek() == id {
		a.sessionGroupFilter.Set("")
	}
	for _, hostID := range removed {
		_ = a.services.Credentials.DeleteHost(hostID)
		a.services.Credentials.ClearSession(hostID)
		a.closeTabByKey(hostID)
	}
	a.refreshStore()
	a.refreshTunnelProfiles()
}
