package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func (a *app) openHistory() {
	_, key, ok := a.currentPane()
	if !ok {
		ui.Current().Toast(uiT338)
		return
	}
	if a.historyDockOpen[key] && a.sessionDockMode[key] == "history" {
		a.closeHistoryDock(key)
		return
	}
	a.showHistoryDock(key)
}

func (a *app) showHistoryDock(key string) {
	if a == nil || key == "" {
		return
	}
	a.pluginPauseDock(key)
	a.historyDockOpen[key] = true
	a.sessionDockMode[key] = "history"
	a.refreshHistoryForKey(key)
	a.touchFilePanelLayout()
}

func (a *app) closeHistoryDock(key string) {
	delete(a.historyDockOpen, key)
	if a.sessionDockMode[key] == "history" {
		switch {
		case a.aiDockOpen[key] && a.aiAssistantEnabled():
			a.sessionDockMode[key] = "ai"
		case a.tunnelDockOpen[key]:
			a.sessionDockMode[key] = "tunnel"
		case a.filePanelOpenForKey(key):
			a.sessionDockMode[key] = "files"
		default:
			delete(a.sessionDockMode, key)
		}
	}
	a.touchFilePanelLayout()
}

func (a *app) refreshHistory() {
	_, key, ok := a.currentPane()
	if !ok {
		a.historyHost = ""
		a.historyEntries.Set(nil)
		return
	}
	a.refreshHistoryForKey(key)
}

func (a *app) refreshHistoryForKey(key string) {
	if a.historyDockOpen == nil {
		return
	}
	host := tabOf(key)
	limit := model.HistoryDefaultMaxEntries
	if a.services != nil && a.services.Settings != nil {
		if cfg, err := a.services.Settings.Get(); err == nil && cfg.HistoryMaxEntries > 0 {
			limit = cfg.HistoryMaxEntries
		}
	}
	if a.services == nil || a.services.History == nil {
		a.historyHost = host
		a.historyEntries.Set(nil)
		return
	}
	entries, err := a.services.History.Search(host, strings.TrimSpace(a.historyQuery.Peek()), limit)
	if err != nil {
		entries = nil
	}
	a.historyHost = host
	a.historyEntries.Set(entries)
}

func (a *app) refreshVisibleHistory() {
	_, key, ok := a.currentPane()
	if !ok || !a.historyDockOpen[key] {
		return
	}
	a.refreshHistoryForKey(key)
}

func (a *app) sendHistoryCommand(key, command string) {
	term := a.terminal(key)
	if term == nil {
		ui.Current().Toast(uiT338)
		return
	}
	term.Send([]byte(command + "\n"))
}

func (a *app) historyPanel(key string) {
	var entries []model.HistoryEntry
	if a.historyHost == tabOf(key) {
		entries = a.historyEntries.Get()
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(s.Palette.Surface)).Children(func() {
		ui.Row().Style(s.Height(36), s.Width(s.Fill), s.Padding(0, 10), s.Gap(6), s.Direction(s.Horizontal),
			s.Align(s.Center), s.NoShrink(true), s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Icon(iconHistory).Style(iconStyle(13), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			ui.Text(uiT112).Tooltip(uiT397).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.FontWeight(s.Medium)))
			ui.Text(fmt.Sprintf("%d", len(entries))).Style(listFixedCellStyle(34, s.FontSize(10),
				s.TextColor(s.Palette.TextMuted), s.TextAlign(s.End)))
			a.smallIconButton(iconRefresh, uiT094, func() { a.refreshHistoryForKey(key) })
			a.smallIconButton(iconX, uiT067, func() { a.closeHistoryDock(key) })
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(5, 8), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.TextInput(a.historyQuery).Placeholder(uiT211).
				OnSubmit(func() { a.refreshHistoryForKey(key) }).
				Style(s.Width(s.Fill), s.Height(28), s.FontSize(11), s.Padding(0, 8), s.Radius(4)).Label(uiT211)
		})
		if len(entries) == 0 {
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(iconHistory).Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.TextMuted))
				ui.Text(uiT234).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
			})
			return
		}
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(4, 6), s.Gap(2)).Children(func() {
				for _, entry := range entries {
					a.historyRow(key, entry)
				}
			})
		})
	})
}

func (a *app) historyRow(key string, entry model.HistoryEntry) {
	command := entry.Command
	detail := entry.At.Local().Format("2006-01-02 15:04:05") + " · " + entry.Source
	ui.Row().Style(listRowStyle(s.Width(s.Fill), s.MinWidth(0), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Gap(6), s.Padding(5, 6), s.Radius(5), s.Background(s.Palette.Surface))).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(command).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono, s.FontSize(11),
				s.TextColor(s.Palette.Text))).Tooltip(command)
			ui.Text(detail).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), s.FontSize(9),
				s.TextColor(s.Palette.TextMuted))).Tooltip(detail)
		})
		ui.Button(uiT097).Label(uiT097).Tooltip(uiT097).Style(s.Of(
			s.Width(42), s.Height(24), s.Padding(0), s.NoShrink(true), s.Radius(4), s.BorderWidth(0),
			s.FontSize(10), s.Background(s.Palette.Background), s.TextColor(s.Palette.Accent),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		)).OnClick(func() { a.sendHistoryCommand(key, command) })
	})
}
