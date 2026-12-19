package main

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/model"
	"mterm/internal/store"
)

func (a *app) groupDialog() {
	groups := a.groups.Get()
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
		if len(groups) == 0 {
			ui.Text(uiT362).Style(muted12)
		}
		for _, g := range groups {
			g := g
			count := 0
			for _, h := range a.hosts.Peek() {
				if h.GroupID == g.ID {
					count++
				}
			}
			ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(7, 8),
				s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover)))).Children(func() {
				ui.Text(g.Name).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.FontWeight(s.Medium),
					s.TextColor(s.Palette.Text))).Tooltip(g.Name)
				ui.Badge(fmt.Sprintf(uiT004, count)).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
					s.Background(s.Palette.Background), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
				a.outlineButton(uiT384, func() {
					a.groupEditID = g.ID
					a.groupNewName.Set(g.Name)
				})
				a.outlineButton(uiT088, func() {
					a.groupDeleteID = g.ID
					a.groupTarget.Set(uiT244)
					a.groupDeleteOpen.Set(true)
				})
			})
		}
		ui.Divider()
		ui.Text(uiT299).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium)))
		ui.Text(uiT207).Style(muted12)
		hostNames := make([]string, 0, len(a.hosts.Peek()))
		for _, h := range a.hosts.Peek() {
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
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End)).Children(func() {
			a.outlineButton(uiT067, func() { a.groupOpen.Set(false); a.groupEditID = "" })
		})
	})
}

func (a *app) moveHostToGroup() {
	if a.store == nil {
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
	if err := a.store.PutHost(*host); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
	ui.Current().Toast(uiT170 + host.Label())
}

func (a *app) moveHostToGroupKey(hostID, folderKey string) {
	if a.store == nil {
		return
	}
	groupID := ""
	if strings.HasPrefix(folderKey, "f:") {
		groupID = strings.TrimPrefix(folderKey, "f:")
		if groupID == "__loose" {
			groupID = ""
		}
	}
	host, ok := a.store.Host(hostID)
	if !ok {
		return
	}
	host.GroupID = groupID
	if err := a.store.PutHost(host); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
	ui.Current().Toast(uiT170 + host.Label())
}

func (a *app) reorderHost(src, target string) {
	if a.store == nil || src == "" || src == target {
		return
	}
	host, ok := a.store.Host(src)
	if !ok {
		return
	}
	tgt, ok := a.store.Host(target)
	if !ok {
		return
	}
	host.GroupID = tgt.GroupID
	if err := a.store.PutHost(host); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	var ids []string
	for _, h := range a.hosts.Peek() {
		if h.GroupID != host.GroupID || h.ID == host.ID {
			continue
		}
		if h.ID == target {
			ids = append(ids, host.ID)
		}
		ids = append(ids, h.ID)
	}
	if !slices.Contains(ids, host.ID) {
		ids = append(ids, host.ID)
	}
	if err := a.store.SortHosts(ids); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshStore()
}

func (a *app) saveGroup() {
	if a.store == nil {
		return
	}
	name := strings.TrimSpace(a.groupNewName.Peek())
	if name == "" {
		ui.Current().Toast(uiT080)
		return
	}
	for _, g := range a.groups.Peek() {
		if g.ID != a.groupEditID && strings.EqualFold(g.Name, name) {
			ui.Current().Toast(uiT081)
			return
		}
	}
	if a.groupEditID == "" {
		g := model.Group{ID: store.NewID("g"), Name: name, Sort: len(a.groups.Peek()) + 1}
		if err := a.store.PutGroup(g); err != nil {
			ui.Current().Toast(err.Error())
			return
		}
	} else {
		for _, g := range a.groups.Peek() {
			if g.ID == a.groupEditID {
				g.Name = name
				if err := a.store.PutGroup(g); err != nil {
					ui.Current().Toast(err.Error())
					return
				}
				break
			}
		}
	}
	a.groupEditID = ""
	a.groupNewName.Set("")
	a.refreshStore()
}

func (a *app) deleteGroupDialog() {
	id := a.groupDeleteID
	var target []string
	target = append(target, uiT244)
	for _, g := range a.groups.Peek() {
		if g.ID != id {
			target = append(target, g.Name)
		}
	}
	ui.Dialog(a.groupDeleteOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(440))
		ui.Text(uiT092).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT333).Style(muted12)
		ui.Select(a.groupTarget, target).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.groupDeleteOpen.Set(false) })
			ui.PrimaryButton(uiT357).OnClick(func() {
				targetID := ""
				if name := a.groupTarget.Peek(); name != uiT244 {
					for _, g := range a.groups.Peek() {
						if g.Name == name {
							targetID = g.ID
							break
						}
					}
				}
				if err := a.store.RemoveGroupWithMove(id, targetID); err != nil {
					ui.Current().Toast(err.Error())
					return
				}
				a.groupDeleteOpen.Set(false)
				a.refreshStore()
			})
		})
	})
}
