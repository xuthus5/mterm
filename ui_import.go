package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/config"
	"mterm/internal/model"
	"mterm/internal/store"
)

func (a *app) openImportConfig() {
	home, _ := os.UserHomeDir()
	data, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		ui.Current().Toast(uiT347 + err.Error())
		return
	}
	hosts, diags := parseSSHConfigDetailed(data, os.Getenv("USER"))
	a.importText.Set(string(data))
	a.importPreview.Set(hosts)
	a.importOverwrite.Set(false)
	a.importDiag.Set(importDiagnostics(diags))
	a.importOpen.Set(true)
}

func importDiagnostics(diags []config.Diagnostic) string {
	if len(diags) == 0 {
		return ""
	}
	var b strings.Builder
	for _, d := range diags {
		fmt.Fprintf(&b, uiT308, d.Line, d.Message)
	}
	return strings.TrimSpace(b.String())
}

func (a *app) importConfigDialog() {
	ui.Dialog(a.importOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(680))
		ui.Text(uiT140).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT287).Style(muted12)
		hosts := a.importPreview.Get()
		ui.Text(fmt.Sprintf(uiT155, len(hosts))).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium)))
		if diag := a.importDiag.Get(); diag != "" {
			ui.ScrollView().Style(s.MaxHeight(100), s.Width(s.Fill)).Children(func() {
				ui.Text(diag).Style(s.Of(mono, s.FontSize(10), s.TextColor(s.Palette.Warning), s.NoWrap(false)))
			})
		}
		ui.ScrollView().Style(s.MaxHeight(300), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Gap(5)).Children(func() {
				for _, h := range hosts {
					h := h
					ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(6, 8),
						s.Radius(5), s.Background(s.Palette.Surface))).Children(func() {
						ui.Text(h.Name).Style(listGrowCellStyle(1, 0, s.FontSize(11),
							s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))).Tooltip(h.Name)
						endpoint := fmt.Sprintf("%s@%s:%d", h.User, h.Addr, h.Port)
						ui.Text(endpoint).Style(listCellStyle(s.MaxWidth(260), s.MinWidth(0), mono,
							s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(endpoint)
						if h.ProxyJump != "" {
							ui.Badge(uiT352 + h.ProxyJump).Style(s.Of(s.FontSize(9), s.Padding(1, 5), s.NoShrink(true)))
						}
					})
				}
			})
		})
		ui.Switch(a.importOverwrite, uiT324)
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.importOpen.Set(false) })
			ui.PrimaryButton(uiT288).OnClick(a.commitImportConfig)
		})
	})
}

func (a *app) commitImportConfig() {
	if a.store == nil {
		return
	}
	hosts := a.importPreview.Peek()
	overwrite := a.importOverwrite.Peek()
	gid := ""
	for _, g := range a.groups.Peek() {
		if g.Name == uiT024 {
			gid = g.ID
			break
		}
	}
	if gid == "" && len(hosts) > 0 {
		gid = store.NewID("g")
		if err := a.store.PutGroup(model.Group{ID: gid, Name: uiT024, Sort: 999}); err != nil {
			ui.Current().Toast(err.Error())
			return
		}
	}
	existing := a.hosts.Peek()
	imported, skipped := 0, 0
	for _, bl := range hosts {
		auth := model.AuthAgent
		if bl.KeyPath != "" {
			auth = model.AuthKey
		}
		var duplicate *model.Host
		for i := range existing {
			h := &existing[i]
			if strings.EqualFold(h.Name, bl.Name) && strings.EqualFold(h.Addr, bl.Addr) && h.Port == bl.Port && strings.EqualFold(h.User, bl.User) {
				duplicate = h
				break
			}
		}
		if duplicate != nil && !overwrite {
			skipped++
			continue
		}
		h := model.Host{GroupID: gid, Name: bl.Name, Addr: bl.Addr, Port: bl.Port, User: bl.User,
			Auth: auth, KeyPath: bl.KeyPath, ProxyJump: bl.ProxyJump}
		if duplicate != nil {
			h.ID = duplicate.ID
			h.CreatedAt = duplicate.CreatedAt
		}
		if err := a.store.PutHost(h); err != nil {
			ui.Current().Toast(err.Error())
			return
		}
		imported++
	}
	a.importOpen.Set(false)
	a.refreshStore()
	ui.Current().Toast(fmt.Sprintf(uiT167, imported, skipped))
}

func (a *app) openQuickConnect() {
	a.quickErr.Set("")
	a.quickOpen.Set(true)
}

func (a *app) quickConnectDialog() {
	ui.Dialog(a.quickOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(460))
		ui.Text(uiT187).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT354).Style(muted12)
		ui.TextInput(a.quickText).Placeholder("root@10.0.0.10:22").OnSubmit(a.submitQuickConnect).
			Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
		if e := a.quickErr.Get(); e != "" {
			ui.Text(e).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.quickOpen.Set(false) })
			ui.PrimaryButton(uiT372).OnClick(a.submitQuickConnect)
		})
	})
}

func (a *app) submitQuickConnect() {
	h, err := config.QuickConnect(a.quickText.Peek(), os.Getenv("USER"))
	if err != nil {
		a.quickErr.Set(err.Error())
		return
	}
	id := store.NewID("quick")
	saved := model.Host{ID: id, Name: h.Name, Addr: h.Addr, Port: h.Port, User: h.User, Auth: model.AuthAgent}
	a.transientHosts[id] = saved
	a.quickOpen.Set(false)
	a.nav.Set(1)
	a.openHost(saved.ID)
}

var _ = mygo.Clipboard
