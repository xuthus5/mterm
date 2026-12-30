package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

func (m *Manager) loadHostSettings() {
	if raw, err := m.repo.PluginState(hostStateOwner, hostSourcesKey); err == nil && len(raw) <= 64<<10 {
		var sources []application.PluginSource
		if json.Unmarshal(raw, &sources) == nil {
			m.sources = sources
		}
	}
	m.globalUpdate = application.PluginUpdateSettings{AutomaticChecks: true, AutomaticInstall: false}
	if raw, err := m.repo.PluginState(hostStateOwner, hostGlobalUpdateKey); err == nil && len(raw) <= 4096 {
		var settings application.PluginUpdateSettings
		if json.Unmarshal(raw, &settings) == nil {
			if !settings.AutomaticChecks {
				settings.AutomaticInstall = false
			}
			m.globalUpdate = settings
		}
	}
	m.loadCenterSettings()
}

func (m *Manager) saveUserSources() error {
	m.mu.RLock()
	sources := append([]application.PluginSource(nil), m.sources...)
	m.mu.RUnlock()
	raw, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	if len(raw) > 64<<10 {
		return errors.New("插件市场源配置超过上限")
	}
	return m.repo.PutPluginState(hostStateOwner, hostSourcesKey, raw)
}

func (m *Manager) allSources() []application.PluginSource {
	m.mu.RLock()
	user := append([]application.PluginSource(nil), m.sources...)
	m.mu.RUnlock()
	out := make([]application.PluginSource, 0, len(user)+1)
	if strings.TrimSpace(m.config.OfficialMarketURL) != "" {
		out = append(out, application.PluginSource{
			ID: "official", Name: "mterm 官方市场", URL: m.config.OfficialMarketURL,
			PublicKey: m.officialMarketKey(), Official: true, Enabled: true,
		})
	}
	sort.Slice(user, func(i, j int) bool { return user[i].ID < user[j].ID })
	out = append(out, user...)
	return out
}

func (m *Manager) AddSource(source application.PluginSource) error {
	source.ID = strings.TrimSpace(source.ID)
	source.Name = strings.TrimSpace(source.Name)
	source.URL = strings.TrimSpace(source.URL)
	source.PublicKey = strings.TrimSpace(source.PublicKey)
	if !validSimpleID(source.ID) || source.ID == "official" || source.ID == "bundled" {
		return errors.New("插件市场源 ID 无效或为保留名称")
	}
	if source.Name == "" || len([]rune(source.Name)) > 80 || containsControl(source.Name) || strings.ContainsAny(source.Name, "\r\n\t") {
		return errors.New("插件市场源名称无效")
	}
	target, err := validateHTTPSURL(source.URL, false)
	if err != nil {
		return fmt.Errorf("插件市场源 URL 无效: %w", err)
	}
	source.URL = target
	if _, err := decodePublicKey(source.PublicKey); err != nil {
		return errors.New("插件市场源公钥无效")
	}
	source.Official = false
	source.Enabled = true
	m.sourceMu.Lock()
	defer m.sourceMu.Unlock()
	m.mu.Lock()
	if len(m.sources) >= 16 {
		m.mu.Unlock()
		return errors.New("插件市场源数量已达上限")
	}
	for _, existing := range m.sources {
		if existing.ID == source.ID {
			if existing.PublicKey != source.PublicKey || existing.URL != source.URL {
				m.mu.Unlock()
				return errors.New("插件市场源 ID 已存在且公钥或地址不同")
			}
			m.mu.Unlock()
			return nil
		}
	}
	previous := append([]application.PluginSource(nil), m.sources...)
	m.sources = append(m.sources, source)
	m.mu.Unlock()
	if err := m.saveUserSources(); err != nil {
		m.mu.Lock()
		m.sources = previous
		m.mu.Unlock()
		return err
	}
	m.notifyChange()
	return nil
}

func (m *Manager) RemoveSource(id string) error {
	id = strings.TrimSpace(id)
	if id == "official" || id == "bundled" {
		return errors.New("内置市场源不能删除")
	}
	m.sourceMu.Lock()
	defer m.sourceMu.Unlock()
	m.mu.Lock()
	index := -1
	for i := range m.sources {
		if m.sources[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		m.mu.Unlock()
		return errors.New("插件市场源不存在")
	}
	previous := append([]application.PluginSource(nil), m.sources...)
	m.sources = append(append([]application.PluginSource(nil), m.sources[:index]...), m.sources[index+1:]...)
	m.mu.Unlock()
	if err := m.saveUserSources(); err != nil {
		m.mu.Lock()
		m.sources = previous
		m.mu.Unlock()
		return err
	}
	_ = os.Remove(m.httpCachePath("market:" + id))
	m.notifyChange()
	return nil
}

func (m *Manager) fetchMarketSource(ctx context.Context, source application.PluginSource) (plugin.MarketIndex, error) {
	if !source.Enabled {
		return plugin.MarketIndex{}, errors.New("市场源已停用")
	}
	expectedKey := source.PublicKey
	if source.Official {
		expectedKey = m.officialMarketKey()
	}
	body, err := m.cachedHTTP(ctx, "market:"+source.ID, source.URL, false, nil, maxMarketIndexBytes)
	if err != nil {
		return plugin.MarketIndex{}, err
	}
	index, err := VerifyMarketIndex(body, expectedKey)
	if err != nil {
		return plugin.MarketIndex{}, err
	}
	if index.SourceID != source.ID {
		return plugin.MarketIndex{}, errors.New("插件市场索引来源 ID 与配置不一致")
	}
	return index, nil
}

func (m *Manager) Catalog(ctx context.Context) (application.PluginCatalog, error) {
	ctx, done, ok := m.beginOperation(ctx)
	if !ok {
		return application.PluginCatalog{}, errors.New("插件管理器已关闭")
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return application.PluginCatalog{}, err
	}
	sources := m.allSources()
	catalog := application.PluginCatalog{Sources: append([]application.PluginSource(nil), sources...)}
	seen := map[string]bool{}
	m.mu.RLock()
	bundled := make([]bundledPackage, 0, len(m.bundled))
	for _, item := range m.bundled {
		bundled = append(bundled, item)
	}
	m.mu.RUnlock()
	sort.Slice(bundled, func(i, j int) bool { return bundled[i].entry.ID < bundled[j].entry.ID })
	for _, item := range bundled {
		entry := cloneCatalogEntry(item.entry)
		catalog.Entries = append(catalog.Entries, entry)
		seen[entry.ID] = true
	}
	for _, source := range sources {
		if !source.Enabled {
			continue
		}
		index, err := m.fetchMarketSource(ctx, source)
		if err != nil {
			catalog.Errors = append(catalog.Errors, source.Name+": "+boundedText(err.Error(), 256))
			continue
		}
		base, _ := url.Parse(source.URL)
		for _, marketEntry := range index.Entries {
			if seen[marketEntry.ID] {
				continue
			}
			entry, ok := marketCatalogEntry(marketEntry, source, base, m.config.Target, m.officialKey())
			if !ok {
				continue
			}
			catalog.Entries = append(catalog.Entries, entry)
			seen[entry.ID] = true
		}
	}
	sort.SliceStable(catalog.Entries, func(i, j int) bool {
		if catalog.Entries[i].Bundled != catalog.Entries[j].Bundled {
			return catalog.Entries[i].Bundled
		}
		return strings.ToLower(catalog.Entries[i].Name) < strings.ToLower(catalog.Entries[j].Name)
	})
	return catalog, nil
}

func cloneCatalogEntry(entry plugin.CatalogEntry) plugin.CatalogEntry {
	entry.Targets = append([]string(nil), entry.Targets...)
	entry.Permissions = append([]string(nil), entry.Permissions...)
	entry.IconData = append([]byte(nil), entry.IconData...)
	if entry.Manifest != nil {
		copy := *entry.Manifest
		entry.Manifest = &copy
	}
	return entry
}

func marketCatalogEntry(market plugin.MarketEntry, source application.PluginSource, base *url.URL, target, officialKey string) (plugin.CatalogEntry, bool) {
	entry := plugin.CatalogEntry{
		ID: market.ID, Name: market.Name, Version: market.Version, Description: market.Summary,
		Publisher: market.Publisher, PublisherKey: market.PublisherKey, Source: source.ID,
		Targets: append([]string(nil), market.Targets...), Permissions: append([]string(nil), market.Permissions...),
		Category: market.Category, Homepage: market.Homepage, Icon: market.Icon, ReleaseNotes: market.Notes,
	}
	if source.Official && market.PublisherKey == officialKey {
		entry.Trust = plugin.TrustOfficialMarket
	} else if market.Verified || source.Official {
		entry.Trust = plugin.TrustThirdPartyVerified
	} else {
		entry.Trust = plugin.TrustThirdParty
	}
	var chosen *plugin.MarketArtifact
	for i := range market.Artifacts {
		if market.Artifacts[i].Target == target {
			chosen = &market.Artifacts[i]
			break
		}
	}
	if chosen == nil {
		entry.Unavailable = "当前平台不可用"
		return entry, true
	}
	downloadURL := chosen.URL
	if downloadURL == "" && chosen.File != "" {
		if base == nil {
			entry.Unavailable = "当前平台不可用"
			return entry, true
		}
		ref, err := url.Parse(chosen.File)
		if err != nil {
			entry.Unavailable = "当前平台不可用"
			return entry, true
		}
		downloadURL = base.ResolveReference(ref).String()
	}
	if validated, err := validateHTTPSURL(downloadURL, true); err != nil {
		entry.Unavailable = "下载地址不安全"
		return entry, true
	} else {
		downloadURL = validated
	}
	entry.Size = chosen.Size
	entry.SHA256 = normalizeSHA256(chosen.SHA256)
	entry.DownloadURL = downloadURL
	return entry, true
}

func (m *Manager) InstallBundled(ctx context.Context, id string) (plugin.Installation, error) {
	return m.InstallBundledWithConsent(ctx, id, nil, true)
}

func (m *Manager) InstallBundledWithConsent(ctx context.Context, id string, granted []string, confirmed bool, forceMismatch ...bool) (plugin.Installation, error) {
	m.mu.RLock()
	bundle, ok := m.bundled[id]
	m.mu.RUnlock()
	if !ok {
		return plugin.Installation{}, errors.New("内置插件不存在")
	}
	return m.Install(ctx, application.PluginInstallRequest{
		Path: bundle.path, PublisherKey: m.officialKey(), Trust: plugin.TrustOfficial,
		ExpectedPluginID: bundle.preview.Manifest.ID, ExpectedVersion: bundle.preview.Manifest.Version,
		ExpectedSHA256: bundle.preview.PackageDigest, ExpectedSize: bundle.preview.PackageSize,
		Source: "bundled", Bundled: true, GrantedPermissions: granted,
		ConfirmedPublisher: true, ConfirmedPermissions: confirmed,
		ForceMismatch: forceMismatchRequest(forceMismatch),
	})
}

func (m *Manager) InstallCatalog(ctx context.Context, entry plugin.CatalogEntry, granted []string, confirmed bool, forceMismatch ...bool) (plugin.Installation, error) {
	ctx, done, ok := m.beginOperation(ctx)
	if !ok {
		return plugin.Installation{}, errors.New("插件管理器已关闭")
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return plugin.Installation{}, err
	}
	if entry.Unavailable != "" {
		return plugin.Installation{}, errors.New(entry.Unavailable)
	}
	if entry.Bundled {
		return m.InstallBundledWithConsent(ctx, entry.ID, granted, confirmed, forceMismatch...)
	}
	if entry.ID == "" || entry.PublisherKey == "" || entry.DownloadURL == "" || entry.Size <= 0 {
		return plugin.Installation{}, errors.New("市场条目缺少安装信息")
	}
	if _, err := decodePublicKey(entry.PublisherKey); err != nil {
		return plugin.Installation{}, errors.New("市场条目发布者公钥无效")
	}
	if entry.SHA256 == "" || len(entry.SHA256) != 64 {
		return plugin.Installation{}, errors.New("市场条目缺少合法 SHA-256")
	}
	sourceFound := false
	trust := plugin.TrustThirdParty
	for _, source := range m.allSources() {
		if source.ID == entry.Source && source.Enabled {
			sourceFound = true
			switch {
			case source.Official && entry.PublisherKey == m.officialKey():
				trust = plugin.TrustOfficialMarket
			case entry.Trust == plugin.TrustThirdPartyVerified:
				trust = plugin.TrustThirdPartyVerified
			default:
				trust = plugin.TrustThirdParty
			}
			break
		}
	}
	if !sourceFound {
		return plugin.Installation{}, errors.New("插件市场源不存在或已停用")
	}
	if !confirmed {
		return plugin.Installation{}, errors.New("安装插件需要确认发布者与权限")
	}
	downloadDir := filepath.Join(m.repoRoot(), ".staging", "downloads")
	if err := ensurePrivateDir(downloadDir); err != nil {
		return plugin.Installation{}, err
	}
	path := filepath.Join(downloadDir, entry.ID+"-"+entry.Version+"-"+randomID(6)+".mterm-plugin")
	if err := m.downloadFile(ctx, entry.DownloadURL, path, entry.Size, nil); err != nil {
		_ = os.Remove(path)
		return plugin.Installation{}, err
	}
	defer os.Remove(path)
	if err := ctx.Err(); err != nil {
		return plugin.Installation{}, err
	}
	if err := VerifyPackageFile(path, entry.Size, entry.SHA256); err != nil {
		return plugin.Installation{}, err
	}
	req := application.PluginInstallRequest{
		Path: path, PublisherKey: entry.PublisherKey, ExpectedPluginID: entry.ID, ExpectedVersion: entry.Version,
		Trust: trust, Source: entry.Source,
		GrantedPermissions: granted, ConfirmedPublisher: true, ConfirmedPermissions: confirmed,
		ExpectedSHA256: entry.SHA256, ExpectedSize: entry.Size,
		ForceMismatch: forceMismatchRequest(forceMismatch),
	}
	return m.Install(ctx, req)
}
