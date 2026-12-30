package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

const maxPreparedAge = 24 * time.Hour

func (m *Manager) updateLock(id string) *sync.Mutex {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	lock := m.updateLocks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		m.updateLocks[id] = lock
	}
	return lock
}

func (m *Manager) CheckUpdate(ctx context.Context, id string) (application.PluginUpdateStatus, error) {
	ctx, done, ok := m.beginOperation(ctx)
	if !ok {
		return application.PluginUpdateStatus{PluginID: id}, errors.New("插件管理器已关闭")
	}
	defer done()
	lock := m.updateLock(id)
	lock.Lock()
	defer lock.Unlock()
	return m.checkUpdateLocked(ctx, id)
}

func (m *Manager) checkUpdateLocked(ctx context.Context, id string) (application.PluginUpdateStatus, error) {
	now := m.now()
	status := application.PluginUpdateStatus{PluginID: id, LastCheckedAt: now}
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return status, err
	}
	status.Installed = item.ActiveVersion
	status.Skipped = item.SkippedVersion != ""
	provider, err := m.updateProvider(item)
	var candidates []plugin.UpdateCandidate
	if err == nil {
		providerCandidates, providerErr := provider.Check(ctx, item)
		if providerErr == nil {
			candidates = append(candidates, providerCandidates...)
		} else {
			err = providerErr
		}
	}
	if bundled, ok := m.bundledUpdateCandidate(item); ok {
		candidates = append(candidates, bundled)
	}
	if len(candidates) > 0 {
		channel := item.Manifest.Update.Channel
		if channel == "" {
			channel = "stable"
		}
		filtered := plugin.FilterCandidates(item.ID, item.ActiveVersion, m.config.Target, m.config.HostVersion, channel, item.SkippedVersion, candidates)
		if len(filtered) > 0 {
			candidate := filtered[0]
			prepared, prepareErr := m.prepareUpdate(ctx, item, provider, candidate)
			if prepareErr != nil {
				m.clearPrepared(item.ID)
				err = errors.Join(err, prepareErr)
			} else {
				m.replacePrepared(item.ID, prepared)
				status.Available = candidate.Version
				status.Candidate = sanitizeUpdateCandidate(candidate)
				status.AddedPermissions = append([]string(nil), prepared.AddedPermissions...)
				status.AddedBackground = prepared.AddedBackground
				status.Mismatches = append([]application.PluginInstallMismatch(nil), prepared.Mismatches...)
				status.RequiresPermissionConfirmation = len(prepared.AddedPermissions) > 0 || prepared.AddedBackground || len(prepared.Mismatches) > 0
				err = nil
			}
		} else {
			m.clearPrepared(item.ID)
		}
	} else {
		m.clearPrepared(item.ID)
	}
	status.LastCheckedAt = m.now()
	if err != nil {
		status.Error = boundedText(err.Error(), 512)
	}
	// Persist only non-sensitive update metadata. Meeting a transient network
	// failure does not alter the active version or its runtime health.
	m.lifecycleMu.Lock()
	latest, readErr := m.repo.PluginInstallation(id)
	if readErr == nil {
		latest.LastCheckedAt = status.LastCheckedAt
		if err == nil {
			latest.AvailableError = ""
			latest.AvailableVersion = status.Available
			latest.AvailableCandidate = nil
			latest.AvailableAddedPermissions = nil
			latest.AvailableAddedBackground = false
			latest.AvailableMismatches = nil
			if status.Candidate != nil {
				latest.AvailableCandidate = sanitizeUpdateCandidate(*status.Candidate)
				latest.AvailableAddedPermissions = append([]string(nil), status.AddedPermissions...)
				latest.AvailableAddedBackground = status.AddedBackground
				latest.AvailableMismatches = append([]application.PluginInstallMismatch(nil), status.Mismatches...)
			}
		} else {
			latest.AvailableError = status.Error
		}
		_ = m.repo.PutPluginInstallation(latest)
	}
	m.lifecycleMu.Unlock()
	m.setUpdateStatus(status)
	m.notifyChange()
	return status, err
}

// bundledUpdateCandidate offers a newer official package shipped with the
// application as an update candidate when it is already signature-valid,
// targets the current platform, keeps lazy activation, and is explicitly newer
// than the installed version. Permission expansion is surfaced by prepareUpdate
// and requires explicit confirmation before installation. A lower bundled
// version is never considered, so an application upgrade cannot downgrade a
// user-updated plugin.
func (m *Manager) bundledUpdateCandidate(item plugin.Installation) (plugin.UpdateCandidate, bool) {
	m.mu.RLock()
	bundle, ok := m.bundled[item.ID]
	m.mu.RUnlock()
	if !ok || !item.Trust.Official() {
		return plugin.UpdateCandidate{}, false
	}
	manifest := bundle.preview.Manifest
	if manifest.ID != item.ID || manifest.Target != m.config.Target {
		return plugin.UpdateCandidate{}, false
	}
	if plugin.CompareVersions(manifest.Version, item.ActiveVersion) <= 0 {
		return plugin.UpdateCandidate{}, false
	}
	if manifest.MinHostVersion != "" && plugin.CompareVersions(m.config.HostVersion, manifest.MinHostVersion) < 0 {
		return plugin.UpdateCandidate{}, false
	}
	if manifest.APIVersion != plugin.APIVersion {
		return plugin.UpdateCandidate{}, false
	}
	if _, err := plugin.NormalizePermissions(manifest.Permissions); err != nil {
		return plugin.UpdateCandidate{}, false
	}
	if item.Manifest.Runtime.Activation != plugin.ActivationBackground && manifest.Runtime.Activation == plugin.ActivationBackground {
		return plugin.UpdateCandidate{}, false
	}
	digest, err := fileDigest(bundle.path)
	if err != nil {
		return plugin.UpdateCandidate{}, false
	}
	size := fileSize(bundle.path)
	if size <= 0 || size > maxPackageBytes {
		return plugin.UpdateCandidate{}, false
	}
	return plugin.UpdateCandidate{
		PluginID: item.ID, Version: manifest.Version, Channel: manifest.Update.Channel,
		MinHostVersion: manifest.MinHostVersion, APIVersion: manifest.APIVersion,
		Notes: manifest.Description, Target: manifest.Target, File: bundle.path,
		Size: size, SHA256: digest, Signature: "embedded-package", Source: "bundled",
	}, true
}

func sanitizeUpdateCandidate(candidate plugin.UpdateCandidate) *plugin.UpdateCandidate {
	copy := candidate
	copy.URL = ""
	copy.File = ""
	copy.Token = ""
	return &copy
}

func (m *Manager) prepareUpdate(ctx context.Context, item plugin.Installation, provider pluginUpdateProvider, candidate plugin.UpdateCandidate) (preparedUpdate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return preparedUpdate{}, err
	}
	if strings.TrimSpace(item.PinnedPublisherKey) == "" {
		return preparedUpdate{}, errors.New("已安装插件缺少固定发布者公钥")
	}
	if candidate.PluginID != "" && candidate.PluginID != item.ID {
		return preparedUpdate{}, errors.New("更新候选插件 ID 不匹配")
	}
	if candidate.Target != m.config.Target {
		return preparedUpdate{}, errors.New("更新候选平台与当前平台不匹配")
	}
	if _, err := plugin.ParseVersion(candidate.Version); err != nil {
		return preparedUpdate{}, errors.New("更新候选版本无效")
	}
	if plugin.CompareVersions(candidate.Version, item.ActiveVersion) <= 0 {
		return preparedUpdate{}, errors.New("更新候选版本不高于当前版本")
	}
	if candidate.MinHostVersion != "" && plugin.CompareVersions(m.config.HostVersion, candidate.MinHostVersion) < 0 {
		return preparedUpdate{}, fmt.Errorf("插件更新需要 mterm %s 或更高版本", candidate.MinHostVersion)
	}
	if candidate.APIVersion != "" && candidate.APIVersion != plugin.APIVersion {
		return preparedUpdate{}, errors.New("更新候选插件 API 不兼容")
	}
	if candidate.Size <= 0 || candidate.Size > maxPackageBytes {
		return preparedUpdate{}, errors.New("更新候选大小无效")
	}
	if !validSHA256(candidate.SHA256) {
		return preparedUpdate{}, errors.New("更新候选缺少合法 SHA-256")
	}
	dir := filepath.Join(m.repoRoot(), ".staging", "updates")
	if err := ensurePrivateDir(dir); err != nil {
		return preparedUpdate{}, err
	}
	path := filepath.Join(dir, item.ID+"-"+candidate.Version+"-"+randomID(8)+".mterm-plugin")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return preparedUpdate{}, err
	}
	var fetchErr error
	if candidate.Source == "bundled" {
		if err := m.validateBundledPackagePath(candidate.File); err != nil {
			fetchErr = err
		} else if strings.TrimSpace(candidate.File) == "" {
			fetchErr = errors.New("内置更新包路径无效")
		} else {
			src, openErr := os.Open(candidate.File)
			if openErr != nil {
				fetchErr = openErr
			} else {
				limited := &boundedFileWriter{writer: f, remaining: candidate.Size}
				_, copyErr := io.Copy(limited, src)
				_ = src.Close()
				fetchErr = copyErr
			}
		}
	} else {
		if provider == nil {
			_ = f.Close()
			_ = os.Remove(path)
			return preparedUpdate{}, errors.New("更新提供者不可用")
		}
		limited := &boundedFileWriter{writer: f, remaining: candidate.Size}
		fetchErr = provider.Fetch(ctx, item, candidate, limited, nil)
	}
	if fetchErr == nil {
		fetchErr = ctx.Err()
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if fetchErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(path)
		if fetchErr != nil {
			return preparedUpdate{}, fetchErr
		}
		if syncErr != nil {
			return preparedUpdate{}, syncErr
		}
		return preparedUpdate{}, closeErr
	}
	cleanup := func() { _ = os.Remove(path) }
	if err := ctx.Err(); err != nil {
		cleanup()
		return preparedUpdate{}, err
	}
	if err := VerifyPackageFile(path, candidate.Size, candidate.SHA256); err != nil {
		cleanup()
		return preparedUpdate{}, err
	}
	parsed, keyMismatch, err := readPackageLenient(path, m.config.Target, item.PinnedPublisherKey)
	if err != nil {
		cleanup()
		return preparedUpdate{}, err
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return preparedUpdate{}, err
	}
	if parsed.Preview.ID != item.ID {
		cleanup()
		return preparedUpdate{}, errors.New("更新包插件 ID 与候选不一致")
	}
	if parsed.Preview.Version != candidate.Version {
		cleanup()
		return preparedUpdate{}, errors.New("更新包版本与候选不一致")
	}
	if parsed.Preview.Target != m.config.Target {
		cleanup()
		return preparedUpdate{}, errors.New("更新包平台与当前平台不匹配")
	}
	if candidate.ManifestDigest != "" && !strings.EqualFold(candidate.ManifestDigest, plugin.ManifestDigest(parsed.ManifestRaw)) {
		cleanup()
		return preparedUpdate{}, errors.New("更新包 Manifest 摘要与候选不一致")
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return preparedUpdate{}, err
	}
	permissions, err := plugin.NormalizePermissions(parsed.Preview.Permissions)
	if err != nil {
		cleanup()
		return preparedUpdate{}, err
	}
	added := plugin.PermissionAdded(item.Permissions, permissions)
	addedBackground := item.Manifest.Runtime.Activation != plugin.ActivationBackground &&
		parsed.Preview.Runtime.Activation == plugin.ActivationBackground
	var mismatches []application.PluginInstallMismatch
	if keyMismatch != nil {
		mismatches = append(mismatches, publisherMismatch(
			item.PinnedPublisherKey, keyMismatch.Actual,
			"更新包发布者公钥与已固定信任根不一致，缺少固定公钥的轮换签名",
		))
	}
	return preparedUpdate{
		Path: path, BaseVersion: item.ActiveVersion, Candidate: candidate, Manifest: parsed.Preview,
		AddedPermissions: added, AddedBackground: addedBackground, Mismatches: mismatches,
		Size: candidate.Size, CreatedAt: m.now(),
	}, nil
}

func (m *Manager) validateBundledPackagePath(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("内置更新包路径无效")
	}
	root := strings.TrimSpace(m.config.BundledDir)
	if root == "" {
		return errors.New("内置插件目录未配置")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return errors.New("内置插件目录无效")
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return errors.New("内置更新包路径无效")
	}
	rel, err := filepath.Rel(rootAbs, pathAbs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return errors.New("内置更新包路径越界")
	}
	return nil
}

type boundedFileWriter struct {
	writer    io.Writer
	remaining int64
}

func (w *boundedFileWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errors.New("更新包超过候选大小")
	}
	n, err := w.writer.Write(p)
	w.remaining -= int64(n)
	return n, err
}

func (m *Manager) replacePrepared(id string, next preparedUpdate) {
	m.mu.Lock()
	old, hasOld := m.prepared[id]
	m.prepared[id] = next
	m.mu.Unlock()
	if hasOld && old.Path != next.Path {
		_ = os.Remove(old.Path)
	}
}

func (m *Manager) clearPrepared(id string) {
	m.mu.Lock()
	old, ok := m.prepared[id]
	delete(m.prepared, id)
	m.mu.Unlock()
	if ok {
		_ = os.Remove(old.Path)
	}
}

func (m *Manager) getPrepared(id string) (preparedUpdate, bool) {
	m.mu.RLock()
	item, ok := m.prepared[id]
	m.mu.RUnlock()
	if !ok {
		return preparedUpdate{}, false
	}
	if time.Since(item.CreatedAt) > maxPreparedAge {
		m.clearPrepared(id)
		return preparedUpdate{}, false
	}
	if _, err := os.Stat(item.Path); err != nil {
		m.clearPrepared(id)
		return preparedUpdate{}, false
	}
	return item, true
}

func (m *Manager) CheckAllUpdates(ctx context.Context) ([]application.PluginUpdateStatus, error) {
	ctx, done, ok := m.beginOperation(ctx)
	if !ok {
		return nil, errors.New("插件管理器已关闭")
	}
	defer done()
	items, err := m.repo.PluginInstallations()
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	statuses := make([]application.PluginUpdateStatus, len(items))
	errs := make([]error, len(items))
	sem := make(chan struct{}, m.config.UpdateConcurrency)
	var wg sync.WaitGroup
	for i, item := range items {
		i, item := i, item
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				statuses[i], errs[i] = application.PluginUpdateStatus{PluginID: item.ID, Installed: item.ActiveVersion}, ctx.Err()
				return
			}
			status, checkErr := m.CheckUpdate(ctx, item.ID)
			statuses[i], errs[i] = status, checkErr
		}()
	}
	wg.Wait()
	return statuses, errors.Join(errs...)
}

func (m *Manager) InstallUpdate(ctx context.Context, id string, allowPermissionChanges bool, forceMismatch ...bool) (plugin.Installation, error) {
	force := forceMismatchRequest(forceMismatch)
	ctx, done, ok := m.beginOperation(ctx)
	if !ok {
		return plugin.Installation{}, errors.New("插件管理器已关闭")
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return plugin.Installation{}, err
	}
	lock := m.updateLock(id)
	lock.Lock()
	defer lock.Unlock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return plugin.Installation{}, err
	}
	prepared, ok := m.getPrepared(id)
	if !ok || prepared.BaseVersion != item.ActiveVersion {
		m.clearPrepared(id)
		status, checkErr := m.checkUpdateLocked(ctx, id)
		if checkErr != nil {
			return plugin.Installation{}, checkErr
		}
		if status.Available == "" {
			return plugin.Installation{}, errors.New("当前没有可用更新")
		}
		prepared, ok = m.getPrepared(id)
		if !ok {
			return plugin.Installation{}, errors.New("更新包暂存不可用")
		}
		item, err = m.repo.PluginInstallation(id)
		if err != nil {
			return plugin.Installation{}, err
		}
	}
	if prepared.BaseVersion != item.ActiveVersion {
		return plugin.Installation{}, errors.New("插件版本已变化，请重新检查更新")
	}
	needPermissionConsent := (len(prepared.AddedPermissions) > 0 || prepared.AddedBackground) && !allowPermissionChanges
	needMismatchConsent := len(prepared.Mismatches) > 0 && !force
	if needPermissionConsent || needMismatchConsent {
		return plugin.Installation{}, &application.PluginUpdateConsentRequired{
			PluginID: id, Version: prepared.Candidate.Version,
			AddedPermissions: append([]string(nil), prepared.AddedPermissions...), AddedBackground: prepared.AddedBackground,
			Mismatches: append([]application.PluginInstallMismatch(nil), prepared.Mismatches...),
		}
	}
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	current, err := m.repo.PluginInstallation(id)
	if err != nil {
		return plugin.Installation{}, err
	}
	if current.ActiveVersion != prepared.BaseVersion {
		return plugin.Installation{}, errors.New("插件版本已变化，请重新检查更新")
	}
	req := application.PluginInstallRequest{
		Path: prepared.Path, PublisherKey: current.PinnedPublisherKey, ExpectedPluginID: current.ID,
		ExpectedVersion: prepared.Candidate.Version, Trust: current.Trust,
		Source: current.Source, AllowPermissionChanges: allowPermissionChanges,
		ConfirmedPublisher: true, ConfirmedPermissions: allowPermissionChanges,
		ExpectedSHA256: prepared.Candidate.SHA256, ExpectedSize: prepared.Candidate.Size,
		ForceMismatch: force,
	}
	installed, err := m.installUnlocked(ctx, req, &current)
	if err != nil {
		status := application.PluginUpdateStatus{
			PluginID: id, Installed: current.ActiveVersion, Available: prepared.Candidate.Version,
			Candidate: sanitizeUpdateCandidate(prepared.Candidate), LastCheckedAt: m.now(),
			AddedPermissions:               append([]string(nil), prepared.AddedPermissions...),
			AddedBackground:                prepared.AddedBackground,
			Mismatches:                     append([]application.PluginInstallMismatch(nil), prepared.Mismatches...),
			RequiresPermissionConfirmation: len(prepared.AddedPermissions) > 0 || prepared.AddedBackground || len(prepared.Mismatches) > 0,
			Error:                          boundedText(err.Error(), 512),
		}
		m.setUpdateStatus(status)
		m.notifyChange()
		return plugin.Installation{}, err
	}
	m.clearPrepared(id)
	status := application.PluginUpdateStatus{
		PluginID: id, Installed: installed.ActiveVersion, LastCheckedAt: m.now(),
	}
	m.setUpdateStatus(status)
	m.resetUpdateBackoff(id)
	m.notifyChange()
	return installed, nil
}

func (m *Manager) RollbackUpdate(ctx context.Context, id string) error { return m.Rollback(ctx, id) }

func (m *Manager) SkipUpdate(ctx context.Context, id, version string) error {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := plugin.ParseVersion(version); err != nil {
		return errors.New("跳过版本无效")
	}
	m.lifecycleMu.Lock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		m.lifecycleMu.Unlock()
		return err
	}
	if plugin.CompareVersions(version, item.ActiveVersion) <= 0 {
		m.lifecycleMu.Unlock()
		return errors.New("只能跳过高于当前版本的更新")
	}
	item.SkippedVersion = version
	item.AvailableError = ""
	if item.AvailableVersion == version {
		item.AvailableVersion = ""
		item.AvailableCandidate = nil
		item.AvailableAddedPermissions = nil
		item.AvailableAddedBackground = false
		item.AvailableMismatches = nil
	}
	item.UpdatedAt = m.now()
	if err := m.repo.PutPluginInstallation(item); err != nil {
		m.lifecycleMu.Unlock()
		return err
	}
	m.lifecycleMu.Unlock()
	m.clearPrepared(id)
	m.mu.Lock()
	status := m.updates[id]
	status.PluginID = id
	status.Installed = item.ActiveVersion
	status.Available = ""
	status.Candidate = nil
	status.Skipped = true
	status.RequiresPermissionConfirmation = false
	status.AddedPermissions = nil
	status.AddedBackground = false
	status.Mismatches = nil
	status.Error = ""
	m.updates[id] = status
	m.mu.Unlock()
	m.notifyChange()
	return nil
}

func (m *Manager) setUpdateStatus(status application.PluginUpdateStatus) {
	m.mu.Lock()
	m.updates[status.PluginID] = status
	m.mu.Unlock()
}

func (m *Manager) UpdateStatuses() []application.PluginUpdateStatus {
	items, err := m.repo.PluginInstallations()
	if err != nil {
		return nil
	}
	m.mu.RLock()
	known := make(map[string]application.PluginUpdateStatus, len(m.updates))
	for id, status := range m.updates {
		known[id] = status
	}
	m.mu.RUnlock()
	out := make([]application.PluginUpdateStatus, 0, len(items))
	for _, item := range items {
		status, ok := known[item.ID]
		if !ok {
			status = application.PluginUpdateStatus{
				PluginID: item.ID, Installed: item.ActiveVersion, Available: item.AvailableVersion,
				LastCheckedAt: item.LastCheckedAt, Error: item.AvailableError, Skipped: item.SkippedVersion != "",
			}
		}
		status.PluginID = item.ID
		status.Installed = item.ActiveVersion
		if status.Candidate == nil && item.AvailableVersion != "" && item.AvailableCandidate != nil &&
			item.AvailableCandidate.Version == item.AvailableVersion {
			status.Candidate = sanitizeUpdateCandidate(*item.AvailableCandidate)
			status.AddedPermissions = append([]string(nil), item.AvailableAddedPermissions...)
			status.AddedBackground = item.AvailableAddedBackground
			status.Mismatches = append([]application.PluginInstallMismatch(nil), item.AvailableMismatches...)
			status.RequiresPermissionConfirmation = len(status.AddedPermissions) > 0 || status.AddedBackground || len(status.Mismatches) > 0
		}
		out = append(out, status)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PluginID < out[j].PluginID })
	return out
}

func (m *Manager) SetAutomaticChecks(ctx context.Context, id string, enabled bool) error {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.lifecycleMu.Lock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		m.lifecycleMu.Unlock()
		return err
	}
	item.AutomaticChecks = enabled
	if !enabled {
		item.AutomaticInstall = false
	}
	item.UpdatedAt = m.now()
	if err := m.repo.PutPluginInstallation(item); err != nil {
		m.lifecycleMu.Unlock()
		return err
	}
	m.lifecycleMu.Unlock()
	m.notifyChange()
	return nil
}

func (m *Manager) SetAutomaticInstall(ctx context.Context, id string, enabled bool) error {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.lifecycleMu.Lock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		m.lifecycleMu.Unlock()
		return err
	}
	item.AutomaticInstall = enabled
	if enabled {
		item.AutomaticChecks = true
	}
	item.UpdatedAt = m.now()
	if err := m.repo.PutPluginInstallation(item); err != nil {
		m.lifecycleMu.Unlock()
		return err
	}
	m.lifecycleMu.Unlock()
	m.notifyChange()
	return nil
}

func (m *Manager) GlobalUpdateSettings() application.PluginUpdateSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.globalUpdate
}

func (m *Manager) SetGlobalUpdateSettings(ctx context.Context, settings application.PluginUpdateSettings) error {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if !settings.AutomaticChecks {
		settings.AutomaticInstall = false
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	if err := m.repo.PutPluginState(hostStateOwner, hostGlobalUpdateKey, raw); err != nil {
		return err
	}
	m.mu.Lock()
	m.globalUpdate = settings
	m.mu.Unlock()
	m.notifyChange()
	return nil
}

func (m *Manager) resetUpdateBackoff(id string) {
	m.mu.Lock()
	delete(m.updateFailures, id)
	delete(m.nextUpdateAt, id)
	m.mu.Unlock()
}

func (m *Manager) startUpdateScheduler() {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		nextCycle := time.Now().Add(m.schedulerCycleDelay())
		for {
			wake := time.Until(nextCycle)
			if wake < time.Millisecond {
				wake = time.Millisecond
			}
			if retryAt, ok := m.earliestScheduledRetry(); ok {
				retryDelay := retryAt.Sub(m.now())
				if retryDelay < time.Millisecond {
					retryDelay = time.Millisecond
				}
				if retryDelay < wake {
					wake = retryDelay
				}
			}
			timer := time.NewTimer(wake)
			select {
			case <-m.rootCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if !time.Now().Before(nextCycle) {
				m.runScheduledChecks(m.rootCtx)
				nextCycle = time.Now().Add(m.schedulerCycleDelay())
			} else {
				m.runScheduledRetries(m.rootCtx)
			}
		}
	}()
}

func (m *Manager) schedulerCycleDelay() time.Duration {
	interval := m.config.UpdateCheckInterval
	delay := interval + m.config.UpdateJitter(interval)
	if delay < time.Millisecond {
		return time.Millisecond
	}
	return delay
}

func (m *Manager) earliestScheduledRetry() (time.Time, bool) {
	if !m.GlobalUpdateSettings().AutomaticChecks {
		return time.Time{}, false
	}
	items, err := m.repo.PluginInstallations()
	if err != nil {
		return time.Time{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var earliest time.Time
	for _, item := range items {
		if !item.Enabled || !item.AutomaticChecks {
			continue
		}
		at, ok := m.nextUpdateAt[item.ID]
		if ok && (earliest.IsZero() || at.Before(earliest)) {
			earliest = at
		}
	}
	return earliest, !earliest.IsZero()
}

func (m *Manager) runScheduledChecks(ctx context.Context) {
	m.runScheduled(ctx, false)
}

func (m *Manager) runScheduledRetries(ctx context.Context) {
	m.runScheduled(ctx, true)
}

func (m *Manager) runScheduled(ctx context.Context, retriesOnly bool) {
	if ctx.Err() != nil || !m.GlobalUpdateSettings().AutomaticChecks {
		return
	}
	items, err := m.repo.PluginInstallations()
	if err != nil {
		return
	}
	sem := make(chan struct{}, m.config.UpdateConcurrency)
	var wg sync.WaitGroup
	for _, item := range items {
		if !item.Enabled || !item.AutomaticChecks {
			continue
		}
		if retriesOnly && !m.retryDue(item.ID) {
			continue
		}
		if !retriesOnly && !m.updateDue(item.ID) {
			continue
		}
		item := item
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			status, checkErr := m.CheckUpdate(ctx, item.ID)
			if checkErr != nil {
				m.recordScheduledFailure(item.ID)
				return
			}
			m.resetUpdateBackoff(item.ID)
			global := m.GlobalUpdateSettings()
			if global.AutomaticInstall && item.AutomaticInstall && status.Candidate != nil && !status.RequiresPermissionConfirmation && len(status.Mismatches) == 0 {
				if _, installErr := m.InstallUpdate(ctx, item.ID, false); installErr != nil {
					m.recordScheduledFailure(item.ID)
					status.Error = boundedText(installErr.Error(), 512)
					m.setUpdateStatus(status)
				}
			}
		}()
	}
	wg.Wait()
}

func (m *Manager) updateDue(id string) bool {
	m.mu.RLock()
	at, ok := m.nextUpdateAt[id]
	m.mu.RUnlock()
	return !ok || !m.now().Before(at)
}

func (m *Manager) retryDue(id string) bool {
	m.mu.RLock()
	at, ok := m.nextUpdateAt[id]
	m.mu.RUnlock()
	return ok && !m.now().Before(at)
}

func (m *Manager) recordScheduledFailure(id string) {
	m.mu.Lock()
	m.updateFailures[id]++
	failures := m.updateFailures[id]
	shift := failures - 1
	if shift > 6 {
		shift = 6
	}
	delay := m.config.UpdateRetryBase << shift
	if delay > 10*time.Minute {
		delay = 10 * time.Minute
	}
	m.nextUpdateAt[id] = m.now().Add(delay)
	m.mu.Unlock()
}
