package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/domain/plugin"
)

type pluginUpdateProvider interface {
	Check(ctx context.Context, item plugin.Installation) ([]plugin.UpdateCandidate, error)
	Fetch(ctx context.Context, item plugin.Installation, candidate plugin.UpdateCandidate, dst io.Writer, progress func(int64, int64)) error
}

func (m *Manager) updateProvider(item plugin.Installation) (pluginUpdateProvider, error) {
	spec := item.Manifest.Update
	if err := plugin.ValidateUpdateSpec(spec); err != nil {
		return nil, err
	}
	switch spec.Provider {
	case "https-json":
		return &httpsJSONProvider{manager: m}, nil
	case "github-release":
		return &githubReleaseProvider{manager: m}, nil
	case "plugin-callback":
		return &callbackUpdateProvider{manager: m}, nil
	case "local-directory":
		return &localDirectoryProvider{manager: m}, nil
	default:
		return nil, fmt.Errorf("不支持的更新来源: %s", spec.Provider)
	}
}

func validateUpdateIndex(item plugin.Installation, index plugin.UpdateIndex, requireURL, requireFile bool) error {
	if index.SchemaVersion != plugin.UpdateSchema {
		return fmt.Errorf("不支持的插件更新索引 schemaVersion: %d", index.SchemaVersion)
	}
	if index.PluginID == "" || index.PluginID != item.ID {
		return errors.New("插件更新索引的插件 ID 不匹配")
	}
	if len(index.Releases) > 200 {
		return errors.New("插件更新索引发布数量超过上限")
	}
	for _, release := range index.Releases {
		if _, err := plugin.ParseVersion(release.Version); err != nil {
			return fmt.Errorf("更新版本无效: %s", release.Version)
		}
		channel := release.Channel
		if channel == "" {
			channel = "stable"
		}
		if channel != "stable" && channel != "beta" {
			return fmt.Errorf("更新渠道无效: %s", release.Channel)
		}
		if release.PublishedAt != "" {
			if _, err := time.Parse(time.RFC3339, release.PublishedAt); err != nil {
				return errors.New("更新发布时间无效")
			}
		}
		if release.MinHostVersion != "" {
			if _, err := plugin.ParseVersion(release.MinHostVersion); err != nil {
				return errors.New("更新 minHostVersion 无效")
			}
		}
		if release.APIVersion != "" && release.APIVersion != plugin.APIVersion {
			return errors.New("更新索引声明了不兼容的插件 API")
		}
		if len(release.Notes) > 32<<10 || strings.ContainsFunc(release.Notes, func(r rune) bool {
			return r != '\n' && r != '\t' && unicode.IsControl(r)
		}) {
			return errors.New("更新说明超过上限或包含控制字符")
		}
		if release.ManifestDigest != "" && !validSHA256(release.ManifestDigest) {
			return errors.New("更新 Manifest 摘要无效")
		}
		if len(release.Artifacts) == 0 || len(release.Artifacts) > 12 {
			return errors.New("更新发布缺少合法平台产物")
		}
		artifactTargets := map[string]bool{}
		for _, artifact := range release.Artifacts {
			if !validMarketTarget(artifact.Target) {
				return fmt.Errorf("更新产物平台无效: %s", artifact.Target)
			}
			if artifactTargets[artifact.Target] {
				return fmt.Errorf("更新产物平台重复: %s", artifact.Target)
			}
			artifactTargets[artifact.Target] = true
			if artifact.Size <= 0 || artifact.Size > maxPackageBytes {
				return errors.New("更新产物体积无效")
			}
			if !validSHA256(artifact.SHA256) {
				return errors.New("更新产物 SHA-256 无效")
			}
			if len(artifact.Signature) > 4096 || strings.ContainsFunc(artifact.Signature, unicode.IsControl) {
				return errors.New("更新产物签名元数据超过上限")
			}
			if requireURL {
				if _, err := validateHTTPSURL(artifact.URL, true); err != nil {
					return errors.New("更新产物地址必须为 HTTPS")
				}
			}
			if requireFile {
				if !safeMarketRelativePath(artifact.File) {
					return errors.New("本地更新产物路径无效")
				}
			}
		}
	}
	return nil
}

func validSHA256(value string) bool {
	digest := normalizeSHA256(value)
	if len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func candidatesFromIndex(item plugin.Installation, index plugin.UpdateIndex) []plugin.UpdateCandidate {
	var out []plugin.UpdateCandidate
	for _, release := range index.Releases {
		channel := release.Channel
		if channel == "" {
			channel = "stable"
		}
		var published time.Time
		if release.PublishedAt != "" {
			published, _ = time.Parse(time.RFC3339, release.PublishedAt)
		}
		for _, artifact := range release.Artifacts {
			if artifact.Target != item.Manifest.Target {
				continue
			}
			signature := artifact.Signature
			if signature == "" {
				signature = "embedded-package"
			}
			out = append(out, plugin.UpdateCandidate{
				PluginID: item.ID, Version: release.Version, Channel: channel, PublishedAt: published,
				MinHostVersion: release.MinHostVersion, Notes: release.Notes,
				APIVersion: plugin.APIVersion, Target: artifact.Target, URL: artifact.URL, File: artifact.File,
				Size: artifact.Size, SHA256: normalizeSHA256(artifact.SHA256), Signature: signature,
				ManifestDigest: release.ManifestDigest, Source: item.Manifest.Update.Provider,
			})
		}
	}
	return out
}

type httpsJSONProvider struct{ manager *Manager }

func (p *httpsJSONProvider) Check(ctx context.Context, item plugin.Installation) ([]plugin.UpdateCandidate, error) {
	spec := item.Manifest.Update
	body, err := p.manager.cachedHTTP(ctx, "update:"+item.ID+":https-json", spec.URL, false, nil, 4<<20)
	if err != nil {
		return nil, err
	}
	var index plugin.UpdateIndex
	if err := json.Unmarshal(body, &index); err != nil {
		return nil, errors.New("解析插件更新索引失败")
	}
	if err := validateUpdateIndex(item, index, true, false); err != nil {
		return nil, err
	}
	return candidatesFromIndex(item, index), nil
}

func (p *httpsJSONProvider) Fetch(ctx context.Context, item plugin.Installation, candidate plugin.UpdateCandidate, dst io.Writer, progress func(int64, int64)) error {
	if candidate.URL == "" {
		return errors.New("更新候选缺少下载地址")
	}
	tmp, err := os.CreateTemp("", "mterm-update-download-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(name)
	if err := p.manager.downloadFile(ctx, candidate.URL, name, candidate.Size, progress); err != nil {
		return err
	}
	if err := VerifyPackageFile(name, candidate.Size, candidate.SHA256); err != nil {
		return err
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(dst, f)
	return err
}

type githubReleaseProvider struct{ manager *Manager }

func (p *githubReleaseProvider) Check(ctx context.Context, item plugin.Installation) ([]plugin.UpdateCandidate, error) {
	spec := item.Manifest.Update
	channel := spec.Channel
	if channel == "" {
		channel = "stable"
	}
	baseHeaders := map[string]string{"Accept": "application/vnd.github+json"}
	endpoint := p.manager.config.GitHubAPIBase + "/repos/" + spec.GitHub + "/releases?per_page=100"
	body, err := p.manager.cachedHTTP(ctx, "update:"+item.ID+":github", endpoint, true, p.githubHeaders(endpoint, baseHeaders), 4<<20)
	if err != nil {
		return nil, err
	}
	var releases []plugin.GitHubRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, errors.New("解析 GitHub Release 失败")
	}
	if len(releases) > 100 {
		return nil, errors.New("GitHub Release 数量超过上限")
	}
	var candidates []plugin.UpdateCandidate
	var digestErrors []string
	for _, release := range releases {
		if release.Draft || !strings.HasPrefix(release.TagName, spec.TagPrefix) {
			continue
		}
		version := strings.TrimPrefix(release.TagName, spec.TagPrefix)
		parsedVersion, err := plugin.ParseVersion(version)
		if err != nil {
			continue
		}
		isPre := release.Prerelease || len(parsedVersion.Pre) > 0
		if channel == "stable" && isPre {
			continue
		}
		asset, ok := matchGitHubAsset(release.Assets, item.Manifest.Target, spec.AssetPattern)
		if !ok {
			continue
		}
		downloadURL, err := validateHTTPSURL(asset.DownloadURL, true)
		if err != nil {
			continue
		}
		digest := normalizeSHA256(asset.Digest)
		if !validSHA256(digest) {
			digest, _ = p.fetchGitHubChecksum(ctx, release.Assets, asset.Name, baseHeaders)
		}
		if !validSHA256(digest) {
			digestErrors = append(digestErrors, version)
			continue
		}
		signature := p.fetchGitHubSignature(ctx, release.Assets, asset.Name, baseHeaders)
		if signature == "" {
			signature = "embedded-package"
		}
		var published time.Time
		if release.PublishedAt != "" {
			published, _ = time.Parse(time.RFC3339, release.PublishedAt)
		}
		notes := release.Body
		notes = truncateTextBytes(notes, 32<<10, "…")
		candidates = append(candidates, plugin.UpdateCandidate{
			PluginID: item.ID, Version: version, Channel: channel, PublishedAt: published,
			Notes: notes, APIVersion: plugin.APIVersion, Target: item.Manifest.Target,
			URL: downloadURL, Size: asset.Size, SHA256: digest, Signature: signature,
			Source: "github-release",
		})
	}
	if len(candidates) == 0 && len(digestErrors) > 0 {
		return nil, errors.New("GitHub 发布缺少合法 SHA-256 摘要")
	}
	return candidates, nil
}

func (p *githubReleaseProvider) githubHeaders(rawURL string, base map[string]string) map[string]string {
	headers := make(map[string]string, len(base)+1)
	for key, value := range base {
		headers[key] = value
	}
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		return headers
	}
	target, err := url.Parse(rawURL)
	if err != nil || target.Scheme != "https" {
		return headers
	}
	api, err := url.Parse(p.manager.config.GitHubAPIBase)
	if err != nil {
		return headers
	}
	host := strings.ToLower(target.Hostname())
	apiHost := strings.ToLower(api.Hostname())
	if host == apiHost || host == "github.com" || strings.HasSuffix(host, ".github.com") {
		headers["Authorization"] = "Bearer " + token
	}
	return headers
}

func matchGitHubAsset(assets []plugin.GitHubAsset, target, pattern string) (plugin.GitHubAsset, bool) {
	if pattern == "" {
		pattern = "*{target}*.mterm-plugin"
	}
	pattern = strings.ReplaceAll(pattern, "{target}", target)
	if strings.Contains(pattern, "/") || strings.Contains(pattern, "\\") {
		return plugin.GitHubAsset{}, false
	}
	for _, asset := range assets {
		if asset.Size <= 0 || asset.Size > maxPackageBytes || !strings.HasSuffix(strings.ToLower(asset.Name), ".mterm-plugin") {
			continue
		}
		if !strings.Contains(asset.Name, target) {
			continue
		}
		ok, err := filepath.Match(pattern, asset.Name)
		if err == nil && ok {
			return asset, true
		}
	}
	return plugin.GitHubAsset{}, false
}

func (p *githubReleaseProvider) fetchGitHubChecksum(ctx context.Context, assets []plugin.GitHubAsset, assetName string, headers map[string]string) (string, error) {
	for _, asset := range assets {
		if asset.Name == assetName+".sha256" {
			body, err := p.manager.doHTTPSWithHeaders(ctx, asset.DownloadURL, p.githubHeaders(asset.DownloadURL, headers), 64<<10)
			if err != nil {
				return "", err
			}
			text := strings.TrimSpace(string(body))
			fields := strings.Fields(text)
			if len(fields) > 0 && validSHA256(fields[0]) {
				return normalizeSHA256(fields[0]), nil
			}
		}
	}
	for _, asset := range assets {
		if asset.Name != "SHA256SUMS" && asset.Name != "SHA256SUMS.txt" {
			continue
		}
		body, err := p.manager.doHTTPSWithHeaders(ctx, asset.DownloadURL, p.githubHeaders(asset.DownloadURL, headers), 1<<20)
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(string(body), "\n") {
			fields := strings.Fields(strings.TrimSpace(line))
			if len(fields) >= 2 && validSHA256(fields[0]) && strings.TrimPrefix(fields[1], "*") == assetName {
				return normalizeSHA256(fields[0]), nil
			}
		}
	}
	return "", errors.New("checksum missing")
}

func (p *githubReleaseProvider) fetchGitHubSignature(ctx context.Context, assets []plugin.GitHubAsset, assetName string, headers map[string]string) string {
	for _, asset := range assets {
		if asset.Name == assetName+".sig" {
			body, err := p.manager.doHTTPSWithHeaders(ctx, asset.DownloadURL, p.githubHeaders(asset.DownloadURL, headers), 16<<10)
			if err == nil {
				return strings.TrimSpace(string(body))
			}
		}
	}
	return ""
}

func (p *githubReleaseProvider) Fetch(ctx context.Context, item plugin.Installation, candidate plugin.UpdateCandidate, dst io.Writer, progress func(int64, int64)) error {
	if candidate.URL == "" {
		return errors.New("更新候选缺少下载地址")
	}
	headers := p.githubHeaders(candidate.URL, nil)
	tmp, err := os.CreateTemp("", "mterm-github-update-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(name)
	if err := p.manager.downloadFileWithHeaders(ctx, candidate.URL, name, candidate.Size, headers, progress); err != nil {
		return err
	}
	if err := VerifyPackageFile(name, candidate.Size, candidate.SHA256); err != nil {
		return err
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(dst, f)
	return err
}

type localDirectoryProvider struct{ manager *Manager }

func (p *localDirectoryProvider) directory(item plugin.Installation) (string, error) {
	dir := strings.TrimSpace(item.Manifest.Update.URL)
	if dir == "" {
		return "", errors.New("本地更新目录为空")
	}
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("本地更新目录不可用")
	}
	return dir, nil
}

func (p *localDirectoryProvider) Check(ctx context.Context, item plugin.Installation) ([]plugin.UpdateCandidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := p.directory(item)
	if err != nil {
		return nil, err
	}
	indexPath := filepath.Join(dir, "index.json")
	if info, statErr := os.Stat(indexPath); statErr == nil && info.Mode().IsRegular() {
		if info.Size() > 4<<20 {
			return nil, errors.New("本地更新索引超过上限")
		}
		raw, err := os.ReadFile(indexPath)
		if err != nil {
			return nil, err
		}
		var index plugin.UpdateIndex
		if err := json.Unmarshal(raw, &index); err != nil {
			return nil, errors.New("解析本地更新索引失败")
		}
		if err := validateUpdateIndex(item, index, false, true); err != nil {
			return nil, err
		}
		candidates := candidatesFromIndex(item, index)
		for i := range candidates {
			if candidates[i].Target != item.Manifest.Target {
				continue
			}
			path, err := safeJoin(dir, candidates[i].File)
			if err != nil {
				return nil, err
			}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				return nil, errors.New("本地更新包不存在")
			}
			if info.Size() != candidates[i].Size {
				return nil, errors.New("本地更新包大小与索引不一致")
			}
			if err := VerifyPackageFile(path, candidates[i].Size, candidates[i].SHA256); err != nil {
				return nil, err
			}
		}
		return candidates, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(entries) > 1000 {
		return nil, errors.New("本地更新目录条目过多")
	}
	var candidates []plugin.UpdateCandidate
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".mterm-plugin") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		parsed, err := ReadPackage(path, item.Manifest.Target, item.PinnedPublisherKey)
		if err != nil {
			continue
		}
		if parsed.Preview.ID != item.ID {
			continue
		}
		candidates = append(candidates, plugin.UpdateCandidate{
			PluginID: item.ID, Version: parsed.Preview.Version, Channel: parsed.Preview.Update.Channel,
			Notes: parsed.Preview.Description, APIVersion: parsed.Preview.APIVersion, Target: parsed.Preview.Target,
			File: entry.Name(), Size: fileSize(path), SHA256: parsed.PackageDigest,
			Signature: "embedded-package", Source: "local-directory",
		})
	}
	return candidates, nil
}

func (p *localDirectoryProvider) Fetch(ctx context.Context, item plugin.Installation, candidate plugin.UpdateCandidate, dst io.Writer, progress func(int64, int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := p.directory(item)
	if err != nil {
		return err
	}
	if !safeMarketRelativePath(candidate.File) {
		return errors.New("本地更新包路径无效")
	}
	path, err := safeJoin(dir, candidate.File)
	if err != nil {
		return err
	}
	if err := ensureNoSymlinkPath(dir, path); err != nil {
		return err
	}
	if err := VerifyPackageFile(path, candidate.Size, candidate.SHA256); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	written, err := copyWithProgress(dst, f, candidate.Size, progress)
	if err != nil {
		return err
	}
	if written != candidate.Size {
		return errors.New("本地更新包大小与候选不一致")
	}
	return nil
}

type callbackUpdateProvider struct{ manager *Manager }

func (p *callbackUpdateProvider) callbackProcess(ctx context.Context, item plugin.Installation) (*PluginProcess, bool, error) {
	alive := p.manager.isProcessAlive(item.ID)
	proc, err := p.manager.ensureProcessForUpdate(ctx, item)
	if err != nil {
		return nil, false, err
	}
	return proc, !alive, nil
}

func (p *callbackUpdateProvider) Check(ctx context.Context, item plugin.Installation) ([]plugin.UpdateCandidate, error) {
	proc, temporary, err := p.callbackProcess(ctx, item)
	if err != nil {
		return nil, err
	}
	if temporary {
		defer func() { _ = p.manager.stopProcess(context.Background(), item.ID) }()
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	operationID := "chk_" + randomID(8)
	raw, err := proc.Call(callCtx, pluginapi.MethodUpdateCheck, pluginapi.UpdateCheckRequest{
		OperationID: operationID, PluginID: item.ID, InstalledVersion: item.ActiveVersion, Channel: item.Manifest.Update.Channel,
		TargetOS: strings.Split(item.Manifest.Target, "-")[0], TargetArch: strings.Split(item.Manifest.Target, "-")[1],
		HostVersion: p.manager.config.HostVersion, APIProtocol: pluginapi.Version,
		AllowPrerelease: item.Manifest.Update.Channel == "beta",
	})
	if err != nil {
		p.cancelOperation(proc, operationID)
		return nil, err
	}
	if len(raw) > pluginapi.MaxFrameBytes {
		return nil, errors.New("插件更新检查响应超过上限")
	}
	var result pluginapi.UpdateCheckResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, errors.New("插件更新检查返回无效结果")
	}
	if len(result.Releases) > 200 {
		return nil, errors.New("插件更新检查返回的发布数量超过上限")
	}
	var index plugin.UpdateIndex
	index.SchemaVersion = plugin.UpdateSchema
	index.PluginID = item.ID
	for _, release := range result.Releases {
		if release.PluginID != "" && release.PluginID != item.ID {
			return nil, errors.New("插件更新回调返回了其他插件 ID")
		}
		converted := plugin.UpdateRelease{
			Version: release.Version, Channel: release.Channel, PublishedAt: release.PublishedAt,
			MinHostVersion: release.MinHostVersion, Notes: release.Notes, ManifestDigest: release.ManifestDigest,
		}
		for _, artifact := range release.Artifacts {
			converted.Artifacts = append(converted.Artifacts, plugin.UpdateArtifact{
				Target: artifact.Target, Size: artifact.Size, SHA256: artifact.SHA256,
				Signature: artifact.Signature,
			})
		}
		index.Releases = append(index.Releases, converted)
	}
	// Callback candidates are fetched through RPC, not direct URLs.
	for i := range index.Releases {
		for j := range index.Releases[i].Artifacts {
			index.Releases[i].Artifacts[j].URL = "https://plugin-callback.invalid/package"
		}
	}
	if err := validateUpdateIndex(item, index, false, false); err != nil {
		return nil, err
	}
	candidates := candidatesFromIndex(item, index)
	for i := range candidates {
		candidates[i].Source = "plugin-callback"
		candidates[i].URL = ""
		candidates[i].File = ""
	}
	return candidates, nil
}

func (p *callbackUpdateProvider) Fetch(ctx context.Context, item plugin.Installation, candidate plugin.UpdateCandidate, dst io.Writer, progress func(int64, int64)) error {
	if candidate.Size <= 0 || candidate.Size > maxPackageBytes {
		return errors.New("回调更新包大小无效")
	}
	if !validSHA256(candidate.SHA256) {
		return errors.New("回调更新包缺少合法 SHA-256")
	}
	proc, temporary, err := p.callbackProcess(ctx, item)
	if err != nil {
		return err
	}
	if temporary {
		defer func() { _ = p.manager.stopProcess(context.Background(), item.ID) }()
	}
	operationID := "upd_" + randomID(8)
	release := pluginapi.UpdateRelease{
		PluginID: item.ID, Version: candidate.Version, Channel: candidate.Channel,
		PublishedAt: candidate.PublishedAt.Format(time.RFC3339), MinHostVersion: candidate.MinHostVersion,
		Notes: candidate.Notes, ManifestDigest: candidate.ManifestDigest,
		Artifacts: []pluginapi.UpdateArtifact{{Target: candidate.Target, Size: candidate.Size, SHA256: candidate.SHA256, Signature: candidate.Signature}},
	}
	artifact := release.Artifacts[0]
	var offset int64
	h := sha256.New()
	hashWriter := io.MultiWriter(dst, h)
	maxChunks := 4096
	for chunk := 0; chunk < maxChunks; chunk++ {
		if err := ctx.Err(); err != nil {
			p.cancelOperation(proc, operationID)
			return err
		}
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		raw, err := proc.Call(callCtx, pluginapi.MethodUpdateFetch, pluginapi.UpdateFetchRequest{
			OperationID: operationID, Release: release, Artifact: artifact, Offset: offset,
		})
		cancel()
		if err != nil {
			p.cancelOperation(proc, operationID)
			return err
		}
		if len(raw) > pluginapi.MaxUpdateChunk*2+4096 {
			p.cancelOperation(proc, operationID)
			return errors.New("插件更新回调响应超过上限")
		}
		var result pluginapi.UpdateFetchResult
		if err := json.Unmarshal(raw, &result); err != nil {
			p.cancelOperation(proc, operationID)
			return errors.New("解析插件更新回调块失败")
		}
		if len(result.Data) > pluginapi.MaxUpdateChunk {
			p.cancelOperation(proc, operationID)
			return errors.New("插件更新回调块超过上限")
		}
		if offset+int64(len(result.Data)) > candidate.Size {
			p.cancelOperation(proc, operationID)
			return errors.New("插件更新回调超过候选大小")
		}
		if len(result.Data) > 0 {
			if _, err := hashWriter.Write(result.Data); err != nil {
				p.cancelOperation(proc, operationID)
				return err
			}
			offset += int64(len(result.Data))
			if progress != nil {
				progress(offset, candidate.Size)
			}
		}
		if result.Done {
			if offset != candidate.Size {
				p.cancelOperation(proc, operationID)
				return errors.New("插件更新回调结束但大小不匹配")
			}
			if hex.EncodeToString(h.Sum(nil)) != normalizeSHA256(candidate.SHA256) {
				p.cancelOperation(proc, operationID)
				return errors.New("插件更新回调内容 SHA-256 不匹配")
			}
			return nil
		}
		if result.NextOffset <= 0 && len(result.Data) == 0 || result.NextOffset != offset {
			p.cancelOperation(proc, operationID)
			return errors.New("插件更新回调进度无效")
		}
	}
	p.cancelOperation(proc, operationID)
	return errors.New("插件更新回调块数量超过上限")
}

func (p *callbackUpdateProvider) cancelOperation(proc *PluginProcess, operationID string) {
	if proc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _ = proc.Call(ctx, pluginapi.MethodUpdateCancel, pluginapi.UpdateCancelRequest{OperationID: operationID})
}

func (p *Manager) doHTTPSWithHeaders(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64) ([]byte, error) {
	target, err := validateHTTPSURL(rawURL, true)
	if err != nil {
		return nil, err
	}
	body, _, err := p.doHTTPS(ctx, "GET", target, headers, maxBytes)
	return body, err
}
