package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/plugin"
)

const testPluginSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><rect width="24" height="24" rx="4" fill="currentColor"/></svg>`

func pluginTestEntry(id, label string, surface, scope string) plugin.Entry {
	return plugin.Entry{
		ID: id, Location: plugin.EntrySessionToolbar, Label: label, Icon: "assets/icon.svg",
		Surface: surface, Scope: scope,
	}
}

func pluginTestStatus(id, name, version, state string, enabled, healthy bool, permissions []string, entries ...plugin.Entry) application.PluginStatus {
	return application.PluginStatus{
		Installation: plugin.Installation{
			ID: id, Name: name, Version: version, ActiveVersion: version, Enabled: enabled,
			PublisherFingerprint: plugin.PublisherFingerprint("test-key-" + id),
			PinnedPublisherKey:   "test-key-" + id,
			Trust:                plugin.TrustThirdParty,
			Permissions:          append([]string(nil), permissions...),
			GrantedPermissions:   append([]string(nil), permissions...),
			Source:               "offline", PackageSize: 2048,
			Manifest: plugin.Manifest{
				SchemaVersion: plugin.SchemaVersion, APIVersion: plugin.APIVersion,
				ID: id, Name: name, Version: version, Publisher: "Test Publisher " + id,
				Description: "A deterministic test plugin", Target: "linux-amd64",
				Runtime:     plugin.RuntimeSpec{Binary: "bin/plugin", Activation: plugin.ActivationLazy},
				Permissions: append([]string(nil), permissions...), Entries: append([]plugin.Entry(nil), entries...),
				Update: plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "local-directory", URL: "/tmp/updates", Channel: "stable"},
			},
		},
		State: state, Healthy: healthy, Icon: []byte(testPluginSVG), IconMIME: "image/svg+xml",
	}
}

func newPluginScreenFixture(t *testing.T, configure func(*fakes.PluginManager)) (*app, *appHarness, *fakes.PluginManager) {
	t.Helper()
	a, h := uiAppHarnessFixture(t)
	manager := fakes.NewPluginManager()
	if configure != nil {
		configure(manager)
	}
	a.services.Plugins = application.NewPluginService(manager)
	a.bindPluginServices()
	waitForApp(t, h, func() bool {
		statuses, _ := a.services.Plugins.List(context.Background())
		catalog, _ := a.services.Plugins.Catalog(context.Background())
		return len(a.plugins.statuses.Peek()) == len(statuses) && len(a.plugins.catalog.Peek().Entries) == len(catalog.Entries)
	})
	return a, h, manager
}

func TestPluginCenterTopBarEntryAndAccessibility(t *testing.T) {
	status := pluginTestStatus("com.example.topbar", "Topbar Plugin", "1.0.0", application.PluginStateRunning, true, true, nil,
		pluginTestEntry("main", "Topbar", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	status.Installation.AvailableVersion = "1.1.0"
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	win := &fakeSettingsWindow{}
	created := 0
	a.plugins.newWin = func(onClosed func()) settingsWindowHandle {
		created++
		win.onClosed = onClosed
		return win
	}
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	center := accessInfo(t, tt, uiPluginCenter)
	if center.Bounds.W != 28 || center.Bounds.H != 28 {
		t.Fatalf("plugin center entry bounds = %+v", center.Bounds)
	}
	settings := accessInfo(t, tt, uiT329)
	if center.Bounds.X >= settings.Bounds.X {
		t.Fatalf("plugin center should sit before settings: center=%+v settings=%+v", center.Bounds, settings.Bounds)
	}
	if _, ok := tt.Find(uiPluginBadgeUpdate); !ok {
		t.Fatal("top bar update badge missing")
	}
	if err := tt.Click(uiPluginCenter); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if created != 1 || !win.visible || !a.plugins.open.Peek() {
		t.Fatalf("plugin center window did not open: created=%d visible=%t open=%t", created, win.visible, a.plugins.open.Peek())
	}
}

func TestPluginCenterLayoutAndOfflineMode(t *testing.T) {
	installed := pluginTestStatus("com.example.offlineinstalled", "Installed Offline", "1.0.0", application.PluginStateStopped, true, true, nil)
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{installed}
		manager.CatalogData = application.PluginCatalog{Entries: nil, Sources: nil}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	for _, label := range []string{uiPluginCenter, uiPluginMarketTab, uiPluginInstalledTab, uiPluginUpdatesTab, uiPluginSearchLabel, uiPluginCategoryLabel, uiPluginSourceFilterLabel, uiPluginOfflineImport} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("plugin center missing %q: %v", label, tt.Texts())
		}
	}
	if !tt.HasExactText(uiPluginNoMarketSources) {
		t.Fatalf("offline market explanation missing: %v", tt.Texts())
	}
	if err := tt.Click(uiPluginInstalledTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.plugins.tab.Peek() != 1 {
		t.Fatalf("installed tab = %d", a.plugins.tab.Peek())
	}
	if !tt.HasExactText(installed.Installation.Name) {
		t.Fatalf("offline installed plugin missing: %v", tt.Texts())
	}
}

func hasAccessName(tt *ui.Tester, name string) bool {
	for _, info := range tt.AccessAll() {
		if info.Name == name {
			return true
		}
	}
	return false
}

func clickAccessRole(t *testing.T, tt *ui.Tester, role ui.AccessRole, name string) {
	t.Helper()
	info, ok := tt.AccessByRole(role, name)
	if !ok {
		t.Fatalf("access role %v %q not found", role, name)
	}
	tt.ClickAt(info.Bounds.Center())
	tt.Frame()
}

func TestPluginCenterCardMetadataAndTrustLabels(t *testing.T) {
	target := "linux-amd64"
	entries := []plugin.CatalogEntry{
		{
			ID: "com.example.bundled", Name: "Bundled Official", Version: "1.0.0", Source: "bundled",
			Publisher: "mterm", PublisherKey: "key-bundled", Trust: plugin.TrustOfficial, Bundled: true,
			Targets: []string{target}, Size: 2048, SHA256: strings.Repeat("a", 64),
			Description: "bundled official description", Permissions: []string{plugin.PermissionHostsRead},
		},
		{
			ID: "com.example.officialmarket", Name: "Official Market", Version: "2.0.0", Source: "official",
			Publisher: "mterm", PublisherKey: "key-official", Trust: plugin.TrustOfficialMarket,
			Targets: []string{target}, Size: 4096, SHA256: strings.Repeat("b", 64),
			Description: "official market description",
		},
		{
			ID: "com.example.verified", Name: "Verified Third Party", Version: "3.0.0", Source: "community",
			Publisher: "Verified Studio", PublisherKey: "key-verified", Trust: plugin.TrustThirdPartyVerified,
			Targets: []string{target}, Size: 8192, SHA256: strings.Repeat("c", 64),
			Description: "verified third party description", Permissions: []string{plugin.PermissionSFTPWrite},
		},
		{
			ID: "com.example.selfsigned", Name: "Self Signed", Version: "4.0.0", Source: "community",
			Publisher: "Solo Dev", PublisherKey: "key-solo", Trust: plugin.TrustThirdParty,
			Targets: []string{target}, Size: 1024, SHA256: strings.Repeat("d", 64),
			Description: "self signed description",
		},
		{
			ID: "com.example.unavailable", Name: "Unavailable Plugin", Version: "5.0.0", Source: "community",
			Publisher: "Unavailable Dev", PublisherKey: "key-unavailable", Trust: plugin.TrustThirdParty,
			Targets: []string{"windows-amd64"}, Unavailable: "当前平台不可用",
			Description: "not for this platform",
		},
	}
	statuses := []application.PluginStatus{
		pluginTestStatus("com.example.verified", "Verified Third Party", "3.0.0", application.PluginStateError, false, false,
			[]string{plugin.PermissionSFTPWrite}),
	}
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = statuses
		manager.CatalogData = application.PluginCatalog{
			Entries: entries,
			Sources: []application.PluginSource{{ID: "community", Name: "Community", URL: "https://example.com/index.json"}},
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	for name, trust := range map[string]string{
		"Bundled Official":     plugin.TrustOfficial.Label(),
		"Official Market":      plugin.TrustOfficialMarket.Label(),
		"Verified Third Party": plugin.TrustThirdPartyVerified.Label(),
		"Self Signed":          plugin.TrustThirdParty.Label(),
	} {
		if !hasAccessName(tt, name+" "+entries[0].Version) && !hasAccessName(tt, name) {
			_ = trust
			// Cards are buttons; locate by visible text if the version suffix differs.
			if !tt.HasExactText(name) {
				t.Fatalf("catalog card %q missing: %v", name, tt.Texts())
			}
		}
	}
	if !tt.HasExactText(plugin.TrustOfficial.Label()) || !tt.HasExactText(plugin.TrustOfficialMarket.Label()) ||
		!tt.HasExactText(plugin.TrustThirdPartyVerified.Label()) || !tt.HasExactText(plugin.TrustThirdParty.Label()) {
		t.Fatalf("trust labels missing: %v", tt.Texts())
	}
	if !tt.HasExactText(uiPluginNotInstalledBadge) {
		t.Fatalf("bundled not-installed badge missing: %v", tt.Texts())
	}
	if err := tt.Click("Bundled Official 1.0.0"); err != nil {
		t.Fatalf("select bundled card: %v", err)
	}
	tt.Frame()
	hostsRead, _ := plugin.PermissionInfoByName(plugin.PermissionHostsRead)
	for _, want := range []string{"mterm", "key-bundled", target, "2.0 KiB", hostsRead.Title, uiPluginSignatureVerified} {
		if !tt.HasExactText(want) && !hasAccessName(tt, want) {
			t.Fatalf("market detail missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("Official Market 2.0.0"); err != nil {
		t.Fatalf("select official market card: %v", err)
	}
	tt.Frame()
	if !tt.HasExactText(uiPluginSignatureInstallTime) {
		t.Fatalf("market detail claimed package signature verification before install: %v", tt.Texts())
	}
	// Unavailable card stays visible but cannot be installed.
	if err := tt.Click("Unavailable Plugin 5.0.0"); err != nil {
		t.Fatalf("select unavailable card: %v", err)
	}
	tt.Frame()
	if install := accessInfo(t, tt, uiPluginInstall); !install.Disabled {
		t.Fatalf("unavailable plugin install button was enabled: %+v", install)
	}
	// An errored installed plugin exposes a disabled Enable action.
	if err := tt.Click(uiPluginInstalledTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Verified Third Party 3.0.0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if enable := accessInfo(t, tt, uiPluginEnable); !enable.Disabled {
		t.Fatalf("errored plugin Enable button was enabled: %+v", enable)
	}
}

func TestPluginInstalledDetailActions(t *testing.T) {
	status := pluginTestStatus("com.example.actions", "Action Plugin", "1.0.0", application.PluginStateStopped, true, true,
		[]string{plugin.PermissionStorageSelf}, pluginTestEntry("main", "Actions", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	status.Installation.PreviousVersion = "0.9.0"
	status.Installation.Manifest.Config = &plugin.ConfigSpec{Schema: "config.schema.json"}
	status.ConfigSchema = []byte(`{"type":"object","additionalProperties":false,"properties":{"name":{"type":"string"}}}`)
	status.Logs = []string{"first log line", "second log line"}
	update := application.PluginUpdateStatus{
		PluginID: status.Installation.ID, Installed: "1.0.0", Available: "1.1.0", LastCheckedAt: time.Now(),
		Candidate: &plugin.UpdateCandidate{
			PluginID: status.Installation.ID, Version: "1.1.0", Channel: "stable", Target: "linux-amd64",
			Size: 2048, SHA256: strings.Repeat("a", 64), Notes: "fixes",
		},
	}
	var granted []string
	setPermissionsCalled := false
	uninstallCalled := false
	uninstallRemoveData := true
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.Updates = []application.PluginUpdateStatus{update}
		manager.SetPermissionsFn = func(ctx context.Context, id string, permissions []string) error {
			setPermissionsCalled = true
			granted = append([]string(nil), permissions...)
			return nil
		}
		manager.UninstallFn = func(ctx context.Context, id string, removeData bool) error {
			uninstallCalled = true
			uninstallRemoveData = removeData
			return nil
		}
	})
	_ = manager
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginInstalledTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{uiPluginDisable, uiPluginRestart, uiPluginConfigure, uiPluginLogs, uiPluginCheckUpdate, uiPluginUpdateNow, uiPluginLater, uiPluginSkipVersion, uiPluginRollback, uiPluginUninstall} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("installed detail missing action %q", label)
		}
	}
	// Open logs and verify bounded log content.
	if err := tt.Click(uiPluginLogs); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.plugins.logsDialog.Peek() == nil || !tt.HasExactText("first log line") {
		t.Fatalf("plugin log dialog did not show logs: %v", tt.Texts())
	}
	if err := tt.Click(uiPluginClose); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// Toggle the declared permission off and save.
	storageInfo, _ := plugin.PermissionInfoByName(plugin.PermissionStorageSelf)
	clickAccessRole(t, tt, ui.RoleCheckBox, storageInfo.Title)
	if err := tt.Click(uiPluginSavePermissions); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return setPermissionsCalled && a.plugins.busy.Peek() == "" })
	if len(granted) != 0 {
		t.Fatalf("saved permissions = %v, want none", granted)
	}
	// Uninstall with the preserve-data choice.
	if err := tt.Click(uiPluginUninstall); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.plugins.uninstallDialog.Peek() == nil {
		t.Fatal("uninstall confirmation did not open")
	}
	clickAccessRole(t, tt, ui.RoleCheckBox, uiPluginRemoveData)
	if err := tt.Click(uiPluginConfirmUninstall); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return uninstallCalled })
	if uninstallRemoveData {
		t.Fatal("uninstall did not pass the preserve-data choice")
	}
}

func TestPluginInstalledDetailDisablesInapplicableActions(t *testing.T) {
	status := pluginTestStatus("com.example.disabled", "Disabled Plugin", "1.0.0", application.PluginStateStopped, false, true, nil)
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginInstalledTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if accessInfo(t, tt, uiPluginEnable).Disabled {
		t.Fatal("enable should be available for a healthy stopped plugin")
	}
	for _, label := range []string{uiPluginRestart, uiPluginConfigure, uiPluginUpdateNow, uiPluginRollback} {
		if info := accessInfo(t, tt, label); !info.Disabled {
			t.Fatalf("inapplicable action %q was enabled: %+v", label, info)
		}
	}
	if _, ok := tt.Find(uiPluginLater); ok {
		t.Fatal("Later action shown without an update candidate")
	}
}

func TestPluginConfigSchemaForm(t *testing.T) {
	schema := []byte(`{
      "type":"object","additionalProperties":false,"required":["path","refresh"],
      "properties":{
        "path":{"type":"string","title":"Kubeconfig Path","minLength":1,"maxLength":512,"default":"/tmp/default"},
        "refresh":{"type":"integer","title":"Refresh Seconds","minimum":5,"maximum":120,"default":15},
        "mode":{"type":"string","title":"Mode","enum":["safe","all"],"default":"safe"},
        "enabled":{"type":"boolean","title":"Enabled","default":false}
      }
    }`)
	status := pluginTestStatus("com.example.configui", "Config UI", "1.0.0", application.PluginStateStopped, true, true, nil)
	status.Installation.Manifest.Config = &plugin.ConfigSpec{Schema: "config.schema.json"}
	status.ConfigSchema = schema
	var saved json.RawMessage
	var setCalls int
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.Configs[status.Installation.ID] = json.RawMessage(`{"path":"/etc/kubeconfig","refresh":30,"mode":"all","enabled":true}`)
		manager.SetConfigFn = func(ctx context.Context, id string, patch json.RawMessage) error {
			setCalls++
			saved = append(json.RawMessage(nil), patch...)
			return nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginInstalledTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiPluginConfigure); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return a.plugins.configDialog.Peek() != nil })
	tt.Frame()
	if got := accessInfo(t, tt, "Kubeconfig Path").Value; got != "/etc/kubeconfig" {
		t.Fatalf("config path field = %q", got)
	}
	dialog := a.plugins.configDialog.Peek()
	dialog.values["refresh"].Set("1")
	tt.Frame()
	if err := tt.Click(uiPluginSaveConfig); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if setCalls != 0 || dialog.err.Peek() == "" {
		t.Fatalf("invalid config reached backend: calls=%d err=%q", setCalls, dialog.err.Peek())
	}
	dialog.values["refresh"].Set("45")
	dialog.values["mode"].Set("safe")
	dialog.bools["enabled"].Set(false)
	tt.Frame()
	if err := tt.Click(uiPluginSaveConfig); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return setCalls == 1 && a.plugins.configDialog.Peek() == nil })
	var decoded map[string]any
	if err := json.Unmarshal(saved, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["path"] != "/etc/kubeconfig" || decoded["refresh"].(float64) != 45 || decoded["mode"] != "safe" || decoded["enabled"] != false {
		t.Fatalf("saved config = %s", saved)
	}
}

func TestPluginUpdateCenter(t *testing.T) {
	status := pluginTestStatus("com.example.updateui", "Update UI Plugin", "1.0.0", application.PluginStateRunning, true, true, nil,
		pluginTestEntry("main", "Update UI", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	notes := "## Fixes\n\n- Faster startup\n\n[Notes](https://example.com/notes)"
	update := application.PluginUpdateStatus{
		PluginID: status.Installation.ID, Installed: "1.0.0", Available: "2.0.0", LastCheckedAt: time.Now(),
		Candidate: &plugin.UpdateCandidate{
			PluginID: status.Installation.ID, Version: "2.0.0", Channel: "stable", Target: "linux-amd64",
			Size: 4096, SHA256: strings.Repeat("b", 64), Notes: notes, PublishedAt: time.Now(),
		},
		AddedPermissions: []string{plugin.PermissionHostsRead}, RequiresPermissionConfirmation: true,
	}
	var installAllows []bool
	var globalSettings []application.PluginUpdateSettings
	a, h, manager := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.Updates = []application.PluginUpdateStatus{update}
		manager.InstallUpdateFn = func(ctx context.Context, id string, allow bool, force bool) (plugin.Installation, error) {
			installAllows = append(installAllows, allow)
			if !allow {
				return plugin.Installation{}, &application.PluginUpdateConsentRequired{
					PluginID: id, Version: "2.0.0", AddedPermissions: []string{plugin.PermissionHostsRead},
				}
			}
			manager.Updates[0].Candidate = nil
			manager.Updates[0].Available = ""
			manager.Statuses[0].Installation.ActiveVersion = "2.0.0"
			manager.Statuses[0].Installation.Version = "2.0.0"
			return plugin.Installation{ID: id, ActiveVersion: "2.0.0"}, nil
		}
		manager.SetGlobalSettingsFn = func(ctx context.Context, settings application.PluginUpdateSettings) error {
			globalSettings = append(globalSettings, settings)
			return nil
		}
	})
	_ = manager
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginUpdatesTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"Update UI Plugin", uiPluginSignatureVerified, uiPluginAddedPermissions, uiPluginGlobalAutoChecks, uiPluginGlobalAutoInstall, "Fixes"} {
		if !tt.HasExactText(want) && !hasAccessName(tt, want) {
			t.Fatalf("update center missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click(uiPluginUpdateNow); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(installAllows) == 1 && a.plugins.updateDialog.Peek() != nil })
	tt.Frame()
	if !a.plugins.updateDialog.Peek().addedBg && len(a.plugins.updateDialog.Peek().added) != 1 {
		t.Fatalf("update consent diff = %+v", a.plugins.updateDialog.Peek())
	}
	if err := tt.Click(uiPluginUpdateConsentConfirm); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(installAllows) == 2 && a.plugins.updateDialog.Peek() == nil })
	if !installAllows[1] {
		t.Fatalf("confirmed update allow flags = %v", installAllows)
	}
	if !tt.HasExactText(uiPluginUpdateSucceeded) {
		t.Fatalf("update success notice missing: %v", tt.Texts())
	}
	// Global automatic install toggle persists via the service.
	clickAccessRole(t, tt, ui.RoleSwitch, uiPluginGlobalAutoInstall)
	waitForApp(t, h, func() bool { return len(globalSettings) > 0 })
	if last := globalSettings[len(globalSettings)-1]; !last.AutomaticInstall || !last.AutomaticChecks {
		t.Fatalf("global update settings = %+v", last)
	}
}

func TestPluginUpdateLaterAndSkip(t *testing.T) {
	status := pluginTestStatus("com.example.laterskip", "Later Skip", "1.0.0", application.PluginStateStopped, true, true, nil)
	update := application.PluginUpdateStatus{
		PluginID: status.Installation.ID, Installed: "1.0.0", Available: "1.1.0", LastCheckedAt: time.Now(),
		Candidate: &plugin.UpdateCandidate{PluginID: status.Installation.ID, Version: "1.1.0", Channel: "stable", Target: "linux-amd64", Size: 100, SHA256: strings.Repeat("a", 64), Notes: "later notes"},
	}
	var skipped []string
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.Updates = []application.PluginUpdateStatus{update}
		manager.SkipUpdateFn = func(ctx context.Context, id, version string) error {
			skipped = append(skipped, id+"@"+version)
			return nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginUpdatesTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiPluginLater); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(uiPluginUpdateLaterNotice) || tt.HasExactText("later notes") {
		t.Fatalf("Later did not hide the candidate: %v", tt.Texts())
	}
	a.plugins.laterVersions = map[string]string{}
	a.plugins.revision.Set(a.plugins.revision.Peek() + 1)
	tt.Frame()
	if err := tt.Click(uiPluginSkipVersion); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(skipped) == 1 })
	if skipped[0] != status.Installation.ID+"@1.1.0" {
		t.Fatalf("skip call = %v", skipped)
	}
}

func TestPluginInstallConsentFlow(t *testing.T) {
	entry := plugin.CatalogEntry{
		ID: "com.example.consent", Name: "Consent Plugin", Version: "1.0.0", Source: "community",
		Publisher: "Consent Studio", PublisherKey: "consent-key",
		Trust: plugin.TrustThirdPartyVerified, Targets: []string{"linux-amd64"}, Size: 4096,
		SHA256: strings.Repeat("a", 64), DownloadURL: "https://example.com/consent.mterm-plugin",
		Description: "consent test", Permissions: []string{plugin.PermissionStorageSelf, plugin.PermissionSSHExecute},
	}
	var installedReq application.PluginInstallRequest
	catalogCalls := 0
	offlineInstallCalls := 0
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.CatalogData = application.PluginCatalog{Entries: []plugin.CatalogEntry{entry}}
		manager.InstallCatalogFn = func(ctx context.Context, got plugin.CatalogEntry, granted []string, confirmed bool, force bool) (plugin.Installation, error) {
			catalogCalls++
			installedReq = application.PluginInstallRequest{GrantedPermissions: granted, ConfirmedPermissions: confirmed, Source: got.Source}
			status := pluginTestStatus(got.ID, got.Name, got.Version, application.PluginStateDisabled, false, false, granted)
			manager.Statuses = append(manager.Statuses, status)
			return plugin.Installation{ID: got.ID, Name: got.Name, ActiveVersion: got.Version}, nil
		}
		manager.InspectFn = func(ctx context.Context, path string) (application.PluginPackagePreview, error) {
			manifest := processManifestForUITest("com.example.offlineconsent", "1.0.0")
			return application.PluginPackagePreview{
				Path: path, Manifest: manifest, PackageDigest: strings.Repeat("f", 64), PackageSize: 9000,
				PublisherKey: "offline-key", PublisherFingerprint: "sha256:offline", Trust: plugin.TrustThirdParty,
			}, nil
		}
		manager.InstallFn = func(ctx context.Context, req application.PluginInstallRequest) (plugin.Installation, error) {
			offlineInstallCalls++
			installedReq = req
			return plugin.Installation{ID: "com.example.offlineconsent", Name: "Offline", ActiveVersion: "1.0.0"}, nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Consent Plugin 1.0.0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiPluginInstall); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	dialog := a.plugins.installDialog.Peek()
	if dialog == nil {
		t.Fatal("install consent dialog did not open")
	}
	if !tt.HasExactText(plugin.PublisherFingerprint("consent-key")) || !tt.HasExactText(uiPluginThirdPartyNotice) ||
		!tt.HasExactText(uiPluginSignatureInstallTime) || tt.HasExactText(uiPluginSignatureVerified) {
		t.Fatalf("consent dialog metadata missing: %v", tt.Texts())
	}
	if confirm := accessInfo(t, tt, uiPluginConfirmInstall); !confirm.Disabled {
		t.Fatal("third-party install was confirmable without publisher confirmation")
	}
	if err := tt.Click(uiPluginCancel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if catalogCalls != 0 || a.plugins.installDialog.Peek() != nil {
		t.Fatal("cancel still triggered catalog download/install")
	}
	// Reopen, confirm publisher, select the elevated permission, and install.
	if err := tt.Click(uiPluginInstall); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	clickAccessRole(t, tt, ui.RoleCheckBox, uiPluginConfirmPublisher)
	sshInfo, _ := plugin.PermissionInfoByName(plugin.PermissionSSHExecute)
	clickAccessRole(t, tt, ui.RoleCheckBox, sshInfo.Title)
	if err := tt.Click(uiPluginConfirmInstall); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return catalogCalls == 1 && a.plugins.installDialog.Peek() == nil })
	if len(installedReq.GrantedPermissions) != 2 || !installedReq.ConfirmedPermissions || installedReq.Source != "community" {
		t.Fatalf("install catalog request = %+v", installedReq)
	}

	// Offline import inspects first and never installs when cancelled.
	tt.Frame()
	if err := tt.Click(uiPluginOfflineImport); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.plugins.importDialog.Peek() == nil {
		t.Fatal("offline import dialog did not open")
	}
	a.plugins.importDialog.Peek().path.Set("/tmp/offline.mterm-plugin")
	tt.Frame()
	if err := tt.Click(uiPluginInspectContinue); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return a.plugins.installDialog.Peek() != nil })
	tt.Frame()
	offline := a.plugins.installDialog.Peek()
	if offline.path != "/tmp/offline.mterm-plugin" || offline.trust != plugin.TrustThirdParty {
		t.Fatalf("offline consent = %+v", offline)
	}
	if err := tt.Click(uiPluginCancel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if offlineInstallCalls != 0 {
		t.Fatal("cancelled offline consent still installed the plugin")
	}
	// Re-inspect and confirm: the install request must bind the exact package
	// identity and digest that the user reviewed.
	if err := tt.Click(uiPluginOfflineImport); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.plugins.importDialog.Peek().path.Set("/tmp/offline.mterm-plugin")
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
	waitForApp(t, h, func() bool { return offlineInstallCalls == 1 })
	if installedReq.ExpectedPluginID != "com.example.offlineconsent" || installedReq.ExpectedVersion != "1.0.0" ||
		installedReq.ExpectedSHA256 != strings.Repeat("f", 64) || installedReq.ExpectedSize != 9000 {
		t.Fatalf("offline install did not bind inspected package: %+v", installedReq)
	}
}

func processManifestForUITest(id, version string) plugin.Manifest {
	return plugin.Manifest{
		SchemaVersion: plugin.SchemaVersion, APIVersion: plugin.APIVersion,
		ID: id, Name: "Offline Consent", Version: version, Publisher: "Offline Publisher",
		Description: "offline plugin", Target: "linux-amd64",
		Runtime:     plugin.RuntimeSpec{Binary: "bin/offline", Activation: plugin.ActivationLazy},
		Permissions: []string{plugin.PermissionStorageSelf},
		Update:      plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "local-directory", URL: "/tmp/updates", Channel: "stable"},
	}
}

func TestPluginUpdateFallbackAvailableActions(t *testing.T) {
	status := pluginTestStatus("com.example.fallbackupdate", "Fallback Update", "1.0.0", application.PluginStateStopped, true, true, nil)
	status.Installation.AvailableVersion = "2.0.0"
	update := application.PluginUpdateStatus{PluginID: status.Installation.ID, Installed: "1.0.0", Available: "2.0.0", LastCheckedAt: time.Now()}
	a, _, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.Updates = []application.PluginUpdateStatus{update}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginUpdatesTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{uiPluginUpdateNow, uiPluginLater, uiPluginSkipVersion} {
		if info := accessInfo(t, tt, label); info.Disabled {
			t.Fatalf("fallback update action %q disabled: %+v", label, info)
		}
	}
	if err := tt.Click(uiPluginLater); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(uiPluginUpdateLaterNotice) || len(a.plugins.laterVersions) != 1 {
		t.Fatalf("fallback Later action did not update state: %+v", a.plugins.laterVersions)
	}
	if err := tt.Click(uiPluginInstalledTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if info := accessInfo(t, tt, uiPluginUpdateNow); info.Disabled {
		t.Fatalf("installed fallback update action disabled: %+v", info)
	}
}
