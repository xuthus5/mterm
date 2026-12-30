package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/plugin"
)

func float64Ptr(v float64) *float64 { return &v }

func pluginFormControlByID(state *pluginDockState, id string) *pluginFormControl {
	if state == nil {
		return nil
	}
	for key, ctrl := range state.formControls {
		if strings.HasSuffix(key, ":"+id) {
			return ctrl
		}
	}
	return nil
}

func TestPluginDeclarativeUIRenderingAndTheme(t *testing.T) {
	status := pluginTestStatus("com.example.render", "Render Plugin", "1.0.0", application.PluginStateStopped, true, true,
		[]string{plugin.PermissionLinksOpen}, pluginTestEntry("main", "Render", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	longName := "very-long-resource-name-that-must-be-clipped-" + strings.Repeat("x", 80)
	view := pluginapi.View{Type: "page", Children: []pluginapi.View{
		{Type: "card", Children: []pluginapi.View{
			{Type: "text", Label: "Summary", Text: "GPU node ready", Hint: "ready hint"},
			{Type: "markdown", Text: "## Overview\n\n- **Healthy**\n\n[Safe link](https://example.com/docs)"},
			{Type: "status", Tone: "success", Text: "Healthy"},
			{Type: "progress", Label: "Progress", Progress: 40, Total: 100},
			{Type: "log", Text: "line one\nline two"},
		}},
		{Type: "table", Label: "Resources", Columns: []pluginapi.Column{
			{Label: "Resource Name", Grow: 1}, {Label: "State", Width: 64}, {Label: "Restarts", Width: 54, Align: "right"},
		}, Rows: [][]string{{longName, "Running", "3"}}},
		{Type: "list", Items: []pluginapi.Item{{ID: "pod-1", Title: "Pod", Subtitle: "namespace default", Badge: "ok", Tone: "success", ActionID: "open-pod"}}},
		{Type: "form", Children: []pluginapi.View{
			{Type: "text_input", ID: "name", Label: "Name", Value: "initial"},
			{Type: "number", ID: "count", Label: "Count", Number: float64Ptr(2)},
			{Type: "select", ID: "mode", Label: "Mode", Value: "safe", Options: []pluginapi.Option{{Value: "safe", Label: "Safe"}, {Value: "all", Label: "All"}}},
			{Type: "switch", ID: "enabled", Label: "Enabled", Checked: true},
			{Type: "button", Label: "Apply", ActionID: "apply", Tone: "primary"},
		}},
		{Type: "toolbar", Children: []pluginapi.View{{Type: "button", Label: "Refresh", ActionID: "refresh"}}},
	}}
	var events []pluginapi.UIEvent
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, Title: "Render", View: view}, nil
		}
		manager.EventFn = func(ctx context.Context, id, entryID string, session application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			events = append(events, event)
			return pluginapi.UIResponse{Revision: 2, Title: "Render", View: pluginapi.View{
				Type: "page", Children: []pluginapi.View{{Type: "text", Text: "applied value " + event.Action}},
			}}, nil
		}
	})
	a.filePanelW.Set(420)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 900)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Render Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	for _, want := range []string{"GPU node ready", "ready hint", "Overview", "Healthy", "Progress", "line one", "line two", "Resources", longName, "Running", "Pod", "namespace default", "Name", "Count", "Mode", "Enabled", "Apply", "Refresh"} {
		if !tt.HasExactText(want) && !hasAccessName(tt, want) {
			t.Fatalf("declarative UI missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasExactText("## Overview") {
		t.Fatal("markdown heading rendered as raw Markdown source")
	}
	// Every button is accessible and all controls are named.
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "" {
			t.Fatalf("unnamed plugin button at %+v", info.Bounds)
		}
	}
	// Table columns align and long names stay inside their column.
	nameHeader := textAccessInfo(t, tt, "Resource Name")
	stateHeader := textAccessInfo(t, tt, "State")
	nameCell := textAccessInfo(t, tt, longName)
	stateCell := textAccessInfo(t, tt, "Running")
	assertColumnsOrdered(t, "Resource Name header", nameHeader.Bounds, "State header", stateHeader.Bounds)
	assertColumnsOrdered(t, "resource name", nameCell.Bounds, "state", stateCell.Bounds)
	if absFan(nameHeader.Bounds.X-nameCell.Bounds.X) > 1.5 || absFan(stateHeader.Bounds.X-stateCell.Bounds.X) > 1.5 {
		t.Fatalf("table header/data columns misaligned: name h=%+v c=%+v state h=%+v c=%+v", nameHeader.Bounds, nameCell.Bounds, stateHeader.Bounds, stateCell.Bounds)
	}
	if stateCell.Bounds.X+stateCell.Bounds.W > 1281 {
		t.Fatalf("table cell escaped window: %+v", stateCell.Bounds)
	}
	state := a.pluginDockState("h1", status.Installation.ID)
	// Unknown action IDs are rejected without reaching the plugin.
	beforeEvents := len(events)
	a.pluginDockAction(state, "unknown-action", nil)
	if state.err != uiPluginActionUnknown || len(events) != beforeEvents {
		t.Fatalf("unknown action handling err=%q events=%d", state.err, len(events))
	}
	// Fill the declarative form and click Apply; values travel with the event.
	pluginFormControlByID(state, "name").text.Set("changed")
	pluginFormControlByID(state, "count").text.Set("5")
	pluginFormControlByID(state, "mode").text.Set("all")
	pluginFormControlByID(state, "enabled").boolean.Set(false)
	tt.Frame()
	if err := tt.Click("Apply"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(events) == beforeEvents+1 && state.response.Revision == 2 })
	if events[0].Action != "apply" || events[0].Kind != "action" {
		t.Fatalf("form event = %+v", events[0])
	}
	var payload struct {
		ActionID string         `json:"actionId"`
		Values   map[string]any `json:"values"`
	}
	if err := json.Unmarshal(events[0].Value, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ActionID != "apply" || payload.Values["name"] != "changed" || payload.Values["count"].(float64) != 5 || payload.Values["mode"] != "all" || payload.Values["enabled"] != false {
		t.Fatalf("form payload = %+v", payload)
	}
	tt.Frame()
	if !tt.HasExactText("applied value apply") || state.err != "" {
		t.Fatalf("action response not rendered: err=%q texts=%v", state.err, tt.Texts())
	}
	// Theme and application font changes propagate to plugin content.
	a.dark.Set(false)
	tt.Frame()
	lightImage := tt.Image()
	a.dark.Set(true)
	tt.Frame()
	if imageDiff(lightImage, tt.Image()) == 0 {
		t.Fatal("plugin UI did not follow the application theme")
	}
	a.dark.Set(false)
	tt.Frame()
	beforeFont := tt.Image()
	a.appFontSize.Set(20)
	tt.Frame()
	if imageDiff(beforeFont, tt.Image()) == 0 {
		t.Fatal("plugin UI did not follow the application font size")
	}
}

func absFan(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func TestPluginUISchemaLimitsAndMalformedInput(t *testing.T) {
	status := pluginTestStatus("com.example.badrender", "Bad Render", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Bad", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	badView := pluginapi.View{Type: "webview", Text: "native controls"}
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: badView}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Bad Render"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.err != ""
	})
	state := a.pluginDockState("h1", status.Installation.ID)
	if state.hasResponse || state.err == "" {
		t.Fatalf("invalid component was accepted: %+v", state)
	}
	if strings.Contains(state.err, "native controls") {
		t.Fatal("raw plugin content leaked into the safe error")
	}
	tt.Frame()
	if !tt.HasExactText(state.err) {
		t.Fatalf("safe error not rendered: %v", tt.Texts())
	}
	// Renderer-level limits and malformed action ID checks.
	deep := pluginapi.View{Type: "text", Text: "leaf"}
	for i := 0; i < pluginapi.MaxUIViewDepth+2; i++ {
		deep = pluginapi.View{Type: "stack", Children: []pluginapi.View{deep}}
	}
	if validatePluginRenderView(deep, 0, &pluginRenderStats{}) {
		t.Fatal("over-deep plugin view passed renderer validation")
	}
	many := pluginapi.View{Type: "page"}
	for i := 0; i < pluginapi.MaxUIViewNodes+1; i++ {
		many.Children = append(many.Children, pluginapi.View{Type: "text", Text: "x"})
	}
	if validatePluginRenderView(many, 0, &pluginRenderStats{}) {
		t.Fatal("oversized plugin view passed renderer validation")
	}
	if pluginViewHasAction(pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "button", ActionID: "known"}}}, "unknown") {
		t.Fatal("unknown action ID matched a view")
	}
}

func TestPluginUISafeLinksAndMarkdown(t *testing.T) {
	status := pluginTestStatus("com.example.links", "Links", "1.0.0", application.PluginStateStopped, true, true,
		[]string{plugin.PermissionLinksOpen}, pluginTestEntry("main", "Links", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	var opened []string
	a.openURL = func(url string) { opened = append(opened, url) }
	if !a.openPluginLink(status.Installation.ID, "https://example.com/docs") {
		t.Fatal("allowed HTTPS link was not consumed")
	}
	if len(opened) != 1 || opened[0] != "https://example.com/docs" {
		t.Fatalf("opened links = %v", opened)
	}
	for _, unsafe := range []string{"javascript:alert(1)", "file:///etc/passwd", "http://user:pass@example.com"} {
		a.openPluginLink(status.Installation.ID, unsafe)
	}
	if len(opened) != 1 {
		t.Fatalf("unsafe plugin links opened: %v", opened)
	}
	// A plugin without links:open cannot open even safe external URLs.
	manager.Statuses[0].Installation.GrantedPermissions = nil
	manager.NotifyChange()
	waitForApp(t, h, func() bool {
		status, ok := a.pluginStatusByID(manager.Statuses[0].Installation.ID)
		return ok && len(status.Installation.GrantedPermissions) == 0
	})
	a.openPluginLink(manager.Statuses[0].Installation.ID, "https://example.com/blocked")
	if len(opened) != 1 {
		t.Fatalf("plugin without links:open still opened a URL: %v", opened)
	}
}

func TestPluginOwnWindowIsolatedSurface(t *testing.T) {
	status := pluginTestStatus("com.example.ownwindow", "Own Window", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("window", "Open Window", plugin.SurfaceWindow, plugin.ScopeApplication))
	var openedEntry string
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			openedEntry = entryID
			return pluginapi.UIResponse{}, nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginInstalledTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiPluginOpenWindow); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		return openedEntry == "window" && a.plugins.busy.Peek() == "" && a.plugins.notice.Peek() == uiPluginCompanionWindowNotice
	})
	if a.sessionDockMode["h1"] != "" {
		t.Fatal("own-window plugin was embedded in the session dock")
	}
	tt.Frame()
	if !tt.HasExactText(uiPluginCompanionWindowNotice) {
		t.Fatalf("own-window guidance missing: %v", tt.Texts())
	}
}

func TestPluginDeclarativeMethodActionAndDisabledControls(t *testing.T) {
	status := pluginTestStatus("com.example.method", "Method Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Method", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	view := pluginapi.View{Type: "page", Children: []pluginapi.View{
		{Type: "form", Children: []pluginapi.View{
			{Type: "text_input", ID: "lockedText", Label: "Locked Text", Value: "locked", Disabled: true},
			{Type: "textarea", ID: "lockedArea", Label: "Locked Area", Value: "locked", Disabled: true},
			{Type: "select", ID: "lockedSelect", Label: "Locked Select", Value: "a", Disabled: true,
				Options: []pluginapi.Option{{Value: "a", Label: "A"}, {Value: "b", Label: "B"}}},
			{Type: "switch", ID: "lockedSwitch", Label: "Locked Switch", Disabled: true},
		}},
		{Type: "button", Label: "Run Method", Method: "run-method", MethodArgs: json.RawMessage(`{"mode":"direct"}`)},
	}}
	var events []pluginapi.UIEvent
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: view}, nil
		}
		manager.EventFn = func(_ context.Context, _ string, _ string, _ application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			events = append(events, event)
			return pluginapi.UIResponse{Revision: 2, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "method applied"}}}}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 900)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Method Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	for _, name := range []string{"Locked Text", "Locked Area", "Locked Select", "Locked Switch"} {
		if info := accessInfo(t, tt, name); !info.Disabled {
			t.Fatalf("disabled control %q rendered enabled: %+v", name, info)
		}
	}
	if err := tt.Click("Run Method"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return len(events) == 1 && state.response.Revision == 2
	})
	if events[0].Kind != "action" || events[0].Action != "run-method" || string(events[0].Value) != `{"mode":"direct"}` {
		t.Fatalf("method action event = %+v value=%s", events[0], events[0].Value)
	}
}

func TestPluginProgressSparklineRenders(t *testing.T) {
	status := pluginTestStatus("com.example.spark", "Spark Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Spark", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	view := pluginapi.View{Type: "page", Children: []pluginapi.View{{
		Type: "progress", Label: "CPU utilization", Progress: 42, Total: 100, Values: []float64{10, 30, 20, 42},
	}}}
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: view}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Spark Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	trendName := "CPU utilization · " + uiPluginTrend
	if !hasAccessName(tt, trendName) {
		t.Fatalf("sparkline accessible label missing: %q", trendName)
	}
	withTrend := tt.Image()
	state := a.pluginDockState("h1", status.Installation.ID)
	withoutTrend := view
	withoutTrend.Children = append([]pluginapi.View(nil), view.Children...)
	withoutTrend.Children[0].Values = nil
	a.pluginDockApplyResponse(state, pluginapi.UIResponse{Revision: 2, View: withoutTrend})
	tt.Frame()
	if imageDiff(withTrend, tt.Image()) == 0 {
		t.Fatal("progress trend values did not render a sparkline")
	}
}

func TestPluginSparklinePoints(t *testing.T) {
	if pluginSparklinePoints([]float64{1}, 100, 20) != nil || pluginSparklinePoints([]float64{1, 2}, 0, 20) != nil {
		t.Fatal("invalid sparkline inputs produced points")
	}
	points := pluginSparklinePoints([]float64{0, 50, 100}, 100, 20)
	if len(points) != 3 || absFan(points[0].X) > 0.01 || absFan(points[1].X-50) > 0.01 || absFan(points[2].X-100) > 0.01 {
		t.Fatalf("sparkline X positions = %+v", points)
	}
	if absFan(points[0].Y-20) > 0.01 || absFan(points[1].Y-10) > 0.01 || absFan(points[2].Y) > 0.01 {
		t.Fatalf("sparkline Y positions = %+v", points)
	}
	flat := pluginSparklinePoints([]float64{5, 5, 5}, 100, 20)
	for _, point := range flat {
		if absFan(point.Y-10) > 0.01 {
			t.Fatalf("flat sparkline not centered: %+v", flat)
		}
	}
}

func TestPluginDashboardPrimitivesRendering(t *testing.T) {
	status := pluginTestStatus("com.example.dashboard", "Monitor Plugin", "1.0.0", application.PluginStateStopped, true, true,
		[]string{plugin.PermissionLinksOpen}, pluginTestEntry("main", "Monitor", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	view := pluginapi.View{Type: "page", Children: []pluginapi.View{
		{Type: "grid", ID: "signals", Children: []pluginapi.View{
			{Type: "stat", Label: "CPU", Text: "11.0%", Description: "4 cores", Hint: "Load 0.50", Tone: "success",
				Progress: 11, Total: 100, Values: []float64{8, 9, 10, 11}},
			{Type: "stat", Label: "Memory", Text: "22.0%", Description: "1.8 / 8.0 GiB", Tone: "warning",
				Progress: 22, Total: 100, Values: []float64{12, 16, 20, 22}},
			{Type: "stat", Label: "Disk", Text: "33.0%", Description: "/ · 33 / 100 GiB", Tone: "success",
				Progress: 33, Total: 100, Values: []float64{32, 32, 33, 33}},
			{Type: "stat", Label: "Network", Text: "44.0%", Description: "RX 2 KiB/s", Tone: "accent",
				Values: []float64{20, 30, 40, 44}},
		}},
		{Type: "chart", ID: "network-chart", Label: "Network throughput", Description: "Rolling 60 sample window",
			Format: "rate", Series: []pluginapi.Series{
				{Label: "RX", Tone: "accent", Values: []float64{1024, 2048, 4096}},
				{Label: "TX", Tone: "success", Values: []float64{512, 768, 1024}},
			}},
		{Type: "grid", ID: "cores", Children: []pluginapi.View{
			{Type: "progress", Label: "Core 0", Progress: 20, Total: 100, Tone: "success", Description: "20.0%"},
			{Type: "progress", Label: "Core 1", Progress: 80, Total: 100, Tone: "warning", Description: "80.0%"},
		}},
	}}
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, Title: "Monitor", View: view}, nil
		}
	})
	a.filePanelW.Set(380)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 900)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Monitor Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	for _, want := range []string{"CPU", "11.0%", "4 cores", "Memory", "22.0%", "Disk", "33.0%", "Network", "44.0%",
		"Network throughput", "RX", "4.0 KiB/s", "TX", "1.0 KiB/s", "Core 0", "Core 1", "80.0%"} {
		if !tt.HasExactText(want) && !hasAccessName(tt, want) {
			t.Fatalf("dashboard primitive missing %q: %v", want, tt.Texts())
		}
	}
	cpu := textAccessInfo(t, tt, "11.0%")
	memory := textAccessInfo(t, tt, "22.0%")
	disk := textAccessInfo(t, tt, "33.0%")
	network := textAccessInfo(t, tt, "44.0%")
	if absFan(cpu.Bounds.Y-memory.Bounds.Y) > 2 {
		t.Fatalf("first row stat tiles are not aligned: cpu=%+v memory=%+v", cpu.Bounds, memory.Bounds)
	}
	assertColumnsOrdered(t, "CPU tile", cpu.Bounds, "Memory tile", memory.Bounds)
	if disk.Bounds.Y <= cpu.Bounds.Y+10 || absFan(disk.Bounds.X-cpu.Bounds.X) > 2 {
		t.Fatalf("second stat row did not wrap into two columns: cpu=%+v disk=%+v", cpu.Bounds, disk.Bounds)
	}
	if network.Bounds.Y <= memory.Bounds.Y+10 || absFan(network.Bounds.X-memory.Bounds.X) > 2 {
		t.Fatalf("second stat row did not align columns: memory=%+v network=%+v", memory.Bounds, network.Bounds)
	}
	for label, bounds := range map[string]ui.Rect{
		"cpu": cpu.Bounds, "memory": memory.Bounds, "disk": disk.Bounds, "network": network.Bounds,
	} {
		if bounds.X < 900 || bounds.X+bounds.W > 1281 {
			t.Fatalf("stat %s escaped the right dock: %+v", label, bounds)
		}
	}
	plot := accessInfo(t, tt, "Network throughput · "+uiPluginTrend)
	if plot.Bounds.H < 80 || plot.Bounds.X < 900 || plot.Bounds.X+plot.Bounds.W > 1281 {
		t.Fatalf("chart plot bounds = %+v", plot.Bounds)
	}
	coreZero := textAccessInfo(t, tt, "Core 0")
	coreOne := textAccessInfo(t, tt, "Core 1")
	if absFan(coreZero.Bounds.Y-coreOne.Bounds.Y) > 2 {
		t.Fatalf("core grid is not two columns: core0=%+v core1=%+v", coreZero.Bounds, coreOne.Bounds)
	}
	assertColumnsOrdered(t, "Core 0", coreZero.Bounds, "Core 1", coreOne.Bounds)
}

func TestPluginChartRangeAndFormatting(t *testing.T) {
	min, max := pluginChartRange(pluginapi.View{Type: "chart", Format: "percent", Series: []pluginapi.Series{
		{Label: "CPU", Values: []float64{10, 20}},
	}})
	if min != 0 || max != 100 {
		t.Fatalf("percent chart range = %v..%v, want 0..100", min, max)
	}
	min, max = pluginChartRange(pluginapi.View{Type: "chart", Format: "rate", Series: []pluginapi.Series{
		{Label: "RX", Values: []float64{1024, 4096}},
		{Label: "TX", Values: []float64{512, 2048}},
	}})
	if min != 0 || max != 4096 {
		t.Fatalf("shared multi-series range = %v..%v, want 0..4096", min, max)
	}
	if got := pluginFormatMetric(2048, "rate", true); got != "2.0 KiB/s" {
		t.Fatalf("rate formatting = %q", got)
	}
	if got := pluginFormatMetric(75, "percent", false); got != "75%" {
		t.Fatalf("percent axis formatting = %q", got)
	}
	if got := pluginFormatMetric(0.5, "number", true); got != "0.50" {
		t.Fatalf("number formatting = %q", got)
	}
	points := pluginScaledPoints([]float64{0, 50, 100}, 0, 100, 100, 20)
	if len(points) != 3 || absFan(points[0].Y-20) > 0.01 || absFan(points[1].Y-10) > 0.01 || absFan(points[2].Y) > 0.01 {
		t.Fatalf("scaled points = %+v", points)
	}
}

func TestPluginTabsAndActionsSignature(t *testing.T) {
	base := pluginapi.View{Type: "page", Children: []pluginapi.View{
		{Type: "tabs", ID: "kinds", Value: "pods", Tabs: []pluginapi.Tab{
			{Value: "overview", Label: "Overview", ActionID: "view:overview"},
			{Value: "pods", Label: "Pods", Badge: "3", Tone: "warning", ActionID: "view:pods"},
		}},
		{Type: "list", ID: "resources", Items: []pluginapi.Item{{
			ID: "pod-1", Title: "api", Actions: []pluginapi.ItemAction{
				{ID: "view", Label: "View", ActionID: "detail"},
				{ID: "enter", Label: "Enter", ActionID: "pod-enter", Tone: "accent"},
			},
		}}},
	}}
	baseSig := pluginViewStructureSignature(base)
	updated := pluginapi.View{Type: "page", Children: []pluginapi.View{
		{Type: "tabs", ID: "kinds", Value: "pods", Tabs: []pluginapi.Tab{
			{Value: "overview", Label: "Overview", Badge: "9", ActionID: "view:overview"},
			{Value: "pods", Label: "Pods", Badge: "1", Tone: "danger", ActionID: "view:pods"},
		}},
		{Type: "list", ID: "resources", Items: []pluginapi.Item{{
			ID: "pod-1", Title: "renamed", Badge: "Running", Actions: []pluginapi.ItemAction{
				{ID: "view", Label: "Details", ActionID: "detail", Disabled: true},
				{ID: "enter", Label: "Shell", ActionID: "pod-enter", Tone: "success"},
			},
		}}},
	}}
	if pluginViewStructureSignature(updated) != baseSig {
		t.Fatal("badge/tone/title/disabled-only changes rebuilt the view structure")
	}
	updated.Children[0].Value = "overview"
	if pluginViewStructureSignature(updated) == baseSig {
		t.Fatal("active tab change did not change the structure signature")
	}
	updated.Children[0].Value = "pods"
	updated.Children[1].Items[0].Actions = updated.Children[1].Items[0].Actions[:1]
	if pluginListItemShape(updated.Children[1].Items[0]) == pluginListItemShape(base.Children[1].Items[0]) {
		t.Fatal("item action count change did not change the list item shape")
	}
	if !pluginViewHasAction(base, "view:pods") || !pluginViewHasAction(base, "pod-enter") {
		t.Fatal("tabs/item actions are not discoverable by action validation")
	}
	disabled := base
	disabled.Children[1].Items = []pluginapi.Item{{
		ID: "pod-1", Actions: []pluginapi.ItemAction{{ID: "enter", Label: "Enter", ActionID: "pod-enter", Disabled: true}},
	}}
	if pluginViewHasAction(disabled, "pod-enter") {
		t.Fatal("disabled item action was accepted")
	}
}

func TestPluginTabsAndListRowActionsRendering(t *testing.T) {
	status := pluginTestStatus("com.example.k8srow", "K8s Plugin", "1.0.0", application.PluginStateStopped, true, true,
		[]string{plugin.PermissionLinksOpen}, pluginTestEntry("main", "Kubernetes", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	longName := "api-7f9c5d-abcde-" + strings.Repeat("x", 80)
	view := pluginapi.View{Type: "page", Children: []pluginapi.View{
		{Type: "tabs", ID: "kinds", Value: "pods", Tabs: []pluginapi.Tab{
			{Value: "overview", Label: "Overview", ActionID: "view:overview"},
			{Value: "pods", Label: "Pods", Badge: "3", Tone: "warning", ActionID: "view:pods"},
		}},
		{Type: "list", ID: "resources", Items: []pluginapi.Item{{
			ID: "pod-1", Title: longName, Subtitle: "payments · node-2", Badge: "Running", Tone: "success",
			Fields: []pluginapi.ItemField{{Label: "Ready", Value: "2/2"}, {Label: "Restarts", Value: "3"}},
			Actions: []pluginapi.ItemAction{
				{ID: "view", Label: "View", ActionID: "detail"},
				{ID: "enter", Label: "Enter", ActionID: "pod-enter", Tone: "accent"},
				{ID: "logs", Label: "Logs", ActionID: "pod-logs", Tone: "accent"},
			},
		}}},
	}}
	var events []pluginapi.UIEvent
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, Title: "Kubernetes", View: view}, nil
		}
		manager.EventFn = func(_ context.Context, _ string, _ string, _ application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			events = append(events, event)
			return pluginapi.UIResponse{Revision: int64(len(events) + 1), Title: "Kubernetes", View: view}, nil
		}
	})
	a.filePanelW.Set(380)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("K8s Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	for _, want := range []string{"Overview", "Pods", "3", longName, "payments · node-2", "Running", "2/2", "Restarts", "View", "Enter", "Logs"} {
		if !tt.HasExactText(want) && !hasAccessName(tt, want) {
			t.Fatalf("tabs/row action UI missing %q: %v", want, tt.Texts())
		}
	}
	overviewTab := accessInfo(t, tt, "Overview")
	podsTab := accessInfo(t, tt, "Pods")
	assertColumnsOrdered(t, "Overview tab", overviewTab.Bounds, "Pods tab", podsTab.Bounds)
	if overviewTab.Bounds.X < 900 || podsTab.Bounds.Y != overviewTab.Bounds.Y {
		t.Fatalf("tabs are not in the dock row: overview=%+v pods=%+v", overviewTab.Bounds, podsTab.Bounds)
	}
	viewButton := accessInfo(t, tt, "View")
	enterButton := accessInfo(t, tt, "Enter")
	logsButton := accessInfo(t, tt, "Logs")
	assertColumnsOrdered(t, "View", viewButton.Bounds, "Enter", enterButton.Bounds)
	assertColumnsOrdered(t, "Enter", enterButton.Bounds, "Logs", logsButton.Bounds)
	if viewButton.Bounds.Y != enterButton.Bounds.Y || enterButton.Bounds.Y != logsButton.Bounds.Y {
		t.Fatalf("row actions are not aligned: view=%+v enter=%+v logs=%+v", viewButton.Bounds, enterButton.Bounds, logsButton.Bounds)
	}
	if logsButton.Bounds.X+logsButton.Bounds.W > 1281 {
		t.Fatalf("row actions escaped dock: %+v", logsButton.Bounds)
	}
	title := textAccessInfo(t, tt, longName)
	if title.Bounds.X+title.Bounds.W > viewButton.Bounds.X+1 {
		t.Fatalf("long title overlaps row actions: title=%+v view=%+v", title.Bounds, viewButton.Bounds)
	}
	if err := tt.Click("Overview"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(events) == 1 })
	if events[0].Action != "view:overview" {
		t.Fatalf("tab click action = %q", events[0].Action)
	}
	if err := tt.Click("Enter"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(events) == 2 })
	if events[1].Action != "pod-enter" {
		t.Fatalf("row action click action = %q", events[1].Action)
	}
	var payload struct {
		ActionID string `json:"actionId"`
		ItemID   string `json:"itemId"`
	}
	if err := json.Unmarshal(events[1].Value, &payload); err != nil || payload.ItemID != "pod-1" || payload.ActionID != "pod-enter" {
		t.Fatalf("row action payload = %s err=%v", events[1].Value, err)
	}
}

func TestPluginDockSelectOptionsReconcile(t *testing.T) {
	state := &pluginDockState{formControls: map[string]*pluginFormControl{}}
	view := pluginapi.View{Type: "select", ID: "namespace", Value: "a", Options: []pluginapi.Option{{Value: "a", Label: "A"}, {Value: "b", Label: "B"}}}
	ctrl := aPluginDockFormControlForTest(state, "v/0", view)
	ctrl.text.Set("b")
	aPluginDockFormControlForTest(state, "v/0", view)
	if ctrl.text.Peek() != "b" {
		t.Fatalf("valid user select value was overwritten: %q", ctrl.text.Peek())
	}
	view.Value = "c"
	view.Options = []pluginapi.Option{{Value: "c", Label: "C"}, {Value: "d", Label: "D"}}
	aPluginDockFormControlForTest(state, "v/0", view)
	if ctrl.text.Peek() != "c" || len(ctrl.selectOptions) != 2 || ctrl.selectOptions[0].Value != "c" {
		t.Fatalf("select options/value were not reconciled: value=%q options=%+v", ctrl.text.Peek(), ctrl.selectOptions)
	}
}

func aPluginDockFormControlForTest(state *pluginDockState, path string, view pluginapi.View) *pluginFormControl {
	return (&app{}).pluginDockFormControl(state, path, view)
}
