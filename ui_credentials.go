package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/credential"
	"mterm/internal/model"
)

func (a *app) keyDialog() {
	ui.Dialog(a.keyOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(560))
		ui.Text(uiT272).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT293).Style(muted12)
		ui.TextInput(a.keyName).Placeholder("id_ed25519").Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
		if result := a.keyResult.Get(); result != "" {
			ui.ScrollView().Style(s.MaxHeight(170), s.Width(s.Fill)).Children(func() {
				ui.Text(result).Style(s.Of(mono, s.FontSize(10), s.TextColor(s.Palette.Text), s.NoWrap(false)))
			})
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT067, func() { a.keyOpen.Set(false) })
			ui.PrimaryButton(uiT271).OnClick(a.generateKey)
		})
	})
}

func (a *app) generateKey() {
	home, err := os.UserHomeDir()
	if err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	name := strings.TrimSpace(a.keyName.Peek())
	privatePath, pubPath, pub, err := credential.GenerateEd25519(filepath.Join(home, ".ssh"), name, "mterm")
	if err != nil {
		a.keyResult.Set(uiT273 + err.Error())
		return
	}
	if a.store != nil {
		if _, err := a.store.PutIdentity(model.Identity{Name: name, Path: privatePath, PublicKey: pub}); err != nil {
			a.keyResult.Set(uiT136 + err.Error())
			return
		}
		a.refreshStore()
		a.refreshKeyVault()
	}
	a.keyResult.Set(uiT065 + pubPath + "\n\n" + pub)
	ui.Current().Toast(uiT135)
}

func (a *app) openKeyDialog() {
	a.keyResult.Set("")
	a.keyOpen.Set(true)
}

var _ = mygo.Clipboard
