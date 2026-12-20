package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/macro"
	"mterm/internal/domain/model"
	"mterm/internal/presentation/components/keymap"
)

func (a *app) openMacroForm(id string) {
	a.macroEditID = id
	a.macroErr.Set("")
	if id == "" {
		a.macroName.Set("")
		a.macroCommand.Set("")
		a.macroShortcut.Set(ui.KeyShortcut{})
	} else {
		items, _ := a.services.Macros.List()
		for _, m := range items {
			if m.ID == id {
				a.macroName.Set(m.Name)
				a.macroCommand.Set(m.Command)
				shortcut, _ := keymap.ParseMacro(m.Shortcut)
				a.macroShortcut.Set(shortcut)
				break
			}
		}
	}
	a.macroOpen.Set(true)
}

func (a *app) saveMacroForm() {
	if a.services == nil {
		return
	}
	shortcut := a.macroShortcut.Peek().Accelerator()
	_, err := a.services.Macros.Upsert(a.macroEditID, model.Macro{Name: strings.TrimSpace(a.macroName.Peek()),
		Command: strings.TrimSpace(a.macroCommand.Peek()), Shortcut: shortcut, Scope: "session"})
	if err != nil {
		a.macroErr.Set(err.Error())
		return
	}
	a.refreshMacroBindings()
	a.macroOpen.Set(false)
}

func (a *app) removeMacro(id string) {
	if a == nil || a.services == nil || a.services.Macros == nil {
		return
	}
	if err := a.services.Macros.Remove(id); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.refreshMacroBindings()
}

func (a *app) validateMacroShortcut(key ui.KeyShortcut) error {
	if a == nil || a.services == nil || a.services.Macros == nil {
		return nil
	}
	items, err := a.services.Macros.List()
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.ID == a.macroEditID {
			continue
		}
		existing, parseErr := keymap.ParseMacro(item.Shortcut)
		if parseErr == nil && existing == key {
			return fmt.Errorf("%s", uiT791)
		}
	}
	return nil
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
		field(uiT103, ui.TextInput(a.macroName).Placeholder(uiT103))
		field(uiT111, ui.TextInput(a.macroCommand).Placeholder(uiT111))
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(uiT184).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
			ui.ShortcutRecorder(a.macroShortcut).Label(uiT186).Placeholder("Ctrl+Shift+1").
				Validate(a.validateMacroShortcut).Style(s.Width(s.Fill))
		})
		ui.Dynamic(func() {
			k := a.macroShortcut.Get()
			if k.IsZero() {
				return
			}
			if label, ok := keymap.AppShortcutConflict(a.settings().Shortcuts, k); ok {
				ui.Text(fmt.Sprintf(uiT790, label)).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Warning)))
			}
		})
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
	if !ok || a.terminal(key) == nil {
		ui.Current().Toast(uiT338)
		return
	}
	a.terminal(key).Send([]byte(command + "\n"))
	if a.services != nil {
		if _, _, err := a.services.History.Record(model.HistoryEntry{HostID: tabOf(key), Command: command, Source: "macro"}); err != nil {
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
