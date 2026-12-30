package fakes

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

// PluginManager is a deterministic PluginManagerPort for application and
// presentation integration tests. Callbacks may be replaced per test.
type PluginManager struct {
	mu sync.Mutex

	Statuses    []application.PluginStatus
	CatalogData application.PluginCatalog
	Updates     []application.PluginUpdateStatus
	Global      application.PluginUpdateSettings
	Center      application.PluginCenterSettings
	Configs     map[string]json.RawMessage
	Icons       map[string][]byte
	Closed      bool
	Subscribers map[uint64]func()
	nextSub     uint64

	InspectFn             func(context.Context, string) (application.PluginPackagePreview, error)
	InstallFn             func(context.Context, application.PluginInstallRequest) (plugin.Installation, error)
	EnableFn              func(context.Context, string) error
	DisableFn             func(context.Context, string) error
	RestartFn             func(context.Context, string) error
	UninstallFn           func(context.Context, string, bool) error
	OpenFn                func(context.Context, string, string, application.PluginSession) (pluginapi.UIResponse, error)
	EventFn               func(context.Context, string, string, application.PluginSession, pluginapi.UIEvent) (pluginapi.UIResponse, error)
	SetConfigFn           func(context.Context, string, json.RawMessage) error
	CheckUpdateFn         func(context.Context, string) (application.PluginUpdateStatus, error)
	InstallUpdateFn       func(context.Context, string, bool, bool) (plugin.Installation, error)
	InstallCatalogFn      func(context.Context, plugin.CatalogEntry, []string, bool, bool) (plugin.Installation, error)
	InstallBundledFn      func(context.Context, string, []string, bool, bool) (plugin.Installation, error)
	RollbackFn            func(context.Context, string) error
	SetPermissionsFn      func(context.Context, string, []string) error
	SkipUpdateFn          func(context.Context, string, string) error
	AddSourceFn           func(application.PluginSource) error
	RemoveSourceFn        func(string) error
	SetAutomaticChecksFn  func(context.Context, string, bool) error
	SetAutomaticInstallFn func(context.Context, string, bool) error
	SetGlobalSettingsFn   func(context.Context, application.PluginUpdateSettings) error
	SetCenterSettingsFn   func(context.Context, application.PluginCenterSettings) error

	Calls []string
}

var _ application.PluginManagerPort = (*PluginManager)(nil)

func NewPluginManager() *PluginManager {
	return &PluginManager{
		Global:  application.PluginUpdateSettings{AutomaticChecks: true},
		Configs: map[string]json.RawMessage{}, Icons: map[string][]byte{},
		Subscribers: map[uint64]func(){},
	}
}

func (f *PluginManager) record(call string) {
	f.mu.Lock()
	f.Calls = append(f.Calls, call)
	f.mu.Unlock()
}

func (f *PluginManager) NotifyChange() {
	f.mu.Lock()
	listeners := make([]func(), 0, len(f.Subscribers))
	for _, fn := range f.Subscribers {
		listeners = append(listeners, fn)
	}
	f.mu.Unlock()
	for _, fn := range listeners {
		fn()
	}
}

func (f *PluginManager) List(context.Context) ([]application.PluginStatus, error) {
	f.record("list")
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]application.PluginStatus, len(f.Statuses))
	for i, status := range f.Statuses {
		out[i] = status
		if icon, ok := f.Icons[status.Installation.ID]; ok {
			out[i].Icon = append([]byte(nil), icon...)
		}
	}
	return out, nil
}

func (f *PluginManager) Inspect(ctx context.Context, path string) (application.PluginPackagePreview, error) {
	f.record("inspect:" + path)
	if f.InspectFn != nil {
		return f.InspectFn(ctx, path)
	}
	return application.PluginPackagePreview{}, errors.New("inspect not configured")
}

func (f *PluginManager) Install(ctx context.Context, req application.PluginInstallRequest) (plugin.Installation, error) {
	f.record("install:" + req.Path)
	if f.InstallFn != nil {
		return f.InstallFn(ctx, req)
	}
	return plugin.Installation{}, errors.New("install not configured")
}

func (f *PluginManager) Enable(ctx context.Context, id string) error {
	f.record("enable:" + id)
	if f.EnableFn != nil {
		return f.EnableFn(ctx, id)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Statuses {
		if f.Statuses[i].Installation.ID == id {
			f.Statuses[i].Installation.Enabled = true
			f.Statuses[i].State = application.PluginStateStopped
			f.Statuses[i].Healthy = true
		}
	}
	return nil
}

func (f *PluginManager) Disable(ctx context.Context, id string) error {
	f.record("disable:" + id)
	if f.DisableFn != nil {
		return f.DisableFn(ctx, id)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Statuses {
		if f.Statuses[i].Installation.ID == id {
			f.Statuses[i].Installation.Enabled = false
			f.Statuses[i].State = application.PluginStateDisabled
			f.Statuses[i].Healthy = false
		}
	}
	return nil
}

func (f *PluginManager) Restart(ctx context.Context, id string) error {
	f.record("restart:" + id)
	if f.RestartFn != nil {
		return f.RestartFn(ctx, id)
	}
	return nil
}

func (f *PluginManager) Uninstall(ctx context.Context, id string, removeData bool) error {
	f.record("uninstall:" + id)
	if f.UninstallFn != nil {
		return f.UninstallFn(ctx, id, removeData)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Statuses {
		if f.Statuses[i].Installation.ID == id {
			f.Statuses = append(f.Statuses[:i], f.Statuses[i+1:]...)
			break
		}
	}
	return nil
}

func (f *PluginManager) Open(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
	f.record("open:" + id + ":" + entryID)
	if f.OpenFn != nil {
		return f.OpenFn(ctx, id, entryID, session)
	}
	return pluginapi.UIResponse{Revision: 1, Title: id, View: pluginapi.View{Type: "page", Children: []pluginapi.View{{Type: "text", Text: "ready"}}}}, nil
}

func (f *PluginManager) Event(ctx context.Context, id, entryID string, session application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
	f.record("event:" + id + ":" + event.Kind + ":" + event.Action)
	if f.EventFn != nil {
		return f.EventFn(ctx, id, entryID, session, event)
	}
	return f.Open(ctx, id, entryID, session)
}

func (f *PluginManager) ReadFile(ctx context.Context, id, path string) ([]byte, error) {
	f.mu.Lock()
	icon := f.Icons[id]
	f.mu.Unlock()
	if icon != nil && path != "" {
		return append([]byte(nil), icon...), nil
	}
	return nil, errors.New("file not found")
}

func (f *PluginManager) SetConfig(ctx context.Context, id string, patch json.RawMessage) error {
	f.record("config:" + id)
	if f.SetConfigFn != nil {
		return f.SetConfigFn(ctx, id, patch)
	}
	f.mu.Lock()
	f.Configs[id] = append(json.RawMessage(nil), patch...)
	f.mu.Unlock()
	return nil
}

func (f *PluginManager) Config(ctx context.Context, id string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if raw, ok := f.Configs[id]; ok {
		return append(json.RawMessage(nil), raw...), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *PluginManager) Catalog(context.Context) (application.PluginCatalog, error) {
	f.record("catalog")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.CatalogData, nil
}

func (f *PluginManager) AddSource(source application.PluginSource) error {
	f.record("add-source:" + source.ID)
	if f.AddSourceFn != nil {
		return f.AddSourceFn(source)
	}
	f.mu.Lock()
	f.CatalogData.Sources = append(f.CatalogData.Sources, source)
	f.mu.Unlock()
	return nil
}

func (f *PluginManager) RemoveSource(id string) error {
	f.record("remove-source:" + id)
	if f.RemoveSourceFn != nil {
		return f.RemoveSourceFn(id)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.CatalogData.Sources {
		if f.CatalogData.Sources[i].ID == id {
			f.CatalogData.Sources = append(f.CatalogData.Sources[:i], f.CatalogData.Sources[i+1:]...)
			break
		}
	}
	return nil
}

func (f *PluginManager) CheckUpdate(ctx context.Context, id string) (application.PluginUpdateStatus, error) {
	f.record("check-update:" + id)
	if f.CheckUpdateFn != nil {
		return f.CheckUpdateFn(ctx, id)
	}
	return application.PluginUpdateStatus{PluginID: id}, nil
}

func (f *PluginManager) CheckAllUpdates(ctx context.Context) ([]application.PluginUpdateStatus, error) {
	f.record("check-all-updates")
	f.mu.Lock()
	out := append([]application.PluginUpdateStatus(nil), f.Updates...)
	f.mu.Unlock()
	return out, nil
}

func (f *PluginManager) InstallUpdate(ctx context.Context, id string, allowPermissionChanges bool, forceMismatch ...bool) (plugin.Installation, error) {
	f.record("install-update:" + id)
	if f.InstallUpdateFn != nil {
		return f.InstallUpdateFn(ctx, id, allowPermissionChanges, pluginForceMismatch(forceMismatch))
	}
	return plugin.Installation{}, errors.New("install update not configured")
}

func pluginForceMismatch(forceMismatch []bool) bool {
	return len(forceMismatch) > 0 && forceMismatch[0]
}

func (f *PluginManager) UpdateStatuses() []application.PluginUpdateStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]application.PluginUpdateStatus(nil), f.Updates...)
}

func (f *PluginManager) SetAutomaticChecks(ctx context.Context, id string, enabled bool) error {
	f.record("auto-check:" + id)
	if f.SetAutomaticChecksFn != nil {
		return f.SetAutomaticChecksFn(ctx, id, enabled)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Statuses {
		if f.Statuses[i].Installation.ID == id {
			f.Statuses[i].Installation.AutomaticChecks = enabled
		}
	}
	return nil
}

func (f *PluginManager) SetAutomaticInstall(ctx context.Context, id string, enabled bool) error {
	f.record("auto-install:" + id)
	if f.SetAutomaticInstallFn != nil {
		return f.SetAutomaticInstallFn(ctx, id, enabled)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Statuses {
		if f.Statuses[i].Installation.ID == id {
			f.Statuses[i].Installation.AutomaticInstall = enabled
		}
	}
	return nil
}

func (f *PluginManager) InstallBundled(ctx context.Context, id string) (plugin.Installation, error) {
	return f.InstallBundledWithConsent(ctx, id, nil, true)
}

func (f *PluginManager) InstallBundledWithConsent(ctx context.Context, id string, granted []string, confirmed bool, forceMismatch ...bool) (plugin.Installation, error) {
	f.record("install-bundled:" + id)
	if f.InstallBundledFn != nil {
		return f.InstallBundledFn(ctx, id, granted, confirmed, pluginForceMismatch(forceMismatch))
	}
	return plugin.Installation{}, errors.New("install bundled not configured")
}

func (f *PluginManager) InstallCatalog(ctx context.Context, entry plugin.CatalogEntry, granted []string, confirmed bool, forceMismatch ...bool) (plugin.Installation, error) {
	f.record("install-catalog:" + entry.ID)
	if f.InstallCatalogFn != nil {
		return f.InstallCatalogFn(ctx, entry, granted, confirmed, pluginForceMismatch(forceMismatch))
	}
	return plugin.Installation{}, errors.New("install catalog not configured")
}

func (f *PluginManager) SetPermissions(ctx context.Context, id string, granted []string) error {
	f.record("permissions:" + id)
	if f.SetPermissionsFn != nil {
		return f.SetPermissionsFn(ctx, id, granted)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.Statuses {
		if f.Statuses[i].Installation.ID == id {
			f.Statuses[i].Installation.GrantedPermissions = append([]string(nil), granted...)
		}
	}
	return nil
}

func (f *PluginManager) Rollback(ctx context.Context, id string) error {
	f.record("rollback:" + id)
	if f.RollbackFn != nil {
		return f.RollbackFn(ctx, id)
	}
	return nil
}

func (f *PluginManager) SkipUpdate(ctx context.Context, id, version string) error {
	f.record("skip-update:" + id + ":" + version)
	if f.SkipUpdateFn != nil {
		return f.SkipUpdateFn(ctx, id, version)
	}
	return nil
}

func (f *PluginManager) GlobalUpdateSettings() application.PluginUpdateSettings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Global
}

func (f *PluginManager) SetGlobalUpdateSettings(ctx context.Context, settings application.PluginUpdateSettings) error {
	f.record("global-update-settings")
	if f.SetGlobalSettingsFn != nil {
		return f.SetGlobalSettingsFn(ctx, settings)
	}
	f.mu.Lock()
	f.Global = settings
	f.mu.Unlock()
	return nil
}

func (f *PluginManager) PluginCenterSettings() application.PluginCenterSettings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Center
}

func (f *PluginManager) SetPluginCenterSettings(ctx context.Context, settings application.PluginCenterSettings) error {
	f.record("plugin-center-settings")
	if f.SetCenterSettingsFn != nil {
		return f.SetCenterSettingsFn(ctx, settings)
	}
	f.mu.Lock()
	f.Center = settings
	f.mu.Unlock()
	return nil
}

func (f *PluginManager) SubscribeChanges(fn func()) func() {
	f.mu.Lock()
	f.nextSub++
	id := f.nextSub
	f.Subscribers[id] = fn
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.Subscribers, id)
		f.mu.Unlock()
	}
}

func (f *PluginManager) Restore(context.Context) error { f.record("restore"); return nil }

func (f *PluginManager) Close() error {
	f.record("close")
	f.mu.Lock()
	f.Closed = true
	f.mu.Unlock()
	return nil
}
