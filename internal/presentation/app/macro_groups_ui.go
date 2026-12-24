package app

import (
	"fmt"
	"log"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

type macroGroupView struct {
	group  model.Group
	macros []model.Macro
}

func (a *app) refreshMacroGroups() {
	if a == nil || a.services == nil || a.services.MacroGroups == nil {
		return
	}
	groups, err := a.services.MacroGroups.List()
	if err != nil {
		log.Printf("load macro groups: %v", err)
		return
	}
	if groups == nil {
		groups = []model.Group{}
	}
	a.macroGroups.Set(slices.Clone(groups))
	if !a.macroGroupsReady && len(groups) > 0 {
		a.macroGroupsReady = true
		if group, ok := defaultGroupFrom(groups); ok {
			a.macroExpanded.Add("mf:" + group.ID)
		}
	}
}

func (a *app) macroDefaultGroup() (model.Group, bool) {
	return defaultGroupFrom(a.macroGroups.Peek())
}

func (a *app) macroGroupName(id string) string {
	for _, group := range a.macroGroups.Peek() {
		if group.ID == id {
			return group.Name
		}
	}
	return ""
}

func (a *app) macroGroupByName(name string) (model.Group, bool) {
	name = strings.TrimSpace(name)
	for _, group := range a.macroGroups.Peek() {
		if strings.EqualFold(strings.TrimSpace(group.Name), name) {
			return group, true
		}
	}
	return model.Group{}, false
}

func (a *app) macroGroupOptions() []string {
	groups := a.macroGroups.Peek()
	options := make([]string, 0, len(groups))
	for _, group := range groups {
		options = append(options, group.Name)
	}
	return options
}

func (a *app) openMacroGroupManager() {
	a.refreshMacroBindings()
	a.macroGroupFormEditID = ""
	a.macroGroupFormName.Set("")
	a.macroGroupFormErr.Set("")
	a.macroGroupOpen.Set(true)
}

func (a *app) editMacroGroup(group model.Group) {
	a.macroGroupFormEditID = group.ID
	a.macroGroupFormName.Set(group.Name)
	a.macroGroupFormErr.Set("")
	a.macroGroupOpen.Set(true)
}

func (a *app) closeMacroGroupManager() {
	a.macroGroupOpen.Set(false)
	a.macroGroupFormEditID = ""
	a.macroGroupFormName.Set("")
	a.macroGroupFormErr.Set("")
}

func (a *app) saveMacroGroupForm() {
	if a.services == nil || a.services.MacroGroups == nil {
		a.macroGroupFormErr.Set(uiT218)
		return
	}
	name := strings.TrimSpace(a.macroGroupFormName.Peek())
	if name == "" {
		a.macroGroupFormErr.Set(uiT080)
		return
	}
	creating := a.macroGroupFormEditID == ""
	group := model.Group{ID: a.macroGroupFormEditID, Name: name}
	if !creating {
		for _, existing := range a.macroGroups.Peek() {
			if existing.ID == group.ID {
				group = existing
				group.Name = name
				break
			}
		}
	}
	saved, err := a.services.MacroGroups.Save(group)
	if err != nil {
		a.macroGroupFormErr.Set(err.Error())
		return
	}
	a.macroGroupFormEditID = ""
	a.macroGroupFormName.Set("")
	a.macroGroupFormErr.Set("")
	a.macroExpanded.Add("mf:" + saved.ID)
	a.refreshMacroBindings()
	if creating {
		ui.Current().Toast(uiT845)
		return
	}
	ui.Current().Toast(uiT846)
}

func (a *app) setDefaultMacroGroup(id string) {
	if a.services == nil || a.services.MacroGroups == nil {
		ui.Current().Toast(uiT218)
		return
	}
	if err := a.services.MacroGroups.SetDefault(id); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.macroExpanded.Add("mf:" + id)
	a.refreshMacroBindings()
	ui.Current().Toast(uiT857)
}

func (a *app) openMacroGroupDeleteDialog(id string) {
	a.refreshMacroBindings()
	var target model.Group
	found := false
	for _, group := range a.macroGroups.Peek() {
		if group.ID == id {
			target, found = group, true
			break
		}
	}
	if !found {
		ui.Current().Toast(uiT1247)
		return
	}
	if target.IsDefault {
		ui.Current().Toast(uiT856)
		return
	}
	a.macroGroupDeleteID = id
	a.macroGroupDeleteMacros.Set(false)
	a.macroGroupDeleteOpen.Set(true)
}

func (a *app) removeMacroGroupWithDefault(id string) {
	if a.services == nil || a.services.MacroGroups == nil {
		ui.Current().Toast(uiT218)
		return
	}
	if err := a.services.MacroGroups.RemoveWithDefault(id); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.finishMacroGroupRemoval(id)
}

func (a *app) removeMacroGroupWithDelete(id string) {
	if a.services == nil || a.services.MacroGroups == nil {
		ui.Current().Toast(uiT218)
		return
	}
	if _, err := a.services.MacroGroups.RemoveWithDelete(id); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.finishMacroGroupRemoval(id)
}

func (a *app) finishMacroGroupRemoval(id string) {
	a.macroGroupDeleteOpen.Set(false)
	a.macroExpanded.Delete("mf:" + id)
	if a.macroGroupFormEditID == id {
		a.macroGroupFormEditID = ""
		a.macroGroupFormName.Set("")
		a.macroGroupFormErr.Set("")
	}
	a.refreshMacroBindings()
	if a.macroOpen.Peek() {
		if _, ok := a.macroGroupByName(a.macroGroup.Peek()); !ok {
			if fallback, ok := a.macroDefaultGroup(); ok {
				a.macroGroup.Set(fallback.Name)
			}
		}
	}
}

func (a *app) macroGroupManagerDialog() {
	ui.Dialog(a.macroGroupOpen, func(panel ui.Element) {
		panel.Style(a.dialogStyle(520))
		ui.Text(uiT1237).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT1238).Style(muted12)
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(8)).Children(func() {
			ui.TextInput(a.macroGroupFormName).Placeholder(uiT222).OnSubmit(a.saveMacroGroupForm).
				Style(s.Grow(1), s.Height(30), s.FontSize(12)).Label(uiT840)
			ui.PrimaryButton(uiT050).OnClick(a.saveMacroGroupForm)
		})
		ui.Show(func() bool { return a.macroGroupFormErr.Get() != "" }, func() {
			ui.Text(a.macroGroupFormErr.Get()).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
		})
		ui.Divider()
		ui.Dynamic(func() {
			groups := a.macroGroups.Get()
			macros := a.macroList.Get()
			if len(groups) == 0 {
				ui.Text(uiT362).Style(muted12)
				return
			}
			counts := make(map[string]int, len(groups))
			for _, macro := range macros {
				counts[macro.GroupID]++
			}
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(280)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					for _, group := range groups {
						group := group
						ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(7, 8),
							s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover)))).Children(func() {
							ui.Text(group.Name).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.FontWeight(s.Medium),
								s.TextColor(s.Palette.Text))).Tooltip(group.Name)
							if group.IsDefault {
								ui.Badge(uiT853).Tooltip(uiT856).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
									s.Background(s.Palette.Background), s.TextColor(s.Palette.Accent), s.NoShrink(true)))
							}
							ui.Badge(fmt.Sprintf(uiT1245, counts[group.ID])).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
								s.Background(s.Palette.Background), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
							if !group.IsDefault {
								a.groupRowActionButton(iconStar, fmt.Sprintf("%s %s", uiT854, group.Name), false, false, func() {
									a.setDefaultMacroGroup(group.ID)
								})
							}
							a.groupRowActionButton(iconPencil, fmt.Sprintf("%s %s", uiT385, group.Name), false, false, func() {
								a.editMacroGroup(group)
							})
							a.groupRowActionButton(iconTrash, fmt.Sprintf("%s %s", uiT092, group.Name), true,
								group.IsDefault, func() {
									a.openMacroGroupDeleteDialog(group.ID)
								})
						})
					}
				})
			})
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End)).Children(func() {
			a.outlineButton(uiT067, a.closeMacroGroupManager)
		})
	})
}

func (a *app) macroGroupDeleteDialog() {
	ui.Dialog(a.macroGroupDeleteOpen, func(panel ui.Element) {
		panel.Style(a.dialogStyle(440))
		id := a.macroGroupDeleteID
		groups := a.macroGroups.Get()
		macros := a.macroList.Get()
		var target model.Group
		found := false
		for _, group := range groups {
			if group.ID == id {
				target, found = group, true
				break
			}
		}
		count := 0
		for _, macro := range macros {
			if macro.GroupID == id {
				count++
			}
		}
		if !found {
			ui.Text(uiT092).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
			ui.Text(uiT1247).Style(muted12)
			ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
				a.outlineButton(uiT098, func() { a.macroGroupDeleteOpen.Set(false) })
			})
			return
		}
		if target.IsDefault {
			ui.Text(uiT092).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
			ui.Text(uiT856).Style(muted12)
			ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
				a.outlineButton(uiT098, func() { a.macroGroupDeleteOpen.Set(false) })
			})
			return
		}
		if count == 0 {
			ui.Text(uiT847).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
			ui.Text(fmt.Sprintf(uiT1243, target.Name)).Style(muted12)
			ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
				a.outlineButton(uiT098, func() { a.macroGroupDeleteOpen.Set(false) })
				ui.PrimaryButton(uiT088).OnClick(func() { a.removeMacroGroupWithDelete(id) })
			})
			return
		}
		_, hasDefault := defaultGroupFrom(groups)
		ui.Text(uiT858).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Dynamic(func() {
			message := fmt.Sprintf(uiT1240, count)
			if hasDefault && !a.macroGroupDeleteMacros.Get() {
				message = fmt.Sprintf(uiT1239, count)
			}
			ui.Text(message).Style(muted12)
		})
		if hasDefault {
			ui.Switch(a.macroGroupDeleteMacros, uiT1241).Label(uiT1241)
		} else {
			ui.Text(uiT1244).Style(muted12)
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.macroGroupDeleteOpen.Set(false) })
			ui.Dynamic(func() {
				action := uiT1246
				if !hasDefault || a.macroGroupDeleteMacros.Get() {
					action = uiT1242
				}
				ui.PrimaryButton(action).OnClick(func() {
					if hasDefault && !a.macroGroupDeleteMacros.Peek() {
						a.removeMacroGroupWithDefault(id)
						return
					}
					a.removeMacroGroupWithDelete(id)
				})
			})
		})
	})
}

func macroGroupViews(groups []model.Group, macros []model.Macro) []macroGroupView {
	if len(groups) == 0 {
		groups = []model.Group{{
			ID:        model.DefaultGroupID,
			Name:      model.DefaultGroupName,
			IsDefault: true,
		}}
	}
	views := make([]macroGroupView, len(groups))
	index := make(map[string]int, len(groups))
	fallback := -1
	for i, group := range groups {
		views[i].group = group
		index[group.ID] = i
		if group.IsDefault && fallback < 0 {
			fallback = i
		}
	}
	if fallback < 0 {
		if i, ok := index[model.DefaultGroupID]; ok {
			fallback = i
		}
	}
	if fallback < 0 {
		fallback = 0
	}
	for _, macro := range macros {
		i, ok := index[macro.GroupID]
		if !ok {
			i = fallback
		}
		views[i].macros = append(views[i].macros, macro)
	}
	return views
}

func (a *app) macroGroupSidebarRow(group model.Group, expanded bool) {
	key := "mf:" + group.ID
	ui.Button("").Label(group.Name).Tooltip(group.Name).Style(listRowStyle(s.Of(
		s.Width(s.Fill), s.Height(30), s.Padding(0, 6), s.Gap(5), s.Direction(s.Horizontal),
		s.Align(s.Center), s.Justify(s.Start), s.Radius(5), s.Background(s.Transparent),
		s.BorderWidth(0), s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	))).OnClick(func() {
		if a.macroExpanded.Has(key) {
			a.macroExpanded.Delete(key)
		} else {
			a.macroExpanded.Add(key)
		}
	}).ContextMenu(func(menu *ui.Menu) {
		menu.Item(uiT228).OnClick(func() {
			a.openMacroForm("")
			a.macroGroup.Set(group.Name)
			a.macroExpanded.Add(key)
		})
		if !group.IsDefault {
			menu.Item(uiT855).OnClick(func() { a.setDefaultMacroGroup(group.ID) })
		}
		menu.Item(uiT319).OnClick(func() { a.editMacroGroup(group) })
		menu.Item(uiT088).Danger().Disabled(group.IsDefault).OnClick(func() {
			a.openMacroGroupDeleteDialog(group.ID)
		})
		menu.Separator()
		menu.Item(uiT311).OnClick(a.openMacroGroupManager)
	}).Children(func() {
		if expanded {
			ui.Icon(iconChevronDown).Style(iconStyle(12), s.TextColor(s.Palette.TextMuted))
		} else {
			ui.Icon(iconChevronRight).Style(iconStyle(12), s.TextColor(s.Palette.TextMuted))
		}
		ui.Icon(iconFolder).Style(iconStyle(13), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		ui.Text(group.Name).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.FontWeight(s.Medium),
			s.TextColor(s.Palette.Text))).Tooltip(group.Name)
		if group.IsDefault {
			ui.Badge(uiT853).Tooltip(uiT856).Style(s.Of(s.FontSize(9), s.Padding(1, 5),
				s.Background(s.Palette.Background), s.TextColor(s.Palette.Accent), s.NoShrink(true)))
		}
	})
}

func (a *app) macroSidebarRow(macro model.Macro) {
	ui.Button("").Label(macro.Name).Style(listRowStyle(s.Of(
		s.Width(s.Fill), s.Height(34), s.Padding(0, 8, 0, 28), s.Gap(8), s.Direction(s.Horizontal),
		s.Align(s.Center), s.Justify(s.Start), s.Radius(6), s.Background(s.Transparent),
		s.BorderWidth(0), s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	))).OnClick(func() { a.runMacro(macro.Command) }).ContextMenu(func(menu *ui.Menu) {
		menu.Item(uiT358).OnClick(func() { a.runMacro(macro.Command) })
		menu.Item(uiT319).OnClick(func() { a.openMacroForm(macro.ID) })
		menu.Item(uiT088).OnClick(func() { a.removeMacro(macro.ID) })
	}).Children(func() {
		ui.Icon(iconTerminal).Style(iconStyle(13), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		ui.Text(macro.Name).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.TextColor(s.Palette.Text))).Tooltip(macro.Name)
		if macro.Dangerous {
			ui.Icon(iconShield).Style(iconStyle(11), s.NoShrink(true), s.TextColor(s.Palette.Warning))
		}
		if macro.Shortcut != "" {
			ui.Badge(macro.Shortcut).Style(s.Of(s.FontSize(9), s.Padding(0, 4), s.Background(s.Palette.Background),
				s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
		}
	})
}
