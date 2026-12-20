package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func (a *app) groupDialog() {
	ui.Dialog(a.groupOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(520))
		title := uiT083
		if a.groupEditID != "" {
			title = uiT385
		}
		ui.Text(title).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT082).Style(muted12)
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8)).Children(func() {
			ui.TextInput(a.groupNewName).Placeholder(uiT222).OnSubmit(a.saveGroup).
				Style(s.Grow(1), s.Height(30), s.FontSize(12))
			ui.PrimaryButton(uiT050).OnClick(a.saveGroup)
			if a.groupEditID != "" {
				a.outlineButton(uiT098, func() { a.groupEditID = ""; a.groupNewName.Set("") })
			}
		})
		ui.Divider()
		ui.Dynamic(func() {
			groups := a.groups.Get()
			hosts := a.hosts.Get()
			ungrouped := 0
			for _, h := range hosts {
				if h.GroupID == "" {
					ungrouped++
				}
			}
			if len(groups) == 0 && ungrouped == 0 {
				ui.Text(uiT362).Style(muted12)
			}
			for _, g := range groups {
				g := g
				count := 0
				for _, h := range hosts {
					if h.GroupID == g.ID {
						count++
					}
				}
				ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(7, 8),
					s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover)))).Children(func() {
					ui.Text(g.Name).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.FontWeight(s.Medium),
						s.TextColor(s.Palette.Text))).Tooltip(g.Name)
					if g.IsDefault {
						ui.Badge(uiT853).Tooltip(uiT856).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
							s.Background(s.Palette.Background), s.TextColor(s.Palette.Accent), s.NoShrink(true)))
					}
					ui.Badge(fmt.Sprintf(uiT004, count)).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
						s.Background(s.Palette.Background), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
					if !g.IsDefault {
						a.groupRowActionButton(iconStar, fmt.Sprintf("%s %s", uiT854, g.Name), false, false, func() {
							a.setDefaultGroup(g.ID)
						})
					}
					a.groupRowActionButton(iconPencil, fmt.Sprintf("%s %s", uiT385, g.Name), false, false, func() {
						a.groupEditID = g.ID
						a.groupNewName.Set(g.Name)
					})
					a.groupRowActionButton(iconTrash, fmt.Sprintf("%s %s", uiT092, g.Name), true,
						g.IsDefault, func() {
							a.openGroupDeleteDialog(g.ID)
						})
				})
			}
			if ungrouped > 0 {
				ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(7, 8),
					s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover)))).Children(func() {
					ui.Text(uiT244).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.FontWeight(s.Medium),
						s.TextColor(s.Palette.Text))).Tooltip(uiT244)
					ui.Badge(fmt.Sprintf(uiT004, ungrouped)).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
						s.Background(s.Palette.Background), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
				})
			}
			ui.Divider()
			ui.Text(uiT299).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium)))
			ui.Text(uiT207).Style(muted12)
			hostNames := make([]string, 0, len(hosts))
			for _, h := range hosts {
				hostNames = append(hostNames, h.Label())
			}
			targetNames := []string{uiT244}
			for _, g := range groups {
				targetNames = append(targetNames, g.Name)
			}
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
					ui.Text(uiT039).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
					ui.Select(a.groupMoveHost, hostNames).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
				})
				ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
					ui.Text(uiT281).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
					ui.Select(a.groupMoveTarget, targetNames).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
				})
				a.outlineButton(uiT298, a.moveHostToGroup)
			})
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End)).Children(func() {
			a.outlineButton(uiT067, func() { a.groupOpen.Set(false); a.groupEditID = "" })
		})
	})
}

func (a *app) moveHostToGroup() {
	if a.services == nil {
		return
	}
	label := a.groupMoveHost.Peek()
	var host *model.Host
	for _, h := range a.hosts.Peek() {
		if h.Label() == label {
			h := h
			host = &h
			break
		}
	}
	if host == nil {
		ui.Current().Toast(uiT346)
		return
	}
	target := a.groupMoveTarget.Peek()
	groupID := ""
	if target != "" && target != uiT244 {
		for _, g := range a.groups.Peek() {
			if g.Name == target {
				groupID = g.ID
				break
			}
		}
		if groupID == "" {
			ui.Current().Toast(uiT282)
			return
		}
	}
	host.GroupID = groupID
	if _, err := a.services.Hosts.Save(*host); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
	ui.Current().Toast(uiT170 + host.Label())
}

func (a *app) moveHostToGroupKey(hostID, folderKey string) {
	if a.services == nil {
		return
	}
	groupID := ""
	if strings.HasPrefix(folderKey, "f:") {
		groupID = strings.TrimPrefix(folderKey, "f:")
		if groupID == ungroupedGroupID {
			groupID = ""
		}
	}
	host, err := a.services.Hosts.Get(hostID)
	if err != nil {
		return
	}
	host.GroupID = groupID
	if _, err := a.services.Hosts.Save(host); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
	ui.Current().Toast(uiT170 + host.Label())
}

func (a *app) reorderHost(src, target string) {
	if a.services == nil || src == "" || src == target {
		return
	}
	if err := a.services.Hosts.Reorder(src, target); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
}

func (a *app) saveGroup() {
	if a.services == nil {
		return
	}
	name := strings.TrimSpace(a.groupNewName.Peek())
	if name == "" {
		ui.Current().Toast(uiT080)
		return
	}
	g := model.Group{ID: a.groupEditID, Name: name}
	if g.ID != "" {
		for _, existing := range a.groups.Peek() {
			if existing.ID == g.ID {
				g = existing
				g.Name = name
				break
			}
		}
	}
	if _, err := a.services.Groups.Save(g); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.groupEditID = ""
	a.groupNewName.Set("")
	a.refreshStore()
}

func (a *app) deleteGroupDialog() {
	ui.Dialog(a.groupDeleteOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(440))
		id := a.groupDeleteID
		groups := a.groups.Get()
		hosts := a.hosts.Get()
		var group model.Group
		found := false
		for _, candidate := range groups {
			if candidate.ID == id {
				group, found = candidate, true
				break
			}
		}
		count := 0
		for _, host := range hosts {
			if host.GroupID == id {
				count++
			}
		}
		if !found {
			ui.Text(uiT092).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
			ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
				a.outlineButton(uiT098, func() { a.groupDeleteOpen.Set(false) })
			})
			return
		}
		if group.IsDefault {
			ui.Text(uiT092).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
			ui.Text(uiT856).Style(muted12)
			ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
				a.outlineButton(uiT098, func() { a.groupDeleteOpen.Set(false) })
			})
			return
		}
		if found && count == 0 {
			ui.Text(uiT847).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
			ui.Text(fmt.Sprintf(uiT848, group.Name)).Style(muted12)
			ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
				a.outlineButton(uiT098, func() { a.groupDeleteOpen.Set(false) })
				ui.PrimaryButton(uiT088).OnClick(func() { a.removeGroupAndRefresh(id, "") })
			})
			return
		}
		defaultGroup, hasDefault := defaultGroupFrom(groups)
		ui.Text(uiT858).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Dynamic(func() {
			message := fmt.Sprintf(uiT860, count)
			if hasDefault && a.groupDeleteMode.Get() != uiT863 {
				message = fmt.Sprintf(uiT859, count)
			}
			ui.Text(message).Style(muted12)
		})
		if hasDefault {
			ui.Select(a.groupDeleteMode, []string{uiT862, uiT863}).Label(uiT861).
				Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
		} else {
			ui.Text(uiT865).Style(muted12)
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.groupDeleteOpen.Set(false) })
			ui.Dynamic(func() {
				action := uiT357
				if !hasDefault || a.groupDeleteMode.Get() == uiT863 {
					action = uiT864
				}
				ui.PrimaryButton(action).OnClick(func() {
					if hasDefault && a.groupDeleteMode.Peek() != uiT863 {
						a.removeGroupAndRefresh(id, defaultGroup.ID)
						return
					}
					a.removeGroupAndDeleteSessions(id)
				})
			})
		})
	})
}
