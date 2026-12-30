package application

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/domain/plugin"
)

var ErrPluginManagerUnavailable = errors.New("插件管理器不可用")

const (
	PluginStateDisabled    = "disabled"
	PluginStateStopped     = "stopped"
	PluginStateStarting    = "starting"
	PluginStateRunning     = "running"
	PluginStateError       = "error"
	PluginStateQuarantined = "quarantined"
)

type PluginSource struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	PublicKey string `json:"publicKey,omitempty"`
	Official  bool   `json:"official,omitempty"`
	Enabled   bool   `json:"enabled"`
}

type PluginStatus struct {
	Installation plugin.Installation `json:"installation"`
	State        string              `json:"state"`
	Healthy      bool                `json:"healthy"`
	ConfigError  string              `json:"configError,omitempty"`
	LastError    string              `json:"lastError,omitempty"`
	StartedAt    time.Time           `json:"startedAt,omitempty"`
	PID          int                 `json:"pid,omitempty"`
	ConfigSchema json.RawMessage     `json:"configSchema,omitempty"`
	Icon         []byte              `json:"-"`
	IconMIME     string              `json:"iconMime,omitempty"`
	Logs         []string            `json:"logs,omitempty"`
	Capabilities []string            `json:"capabilities,omitempty"`
	RolledBack   bool                `json:"rolledBack,omitempty"`
}

type PluginInstallMismatch = plugin.InstallMismatch

const (
	PluginInstallMismatchPublisherKey = plugin.InstallMismatchPublisherKey
	PluginInstallMismatchSource       = plugin.InstallMismatchSource
)

type PluginPackagePreview struct {
	Path                 string                  `json:"path"`
	Manifest             plugin.Manifest         `json:"manifest"`
	PackageDigest        string                  `json:"packageDigest"`
	PackageSize          int64                   `json:"packageSize"`
	PublisherKey         string                  `json:"publisherKey"`
	PublisherFingerprint string                  `json:"publisherFingerprint"`
	Trust                plugin.TrustLevel       `json:"trust"`
	Bundled              bool                    `json:"bundled,omitempty"`
	RotatedPublisherKey  string                  `json:"rotatedPublisherKey,omitempty"`
	Mismatches           []PluginInstallMismatch `json:"mismatches,omitempty"`
}

type PluginInstallRequest struct {
	Path                   string            `json:"path"`
	PublisherKey           string            `json:"publisherKey,omitempty"`
	ExpectedPluginID       string            `json:"expectedPluginId,omitempty"`
	ExpectedVersion        string            `json:"expectedVersion,omitempty"`
	Trust                  plugin.TrustLevel `json:"trust"`
	Source                 string            `json:"source,omitempty"`
	Bundled                bool              `json:"bundled,omitempty"`
	AllowPermissionChanges bool              `json:"allowPermissionChanges,omitempty"`
	GrantedPermissions     []string          `json:"grantedPermissions,omitempty"`
	ConfirmedPublisher     bool              `json:"confirmedPublisher,omitempty"`
	ConfirmedPermissions   bool              `json:"confirmedPermissions,omitempty"`
	ExpectedSHA256         string            `json:"expectedSha256,omitempty"`
	ExpectedSize           int64             `json:"expectedSize,omitempty"`
	ForceMismatch          bool              `json:"forceMismatch,omitempty"`
}

// PluginInstallMismatchRequired means a package is self-consistent but its
// publisher key or installation source differs from the locally pinned trust
// record. Installation never proceeds unless the caller sets ForceMismatch.
type PluginInstallMismatchRequired struct {
	PluginID   string                  `json:"pluginId"`
	Mismatches []PluginInstallMismatch `json:"mismatches"`
}

func (e *PluginInstallMismatchRequired) Error() string {
	if e == nil || len(e.Mismatches) == 0 {
		return "插件来源或发布者公钥不一致，需要用户强制确认"
	}
	return e.Mismatches[0].Message
}

type PluginCatalog struct {
	Entries []plugin.CatalogEntry `json:"entries"`
	Sources []PluginSource        `json:"sources"`
	Errors  []string              `json:"errors,omitempty"`
}

type PluginUpdateStatus struct {
	PluginID                       string                  `json:"pluginId"`
	Installed                      string                  `json:"installed"`
	Available                      string                  `json:"available,omitempty"`
	Candidate                      *plugin.UpdateCandidate `json:"candidate,omitempty"`
	LastCheckedAt                  time.Time               `json:"lastCheckedAt,omitempty"`
	Error                          string                  `json:"error,omitempty"`
	Updating                       bool                    `json:"updating,omitempty"`
	Skipped                        bool                    `json:"skipped,omitempty"`
	AddedPermissions               []string                `json:"addedPermissions,omitempty"`
	RequiresPermissionConfirmation bool                    `json:"requiresPermissionConfirmation,omitempty"`
	AddedBackground                bool                    `json:"addedBackground,omitempty"`
	Mismatches                     []PluginInstallMismatch `json:"mismatches,omitempty"`
}

type PluginUpdateSettings struct {
	AutomaticChecks  bool `json:"automaticChecks"`
	AutomaticInstall bool `json:"automaticInstall"`
}

// PluginCenterSettings holds host-wide preferences for the plugin center.
// ProxyURL is an optional outbound HTTP(S)/SOCKS proxy; empty preserves the
// default system-proxy-environment behavior.
type PluginCenterSettings struct {
	ProxyURL string `json:"proxyUrl,omitempty"`
}

// PluginUpdateConsentRequired means a verified update package is ready in
// staging but the user must explicitly approve newly requested capabilities.
type PluginUpdateConsentRequired struct {
	PluginID         string                  `json:"pluginId"`
	Version          string                  `json:"version"`
	AddedPermissions []string                `json:"addedPermissions,omitempty"`
	AddedBackground  bool                    `json:"addedBackground,omitempty"`
	Mismatches       []PluginInstallMismatch `json:"mismatches,omitempty"`
}

func (e *PluginUpdateConsentRequired) Error() string {
	if len(e.Mismatches) > 0 {
		return "插件更新来源或发布者公钥与已固定信任记录不一致，需要用户强制确认"
	}
	if len(e.AddedPermissions) > 0 {
		return "插件更新新增权限，需要用户确认"
	}
	if e.AddedBackground {
		return "插件更新新增后台能力，需要用户确认"
	}
	return "插件更新需要用户确认"
}

type PluginSession struct {
	Key       string `json:"key,omitempty"`
	TabKey    string `json:"tabKey,omitempty"`
	PaneKey   string `json:"paneKey,omitempty"`
	Title     string `json:"title,omitempty"`
	HostID    string `json:"hostId,omitempty"`
	HostName  string `json:"hostName,omitempty"`
	Connected bool   `json:"connected,omitempty"`
	Remote    bool   `json:"remote,omitempty"`
}

// PluginHostCaller identifies the installed plugin instance on whose behalf a
// host capability is executed. It is attached to every core policy/audit row.
type PluginHostCaller struct {
	PluginID             string
	PluginVersion        string
	PackageDigest        string
	PublisherFingerprint string
	Source               string
	Trust                plugin.TrustLevel
	GrantedPermissions   []string
}

// PluginAuditEvent is the structured, already-redacted record emitted for
// plugin lifecycle, update and host action events.
type PluginAuditEvent struct {
	PluginID             string
	PluginVersion        string
	PackageDigest        string
	PublisherFingerprint string
	Source               string
	Operation            string
	Action               string
	TargetHost           string
	GrantedPermissions   []string
	Risk                 string
	PolicyResult         string
	ApprovalResult       string
	Status               string
	ArgumentsSummary     string
	ErrorCode            string
	DurationMS           int64
	Error                string
}

// PluginHostPort is the narrow bridge from plugin host API calls to the core
// Ops/Policy/Approval/Audit pipeline. Implementations live in the composition
// root; plugins never receive direct SSH, SFTP, tunnel or storage handles.
type PluginHostPort interface {
	Invoke(ctx context.Context, caller PluginHostCaller, operation string, params json.RawMessage) (any, error)
	RequestAction(ctx context.Context, caller PluginHostCaller, req pluginapi.ActionRequest) (pluginapi.ActionLease, error)
	Audit(ctx context.Context, event PluginAuditEvent)
}

// PluginContribution is one enabled, healthy plugin contribution exposed by
// the unified contribution catalog. UI code consumes this catalog instead of
// branching on concrete plugin IDs.
type PluginContribution struct {
	PluginID   string
	PluginName string
	Entry      plugin.Entry
	State      string
	Healthy    bool
	HasUpdate  bool
	HasError   bool
	Icon       []byte
	IconMIME   string
}

type PluginManagerPort interface {
	List(ctx context.Context) ([]PluginStatus, error)
	Inspect(ctx context.Context, path string) (PluginPackagePreview, error)
	Install(ctx context.Context, req PluginInstallRequest) (plugin.Installation, error)
	Enable(ctx context.Context, id string) error
	Disable(ctx context.Context, id string) error
	Restart(ctx context.Context, id string) error
	Uninstall(ctx context.Context, id string, removeData bool) error
	Open(ctx context.Context, id, entryID string, session PluginSession) (pluginapi.UIResponse, error)
	Event(ctx context.Context, id, entryID string, session PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error)
	ReadFile(ctx context.Context, id, path string) ([]byte, error)
	SetConfig(ctx context.Context, id string, schemaPatch json.RawMessage) error
	Config(ctx context.Context, id string) (json.RawMessage, error)
	Catalog(ctx context.Context) (PluginCatalog, error)
	AddSource(source PluginSource) error
	RemoveSource(id string) error
	CheckUpdate(ctx context.Context, id string) (PluginUpdateStatus, error)
	CheckAllUpdates(ctx context.Context) ([]PluginUpdateStatus, error)
	InstallUpdate(ctx context.Context, id string, allowPermissionChanges bool, forceMismatch ...bool) (plugin.Installation, error)
	UpdateStatuses() []PluginUpdateStatus
	SetAutomaticChecks(ctx context.Context, id string, enabled bool) error
	SetAutomaticInstall(ctx context.Context, id string, enabled bool) error
	InstallBundled(ctx context.Context, id string) (plugin.Installation, error)
	InstallBundledWithConsent(ctx context.Context, id string, granted []string, confirmed bool, forceMismatch ...bool) (plugin.Installation, error)
	InstallCatalog(ctx context.Context, entry plugin.CatalogEntry, granted []string, confirmed bool, forceMismatch ...bool) (plugin.Installation, error)
	SetPermissions(ctx context.Context, id string, permissions []string) error
	Rollback(ctx context.Context, id string) error
	SkipUpdate(ctx context.Context, id, version string) error
	GlobalUpdateSettings() PluginUpdateSettings
	SetGlobalUpdateSettings(ctx context.Context, settings PluginUpdateSettings) error
	PluginCenterSettings() PluginCenterSettings
	SetPluginCenterSettings(ctx context.Context, settings PluginCenterSettings) error
	SubscribeChanges(fn func()) func()
	Restore(ctx context.Context) error
	Close() error
}
