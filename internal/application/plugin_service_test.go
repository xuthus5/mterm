package application

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/domain/plugin"
)

type fakePluginManager struct {
	statuses []PluginStatus
	closed   bool
}

func (f *fakePluginManager) List(context.Context) ([]PluginStatus, error) { return f.statuses, nil }
func (f *fakePluginManager) Inspect(context.Context, string) (PluginPackagePreview, error) {
	return PluginPackagePreview{}, nil
}
func (f *fakePluginManager) Install(context.Context, PluginInstallRequest) (plugin.Installation, error) {
	return plugin.Installation{}, nil
}
func (f *fakePluginManager) Enable(context.Context, string) error          { return nil }
func (f *fakePluginManager) Disable(context.Context, string) error         { return nil }
func (f *fakePluginManager) Restart(context.Context, string) error         { return nil }
func (f *fakePluginManager) Uninstall(context.Context, string, bool) error { return nil }
func (f *fakePluginManager) Open(context.Context, string, string, PluginSession) (pluginapi.UIResponse, error) {
	return pluginapi.UIResponse{}, nil
}
func (f *fakePluginManager) Event(context.Context, string, string, PluginSession, pluginapi.UIEvent) (pluginapi.UIResponse, error) {
	return pluginapi.UIResponse{}, nil
}
func (f *fakePluginManager) ReadFile(context.Context, string, string) ([]byte, error) {
	return nil, nil
}
func (f *fakePluginManager) SetConfig(context.Context, string, json.RawMessage) error { return nil }
func (f *fakePluginManager) Config(context.Context, string) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (f *fakePluginManager) Catalog(context.Context) (PluginCatalog, error) {
	return PluginCatalog{}, nil
}
func (f *fakePluginManager) AddSource(PluginSource) error { return nil }
func (f *fakePluginManager) RemoveSource(string) error    { return nil }
func (f *fakePluginManager) CheckUpdate(context.Context, string) (PluginUpdateStatus, error) {
	return PluginUpdateStatus{}, nil
}
func (f *fakePluginManager) CheckAllUpdates(context.Context) ([]PluginUpdateStatus, error) {
	return nil, nil
}
func (f *fakePluginManager) InstallUpdate(context.Context, string, bool, ...bool) (plugin.Installation, error) {
	return plugin.Installation{}, nil
}
func (f *fakePluginManager) UpdateStatuses() []PluginUpdateStatus { return nil }
func (f *fakePluginManager) SetAutomaticChecks(context.Context, string, bool) error {
	return nil
}
func (f *fakePluginManager) SetAutomaticInstall(context.Context, string, bool) error {
	return nil
}
func (f *fakePluginManager) InstallBundled(context.Context, string) (plugin.Installation, error) {
	return plugin.Installation{}, nil
}
func (f *fakePluginManager) InstallBundledWithConsent(context.Context, string, []string, bool, ...bool) (plugin.Installation, error) {
	return plugin.Installation{}, nil
}
func (f *fakePluginManager) InstallCatalog(context.Context, plugin.CatalogEntry, []string, bool, ...bool) (plugin.Installation, error) {
	return plugin.Installation{}, nil
}
func (f *fakePluginManager) SetPermissions(context.Context, string, []string) error { return nil }
func (f *fakePluginManager) Rollback(context.Context, string) error                 { return nil }
func (f *fakePluginManager) SkipUpdate(context.Context, string, string) error       { return nil }
func (f *fakePluginManager) GlobalUpdateSettings() PluginUpdateSettings {
	return PluginUpdateSettings{AutomaticChecks: true}
}
func (f *fakePluginManager) SetGlobalUpdateSettings(context.Context, PluginUpdateSettings) error {
	return nil
}
func (f *fakePluginManager) PluginCenterSettings() PluginCenterSettings {
	return PluginCenterSettings{}
}
func (f *fakePluginManager) SetPluginCenterSettings(context.Context, PluginCenterSettings) error {
	return nil
}
func (f *fakePluginManager) SubscribeChanges(fn func()) func() { return func() {} }
func (f *fakePluginManager) Restore(context.Context) error     { return nil }
func (f *fakePluginManager) Close() error                      { f.closed = true; return nil }

func TestPluginContributionRegistry(t *testing.T) {
	entry := func(id string, priority int, surface string) plugin.Entry {
		return plugin.Entry{ID: id, Location: plugin.EntrySessionToolbar, Label: id, Surface: surface, Scope: plugin.ScopeApplication, Priority: priority}
	}
	status := func(id, name, state string, enabled, healthy bool, entries ...plugin.Entry) PluginStatus {
		return PluginStatus{
			Installation: plugin.Installation{ID: id, Name: name, Version: "1.0.0", Enabled: enabled, Manifest: plugin.Manifest{Entries: entries}},
			State:        state, Healthy: healthy,
		}
	}
	manager := &fakePluginManager{statuses: []PluginStatus{
		status("z.disabled", "Disabled", PluginStateDisabled, false, true, entry("e", 0, plugin.SurfaceSessionDock)),
		status("b.error", "Error", PluginStateError, true, false, entry("e", 0, plugin.SurfaceSessionDock)),
		status("c.quarantine", "Quarantine", PluginStateQuarantined, true, false, entry("e", 0, plugin.SurfaceSessionDock)),
		status("d.background", "Background", PluginStateRunning, true, true),
		status("e.window", "Window", PluginStateStopped, true, true, entry("e", 0, plugin.SurfaceWindow)),
		status("f.low", "Low", PluginStateStopped, true, true, entry("first", 10, plugin.SurfaceSessionDock), entry("second", 0, plugin.SurfaceMenu)),
		status("a.high", "Alpha", PluginStateStopped, true, true, entry("main", 1, plugin.SurfaceSessionDock)),
	}}
	service := NewPluginService(manager)
	got, err := service.ToolbarContributions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].PluginID != "a.high" || got[1].PluginID != "f.low" || got[1].Entry.ID != "first" {
		t.Fatalf("toolbar contributions = %+v", got)
	}
	for _, contribution := range got {
		if contribution.PluginID == "b.error" || contribution.PluginID == "c.quarantine" || contribution.PluginID == "d.background" || contribution.PluginID == "e.window" || contribution.PluginID == "z.disabled" {
			t.Fatalf("ineligible plugin exposed in toolbar: %+v", contribution)
		}
	}
	// Disabling a previously active plugin revokes its contribution without a
	// process restart; enabling it registers it again through the same catalog.
	manager.statuses[6].Installation.Enabled = false
	manager.statuses[6].Healthy = false
	revoked, err := service.ToolbarContributions(context.Background())
	if err != nil || len(revoked) != 1 || revoked[0].PluginID != "f.low" {
		t.Fatalf("revoked toolbar contributions = %+v, %v", revoked, err)
	}
	manager.statuses[6].Installation.Enabled = true
	manager.statuses[6].Healthy = true
	restored, err := service.ToolbarContributions(context.Background())
	if err != nil || len(restored) != 2 || restored[0].PluginID != "a.high" {
		t.Fatalf("restored toolbar contributions = %+v, %v", restored, err)
	}
	if service.Close() != nil || !manager.closed {
		t.Fatal("service did not delegate Close")
	}
}

func TestPluginServicePermissionsAndUnavailableManager(t *testing.T) {
	service := NewPluginService(&fakePluginManager{})
	catalog := service.Permissions()
	if len(catalog) < 7 {
		t.Fatalf("permission catalog = %+v", catalog)
	}
	seen := map[string]bool{}
	for _, item := range catalog {
		if item.Name == "" || item.Title == "" || item.Description == "" || item.Risk == "" || seen[item.Name] {
			t.Fatalf("invalid permission catalog entry: %+v", item)
		}
		seen[item.Name] = true
	}
	empty := NewPluginService(nil)
	if err := empty.Enable(context.Background(), "x"); !errors.Is(err, ErrPluginManagerUnavailable) {
		t.Fatalf("missing manager error = %v", err)
	}
	if items, err := empty.List(context.Background()); err != nil || items != nil {
		t.Fatalf("empty list = %+v, %v", items, err)
	}
}
