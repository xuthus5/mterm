package app

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func TestSessionSidebarCompactLayout(t *testing.T) {
	a := uiAppFixture(t)
	a.expanded.Add("f:__loose")
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()

	for _, unwanted := range []string{uiT403, uiT404, uiT405, uiT187, fmt.Sprintf(uiT007, 0), "deploy@127.0.0.1"} {
		if _, ok := tt.Find(unwanted); ok {
			t.Fatalf("compact sidebar still shows %q", unwanted)
		}
	}
	if _, ok := tt.Find(fmt.Sprintf(uiT066, 2)); !ok {
		t.Fatal("sidebar does not show the session total")
	}

	folder, ok := tt.AccessByRole(ui.RoleTreeItem, uiT244)
	if !ok {
		t.Fatal("folder row not found in the session tree")
	}
	host, ok := tt.AccessByRole(ui.RoleTreeItem, "web-1")
	if !ok {
		t.Fatal("host row not found in the session tree")
	}
	for name, rect := range map[string]ui.Rect{"folder": folder.Bounds, "host": host.Bounds} {
		if math.Abs(float64(rect.H-24)) > 0.5 {
			t.Fatalf("%s row height = %.1f, want 24", name, rect.H)
		}
		if rect.X > 12 {
			t.Fatalf("%s left edge = %.1f, want compact padding", name, rect.X)
		}
	}
	for _, part := range []string{"127.0.0.1", "1", "deploy"} {
		if !strings.Contains(host.Description, part) {
			t.Fatalf("host tooltip %q does not contain %q", host.Description, part)
		}
	}
}

func TestSessionSidebarSingleClickSelectsAndDoubleClickOpens(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	a.tabs.Set(nil)
	a.tabIdx.Set(0)
	a.selected.Set("")
	a.expanded.Add("f:__loose")
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()

	row, ok := tt.AccessByRole(ui.RoleTreeItem, "web-1")
	if !ok {
		t.Fatal("host row not found in the session tree")
	}
	point := ui.Point{X: row.Bounds.X + row.Bounds.W/2, Y: row.Bounds.Y + row.Bounds.H/2}
	tt.ClickAt(point)
	tt.Frame()
	if a.selected.Peek() != "h1" {
		t.Fatalf("single click selected %q, want h1", a.selected.Peek())
	}
	if tabs := a.tabs.Peek(); len(tabs) != 0 {
		t.Fatalf("single click opened a tab: %#v", tabs)
	}

	tt.ClickCount(point, 2)
	tt.Frame()
	tabs := a.tabs.Peek()
	if len(tabs) != 1 || tabs[0].key != "h1" {
		t.Fatalf("double click did not open h1: %#v", tabs)
	}
}

func TestSessionSidebarDoubleClickReconnectsDisconnectedTab(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	a.tabs.Set([]tabItem{
		{key: "h1", title: "web-1", status: "disconnected", err: uiT173, panes: []string{"h1"}},
		{key: "h2", title: "db-1", status: "disconnected", err: uiT173, panes: []string{"h2"}},
	})
	a.tabIdx.Set(1)
	a.expanded.Add("f:__loose")
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()

	row, ok := tt.AccessByRole(ui.RoleTreeItem, "web-1")
	if !ok {
		t.Fatal("host row not found in the session tree")
	}
	point := ui.Point{X: row.Bounds.X + row.Bounds.W/2, Y: row.Bounds.Y + row.Bounds.H/2}
	tt.ClickAt(point)
	tt.Frame()
	if a.connections().Attempting("h1") {
		t.Fatal("single click started a reconnect")
	}

	tt.ClickCount(point, 2)
	tt.Frame()
	if !a.connections().Attempting("h1") {
		t.Fatal("double click did not reconnect the disconnected session")
	}
	if got := a.tabState("h1").status; got != "connecting" {
		t.Fatalf("reconnected tab status = %q, want connecting", got)
	}
}

func TestSessionSearchFiltersAndAutoExpands(t *testing.T) {
	a := uiAppFixture(t)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if err := tt.Focus(uiT215); err != nil {
		t.Fatal(err)
	}
	tt.Type("web")
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleTreeItem, "web-1"); !ok {
		t.Fatal("matching host is not visible in the tree while searching")
	}
	if _, ok := tt.AccessByRole(ui.RoleTreeItem, "db-1"); ok {
		t.Fatal("non-matching host is still visible in the tree while searching")
	}
	if _, ok := tt.Find(fmt.Sprintf(uiT096, 1)); !ok {
		t.Fatal("search summary does not show the matched count")
	}
	if _, ok := tt.Find(uiT441); !ok {
		t.Fatal("search summary does not show the filtered indicator")
	}
	folder, ok := tt.AccessByRole(ui.RoleTreeItem, uiT244)
	if !ok || !folder.Expanded {
		t.Fatal("matching folder was not expanded during search")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := tt.Find(fmt.Sprintf(uiT066, 2)); !ok {
		t.Fatal("clearing search did not restore the total count")
	}
	if _, ok := tt.Find(uiT441); ok {
		t.Fatal("filtered indicator remains after clearing search")
	}
}

func TestSessionSearchMatchesAssetFields(t *testing.T) {
	hosts := []model.Host{
		{ID: "h1", Name: "web-1", Addr: "127.0.0.1", Port: 1, User: "deploy", Environment: "production", Project: "billing", Notes: "invoice", Tags: []string{"critical"}},
		{ID: "h2", Name: "db-1", Addr: "127.0.0.2", Port: 1, User: "deploy"},
	}
	for _, term := range []string{"production", "billing", "invoice", "critical"} {
		t.Run(term, func(t *testing.T) {
			a := uiAppFixture(t)
			a.hosts.Set(hosts)
			a.query.Set(term)
			tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleTreeItem, "web-1"); !ok {
				t.Fatalf("asset search %q did not show web-1 in the tree", term)
			}
			if _, ok := tt.AccessByRole(ui.RoleTreeItem, "db-1"); ok {
				t.Fatalf("asset search %q also showed db-1 in the tree", term)
			}
		})
	}
}
