package app

import (
	"context"
	"errors"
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
	if openedSession.HostID != "" || openedSession.HostName != "" {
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
	// Disable the plugin through the manager change notification; the dock
	// falls back to an available built-in tool and the icon disappears.
	manager.Statuses[0].Installation.Enabled = false
	manager.Statuses[0].State = application.PluginStateDisabled
	manager.Statuses[0].Healthy = false
	manager.NotifyChange()
	waitForApp(t, h, func() bool { return a.sessionDockMode["h1"] != "plugin:"+status.Installation.ID })
	if a.sessionDockMode["h1"] != "ai" {
		t.Fatalf("fallback dock mode = %q, want ai", a.sessionDockMode["h1"])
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
