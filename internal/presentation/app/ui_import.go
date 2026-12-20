package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/domain/sshconfig"
)

func (a *app) openImportConfig() {
	home, _ := os.UserHomeDir()
	if a.services == nil {
		return
	}
	preview, err := a.services.Imports.PreviewSSHConfig(filepath.Join(home, ".ssh", "config"), os.Getenv("USER"))
	if err != nil {
		ui.Current().Toast(uiT347 + err.Error())
		return
	}
	hosts := make([]importedHost, 0, len(preview.Hosts))
	for _, h := range preview.Hosts {
		hosts = append(hosts, importedHost{Name: h.Name, Addr: h.Addr, Port: h.Port, User: h.User,
			KeyPath: h.KeyPath, CertPath: h.CertPath, ProxyJump: h.ProxyJump})
	}
	a.importText.Set(string(preview.Data))
	a.importPreview.Set(hosts)
	a.importOverwrite.Set(false)
	a.importDiag.Set(importDiagnostics(preview.Diagnostics))
	a.importOpen.Set(true)
}

func importDiagnostics(diags []sshconfig.Diagnostic) string {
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
	if a.services == nil {
		return
	}
	overwrite := a.importOverwrite.Peek()
	entries := make([]sshconfig.Host, 0, len(a.importPreview.Peek()))
	for _, bl := range a.importPreview.Peek() {
		entries = append(entries, sshconfig.Host{Name: bl.Name, Addr: bl.Addr, Port: bl.Port,
			User: bl.User, KeyPath: bl.KeyPath, CertPath: bl.CertPath, ProxyJump: bl.ProxyJump})
	}
	result, err := a.services.Imports.ImportSSHConfig(entries, overwrite, uiT024)
	if err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.importOpen.Set(false)
	a.refreshStore()
	ui.Current().Toast(fmt.Sprintf(uiT167, result.Imported+result.Updated, result.Skipped))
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
	h, err := sshconfig.QuickConnect(a.quickText.Peek(), os.Getenv("USER"))
	if err != nil {
		a.quickErr.Set(err.Error())
		return
	}
	id := model.NewID("quick")
	saved := model.Host{ID: id, Name: h.Name, Addr: h.Addr, Port: h.Port, User: h.User, Auth: model.AuthAgent}
	a.transientHosts[id] = saved
	a.quickOpen.Set(false)
	a.nav.Set(1)
	a.openHost(saved.ID)
}

var _ = mygo.Clipboard
