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
