package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/plugin"
)

func TestPluginSessionToolbarIcon(t *testing.T) {
	status := pluginTestStatus("com.example.toolbar", "System Monitor", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("monitor", "Monitor", plugin.SurfaceSessionDock, plugin.ScopeApplication),
		pluginTestEntry("monitor2", "Monitor2", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	var openedSession application.PluginSession
	openCalls := 0
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			openCalls++
			openedSession = session
			return pluginapi.UIResponse{
				Revision: 1, Title: "System Monitor", View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "monitor panel"}}},
			}, nil
		}
	})
	a.winW.Set(1280)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	icon := accessInfo(t, tt, "System Monitor")
	if icon.Bounds.W != 28 || icon.Bounds.H != 28 {
		t.Fatalf("plugin toolbar icon bounds = %+v, want 28x28", icon.Bounds)
	}
	split := accessInfo(t, tt, uiT104)
	if icon.Bounds.X <= split.Bounds.X {
		t.Fatalf("plugin icon is not after built-in tools: icon=%+v split=%+v", icon.Bounds, split.Bounds)
	}
	count := 0
	for _, info := range tt.AccessAll() {
		if info.Name == "System Monitor" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("one plugin produced %d toolbar icons, want 1", count)
	}
	if err := tt.Click("System Monitor"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return openCalls == 1 && state != nil && state.hasResponse
	})
	if a.sessionDockMode["h1"] != "plugin:"+status.Installation.ID {
		t.Fatalf("session dock mode = %q", a.sessionDockMode["h1"])
	}
	if openedSession.HostID != "" || openedSession.HostName != "" || openedSession.Remote {
		t.Fatalf("application-scope plugin received SSH host context: %+v", openedSession)
	}
	tt.Frame()
	if !tt.HasExactText("monitor panel") {
		t.Fatalf("plugin dock content missing: %v", tt.Texts())
	}
}

func TestPluginSessionToolbarOverflowAtNarrowWidth(t *testing.T) {
	var statuses []application.PluginStatus
	for i := 0; i < 8; i++ {
		statuses = append(statuses, pluginTestStatus(
			"com.example.many"+string(rune('a'+i)),
			"Plugin "+string(rune('A'+i)),
			"1.0.0", application.PluginStateStopped, true, true, nil,
			pluginTestEntry("main", "Entry "+string(rune('A'+i)), plugin.SurfaceSessionDock, plugin.ScopeApplication),
		))
	}
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = statuses
	})
	a.winW.Set(820)
	a.sideW.Set(240)
	tt := ui.NewTester(func() { a.view(nil) }, 820, 800)
	tt.Frame()
	defer tt.Close()
	builtins := []string{uiT124, uiT314, uiT264, uiT115, uiT112, uiT221, uiT307, uiT104}
	lastX := float32(0)
	for _, label := range builtins {
		info := accessInfo(t, tt, label)
		bounds := info.Bounds
		if bounds.Y <= 38 {
			t.Fatalf("narrow toolbar control %q escaped session toolbar: %+v", label, bounds)
		}
		if bounds.X < lastX {
			t.Fatalf("built-in tool %q overlapped/reordered: %+v", label, bounds)
		}
		lastX = bounds.X + bounds.W
		if bounds.X+bounds.W > 821 {
			t.Fatalf("built-in tool %q escaped window: %+v", label, bounds)
		}
	}
	more := accessInfo(t, tt, uiPluginMorePlugins)
	if more.Bounds.W != 28 || more.Bounds.X < lastX-1 {
		t.Fatalf("plugin overflow button = %+v", more.Bounds)
	}
	visiblePlugins := 0
	for _, status := range statuses {
		if _, ok := tt.Find(status.Installation.Name); ok {
			visiblePlugins++
		}
	}
	if visiblePlugins >= len(statuses) {
		t.Fatalf("all %d plugins fit at narrow width; overflow not exercised", len(statuses))
	}
	if err := tt.Click(uiPluginMorePlugins); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	hiddenLabel := "Plugin H · Entry H"
	if !hasAccessName(tt, hiddenLabel) && !tt.HasExactText(hiddenLabel) {
		t.Fatalf("overflow menu missing hidden plugin %q: %v", hiddenLabel, tt.Texts())
	}
	if err := tt.Click(hiddenLabel); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		return a.sessionDockMode["h1"] == "plugin:"+statuses[7].Installation.ID
	})
}

func TestPluginBackgroundHasNoSessionIcon(t *testing.T) {
	background := pluginTestStatus("com.example.background", "Background Worker", "1.0.0", application.PluginStateRunning, true, true, nil)
	background.Installation.Manifest.Runtime.Activation = plugin.ActivationBackground
	errorPlugin := pluginTestStatus("com.example.errortoolbar", "Error Toolbar", "1.0.0", application.PluginStateError, true, false, nil,
		pluginTestEntry("main", "Error", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	quarantined := pluginTestStatus("com.example.quarantine", "Quarantine Toolbar", "1.0.0", application.PluginStateQuarantined, true, false, nil,
		pluginTestEntry("main", "Quarantine", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	disabled := pluginTestStatus("com.example.disabledtoolbar", "Disabled Toolbar", "1.0.0", application.PluginStateDisabled, false, false, nil,
		pluginTestEntry("main", "Disabled", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	window := pluginTestStatus("com.example.window", "Window Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("window", "Window", plugin.SurfaceWindow, plugin.ScopeApplication))
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{background, errorPlugin, quarantined, disabled, window}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	for _, name := range []string{"Background Worker", "Error Toolbar", "Quarantine Toolbar", "Disabled Toolbar", "Window Plugin"} {
		if _, ok := topToolbarBounds(tt, name); ok {
			t.Fatalf("ineligible plugin %q appeared in session toolbar", name)
		}
	}
}

func TestPluginDockOpenSwitchAndFallback(t *testing.T) {
	status := pluginTestStatus("com.example.fallback", "Fallback Plugin", "1.0.0", application.PluginStateStopped, true, true, []string{plugin.PermissionSessionContext},
		pluginTestEntry("main", "Fallback", plugin.SurfaceSessionDock, plugin.ScopeSession))
	var openedHost string
	eventCalls := 0
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			openedHost = session.HostID
			return pluginapi.UIResponse{Revision: 1, Title: "Fallback", View: pluginapi.View{
				Type: "page", RefreshMs: 60000, Children: []pluginapi.View{{Type: "text", Text: "fallback panel"}},
			}}, nil
		}
		manager.EventFn = func(ctx context.Context, id, entryID string, session application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			eventCalls++
			return pluginapi.UIResponse{Revision: 2, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "refreshed"}}}}, nil
		}
	})
	enableAssistantUI(t, a)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Fallback Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	if openedHost != "h1" {
		t.Fatalf("current-session plugin host = %q, want h1", openedHost)
	}
	state := a.pluginDockState("h1", status.Installation.ID)
	// Switch to a built-in dock; the plugin refresh is paused.
	a.showHistoryDock("h1")
	if a.sessionDockMode["h1"] != "history" || !state.paused {
		t.Fatalf("switching built-in dock did not pause plugin: mode=%q paused=%t", a.sessionDockMode["h1"], state.paused)
	}
	// Reopen from the toolbar; cached state is reused and refreshed.
	tt.Frame()
	if err := tt.Click("Fallback Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return eventCalls >= 1 && !state.paused })
	if a.sessionDockMode["h1"] != "plugin:"+status.Installation.ID {
		t.Fatalf("plugin dock did not reopen: %q", a.sessionDockMode["h1"])
	}
	// Disable the plugin through the manager change notification; only the
	// plugin mode is removed from the open stack, revealing the previously
	// opened history panel instead of implicitly opening AI.
	manager.Statuses[0].Installation.Enabled = false
	manager.Statuses[0].State = application.PluginStateDisabled
	manager.Statuses[0].Healthy = false
	manager.NotifyChange()
	waitForApp(t, h, func() bool { return a.sessionDockMode["h1"] != "plugin:"+status.Installation.ID })
	if a.sessionDockMode["h1"] != "history" {
		t.Fatalf("fallback dock mode = %q, want history", a.sessionDockMode["h1"])
	}
	if a.aiDockOpen["h1"] || a.activeDockMode("h1") == "ai" {
		t.Fatal("disabling a plugin implicitly opened the AI assistant")
	}
}

func pluginMonitorTestView(round, rows int) pluginapi.View {
	tableRows := make([][]string, rows)
	for i := range tableRows {
		tableRows[i] = []string{
			fmt.Sprintf("proc-%03d", i),
			fmt.Sprintf("cpu-%02d-r%d", i, round),
			"running",
		}
	}
	return pluginapi.View{Type: "page", ID: "system-monitor", RefreshMs: 0, Children: []pluginapi.View{
		{Type: "toolbar", Children: []pluginapi.View{
			{Type: "button", ID: "toggle", Label: fmt.Sprintf("Toggle %d", round), ActionID: "toggle-pause", Tone: "secondary"},
		}},
		{Type: "card", ID: "summary", Children: []pluginapi.View{
			{Type: "text", ID: "sample", Label: "Sample", Text: fmt.Sprintf("sample %d", round)},
			{Type: "status", Text: fmt.Sprintf("Live %d", round), Tone: "success"},
			{Type: "progress", Label: "CPU utilization", Progress: 30 + float64(round), Total: 100, Values: []float64{10, 20, 30 + float64(round)}},
		}},
		{Type: "table", ID: "process-table", Label: "Processes", Columns: []pluginapi.Column{
			{Label: "PID", Width: 80}, {Label: "CPU", Width: 110}, {Label: "State", Grow: 1},
		}, Rows: tableRows},
	}}
}

func pluginDockScrollInfo(t *testing.T, tt *ui.Tester) ui.AccessInfo {
	t.Helper()
	var chosen ui.AccessInfo
	found := false
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleScroll || info.Bounds.W < 240 || info.Bounds.H < 180 || info.Bounds.X < 700 {
			continue
		}
		if !found || info.Bounds.X > chosen.Bounds.X {
			chosen = info
			found = true
		}
	}
	if !found {
		t.Fatalf("plugin dock scroll container not found: %+v", tt.AccessAll())
	}
	return chosen
}

func TestPluginDockRefreshUpdatesInPlaceWithoutResettingScroll(t *testing.T) {
	status := pluginTestStatus("com.example.refreshscroll", "System Monitor", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("monitor", "Monitor", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	var rounds atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, Title: "System Monitor", View: pluginMonitorTestView(0, 60)}, nil
		}
		manager.EventFn = func(context.Context, string, string, application.PluginSession, pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			round := int(rounds.Add(1))
			view := pluginMonitorTestView(round, 60)
			if round == 1 {
				view.RefreshMs = 40
			}
			return pluginapi.UIResponse{Revision: int64(round + 1), Title: "System Monitor", View: view}, nil
		}
	})
	a.winW.Set(1280)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("System Monitor"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	state := a.pluginDockState("h1", status.Installation.ID)
	scroll := pluginDockScrollInfo(t, tt)
	tt.Scroll(scroll.Bounds.Center(), 0, 520)
	tt.Frame()
	if state.scroll.Y() < 100 {
		t.Fatalf("plugin dock did not scroll before refresh: y=%v", state.scroll.Y())
	}
	scrollY := state.scroll.Y()
	titleBefore := accessInfo(t, tt, "sample 0")
	buttonBefore, ok := tt.AccessByRole(ui.RoleButton, "Toggle 0")
	if !ok {
		t.Fatal("plugin dock toggle button not found before refresh")
	}
	cellBefore := textAccessInfo(t, tt, "cpu-00-r0")
	dockRevBefore := a.plugins.dockRev.Peek()
	remakesBefore := len(tt.Remakes())

	a.refreshPluginDock(state)
	waitForApp(t, h, func() bool {
		return rounds.Load() >= 2 && state.response.Revision == 3 && !state.refreshing && state.refreshTimer == nil
	})
	tt.Frame()
	if got := state.scroll.Y(); absFan(got-scrollY) > 1 {
		t.Fatalf("plugin refresh reset scroll: before=%v after=%v", scrollY, got)
	}
	if got := a.plugins.dockRev.Peek(); got != dockRevBefore {
		t.Fatalf("plugin data refresh remounted dock shell: dockRev %d -> %d", dockRevBefore, got)
	}
	titleAfter := accessInfo(t, tt, "sample 2")
	if titleAfter.ID != titleBefore.ID {
		t.Fatalf("updated text remade its node: before=%d after=%d", titleBefore.ID, titleAfter.ID)
	}
	buttonAfter, ok := tt.AccessByRole(ui.RoleButton, "Toggle 2")
	if !ok {
		t.Fatalf("updated button label missing after refresh: %v", tt.Texts())
	}
	if buttonAfter.ID != buttonBefore.ID {
		t.Fatalf("updated button remade its node: before=%d after=%d", buttonBefore.ID, buttonAfter.ID)
	}
	cellAfter := textAccessInfo(t, tt, "cpu-00-r2")
	if cellAfter.ID != cellBefore.ID {
		t.Fatalf("updated table cell remade its node: before=%d after=%d", cellBefore.ID, cellAfter.ID)
	}
	for _, remake := range tt.Remakes()[remakesBefore:] {
		if remake.Remade() {
			t.Fatalf("plugin data refresh remade %d nodes at %s (%s)", remake.Made, remake.At, remake.Cause)
		}
	}
}

func TestPluginDockStructuralRefreshAndRemountPreserveScroll(t *testing.T) {
	status := pluginTestStatus("com.example.structscroll", "System Monitor", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("monitor", "Monitor", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	var refreshes atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, Title: "System Monitor", View: pluginMonitorTestView(0, 60)}, nil
		}
		manager.EventFn = func(context.Context, string, string, application.PluginSession, pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			round := int(refreshes.Add(1))
			view := pluginMonitorTestView(round, 40)
			view.Children = append([]pluginapi.View{{
				Type: "banner", Tone: "warning", Text: "structural refresh banner",
			}}, view.Children...)
			return pluginapi.UIResponse{Revision: int64(round + 1), Title: "System Monitor", View: view}, nil
		}
	})
	a.winW.Set(1280)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("System Monitor"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	state := a.pluginDockState("h1", status.Installation.ID)
	scroll := pluginDockScrollInfo(t, tt)
	tt.Scroll(scroll.Bounds.Center(), 0, 420)
	tt.Frame()
	scrollY := state.scroll.Y()
	if scrollY < 100 {
		t.Fatalf("plugin dock did not scroll: y=%v", scrollY)
	}

	a.refreshPluginDock(state)
	waitForApp(t, h, func() bool {
		return refreshes.Load() >= 1 && state.response.Revision == 2 && !state.refreshing
	})
	tt.Frame()
	if got := state.scroll.Y(); absFan(got-scrollY) > 1 {
		t.Fatalf("structural plugin refresh reset scroll: before=%v after=%v", scrollY, got)
	}
	if !tt.HasExactText("structural refresh banner") {
		t.Fatalf("structural refresh content missing: %v", tt.Texts())
	}

	beforeRemount := state.scroll.Y()
	a.showHistoryDock("h1")
	tt.Frame()
	if a.sessionDockMode["h1"] != "history" {
		t.Fatalf("dock did not switch to history: %q", a.sessionDockMode["h1"])
	}
	if err := tt.Click("System Monitor"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && !state.paused && state.response.Revision >= 3 && !state.refreshing
	})
	tt.Frame()
	if got := state.scroll.Y(); absFan(got-beforeRemount) > 1 {
		t.Fatalf("dock remount lost plugin scroll: before=%v after=%v", beforeRemount, got)
	}
}

func TestPluginDockLoadingAndRetryAreReactive(t *testing.T) {
	status := pluginTestStatus("com.example.loadretry", "Retry Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Retry", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	release := make(chan struct{})
	var calls atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			if calls.Add(1) == 1 {
				<-release
				return pluginapi.UIResponse{}, errors.New("boom")
			}
			return pluginapi.UIResponse{Revision: 2, Title: "Retry Plugin", View: pluginapi.View{
				Type: "page", Children: []pluginapi.View{{Type: "text", Text: "recovered panel"}},
			}}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Retry Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return calls.Load() == 1 && state != nil && state.loading
	})
	tt.Frame()
	if !tt.HasExactText(uiPluginDockLoading) {
		t.Fatalf("plugin dock loading state missing: %v", tt.Texts())
	}
	close(release)
	var state *pluginDockState
	waitForApp(t, h, func() bool {
		state = a.pluginDockState("h1", status.Installation.ID)
		return state != nil && !state.loading && state.err != ""
	})
	tt.Frame()
	if !tt.HasExactText(uiPluginRetry) || !tt.HasExactText(state.err) {
		t.Fatalf("plugin dock error/retry state missing: %v", tt.Texts())
	}
	if err := tt.Click(uiPluginRetry); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse && state.response.Revision == 2
	})
	tt.Frame()
	if !tt.HasExactText("recovered panel") || tt.HasExactText(uiPluginDockLoading) {
		t.Fatalf("plugin dock retry did not render response: %v", tt.Texts())
	}
}

func TestPluginDockListRefreshUpdatesItemsInPlace(t *testing.T) {
	status := pluginTestStatus("com.example.listrefresh", "List Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "List", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	listView := func(round int, withBadge bool) pluginapi.View {
		first := pluginapi.Item{
			ID: "alpha", Title: fmt.Sprintf("Alpha %d", round), Subtitle: fmt.Sprintf("subtitle %d", round),
			Tone: "success", ActionID: "open-alpha",
			Fields: []pluginapi.ItemField{{Label: "Value", Value: fmt.Sprintf("value %d", round)}},
		}
		if withBadge {
			first.Badge = fmt.Sprintf("badge %d", round)
		}
		return pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "list", Label: "Items", Items: []pluginapi.Item{
			first,
			{ID: "beta", Title: fmt.Sprintf("Beta %d", round), Value: "static beta"},
		}}}}
	}
	var refreshes atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: listView(0, false)}, nil
		}
		manager.EventFn = func(context.Context, string, string, application.PluginSession, pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			round := int(refreshes.Add(1))
			return pluginapi.UIResponse{Revision: int64(round + 1), View: listView(round, round >= 2)}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("List Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	state := a.pluginDockState("h1", status.Installation.ID)
	titleBefore, ok := tt.AccessByRole(ui.RoleButton, "Alpha 0")
	if !ok {
		t.Fatalf("list item button missing: %v", tt.Texts())
	}
	if !tt.HasExactText("value 0") {
		t.Fatalf("list field value missing before refresh: %v", tt.Texts())
	}

	a.refreshPluginDock(state)
	waitForApp(t, h, func() bool { return state.response.Revision == 2 && !state.refreshing })
	tt.Frame()
	titleAfter, ok := tt.AccessByRole(ui.RoleButton, "Alpha 1")
	if !ok || titleAfter.ID != titleBefore.ID {
		t.Fatalf("list item title update remade row: before=%d after=%+v ok=%t", titleBefore.ID, titleAfter, ok)
	}
	if !tt.HasExactText("value 1") || tt.HasExactText("value 0") {
		t.Fatalf("list field did not update in place: %v", tt.Texts())
	}

	a.refreshPluginDock(state)
	waitForApp(t, h, func() bool { return state.response.Revision == 3 && !state.refreshing })
	tt.Frame()
	if !tt.HasExactText("badge 2") || !tt.HasExactText("Alpha 2") {
		t.Fatalf("list shape change did not update row: %v", tt.Texts())
	}
}

func TestPluginDockStateUsesHostScopeOnlyForSessionPlugins(t *testing.T) {
	status := pluginTestStatus("com.example.hostscope", "Host Scope", "1.0.0", application.PluginStateStopped, true, true, []string{plugin.PermissionSessionContext},
		pluginTestEntry("main", "Host", plugin.SurfaceSessionDock, plugin.ScopeSession))
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	var seen application.PluginSession
	var seenMu sync.Mutex
	manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
		seenMu.Lock()
		seen = session
		seenMu.Unlock()
		return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "text", Text: "scoped"}}, nil
	}
	contribution, _ := a.pluginToolbarContributionByID(status.Installation.ID)
	a.openPluginDock("h1", contribution)
	waitForApp(t, h, func() bool { seenMu.Lock(); defer seenMu.Unlock(); return seen.HostID != "" })
	seenMu.Lock()
	defer seenMu.Unlock()
	if seen.HostID != "h1" || seen.HostName == "" {
		t.Fatalf("current-session context = %+v", seen)
	}
}

func TestPluginDockUsesItsOwnPaneSession(t *testing.T) {
	status := pluginTestStatus("com.example.panescope", "Pane Scope", "1.0.0", application.PluginStateStopped, true, true, []string{plugin.PermissionSessionContext},
		pluginTestEntry("main", "Pane", plugin.SurfaceSessionDock, plugin.ScopeSession))
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "text", Text: "pane plugin"}}, nil
		}
	})
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}, {key: "h2", title: "db-1", status: "connected"}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	contribution, _ := a.pluginToolbarContributionByID(status.Installation.ID)
	a.openPluginDock("h1", contribution)
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	a.tabIdx.Set(1)
	a.selected.Set("h2")
	state := a.pluginDockState("h1", status.Installation.ID)
	session := a.pluginSessionForDock(state)
	if session.Key != "h1" || session.HostID != "h1" || session.HostName != "web-1" || !session.Remote || !session.Connected {
		t.Fatalf("plugin dock followed the wrong active pane: %+v", session)
	}
}

func TestPluginDockRefreshesOnReconnectWithConnectedSession(t *testing.T) {
	status := pluginTestStatus("com.example.reconnect", "Reconnect Plugin", "1.0.0", application.PluginStateStopped, true, true, []string{plugin.PermissionSessionContext},
		pluginTestEntry("main", "Reconnect", plugin.SurfaceSessionDock, plugin.ScopeSession))
	refreshed := make(chan application.PluginSession, 8)
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "connected panel"}}}}, nil
		}
		manager.EventFn = func(_ context.Context, _ string, _ string, session application.PluginSession, _ pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			refreshed <- session
			return pluginapi.UIResponse{Revision: 2, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "refreshed panel"}}}}, nil
		}
	})
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	contribution, _ := a.pluginToolbarContributionByID(status.Installation.ID)
	a.openPluginDock("h1", contribution)
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	a.applyConnectionState(application.ConnectionState{Key: "h1", TabKey: "h1", Status: "disconnected", Err: "offline"})
	waitForApp(t, h, func() bool { return a.tabState("h1").status == "disconnected" })
	deadline := time.After(2 * time.Second)
	for {
		select {
		case session := <-refreshed:
			if session.Key != "h1" || session.HostID != "h1" || !session.Remote || session.Connected {
				t.Fatalf("disconnect refresh session = %+v", session)
			}
			goto disconnectedRefreshed
		case <-deadline:
			t.Fatal("disconnect did not refresh the plugin dock")
		}
	}

disconnectedRefreshed:
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && !state.refreshing && state.refreshTimer == nil
	})
	a.applyConnectionState(application.ConnectionState{Key: "h1", TabKey: "h1", Status: "connected"})
	deadline = time.After(2 * time.Second)
	for {
		select {
		case session := <-refreshed:
			if session.Key != "h1" || session.HostID != "h1" || !session.Remote || !session.Connected {
				t.Fatalf("reconnect refresh session = %+v", session)
			}
			return
		case <-deadline:
			t.Fatal("reconnect did not refresh the plugin dock")
		}
	}
}

func TestPluginDockReconnectCancelsStaleDisconnectRefresh(t *testing.T) {
	status := pluginTestStatus("com.example.reconnectrace", "Reconnect Race", "1.0.0", application.PluginStateStopped, true, true, []string{plugin.PermissionSessionContext},
		pluginTestEntry("main", "Reconnect Race", plugin.SurfaceSessionDock, plugin.ScopeSession))
	disconnectStarted := make(chan struct{})
	connectedRefreshed := make(chan application.PluginSession, 1)
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, Title: "initial", View: pluginapi.View{Type: "page", RefreshMs: 60000}}, nil
		}
		manager.EventFn = func(ctx context.Context, _ string, _ string, session application.PluginSession, _ pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			if !session.Connected {
				select {
				case <-disconnectStarted:
				default:
					close(disconnectStarted)
				}
				<-ctx.Done()
				return pluginapi.UIResponse{}, ctx.Err()
			}
			select {
			case connectedRefreshed <- session:
			default:
			}
			return pluginapi.UIResponse{Revision: 2, Title: "reconnected", View: pluginapi.View{Type: "page", RefreshMs: 60000}}, nil
		}
	})
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	contribution, _ := a.pluginToolbarContributionByID(status.Installation.ID)
	a.openPluginDock("h1", contribution)
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})

	a.applyConnectionState(application.ConnectionState{Key: "h1", TabKey: "h1", Status: "disconnected", Err: "offline"})
	waitForApp(t, h, func() bool {
		select {
		case <-disconnectStarted:
			return true
		default:
			return false
		}
	})
	a.applyConnectionState(application.ConnectionState{Key: "h1", TabKey: "h1", Status: "connected"})
	waitForApp(t, h, func() bool {
		select {
		case session := <-connectedRefreshed:
			if !session.Connected || !session.Remote || session.Key != "h1" {
				t.Fatalf("reconnect refresh session = %+v", session)
			}
			return true
		default:
			return false
		}
	})
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && !state.refreshing && state.response.Title == "reconnected"
	})
}

func TestPluginDockDisconnectDuringInitialOpenReloadsDisconnectedSession(t *testing.T) {
	status := pluginTestStatus("com.example.openrace", "Open Race", "1.0.0", application.PluginStateStopped, true, true, []string{plugin.PermissionSessionContext},
		pluginTestEntry("main", "Open Race", plugin.SurfaceSessionDock, plugin.ScopeSession))
	firstOpenStarted := make(chan struct{})
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, _ string, _ string, session application.PluginSession) (pluginapi.UIResponse, error) {
			if session.Connected {
				select {
				case <-firstOpenStarted:
				default:
					close(firstOpenStarted)
				}
				<-ctx.Done()
				return pluginapi.UIResponse{}, ctx.Err()
			}
			return pluginapi.UIResponse{Revision: 2, Title: "disconnected", View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "disconnected panel"}}}}, nil
		}
	})
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	contribution, _ := a.pluginToolbarContributionByID(status.Installation.ID)
	a.openPluginDock("h1", contribution)
	waitForApp(t, h, func() bool {
		select {
		case <-firstOpenStarted:
			return true
		default:
			return false
		}
	})
	a.applyConnectionState(application.ConnectionState{Key: "h1", TabKey: "h1", Status: "disconnected", Err: "offline"})
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse && !state.loading && state.response.Title == "disconnected"
	})
}

func TestPluginSessionForLocalShellIsNotRemote(t *testing.T) {
	a, _, _ := newPluginScreenFixture(t, nil)
	a.tabs.Set([]tabItem{{key: "local-1", title: uiT245, status: "connected", local: true}, {key: "h2", title: "db-1", status: "connected"}})
	local := a.pluginSessionForPane("local-1")
	if local.Remote || local.HostID != "" || !local.Connected {
		t.Fatalf("local shell plugin session = %+v", local)
	}
	remote := a.pluginSessionForPane("h2")
	if !remote.Remote || remote.HostID != "h2" || !remote.Connected {
		t.Fatalf("remote SSH plugin session = %+v", remote)
	}
}

func TestPluginDockUserActionCancelsInFlightRefresh(t *testing.T) {
	status := pluginTestStatus("com.example.actionrefresh", "Action Refresh", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Action Refresh", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	refreshStarted := make(chan struct{}, 1)
	var actionCalls atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page", RefreshMs: 500, Children: []pluginapi.View{
				{Type: "button", Label: "Apply", ActionID: "apply"},
			}}}, nil
		}
		manager.EventFn = func(ctx context.Context, _ string, _ string, _ application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			if event.Kind == "refresh" {
				select {
				case refreshStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return pluginapi.UIResponse{}, ctx.Err()
			}
			if event.Kind == "action" && event.Action == "apply" {
				actionCalls.Add(1)
				return pluginapi.UIResponse{Revision: 2, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "action applied"}}}}, nil
			}
			return pluginapi.UIResponse{}, errors.New("unexpected event")
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Action Refresh"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	state := a.pluginDockState("h1", status.Installation.ID)
	a.refreshPluginDock(state)
	select {
	case <-refreshStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight refresh did not start")
	}
	a.pluginDockAction(state, "apply", nil)
	waitForApp(t, h, func() bool {
		return actionCalls.Load() == 1 && state.response.Revision == 2 && !state.refreshing
	})
	if state.err != "" || state.response.View.Children[0].Text != "action applied" {
		t.Fatalf("user action while refreshing was lost: err=%q response=%+v", state.err, state.response)
	}
}
