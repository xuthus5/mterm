package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

func (a *app) pluginForceCloseDocks(pluginID string) {
	if a == nil || a.plugins == nil {
		return
	}
	mode := dockPluginMode(pluginID)
	keys := map[string]bool{}
	for key, stack := range a.dockStack {
		if slices.Contains(stack, mode) {
			keys[key] = true
		}
	}
	for key, current := range a.sessionDockMode {
		if current == mode {
			keys[key] = true
		}
	}
	a.clearPluginDockStates(pluginID)
	changed := false
	for key := range keys {
		if a.sessionDockMode[key] == mode {
			a.pluginPauseDock(key)
		}
		if a.removeDockMode(key, mode) {
			changed = true
		}
	}
	if changed {
		a.setPluginNotice(uiPluginDockFallbackNotice)
		a.touchFilePanelLayout()
		a.syncPluginDockActivity()
	}
}

func (a *app) setPluginEnabled(id string, enabled bool) {
	if a.plugins.busy.Peek() != "" {
		return
	}
	a.plugins.busy.Set(uiPluginActionRunning)
	a.plugins.err.Set("")
	svc := a.services.Plugins
	go func() {
		var err error
		if enabled {
			err = svc.Enable(context.Background(), id)
		} else {
			err = svc.Disable(context.Background(), id)
		}
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				if enabled {
					a.setPluginError(uiPluginEnableFailed + pluginErrorText("PLG-ENABLE", err))
				} else {
					a.setPluginError(uiPluginDisableFailed + pluginErrorText("PLG-DISABLE", err))
				}
			} else if !enabled {
				a.pluginForceCloseDocks(id)
			}
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) restartPlugin(id string) {
	a.runPluginAsync(uiPluginActionRunning, func() error {
		return a.services.Plugins.Restart(context.Background(), id)
	}, func() {})
}

func (a *app) savePluginPermissions(id string) {
	declared := []string{}
	granted := []string{}
	if status, ok := a.pluginStatusByID(id); ok {
		declared = append(declared, status.Installation.Permissions...)
	}
	set := a.plugins.permissionChecks[id]
	for _, name := range declared {
		if signal := set[name]; signal != nil && signal.Peek() {
			granted = append(granted, name)
		}
	}
	a.plugins.busy.Set(uiPluginActionRunning)
	a.plugins.err.Set("")
	go func() {
		err := a.services.Plugins.SetPermissions(context.Background(), id, granted)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginPermissionSaveFailed + pluginErrorText("PLG-PERMISSION", err))
			} else {
				a.syncPluginPermissionSignals(id, granted)
				a.setPluginNotice(uiPluginPermissionSaved)
			}
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) setPluginAutomaticChecks(id string, enabled bool) {
	a.setPluginAutomation(id, enabled, enabled, true)
}

func (a *app) setPluginAutomaticInstall(id string, enabled bool) {
	a.setPluginAutomation(id, true, enabled, false)
}

func (a *app) setPluginAutomation(id string, checks bool, install bool, checkOnly bool) {
	a.plugins.err.Set("")
	go func() {
		var err error
		if checkOnly {
			err = a.services.Plugins.SetAutomaticChecks(context.Background(), id, checks)
		} else {
			err = a.services.Plugins.SetAutomaticInstall(context.Background(), id, install)
		}
		a.onMain(func() {
			if err != nil {
				a.setPluginError(uiPluginAutoUpdateSaveFailed + pluginErrorText("PLG-AUTOMATION", err))
			}
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) setGlobalPluginUpdateSettings(checks, install bool) {
	a.plugins.err.Set("")
	settings := application.PluginUpdateSettings{AutomaticChecks: checks, AutomaticInstall: install}
	go func() {
		err := a.services.Plugins.SetGlobalUpdateSettings(context.Background(), settings)
		a.onMain(func() {
			if err != nil {
				a.setPluginError(uiPluginAutoUpdateSaveFailed + pluginErrorText("PLG-AUTOMATION", err))
			}
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) savePluginProxy(raw string) {
	if a == nil || a.plugins == nil || a.services == nil || a.services.Plugins == nil || a.plugins.busy.Peek() != "" {
		return
	}
	normalized, err := plugin.NormalizeProxyURL(raw)
	if err != nil {
		a.setPluginError(uiPluginProxyInvalid + err.Error())
		return
	}
	a.plugins.busy.Set(uiPluginProxySaving)
	a.plugins.err.Set("")
	service := a.services.Plugins
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var saved application.PluginCenterSettings
		err := service.SetPluginCenterSettings(ctx, application.PluginCenterSettings{ProxyURL: normalized})
		if err == nil {
			saved = service.PluginCenterSettings()
		}
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginProxySaveFailed + err.Error())
				return
			}
			a.plugins.centerSettings.Set(saved)
			a.plugins.proxyInput.Set(saved.ProxyURL)
			a.plugins.proxyDirty.Set(false)
			if saved.ProxyURL == "" {
				a.setPluginNotice(uiPluginProxyCleared)
			} else {
				a.setPluginNotice(uiPluginProxySaved)
			}
		})
	}()
}

func (a *app) checkPluginUpdate(id string) {
	a.plugins.busy.Set(uiPluginActionRunning)
	a.plugins.err.Set("")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		status, err := a.services.Plugins.CheckUpdate(ctx, id)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginUpdateFailed + pluginErrorText("PLG-UPDATE", err))
			} else if status.Available != "" {
				delete(a.plugins.laterVersions, id)
			}
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) checkAllPluginUpdates() {
	a.plugins.busy.Set(uiPluginActionRunning)
	a.plugins.err.Set("")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		statuses, err := a.services.Plugins.CheckAllUpdates(ctx)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginUpdateFailed + pluginErrorText("PLG-UPDATE", err))
			}
			a.plugins.updates.Set(statuses)
			a.plugins.revision.Set(a.plugins.revision.Peek() + 1)
			a.refreshPluginStatuses()
		})
	}()
}

func pluginMismatchSignal(items []application.PluginInstallMismatch) *ui.Signal[[]application.PluginInstallMismatch] {
	return ui.NewSignalFunc(append([]application.PluginInstallMismatch(nil), items...), slices.Equal)
}

func (a *app) installPluginUpdate(id string, confirmed bool, forceMismatch ...bool) {
	if a.plugins.busy.Peek() != "" {
		return
	}
	force := len(forceMismatch) > 0 && forceMismatch[0]
	a.plugins.busy.Set(uiPluginUpdateBusy)
	a.plugins.err.Set("")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		_, err := a.services.Plugins.InstallUpdate(ctx, id, confirmed, force)
		a.onMain(func() {
			a.plugins.busy.Set("")
			var consent *application.PluginUpdateConsentRequired
			if errors.As(err, &consent) {
				a.openPluginUpdateConsent(id, consent)
				return
			}
			if err != nil {
				if dialog := a.plugins.updateDialog.Peek(); dialog != nil && dialog.pluginID == id {
					dialog.err.Set(pluginErrorText("PLG-UPDATE", err))
				}
				a.setPluginError(uiPluginUpdateFailed + pluginErrorText("PLG-UPDATE", err))
				return
			}
			a.plugins.updateDialog.Set(nil)
			delete(a.plugins.laterVersions, id)
			a.setPluginNotice(uiPluginUpdateSucceeded)
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) openPluginUpdateConsent(id string, consent *application.PluginUpdateConsentRequired) {
	notes := ""
	if update, ok := a.pluginUpdateStatusByID(id); ok && update.Candidate != nil {
		notes = update.Candidate.Notes
	}
	a.plugins.updateDialog.Set(&pluginUpdateConsent{
		pluginID: id, version: consent.Version, added: append([]string(nil), consent.AddedPermissions...),
		addedBg: consent.AddedBackground, notes: notes,
		mismatches: pluginMismatchSignal(consent.Mismatches), forceMismatch: ui.NewSignal(false),
		busy: ui.NewSignal(false), err: ui.NewSignal(""),
	})
}

func (a *app) pluginLaterUpdate(id, version string) {
	if version == "" {
		return
	}
	a.plugins.laterVersions[id] = version
	a.setPluginNotice(uiPluginUpdateLaterNotice)
	a.plugins.revision.Set(a.plugins.revision.Peek() + 1)
}

func (a *app) skipPluginUpdate(id, version string) {
	if a.plugins.busy.Peek() != "" {
		return
	}
	a.plugins.busy.Set(uiPluginActionRunning)
	go func() {
		err := a.services.Plugins.SkipUpdate(context.Background(), id, version)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginActionFailed + pluginErrorText("PLG-ACTION", err))
				return
			}
			delete(a.plugins.laterVersions, id)
			a.setPluginNotice(uiPluginUpdateSkipped)
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) rollbackPlugin(id string) {
	if a.plugins.busy.Peek() != "" {
		return
	}
	a.plugins.busy.Set(uiPluginActionRunning)
	a.plugins.err.Set("")
	go func() {
		err := a.services.Plugins.Rollback(context.Background(), id)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginRollbackFailed + pluginErrorText("PLG-ROLLBACK", err))
			} else {
				a.setPluginNotice(uiPluginRollbackSucceeded)
			}
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) openPluginOwnWindow(status application.PluginStatus) {
	var entry *plugin.Entry
	for i := range status.Installation.Manifest.Entries {
		if status.Installation.Manifest.Entries[i].Surface == plugin.SurfaceWindow {
			entry = &status.Installation.Manifest.Entries[i]
			break
		}
	}
	if entry == nil {
		return
	}
	a.plugins.busy.Set(uiPluginActionRunning)
	go func() {
		_, err := a.services.Plugins.Open(context.Background(), status.Installation.ID, entry.ID, application.PluginSession{Key: "plugin-window"})
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginOpenWindowFailed + pluginErrorText("PLG-WINDOW", err))
				return
			}
			a.setPluginNotice(uiPluginCompanionWindowNotice)
		})
	}()
}

func (a *app) openPluginImportDialog() {
	a.plugins.importDialog.Set(&pluginImportDialog{path: ui.NewSignal(""), err: ui.NewSignal("")})
}

func (a *app) inspectPluginImportPath() {
	dialog := a.plugins.importDialog.Peek()
	if dialog == nil || a.plugins.busy.Peek() != "" {
		return
	}
	path := strings.TrimSpace(dialog.path.Peek())
	if path == "" || !strings.HasSuffix(strings.ToLower(path), ".mterm-plugin") {
		dialog.err.Set(uiPluginInvalidPath)
		return
	}
	a.plugins.busy.Set(uiPluginActionRunning)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		preview, err := a.services.Plugins.Inspect(ctx, path)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				dialog.err.Set(pluginErrorText("PLG-IMPORT", err))
				return
			}
			a.plugins.importDialog.Set(nil)
			a.plugins.installDialog.Set(a.pluginInstallConsentFromPreview(preview))
		})
	}()
}

func (a *app) pluginInstallConsentFromPreview(preview application.PluginPackagePreview) *pluginInstallConsent {
	permissions, checks := pluginPermissionChecks(preview.Manifest.Permissions)
	confirm := preview.Trust.Official()
	return &pluginInstallConsent{
		pluginID: preview.Manifest.ID, name: preview.Manifest.Name, version: preview.Manifest.Version,
		publisher: preview.Manifest.Publisher, fingerprint: preview.PublisherFingerprint,
		publisherKey: preview.PublisherKey, trust: preview.Trust, platform: preview.Manifest.Target,
		size: preview.PackageSize, sha256: preview.PackageDigest, description: preview.Manifest.Description, manifest: preview.Manifest,
		permissions: permissions, checks: checks, confirmPublisher: ui.NewSignal(confirm),
		mismatches: pluginMismatchSignal(preview.Mismatches), forceMismatch: ui.NewSignal(false),
		err: ui.NewSignal(""), path: preview.Path, source: "offline",
	}
}

func (a *app) openPluginInstallConsentForCatalog(entry plugin.CatalogEntry) {
	if _, installed := a.pluginStatusByID(entry.ID); installed {
		a.plugins.tab.Set(1)
		return
	}
	if entry.Unavailable != "" {
		a.setPluginError(entry.Unavailable)
		return
	}
	if !pluginCatalogEntryInstallable(entry) {
		a.setPluginError(uiPluginStatusUnavailable)
		return
	}
	permissions, checks := pluginPermissionChecks(entry.Permissions)
	copy := clonePluginCatalogEntry(entry)
	confirm := entry.Trust.Official() || entry.Bundled
	a.plugins.installDialog.Set(&pluginInstallConsent{
		pluginID: entry.ID, name: entry.Name, version: entry.Version, publisher: entry.Publisher,
		fingerprint: plugin.PublisherFingerprint(entry.PublisherKey), publisherKey: entry.PublisherKey,
		trust: entry.Trust, platform: entryTargetsLabel(entry.Targets), size: entry.Size,
		description: entry.Description, permissions: permissions, checks: checks,
		confirmPublisher: ui.NewSignal(confirm),
		mismatches:       pluginMismatchSignal(nil), forceMismatch: ui.NewSignal(false),
		err: ui.NewSignal(""), bundled: entry.Bundled, catalog: &copy, source: entry.Source,
	})
}

func clonePluginCatalogEntry(entry plugin.CatalogEntry) plugin.CatalogEntry {
	entry.Targets = append([]string(nil), entry.Targets...)
	entry.Permissions = append([]string(nil), entry.Permissions...)
	entry.IconData = append([]byte(nil), entry.IconData...)
	if entry.Manifest != nil {
		copy := *entry.Manifest
		entry.Manifest = &copy
	}
	return entry
}

func pluginPermissionChecks(names []string) ([]plugin.PermissionInfo, map[string]*ui.Signal[bool]) {
	normalized, _ := plugin.NormalizePermissions(names)
	permissions := make([]plugin.PermissionInfo, 0, len(normalized))
	checks := make(map[string]*ui.Signal[bool], len(normalized))
	for _, name := range normalized {
		info, ok := plugin.PermissionInfoByName(name)
		if !ok {
			info = plugin.PermissionInfo{Name: name, Title: name}
		}
		permissions = append(permissions, info)
		checks[name] = ui.NewSignal(info.Risk == plugin.PermissionRiskLow)
	}
	return permissions, checks
}

func (a *app) confirmPluginInstall() {
	dialog := a.plugins.installDialog.Peek()
	if dialog == nil || a.plugins.busy.Peek() != "" {
		return
	}
	if !dialog.trust.Official() && !dialog.bundled && !dialog.confirmPublisher.Peek() {
		dialog.err.Set(uiPluginConfirmPublisher)
		return
	}
	if len(dialog.mismatches.Peek()) > 0 && !dialog.forceMismatch.Peek() {
		dialog.err.Set(uiPluginMismatchForceRequired)
		return
	}
	force := dialog.forceMismatch.Peek()
	granted := make([]string, 0, len(dialog.permissions))
	for _, info := range dialog.permissions {
		if signal := dialog.checks[info.Name]; signal != nil && signal.Peek() {
			granted = append(granted, info.Name)
		}
	}
	a.plugins.busy.Set(uiPluginInstallBusy)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var err error
		var installed plugin.Installation
		switch {
		case dialog.bundled:
			installed, err = a.services.Plugins.InstallBundledWithConsent(ctx, dialog.pluginID, granted, true, force)
		case dialog.catalog != nil:
			installed, err = a.services.Plugins.InstallCatalog(ctx, *dialog.catalog, granted, true, force)
		default:
			installed, err = a.services.Plugins.Install(ctx, application.PluginInstallRequest{
				Path: dialog.path, PublisherKey: dialog.publisherKey, ExpectedPluginID: dialog.pluginID,
				ExpectedVersion: dialog.version, ExpectedSHA256: dialog.sha256, ExpectedSize: dialog.size,
				Trust: dialog.trust, Source: dialog.source,
				GrantedPermissions: granted, ConfirmedPublisher: true, ConfirmedPermissions: true,
				ForceMismatch: force,
			})
		}
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				var mismatch *application.PluginInstallMismatchRequired
				if errors.As(err, &mismatch) && len(mismatch.Mismatches) > 0 {
					dialog.mismatches.Set(append([]application.PluginInstallMismatch(nil), mismatch.Mismatches...))
					dialog.forceMismatch.Set(false)
					dialog.err.Set(uiPluginMismatchForceRequired)
					return
				}
				if mismatch != nil {
					dialog.mismatches.Set(append([]application.PluginInstallMismatch(nil), mismatch.Mismatches...))
					dialog.forceMismatch.Set(false)
					dialog.err.Set(uiPluginMismatchForceRequired)
					return
				}
				dialog.err.Set(uiPluginInstallFailed + pluginErrorText("PLG-INSTALL", err))
				return
			}
			a.plugins.installDialog.Set(nil)
			a.plugins.selected.Set(installed.ID)
			a.setPluginNotice(uiPluginInstallSuccess)
			a.refreshPlugins()
		})
	}()
}

func (a *app) openPluginUninstallDialog(status application.PluginStatus) {
	a.plugins.uninstallDialog.Set(&pluginUninstallDialog{
		pluginID: status.Installation.ID, name: status.Installation.Name,
		removeData: ui.NewSignal(true), err: ui.NewSignal(""),
	})
}

func (a *app) confirmPluginUninstall() {
	dialog := a.plugins.uninstallDialog.Peek()
	if dialog == nil || a.plugins.busy.Peek() != "" {
		return
	}
	removeData := dialog.removeData.Peek()
	a.plugins.busy.Set(uiPluginActionRunning)
	go func() {
		err := a.services.Plugins.Uninstall(context.Background(), dialog.pluginID, removeData)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				dialog.err.Set(uiPluginUninstallFailed + pluginErrorText("PLG-UNINSTALL", err))
				return
			}
			a.plugins.uninstallDialog.Set(nil)
			a.pluginForceCloseDocks(dialog.pluginID)
			a.resetPluginSelectionSignals(dialog.pluginID)
			a.setPluginNotice(uiPluginUninstallSucceeded)
			a.refreshPlugins()
		})
	}()
}

func (a *app) resetPluginSelectionSignals(id string) {
	delete(a.plugins.permissionChecks, id)
	delete(a.plugins.autoChecks, id)
	delete(a.plugins.autoInstall, id)
	delete(a.plugins.laterVersions, id)
	if a.plugins.selected.Peek() == id {
		a.plugins.selected.Set("")
	}
}

func (a *app) openPluginLogs(status application.PluginStatus) {
	logs := append([]string(nil), status.Logs...)
	a.plugins.logsDialog.Set(&pluginLogsDialog{
		pluginID: status.Installation.ID, name: status.Installation.Name,
		logs: ui.NewSignalFunc(logs, slices.Equal),
	})
}

func (a *app) openPluginConfig(status application.PluginStatus) {
	if status.Installation.Manifest.Config == nil {
		a.setPluginError(uiPluginNoConfig)
		return
	}
	schemaRaw := append([]byte(nil), status.ConfigSchema...)
	a.plugins.busy.Set(uiPluginActionRunning)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if len(schemaRaw) == 0 {
			raw, err := a.services.Plugins.ReadFile(ctx, status.Installation.ID, status.Installation.Manifest.Config.Schema)
			if err != nil {
				a.onMain(func() {
					a.plugins.busy.Set("")
					a.setPluginError(uiPluginConfigLoadFailed + pluginErrorText("PLG-CONFIG", err))
				})
				return
			}
			schemaRaw = raw
		}
		fields, err := plugin.ConfigFields(schemaRaw)
		if err != nil {
			a.onMain(func() {
				a.plugins.busy.Set("")
				a.setPluginError(uiPluginConfigLoadFailed + pluginErrorText("PLG-CONFIG", err))
			})
			return
		}
		configRaw, err := a.services.Plugins.Config(ctx, status.Installation.ID)
		if err != nil {
			a.onMain(func() {
				a.plugins.busy.Set("")
				a.setPluginError(uiPluginConfigLoadFailed + pluginErrorText("PLG-CONFIG", err))
			})
			return
		}
		dialog, err := newPluginConfigDialog(status.Installation.ID, schemaRaw, fields, configRaw)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginConfigLoadFailed + pluginErrorText("PLG-CONFIG", err))
				return
			}
			a.plugins.configDialog.Set(dialog)
		})
	}()
}

func newPluginConfigDialog(pluginID string, schemaRaw []byte, fields []plugin.ConfigField, configRaw json.RawMessage) (*pluginConfigDialog, error) {
	var values map[string]json.RawMessage
	if len(configRaw) > 0 {
		if err := json.Unmarshal(configRaw, &values); err != nil {
			return nil, err
		}
	}
	dialog := &pluginConfigDialog{
		pluginID: pluginID, schemaRaw: append([]byte(nil), schemaRaw...), fields: fields,
		values: map[string]*ui.Signal[string]{}, bools: map[string]*ui.Signal[bool]{}, err: ui.NewSignal(""),
	}
	for _, field := range fields {
		raw, ok := values[field.Name]
		if !ok || len(raw) == 0 {
			raw = field.Default
		}
		switch field.Type {
		case "boolean":
			value := false
			_ = json.Unmarshal(raw, &value)
			dialog.bools[field.Name] = ui.NewSignal(value)
		case "string":
			value := ""
			_ = json.Unmarshal(raw, &value)
			dialog.values[field.Name] = ui.NewSignal(value)
		default:
			value := ""
			if len(raw) > 0 {
				var number json.Number
				if json.Unmarshal(raw, &number) == nil {
					value = number.String()
				}
			}
			dialog.values[field.Name] = ui.NewSignal(value)
		}
	}
	return dialog, nil
}

func (a *app) savePluginConfig() {
	dialog := a.plugins.configDialog.Peek()
	if dialog == nil || a.plugins.busy.Peek() != "" {
		return
	}
	raw, err := dialog.buildJSON()
	if err != nil {
		dialog.err.Set(pluginErrorText("PLG-CONFIG", err))
		return
	}
	if err := plugin.ValidateConfig(dialog.schemaRaw, raw); err != nil {
		dialog.err.Set(uiPluginConfigInvalid + pluginErrorText("PLG-CONFIG", err))
		return
	}
	a.plugins.busy.Set(uiPluginConfigBusy)
	go func() {
		err := a.services.Plugins.SetConfig(context.Background(), dialog.pluginID, raw)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				dialog.err.Set(uiPluginConfigInvalid + pluginErrorText("PLG-CONFIG", err))
				return
			}
			a.plugins.configDialog.Set(nil)
			a.setPluginNotice(uiPluginConfigSaved)
			a.refreshPluginStatuses()
		})
	}()
}

func (d *pluginConfigDialog) buildJSON() (json.RawMessage, error) {
	values := make(map[string]any, len(d.fields))
	for _, field := range d.fields {
		switch field.Type {
		case "boolean":
			values[field.Name] = d.bools[field.Name].Peek()
		case "string":
			value := d.values[field.Name].Peek()
			if value == "" && !field.Required {
				continue
			}
			values[field.Name] = value
		case "integer":
			text := strings.TrimSpace(d.values[field.Name].Peek())
			if text == "" {
				continue
			}
			value, err := strconv.ParseInt(text, 10, 64)
			if err != nil {
				return nil, errors.New(uiPluginNumberInvalid)
			}
			values[field.Name] = value
		case "number":
			text := strings.TrimSpace(d.values[field.Name].Peek())
			if text == "" {
				continue
			}
			value, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return nil, errors.New(uiPluginNumberInvalid)
			}
			values[field.Name] = value
		}
	}
	return json.Marshal(values)
}

func (a *app) resetPluginConfigDefaults() {
	dialog := a.plugins.configDialog.Peek()
	if dialog == nil {
		return
	}
	raw, err := plugin.ConfigDefaults(dialog.schemaRaw)
	if err != nil {
		dialog.err.Set(pluginErrorText("PLG-CONFIG", err))
		return
	}
	var values map[string]json.RawMessage
	_ = json.Unmarshal(raw, &values)
	for _, field := range dialog.fields {
		value := values[field.Name]
		if len(value) == 0 {
			value = field.Default
		}
		switch field.Type {
		case "boolean":
			var b bool
			_ = json.Unmarshal(value, &b)
			dialog.bools[field.Name].Set(b)
		case "string":
			var text string
			_ = json.Unmarshal(value, &text)
			dialog.values[field.Name].Set(text)
		default:
			text := ""
			if len(value) > 0 {
				var number json.Number
				if json.Unmarshal(value, &number) == nil {
					text = number.String()
				}
			}
			dialog.values[field.Name].Set(text)
		}
	}
	dialog.err.Set("")
}

func (a *app) openPluginSourceDialog() {
	a.plugins.sourceDialog.Set(&pluginSourceDialog{
		name: ui.NewSignal(""), url: ui.NewSignal(""), key: ui.NewSignal(""), err: ui.NewSignal(""),
	})
}

func (a *app) savePluginSource() {
	dialog := a.plugins.sourceDialog.Peek()
	if dialog == nil || a.plugins.busy.Peek() != "" {
		return
	}
	source := application.PluginSource{
		ID: sourceIDFromName(dialog.name.Peek()), Name: strings.TrimSpace(dialog.name.Peek()),
		URL: strings.TrimSpace(dialog.url.Peek()), PublicKey: strings.TrimSpace(dialog.key.Peek()), Enabled: true,
	}
	// A user may enter an explicit ID before '@' in the name field.
	if rawName := strings.TrimSpace(dialog.name.Peek()); strings.Contains(rawName, "@") {
		parts := strings.SplitN(rawName, "@", 2)
		source.ID = strings.TrimSpace(parts[0])
		source.Name = strings.TrimSpace(parts[1])
	}
	a.plugins.busy.Set(uiPluginActionRunning)
	go func() {
		err := a.services.Plugins.AddSource(source)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				dialog.err.Set(pluginErrorText("PLG-MARKET", err))
				return
			}
			a.plugins.sourceDialog.Set(nil)
			a.setPluginNotice(uiPluginSourceAdded)
			a.refreshPlugins()
		})
	}()
}

func sourceIDFromName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		id = "source"
	}
	return id
}

func (a *app) removePluginSource(source application.PluginSource) {
	if source.Official || a.plugins.busy.Peek() != "" {
		return
	}
	a.plugins.busy.Set(uiPluginActionRunning)
	go func() {
		err := a.services.Plugins.RemoveSource(source.ID)
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(uiPluginActionFailed + pluginErrorText("PLG-MARKET", err))
			}
			a.refreshPlugins()
		})
	}()
}

func (a *app) pluginCenterDialogs() {
	a.pluginImportDialogView()
	a.pluginInstallConsentView()
	a.pluginUpdateConsentView()
	a.pluginUninstallDialogView()
	a.pluginConfigDialogView()
	a.pluginLogsDialogView()
	a.pluginSourceDialogView()
}

func (a *app) pluginImportDialogView() {
	typ := a.pluginTypography()
	ui.DialogFor(a.plugins.importDialog, func(dialog *pluginImportDialog, panel ui.Element) {
		panel.Style(a.dialogStyle(520))
		ui.Text(uiPluginOfflineImport).Style(typ.style(typ.title, s.FontWeight(s.Semibold)))
		ui.TextInput(dialog.path).Placeholder(uiPluginOfflinePathPlaceholder).OnSubmit(a.inspectPluginImportPath).
			Label(uiPluginOfflinePathLabel).Style(s.Width(s.Fill), s.Height(32))
		ui.Dynamic(func() {
			if message := dialog.err.Get(); message != "" {
				ui.Text(message).Style(typ.style(typ.meta, s.TextColor(s.Palette.Danger), s.Wrap(true)))
			}
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button(uiPluginCancel).Label(uiPluginCancel).OnClick(func() { a.plugins.importDialog.Set(nil) })
			ui.PrimaryButton(uiPluginInspectContinue).Label(uiPluginInspectContinue).Disabled(func() bool { return a.plugins.busy.Peek() != "" }).OnClick(a.inspectPluginImportPath)
		})
	})
}

func (a *app) pluginInstallConsentView() {
	typ := a.pluginTypography()
	ui.DialogFor(a.plugins.installDialog, func(dialog *pluginInstallConsent, panel ui.Element) {
		panel.Style(a.dialogStyle(640))
		ui.Text(uiPluginInstallConfirmTitle).Style(typ.style(typ.title, s.FontWeight(s.Semibold)))
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(580), s.Padding(0, 0, 8, 0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				ui.Text(dialog.name + " · " + dialog.version).Tooltip(dialog.name + " · " + dialog.version).
					Style(listGrowCellStyle(1, 0, typ.style(typ.heading, s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent)))).TooltipTruncated()
				pluginMismatchForceBlock(dialog.mismatches, dialog.forceMismatch, typ)
				pluginMetadataRow(uiPluginPublisher, dialog.publisher, typ)
				pluginMetadataRow(uiPluginPublisherFingerprint, dialog.fingerprint, typ)
				pluginMetadataRow(uiPluginTrustSource, dialog.trust.Label(), typ)
				pluginMetadataRow(uiPluginPlatform, dialog.platform, typ)
				pluginMetadataRow(uiPluginSize, formatPluginSize(dialog.size), typ)
				pluginDetailParagraph(dialog.description, typ)
				signatureStatus, signatureColor := uiPluginSignatureVerified, s.Palette.Success
				if dialog.catalog != nil && !dialog.bundled {
					signatureStatus, signatureColor = uiPluginSignatureInstallTime, s.Palette.Accent
				}
				pluginBanner(signatureStatus, signatureColor, iconShield, typ)
				if dialog.trust.Official() || dialog.bundled {
					pluginBanner(uiPluginOfficialNotice, s.Palette.Accent, iconShield, typ)
				} else {
					pluginBanner(uiPluginThirdPartyNotice, s.Palette.Warning, iconInfo, typ)
				}
				ui.Text(uiPluginGrantPermissionsTitle).Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
				ui.Text(uiPluginGrantHint).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
				ui.Column().Style(s.Width(s.Fill), s.Padding(8), s.Gap(8), s.Background(s.Palette.Background),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
					if len(dialog.permissions) == 0 {
						ui.Text(uiPluginNoPermissions).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
					}
					for _, info := range dialog.permissions {
						info := info
						signal := dialog.checks[info.Name]
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							ui.Checkbox(signal, info.Title).Label(info.Title)
							ui.Text(info.Description).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
						})
					}
				})
				if !dialog.trust.Official() && !dialog.bundled {
					ui.Checkbox(dialog.confirmPublisher, uiPluginConfirmPublisher).Label(uiPluginConfirmPublisher)
					ui.Text(uiPluginPublisherConfirmHint).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
				}
			})
		})
		ui.Dynamic(func() {
			if message := dialog.err.Get(); message != "" {
				ui.Text(message).Style(typ.style(typ.meta, s.TextColor(s.Palette.Danger), s.Wrap(true)))
			}
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button(uiPluginCancel).Label(uiPluginCancel).OnClick(func() { a.plugins.installDialog.Set(nil) })
			ui.PrimaryButton(uiPluginConfirmInstall).Label(uiPluginConfirmInstall).Disabled(func() bool {
				if a.plugins.busy.Peek() != "" {
					return true
				}
				if len(dialog.mismatches.Get()) > 0 && !dialog.forceMismatch.Get() {
					return true
				}
				return !dialog.trust.Official() && !dialog.bundled && !dialog.confirmPublisher.Get()
			}).OnClick(a.confirmPluginInstall)
		})
	})
}

func (a *app) pluginUpdateConsentView() {
	typ := a.pluginTypography()
	ui.DialogFor(a.plugins.updateDialog, func(dialog *pluginUpdateConsent, panel ui.Element) {
		panel.Style(a.dialogStyle(600))
		ui.Text(uiPluginUpdateConsentTitle).Style(typ.style(typ.title, s.FontWeight(s.Semibold)))
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(540), s.Padding(0, 0, 8, 0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
				ui.Text(a.pluginDisplayName(dialog.pluginID) + " " + dialog.version).Style(typ.style(typ.heading, s.TextColor(s.Palette.Accent), s.Wrap(true), s.MinWidth(0)))
				pluginMismatchForceBlock(dialog.mismatches, dialog.forceMismatch, typ)
				if len(dialog.added) > 0 {
					ui.Text(uiPluginAddedPermissions).Style(typ.style(typ.heading, s.FontWeight(s.Semibold), s.TextColor(s.Palette.Warning)))
					for _, name := range dialog.added {
						title := name
						if info, ok := plugin.PermissionInfoByName(name); ok {
							title = info.Title
						}
						ui.Text("• " + title).Style(typ.style(typ.body, s.TextColor(s.Palette.Warning)))
					}
				}
				if dialog.addedBg {
					pluginBanner(uiPluginAddedBackground, s.Palette.Warning, iconInfo, typ)
				}
				if dialog.notes != "" {
					ui.Text(uiPluginUpdateNotes).Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
					a.pluginSafeMarkdown("", dialog.notes, typ)
				}
			})
		})
		ui.Dynamic(func() {
			if message := dialog.err.Get(); message != "" {
				ui.Text(message).Style(typ.style(typ.meta, s.TextColor(s.Palette.Danger), s.Wrap(true)))
			}
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button(uiPluginCancel).Label(uiPluginCancel).OnClick(func() { a.plugins.updateDialog.Set(nil) })
			ui.PrimaryButton(uiPluginUpdateConsentConfirm).Label(uiPluginUpdateConsentConfirm).
				Disabled(func() bool {
					if a.plugins.busy.Peek() != "" {
						return true
					}
					return len(dialog.mismatches.Get()) > 0 && !dialog.forceMismatch.Get()
				}).
				OnClick(func() { a.installPluginUpdate(dialog.pluginID, true, dialog.forceMismatch.Peek()) })
		})
	})
}

func (a *app) pluginUninstallDialogView() {
	typ := a.pluginTypography()
	ui.DialogFor(a.plugins.uninstallDialog, func(dialog *pluginUninstallDialog, panel ui.Element) {
		panel.Style(a.dialogStyle(520))
		ui.Text(uiPluginUninstallTitle).Style(typ.style(typ.title, s.FontWeight(s.Semibold)))
		ui.Text(dialog.name + " · " + dialog.pluginID).Style(typ.style(typ.body, s.FontWeight(s.Medium), s.Wrap(true), s.MinWidth(0)))
		ui.Text(uiPluginUninstallImpact).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		ui.Checkbox(dialog.removeData, uiPluginRemoveData).Label(uiPluginRemoveData)
		ui.Text(uiPluginKeepDataNotice).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		ui.Dynamic(func() {
			if message := dialog.err.Get(); message != "" {
				ui.Text(message).Style(typ.style(typ.meta, s.TextColor(s.Palette.Danger), s.Wrap(true)))
			}
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button(uiPluginCancel).Label(uiPluginCancel).OnClick(func() { a.plugins.uninstallDialog.Set(nil) })
			a.pluginDangerButton(uiPluginConfirmUninstall, func() { a.confirmPluginUninstall() })
		})
	})
}

func (a *app) pluginDangerButton(label string, fn func()) {
	ui.Button(label).Label(label).Tooltip(label).Disabled(func() bool { return a.plugins.busy.Peek() != "" }).
		Style(s.Of(s.Height(30), s.Padding(0, 12), s.Radius(5), s.Background(s.Palette.Danger), s.BorderWidth(0),
			s.TextColor(a.appTokens().OnDanger), s.Cursor(s.CursorPointer))).OnClick(fn)
}

func (a *app) pluginConfigDialogView() {
	typ := a.pluginTypography()
	ui.DialogFor(a.plugins.configDialog, func(dialog *pluginConfigDialog, panel ui.Element) {
		panel.Style(a.dialogStyle(620))
		ui.Text(uiPluginConfigTitle).Style(typ.style(typ.title, s.FontWeight(s.Semibold)))
		if len(dialog.fields) == 0 {
			ui.Text(uiPluginNoConfig).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted)))
		}
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(430), s.Padding(0, 6, 8, 0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				for _, field := range dialog.fields {
					field := field
					ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						a.pluginConfigFieldView(dialog, field, typ)
						if field.Description != "" {
							ui.Text(field.Description).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
						}
					})
				}
			})
		})
		ui.Dynamic(func() {
			if message := dialog.err.Get(); message != "" {
				ui.Text(message).Style(typ.style(typ.meta, s.TextColor(s.Palette.Danger), s.Wrap(true)))
			}
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button(uiPluginCancel).Label(uiPluginCancel).OnClick(func() { a.plugins.configDialog.Set(nil) })
			ui.Button(uiPluginResetDefaults).Label(uiPluginResetDefaults).OnClick(a.resetPluginConfigDefaults)
			ui.PrimaryButton(uiPluginSaveConfig).Label(uiPluginSaveConfig).Disabled(func() bool { return a.plugins.busy.Peek() != "" }).OnClick(a.savePluginConfig)
		})
	})
}

func (a *app) pluginConfigFieldView(dialog *pluginConfigDialog, field plugin.ConfigField, typ pluginTypography) {
	label := field.Title
	if field.Type == "boolean" {
		ui.Switch(dialog.bools[field.Name], label).Label(label)
		return
	}
	if len(field.Enum) > 0 {
		options := append([]string(nil), field.Enum...)
		if !field.Required {
			options = append([]string{""}, options...)
		}
		ui.SelectNamed(dialog.values[field.Name], options, func(value string) string {
			if value == "" {
				return uiPluginSelectPlaceholder
			}
			return value
		}).Label(label).Style(s.Width(s.Fill), s.Height(32))
		return
	}
	input := ui.TextInput(dialog.values[field.Name]).Placeholder(field.Placeholder)
	if field.Secret {
		input.Password(true)
	}
	if (field.Type == "integer" || field.Type == "number") && field.Placeholder == "" {
		switch {
		case field.Minimum != nil && field.Maximum != nil:
			input.Placeholder(fmt.Sprintf("%g–%g", *field.Minimum, *field.Maximum))
		case field.Minimum != nil:
			input.Placeholder(fmt.Sprintf("≥ %g", *field.Minimum))
		case field.Maximum != nil:
			input.Placeholder(fmt.Sprintf("≤ %g", *field.Maximum))
		}
	}
	input.Label(label).Style(s.Width(s.Fill), s.Height(32))
	_ = typ
}

func (a *app) pluginLogsDialogView() {
	typ := a.pluginTypography()
	ui.DialogFor(a.plugins.logsDialog, func(dialog *pluginLogsDialog, panel ui.Element) {
		panel.Style(a.dialogStyle(720))
		ui.Text(uiPluginLogsTitle + " · " + dialog.name).Style(typ.style(typ.title, s.FontWeight(s.Semibold)))
		ui.Dynamic(func() {
			logs := dialog.logs.Get()
			if len(logs) == 0 {
				ui.Text(uiPluginNoLogs).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted)))
				return
			}
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(420), s.Padding(8), s.Background(s.Palette.Background),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					start := 0
					if len(logs) > 500 {
						start = len(logs) - 500
					}
					for _, line := range logs[start:] {
						ui.Text(line).Tooltip(line).Style(typ.style(typ.meta, mono, s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
					}
				})
			})
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button(uiT094).Label(uiT094).Tooltip(uiT094).OnClick(func() {
				if status, ok := a.pluginStatusByID(dialog.pluginID); ok {
					dialog.logs.Set(append([]string(nil), status.Logs...))
				}
			})
			ui.PrimaryButton(uiPluginClose).Label(uiPluginClose).OnClick(func() { a.plugins.logsDialog.Set(nil) })
		})
	})
}

func (a *app) pluginSourceDialogView() {
	typ := a.pluginTypography()
	ui.DialogFor(a.plugins.sourceDialog, func(dialog *pluginSourceDialog, panel ui.Element) {
		panel.Style(a.dialogStyle(560))
		ui.Text(uiPluginSourceDialogTitle).Style(typ.style(typ.title, s.FontWeight(s.Semibold)))
		ui.TextInput(dialog.name).Label(uiPluginSourceName).Style(s.Width(s.Fill), s.Height(32))
		ui.TextInput(dialog.url).Label(uiPluginSourceURLLabel).Placeholder("https://example.com/plugins/index.json").
			Style(s.Width(s.Fill), s.Height(32))
		ui.TextInput(dialog.key).Label(uiPluginSourceKeyLabel).Style(s.Width(s.Fill), s.Height(32))
		ui.Dynamic(func() {
			key := strings.TrimSpace(dialog.key.Get())
			if key != "" {
				ui.Text(uiPluginSourceFingerprint + ": " + plugin.PublisherFingerprint(key)).
					Tooltip(plugin.PublisherFingerprint(key)).Style(listGrowCellStyle(1, 0,
					typ.style(typ.meta, mono, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
			}
		})
		ui.Text(uiPluginRemoveSourceConfirm).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		ui.Dynamic(func() {
			if message := dialog.err.Get(); message != "" {
				ui.Text(message).Style(typ.style(typ.meta, s.TextColor(s.Palette.Danger), s.Wrap(true)))
			}
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			ui.Button(uiPluginCancel).Label(uiPluginCancel).OnClick(func() { a.plugins.sourceDialog.Set(nil) })
			ui.PrimaryButton(uiPluginSaveSource).Label(uiPluginSaveSource).Disabled(func() bool { return a.plugins.busy.Peek() != "" }).OnClick(a.savePluginSource)
		})
	})
}
