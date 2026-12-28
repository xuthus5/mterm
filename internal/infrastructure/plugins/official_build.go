package plugins

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"mterm/internal/domain/plugin"
)

// OfficialModuleSpec describes one independent official plugin module. The
// module is compiled as its own executable and is never linked into mterm.
type OfficialModuleSpec struct {
	Dir             string
	BuildPackage    string
	BinaryName      string
	PackagePrefix   string
	UpdateIndexFile string
}

// DefaultOfficialModules returns the official examples shipped by this
// repository. Paths are relative to the repository root when repoRoot is
// empty.
func DefaultOfficialModules(repoRoot string) []OfficialModuleSpec {
	join := func(parts ...string) string {
		if strings.TrimSpace(repoRoot) == "" {
			return filepath.Join(parts...)
		}
		return filepath.Join(append([]string{repoRoot}, parts...)...)
	}
	return []OfficialModuleSpec{
		{
			Dir: join("plugins", "k8s"), BuildPackage: "./cmd/mterm-plugin-k8s",
			BinaryName: "mterm-plugin-k8s", PackagePrefix: "mterm-plugin-k8s",
			UpdateIndexFile: "plugin-k8s-index.json",
		},
		{
			Dir: join("plugins", "system-monitor"), BuildPackage: "./cmd/mterm-plugin-system-monitor",
			BinaryName: "mterm-plugin-system-monitor", PackagePrefix: "mterm-plugin-system-monitor",
			UpdateIndexFile: "plugin-system-monitor-index.json",
		},
	}
}

// OfficialBuildConfig controls a reproducible official plugin distribution.
type OfficialBuildConfig struct {
	RepoRoot             string
	Targets              []string
	OutputDir            string
	ResourceRoot         string
	AssetBaseURL         string
	PublisherPrivateKey  string
	MarketPrivateKey     string
	ExpectedPublisherKey string
	ExpectedMarketKey    string
	GeneratedAt          time.Time
	GoBinary             string
	Modules              []OfficialModuleSpec
}

// OfficialBuiltPackage is one signed, target-specific plugin archive.
type OfficialBuiltPackage struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Target          string   `json:"target"`
	PackagePath     string   `json:"packagePath"`
	FileName        string   `json:"fileName"`
	SHA256          string   `json:"sha256"`
	Size            int64    `json:"size"`
	PublisherKey    string   `json:"publisherKey"`
	Channel         string   `json:"channel,omitempty"`
	MinHostVersion  string   `json:"minHostVersion,omitempty"`
	Description     string   `json:"description,omitempty"`
	Category        string   `json:"category,omitempty"`
	Publisher       string   `json:"publisher,omitempty"`
	Homepage        string   `json:"homepage,omitempty"`
	Permissions     []string `json:"permissions,omitempty"`
	UpdateIndexFile string   `json:"updateIndexFile"`
}

// OfficialDistribution summarizes generated packages, indexes and their
// release-ready flat staging directory.
type OfficialDistribution struct {
	Packages        []OfficialBuiltPackage `json:"packages"`
	UpdateIndexes   map[string]string      `json:"updateIndexes"`
	MarketIndex     string                 `json:"marketIndex"`
	PluginAssetsDir string                 `json:"pluginAssetsDir"`
	SummaryPath     string                 `json:"summaryPath"`
	ResourceRoot    string                 `json:"resourceRoot,omitempty"`
}

var officialTargetOrder = []string{
	"linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64", "darwin-amd64", "darwin-arm64",
}

// AllOfficialTargets returns the supported target platforms in stable order.
func AllOfficialTargets() []string { return append([]string(nil), officialTargetOrder...) }

// BuildOfficialDistribution cross-compiles every official module for every
// requested target, rewrites each Manifest for that target, signs each package
// with the official plugin publisher key, verifies the resulting package, and
// writes per-plugin update indexes plus a separately signed market index.
func BuildOfficialDistribution(ctx context.Context, cfg OfficialBuildConfig) (OfficialDistribution, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return OfficialDistribution{}, err
	}
	repoRoot := strings.TrimSpace(cfg.RepoRoot)
	if repoRoot == "" {
		var err error
		repoRoot, err = os.Getwd()
		if err != nil {
			return OfficialDistribution{}, err
		}
	}
	repoRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return OfficialDistribution{}, err
	}
	targets := append([]string(nil), cfg.Targets...)
	if len(targets) == 0 {
		targets = AllOfficialTargets()
	}
	seenTargets := map[string]bool{}
	for _, target := range targets {
		if !supportedPluginTargets[target] {
			return OfficialDistribution{}, fmt.Errorf("不支持的插件目标平台: %s", target)
		}
		if seenTargets[target] {
			return OfficialDistribution{}, fmt.Errorf("插件目标平台重复: %s", target)
		}
		seenTargets[target] = true
	}
	outputDir := strings.TrimSpace(cfg.OutputDir)
	if outputDir == "" {
		outputDir = filepath.Join(repoRoot, "dist", "official-plugins")
	} else if !filepath.IsAbs(outputDir) {
		outputDir = filepath.Join(repoRoot, outputDir)
	}
	outputDir = filepath.Clean(outputDir)
	resourceRoot := strings.TrimSpace(cfg.ResourceRoot)
	if resourceRoot != "" && !filepath.IsAbs(resourceRoot) {
		resourceRoot = filepath.Join(repoRoot, resourceRoot)
	}
	assetBase, err := validateHTTPSURL(cfg.AssetBaseURL, false)
	if err != nil {
		return OfficialDistribution{}, fmt.Errorf("插件发布资产 URL 无效: %w", err)
	}
	assetBase = strings.TrimRight(assetBase, "/")

	expectedPublisher := strings.TrimSpace(cfg.ExpectedPublisherKey)
	if expectedPublisher == "" {
		expectedPublisher = OfficialPublisherKey
	}
	expectedMarket := strings.TrimSpace(cfg.ExpectedMarketKey)
	if expectedMarket == "" {
		expectedMarket = OfficialMarketKey
	}
	publisherPriv, err := officialPrivateKey(cfg.PublisherPrivateKey, expectedPublisher, "官方插件发布者")
	if err != nil {
		return OfficialDistribution{}, err
	}
	if _, err := officialPrivateKey(cfg.MarketPrivateKey, expectedMarket, "官方市场索引"); err != nil {
		return OfficialDistribution{}, err
	}

	modules := cfg.Modules
	if len(modules) == 0 {
		modules = DefaultOfficialModules(repoRoot)
	}
	for i := range modules {
		mod := &modules[i]
		if strings.TrimSpace(mod.Dir) == "" || strings.TrimSpace(mod.BuildPackage) == "" ||
			strings.TrimSpace(mod.BinaryName) == "" || strings.TrimSpace(mod.PackagePrefix) == "" {
			return OfficialDistribution{}, errors.New("官方插件模块配置不完整")
		}
		if !filepath.IsAbs(mod.Dir) {
			mod.Dir = filepath.Join(repoRoot, mod.Dir)
		}
		mod.Dir = filepath.Clean(mod.Dir)
		if strings.ContainsAny(mod.BinaryName, `/\`) || strings.ContainsAny(mod.PackagePrefix, `/\`) {
			return OfficialDistribution{}, errors.New("官方插件模块二进制名称无效")
		}
		if !safeMarketRelativePath(mod.UpdateIndexFile) || strings.Contains(mod.UpdateIndexFile, "/") ||
			!strings.HasSuffix(strings.ToLower(mod.UpdateIndexFile), ".json") {
			return OfficialDistribution{}, fmt.Errorf("官方插件更新索引名称无效: %s", mod.UpdateIndexFile)
		}
	}

	generatedAt := cfg.GeneratedAt
	if generatedAt.IsZero() {
		generatedAt = time.Now().UTC()
	} else {
		generatedAt = generatedAt.UTC()
	}
	goBinary := strings.TrimSpace(cfg.GoBinary)
	if goBinary == "" {
		goBinary = "go"
	}
	for _, sub := range []string{"packages", "indexes", "plugin-assets", ".staging"} {
		if err := os.RemoveAll(filepath.Join(outputDir, sub)); err != nil {
			return OfficialDistribution{}, err
		}
	}
	for _, dir := range []string{outputDir, filepath.Join(outputDir, "packages"), filepath.Join(outputDir, "indexes"), filepath.Join(outputDir, "plugin-assets"), filepath.Join(outputDir, ".staging")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return OfficialDistribution{}, err
		}
	}
	if resourceRoot != "" {
		for _, target := range targets {
			if err := os.RemoveAll(filepath.Join(resourceRoot, target, "plugins", "official", target)); err != nil {
				return OfficialDistribution{}, err
			}
		}
	}
	defer os.RemoveAll(filepath.Join(outputDir, ".staging"))

	result := OfficialDistribution{
		UpdateIndexes:   map[string]string{},
		PluginAssetsDir: filepath.Join(outputDir, "plugin-assets"),
		ResourceRoot:    resourceRoot,
	}
	byModule := make([][]OfficialBuiltPackage, len(modules))
	for _, target := range targets {
		targetPackages := filepath.Join(outputDir, "packages", target)
		if err := os.MkdirAll(targetPackages, 0o755); err != nil {
			return OfficialDistribution{}, err
		}
		for i, mod := range modules {
			if err := ctx.Err(); err != nil {
				return OfficialDistribution{}, err
			}
			built, err := buildOfficialPackage(ctx, outputDir, resourceRoot, target, goBinary, expectedPublisher, publisherPriv, mod)
			if err != nil {
				return OfficialDistribution{}, err
			}
			byModule[i] = append(byModule[i], built)
			result.Packages = append(result.Packages, built)
		}
	}

	marketEntries := make([]plugin.MarketEntry, 0, len(modules))
	for i, mod := range modules {
		packages := byModule[i]
		if len(packages) == 0 {
			continue
		}
		releases, entry, err := officialModuleIndexes(targets, assetBase, expectedPublisher, packages, generatedAt)
		if err != nil {
			return OfficialDistribution{}, err
		}
		index := plugin.UpdateIndex{
			SchemaVersion: plugin.UpdateSchema, PluginID: packages[0].ID, Releases: releases,
		}
		indexRaw, err := json.MarshalIndent(index, "", "  ")
		if err != nil {
			return OfficialDistribution{}, err
		}
		indexRaw = append(indexRaw, '\n')
		indexPath := filepath.Join(outputDir, "indexes", mod.UpdateIndexFile)
		if err := os.WriteFile(indexPath, indexRaw, 0o644); err != nil {
			return OfficialDistribution{}, err
		}
		if err := os.WriteFile(filepath.Join(outputDir, "plugin-assets", mod.UpdateIndexFile), indexRaw, 0o644); err != nil {
			return OfficialDistribution{}, err
		}
		result.UpdateIndexes[packages[0].ID] = indexPath
		marketEntries = append(marketEntries, entry)
	}

	marketIndex := plugin.MarketIndex{
		SchemaVersion: plugin.MarketSchema, SourceID: "official",
		GeneratedAt: generatedAt.Format(time.RFC3339), Entries: marketEntries,
	}
	signedMarket, err := SignMarketIndex(marketIndex, cfg.MarketPrivateKey)
	if err != nil {
		return OfficialDistribution{}, fmt.Errorf("签名官方市场索引: %w", err)
	}
	marketPath := filepath.Join(outputDir, "indexes", "plugin-market-index.json")
	if err := os.WriteFile(marketPath, append(signedMarket, '\n'), 0o644); err != nil {
		return OfficialDistribution{}, err
	}
	if err := os.WriteFile(filepath.Join(outputDir, "plugin-assets", "plugin-market-index.json"), append(signedMarket, '\n'), 0o644); err != nil {
		return OfficialDistribution{}, err
	}
	result.MarketIndex = marketPath

	summaryRaw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return OfficialDistribution{}, err
	}
	summaryPath := filepath.Join(outputDir, "official-plugins.json")
	if err := os.WriteFile(summaryPath, append(summaryRaw, '\n'), 0o644); err != nil {
		return OfficialDistribution{}, err
	}
	result.SummaryPath = summaryPath
	return result, nil
}

func buildOfficialPackage(
	ctx context.Context,
	outputDir, resourceRoot, target, goBinary, expectedPublisher string,
	publisherPriv ed25519.PrivateKey,
	mod OfficialModuleSpec,
) (OfficialBuiltPackage, error) {
	info, err := os.Stat(filepath.Join(mod.Dir, "manifest.json"))
	if err != nil || !info.Mode().IsRegular() {
		return OfficialBuiltPackage{}, fmt.Errorf("官方插件模块缺少 Manifest: %s", mod.Dir)
	}
	stageRoot := filepath.Join(outputDir, ".staging", target, mod.PackagePrefix)
	if err := os.RemoveAll(stageRoot); err != nil {
		return OfficialBuiltPackage{}, err
	}
	if err := os.MkdirAll(filepath.Join(stageRoot, "package"), 0o700); err != nil {
		return OfficialBuiltPackage{}, err
	}
	goos, goarch, ok := strings.Cut(target, "-")
	if !ok {
		return OfficialBuiltPackage{}, fmt.Errorf("插件目标平台无效: %s", target)
	}
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	binaryPath := filepath.Join(stageRoot, mod.BinaryName+ext)
	cmd := exec.CommandContext(ctx, goBinary, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", binaryPath, mod.BuildPackage)
	cmd.Dir = mod.Dir
	cmd.Env = officialBuildEnv(goos, goarch)
	if output, buildErr := cmd.CombinedOutput(); buildErr != nil {
		return OfficialBuiltPackage{}, fmt.Errorf("构建官方插件 %s (%s): %w: %s", mod.BinaryName, target, buildErr, boundedText(string(output), 2048))
	}
	packageDir := filepath.Join(stageRoot, "package")
	if err := StagePluginDirectory(mod.Dir, mod.BinaryName, target, binaryPath, packageDir); err != nil {
		return OfficialBuiltPackage{}, err
	}
	manifestRaw, err := os.ReadFile(filepath.Join(packageDir, "manifest.json"))
	if err != nil {
		return OfficialBuiltPackage{}, err
	}
	manifest, err := plugin.DecodeManifest(manifestRaw)
	if err != nil {
		return OfficialBuiltPackage{}, err
	}
	pkgName := fmt.Sprintf("%s-%s-%s.mterm-plugin", mod.PackagePrefix, manifest.Version, target)
	pkgPath := filepath.Join(outputDir, "packages", target, pkgName)
	if err := SignPackageDirectory(packageDir, pkgPath, base64.StdEncoding.EncodeToString(publisherPriv)); err != nil {
		return OfficialBuiltPackage{}, fmt.Errorf("签名官方插件包 %s: %w", manifest.ID, err)
	}
	parsed, err := ReadPackage(pkgPath, target, expectedPublisher)
	if err != nil {
		return OfficialBuiltPackage{}, fmt.Errorf("校验官方插件包 %s: %w", manifest.ID, err)
	}
	if parsed.Preview.ID != manifest.ID || parsed.Preview.Version != manifest.Version || parsed.Preview.Target != target {
		return OfficialBuiltPackage{}, errors.New("官方插件包身份校验失败")
	}
	digest, err := fileDigest(pkgPath)
	if err != nil {
		return OfficialBuiltPackage{}, err
	}
	size := fileSize(pkgPath)
	if size <= 0 || size > maxPackageBytes {
		return OfficialBuiltPackage{}, errors.New("官方插件包大小无效")
	}
	if resourceRoot != "" {
		resourceDir := filepath.Join(resourceRoot, target, "plugins", "official", target)
		if err := os.MkdirAll(resourceDir, 0o755); err != nil {
			return OfficialBuiltPackage{}, err
		}
		if err := copyFileForPackage(pkgPath, filepath.Join(resourceDir, pkgName), 0o644); err != nil {
			return OfficialBuiltPackage{}, err
		}
	}
	if err := copyFileForPackage(pkgPath, filepath.Join(outputDir, "plugin-assets", pkgName), 0o644); err != nil {
		return OfficialBuiltPackage{}, err
	}
	return OfficialBuiltPackage{
		ID: parsed.Preview.ID, Name: parsed.Preview.Name, Version: parsed.Preview.Version,
		Target: target, PackagePath: pkgPath, FileName: pkgName, SHA256: digest, Size: size,
		PublisherKey: parsed.PublisherKey, Channel: parsed.Preview.Update.Channel,
		MinHostVersion: parsed.Preview.MinHostVersion, Description: parsed.Preview.Description,
		Category: parsed.Preview.Category, Publisher: parsed.Preview.Publisher, Homepage: parsed.Preview.Homepage,
		Permissions: append([]string(nil), parsed.Preview.Permissions...), UpdateIndexFile: mod.UpdateIndexFile,
	}, nil
}

func officialBuildEnv(goos, goarch string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+3)
	for _, item := range base {
		key, _, _ := strings.Cut(item, "=")
		if strings.EqualFold(key, "MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY") ||
			strings.EqualFold(key, "MTERM_OFFICIAL_MARKET_PRIVATE_KEY") ||
			strings.EqualFold(key, "MYGO_UPDATER_PRIVATE_KEY") ||
			strings.EqualFold(key, "GITHUB_TOKEN") {
			continue
		}
		out = append(out, item)
	}
	return append(out, "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
}

func officialModuleIndexes(
	targets []string,
	assetBase, expectedPublisher string,
	packages []OfficialBuiltPackage,
	generatedAt time.Time,
) ([]plugin.UpdateRelease, plugin.MarketEntry, error) {
	if len(packages) == 0 {
		return nil, plugin.MarketEntry{}, errors.New("官方插件索引缺少包")
	}
	first := packages[0]
	versionGroups := map[string][]OfficialBuiltPackage{}
	versionList := make([]string, 0, 2)
	for _, item := range packages {
		if item.ID != first.ID {
			return nil, plugin.MarketEntry{}, errors.New("官方插件索引包含不同插件")
		}
		if _, exists := versionGroups[item.Version]; !exists {
			versionList = append(versionList, item.Version)
		}
		versionGroups[item.Version] = append(versionGroups[item.Version], item)
	}
	sort.SliceStable(versionList, func(i, j int) bool { return plugin.CompareVersions(versionList[i], versionList[j]) > 0 })
	releases := make([]plugin.UpdateRelease, 0, len(versionList))
	targetOrder := map[string]int{}
	for i, target := range targets {
		targetOrder[target] = i
	}
	for _, version := range versionList {
		items := versionGroups[version]
		sort.SliceStable(items, func(i, j int) bool { return targetOrder[items[i].Target] < targetOrder[items[j].Target] })
		release := plugin.UpdateRelease{
			Version: version, Channel: items[0].Channel, PublishedAt: generatedAt.Format(time.RFC3339),
			MinHostVersion: items[0].MinHostVersion, APIVersion: plugin.APIVersion,
			Notes: boundedText(items[0].Description, 32<<10),
		}
		if release.Channel == "" {
			release.Channel = "stable"
		}
		for _, item := range items {
			release.Artifacts = append(release.Artifacts, plugin.UpdateArtifact{
				Target: item.Target, URL: assetBase + "/" + url.PathEscape(item.FileName),
				Size: item.Size, SHA256: "sha256:" + item.SHA256, Signature: "embedded-package",
			})
		}
		releases = append(releases, release)
	}
	highest := versionGroups[versionList[0]]
	sort.SliceStable(highest, func(i, j int) bool { return targetOrder[highest[i].Target] < targetOrder[highest[j].Target] })
	entry := plugin.MarketEntry{
		ID: first.ID, Name: first.Name, Version: first.Version, Summary: boundedText(first.Description, 500),
		Publisher: first.Publisher, PublisherKey: expectedPublisher, Category: first.Category, Homepage: first.Homepage,
		Permissions: append([]string(nil), first.Permissions...), Notes: boundedText(first.Description, 500),
		Verified: true,
	}
	for _, item := range highest {
		entry.Targets = append(entry.Targets, item.Target)
		entry.Artifacts = append(entry.Artifacts, plugin.MarketArtifact{
			Target: item.Target, URL: assetBase + "/" + url.PathEscape(item.FileName),
			Size: item.Size, SHA256: "sha256:" + item.SHA256,
		})
	}
	return releases, entry, nil
}

func officialPrivateKey(encoded, expectedPublic, label string) (ed25519.PrivateKey, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, fmt.Errorf("缺少%s私钥", label)
	}
	key, err := decodePrivateKey(encoded)
	if err != nil {
		return nil, fmt.Errorf("%s格式无效", label)
	}
	derived := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	if strings.TrimSpace(expectedPublic) != "" && derived != strings.TrimSpace(expectedPublic) {
		return nil, fmt.Errorf("%s与主程序内置公钥不匹配", label)
	}
	return key, nil
}
