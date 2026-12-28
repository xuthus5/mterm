package plugins

import (
	"context"
	"encoding/json"
	"net/url"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

const (
	hostCenterSettingsKey = "plugin-center-settings"
	maxCenterSettingsSize = 4096
)

func (m *Manager) loadCenterSettings() {
	m.centerMu.Lock()
	m.centerSettings = application.PluginCenterSettings{}
	m.proxyURL = nil
	m.centerMu.Unlock()

	raw, err := m.repo.PluginState(hostStateOwner, hostCenterSettingsKey)
	if err != nil || len(raw) == 0 || len(raw) > maxCenterSettingsSize {
		return
	}
	var settings application.PluginCenterSettings
	if json.Unmarshal(raw, &settings) != nil {
		return
	}
	normalized, err := plugin.NormalizeProxyURL(settings.ProxyURL)
	if err != nil {
		return
	}
	parsed, err := parseProxyURL(normalized)
	if err != nil {
		return
	}
	settings.ProxyURL = normalized
	m.centerMu.Lock()
	m.centerSettings = settings
	m.proxyURL = parsed
	m.centerMu.Unlock()
}

func parseProxyURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	return url.Parse(raw)
}

func (m *Manager) PluginCenterSettings() application.PluginCenterSettings {
	m.centerMu.RLock()
	defer m.centerMu.RUnlock()
	return m.centerSettings
}

func (m *Manager) SetPluginCenterSettings(ctx context.Context, settings application.PluginCenterSettings) error {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.centerSaveMu.Lock()
	defer m.centerSaveMu.Unlock()
	normalized, err := plugin.NormalizeProxyURL(settings.ProxyURL)
	if err != nil {
		return err
	}
	parsed, err := parseProxyURL(normalized)
	if err != nil {
		return err
	}
	settings.ProxyURL = normalized
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if err := m.repo.PutPluginState(hostStateOwner, hostCenterSettingsKey, raw); err != nil {
		return err
	}
	m.centerMu.Lock()
	m.centerSettings = settings
	m.proxyURL = parsed
	m.centerMu.Unlock()
	m.config.HTTPClient.CloseIdleConnections()
	m.notifyChange()
	return nil
}

func (m *Manager) currentProxyURL() *url.URL {
	m.centerMu.RLock()
	defer m.centerMu.RUnlock()
	if m.proxyURL == nil {
		return nil
	}
	return cloneURL(m.proxyURL)
}

func cloneURL(raw *url.URL) *url.URL {
	if raw == nil {
		return nil
	}
	copied := *raw
	if raw.User != nil {
		user := *raw.User
		copied.User = &user
	}
	return &copied
}
