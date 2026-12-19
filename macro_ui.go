package main

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/macro"
	"mterm/internal/model"
)

func (a *app) openMacroForm(id string) {
	a.macroEditID = id
	a.macroErr.Set("")
	if id == "" {
		a.macroName.Set("")
		a.macroCommand.Set("")
		a.macroShortcut.Set("")
	} else {
		for _, m := range a.macroMgr.List() {
			if m.ID == id {
				a.macroName.Set(m.Name)
				a.macroCommand.Set(m.Command)
				a.macroShortcut.Set(m.Shortcut)
				break
			}
		}
	}
	a.macroOpen.Set(true)
}

func (a *app) saveMacroForm() {
	if a.macroMgr == nil || a.store == nil {
		return
	}
	_, err := a.macroMgr.Put(a.macroEditID, model.Macro{Name: strings.TrimSpace(a.macroName.Peek()),
		Command: strings.TrimSpace(a.macroCommand.Peek()), Shortcut: strings.TrimSpace(a.macroShortcut.Peek()), Scope: "session"})
	if err != nil {
		a.macroErr.Set(err.Error())
		return
	}
	if err := a.store.SaveMacros(a.macroMgr.List()); err != nil {
		a.macroErr.Set(err.Error())
		return
	}
	a.macroOpen.Set(false)
}

func (a *app) macroDialog() {
	ui.Dialog(a.macroOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(520))
		title := uiT228
		if a.macroEditID != "" {
			title = uiT322
		}
		ui.Text(title).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		field := func(label string, input *ui.TextInputElement) {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(label).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				input.Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
		}
		field(uiT103, ui.TextInput(a.macroName).Placeholder(uiT253))
		field(uiT111, ui.TextInput(a.macroCommand).Placeholder("docker compose ps"))
		field(uiT186, ui.TextInput(a.macroShortcut).Placeholder("Ctrl+Shift+1"))
		if macro.Dangerous(a.macroCommand.Peek()) {
			ui.Text(uiT334).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Warning)))
		}
		if msg := a.macroErr.Get(); msg != "" {
			ui.Text(msg).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.macroOpen.Set(false) })
			ui.PrimaryButton(uiT050).OnClick(a.saveMacroForm)
		})
	})
}

func (a *app) confirmMacroRun(command string) {
	if macro.Dangerous(command) {
		a.macroConfirmCmd = command
		a.macroConfirm.Set(true)
		return
	}
	a.sendMacro(command)
}

func (a *app) sendMacro(command string) {
	_, key, ok := a.currentPane()
	if !ok || a.termFor(key) == nil {
		ui.Current().Toast(uiT338)
		return
	}
	a.terms[key].Send([]byte(command + "\n"))
	if a.settings().HistoryEnabled && a.historyStore != nil {
		if err := a.historyStore.Add(model.HistoryEntry{HostID: tabOf(key), Command: command, Source: "macro"}, false); err != nil {
			ui.Current().Toast(err.Error())
		}
	}
}

func (a *app) macroConfirmDialog() {
	ui.AlertDialog(a.macroConfirm, uiT199, uiT366+a.macroConfirmCmd,
		ui.AlertButton{Label: uiT098},
		ui.AlertButton{Label: uiT042, Destructive: true, OnClick: func() { a.sendMacro(a.macroConfirmCmd) }},
	)
}
