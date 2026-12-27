package app

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
)

func TestListCellStylesPreventColumnOverlap(t *testing.T) {
	longName := strings.Repeat("long-file-name-", 12) + ".txt"
	cases := []struct {
		name string
		attr s.Attr
	}{
		{name: "grow-cell", attr: listGrowCellStyle(1, 0, s.FontSize(12))},
		{name: "caller-nowrap-overridden", attr: listGrowCellStyle(1, 0, s.FontSize(12), s.NoWrap(true))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tt := ui.NewTester(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(8)).Children(func() {
					ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(6))).Children(func() {
						ui.Text(longName).Style(tc.attr).TooltipTruncated()
						ui.Text("1.0 KiB").Style(listFixedCellStyle(60, s.FontSize(11)))
						ui.Text("owner").Style(listFixedCellStyle(60, s.FontSize(11)))
					})
				})
			}, 260, 80)
			tt.Frame()
			defer tt.Close()

			name := textAccessInfo(t, tt, longName)
			size := textAccessInfo(t, tt, "1.0 KiB")
			owner := textAccessInfo(t, tt, "owner")
			if name.Bounds.W <= 0 || name.Bounds.W > 113 {
				t.Fatalf("grow cell width = %.1f, want within the remaining 112px", name.Bounds.W)
			}
			assertColumnsOrdered(t, "name", name.Bounds, "size", size.Bounds)
			assertColumnsOrdered(t, "size", size.Bounds, "owner", owner.Bounds)
			if owner.Bounds.X+owner.Bounds.W > 260.01 {
				t.Fatalf("owner cell escapes the row: %+v", owner.Bounds)
			}
		})
	}
}

func TestListRowStyleClipsWideChild(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Row().Style(listRowStyle(s.Width(180), s.Direction(s.Horizontal))).Children(func() {
			ui.Text("wide child").Style(s.Width(400), s.NoShrink(true))
		})
	}, 200, 40)
	tt.Frame()
	defer tt.Close()

	info := textAccessInfo(t, tt, "wide child")
	if info.Bounds.W > 180.01 {
		t.Fatalf("wide child escaped listRowStyle clip: %+v", info.Bounds)
	}
}

func TestSidebarLongSessionNameStaysWithinSidebar(t *testing.T) {
	a := uiAppFixture(t)
	a.sideW.Set(220)
	longName := strings.Repeat("production-bastion-", 8)
	a.hosts.Set([]model.Host{{ID: "long", Name: longName, Addr: "127.0.0.1", Port: 1, User: "deploy"}})
	a.expanded.Add("f:__loose")
	tt := ui.NewTester(func() { a.view(nil) }, 1000, 800)
	tt.Frame()
	defer tt.Close()

	row, ok := tt.AccessByRole(ui.RoleTreeItem, longName)
	if !ok {
		t.Fatal("long session row not found in the sidebar tree")
	}
	if row.Bounds.W <= 0 || row.Bounds.X+row.Bounds.W > a.sideW.Peek()+1 {
		t.Fatalf("sidebar row escapes the sidebar width %.0f: %+v", a.sideW.Peek(), row.Bounds)
	}
}

func TestHistoryLongCommandStaysWithinRow(t *testing.T) {
	a := uiAppFixture(t)
	a.filePanelW.Set(280)
	longCommand := "kubectl " + strings.Repeat("--some-very-long-flag=value ", 8) + "get pods"
	if _, err := a.services.History.Append(model.HistoryEntry{HostID: "h1", Command: longCommand, Source: "user"}, false); err != nil {
		t.Fatal(err)
	}
	a.openHistory()
	tt := ui.NewTester(func() { a.view(nil) }, 1100, 700)
	tt.Frame()
	defer tt.Close()

	command := textAccessInfo(t, tt, longCommand)
	send := accessInfo(t, tt, uiT097)
	assertColumnsOrdered(t, "command", command.Bounds, "send", send.Bounds)
	if send.Bounds.X+send.Bounds.W > 1101 {
		t.Fatalf("history action escapes the dock: %+v", send.Bounds)
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			t.Fatalf("history opened a dialog instead of the right dock: %+v", info)
		}
	}
}

func TestHistoryDockTogglesAndSendsCommand(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	if _, err := a.services.History.Append(model.HistoryEntry{
		HostID: "h1", Command: "tail -n 20 /var/log/app.log", Source: "terminal",
	}, false); err != nil {
		t.Fatal(err)
	}
	a.openHistory()
	if !a.historyDockOpen["h1"] || a.sessionDockMode["h1"] != "history" {
		t.Fatalf("history dock state = open:%v mode:%q", a.historyDockOpen["h1"], a.sessionDockMode["h1"])
	}
	if got := a.historyEntries.Peek(); len(got) != 1 || got[0].Command != "tail -n 20 /var/log/app.log" {
		t.Fatalf("history dock entries = %+v", got)
	}

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	text := textAccessInfo(t, tt, "tail -n 20 /var/log/app.log")
	if text.Bounds.X < 640 {
		t.Fatalf("history is not in the right dock: %+v", text.Bounds)
	}
	tt.Close()

	term := fakes.NewTerminal()
	a.services.Connections.SetTerminal("h1", term)
	a.sendHistoryCommand("h1", "tail -n 20 /var/log/app.log")
	if got := string(term.Input); got != "tail -n 20 /var/log/app.log\n" {
		t.Fatalf("sent history command = %q", got)
	}

	a.openHistory()
	if a.historyDockOpen["h1"] || a.sessionDockMode["h1"] != "" {
		t.Fatalf("second history click did not close dock: open:%v mode:%q", a.historyDockOpen["h1"], a.sessionDockMode["h1"])
	}
}
