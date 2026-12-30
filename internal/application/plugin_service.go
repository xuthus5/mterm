package application

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/domain/plugin"
)

// PluginService is the application-facing facade for runtime plugins. It owns
// no process or storage implementation; those are injected through
// PluginManagerPort by the composition root.
type PluginService struct {
	manager PluginManagerPort
}

func NewPluginService(manager PluginManagerPort) *PluginService {
	return &PluginService{manager: manager}
}

func (s *PluginService) List(ctx context.Context) ([]PluginStatus, error) {
	if s == nil || s.manager == nil {
		return nil, nil
	}
	return s.manager.List(ctx)
}

func (s *PluginService) Inspect(ctx context.Context, path string) (PluginPackagePreview, error) {
	if s == nil || s.manager == nil {
		return PluginPackagePreview{}, ErrPluginManagerUnavailable
	}
	return s.manager.Inspect(ctx, path)
}

func (s *PluginService) Install(ctx context.Context, req PluginInstallRequest) (plugin.Installation, error) {
	if s == nil || s.manager == nil {
		return plugin.Installation{}, ErrPluginManagerUnavailable
	}
	return s.manager.Install(ctx, req)
}

func (s *PluginService) Enable(ctx context.Context, id string) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.Enable(ctx, id)
}

func (s *PluginService) Disable(ctx context.Context, id string) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.Disable(ctx, id)
}

func (s *PluginService) Restart(ctx context.Context, id string) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.Restart(ctx, id)
}

func (s *PluginService) Uninstall(ctx context.Context, id string, removeData bool) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.Uninstall(ctx, id, removeData)
}

func (s *PluginService) Open(ctx context.Context, id, entryID string, session PluginSession) (pluginapi.UIResponse, error) {
	if s == nil || s.manager == nil {
		return pluginapi.UIResponse{}, ErrPluginManagerUnavailable
	}
	return s.manager.Open(ctx, id, entryID, session)
}

func (s *PluginService) Event(ctx context.Context, id, entryID string, session PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
	if s == nil || s.manager == nil {
		return pluginapi.UIResponse{}, ErrPluginManagerUnavailable
	}
	return s.manager.Event(ctx, id, entryID, session, event)
}

func (s *PluginService) ReadFile(ctx context.Context, id, path string) ([]byte, error) {
	if s == nil || s.manager == nil {
		return nil, ErrPluginManagerUnavailable
	}
	return s.manager.ReadFile(ctx, id, path)
}

func (s *PluginService) SetConfig(ctx context.Context, id string, patch json.RawMessage) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.SetConfig(ctx, id, patch)
}

func (s *PluginService) Config(ctx context.Context, id string) (json.RawMessage, error) {
	if s == nil || s.manager == nil {
		return nil, ErrPluginManagerUnavailable
	}
	return s.manager.Config(ctx, id)
}

func (s *PluginService) Catalog(ctx context.Context) (PluginCatalog, error) {
	if s == nil || s.manager == nil {
		return PluginCatalog{}, ErrPluginManagerUnavailable
	}
	return s.manager.Catalog(ctx)
}

func (s *PluginService) AddSource(source PluginSource) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.AddSource(source)
}

func (s *PluginService) RemoveSource(id string) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.RemoveSource(id)
}

func (s *PluginService) CheckUpdate(ctx context.Context, id string) (PluginUpdateStatus, error) {
	if s == nil || s.manager == nil {
		return PluginUpdateStatus{}, ErrPluginManagerUnavailable
	}
	return s.manager.CheckUpdate(ctx, id)
}

func (s *PluginService) CheckAllUpdates(ctx context.Context) ([]PluginUpdateStatus, error) {
	if s == nil || s.manager == nil {
		return nil, ErrPluginManagerUnavailable
	}
	return s.manager.CheckAllUpdates(ctx)
}

func (s *PluginService) InstallUpdate(ctx context.Context, id string, allowPermissionChanges bool, forceMismatch ...bool) (plugin.Installation, error) {
	if s == nil || s.manager == nil {
		return plugin.Installation{}, ErrPluginManagerUnavailable
	}
	return s.manager.InstallUpdate(ctx, id, allowPermissionChanges, forceMismatch...)
}

func (s *PluginService) UpdateStatuses() []PluginUpdateStatus {
	if s == nil || s.manager == nil {
		return nil
	}
	return s.manager.UpdateStatuses()
}

func (s *PluginService) SetAutomaticChecks(ctx context.Context, id string, enabled bool) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.SetAutomaticChecks(ctx, id, enabled)
}

func (s *PluginService) SetAutomaticInstall(ctx context.Context, id string, enabled bool) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.SetAutomaticInstall(ctx, id, enabled)
}

func (s *PluginService) InstallBundled(ctx context.Context, id string) (plugin.Installation, error) {
	if s == nil || s.manager == nil {
		return plugin.Installation{}, ErrPluginManagerUnavailable
	}
	return s.manager.InstallBundled(ctx, id)
}

func (s *PluginService) InstallBundledWithConsent(ctx context.Context, id string, granted []string, confirmed bool, forceMismatch ...bool) (plugin.Installation, error) {
	if s == nil || s.manager == nil {
		return plugin.Installation{}, ErrPluginManagerUnavailable
	}
	return s.manager.InstallBundledWithConsent(ctx, id, granted, confirmed, forceMismatch...)
}

func (s *PluginService) InstallCatalog(ctx context.Context, entry plugin.CatalogEntry, granted []string, confirmed bool, forceMismatch ...bool) (plugin.Installation, error) {
	if s == nil || s.manager == nil {
		return plugin.Installation{}, ErrPluginManagerUnavailable
	}
	return s.manager.InstallCatalog(ctx, entry, granted, confirmed, forceMismatch...)
}

func (s *PluginService) SetPermissions(ctx context.Context, id string, granted []string) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.SetPermissions(ctx, id, granted)
}

func (s *PluginService) Rollback(ctx context.Context, id string) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.Rollback(ctx, id)
}

func (s *PluginService) SkipUpdate(ctx context.Context, id, version string) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.SkipUpdate(ctx, id, version)
}

func (s *PluginService) GlobalUpdateSettings() PluginUpdateSettings {
	if s == nil || s.manager == nil {
		return PluginUpdateSettings{AutomaticChecks: true}
	}
	return s.manager.GlobalUpdateSettings()
}

func (s *PluginService) SetGlobalUpdateSettings(ctx context.Context, settings PluginUpdateSettings) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	return s.manager.SetGlobalUpdateSettings(ctx, settings)
}

func (s *PluginService) PluginCenterSettings() PluginCenterSettings {
	if s == nil || s.manager == nil {
		return PluginCenterSettings{}
	}
	return s.manager.PluginCenterSettings()
}

func (s *PluginService) SetPluginCenterSettings(ctx context.Context, settings PluginCenterSettings) error {
	if s == nil || s.manager == nil {
		return ErrPluginManagerUnavailable
	}
	normalized, err := plugin.NormalizeProxyURL(settings.ProxyURL)
	if err != nil {
		return err
	}
	settings.ProxyURL = normalized
	return s.manager.SetPluginCenterSettings(ctx, settings)
}

func (s *PluginService) SubscribeChanges(fn func()) func() {
	if s == nil || s.manager == nil || fn == nil {
		return func() {}
	}
	return s.manager.SubscribeChanges(fn)
}

// Restore starts declared background plugins and validates enabled session
// plugins without blocking the main window.
func (s *PluginService) Restore(ctx context.Context) error {
	if s == nil || s.manager == nil {
		return nil
	}
	return s.manager.Restore(ctx)
}

// BindUI attaches presentation callbacks for plugin notifications, external
// links and clipboard writes. Managers that do not support UI callbacks ignore
// the request.
func (s *PluginService) BindUI(notify func(pluginID, title, body, tone string), openURL func(string) error, writeClipboard func(pluginID, text string) error) {
	if s == nil || s.manager == nil {
		return
	}
	if binder, ok := s.manager.(interface {
		BindUI(func(string, string, string, string), func(string) error, func(string, string) error)
	}); ok {
		binder.BindUI(notify, openURL, writeClipboard)
	}
}

// Permissions returns the host-owned permission catalog. Plugins cannot
// override labels, descriptions or risk levels.
func (s *PluginService) Permissions() []plugin.PermissionInfo {
	return plugin.PermissionCatalog()
}

// ToolbarContributions returns at most one enabled session-toolbar entry per
// plugin, ordered stably by priority, plugin name and ID. Disabled, errored,
// quarantined or unhealthy runtimes are excluded so their dock can be closed.
func (s *PluginService) ToolbarContributions(ctx context.Context) ([]PluginContribution, error) {
	statuses, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PluginContribution, 0)
	for _, status := range statuses {
		item := status.Installation
		if !item.Enabled || status.State == PluginStateError || status.State == PluginStateQuarantined || status.ConfigError != "" || !status.Healthy {
			continue
		}
		if item.Manifest.Runtime.Activation == plugin.ActivationBackground {
			continue
		}
		var entry *plugin.Entry
		for i := range item.Manifest.Entries {
			candidate := item.Manifest.Entries[i]
			if candidate.Location == plugin.EntrySessionToolbar {
				entry = &candidate
				break
			}
		}
		if entry == nil || entry.Surface == plugin.SurfaceWindow {
			continue
		}
		out = append(out, PluginContribution{
			PluginID: item.ID, PluginName: item.Name, Entry: *entry, State: status.State,
			Healthy: status.Healthy, HasUpdate: item.AvailableVersion != "", HasError: status.LastError != "",
			Icon: append([]byte(nil), status.Icon...), IconMIME: status.IconMIME,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Entry.Priority != out[j].Entry.Priority {
			return out[i].Entry.Priority < out[j].Entry.Priority
		}
		if out[i].PluginName != out[j].PluginName {
			return out[i].PluginName < out[j].PluginName
		}
		return out[i].PluginID < out[j].PluginID
	})
	return out, nil
}

// ToolbarRevision provides a cheap change key for UI dynamic caching.
func (s *PluginService) ToolbarRevision(ctx context.Context) (time.Time, int, error) {
	statuses, err := s.List(ctx)
	if err != nil {
		return time.Time{}, 0, err
	}
	var latest time.Time
	enabled := 0
	for _, status := range statuses {
		if status.Installation.Enabled {
			enabled++
		}
		if status.Installation.UpdatedAt.After(latest) {
			latest = status.Installation.UpdatedAt
		}
	}
	return latest, enabled, nil
}

func (s *PluginService) Close() error {
	if s == nil || s.manager == nil {
		return nil
	}
	return s.manager.Close()
}
