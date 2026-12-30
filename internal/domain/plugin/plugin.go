// Package plugin defines the pure domain model and rules for runtime plugins.
package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	SchemaVersion    = 1
	APIVersion       = "mterm.plugin/v1"
	APIMajorVersion  = 1
	UpdateAPIVersion = "mterm.plugin-update/v1"
	UpdateSchema     = 1
	MarketSchema     = 1
)

const (
	ActivationLazy       = "lazy"
	ActivationBackground = "background"
)

const (
	EntrySessionToolbar = "session.toolbar"
	SurfaceSessionDock  = "session.dock"
	SurfaceMenu         = "menu"
	SurfaceWindow       = "window"
	ScopeApplication    = "application"
	ScopeSession        = "current-session"
)

const (
	PermissionHostsRead             = "hosts:read"
	PermissionSessionContext        = "session:context"
	PermissionSessionSystemRead     = "session:system-read"
	PermissionSessionK8sRead        = "session:k8s-read"
	PermissionSessionTerminalInsert = "session:terminal-insert"
	PermissionSSHExecute            = "ssh:execute"
	PermissionSFTPRead              = "sftp:read"
	PermissionSFTPWrite             = "sftp:write"
	PermissionTunnelsManage         = "tunnels:manage"
	PermissionStorageSelf           = "storage:self"
	PermissionSecretsSelf           = "secrets:self"
	PermissionNotifications         = "notifications"
	PermissionClipboardWrite        = "clipboard:write"
	PermissionLinksOpen             = "links:open"
	PermissionFilesSelectedRead     = "files:selected-read"
	PermissionSystemRead            = "system:read"
	PermissionNetwork               = "network"
	PermissionExternalAction        = "external-action:request"
)

const (
	PermissionRiskLow      = "low"
	PermissionRiskElevated = "elevated"
	PermissionRiskHigh     = "high"
)

// PermissionInfo is the stable, user-facing description of one capability.
// It is owned by the host; plugins cannot override labels or risk levels.
type PermissionInfo struct {
	Name         string `json:"name"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	Risk         string `json:"risk"`
	HostEnforced bool   `json:"hostEnforced"`
}

var permissionCatalog = []PermissionInfo{
	{PermissionHostsRead, "读取主机摘要", "读取已保存主机的名称、地址、端口、用户和分组；不包含密码、私钥或口令。", PermissionRiskLow, true},
	{PermissionSessionContext, "读取当前会话上下文", "读取插件入口显式传入的当前会话标题、主机名称和连接状态；不读取终端缓冲区。", PermissionRiskLow, true},
	{PermissionSessionSystemRead, "读取当前远端会话系统指标", "仅访问当前已连接 SSH 会话绑定的远端主机，由主程序使用固定只读探针采集 CPU、内存、磁盘、网络与进程摘要；不执行插件提供的命令。", PermissionRiskElevated, true},
	{PermissionSessionK8sRead, "读取当前远端会话 Kubernetes 资源", "仅访问当前已连接 SSH 会话绑定的远端主机，由主程序按固定只读白名单调用远端 kubectl 查询资源、详情和有限日志；不访问 Secret，不执行任意命令或写操作。", PermissionRiskElevated, true},
	{PermissionSessionTerminalInsert, "向当前会话终端填入建议命令", "仅在用户点击插件按钮时，将不含换行和控制字符的建议命令文本填入当前插件会话绑定的终端；不会自动回车、不会自动执行命令，也不会读取终端内容。", PermissionRiskElevated, true},
	{PermissionSSHExecute, "执行远端命令", "通过主程序策略、审批和审计执行远端命令。", PermissionRiskHigh, true},
	{PermissionSFTPRead, "读取远端文件", "通过主程序 SFTP 服务和审计读取远端路径。", PermissionRiskElevated, true},
	{PermissionSFTPWrite, "写入远端文件", "通过主程序策略、审批和审计写入或删除远端文件。", PermissionRiskHigh, true},
	{PermissionTunnelsManage, "管理隧道", "通过主程序确认、监听暴露提示和审计启动或停止隧道。", PermissionRiskHigh, true},
	{PermissionStorageSelf, "保存插件配置", "仅读写本插件在 plugin_state 中的非敏感配置与状态。", PermissionRiskLow, true},
	{PermissionSecretsSelf, "保存插件私有密钥", "仅读写 plugin#<插件ID># 命名空间的凭据，不能读取主机或应用密钥。", PermissionRiskElevated, true},
	{PermissionNotifications, "显示通知", "显示明确标注插件来源的普通通知，不能伪造系统确认框。", PermissionRiskLow, true},
	{PermissionClipboardWrite, "写入剪贴板", "仅允许用户触发的插件动作写入剪贴板。", PermissionRiskElevated, true},
	{PermissionLinksOpen, "打开外部链接", "仅允许用户点击后由系统浏览器打开 http/https 链接。", PermissionRiskElevated, true},
	{PermissionFilesSelectedRead, "读取用户选择的文件", "仅读取用户显式选择的本地文件，不允许后台目录遍历。", PermissionRiskElevated, false},
	{PermissionSystemRead, "读取本机资源指标", "披露插件会读取本机 CPU、内存、磁盘、网络与进程摘要。", PermissionRiskElevated, false},
	{PermissionNetwork, "访问外部网络", "披露插件会连接外部网络；首版进程模型不构成强网络沙箱。", PermissionRiskElevated, false},
	{PermissionExternalAction, "请求外部动作审批", "向主程序提交动作摘要，由主程序审批、审计并发放一次性 lease。", PermissionRiskHigh, true},
}

var permissionByName = func() map[string]PermissionInfo {
	out := make(map[string]PermissionInfo, len(permissionCatalog))
	for _, item := range permissionCatalog {
		out[item.Name] = item
	}
	return out
}()

var (
	validID      = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)+$`)
	validTarget  = regexp.MustCompile(`^(linux|windows|darwin)-(amd64|arm64)$`)
	validChannel = map[string]bool{"stable": true, "beta": true}
)

const (
	MaxManifestBytes    = 1 << 20
	MaxNameRunes        = 80
	MaxPublisherRunes   = 80
	MaxDescriptionRunes = 1000
	MaxLicenseRunes     = 64
	MaxEntries          = 16
	MaxPermissions      = 32
	MaxBinaryPathBytes  = 512
)

type Manifest struct {
	SchemaVersion  int            `json:"schemaVersion"`
	APIVersion     string         `json:"apiVersion"`
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Version        string         `json:"version"`
	Description    string         `json:"description,omitempty"`
	Publisher      string         `json:"publisher,omitempty"`
	License        string         `json:"license,omitempty"`
	Homepage       string         `json:"homepage,omitempty"`
	Category       string         `json:"category,omitempty"`
	MinHostVersion string         `json:"minHostVersion,omitempty"`
	Target         string         `json:"target"`
	Runtime        RuntimeSpec    `json:"runtime"`
	Permissions    []string       `json:"permissions,omitempty"`
	Entries        []Entry        `json:"entries,omitempty"`
	Config         *ConfigSpec    `json:"config,omitempty"`
	Update         UpdateSpec     `json:"update"`
	Resources      ResourceLimits `json:"resources,omitempty"`
}

type RuntimeSpec struct {
	Binary          string `json:"binary"`
	Activation      string `json:"activation"`
	HealthTimeoutMs int    `json:"healthTimeoutMs,omitempty"`
}

type Entry struct {
	ID       string `json:"id"`
	Location string `json:"location"`
	Label    string `json:"label"`
	Icon     string `json:"icon,omitempty"`
	Surface  string `json:"surface"`
	Scope    string `json:"scope"`
	Priority int    `json:"priority,omitempty"`
}

type ConfigSpec struct {
	Schema string `json:"schema"`
}

type UpdateSpec struct {
	APIVersion       string `json:"apiVersion"`
	Provider         string `json:"provider"`
	URL              string `json:"url,omitempty"`
	GitHub           string `json:"github,omitempty"`
	TagPrefix        string `json:"tagPrefix,omitempty"`
	AssetPattern     string `json:"assetPattern,omitempty"`
	Channel          string `json:"channel"`
	AutomaticChecks  bool   `json:"automaticChecks,omitempty"`
	AutomaticInstall bool   `json:"automaticInstall,omitempty"`
}

type ResourceLimits struct {
	MaxLogBytes      int `json:"maxLogBytes,omitempty"`
	MaxInflight      int `json:"maxInflight,omitempty"`
	RequestTimeoutMs int `json:"requestTimeoutMs,omitempty"`
}

func (r ResourceLimits) Normalized() ResourceLimits {
	if r.MaxLogBytes <= 0 || r.MaxLogBytes > 4<<20 {
		r.MaxLogBytes = 256 << 10
	}
	if r.MaxInflight <= 0 || r.MaxInflight > 64 {
		r.MaxInflight = 8
	}
	if r.RequestTimeoutMs <= 0 || r.RequestTimeoutMs > 120000 {
		r.RequestTimeoutMs = 30000
	}
	return r
}

type PermissionGrant struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Granted     bool   `json:"granted"`
}

type TrustLevel string

const (
	TrustOfficial           TrustLevel = "official"
	TrustOfficialMarket     TrustLevel = "official-market"
	TrustThirdParty         TrustLevel = "third-party"
	TrustThirdPartyVerified TrustLevel = "third-party-verified"
)

func (t TrustLevel) Label() string {
	switch t {
	case TrustOfficial:
		return "内置官方"
	case TrustOfficialMarket:
		return "官方市场"
	case TrustThirdPartyVerified:
		return "第三方已验证"
	case TrustThirdParty:
		return "第三方自签名"
	default:
		return "未知来源"
	}
}

func (t TrustLevel) Official() bool {
	return t == TrustOfficial || t == TrustOfficialMarket
}

const (
	InstallMismatchPublisherKey = "publisher-key"
	InstallMismatchSource       = "source"
)

// InstallMismatch describes a non-fatal trust-anchor inconsistency that can
// only be overridden by an explicit user confirmation. Package self-integrity
// failures (digest, manifest or primary signature) are never represented here.
type InstallMismatch struct {
	Kind                string `json:"kind"`
	Message             string `json:"message"`
	Expected            string `json:"expected,omitempty"`
	Actual              string `json:"actual,omitempty"`
	ExpectedFingerprint string `json:"expectedFingerprint,omitempty"`
	ActualFingerprint   string `json:"actualFingerprint,omitempty"`
}

type Installation struct {
	ID                        string            `json:"id"`
	Name                      string            `json:"name"`
	Version                   string            `json:"version"`
	ActiveVersion             string            `json:"activeVersion"`
	PreviousVersion           string            `json:"previousVersion,omitempty"`
	RolledBackVersion         string            `json:"rolledBackVersion,omitempty"`
	PreviousPublisherKey      string            `json:"previousPublisherKey,omitempty"`
	PreviousFingerprint       string            `json:"previousFingerprint,omitempty"`
	PreviousDigest            string            `json:"previousDigest,omitempty"`
	PreviousContent           string            `json:"previousContentDigest,omitempty"`
	PreviousBinary            string            `json:"previousBinaryDigest,omitempty"`
	PreviousSize              int64             `json:"previousPackageSize,omitempty"`
	Enabled                   bool              `json:"enabled"`
	PinnedPublisherKey        string            `json:"pinnedPublisherKey"`
	PublisherFingerprint      string            `json:"publisherFingerprint"`
	Trust                     TrustLevel        `json:"trust"`
	Permissions               []string          `json:"permissions,omitempty"`
	GrantedPermissions        []string          `json:"grantedPermissions,omitempty"`
	Source                    string            `json:"source"`
	Channel                   string            `json:"channel,omitempty"`
	AutomaticChecks           bool              `json:"automaticChecks"`
	AutomaticInstall          bool              `json:"automaticInstall"`
	Bundled                   bool              `json:"bundled,omitempty"`
	HiddenBundled             bool              `json:"hiddenBundled,omitempty"`
	InstalledAt               time.Time         `json:"installedAt"`
	UpdatedAt                 time.Time         `json:"updatedAt"`
	LastCheckedAt             time.Time         `json:"lastCheckedAt,omitempty"`
	LastError                 string            `json:"lastError,omitempty"`
	SkippedVersion            string            `json:"skippedVersion,omitempty"`
	AvailableVersion          string            `json:"availableVersion,omitempty"`
	AvailableError            string            `json:"availableError,omitempty"`
	AvailableCandidate        *UpdateCandidate  `json:"availableCandidate,omitempty"`
	AvailableAddedPermissions []string          `json:"availableAddedPermissions,omitempty"`
	AvailableAddedBackground  bool              `json:"availableAddedBackground,omitempty"`
	AvailableMismatches       []InstallMismatch `json:"availableMismatches,omitempty"`
	InstalledDigest           string            `json:"installedDigest,omitempty"`
	PackageSize               int64             `json:"packageSize,omitempty"`
	ContentDigest             string            `json:"contentDigest,omitempty"`
	BinaryDigest              string            `json:"binaryDigest,omitempty"`
	Manifest                  Manifest          `json:"manifest"`
}

func (i Installation) UpdateSpec() UpdateSpec { return i.Manifest.Update }

func (i Installation) ActivePermissions() []string {
	return intersect(i.Permissions, i.GrantedPermissions)
}

type CatalogEntry struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Version      string     `json:"version"`
	Description  string     `json:"description,omitempty"`
	Publisher    string     `json:"publisher,omitempty"`
	PublisherKey string     `json:"publisherKey,omitempty"`
	Trust        TrustLevel `json:"trust,omitempty"`
	Source       string     `json:"source,omitempty"`
	Bundled      bool       `json:"bundled,omitempty"`
	Targets      []string   `json:"targets,omitempty"`
	Size         int64      `json:"size,omitempty"`
	SHA256       string     `json:"sha256,omitempty"`
	DownloadURL  string     `json:"downloadUrl,omitempty"`
	Icon         string     `json:"icon,omitempty"`
	IconData     []byte     `json:"-"`
	IconMIME     string     `json:"iconMime,omitempty"`
	Category     string     `json:"category,omitempty"`
	Homepage     string     `json:"homepage,omitempty"`
	Permissions  []string   `json:"permissions,omitempty"`
	ReleaseNotes string     `json:"releaseNotes,omitempty"`
	Manifest     *Manifest  `json:"manifest,omitempty"`
	Unavailable  string     `json:"unavailable,omitempty"`
}

type UpdateCandidate struct {
	PluginID       string    `json:"pluginId"`
	Version        string    `json:"version"`
	Channel        string    `json:"channel"`
	PublishedAt    time.Time `json:"publishedAt,omitempty"`
	MinHostVersion string    `json:"minHostVersion,omitempty"`
	APIVersion     string    `json:"apiVersion,omitempty"`
	Notes          string    `json:"notes,omitempty"`
	Target         string    `json:"target"`
	URL            string    `json:"url,omitempty"`
	File           string    `json:"file,omitempty"`
	Size           int64     `json:"size"`
	SHA256         string    `json:"sha256"`
	Signature      string    `json:"signature"`
	Token          string    `json:"token,omitempty"`
	ManifestDigest string    `json:"manifestDigest,omitempty"`
	Source         string    `json:"source,omitempty"`
}

type UpdateRelease struct {
	Version        string           `json:"version"`
	Channel        string           `json:"channel"`
	PublishedAt    string           `json:"publishedAt,omitempty"`
	MinHostVersion string           `json:"minHostVersion,omitempty"`
	APIVersion     string           `json:"apiVersion,omitempty"`
	Notes          string           `json:"notes,omitempty"`
	ManifestDigest string           `json:"manifestDigest,omitempty"`
	Artifacts      []UpdateArtifact `json:"artifacts"`
}

type UpdateArtifact struct {
	Target    string `json:"target"`
	URL       string `json:"url,omitempty"`
	File      string `json:"file,omitempty"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

type UpdateIndex struct {
	SchemaVersion int             `json:"schemaVersion"`
	PluginID      string          `json:"pluginId"`
	Releases      []UpdateRelease `json:"releases"`
}

type GitHubAsset struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	Size        int64  `json:"size"`
	Digest      string `json:"digest,omitempty"`
	DownloadURL string `json:"browser_download_url,omitempty"`
}

type GitHubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt string        `json:"published_at"`
	Body        string        `json:"body"`
	Assets      []GitHubAsset `json:"assets"`
}

type MarketEntry struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Version      string           `json:"version"`
	Summary      string           `json:"summary,omitempty"`
	Publisher    string           `json:"publisher,omitempty"`
	PublisherKey string           `json:"publisherKey"`
	Category     string           `json:"category,omitempty"`
	Homepage     string           `json:"homepage,omitempty"`
	Icon         string           `json:"icon,omitempty"`
	Targets      []string         `json:"targets"`
	Permissions  []string         `json:"permissions,omitempty"`
	Notes        string           `json:"notes,omitempty"`
	Verified     bool             `json:"verified,omitempty"`
	Artifacts    []MarketArtifact `json:"artifacts"`
}

type MarketArtifact struct {
	Target string `json:"target"`
	URL    string `json:"url,omitempty"`
	File   string `json:"file,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type MarketIndex struct {
	SchemaVersion int           `json:"schemaVersion"`
	SourceID      string        `json:"sourceId"`
	GeneratedAt   string        `json:"generatedAt"`
	Entries       []MarketEntry `json:"entries"`
}

func PermissionCatalog() []PermissionInfo {
	out := append([]PermissionInfo(nil), permissionCatalog...)
	return out
}

func PermissionInfoByName(name string) (PermissionInfo, bool) {
	info, ok := permissionByName[name]
	return info, ok
}

func IsKnownPermission(p string) bool { return permissionByName[p].Name != "" }

func NormalizePermissions(in []string) ([]string, error) {
	if len(in) > MaxPermissions {
		return nil, fmt.Errorf("插件权限超过 %d 项", MaxPermissions)
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		p := strings.TrimSpace(raw)
		if !IsKnownPermission(p) {
			return nil, fmt.Errorf("未知插件权限: %s", p)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

func ValidatePermissions(in []string) error {
	_, err := NormalizePermissions(in)
	return err
}

func ValidateManifest(m Manifest, target string) error {
	if m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("不支持的插件 schemaVersion: %d", m.SchemaVersion)
	}
	if m.APIVersion != APIVersion {
		return fmt.Errorf("不支持的插件 API: %s", m.APIVersion)
	}
	if !validID.MatchString(strings.TrimSpace(m.ID)) || len(m.ID) > 96 {
		return errors.New("插件 ID 格式无效")
	}
	if err := validateText("插件名称", m.Name, MaxNameRunes, true, false); err != nil {
		return err
	}
	if err := validateText("发布者", m.Publisher, MaxPublisherRunes, false, false); err != nil {
		return err
	}
	if err := validateText("插件描述", m.Description, MaxDescriptionRunes, false, true); err != nil {
		return err
	}
	if err := validateText("许可证", m.License, MaxLicenseRunes, false, false); err != nil {
		return err
	}
	if err := validateText("插件分类", m.Category, 40, false, false); err != nil {
		return err
	}
	if _, err := ParseVersion(m.Version); err != nil {
		return fmt.Errorf("插件版本无效: %w", err)
	}
	if m.MinHostVersion != "" {
		if _, err := ParseVersion(m.MinHostVersion); err != nil {
			return fmt.Errorf("minHostVersion 无效: %w", err)
		}
	}
	if !validTarget.MatchString(m.Target) {
		return fmt.Errorf("插件目标平台无效: %s", m.Target)
	}
	if target != "" && m.Target != target {
		return fmt.Errorf("插件目标平台 %s 与当前平台 %s 不匹配", m.Target, target)
	}
	if len(m.Runtime.Binary) > MaxBinaryPathBytes || !safeRelativePath(m.Runtime.Binary) {
		return errors.New("插件运行文件路径无效")
	}
	if !strings.HasPrefix(m.Runtime.Binary, "bin/") {
		return errors.New("插件可执行文件必须位于 bin/ 目录")
	}
	if m.Runtime.Activation == "" {
		m.Runtime.Activation = ActivationLazy
	}
	if m.Runtime.Activation != ActivationLazy && m.Runtime.Activation != ActivationBackground {
		return fmt.Errorf("未知插件激活方式: %s", m.Runtime.Activation)
	}
	if m.Runtime.Activation == ActivationBackground && len(m.Entries) > 0 {
		return errors.New("后台插件不能声明会话或界面入口")
	}
	if m.Runtime.HealthTimeoutMs < 0 || m.Runtime.HealthTimeoutMs > 60000 {
		return errors.New("插件健康检查超时无效")
	}
	perms, err := NormalizePermissions(m.Permissions)
	if err != nil {
		return err
	}
	_ = perms
	if len(m.Entries) > MaxEntries {
		return fmt.Errorf("插件入口超过 %d 个", MaxEntries)
	}
	seenEntries := map[string]bool{}
	seenLocations := map[string]bool{}
	for _, entry := range m.Entries {
		if entry.ID == "" || len(entry.ID) > 64 || strings.ContainsFunc(entry.ID, unicode.IsControl) {
			return errors.New("插件入口 ID 无效")
		}
		if seenEntries[entry.ID] {
			return fmt.Errorf("插件入口 ID 重复: %s", entry.ID)
		}
		seenEntries[entry.ID] = true
		if entry.Location != EntrySessionToolbar {
			return fmt.Errorf("不支持的插件入口位置: %s", entry.Location)
		}
		if seenLocations[entry.Location] {
			return errors.New("每个插件最多声明一个会话工具栏入口")
		}
		seenLocations[entry.Location] = true
		if entry.Surface != SurfaceSessionDock && entry.Surface != SurfaceMenu && entry.Surface != SurfaceWindow {
			return fmt.Errorf("不支持的插件交互表面: %s", entry.Surface)
		}
		if entry.Scope != ScopeApplication && entry.Scope != ScopeSession {
			return fmt.Errorf("不支持的插件作用域: %s", entry.Scope)
		}
		if err := validateText("插件入口名称", entry.Label, 48, true, false); err != nil {
			return err
		}
		if entry.Icon != "" {
			if !safeResourcePath(entry.Icon, []string{".svg", ".png"}) {
				return errors.New("插件图标路径无效")
			}
		}
		if entry.Priority < -1000 || entry.Priority > 1000 {
			return errors.New("插件入口优先级无效")
		}
	}
	if m.Config != nil {
		if m.Config.Schema == "" || !safeResourcePath(m.Config.Schema, []string{".json"}) {
			return errors.New("插件配置 Schema 路径无效")
		}
	}
	if err := ValidateUpdateSpec(m.Update); err != nil {
		return err
	}
	if m.Homepage != "" {
		if _, err := validateHTTPURL(m.Homepage); err != nil {
			return errors.New("插件主页 URL 无效")
		}
	}
	r := m.Resources
	if r.MaxLogBytes < 0 || r.MaxLogBytes > 4<<20 || r.MaxInflight < 0 || r.MaxInflight > 64 ||
		r.RequestTimeoutMs < 0 || r.RequestTimeoutMs > 120000 {
		return errors.New("插件资源限制无效")
	}
	return nil
}

func ValidateUpdateSpec(u UpdateSpec) error {
	if u.APIVersion != UpdateAPIVersion {
		return fmt.Errorf("不支持的插件更新 API: %s", u.APIVersion)
	}
	switch u.Provider {
	case "https-json", "github-release", "plugin-callback", "local-directory":
	default:
		return fmt.Errorf("不支持的插件更新来源: %s", u.Provider)
	}
	channel := u.Channel
	if channel == "" {
		channel = "stable"
	}
	if !validChannel[channel] {
		return fmt.Errorf("不支持的插件更新渠道: %s", u.Channel)
	}
	switch u.Provider {
	case "https-json":
		if _, err := validateHTTPURL(u.URL); err != nil {
			return errors.New("插件更新 URL 必须是无用户信息/查询/片段的 HTTPS URL")
		}
		parsed, _ := url.Parse(u.URL)
		if parsed == nil || parsed.Scheme != "https" {
			return errors.New("插件更新 URL 必须使用 HTTPS")
		}
		if parsed.RawQuery != "" {
			return errors.New("插件更新 URL 不能包含查询参数")
		}
	case "github-release":
		parts := strings.Split(u.GitHub, "/")
		if len(parts) != 2 || !validGitHubPart(parts[0]) || !validGitHubPart(parts[1]) {
			return errors.New("GitHub 更新源仓库格式无效")
		}
		if u.TagPrefix == "" || len(u.TagPrefix) > 64 || strings.ContainsFunc(u.TagPrefix, unicode.IsControl) {
			return errors.New("GitHub 更新源缺少合法 tagPrefix")
		}
		if len(u.AssetPattern) > 200 || strings.ContainsFunc(u.AssetPattern, unicode.IsControl) || strings.ContainsAny(u.AssetPattern, `/\`) {
			return errors.New("GitHub 更新源资产模式无效")
		}
	case "plugin-callback":
	case "local-directory":
		if strings.TrimSpace(u.URL) == "" || len(u.URL) > 1024 || strings.ContainsFunc(u.URL, unicode.IsControl) {
			return errors.New("本地更新源缺少目录")
		}
	}
	return nil
}

func validateText(label, value string, maxRunes int, required, allowNewline bool) error {
	if strings.TrimSpace(value) == "" {
		if required {
			return fmt.Errorf("%s不能为空", label)
		}
		return nil
	}
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > maxRunes {
		return fmt.Errorf("%s长度无效", label)
	}
	for _, r := range value {
		if unicode.IsControl(r) && !(allowNewline && (r == '\n' || r == '\t')) {
			return fmt.Errorf("%s包含控制字符", label)
		}
	}
	return nil
}

func validateHTTPURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", errors.New("URL 无效")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("URL 无效")
	}
	return u.String(), nil
}

func validGitHubPart(v string) bool {
	if v == "" || len(v) > 100 {
		return false
	}
	for i, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			if i == 0 && (r == '-' || r == '.') {
				return false
			}
			continue
		}
		return false
	}
	return !strings.Contains(v, "..")
}

func safeRelativePath(p string) bool {
	raw := strings.ReplaceAll(p, "\\", "/")
	if raw == "" || strings.TrimSpace(raw) != raw {
		return false
	}
	p = raw
	if p == "" || strings.HasPrefix(p, "/") || len(p) > 512 || strings.ContainsFunc(p, unicode.IsControl) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || strings.Contains(part, ":") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || reservedWindowsName(part) {
			return false
		}
	}
	return true
}

func reservedWindowsName(part string) bool {
	base := part
	if idx := strings.IndexByte(base, '.'); idx >= 0 {
		base = base[:idx]
	}
	base = strings.ToUpper(strings.TrimSpace(base))
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return true
	}
	return false
}

func safeResourcePath(p string, extensions []string) bool {
	if !safeRelativePath(p) {
		return false
	}
	lower := strings.ToLower(p)
	ok := false
	for _, ext := range extensions {
		if strings.HasSuffix(lower, ext) {
			ok = true
			break
		}
	}
	return ok
}

func ManifestDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func DecodeManifest(raw []byte) (Manifest, error) {
	if len(raw) > MaxManifestBytes {
		return Manifest{}, errors.New("Manifest 超过大小上限")
	}
	var m Manifest
	// Unknown fields are intentionally ignored so additive v1 fields remain
	// forward-compatible. Unknown enum values are rejected by ValidateManifest.
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, err
	}
	if m.Runtime.Activation == "" {
		m.Runtime.Activation = ActivationLazy
	}
	if m.Update.Channel == "" && m.Update.Provider != "" {
		m.Update.Channel = "stable"
	}
	return m, nil
}

func HashManifest(m Manifest) string {
	raw, _ := json.Marshal(m)
	return ManifestDigest(raw)
}

type Version struct {
	Major, Minor, Patch int
	Pre                 []string
	Build               []string
}

func ParseVersion(s string) (Version, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if s == "" || len(s) > 128 {
		return Version{}, errors.New("版本长度无效")
	}
	var build []string
	s, rawBuild, foundBuild := strings.Cut(s, "+")
	if foundBuild {
		if rawBuild == "" {
			return Version{}, errors.New("构建元数据为空")
		}
		build = strings.Split(rawBuild, ".")
		for _, id := range build {
			if !validSemVerIdentifier(id, false) {
				return Version{}, errors.New("构建元数据无效")
			}
		}
	}
	core, pre, hasPre := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, errors.New("需要 MAJOR.MINOR.PATCH")
	}
	var v Version
	for idx, target := range []*int{&v.Major, &v.Minor, &v.Patch} {
		part := parts[idx]
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return Version{}, errors.New("数字字段无效")
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return Version{}, errors.New("数字字段无效")
		}
		*target = n
	}
	if hasPre {
		if pre == "" {
			return Version{}, errors.New("预发布字段为空")
		}
		v.Pre = strings.Split(pre, ".")
		for _, id := range v.Pre {
			if !validSemVerIdentifier(id, true) {
				return Version{}, errors.New("预发布字段无效")
			}
		}
	}
	v.Build = build
	return v, nil
}

func validSemVerIdentifier(id string, rejectNumericLeadingZero bool) bool {
	if id == "" {
		return false
	}
	numeric := true
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '-' {
			numeric = false
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return !(numeric && rejectNumericLeadingZero && len(id) > 1 && id[0] == '0')
}

func CompareVersions(a, b string) int {
	va, ea := ParseVersion(a)
	vb, eb := ParseVersion(b)
	if ea != nil || eb != nil {
		return strings.Compare(a, b)
	}
	for _, pair := range [][2]int{{va.Major, vb.Major}, {va.Minor, vb.Minor}, {va.Patch, vb.Patch}} {
		if pair[0] < pair[1] {
			return -1
		}
		if pair[0] > pair[1] {
			return 1
		}
	}
	if len(va.Pre) == 0 && len(vb.Pre) == 0 {
		return 0
	}
	if len(va.Pre) == 0 {
		return 1
	}
	if len(vb.Pre) == 0 {
		return -1
	}
	for i := 0; i < len(va.Pre) && i < len(vb.Pre); i++ {
		ai, ae := strconv.Atoi(va.Pre[i])
		bi, be := strconv.Atoi(vb.Pre[i])
		if ae == nil && be == nil {
			if ai < bi {
				return -1
			}
			if ai > bi {
				return 1
			}
			continue
		}
		if ae == nil {
			return -1
		}
		if be == nil {
			return 1
		}
		if c := strings.Compare(va.Pre[i], vb.Pre[i]); c != 0 {
			return c
		}
	}
	if len(va.Pre) < len(vb.Pre) {
		return -1
	}
	if len(va.Pre) > len(vb.Pre) {
		return 1
	}
	return 0
}

func APIMajorCompatible(api string) bool { return api == APIVersion }

func FilterCandidates(pluginID, installed, target, hostVersion, channel, skipped string, candidates []UpdateCandidate) []UpdateCandidate {
	if channel == "" {
		channel = "stable"
	}
	out := make([]UpdateCandidate, 0, len(candidates))
	for _, c := range candidates {
		if c.PluginID != "" && c.PluginID != pluginID {
			continue
		}
		if c.Target != target {
			continue
		}
		candidateChannel := c.Channel
		if candidateChannel == "" {
			candidateChannel = "stable"
		}
		if channel == "stable" && candidateChannel != "stable" {
			continue
		}
		if candidateChannel != "stable" && candidateChannel != "beta" {
			continue
		}
		if c.APIVersion != "" && !APIMajorCompatible(c.APIVersion) {
			continue
		}
		if c.Version == skipped || CompareVersions(c.Version, installed) <= 0 {
			continue
		}
		if c.MinHostVersion != "" && CompareVersions(hostVersion, c.MinHostVersion) < 0 {
			continue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return CompareVersions(out[i].Version, out[j].Version) > 0 })
	return out
}

func PublisherFingerprint(publicKey string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(publicKey)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func PermissionAdded(old, next []string) []string {
	oldSet := make(map[string]bool, len(old))
	for _, p := range old {
		oldSet[p] = true
	}
	var added []string
	for _, p := range next {
		if !oldSet[p] {
			added = append(added, p)
		}
	}
	sort.Strings(added)
	return added
}

func intersect(a, b []string) []string {
	set := make(map[string]bool, len(b))
	for _, p := range b {
		set[p] = true
	}
	out := make([]string, 0, len(a))
	for _, p := range a {
		if set[p] {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}
