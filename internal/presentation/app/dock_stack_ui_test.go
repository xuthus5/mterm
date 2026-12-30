package app

import (
	"context"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/plugin"
)

func TestSessionDockOpenStackFallsBackThroughExplicitPanels(t *testing.T) {
	status := pluginTestStatus("com.example.stack", "Stack Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Stack", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, Title: "Stack Plugin", View: pluginapi.View{
				Type: "page", Children: []pluginapi.View{{Type: "text", Text: "stack plugin panel"}},
			}}, nil
		}
	})
	enableAssistantUI(t, a)
	a.services.SFTP = fakes.NewMemorySFTP()
	connectTunnelUIPane(t, a, h, "h1")
	a.openFilesDock("h1")
	if got := a.activeDockMode("h1"); got != dockModeFiles {
		t.Fatalf("active mode after opening files = %q", got)
	}

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiT974); err != nil {
		t.Fatalf("open AI dock: %v", err)
	}
	if got := a.activeDockMode("h1"); got != dockModeAI {
		t.Fatalf("active mode after opening AI = %q", got)
	}
	tt.Frame()
	if err := tt.Click("Stack Plugin"); err != nil {
		t.Fatalf("open stack plugin dock: %v", err)
	}
	pluginMode := dockPluginMode(status.Installation.ID)
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	tt.Frame()
	if got := a.activeDockMode("h1"); got != pluginMode {
		t.Fatalf("active mode after opening plugin = %q", got)
	}
	wantStack := []string{dockModeFiles, dockModeAI, pluginMode}
	if got := append([]string(nil), a.dockStack["h1"]...); !slices.Equal(got, wantStack) {
		t.Fatalf("dock stack = %v, want %v", got, wantStack)
	}

	closeInfo := accessInfo(t, tt, uiT1274)
	if closeInfo.Role != ui.RoleButton || closeInfo.Bounds.X < 700 {
		t.Fatalf("unified dock close button = %+v", closeInfo)
	}
	if err := tt.Click(uiT1274); err != nil {
		t.Fatalf("close plugin dock: %v", err)
	}
	tt.Frame()
	if got := a.activeDockMode("h1"); got != dockModeAI || !a.aiDockOpen["h1"] {
		t.Fatalf("after closing plugin: mode=%q aiOpen=%t", got, a.aiDockOpen["h1"])
	}

	if err := tt.Click(uiT1274); err != nil {
		t.Fatalf("close AI dock: %v", err)
	}
	tt.Frame()
	if got := a.activeDockMode("h1"); got != dockModeFiles || a.aiDockOpen["h1"] {
		t.Fatalf("after closing AI: mode=%q aiOpen=%t", got, a.aiDockOpen["h1"])
	}
	if p := a.filePanels["h1"]; p == nil || !p.open {
		t.Fatal("closing AI should reveal the previously opened file panel")
	}

	if err := tt.Click(uiT1274); err != nil {
		t.Fatalf("close file dock: %v", err)
	}
	tt.Frame()
	if a.sessionDockOpenForKey("h1") || a.activeDockMode("h1") != "" {
		t.Fatalf("closing the last panel left dock open: %q", a.activeDockMode("h1"))
	}
	if a.aiDockOpen["h1"] || a.dockStack["h1"] != nil || a.sessionDockMode["h1"] != "" {
		t.Fatalf("last panel close left state: ai=%t stack=%v mode=%q",
			a.aiDockOpen["h1"], a.dockStack["h1"], a.sessionDockMode["h1"])
	}
}

func TestSessionDockReactivatingPanelMovesToTop(t *testing.T) {
	a := uiAppFixture(t)
	enableAssistantUI(t, a)
	p := a.ensureFilePanel("h1")
	p.open = true
	a.pushDockMode("h1", dockModeFiles)
	a.showAIAssistantDock("h1")
	a.showHistoryDock("h1")
	a.showAIAssistantDock("h1")
	if got := append([]string(nil), a.dockStack["h1"]...); !slices.Equal(got, []string{dockModeFiles, dockModeHistory, dockModeAI}) {
		t.Fatalf("re-activated stack = %v", got)
	}
	if got := a.activeDockMode("h1"); got != dockModeAI {
		t.Fatalf("re-activated mode = %q, want ai", got)
	}

	// Toolbar toggle opens instead of closing when the target is not on top.
	a.openHistory()
	if got := a.activeDockMode("h1"); got != dockModeHistory {
		t.Fatalf("mode after activating history = %q", got)
	}
	// Toggling the active top removes only that panel and reveals the next.
	a.openHistory()
	if got := a.activeDockMode("h1"); got != dockModeAI {
		t.Fatalf("mode after toggling history closed = %q, want ai", got)
	}
	if a.historyDockOpen["h1"] {
		t.Fatal("history flag remained set after closing history")
	}
	a.closeAIDock("h1")
	if got := a.activeDockMode("h1"); got != dockModeFiles {
		t.Fatalf("mode after closing AI = %q, want files", got)
	}
	a.hideFilePanel("h1")
	if a.sessionDockOpenForKey("h1") {
		t.Fatalf("dock remained open after closing files: %v", a.dockStack["h1"])
	}
}

func TestPluginDockDisableWithoutOtherPanelsDoesNotOpenAI(t *testing.T) {
	status := pluginTestStatus("com.example.nofallback", "No Fallback Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "NoFallback", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	enableAssistantUI(t, a)
	contribution, _ := a.pluginToolbarContributionByID(status.Installation.ID)
	a.openPluginDock("h1", contribution)
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1", status.Installation.ID)
		return state != nil && state.hasResponse
	})
	if a.activeDockMode("h1") != dockPluginMode(status.Installation.ID) {
		t.Fatalf("plugin dock did not open: %q", a.activeDockMode("h1"))
	}

	manager.Statuses[0].Installation.Enabled = false
	manager.Statuses[0].State = application.PluginStateDisabled
	manager.Statuses[0].Healthy = false
	manager.NotifyChange()
	waitForApp(t, h, func() bool {
		return len(a.plugins.toolbar.Peek()) == 0 && a.activeDockMode("h1") == ""
	})
	if a.sessionDockOpenForKey("h1") {
		t.Fatalf("plugin removal left dock open: %v", a.dockStack["h1"])
	}
	if a.aiDockOpen["h1"] || a.pluginDockState("h1", status.Installation.ID) != nil {
		t.Fatalf("plugin removal opened AI or kept plugin state: ai=%t state=%+v",
			a.aiDockOpen["h1"], a.pluginDockState("h1", status.Installation.ID))
	}
}

func TestPluginDockRemovalFromLowerStackPreservesCurrentPanel(t *testing.T) {
	cases := []struct {
		name   string
		remove func(a *app, id string)
	}{
		{name: "reconcile", remove: func(a *app, _ string) { a.reconcilePluginDocks() }},
		{name: "force-close", remove: func(a *app, id string) { a.pluginForceCloseDocks(id) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status := pluginTestStatus("com.example.lower", "Lower Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
				pluginTestEntry("main", "Lower", plugin.SurfaceSessionDock, plugin.ScopeApplication))
			a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
				manager.Statuses = []application.PluginStatus{status}
			})
			enableAssistantUI(t, a)
			p := a.ensureFilePanel("h1")
			p.open = true
			a.pushDockMode("h1", dockModeFiles)
			contribution, _ := a.pluginToolbarContributionByID(status.Installation.ID)
			a.openPluginDock("h1", contribution)
			a.showHistoryDock("h1")
			if got := append([]string(nil), a.dockStack["h1"]...); len(got) != 3 {
				t.Fatalf("stack before removal = %v", got)
			}

			if tc.name == "reconcile" {
				a.plugins.toolbar.Set(nil)
			}
			tc.remove(a, status.Installation.ID)
			if got := a.activeDockMode("h1"); got != dockModeHistory {
				t.Fatalf("current mode after removing lower plugin = %q, want history", got)
			}
			if got := append([]string(nil), a.dockStack["h1"]...); !slices.Equal(got, []string{dockModeFiles, dockModeHistory}) {
				t.Fatalf("stack after removing lower plugin = %v", got)
			}
			if a.aiDockOpen["h1"] {
				t.Fatal("removing a lower plugin opened AI")
			}
			a.closeHistoryDock("h1")
			if got := a.activeDockMode("h1"); got != dockModeFiles {
				t.Fatalf("mode after closing history = %q, want files", got)
			}
		})
	}
}

func TestSessionDockUnifiedCloseButtonClosesHistory(t *testing.T) {
	a := uiAppFixture(t)
	enableAssistantUI(t, a)
	a.winW.Set(900)
	a.filePanelW.Set(280)
	a.showHistoryDock("h1")
	a.showAIAssistantDock("h1")
	tt := ui.NewTester(func() { a.view(nil) }, 900, 800)
	tt.Frame()
	defer tt.Close()
	closeInfo := accessInfo(t, tt, uiT1274)
	if closeInfo.Role != ui.RoleButton || closeInfo.Bounds.W < 20 || closeInfo.Bounds.H < 20 {
		t.Fatalf("narrow dock close button = %+v", closeInfo)
	}
	if closeInfo.Bounds.X < 850 || closeInfo.Bounds.X+closeInfo.Bounds.W > 901 {
		t.Fatalf("narrow dock close button not at right edge: %+v", closeInfo.Bounds)
	}
	if err := tt.Click(uiT1274); err != nil {
		t.Fatalf("close AI dock: %v", err)
	}
	tt.Frame()
	if got := a.activeDockMode("h1"); got != dockModeHistory || a.aiDockOpen["h1"] {
		t.Fatalf("closing AI dock did not reveal history: mode=%q aiOpen=%t", got, a.aiDockOpen["h1"])
	}
	if err := tt.Click(uiT1274); err != nil {
		t.Fatalf("close history dock: %v", err)
	}
	tt.Frame()
	if a.sessionDockOpenForKey("h1") || a.historyDockOpen["h1"] {
		t.Fatalf("history dock did not close via unified button: mode=%q open=%t",
			a.activeDockMode("h1"), a.historyDockOpen["h1"])
	}
}

func TestClosingPaneClearsItsDockStackAndPanelState(t *testing.T) {
	status := pluginTestStatus("com.example.cleanup", "Cleanup Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Cleanup", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	enableAssistantUI(t, a)
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1", panes: []string{"h1", "h1#pane.1"}, paneIdx: 0}})
	a.tabIdx.Set(0)
	a.selected.Set("h1")
	a.showHistoryDock("h1")
	a.showHistoryDock("h1#pane.1")
	a.openAIAssistantForPane("h1#pane.1")
	p := a.ensureFilePanel("h1#pane.1")
	p.open = true
	a.pushDockMode("h1#pane.1", dockModeFiles)
	contribution, _ := a.pluginToolbarContributionByID(status.Installation.ID)
	a.openPluginDock("h1#pane.1", contribution)
	waitForApp(t, h, func() bool {
		state := a.pluginDockState("h1#pane.1", status.Installation.ID)
		return state != nil && state.hasResponse
	})

	a.closePane("h1#pane.1")
	if a.dockStack["h1#pane.1"] != nil || a.sessionDockMode["h1#pane.1"] != "" {
		t.Fatalf("closed pane left dock state: stack=%v mode=%q",
			a.dockStack["h1#pane.1"], a.sessionDockMode["h1#pane.1"])
	}
	if a.aiDockOpen["h1#pane.1"] || a.historyDockOpen["h1#pane.1"] || a.tunnelDockOpen["h1#pane.1"] {
		t.Fatal("closed pane left dock open flags set")
	}
	if a.aiDocks["h1#pane.1"] != nil || a.pluginDockState("h1#pane.1", status.Installation.ID) != nil {
		t.Fatal("closed pane left AI or plugin dock state")
	}
	if got := a.activeDockMode("h1"); got != dockModeHistory {
		t.Fatalf("closing sibling pane disturbed other pane dock: %q", got)
	}

	a.closeTabByKey("h1")
	if a.dockStack["h1"] != nil || a.sessionDockMode["h1"] != "" || a.historyDockOpen["h1"] {
		t.Fatal("closing tab left dock stack state")
	}
}
