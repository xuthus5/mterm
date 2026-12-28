package app

import (
	"context"
	"encoding/base64"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/plugin"
)

func TestPluginCenterLongTextLayoutAndLimits(t *testing.T) {
	longName := "Long Plugin " + strings.Repeat("N", 120)
	longPublisher := "Publisher " + strings.Repeat("P", 120)
	longDescription := "Description " + strings.Repeat("D", 700)
	entries := []plugin.CatalogEntry{
		{ID: "com.example.long", Name: longName, Version: "1.0.0", Source: "community", Publisher: longPublisher,
			PublisherKey: "long-key", Trust: plugin.TrustThirdParty, Targets: []string{"linux-amd64"}, Size: 123456,
			SHA256: strings.Repeat("a", 64), Category: "ops", Description: longDescription, Permissions: []string{plugin.PermissionHostsRead}},
		{ID: "com.example.short", Name: "Short Plugin", Version: "1.0.0", Source: "official", Publisher: "Short",
			PublisherKey: "short-key", Trust: plugin.TrustOfficialMarket, Targets: []string{"linux-amd64"}, Size: 1,
			SHA256: strings.Repeat("b", 64), Category: "monitor", Description: "short"},
	}
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.CatalogData = application.PluginCatalog{
			Entries: entries,
			Sources: []application.PluginSource{{ID: "community", Name: "Community", URL: "https://example.com/index.json"}, {ID: "official", Name: "Official", URL: "https://example.com/official.json", Official: true}},
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 860, 620)
	tt.Frame()
	defer tt.Close()
	cardBoundsFound := false
	for _, info := range tt.AccessAll() {
		if info.Name == longName+" 1.0.0" || info.Name == longName {
			cardBoundsFound = true
			if info.Bounds.X < 0 || info.Bounds.X+info.Bounds.W > 861 {
				t.Fatalf("long plugin card escaped window: %+v", info.Bounds)
			}
		}
	}
	if !cardBoundsFound {
		t.Fatalf("long-name card missing: %v", tt.Texts())
	}
	// Pure filter helpers cover search, category and source selection.
	a.plugins.category.Set("ops")
	a.plugins.source.Set("community")
	a.plugins.search.Set("long plugin")
	filtered := a.filteredPluginCatalog()
	if len(filtered) != 1 || filtered[0].ID != "com.example.long" {
		t.Fatalf("filtered catalog = %+v", filtered)
	}
	a.plugins.category.Set("")
	a.plugins.source.Set("official")
	a.plugins.search.Set("")
	filtered = a.filteredPluginCatalog()
	if len(filtered) != 1 || filtered[0].ID != "com.example.short" {
		t.Fatalf("source-filtered catalog = %+v", filtered)
	}
	// Long detail text wraps and stays within the plugin center window.
	a.plugins.category.Set("ops")
	a.plugins.source.Set("community")
	a.plugins.search.Set("")
	a.plugins.selected.Set("com.example.long")
	tt.Frame()
	foundDescription := false
	for _, info := range tt.AccessAll() {
		if info.Name == longDescription {
			foundDescription = true
			if info.Bounds.X < 0 || info.Bounds.X+info.Bounds.W > 861 {
				t.Fatalf("long description escaped window: %+v", info.Bounds)
			}
		}
	}
	if !foundDescription {
		t.Fatal("long description missing from market detail")
	}
}

func TestPluginMarketSourceManagement(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	var added []application.PluginSource
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.AddSourceFn = func(source application.PluginSource) error {
			if !strings.HasPrefix(source.URL, "https://") {
				return context.Canceled
			}
			added = append(added, source)
			manager.CatalogData.Sources = append(manager.CatalogData.Sources, source)
			return nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginAddSource); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	dialog := a.plugins.sourceDialog.Peek()
	if dialog == nil {
		t.Fatal("source dialog did not open")
	}
	dialog.name.Set("Community")
	dialog.url.Set("https://example.com/plugins/index.json")
	dialog.key.Set(key)
	tt.Frame()
	fingerprint := plugin.PublisherFingerprint(key)
	if !tt.HasExactText(uiPluginSourceFingerprint+": "+fingerprint) && !hasAccessName(tt, uiPluginSourceFingerprint+": "+fingerprint) {
		t.Fatalf("source fingerprint not shown: %v", tt.Texts())
	}
	if err := tt.Click(uiPluginSaveSource); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(added) == 1 && a.plugins.sourceDialog.Peek() == nil })
	if added[0].Name != "Community" || added[0].PublicKey != key || added[0].URL != "https://example.com/plugins/index.json" || len(added[0].ID) == 0 {
		t.Fatalf("added source = %+v", added[0])
	}
	waitForApp(t, h, func() bool { return len(a.plugins.catalog.Peek().Sources) == 1 })
	tt.Frame()
	if !tt.HasExactText("Community") {
		t.Fatalf("added source not displayed: %v", tt.Texts())
	}
	// Invalid source URL returns a diagnostic inside the dialog.
	if err := tt.Click(uiPluginAddSource); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	dialog = a.plugins.sourceDialog.Peek()
	dialog.name.Set("Insecure")
	dialog.url.Set("http://example.com/index.json")
	dialog.key.Set(key)
	tt.Frame()
	if err := tt.Click(uiPluginSaveSource); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		cur := a.plugins.sourceDialog.Peek()
		return cur != nil && cur.err.Peek() != ""
	})
	tt.Frame()
	if a.plugins.sourceDialog.Peek().err.Peek() == "" || len(added) != 1 {
		t.Fatalf("invalid source accepted: added=%v", added)
	}
	_ = manager
}

func TestPluginCenterOfflineWorkflow(t *testing.T) {
	preview := application.PluginPackagePreview{
		Path: "/tmp/offline-workflow.mterm-plugin",
		Manifest: plugin.Manifest{
			SchemaVersion: plugin.SchemaVersion, APIVersion: plugin.APIVersion,
			ID: "com.example.offlineworkflow", Name: "Offline Workflow", Version: "1.0.0",
			Publisher: "Offline Publisher", Description: "offline test", Target: "linux-amd64",
			Runtime:     plugin.RuntimeSpec{Binary: "bin/plugin", Activation: plugin.ActivationLazy},
			Permissions: []string{plugin.PermissionStorageSelf},
			Update:      plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "local-directory", URL: "/tmp", Channel: "stable"},
		},
		PackageDigest: strings.Repeat("e", 64), PackageSize: 4096,
		PublisherKey: "offline-pub", PublisherFingerprint: plugin.PublisherFingerprint("offline-pub"), Trust: plugin.TrustThirdParty,
	}
	var installReq application.PluginInstallRequest
	installCalls := 0
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.InspectFn = func(ctx context.Context, path string) (application.PluginPackagePreview, error) {
			return preview, nil
		}
		manager.InstallFn = func(ctx context.Context, req application.PluginInstallRequest) (plugin.Installation, error) {
			installCalls++
			installReq = req
			manager.Statuses = append(manager.Statuses, pluginTestStatus(preview.Manifest.ID, preview.Manifest.Name, preview.Manifest.Version,
				application.PluginStateDisabled, false, false, req.GrantedPermissions))
			return plugin.Installation{ID: preview.Manifest.ID, Name: preview.Manifest.Name, ActiveVersion: preview.Manifest.Version}, nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginOfflineImport); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.plugins.importDialog.Peek().path.Set("/tmp/offline-workflow.mterm-plugin")
	tt.Frame()
	if err := tt.Click(uiPluginInspectContinue); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return a.plugins.installDialog.Peek() != nil })
	tt.Frame()
	clickAccessRole(t, tt, ui.RoleCheckBox, uiPluginConfirmPublisher)
	if err := tt.Click(uiPluginConfirmInstall); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return installCalls == 1 && a.plugins.installDialog.Peek() == nil })
	if installReq.Path != preview.Path || installReq.Source != "offline" || installReq.PublisherKey != preview.PublisherKey ||
		!installReq.ConfirmedPublisher || len(installReq.GrantedPermissions) != 1 {
		t.Fatalf("offline install request = %+v", installReq)
	}
	tt.Frame()
	if !tt.HasExactText(uiPluginInstallSuccess) {
		t.Fatalf("offline install success notice missing: %v", tt.Texts())
	}
}

func TestPluginDockRefreshPausesWhenHidden(t *testing.T) {
	status := pluginTestStatus("com.example.refresh", "Refresh Plugin", "1.0.0", application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Refresh", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	var eventCalls atomic.Int32
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.OpenFn = func(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
			return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page", RefreshMs: 25, Children: []pluginapi.View{{Type: "text", Text: "live"}}}}, nil
		}
		manager.EventFn = func(ctx context.Context, id, entryID string, session application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
			count := eventCalls.Add(1)
			return pluginapi.UIResponse{Revision: int64(count + 1), View: pluginapi.View{Type: "page", RefreshMs: 25, Children: []pluginapi.View{{Type: "text", Text: "live"}}}}, nil
		}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Refresh Plugin"); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return eventCalls.Load() >= 1 })
	a.showHistoryDock("h1")
	tt.Frame()
	pausedAt := eventCalls.Load()
	deadline := time.Now().Add(140 * time.Millisecond)
	for time.Now().Before(deadline) {
		h.main.pump()
		time.Sleep(time.Millisecond)
	}
	if got := eventCalls.Load(); got != pausedAt {
		t.Fatalf("plugin refresh continued while dock hidden: %d -> %d", pausedAt, got)
	}
}

func TestPluginCenterTopBarErrorBadge(t *testing.T) {
	status := pluginTestStatus("com.example.badgeerror", "Badge Error", "1.0.0", application.PluginStateError, true, false, nil)
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if _, ok := tt.Find(uiPluginBadgeError); !ok {
		t.Fatalf("error badge missing from plugin center entry: %v", tt.Texts())
	}
}

func TestPluginRolledBackStateIsVisible(t *testing.T) {
	status := pluginTestStatus("com.example.rolledback", "Rolled Back", "1.0.0", application.PluginStateRunning, true, true, nil,
		pluginTestEntry("main", "Rolled Back", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	status.Installation.PreviousVersion = "2.0.0"
	status.Installation.RolledBackVersion = "2.0.0"
	status.RolledBack = true
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	label, color := a.pluginCenterBadge()
	if label != uiPluginBadgeError || color != s.Palette.Danger {
		t.Fatalf("rolled-back top bar badge = %q %v", label, color)
	}
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginInstalledTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(uiPluginStateRolledBack) {
		t.Fatalf("rolled-back state not shown in installed view: %v", tt.Texts())
	}
}
