package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) openHistory() {
	a.refreshHistory()
	a.historyOpen.Set(true)
}

func (a *app) refreshHistory() {
	if a.services == nil {
		a.historyEntries.Set(nil)
		return
	}
	host := ""
	if tab, ok := a.currentTab(); ok {
		host = tab.key
	}
	entries, err := a.services.History.Search(host, a.historyQuery.Peek(), 200)
	if err != nil {
		a.historyEntries.Set(nil)
		return
	}
	a.historyEntries.Set(entries)
}

func (a *app) historyDialog() {
	ui.Dialog(a.historyOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(680))
		ui.Text(uiT112).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT397).Style(muted12)
		ui.TextInput(a.historyQuery).Placeholder(uiT211).OnSubmit(a.refreshHistory).
			Style(s.Width(s.Fill), s.Height(30))
		ui.ScrollView().Style(s.MaxHeight(420), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Gap(4)).Children(func() {
				for _, e := range a.historyEntries.Get() {
					e := e
					ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(5, 8),
						s.Radius(5), s.Background(s.Palette.Surface))).Children(func() {
						ui.Column().Style(s.Grow(1), s.Gap(1), s.MinWidth(0)).Children(func() {
							ui.Text(e.Command).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0),
								mono, s.FontSize(11), s.TextColor(s.Palette.Text))).Tooltip(e.Command)
							detail := e.At.Format("2006-01-02 15:04:05") + " · " + e.Source
							ui.Text(detail).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0),
								s.FontSize(9), s.TextColor(s.Palette.TextMuted))).Tooltip(detail)
						})
						a.outlineButton(uiT097, func() {
							if _, key, ok := a.currentPane(); ok && a.terminal(key) != nil {
								a.terminal(key).Send([]byte(e.Command + "\n"))
							}
						})
					})
				}
				if len(a.historyEntries.Get()) == 0 {
					ui.Text(uiT234).Style(muted12)
				}
			})
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT067, func() { a.historyOpen.Set(false) })
		})
	})
}
