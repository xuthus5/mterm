package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/plugin"
)

func officialPluginStatusForUI(t *testing.T, relativeManifest string) application.PluginStatus {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, relativeManifest))
	if err != nil {
		t.Fatal(err)
	}
	var manifest plugin.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	key := "official-test-key-" + manifest.ID
	return application.PluginStatus{
		Installation: plugin.Installation{
			ID: manifest.ID, Name: manifest.Name, Version: manifest.Version, ActiveVersion: manifest.Version,
			Enabled: false, PinnedPublisherKey: key, PublisherFingerprint: plugin.PublisherFingerprint(key),
			Trust: plugin.TrustOfficial, Permissions: append([]string(nil), manifest.Permissions...),
			Source: "bundled", Bundled: true, Manifest: manifest,
		},
		State: application.PluginStateDisabled, Healthy: false,
	}
}

func accessibleTextStartingWith(t *testing.T, tt *ui.Tester, prefix string) ui.AccessInfo {
	t.Helper()
	var fallback *ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if !strings.HasPrefix(info.Name, prefix) || info.Bounds.W <= 0 {
			continue
		}
		if info.Role == ui.RoleText {
			return info
		}
		if fallback == nil {
			copy := info
			fallback = &copy
		}
	}
	if fallback != nil {
		return *fallback
	}
	t.Fatalf("missing accessible text starting with %q: %+v", prefix, tt.AccessAll())
	return ui.AccessInfo{}
}

func TestOfficialPluginManifestsBindCurrentSession(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path    string
		version string
		want    []string
	}{
		{path: filepath.Join("plugins", "k8s", "manifest.json"), version: "0.3.0", want: []string{plugin.PermissionFilesSelectedRead, plugin.PermissionNetwork, plugin.PermissionSessionContext, plugin.PermissionSessionK8sRead, plugin.PermissionSessionTerminalInsert}},
		{path: filepath.Join("plugins", "system-monitor", "manifest.json"), version: "0.2.0", want: []string{plugin.PermissionSessionContext, plugin.PermissionSessionSystemRead, plugin.PermissionSystemRead}},
	}
	for _, tc := range cases {
		raw, err := os.ReadFile(filepath.Join(root, tc.path))
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := plugin.DecodeManifest(raw)
		if err != nil {
			t.Fatalf("%s: %v", tc.path, err)
		}
		if err := plugin.ValidateManifest(manifest, manifest.Target); err != nil {
			t.Fatalf("%s manifest: %v", tc.path, err)
		}
		if len(manifest.Entries) != 1 || manifest.Entries[0].Scope != plugin.ScopeSession {
			t.Fatalf("%s entries = %+v", tc.path, manifest.Entries)
		}
		if manifest.Version != tc.version || manifest.Runtime.Activation != plugin.ActivationLazy {
			t.Fatalf("%s version/activation = %s/%s", tc.path, manifest.Version, manifest.Runtime.Activation)
		}
		permissions, err := plugin.NormalizePermissions(manifest.Permissions)
		if err != nil || strings.Join(permissions, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("%s permissions = %v, want %v (err %v)", tc.path, permissions, tc.want, err)
		}
	}
}

func TestK8sOfficialBundleAndToolbarEntry(t *testing.T) {
	status := officialPluginStatusForUI(t, filepath.Join("plugins", "k8s", "manifest.json"))
	var opened application.PluginSession
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.EnableFn = func(ctx context.Context, id string) error {
			manager.Statuses[0].Installation.Enabled = true
			manager.Statuses[0].State = application.PluginStateStopped
			manager.Statuses[0].Healthy = true
			return nil
		}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			opened = session
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "kubernetes panel"}}}}, nil
		}
	})
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}, {key: "h2", title: "db-1", status: "connected"}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	a.setPluginEnabled(status.Installation.ID, true)
	waitForApp(t, h, func() bool {
		return a.plugins.busy.Peek() == "" && len(a.plugins.toolbar.Peek()) == 1
	})
	tt.Frame()
	icon := accessInfo(t, tt, status.Installation.Name)
	if icon.Bounds.W != 28 || icon.Bounds.H != 28 {
		t.Fatalf("Kubernetes toolbar icon bounds = %+v", icon.Bounds)
	}
	if err := tt.Click(status.Installation.Name); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	if opened.Key != "h1" || opened.PaneKey != "h1" || opened.HostID != "h1" || opened.HostName != "web-1" || opened.Title != "web-1" || !opened.Remote || !opened.Connected {
		t.Fatalf("current-session Kubernetes plugin did not receive the active SSH context: %+v", opened)
	}
	if a.sessionDockMode["h1"] != "plugin:"+status.Installation.ID {
		t.Fatalf("Kubernetes dock mode = %q", a.sessionDockMode["h1"])
	}
}

func TestSystemMonitorBundleToolbarAndSessionScope(t *testing.T) {
	status := officialPluginStatusForUI(t, filepath.Join("plugins", "system-monitor", "manifest.json"))
	var opened application.PluginSession
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.EnableFn = func(ctx context.Context, id string) error {
			manager.Statuses[0].Installation.Enabled = true
			manager.Statuses[0].State = application.PluginStateStopped
			manager.Statuses[0].Healthy = true
			return nil
		}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			opened = session
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "system panel"}}}}, nil
		}
	})
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", status: "connected"}, {key: "h2", title: "db-1", status: "connected"}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	a.setPluginEnabled(status.Installation.ID, true)
	waitForApp(t, h, func() bool {
		return a.plugins.busy.Peek() == "" && len(a.plugins.toolbar.Peek()) == 1
	})
	tt.Frame()
	if err := tt.Click(status.Installation.Name); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	if opened.Key != "h1" || opened.PaneKey != "h1" || opened.HostID != "h1" || opened.HostName != "web-1" || opened.Title != "web-1" || !opened.Remote || !opened.Connected {
		t.Fatalf("current-session System Monitor plugin did not receive the active SSH context: %+v", opened)
	}
}

func TestPluginDockFormControlsArePruned(t *testing.T) {
	status := pluginTestStatus("com.example.prune", "Prune Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Prune", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "form", Children: []pluginapi.View{
				{Type: "text_input", ID: "name", Label: "Name", Value: "keep"},
				{Type: "switch", ID: "stale", Label: "Stale", Checked: true},
			}}}}}, nil
		}
		manager.EventFn = func(ctx context.Context, id, entryID string, session application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 2, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "form", Children: []pluginapi.View{
				{Type: "text_input", ID: "name", Label: "Name", Value: "plugin-updated"},
			}}}}}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Prune Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	state := a.pluginDockState("h1", status.Installation.ID)
	if pluginFormControlByID(state, "name") == nil || pluginFormControlByID(state, "stale") == nil {
		t.Fatalf("initial form controls = %+v", state.formControls)
	}
	pluginFormControlByID(state, "name").text.Set("user-edited")
	a.pluginDockRefreshAction(state)
	waitForApp(t, h, func() bool { return state.response.Revision == 2 })
	if pluginFormControlByID(state, "stale") != nil {
		t.Fatalf("stale form control was retained: %+v", state.formControls)
	}
	if ctrl := pluginFormControlByID(state, "name"); ctrl == nil || ctrl.text.Peek() != "user-edited" {
		t.Fatalf("retained form control lost user value: %+v", ctrl)
	}
}

func TestPluginDockSuspendsOnWindowHideAndResumes(t *testing.T) {
	status := pluginTestStatus("com.example.suspend", "Suspend Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Suspend", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	var eventCalls atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page", RefreshMs: 20, Children: []pluginapi.View{{Type: "text", Text: "live"}}}}, nil
		}
		manager.EventFn = func(ctx context.Context, id, entryID string, session application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			eventCalls.Add(1)
			return pluginapi.UIResponse{Revision: int64(eventCalls.Load() + 1), View: pluginapi.View{Type: "page", RefreshMs: 20, Children: []pluginapi.View{{Type: "text", Text: "live"}}}}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Suspend Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return eventCalls.Load() >= 1 })
	state := a.pluginDockState("h1", status.Installation.ID)
	a.suspendPluginDocks()
	if !state.paused || a.pluginDockStateVisible(state) {
		t.Fatalf("hidden window did not suspend plugin: paused=%t visible=%t", state.paused, a.pluginDockStateVisible(state))
	}
	pausedAt := eventCalls.Load()
	deadline := time.Now().Add(120 * time.Millisecond)
	for time.Now().Before(deadline) {
		h.main.pump()
		time.Sleep(time.Millisecond)
	}
	if eventCalls.Load() != pausedAt {
		t.Fatalf("plugin refreshed while window hidden: %d -> %d", pausedAt, eventCalls.Load())
	}
	a.resumePluginDocks()
	waitForApp(t, h, func() bool { return eventCalls.Load() > pausedAt && !state.paused })
}

func TestPluginDockPausesInactivePaneAndResumesOnReturn(t *testing.T) {
	status := pluginTestStatus("com.example.pane", "Pane Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Pane", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	var eventCalls atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page", RefreshMs: 20, Children: []pluginapi.View{{Type: "text", Text: "pane"}}}}, nil
		}
		manager.EventFn = func(ctx context.Context, id, entryID string, session application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			eventCalls.Add(1)
			return pluginapi.UIResponse{Revision: int64(eventCalls.Load() + 1), View: pluginapi.View{Type: "page", RefreshMs: 20, Children: []pluginapi.View{{Type: "text", Text: "pane"}}}}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Pane Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	state := a.pluginDockState("h1", status.Installation.ID)
	a.selectTab(1)
	if !state.paused || a.pluginDockStateVisible(state) {
		t.Fatalf("switching away did not pause plugin dock: paused=%t", state.paused)
	}
	before := eventCalls.Load()
	h.main.pump()
	time.Sleep(60 * time.Millisecond)
	h.main.pump()
	if eventCalls.Load() != before {
		t.Fatalf("inactive pane plugin kept refreshing: %d -> %d", before, eventCalls.Load())
	}
	a.selectTab(0)
	waitForApp(t, h, func() bool { return eventCalls.Load() > before && !state.paused })
}

func TestPluginDisableClosesDockAndKillsProcess(t *testing.T) {
	status := pluginTestStatus("com.example.disableui", "Disable Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Disable", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	var disableCalls atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.DisableFn = func(ctx context.Context, id string) error {
			disableCalls.Add(1)
			manager.Statuses[0].Installation.Enabled = false
			manager.Statuses[0].State = application.PluginStateDisabled
			manager.Statuses[0].Healthy = false
			return nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Disable Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	a.setPluginEnabled(status.Installation.ID, false)
	waitForApp(t, h, func() bool {
		return disableCalls.Load() == 1 && a.plugins.busy.Peek() == "" && len(a.plugins.toolbar.Peek()) == 0
	})
	if a.sessionDockMode["h1"] == "plugin:"+status.Installation.ID || a.pluginDockState("h1", status.Installation.ID) != nil {
		t.Fatalf("disable did not close plugin dock: mode=%q state=%+v", a.sessionDockMode["h1"], a.pluginDockState("h1", status.Installation.ID))
	}
}

func TestPluginCrashDoesNotAffectSession(t *testing.T) {
	status := pluginTestStatus("com.example.crashui", "Crash Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Crash", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Crash Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tabsBefore := append([]tabItem(nil), a.tabs.Peek()...)
	manager.Statuses[0].State = application.PluginStateQuarantined
	manager.Statuses[0].Healthy = false
	manager.Statuses[0].LastError = "连续崩溃"
	manager.NotifyChange()
	waitForApp(t, h, func() bool {
		return len(a.plugins.toolbar.Peek()) == 0 && a.sessionDockMode["h1"] != "plugin:"+status.Installation.ID
	})
	tabsAfter := a.tabs.Peek()
	if len(tabsAfter) != len(tabsBefore) || tabsAfter[0].key != "h1" || tabsAfter[1].key != "h2" || a.selected.Peek() != "h1" {
		t.Fatalf("plugin crash disturbed session state: before=%+v after=%+v selected=%q", tabsBefore, tabsAfter, a.selected.Peek())
	}
}

func TestK8sResourceListLayoutNoOverlap(t *testing.T) {
	status := pluginTestStatus("io.github.xuthus5.mterm.plugins.k8s", "Kubernetes", "0.1.0", application.PluginStateStopped, true, true,
		[]string{plugin.PermissionFilesSelectedRead, plugin.PermissionNetwork},
		pluginTestEntry("kubernetes", "Kubernetes", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	longName := "very-long-kubernetes-deployment-name-" + strings.Repeat("x", 120)
	longNamespace := "very-long-namespace-" + strings.Repeat("n", 80)
	longValue := "this-is-a-very-long-resource-annotation-value-" + strings.Repeat("v", 120)
	view := pluginapi.View{Type: "page", Children: []pluginapi.View{
		{Type: "toolbar", Children: []pluginapi.View{{Type: "button", Label: "Nodes", ActionID: "view:nodes"}}},
		{Type: "list", Label: "Resources", Items: []pluginapi.Item{{
			ID: "item-1", Title: longName, Subtitle: longNamespace, Badge: "CrashLoopBackOff", Tone: "danger", ActionID: "detail",
			Fields: []pluginapi.ItemField{{Label: "Image", Value: longValue}, {Label: "Restarts", Value: "12345"}},
		}, {
			ID: "item-2", Title: "long-static-resource-" + strings.Repeat("r", 120), Subtitle: longNamespace, Badge: "Pending", Tone: "warning",
		}}},
		{Type: "table", Label: "Details", Columns: []pluginapi.Column{{Label: "Field", Width: 68}, {Label: "Value", Grow: 1}},
			Rows: [][]string{{"annotation", longValue}, {"message", longValue}}},
	}}
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: view}, nil
		}
	})
	a.filePanelW.Set(270)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Kubernetes"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	itemRect, ok := tt.Find(longName)
	if !ok || itemRect.W <= 0 || itemRect.X+itemRect.W > 1281 {
		t.Fatalf("K8s resource row escaped window: %+v ok=%t", itemRect, ok)
	}
	badgeRect, ok := tt.Find("CrashLoopBackOff")
	if !ok || badgeRect.W <= 0 || badgeRect.X+badgeRect.W > itemRect.X+itemRect.W+1 {
		t.Fatalf("K8s badge escaped its resource row: badge=%+v item=%+v", badgeRect, itemRect)
	}
	staticTitle := textAccessInfo(t, tt, "long-static-resource-"+strings.Repeat("r", 120))
	staticBadge := textAccessInfo(t, tt, "Pending")
	assertColumnsOrdered(t, "K8s resource title", staticTitle.Bounds, "K8s status badge", staticBadge.Bounds)
	if staticTitle.Bounds.X+staticTitle.Bounds.W > 1281 || staticBadge.Bounds.X+staticBadge.Bounds.W > 1281 {
		t.Fatalf("K8s resource row escaped window: title=%+v badge=%+v", staticTitle.Bounds, staticBadge.Bounds)
	}
	fieldHeader := textAccessInfo(t, tt, "Field")
	valueHeader := textAccessInfo(t, tt, "Value")
	fieldCell := textAccessInfo(t, tt, "annotation")
	assertColumnsOrdered(t, "detail field header", fieldHeader.Bounds, "detail value header", valueHeader.Bounds)
	assertColumnsOrdered(t, "detail field cell", fieldCell.Bounds, "detail value cell", textAccessInfo(t, tt, longValue).Bounds)
	if absFan(fieldHeader.Bounds.X-fieldCell.Bounds.X) > 1.5 || absFan(valueHeader.Bounds.X-textAccessInfo(t, tt, longValue).Bounds.X) > 1.5 {
		t.Fatalf("K8s detail header/data columns misaligned: field h=%+v c=%+v value h=%+v c=%+v", fieldHeader.Bounds, fieldCell.Bounds, valueHeader.Bounds, textAccessInfo(t, tt, longValue).Bounds)
	}
}

func TestSystemMonitorUILayoutAndTheme(t *testing.T) {
	status := pluginTestStatus("io.github.xuthus5.mterm.plugins.system-monitor", "System Monitor", "0.1.0", application.PluginStateStopped, true, true,
		[]string{plugin.PermissionSystemRead},
		pluginTestEntry("system-monitor", "System Monitor", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	longMount := "/mnt/very-long-mounted-storage-path-" + strings.Repeat("m", 90)
	longInterface := "enp0s31f6-very-long-network-interface-" + strings.Repeat("e", 70)
	longProcess := "very-long-process-name-for-monitoring-" + strings.Repeat("p", 100)
	view := pluginapi.View{Type: "page", Children: []pluginapi.View{
		{Type: "card", Children: []pluginapi.View{
			{Type: "text", Label: "CPU", Text: "Total: 25.0% · 8 logical cores"},
			{Type: "progress", Label: "CPU utilization", Progress: 25, Total: 100, Values: []float64{10, 25}},
		}},
		{Type: "row", Children: []pluginapi.View{
			{Type: "card", Children: []pluginapi.View{{Type: "text", Label: "Disks", Text: longMount + " · 50.0% used"}}},
			{Type: "card", Children: []pluginapi.View{{Type: "text", Label: "Network", Text: longInterface + " · RX 1.0 KiB/s"}}},
		}},
		{Type: "table", Label: "Processes", Columns: []pluginapi.Column{{Label: "PID", Width: 44}, {Label: "Name", Grow: 1}, {Label: "CPU %", Width: 52, Align: "right"}},
			Rows: [][]string{{"12345", longProcess, "99.9%"}}},
	}}
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: view}, nil
		}
	})
	a.appFontFamily.Set("Test Application Font")
	a.appFontSize.Set(15)
	a.dark.Set(true)
	a.filePanelW.Set(280)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 900)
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
	typ := a.pluginTypography()
	if typ.family != "Test Application Font" || typ.body != 15 || typ.title > typ.body+3 || typ.heading > typ.body+1 {
		t.Fatalf("system monitor typography not aligned to application font: %+v", typ)
	}
	for _, want := range []string{"CPU", "Total: 25.0% · 8 logical cores", "Processes", "PID", "Name", "CPU %", longProcess} {
		if !tt.HasExactText(want) && !hasAccessName(tt, want) {
			t.Fatalf("system monitor UI missing %q: %v", want, tt.Texts())
		}
	}
	mount := textAccessInfo(t, tt, longMount+" · 50.0% used")
	if mount.Bounds.X+mount.Bounds.W > 1281 {
		t.Fatalf("long disk mount escaped window: %+v", mount.Bounds)
	}
	processName := textAccessInfo(t, tt, longProcess)
	cpu := textAccessInfo(t, tt, "99.9%")
	assertColumnsOrdered(t, "process name", processName.Bounds, "process CPU", cpu.Bounds)
}

func TestPluginUpdateNotesSafety(t *testing.T) {
	status := pluginTestStatus("com.example.notes", "Notes Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Notes", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	notes := "## Release notes\n\n[good](https://example.com/good)\n\n[bad](javascript:alert(1))\n\n<script>alert('never')</script>\n\n" + strings.Repeat("L", 20<<10) + "TAIL_SENTINEL"
	update := application.PluginUpdateStatus{
		PluginID: status.Installation.ID, Installed: "1.0.0", Available: "2.0.0", LastCheckedAt: time.Now(),
		Candidate: &plugin.UpdateCandidate{
			PluginID: status.Installation.ID, Version: "2.0.0", Channel: "stable", Target: "linux-amd64",
			Size: 4096, SHA256: strings.Repeat("a", 64), Notes: notes, PublishedAt: time.Now(),
		},
	}
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.Updates = []application.PluginUpdateStatus{update}
	})
	var opened []string
	a.openURL = func(raw string) { opened = append(opened, raw) }
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginUpdatesTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(opened) != 0 {
		t.Fatalf("update notes opened a link without a user click: %v", opened)
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "TAIL_SENTINEL") {
		t.Fatal("oversized update notes were not truncated for rendering")
	}
	if !tt.HasExactText("good") && !hasAccessName(tt, "good") {
		t.Fatalf("safe markdown link label missing: %v", tt.Texts())
	}
	_ = tt.Click("bad")
	if len(opened) != 0 {
		t.Fatalf("javascript update link opened: %v", opened)
	}
	a.openPluginLink("", "javascript:alert(1)")
	if len(opened) != 0 {
		t.Fatalf("javascript link policy bypassed: %v", opened)
	}
	a.openPluginLink("", "https://example.com/good")
	if len(opened) != 1 || opened[0] != "https://example.com/good" {
		t.Fatalf("safe link policy = %v", opened)
	}
}

func TestPluginErrorFormattingStableCodeAndRedaction(t *testing.T) {
	message := pluginErrorText("PLG-UPDATE", errors.New("password=super-secret\ntoken=abc123 "+strings.Repeat("错误", 600)))
	if !strings.HasPrefix(message, "PLG-UPDATE: ") {
		t.Fatalf("stable error code missing: %q", message)
	}
	for _, leaked := range []string{"super-secret", "abc123", "\n"} {
		if strings.Contains(message, leaked) {
			t.Fatalf("formatted error leaked %q: %q", leaked, message)
		}
	}
	if len(message) > maxPluginErrorBytes+64 {
		t.Fatalf("formatted error exceeded bound: %d", len(message))
	}
}

func TestPluginHostNotificationIncludesSource(t *testing.T) {
	status := pluginTestStatus("com.example.notifyui", "Notify Plugin", "1.0.0", application.PluginStateStopped, true, true, nil)
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	var toasts []string
	a.showToast = func(text string) { toasts = append(toasts, text) }
	a.pluginHostNotify(status.Installation.ID, "Task finished", "details", "info")
	if len(toasts) != 1 || !strings.Contains(toasts[0], "Notify Plugin") || !strings.Contains(toasts[0], status.Installation.ID) || !strings.Contains(toasts[0], "Task finished") {
		t.Fatalf("plugin notification source missing: %v", toasts)
	}
}

func TestPluginCenterUnknownTrustCannotInstall(t *testing.T) {
	entry := plugin.CatalogEntry{ID: "com.example.unknown", Name: "Unknown Plugin", Version: "1.0.0", Source: "offline", Targets: []string{"linux-amd64"}}
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.CatalogData = application.PluginCatalog{Entries: []plugin.CatalogEntry{entry}}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Unknown Plugin 1.0.0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if button := accessInfo(t, tt, uiPluginInstall); !button.Disabled {
		t.Fatalf("unknown-trust plugin was installable: %+v", button)
	}
	a.openPluginInstallConsentForCatalog(entry)
	if a.plugins.installDialog.Peek() != nil || a.plugins.err.Peek() == "" {
		t.Fatalf("unknown-trust plugin opened consent or missed error: dialog=%v err=%q", a.plugins.installDialog.Peek(), a.plugins.err.Peek())
	}
}
