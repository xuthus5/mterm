package plugins

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain"
	"mterm/internal/domain/plugin"
	"mterm/internal/domain/security"
)

const (
	hostStateOwner      = "_host"
	hostConfigPrefix    = "plugin-config:"
	hostSourcesKey      = "plugin-sources"
	hostGlobalUpdateKey = "plugin-global-update"
	crashWindow         = 2 * time.Minute
	crashQuarantine     = 3
	providerMaxDownload = maxPackageBytes
)

type Repository interface {
	PluginInstallations() ([]plugin.Installation, error)
	PluginInstallation(id string) (plugin.Installation, error)
	PutPluginInstallation(plugin.Installation) error
	DeletePluginInstallation(id string) error
	PluginState(id, key string) ([]byte, error)
	PutPluginState(id, key string, value []byte) error
	DeletePluginState(id, key string) error
	PluginStateKeys(id, prefix string, limit int) ([]string, error)
	DeleteAllPluginState(id string) error
	Credential(account string) (string, error)
	SetCredential(account, value string) error
	DeleteCredential(account string) error
	DeletePluginCredentials(id string) error
}

type Config struct {
	Root                 string
	BundledDir           string
	Target               string
	HostVersion          string
	Locale               string
	HTTPClient           *http.Client
	OfficialMarketURL    string
	GitHubAPIBase        string
	Repository           Repository
	HostPort             application.PluginHostPort
	Audit                func(application.PluginAuditEvent)
	Notify               func(pluginID, title, body, tone string)
	OpenURL              func(string) error
	WriteClipboard       func(pluginID, text string) error
	Now                  func() time.Time
	FreeDisk             func(string) (uint64, error)
	UpdateCheckInterval  time.Duration
	UpdateJitter         func(time.Duration) time.Duration
	UpdateRetryBase      time.Duration
	UpdateConcurrency    int
	DisableScheduler     bool
	officialPublisherKey string
	officialMarketKey    string
	httpProxyTransport   *http.Transport
	httpProxyFallback    func(*http.Request) (*url.URL, error)
}

type runtimeRecord struct {
	process      *PluginProcess
	state        string
	healthy      bool
	lastError    string
	started      time.Time
	capabilities []string
}

type bundledPackage struct {
	preview application.PluginPackagePreview
	path    string
	entry   plugin.CatalogEntry
}

type updateCacheEntry struct {
	URL          string    `json:"url,omitempty"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"lastModified,omitempty"`
	Body         string    `json:"body,omitempty"`
	FetchedAt    time.Time `json:"fetchedAt"`
}

type preparedUpdate struct {
	Path             string
	BaseVersion      string
	Candidate        plugin.UpdateCandidate
	Manifest         plugin.Manifest
	AddedPermissions []string
	AddedBackground  bool
	Mismatches       []application.PluginInstallMismatch
	Size             int64
	CreatedAt        time.Time
}

func forceMismatchRequest(values []bool) bool {
	return len(values) > 0 && values[0]
}

func publisherMismatch(expected, actual, message string) application.PluginInstallMismatch {
	return application.PluginInstallMismatch{
		Kind: application.PluginInstallMismatchPublisherKey, Message: message,
		Expected: expected, Actual: actual,
		ExpectedFingerprint: plugin.PublisherFingerprint(expected), ActualFingerprint: plugin.PublisherFingerprint(actual),
	}
}

func sourceMismatch(expected, actual string) application.PluginInstallMismatch {
	return application.PluginInstallMismatch{
		Kind: application.PluginInstallMismatchSource, Message: "插件来源与首次安装记录不一致",
		Expected: expected, Actual: actual,
	}
}

func describeMismatches(mismatches []application.PluginInstallMismatch) string {
	parts := make([]string, 0, len(mismatches))
	for _, item := range mismatches {
		part := item.Kind + ": " + item.Message
		if item.Expected != "" || item.Actual != "" {
			part += " (expected=" + item.Expected + ", actual=" + item.Actual + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

type Manager struct {
	config Config
	repo   Repository

	rootCtx context.Context
	cancel  context.CancelFunc

	mu             sync.RWMutex
	processes      map[string]*runtimeRecord
	bundled        map[string]bundledPackage
	quarantined    map[string]bool
	startupErrors  map[string]string
	crashTimes     map[string][]time.Time
	restartGen     map[string]uint64
	restartTimers  map[string]*time.Timer
	logs           map[string][]string
	logBytes       map[string]int
	logFiles       map[string]*os.File
	listeners      map[uint64]func()
	nextListener   uint64
	sources        []application.PluginSource
	globalUpdate   application.PluginUpdateSettings
	centerSettings application.PluginCenterSettings
	centerMu       sync.RWMutex
	centerSaveMu   sync.Mutex
	proxyURL       *url.URL
	updates        map[string]application.PluginUpdateStatus
	prepared       map[string]preparedUpdate
	updateFailures map[string]int
	nextUpdateAt   map[string]time.Time
	sessions       map[string]map[string]pluginapi.SessionInfo
	lastSession    map[string]pluginapi.SessionInfo
	leases         map[string]actionLeaseRecord
	closed         bool

	lifecycleMu  sync.Mutex
	runtimeGate  sync.RWMutex
	startGate    sync.RWMutex
	opMu         sync.RWMutex
	activeOps    sync.WaitGroup
	startMu      sync.Mutex
	startLocks   map[string]*sync.Mutex
	startCancels map[string]context.CancelFunc
	updateLocks  map[string]*sync.Mutex
	logMu        sync.Mutex
	auditMu      sync.Mutex
	auditRecent  map[string]time.Time
	sourceMu     sync.Mutex
	uiMu         sync.RWMutex
	notifyFn     func(pluginID, title, body, tone string)
	openURLFn    func(string) error
	clipboardFn  func(pluginID, text string) error
	checkMu      sync.Mutex
	wg           sync.WaitGroup
}

var _ application.PluginManagerPort = (*Manager)(nil)

var (
	errPluginNotEnabled     = errors.New("插件未启用")
	errPluginVersionChanged = errors.New("插件版本已变化，请重新加载")
	errPluginUninstalled    = errors.New("插件已卸载")
	errPluginPermanent      = errors.New("插件需要修复配置或安装文件")
)

func isPluginTransitionError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, errPluginNotEnabled) ||
		errors.Is(err, errPluginVersionChanged) || errors.Is(err, errPluginUninstalled) ||
		errors.Is(err, errPluginPermanent)
}

func permanentPluginError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %v", errPluginPermanent, err)
}

func NewManager(cfg Config) (*Manager, error) {
	if cfg.Repository == nil {
		return nil, errors.New("插件仓储未配置")
	}
	if strings.TrimSpace(cfg.Root) == "" {
		return nil, errors.New("插件目录未配置")
	}
	if cfg.Target == "" {
		cfg.Target = runtime.GOOS + "-" + runtime.GOARCH
	}
	if !validMarketTarget(cfg.Target) {
		return nil, fmt.Errorf("不支持的插件目标平台: %s", cfg.Target)
	}
	if cfg.HostVersion == "" {
		cfg.HostVersion = "0.0.0"
	}
	if cfg.Locale == "" {
		cfg.Locale = "zh-Hans"
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	httpTimeout := cfg.HTTPClient.Timeout
	if httpTimeout <= 0 {
		httpTimeout = 30 * time.Second
	}
	baseTransport := cfg.HTTPClient.Transport
	if wrapped, ok := baseTransport.(*dynamicProxyRoundTripper); ok {
		baseTransport = wrapped.base
	}
	var (
		proxyTransport *http.Transport
		fallbackProxy  func(*http.Request) (*url.URL, error)
	)
	switch transport := baseTransport.(type) {
	case nil:
		proxyTransport = cloneDefaultHTTPTransport()
		fallbackProxy = proxyTransport.Proxy
	case *http.Transport:
		proxyTransport = transport.Clone()
		if cfg.httpProxyTransport == transport {
			fallbackProxy = cfg.httpProxyFallback
		} else {
			fallbackProxy = proxyTransport.Proxy
		}
	}
	var clientTransport http.RoundTripper
	if proxyTransport != nil {
		clientTransport = proxyTransport
	} else {
		clientTransport = baseTransport
	}
	cfg.HTTPClient = &http.Client{
		Transport: clientTransport,
		Timeout:   httpTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("插件网络请求重定向次数超过上限")
			}
			if req.URL.Scheme != "https" {
				return errors.New("插件网络请求禁止重定向到非 HTTPS")
			}
			return nil
		},
	}
	if proxyTransport != nil {
		cfg.httpProxyTransport = proxyTransport
		cfg.httpProxyFallback = fallbackProxy
	}
	if cfg.UpdateCheckInterval <= 0 {
		cfg.UpdateCheckInterval = 24 * time.Hour
	}
	if cfg.UpdateJitter == nil {
		cfg.UpdateJitter = func(interval time.Duration) time.Duration {
			limit := interval / 10
			if limit <= 0 {
				return 0
			}
			n, err := rand.Int(rand.Reader, bigInt(int64(limit)+1))
			if err != nil {
				return 0
			}
			return time.Duration(n.Int64())
		}
	}
	if cfg.UpdateRetryBase <= 0 {
		cfg.UpdateRetryBase = 500 * time.Millisecond
	}
	if cfg.UpdateConcurrency <= 0 {
		cfg.UpdateConcurrency = 3
	}
	if cfg.UpdateConcurrency > 8 {
		cfg.UpdateConcurrency = 8
	}
	if cfg.GitHubAPIBase == "" {
		cfg.GitHubAPIBase = "https://api.github.com"
	}
	cfg.GitHubAPIBase = strings.TrimRight(cfg.GitHubAPIBase, "/")
	if cfg.officialPublisherKey == "" {
		cfg.officialPublisherKey = OfficialPublisherKey
	}
	if cfg.officialMarketKey == "" {
		cfg.officialMarketKey = OfficialMarketKey
	}
	for _, sub := range []string{"", "logs", "data", "cache", ".staging", ".trash"} {
		dir := filepath.Join(cfg.Root, "plugins", sub)
		if err := ensurePrivateDir(dir); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		config: cfg, repo: cfg.Repository, rootCtx: ctx, cancel: cancel,
		processes: map[string]*runtimeRecord{}, bundled: map[string]bundledPackage{},
		quarantined: map[string]bool{}, startupErrors: map[string]string{},
		crashTimes: map[string][]time.Time{}, restartGen: map[string]uint64{},
		restartTimers: map[string]*time.Timer{}, logs: map[string][]string{},
		logBytes: map[string]int{}, logFiles: map[string]*os.File{}, listeners: map[uint64]func(){},
		updates: map[string]application.PluginUpdateStatus{}, updateFailures: map[string]int{},
		prepared:     map[string]preparedUpdate{},
		nextUpdateAt: map[string]time.Time{}, startLocks: map[string]*sync.Mutex{}, startCancels: map[string]context.CancelFunc{}, updateLocks: map[string]*sync.Mutex{},
		sessions: map[string]map[string]pluginapi.SessionInfo{}, lastSession: map[string]pluginapi.SessionInfo{},
		auditRecent: map[string]time.Time{},
		leases:      map[string]actionLeaseRecord{},
	}
	if proxyTransport != nil {
		proxyTransport.Proxy = func(req *http.Request) (*url.URL, error) {
			if proxy := m.currentProxyURL(); proxy != nil {
				return proxy, nil
			}
			if fallbackProxy != nil {
				return fallbackProxy(req)
			}
			return nil, nil
		}
	} else if baseTransport != nil {
		m.config.HTTPClient.Transport = newDynamicProxyRoundTripper(m, baseTransport)
	}
	m.notifyFn = cfg.Notify
	m.openURLFn = cfg.OpenURL
	m.clipboardFn = cfg.WriteClipboard
	m.discoverBundled()
	m.loadHostSettings()
	if !cfg.DisableScheduler {
		m.startUpdateScheduler()
	}
	return m, nil
}

// BindUI attaches presentation-owned callbacks after the main window exists.
// It is safe to call before or after plugin restore; existing callbacks are
// replaced atomically.
func (m *Manager) BindUI(notify func(pluginID, title, body, tone string), openURL func(string) error, writeClipboard func(pluginID, text string) error) {
	m.uiMu.Lock()
	m.notifyFn = notify
	m.openURLFn = openURL
	m.clipboardFn = writeClipboard
	m.uiMu.Unlock()
}

func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (m *Manager) uiCallbacks() (func(string, string, string, string), func(string) error, func(string, string) error) {
	m.uiMu.RLock()
	defer m.uiMu.RUnlock()
	return m.notifyFn, m.openURLFn, m.clipboardFn
}

func (m *Manager) officialKey() string       { return m.config.officialPublisherKey }
func (m *Manager) officialMarketKey() string { return m.config.officialMarketKey }

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func bigInt(v int64) *big.Int {
	return big.NewInt(v)
}

func (m *Manager) repoRoot() string { return filepath.Join(m.config.Root, "plugins") }
func (m *Manager) versionDir(id, version string) string {
	return filepath.Join(m.repoRoot(), filepath.FromSlash(id), version)
}
func (m *Manager) dataDir(id string) string {
	return filepath.Join(m.repoRoot(), "data", filepath.FromSlash(id))
}
func (m *Manager) logPath(id string) string {
	return filepath.Join(m.repoRoot(), "logs", filepath.FromSlash(id)+".log")
}

func (m *Manager) now() time.Time { return m.config.Now().UTC() }

func (m *Manager) beginOperation(ctx context.Context) (context.Context, func(), bool) {
	m.opMu.RLock()
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		m.opMu.RUnlock()
		return nil, func() {}, false
	}
	m.activeOps.Add(1)
	m.opMu.RUnlock()
	base := contextOrBackground(ctx)
	merged, cancel := context.WithCancel(base)
	stop := context.AfterFunc(m.rootCtx, cancel)
	return merged, func() {
		stop()
		cancel()
		m.activeOps.Done()
	}, true
}

func (m *Manager) discoverBundled() {
	dir := m.config.BundledDir
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".mterm-plugin") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		parsed, err := ReadPackage(path, m.config.Target, m.officialKey())
		if err != nil {
			continue
		}
		displayKey := parsed.PublisherKey
		if parsed.RotatedKey != "" {
			displayKey = parsed.RotatedKey
		}
		preview := application.PluginPackagePreview{
			Path: path, Manifest: parsed.Preview, PackageDigest: parsed.PackageDigest,
			PackageSize: fileSize(path), PublisherKey: displayKey,
			PublisherFingerprint: plugin.PublisherFingerprint(displayKey),
			Trust:                plugin.TrustOfficial, Bundled: true, RotatedPublisherKey: parsed.RotatedKey,
		}
		item := plugin.CatalogEntry{
			ID: parsed.Preview.ID, Name: parsed.Preview.Name, Version: parsed.Preview.Version,
			Description: parsed.Preview.Description, Publisher: parsed.Preview.Publisher,
			PublisherKey: displayKey, Trust: plugin.TrustOfficial,
			Source: "bundled", Bundled: true, Targets: []string{parsed.Preview.Target},
			Size: fileSize(path), SHA256: parsed.PackageDigest, Permissions: append([]string(nil), parsed.Preview.Permissions...),
			Category: parsed.Preview.Category, Homepage: parsed.Preview.Homepage,
			Icon: firstEntryIcon(parsed.Preview), Manifest: &parsed.Preview,
		}
		if iconPath := item.Icon; iconPath != "" {
			if raw, ok := parsed.Files[iconPath]; ok {
				item.IconData = append([]byte(nil), raw...)
				item.IconMIME = iconMIME(iconPath)
			}
		}
		if previous, ok := m.bundled[parsed.Preview.ID]; !ok || plugin.CompareVersions(item.Version, previous.entry.Version) > 0 {
			m.bundled[parsed.Preview.ID] = bundledPackage{preview: preview, path: path, entry: item}
		}
	}
}

func firstEntryIcon(manifest plugin.Manifest) string {
	for _, entry := range manifest.Entries {
		if entry.Icon != "" {
			return entry.Icon
		}
	}
	return ""
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func (m *Manager) List(ctx context.Context) ([]application.PluginStatus, error) {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	items, err := m.repo.PluginInstallations()
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	out := make([]application.PluginStatus, 0, len(items))
	for _, item := range items {
		out = append(out, m.status(item))
	}
	return out, nil
}

func (m *Manager) status(item plugin.Installation) application.PluginStatus {
	status := application.PluginStatus{Installation: item, State: application.PluginStateDisabled, Healthy: false}
	if item.Enabled {
		status.Healthy = true
		m.mu.RLock()
		rt := m.processes[item.ID]
		quarantined := m.quarantined[item.ID]
		startupErr := m.startupErrors[item.ID]
		var (
			runtimeState        string
			runtimeHealthy      bool
			runtimeLastError    string
			runtimeStarted      time.Time
			runtimeCapabilities []string
			runtimeProcess      *PluginProcess
		)
		if rt != nil {
			runtimeState = rt.state
			runtimeHealthy = rt.healthy
			runtimeLastError = rt.lastError
			runtimeStarted = rt.started
			runtimeCapabilities = append([]string(nil), rt.capabilities...)
			runtimeProcess = rt.process
		}
		m.mu.RUnlock()
		switch {
		case quarantined:
			status.State = application.PluginStateQuarantined
			status.Healthy = false
			status.LastError = "插件连续崩溃，已隔离"
		case startupErr != "":
			status.State = application.PluginStateError
			status.Healthy = false
			status.LastError = startupErr
		case rt != nil:
			status.State = runtimeState
			status.Healthy = runtimeHealthy
			status.LastError = runtimeLastError
			status.StartedAt = runtimeStarted
			status.Capabilities = runtimeCapabilities
			if runtimeProcess != nil {
				status.PID = runtimeProcess.PID()
				logs := runtimeProcess.Logs()
				if len(logs) > 0 {
					status.Logs = logs
				}
			}
		case item.Manifest.Runtime.Activation == plugin.ActivationBackground:
			status.State = application.PluginStateStopped
		default:
			status.State = application.PluginStateStopped
		}
	}
	if status.LastError == "" && !item.Enabled {
		status.LastError = item.LastError
	}
	if item.Manifest.Config != nil {
		if schema, err := m.ReadFile(context.Background(), item.ID, item.Manifest.Config.Schema); err == nil {
			status.ConfigSchema = schema
			if config, err := m.Config(context.Background(), item.ID); err == nil && len(config) > 0 {
				if err := plugin.ValidateConfig(schema, config); err != nil {
					status.ConfigError = err.Error()
				}
			}
		} else {
			status.ConfigError = "配置 Schema 不可用"
		}
	}
	for _, entry := range item.Manifest.Entries {
		if entry.Icon == "" {
			continue
		}
		if raw, err := m.ReadFile(context.Background(), item.ID, entry.Icon); err == nil {
			status.Icon = raw
			status.IconMIME = iconMIME(entry.Icon)
			break
		}
	}
	if status.Logs == nil {
		status.Logs = m.logsFor(item.ID)
	}
	status.RolledBack = item.RolledBackVersion != ""
	return status
}

func iconMIME(path string) string {
	if strings.EqualFold(filepath.Ext(path), ".svg") {
		return "image/svg+xml"
	}
	return "image/png"
}

func (m *Manager) readFileLocked(item plugin.Installation, rel string) ([]byte, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	if !safeMarketRelativePath(rel) || len(rel) > 512 {
		return nil, errors.New("插件资源路径无效")
	}
	lower := strings.ToLower(rel)
	allowed := false
	for _, ext := range []string{".json", ".svg", ".png", ".md", ".txt", ".yaml", ".yml", ".toml"} {
		if strings.HasSuffix(lower, ext) || strings.EqualFold(rel, "LICENSE") {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, errors.New("插件资源类型不允许读取")
	}
	root := m.versionDir(item.ID, item.ActiveVersion)
	full, err := safeJoin(root, rel)
	if err != nil {
		return nil, err
	}
	if err := ensureNoSymlinkPath(root, full); err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return nil, errors.New("插件资源不可用")
	}
	return os.ReadFile(full)
}

func ensureNoSymlinkPath(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("插件资源路径越界")
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("插件资源路径包含符号链接")
		}
	}
	return nil
}

func (m *Manager) ReadFile(ctx context.Context, id, path string) ([]byte, error) {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return nil, err
	}
	return m.readFileLocked(item, path)
}

func (m *Manager) Inspect(ctx context.Context, path string) (application.PluginPackagePreview, error) {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return application.PluginPackagePreview{}, err
	}
	parsed, err := ReadPackage(path, m.config.Target, "")
	if err != nil {
		return application.PluginPackagePreview{}, err
	}
	var mismatches []application.PluginInstallMismatch
	existing, lookupErr := m.repo.PluginInstallation(parsed.Preview.ID)
	if lookupErr == nil {
		if strings.TrimSpace(existing.PinnedPublisherKey) == "" {
			return application.PluginPackagePreview{}, errors.New("已安装插件缺少固定发布者公钥")
		}
		var keyMismatch *PublisherKeyMismatch
		parsed, keyMismatch, err = readPackageLenient(path, m.config.Target, existing.PinnedPublisherKey)
		if err != nil {
			return application.PluginPackagePreview{}, err
		}
		if keyMismatch != nil {
			mismatches = append(mismatches, publisherMismatch(
				existing.PinnedPublisherKey, keyMismatch.Actual,
				"插件发布者公钥与已固定信任根不一致，缺少固定公钥的轮换签名",
			))
		}
	} else if !errors.Is(lookupErr, domain.ErrNotFound) {
		return application.PluginPackagePreview{}, lookupErr
	} else if officialParsed, officialMismatch, officialErr := readPackageLenient(path, m.config.Target, m.officialKey()); officialErr == nil && officialMismatch == nil {
		parsed = officialParsed
	}
	trust := plugin.TrustThirdParty
	if len(mismatches) == 0 && parsed.PublisherKey == m.officialKey() {
		trust = plugin.TrustOfficial
	}
	displayKey := parsed.PublisherKey
	if parsed.RotatedKey != "" {
		displayKey = parsed.RotatedKey
	}
	return application.PluginPackagePreview{
		Path: path, Manifest: parsed.Preview, PackageDigest: parsed.PackageDigest,
		PackageSize: fileSize(path), PublisherKey: parsed.PublisherKey,
		PublisherFingerprint: plugin.PublisherFingerprint(displayKey), Trust: trust,
		RotatedPublisherKey: parsed.RotatedKey, Mismatches: mismatches,
	}, nil
}

func (m *Manager) Install(ctx context.Context, req application.PluginInstallRequest) (plugin.Installation, error) {
	ctx, done, ok := m.beginOperation(ctx)
	if !ok {
		return plugin.Installation{}, errors.New("插件管理器已关闭")
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return plugin.Installation{}, err
	}
	if strings.TrimSpace(req.Path) == "" {
		return plugin.Installation{}, errors.New("插件包路径为空")
	}
	if req.ExpectedSHA256 != "" || req.ExpectedSize > 0 {
		if err := VerifyPackageFile(req.Path, req.ExpectedSize, req.ExpectedSHA256); err != nil {
			return plugin.Installation{}, err
		}
	}
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	return m.installUnlocked(ctx, req, nil)
}

func (m *Manager) installUnlocked(ctx context.Context, req application.PluginInstallRequest, known *plugin.Installation) (plugin.Installation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return plugin.Installation{}, err
	}
	var existing plugin.Installation
	hasExisting := false
	if known != nil {
		existing, hasExisting = *known, true
		if strings.TrimSpace(existing.PinnedPublisherKey) == "" {
			return plugin.Installation{}, errors.New("已安装插件缺少固定发布者公钥")
		}
	}
	expectedKey := strings.TrimSpace(req.PublisherKey)
	if hasExisting {
		expectedKey = existing.PinnedPublisherKey
	}
	parsed, keyMismatch, err := readPackageLenient(req.Path, m.config.Target, expectedKey)
	if err != nil {
		return plugin.Installation{}, err
	}
	if err := ctx.Err(); err != nil {
		return plugin.Installation{}, err
	}
	if !hasExisting {
		existingFound, lookupErr := m.repo.PluginInstallation(parsed.Preview.ID)
		if lookupErr == nil {
			existing, hasExisting = existingFound, true
			if strings.TrimSpace(existing.PinnedPublisherKey) == "" {
				return plugin.Installation{}, errors.New("已安装插件缺少固定发布者公钥")
			}
			expectedKey = existing.PinnedPublisherKey
			parsed, keyMismatch, err = readPackageLenient(req.Path, m.config.Target, expectedKey)
			if err != nil {
				return plugin.Installation{}, err
			}
		} else if !errors.Is(lookupErr, domain.ErrNotFound) {
			return plugin.Installation{}, lookupErr
		}
	}
	if expectedID := strings.TrimSpace(req.ExpectedPluginID); expectedID != "" && parsed.Preview.ID != expectedID {
		return plugin.Installation{}, errors.New("插件包 ID 与预期不一致")
	}
	if expectedVersion := strings.TrimSpace(req.ExpectedVersion); expectedVersion != "" && parsed.Preview.Version != expectedVersion {
		return plugin.Installation{}, errors.New("插件包版本与预期不一致")
	}
	var mismatches []application.PluginInstallMismatch
	if keyMismatch != nil {
		message := "插件发布者公钥与已固定信任根不一致，缺少固定公钥的轮换签名"
		if !hasExisting {
			message = "插件发布者公钥与声明的发布者公钥不一致"
		}
		mismatches = append(mismatches, publisherMismatch(expectedKey, keyMismatch.Actual, message))
	}
	if hasExisting && req.PublisherKey != "" && req.PublisherKey != existing.PinnedPublisherKey && req.PublisherKey != parsed.RotatedKey && keyMismatch == nil {
		mismatches = append(mismatches, publisherMismatch(existing.PinnedPublisherKey, req.PublisherKey, "请求声明的发布者公钥与已固定信任根不一致"))
	}
	sourceConflict := false
	if hasExisting && req.Source != "" && existing.Source != "" && req.Source != existing.Source {
		sourceConflict = true
		mismatches = append(mismatches, sourceMismatch(existing.Source, req.Source))
	}
	if !hasExisting && parsed.PublisherKey != m.officialKey() {
		if expectedKey == "" || !req.ConfirmedPublisher {
			return plugin.Installation{}, fmt.Errorf("第三方插件需要用户确认发布者公钥指纹 %s", plugin.PublisherFingerprint(parsed.PublisherKey))
		}
	}
	permissions, err := plugin.NormalizePermissions(parsed.Preview.Permissions)
	if err != nil {
		return plugin.Installation{}, err
	}
	added := plugin.PermissionAdded(existing.Permissions, permissions)
	if hasExisting && len(added) > 0 && !req.AllowPermissionChanges {
		return plugin.Installation{}, fmt.Errorf("插件更新新增权限 %s，需要用户确认", strings.Join(added, ", "))
	}
	var granted []string
	if hasExisting {
		oldGranted, _ := plugin.NormalizePermissions(existing.GrantedPermissions)
		granted = intersectStrings(oldGranted, permissions)
		if req.AllowPermissionChanges {
			granted = appendUniqueStrings(granted, added...)
		}
		if len(existing.Permissions) == 0 && len(permissions) > 0 && !req.ConfirmedPermissions {
			return plugin.Installation{}, errors.New("插件新增权限需要用户确认")
		}
	} else {
		if len(permissions) > 0 && !req.ConfirmedPermissions {
			return plugin.Installation{}, errors.New("安装插件需要确认权限集合")
		}
		granted, err = plugin.NormalizePermissions(req.GrantedPermissions)
		if err != nil {
			return plugin.Installation{}, err
		}
		for _, p := range granted {
			if !containsString(permissions, p) {
				return plugin.Installation{}, fmt.Errorf("不能授予插件未声明的权限: %s", p)
			}
		}
	}
	if hasExisting && plugin.CompareVersions(parsed.Preview.Version, existing.ActiveVersion) < 0 {
		return plugin.Installation{}, fmt.Errorf("不能降级插件: 当前 %s，目标 %s", existing.ActiveVersion, parsed.Preview.Version)
	}
	if hasExisting && parsed.Preview.Version == existing.ActiveVersion {
		if parsed.PackageDigest == existing.InstalledDigest {
			return existing, nil
		}
		return plugin.Installation{}, errors.New("同一插件版本不能使用不同包摘要覆盖安装")
	}
	forced := len(mismatches) > 0 && req.ForceMismatch
	if len(mismatches) > 0 && !req.ForceMismatch {
		return plugin.Installation{}, &application.PluginInstallMismatchRequired{PluginID: parsed.Preview.ID, Mismatches: append([]application.PluginInstallMismatch(nil), mismatches...)}
	}
	finalKey := parsed.PublisherKey
	if parsed.RotatedKey != "" {
		finalKey = parsed.RotatedKey
	}
	forcedKeyChange := forced && (keyMismatch != nil || (hasExisting && finalKey != existing.PinnedPublisherKey))
	official := parsed.PublisherKey == m.officialKey() || (hasExisting && existing.Trust.Official() && !forcedKeyChange)
	if !official && req.Trust.Official() && !forcedKeyChange {
		return plugin.Installation{}, errors.New("非官方公钥不能声明官方信任标签")
	}
	trust := plugin.TrustThirdParty
	switch {
	case req.Trust == plugin.TrustOfficialMarket:
		trust = plugin.TrustOfficialMarket
	case req.Bundled || parsed.PublisherKey == m.officialKey():
		trust = plugin.TrustOfficial
	case req.Trust == plugin.TrustThirdPartyVerified:
		trust = plugin.TrustThirdPartyVerified
	}
	if hasExisting {
		trust = existing.Trust
	}
	if forced && finalKey != m.officialKey() {
		trust = plugin.TrustThirdParty
	}
	now := m.now()
	contentDigest, _ := packageContentDigest(parsed.Files)
	binaryDigest := ""
	if raw, ok := parsed.Files[parsed.Preview.Runtime.Binary]; ok {
		sum := sha256.Sum256(raw)
		binaryDigest = hex.EncodeToString(sum[:])
	}
	item := plugin.Installation{
		ID: parsed.Preview.ID, Name: parsed.Preview.Name, Version: parsed.Preview.Version,
		ActiveVersion: parsed.Preview.Version, Enabled: false,
		PinnedPublisherKey: parsed.PublisherKey, PublisherFingerprint: plugin.PublisherFingerprint(parsed.PublisherKey),
		Trust: trust, Permissions: permissions, GrantedPermissions: granted,
		Source: req.Source, Channel: parsed.Preview.Update.Channel,
		AutomaticChecks: parsed.Preview.Update.AutomaticChecks, AutomaticInstall: false,
		Bundled: req.Bundled, InstalledAt: now, UpdatedAt: now,
		InstalledDigest: parsed.PackageDigest, PackageSize: fileSize(req.Path), ContentDigest: contentDigest, BinaryDigest: binaryDigest,
		Manifest: parsed.Preview,
	}
	if item.Channel == "" {
		item.Channel = "stable"
	}
	if item.Source == "" {
		item.Source = "local"
	}
	if hasExisting {
		item.InstalledAt = existing.InstalledAt
		item.Enabled = existing.Enabled
		item.AutomaticChecks = existing.AutomaticChecks
		item.AutomaticInstall = existing.AutomaticInstall
		item.Source = existing.Source
		if forced && sourceConflict && req.Source != "" {
			item.Source = req.Source
		}
		item.Bundled = existing.Bundled || req.Bundled
		item.PreviousVersion = existing.ActiveVersion
		item.PreviousPublisherKey = existing.PinnedPublisherKey
		item.PreviousFingerprint = existing.PublisherFingerprint
		item.PreviousDigest = existing.InstalledDigest
		item.PreviousContent = existing.ContentDigest
		item.PreviousBinary = existing.BinaryDigest
		item.PreviousSize = existing.PackageSize
		item.SkippedVersion = existing.SkippedVersion
		item.PublisherFingerprint = plugin.PublisherFingerprint(parsed.PublisherKey)
	}
	if parsed.RotatedKey != "" {
		item.PinnedPublisherKey = parsed.RotatedKey
		item.PublisherFingerprint = plugin.PublisherFingerprint(parsed.RotatedKey)
	}
	if forced {
		if finalKey != m.officialKey() {
			item.Bundled = false
		} else if sourceConflict && req.Source != "bundled" {
			item.Bundled = false
		}
	}

	if err := m.checkDiskSpace(parsed); err != nil {
		return plugin.Installation{}, err
	}
	finalDir, err := m.writeVersion(ctx, parsed)
	if err != nil {
		return plugin.Installation{}, err
	}
	rollbackDir := func() { _ = os.RemoveAll(finalDir) }
	if err := ctx.Err(); err != nil {
		rollbackDir()
		return plugin.Installation{}, err
	}
	if !hasExisting {
		if err := m.repo.PutPluginInstallation(item); err != nil {
			rollbackDir()
			return plugin.Installation{}, err
		}
		if forced {
			m.recordLifecycle(item, "trust_override", "success", "forced install mismatch: "+describeMismatches(mismatches))
		}
		m.recordLifecycle(item, "install", "success", "fresh install")
		m.notifyChange()
		return item, nil
	}
	wasRunning := m.isProcessAlive(existing.ID)
	m.mu.RLock()
	wasQuarantined := m.quarantined[existing.ID]
	m.mu.RUnlock()
	if existing.Enabled {
		m.cancelPendingStart(existing.ID)
		m.runtimeGate.Lock()
		oldProcess := m.detachProcess(existing.ID)
		stopErr := m.stopDetachedProcess(ctx, existing.ID, oldProcess)
		if stopErr != nil {
			m.retainFailedStop(existing.ID, oldProcess, stopErr)
			m.runtimeGate.Unlock()
			rollbackDir()
			m.notifyChange()
			return plugin.Installation{}, fmt.Errorf("停止旧版本插件失败: %w", stopErr)
		}
		if err := ctx.Err(); err != nil {
			m.runtimeGate.Unlock()
			rollbackDir()
			if wasRunning {
				m.restartPluginProcess(existing)
			}
			return plugin.Installation{}, err
		}
		putErr := m.repo.PutPluginInstallation(item)
		m.runtimeGate.Unlock()
		if putErr != nil {
			rollbackDir()
			if wasRunning {
				m.restartPluginProcess(existing)
			}
			return plugin.Installation{}, putErr
		}
	} else if err := m.repo.PutPluginInstallation(item); err != nil {
		rollbackDir()
		return plugin.Installation{}, err
	}
	if existing.Enabled {
		_, startErr := m.ensureProcess(ctx, item, true)
		if startErr != nil {
			rollback := existing
			rollback.UpdatedAt = m.now()
			rollback.LastError = security.Redact(startErr.Error())
			rollback.RolledBackVersion = item.ActiveVersion
			rollback.PreviousVersion = ""
			m.cancelPendingStart(existing.ID)
			m.runtimeGate.Lock()
			_ = m.stopDetachedProcess(ctx, existing.ID, m.detachProcess(existing.ID))
			_ = os.RemoveAll(finalDir)
			_ = m.repo.PutPluginInstallation(rollback)
			m.runtimeGate.Unlock()
			m.mu.Lock()
			if !wasRunning {
				delete(m.processes, item.ID)
			}
			m.startupErrors[item.ID] = ""
			m.mu.Unlock()
			if wasRunning || (existing.Manifest.Runtime.Activation == plugin.ActivationBackground && !wasQuarantined) {
				m.restartPluginProcess(rollback)
			}
			m.recordLifecycle(rollback, "rollback", "failed", "new version handshake failed")
			m.notifyChange()
			return plugin.Installation{}, fmt.Errorf("启动更新后的插件失败，已回滚到 %s: %w", existing.ActiveVersion, startErr)
		}
		if item.Manifest.Runtime.Activation == plugin.ActivationLazy && !wasRunning {
			_ = m.stopProcess(ctx, item.ID)
		}
	}
	m.mu.Lock()
	m.quarantined[item.ID] = false
	m.crashTimes[item.ID] = nil
	m.startupErrors[item.ID] = ""
	if rt := m.processes[item.ID]; rt != nil && rt.process == nil {
		delete(m.processes, item.ID)
	}
	delete(m.sessions, item.ID)
	delete(m.lastSession, item.ID)
	m.deletePluginLeasesLocked(item.ID)
	m.mu.Unlock()
	detail := "activated " + item.ActiveVersion
	if parsed.RotatedKey != "" {
		oldFingerprint := existing.PublisherFingerprint
		if oldFingerprint == "" {
			oldFingerprint = plugin.PublisherFingerprint(existing.PinnedPublisherKey)
		}
		newFingerprint := item.PublisherFingerprint
		detail += "; publisher key rotated " + oldFingerprint + " -> " + newFingerprint
		m.recordLifecycle(item, "key_rotation", "success", "publisher key "+oldFingerprint+" -> "+newFingerprint)
	}
	if forced {
		oldFingerprint := existing.PublisherFingerprint
		if oldFingerprint == "" {
			oldFingerprint = plugin.PublisherFingerprint(existing.PinnedPublisherKey)
		}
		overrideDetail := "forced update mismatch: " + describeMismatches(mismatches) + "; pub " + oldFingerprint + " -> " + item.PublisherFingerprint + "; source " + existing.Source + " -> " + item.Source
		m.recordLifecycle(item, "trust_override", "success", overrideDetail)
		if finalKey != existing.PinnedPublisherKey {
			detail += "; forced publisher key override"
		}
		if sourceConflict {
			detail += "; forced source change"
		}
	}
	m.recordLifecycle(item, "update", "success", detail)
	m.notifyChange()
	return item, nil
}

func (m *Manager) restartPluginProcess(item plugin.Installation) {
	timeout := 15 * time.Second
	if health := time.Duration(item.Manifest.Runtime.HealthTimeoutMs) * time.Millisecond; health+5*time.Second > timeout {
		timeout = health + 5*time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, _ = m.ensureProcess(ctx, item, true)
}

func (m *Manager) checkDiskSpace(parsed ParsedPackage) error {
	freeFn := m.config.FreeDisk
	if freeFn == nil {
		return nil
	}
	free, err := freeFn(m.repoRoot())
	if err != nil {
		return nil
	}
	needed := uint64(0)
	for _, data := range parsed.Files {
		needed += uint64(len(data))
	}
	needed = needed*2 + 1<<20
	if free < needed {
		return fmt.Errorf("磁盘空间不足: 需要至少 %d 字节，可用 %d 字节", needed, free)
	}
	return nil
}

func (m *Manager) writeVersion(ctx context.Context, parsed ParsedPackage) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	final := m.versionDir(parsed.Preview.ID, parsed.Preview.Version)
	staging := filepath.Join(m.repoRoot(), ".staging", parsed.Preview.ID, parsed.Preview.Version+"-"+randomID(6))
	if err := ensurePrivateDir(staging); err != nil {
		return "", err
	}
	cleanup := func() {
		_ = os.RemoveAll(staging)
	}
	names := make([]string, 0, len(parsed.Files))
	for name := range parsed.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			cleanup()
			return "", err
		}
		if !safeMarketRelativePath(name) {
			cleanup()
			return "", fmt.Errorf("插件文件路径无效: %s", name)
		}
		target := filepath.Join(staging, filepath.FromSlash(name))
		if err := ensurePrivateDir(filepath.Dir(target)); err != nil {
			cleanup()
			return "", err
		}
		mode := os.FileMode(0o600)
		if name == parsed.Preview.Runtime.Binary || strings.HasPrefix(name, "bin/") {
			mode = 0o700
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			cleanup()
			return "", err
		}
		if _, err := f.Write(parsed.Files[name]); err != nil {
			_ = f.Close()
			cleanup()
			return "", err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			cleanup()
			return "", err
		}
		if err := f.Close(); err != nil {
			cleanup()
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return "", err
	}
	actualDigest, actualBinary, err := m.directoryDigests(staging, parsed.Preview.Runtime.Binary)
	if err != nil {
		cleanup()
		return "", err
	}
	wantDigest, _ := packageContentDigest(parsed.Files)
	if actualDigest != wantDigest {
		cleanup()
		return "", errors.New("暂存插件内容摘要与验签结果不一致")
	}
	wantBinary := sha256.Sum256(parsed.Files[parsed.Preview.Runtime.Binary])
	if actualBinary != hex.EncodeToString(wantBinary[:]) {
		cleanup()
		return "", errors.New("暂存插件可执行文件摘要不一致")
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return "", err
	}
	if err := ensurePrivateDir(filepath.Dir(final)); err != nil {
		cleanup()
		return "", err
	}
	backup := ""
	if _, err := os.Stat(final); err == nil {
		backup = filepath.Join(m.repoRoot(), ".trash", parsed.Preview.ID, filepath.Base(final)+"-"+randomID(6))
		if err := ensurePrivateDir(filepath.Dir(backup)); err != nil {
			cleanup()
			return "", err
		}
		if err := os.Rename(final, backup); err != nil {
			cleanup()
			return "", err
		}
	}
	if err := os.Rename(staging, final); err != nil {
		cleanup()
		if backup != "" {
			_ = os.Rename(backup, final)
		}
		return "", err
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return final, nil
}

func (m *Manager) directoryDigests(root, binary string) (string, string, error) {
	type digestRecord struct {
		name   string
		digest string
		size   int64
	}
	var files []digestRecord
	count := 0
	var total int64
	binaryDigest := ""
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("插件目录包含符号链接")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("插件目录包含非普通文件")
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.Count(rel, "/")+1 > maxPackageDepth {
			return errors.New("插件目录路径层级过深")
		}
		count++
		if count > maxPackageFiles {
			return errors.New("插件目录文件数量超过上限")
		}
		if info.Size() < 0 || info.Size() > maxPackageFileBytes {
			return fmt.Errorf("插件目录文件超过上限: %s", rel)
		}
		total += info.Size()
		if total > maxExtractedBytes {
			return errors.New("插件目录大小超过上限")
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		hash := sha256.New()
		copied, copyErr := io.Copy(hash, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if copied != info.Size() {
			return fmt.Errorf("插件目录文件在读取时发生变化: %s", rel)
		}
		sumHex := hex.EncodeToString(hash.Sum(nil))
		files = append(files, digestRecord{name: rel, digest: sumHex, size: copied})
		if rel == binary {
			binaryDigest = sumHex
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if binaryDigest == "" {
		return "", "", errors.New("插件目录缺少声明的运行文件")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	hash := sha256.New()
	for _, file := range files {
		if file.name == "signature.json" || file.name == "manifest.json" {
			continue
		}
		fmt.Fprintf(hash, "%s\x00%d\x00%s\x00", file.name, file.size, file.digest)
	}
	return hex.EncodeToString(hash.Sum(nil)), binaryDigest, nil
}

func (m *Manager) verifyInstalledVersion(item plugin.Installation) (string, error) {
	dir := m.versionDir(item.ID, item.ActiveVersion)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("插件版本目录不可用: %s", item.ActiveVersion)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("插件版本目录权限过宽")
	}
	exe, err := safeJoin(dir, item.Manifest.Runtime.Binary)
	if err != nil {
		return "", err
	}
	exeInfo, err := os.Stat(exe)
	if err != nil || !exeInfo.Mode().IsRegular() {
		return "", errors.New("插件可执行文件不可用")
	}
	if runtime.GOOS != "windows" && exeInfo.Mode().Perm()&0o111 == 0 {
		return "", errors.New("插件可执行文件缺少执行权限")
	}
	contentDigest, binaryDigest, err := m.directoryDigests(dir, item.Manifest.Runtime.Binary)
	if err != nil {
		return "", err
	}
	if item.ContentDigest != "" && contentDigest != item.ContentDigest {
		return "", errors.New("插件安装文件摘要不一致，可能已被修改")
	}
	if item.BinaryDigest != "" && binaryDigest != item.BinaryDigest {
		return "", errors.New("插件可执行文件摘要不一致，已拒绝启动")
	}
	return exe, nil
}

func (m *Manager) isProcessAlive(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rt := m.processes[id]
	if rt == nil || rt.process == nil {
		return false
	}
	select {
	case <-rt.process.Done():
		return false
	default:
		return true
	}
}

func (m *Manager) ensureProcess(ctx context.Context, item plugin.Installation, force bool) (*PluginProcess, error) {
	return m.ensureProcessMode(ctx, item, force, false)
}

func (m *Manager) ensureProcessForUpdate(ctx context.Context, item plugin.Installation) (*PluginProcess, error) {
	return m.ensureProcessMode(ctx, item, false, true)
}

func (m *Manager) ensureProcessMode(ctx context.Context, item plugin.Installation, force, allowDisabled bool) (*PluginProcess, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.runtimeGate.RLock()
	defer m.runtimeGate.RUnlock()
	m.startGate.RLock()
	defer m.startGate.RUnlock()
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return nil, errors.New("插件管理器已关闭")
	}
	lock := m.startLock(item.ID)
	lock.Lock()
	defer lock.Unlock()
	current, currentErr := m.repo.PluginInstallation(item.ID)
	if currentErr != nil {
		if errors.Is(currentErr, domain.ErrNotFound) {
			return nil, errPluginUninstalled
		}
		return nil, fmt.Errorf("读取插件安装记录: %w", currentErr)
	}
	if !current.Enabled && !allowDisabled {
		return nil, errPluginNotEnabled
	}
	if current.ActiveVersion != item.ActiveVersion ||
		(item.InstalledDigest != "" && current.InstalledDigest != "" && current.InstalledDigest != item.InstalledDigest) {
		return nil, errPluginVersionChanged
	}
	item = current
	m.mu.RLock()
	if rt := m.processes[item.ID]; rt != nil && rt.process != nil {
		select {
		case <-rt.process.Done():
		default:
			p := rt.process
			m.mu.RUnlock()
			if p.Stopping() {
				return nil, errors.New("插件进程仍在停止")
			}
			return p, nil
		}
	}
	quarantined := m.quarantined[item.ID]
	m.mu.RUnlock()
	if quarantined && !force {
		return nil, errors.New("插件已隔离，请手动重启")
	}
	exe, err := m.verifyInstalledVersion(item)
	if err != nil {
		m.setRuntimeError(item.ID, err.Error())
		return nil, permanentPluginError(err)
	}
	if err := plugin.ValidateManifest(item.Manifest, m.config.Target); err != nil {
		m.setRuntimeError(item.ID, err.Error())
		return nil, permanentPluginError(err)
	}
	if item.Manifest.MinHostVersion != "" && plugin.CompareVersions(m.config.HostVersion, item.Manifest.MinHostVersion) < 0 {
		err := fmt.Errorf("插件需要 mterm %s 或更高版本", item.Manifest.MinHostVersion)
		m.setRuntimeError(item.ID, err.Error())
		return nil, permanentPluginError(err)
	}
	if item.Manifest.Config != nil {
		schema, schemaErr := m.readFileLocked(item, item.Manifest.Config.Schema)
		if schemaErr != nil {
			err := fmt.Errorf("读取插件配置 Schema 失败: %w", schemaErr)
			m.setRuntimeError(item.ID, err.Error())
			return nil, permanentPluginError(err)
		}
		configRaw, configErr := m.Config(context.Background(), item.ID)
		if configErr != nil {
			err := fmt.Errorf("读取插件配置失败: %w", configErr)
			m.setRuntimeError(item.ID, err.Error())
			return nil, err
		}
		if validateErr := plugin.ValidateConfig(schema, configRaw); validateErr != nil {
			err := fmt.Errorf("插件配置无效: %w", validateErr)
			m.setRuntimeError(item.ID, err.Error())
			return nil, permanentPluginError(err)
		}
	}
	entries := make([]pluginapi.Entry, 0, len(item.Manifest.Entries))
	for _, e := range item.Manifest.Entries {
		entries = append(entries, pluginapi.Entry{ID: e.ID, Location: e.Location, Label: e.Label, Icon: e.Icon, Surface: e.Surface, Scope: e.Scope, Priority: e.Priority})
	}
	limits := item.Manifest.Resources.Normalized()
	timeout := time.Duration(limits.RequestTimeoutMs) * time.Millisecond
	cfg := ProcessConfig{
		ID: item.ID, Version: item.ActiveVersion, Target: m.config.Target,
		HostVersion: m.config.HostVersion, Locale: m.config.Locale, Executable: exe,
		DataDir: m.dataDir(item.ID), Permissions: append([]string(nil), item.ActivePermissions()...),
		Entries: entries, HostMethods: hostMethodCatalog(), HealthTimeout: time.Duration(item.Manifest.Runtime.HealthTimeoutMs) * time.Millisecond,
		RequestTimeout: timeout, MaxInflight: limits.MaxInflight, MaxLogBytes: limits.MaxLogBytes,
		Lifecycle: m.rootCtx,
		HostHandler: func(callCtx context.Context, method string, params json.RawMessage) (any, error) {
			return m.handleHostCall(callCtx, item, method, params)
		},
		OnLog: func(line string) { m.appendLog(item.ID, line) },
		OnEvent: func(event pluginapi.UIEvent) {
			if event.Kind != "" {
				m.notifyChange()
			}
		},
	}
	if config, configErr := m.Config(context.Background(), item.ID); configErr == nil {
		cfg.Config = config
	}
	gen := m.nextGeneration(item.ID)
	cfg.OnExit = func(exitErr error) { m.handleProcessExit(item.ID, gen, exitErr) }
	m.mu.Lock()
	m.startupErrors[item.ID] = ""
	m.mu.Unlock()
	startCtx := ctx
	var timeoutCancel context.CancelFunc
	healthTimeout := time.Duration(item.Manifest.Runtime.HealthTimeoutMs) * time.Millisecond
	if healthTimeout <= 0 {
		healthTimeout = 3 * time.Second
	}
	if _, ok := ctx.Deadline(); !ok {
		startCtx, timeoutCancel = context.WithTimeout(ctx, healthTimeout+5*time.Second)
		defer timeoutCancel()
	}
	runCtx, startCancel := context.WithCancel(startCtx)
	m.mu.Lock()
	m.startCancels[item.ID] = startCancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.startCancels, item.ID)
		m.mu.Unlock()
		startCancel()
	}()
	latest, latestErr := m.repo.PluginInstallation(item.ID)
	if latestErr != nil {
		if errors.Is(latestErr, domain.ErrNotFound) {
			return nil, errPluginUninstalled
		}
		return nil, fmt.Errorf("读取插件安装记录: %w", latestErr)
	}
	if !latest.Enabled && !allowDisabled {
		return nil, errPluginNotEnabled
	}
	if latest.ActiveVersion != item.ActiveVersion ||
		(item.InstalledDigest != "" && latest.InstalledDigest != "" && latest.InstalledDigest != item.InstalledDigest) {
		return nil, errPluginVersionChanged
	}
	if err := runCtx.Err(); err != nil {
		return nil, err
	}
	p, err := StartProcess(runCtx, cfg)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(runCtx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return nil, err
		}
		m.setRuntimeError(item.ID, err.Error())
		return nil, err
	}
	rt := &runtimeRecord{
		process: p, state: application.PluginStateRunning, healthy: true,
		started: m.now(), capabilities: append([]string(nil), p.InitializeResult().Capabilities...),
	}
	m.mu.Lock()
	m.processes[item.ID] = rt
	m.mu.Unlock()
	m.appendLog(item.ID, "插件进程已启动，PID="+fmt.Sprint(p.PID()))
	m.notifyChange()
	return p, nil
}

func (m *Manager) nextGeneration(id string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.restartGen[id]++
	return m.restartGen[id]
}

func (m *Manager) startLock(id string) *sync.Mutex {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	lock := m.startLocks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		m.startLocks[id] = lock
	}
	return lock
}

func (m *Manager) cancelPendingStart(id string) {
	m.mu.Lock()
	cancel := m.startCancels[id]
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Manager) setRuntimeError(id, message string) {
	m.mu.Lock()
	rt := m.processes[id]
	if rt == nil {
		rt = &runtimeRecord{}
		m.processes[id] = rt
	}
	rt.state = application.PluginStateError
	rt.healthy = false
	rt.lastError = security.Redact(message)
	rt.process = nil
	m.startupErrors[id] = security.Redact(message)
	m.mu.Unlock()
	m.appendLog(id, "插件错误: "+message)
	m.notifyChange()
}

func (m *Manager) handleProcessExit(id string, gen uint64, exitErr error) {
	m.mu.Lock()
	if m.closed || m.restartGen[id] != gen {
		m.mu.Unlock()
		return
	}
	rt := m.processes[id]
	if rt == nil || rt.process == nil {
		m.mu.Unlock()
		return
	}
	rt.process = nil
	rt.healthy = false
	rt.state = application.PluginStateError
	if exitErr != nil {
		rt.lastError = security.Redact("插件进程异常退出: " + exitErr.Error())
	} else {
		rt.lastError = "插件进程已退出"
	}
	m.mu.Unlock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil || !item.Enabled {
		return
	}
	m.recordCrashAndSchedule(item)
}

func (m *Manager) recordCrashAndSchedule(item plugin.Installation) {
	now := m.config.Now().UTC()
	m.mu.Lock()
	if m.closed || !item.Enabled || m.quarantined[item.ID] {
		m.mu.Unlock()
		return
	}
	times := append(m.crashTimes[item.ID], now)
	pruned := times[:0]
	for _, t := range times {
		if now.Sub(t) <= crashWindow {
			pruned = append(pruned, t)
		}
	}
	m.crashTimes[item.ID] = pruned
	if len(pruned) >= crashQuarantine {
		m.quarantined[item.ID] = true
		rt := m.processes[item.ID]
		if rt == nil {
			rt = &runtimeRecord{}
			m.processes[item.ID] = rt
		}
		rt.state = application.PluginStateQuarantined
		rt.healthy = false
		rt.process = nil
		rt.lastError = "插件连续崩溃，已隔离"
		m.mu.Unlock()
		m.appendLog(item.ID, "插件连续崩溃，进入隔离状态")
		m.recordLifecycle(item, "crash_quarantine", "denied", "continuous crashes")
		m.notifyChange()
		return
	}
	delay := m.config.UpdateRetryBase
	for i := 1; i < len(pruned); i++ {
		delay *= 2
		if delay > 30*time.Second {
			delay = 30 * time.Second
			break
		}
	}
	m.mu.Unlock()
	m.scheduleRestart(item, delay)
	m.notifyChange()
}

func (m *Manager) scheduleRestart(item plugin.Installation, delay time.Duration) {
	m.mu.Lock()
	if m.closed || !item.Enabled {
		m.mu.Unlock()
		return
	}
	if old := m.restartTimers[item.ID]; old != nil {
		old.Stop()
	}
	m.restartTimers[item.ID] = time.AfterFunc(delay, func() {
		m.mu.Lock()
		if m.closed || m.rootCtx.Err() != nil {
			m.mu.Unlock()
			return
		}
		m.wg.Add(1)
		m.mu.Unlock()
		defer m.wg.Done()
		current, err := m.repo.PluginInstallation(item.ID)
		if err != nil || !current.Enabled {
			return
		}
		m.mu.RLock()
		quarantined := m.quarantined[item.ID]
		m.mu.RUnlock()
		if quarantined {
			return
		}
		ctx, cancel := context.WithTimeout(m.rootCtx, 10*time.Second)
		_, err = m.ensureProcess(ctx, current, false)
		cancel()
		if err != nil {
			if !isPluginTransitionError(err) && m.rootCtx.Err() == nil {
				m.recordCrashAndSchedule(current)
			}
		}
	})
	m.mu.Unlock()
}

func (m *Manager) currentGeneration(id string) uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.restartGen[id]
}

func (m *Manager) Restore(ctx context.Context) error {
	ctx, done, ok := m.beginOperation(ctx)
	if !ok {
		return errors.New("插件管理器已关闭")
	}
	defer done()
	items, err := m.repo.PluginInstallations()
	if err != nil {
		return err
	}
	var errs []error
	for _, item := range items {
		if !item.Enabled {
			continue
		}
		if err := plugin.ValidateManifest(item.Manifest, m.config.Target); err != nil {
			m.mu.Lock()
			m.startupErrors[item.ID] = security.Redact(err.Error())
			m.mu.Unlock()
			errs = append(errs, fmt.Errorf("%s: %w", item.ID, err))
			continue
		}
		if item.Manifest.MinHostVersion != "" && plugin.CompareVersions(m.config.HostVersion, item.Manifest.MinHostVersion) < 0 {
			message := fmt.Sprintf("插件需要 mterm %s 或更高版本", item.Manifest.MinHostVersion)
			m.mu.Lock()
			m.startupErrors[item.ID] = message
			m.mu.Unlock()
			errs = append(errs, fmt.Errorf("%s: %s", item.ID, message))
			continue
		}
		if item.Manifest.Config != nil {
			schema, schemaErr := m.readFileLocked(item, item.Manifest.Config.Schema)
			if schemaErr != nil {
				m.mu.Lock()
				m.startupErrors[item.ID] = "配置 Schema 不可用"
				m.mu.Unlock()
				errs = append(errs, fmt.Errorf("%s: %w", item.ID, schemaErr))
				continue
			}
			config, configErr := m.Config(ctx, item.ID)
			if configErr == nil {
				configErr = plugin.ValidateConfig(schema, config)
			}
			if configErr != nil {
				m.mu.Lock()
				m.startupErrors[item.ID] = security.Redact(configErr.Error())
				m.mu.Unlock()
				errs = append(errs, fmt.Errorf("%s: %w", item.ID, configErr))
				continue
			}
		}
		if _, err := m.verifyInstalledVersion(item); err != nil {
			m.mu.Lock()
			m.startupErrors[item.ID] = security.Redact(err.Error())
			m.mu.Unlock()
			errs = append(errs, fmt.Errorf("%s: %w", item.ID, err))
			continue
		}
		if item.Manifest.Runtime.Activation == plugin.ActivationBackground {
			itemCopy := item
			m.mu.Lock()
			if m.closed {
				m.mu.Unlock()
				continue
			}
			m.processes[item.ID] = &runtimeRecord{state: application.PluginStateStarting, healthy: false}
			m.wg.Add(1)
			m.mu.Unlock()
			go func() {
				defer m.wg.Done()
				runCtx, cancel := context.WithTimeout(m.rootCtx, 15*time.Second)
				defer cancel()
				if _, startErr := m.ensureProcess(runCtx, itemCopy, false); startErr != nil {
					m.mu.Lock()
					m.startupErrors[itemCopy.ID] = security.Redact(startErr.Error())
					m.mu.Unlock()
					if !isPluginTransitionError(startErr) && m.rootCtx.Err() == nil {
						m.recordCrashAndSchedule(itemCopy)
					}
					m.notifyChange()
				}
			}()
		}
	}
	m.notifyChange()
	return errors.Join(errs...)
}

func (m *Manager) Enable(ctx context.Context, id string) error {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return err
	}
	if err := plugin.ValidateManifest(item.Manifest, m.config.Target); err != nil {
		return err
	}
	if item.Manifest.MinHostVersion != "" && plugin.CompareVersions(m.config.HostVersion, item.Manifest.MinHostVersion) < 0 {
		return fmt.Errorf("插件需要 mterm %s 或更高版本", item.Manifest.MinHostVersion)
	}
	if _, err := m.verifyInstalledVersion(item); err != nil {
		return err
	}
	if item.Manifest.Config != nil {
		schema, err := m.readFileLocked(item, item.Manifest.Config.Schema)
		if err != nil {
			return err
		}
		config, err := m.Config(ctx, id)
		if err != nil {
			return err
		}
		if err := plugin.ValidateConfig(schema, config); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.quarantined[id] = false
	m.crashTimes[id] = nil
	m.startupErrors[id] = ""
	if rt := m.processes[id]; rt != nil && rt.process == nil {
		delete(m.processes, id)
	}
	m.mu.Unlock()
	item.Enabled = true
	item.UpdatedAt = m.now()
	item.LastError = ""
	item.RolledBackVersion = ""
	if err := m.repo.PutPluginInstallation(item); err != nil {
		return err
	}
	m.notifyChange()
	if item.Manifest.Runtime.Activation == plugin.ActivationBackground {
		if _, err := m.ensureProcess(ctx, item, true); err != nil {
			item.Enabled = false
			item.LastError = security.Redact(err.Error())
			item.UpdatedAt = m.now()
			_ = m.repo.PutPluginInstallation(item)
			m.notifyChange()
			m.recordLifecycle(item, "enable", "error", "background process start failed")
			return err
		}
	}
	m.recordLifecycle(item, "enable", "success", "")
	return nil
}

func (m *Manager) Disable(ctx context.Context, id string) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return err
	}
	item.Enabled = false
	item.UpdatedAt = m.now()
	if err := m.repo.PutPluginInstallation(item); err != nil {
		return err
	}
	m.mu.Lock()
	m.quarantined[id] = false
	m.crashTimes[id] = nil
	if timer := m.restartTimers[id]; timer != nil {
		timer.Stop()
		delete(m.restartTimers, id)
	}
	delete(m.sessions, id)
	delete(m.lastSession, id)
	m.deletePluginLeasesLocked(id)
	m.mu.Unlock()
	stopErr := m.stopProcess(ctx, id)
	if stopErr != nil {
		item.LastError = security.Redact("停止插件失败: " + stopErr.Error())
		_ = m.repo.PutPluginInstallation(item)
		m.recordLifecycle(item, "disable", "error", item.LastError)
	} else {
		m.recordLifecycle(item, "disable", "success", "")
	}
	m.notifyChange()
	return stopErr
}

func (m *Manager) Restart(ctx context.Context, id string) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return err
	}
	if !item.Enabled {
		return errPluginNotEnabled
	}
	if stopErr := m.stopProcess(ctx, id); stopErr != nil {
		m.recordLifecycle(item, "restart", "error", stopErr.Error())
		return stopErr
	}
	m.mu.Lock()
	m.quarantined[id] = false
	m.crashTimes[id] = nil
	m.startupErrors[id] = ""
	m.mu.Unlock()
	_, err = m.ensureProcess(ctx, item, true)
	if err != nil {
		m.recordLifecycle(item, "restart", "error", err.Error())
		if !isPluginTransitionError(err) {
			m.recordCrashAndSchedule(item)
		}
		return err
	}
	if item.LastError != "" {
		item.LastError = ""
		item.UpdatedAt = m.now()
		_ = m.repo.PutPluginInstallation(item)
	}
	m.recordLifecycle(item, "restart", "success", "")
	return nil
}

func (m *Manager) detachProcess(id string) *PluginProcess {
	m.mu.Lock()
	rt := m.processes[id]
	delete(m.processes, id)
	m.startupErrors[id] = ""
	m.mu.Unlock()
	if rt == nil || rt.process == nil {
		return nil
	}
	return rt.process
}

func (m *Manager) stopDetachedProcess(ctx context.Context, id string, p *PluginProcess) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stopCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := p.Stop(stopCtx)
	if err != nil {
		m.appendLog(id, "停止插件进程失败: "+err.Error())
		return err
	}
	m.appendLog(id, "插件进程已停止")
	return nil
}

func (m *Manager) stopProcess(ctx context.Context, id string) error {
	m.cancelPendingStart(id)
	m.runtimeGate.Lock()
	process := m.detachProcess(id)
	stopErr := m.stopDetachedProcess(ctx, id, process)
	if stopErr != nil {
		m.retainFailedStop(id, process, stopErr)
	}
	m.runtimeGate.Unlock()
	if stopErr != nil {
		m.notifyChange()
	}
	return stopErr
}

func (m *Manager) retainFailedStop(id string, process *PluginProcess, stopErr error) {
	if process == nil || stopErr == nil {
		return
	}
	m.mu.Lock()
	if existing := m.processes[id]; existing != nil && existing.process != nil {
		m.mu.Unlock()
		return
	}
	message := security.Redact("停止插件失败: " + stopErr.Error())
	record := &runtimeRecord{state: application.PluginStateError, healthy: false, lastError: message}
	select {
	case <-process.Done():
	default:
		record.process = process
	}
	m.processes[id] = record
	m.startupErrors[id] = message
	m.mu.Unlock()
}

func (m *Manager) Uninstall(ctx context.Context, id string, removeData bool) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return err
	}
	m.cancelPendingStart(id)
	m.runtimeGate.Lock()
	oldProcess := m.detachProcess(id)
	stopErr := m.stopDetachedProcess(ctx, id, oldProcess)
	if stopErr != nil {
		m.retainFailedStop(id, oldProcess, stopErr)
		m.runtimeGate.Unlock()
		m.recordLifecycle(item, "uninstall", "error", "stop: "+stopErr.Error())
		m.notifyChange()
		return fmt.Errorf("停止插件失败: %w", stopErr)
	}
	deleteErr := m.repo.DeletePluginInstallation(id)
	m.runtimeGate.Unlock()
	if deleteErr != nil {
		if item.Enabled {
			m.restartPluginProcess(item)
		}
		m.recordLifecycle(item, "uninstall", "error", "delete: "+deleteErr.Error())
		return deleteErr
	}
	var cleanupErrs []error
	m.clearPrepared(id)
	m.mu.Lock()
	if timer := m.restartTimers[id]; timer != nil {
		timer.Stop()
		delete(m.restartTimers, id)
	}
	delete(m.quarantined, id)
	delete(m.crashTimes, id)
	delete(m.startupErrors, id)
	delete(m.updates, id)
	delete(m.updateFailures, id)
	delete(m.nextUpdateAt, id)
	delete(m.sessions, id)
	delete(m.lastSession, id)
	m.deletePluginLeasesLocked(id)
	m.mu.Unlock()
	m.logMu.Lock()
	if logFile := m.logFiles[id]; logFile != nil {
		_ = logFile.Close()
		delete(m.logFiles, id)
	}
	delete(m.logs, id)
	delete(m.logBytes, id)
	m.logMu.Unlock()
	if removeData {
		if err := m.repo.DeleteAllPluginState(id); err != nil {
			cleanupErrs = append(cleanupErrs, err)
		}
		if err := m.repo.DeletePluginState(hostStateOwner, hostConfigPrefix+id); err != nil {
			cleanupErrs = append(cleanupErrs, err)
		}
		if err := m.repo.DeletePluginCredentials(id); err != nil {
			cleanupErrs = append(cleanupErrs, err)
		}
		if err := os.RemoveAll(m.dataDir(id)); err != nil {
			cleanupErrs = append(cleanupErrs, err)
		}
	}
	versionRoot := filepath.Join(m.repoRoot(), filepath.FromSlash(id))
	if _, statErr := os.Stat(versionRoot); statErr == nil {
		trash := filepath.Join(m.repoRoot(), ".trash", id+"-"+randomID(6))
		if err := ensurePrivateDir(filepath.Dir(trash)); err != nil {
			cleanupErrs = append(cleanupErrs, err)
		} else if err := os.Rename(versionRoot, trash); err != nil {
			if removeErr := os.RemoveAll(versionRoot); removeErr != nil {
				cleanupErrs = append(cleanupErrs, removeErr)
			}
		} else if err := os.RemoveAll(trash); err != nil {
			cleanupErrs = append(cleanupErrs, err)
		}
	}
	remove := "keep_data"
	if removeData {
		remove = "remove_data"
	}
	cleanupErr := errors.Join(cleanupErrs...)
	if cleanupErr != nil {
		m.recordLifecycle(item, "uninstall", "error", remove+": "+cleanupErr.Error())
	} else {
		m.recordLifecycle(item, "uninstall", "success", remove)
	}
	m.notifyChange()
	return cleanupErr
}

func (m *Manager) SetPermissions(ctx context.Context, id string, permissions []string) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return err
	}
	granted, err := plugin.NormalizePermissions(permissions)
	if err != nil {
		return err
	}
	for _, p := range granted {
		if !containsString(item.Permissions, p) {
			return fmt.Errorf("插件未声明权限: %s", p)
		}
	}
	wasRunning := m.isProcessAlive(id)
	old := append([]string(nil), item.GrantedPermissions...)
	previous := item
	item.GrantedPermissions = granted
	item.UpdatedAt = m.now()
	m.cancelPendingStart(id)
	m.runtimeGate.Lock()
	oldProcess := m.detachProcess(id)
	stopErr := m.stopDetachedProcess(ctx, id, oldProcess)
	if stopErr != nil {
		m.retainFailedStop(id, oldProcess, stopErr)
		m.runtimeGate.Unlock()
		m.notifyChange()
		return fmt.Errorf("停止插件失败: %w", stopErr)
	}
	putErr := m.repo.PutPluginInstallation(item)
	m.runtimeGate.Unlock()
	if putErr != nil {
		if wasRunning && item.Enabled {
			m.restartPluginProcess(previous)
		}
		return putErr
	}
	if wasRunning && item.Enabled {
		if _, err := m.ensureProcess(ctx, item, true); err != nil {
			item.GrantedPermissions = old
			_ = m.repo.PutPluginInstallation(item)
			m.restartPluginProcess(item)
			return err
		}
	}
	m.mu.Lock()
	delete(m.sessions, id)
	delete(m.lastSession, id)
	m.deletePluginLeasesLocked(id)
	m.mu.Unlock()
	m.recordLifecycle(item, "permissions", "success", strings.Join(granted, ","))
	m.notifyChange()
	return nil
}

func (m *Manager) Rollback(ctx context.Context, id string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return err
	}
	if item.PreviousVersion == "" {
		return errors.New("没有可回滚的上一版本")
	}
	prevDir := m.versionDir(id, item.PreviousVersion)
	if info, statErr := os.Stat(prevDir); statErr != nil || !info.IsDir() {
		return errors.New("上一版本文件已不可用")
	} else if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return errors.New("上一版本目录权限过宽")
	}
	manifestRaw, err := os.ReadFile(filepath.Join(prevDir, "manifest.json"))
	if err != nil {
		return errors.New("上一版本文件已不可用")
	}
	manifest, err := plugin.DecodeManifest(manifestRaw)
	if err != nil {
		return err
	}
	if manifest.ID != item.ID || manifest.Version != item.PreviousVersion {
		return errors.New("上一版本 Manifest 标识不一致")
	}
	if err := plugin.ValidateManifest(manifest, m.config.Target); err != nil {
		return err
	}
	if manifest.MinHostVersion != "" && plugin.CompareVersions(m.config.HostVersion, manifest.MinHostVersion) < 0 {
		return fmt.Errorf("回滚版本需要 mterm %s 或更高版本", manifest.MinHostVersion)
	}
	expectedKey := strings.TrimSpace(item.PreviousPublisherKey)
	if expectedKey == "" {
		expectedKey = strings.TrimSpace(item.PinnedPublisherKey)
	}
	if err := verifyVersionDirectorySignature(prevDir, manifestRaw, expectedKey); err != nil {
		return fmt.Errorf("上一版本签名校验失败: %w", err)
	}
	digest, binaryDigest, err := m.directoryDigests(prevDir, manifest.Runtime.Binary)
	if err != nil {
		return err
	}
	if item.PreviousContent != "" && digest != item.PreviousContent {
		return errors.New("上一版本内容摘要不一致，已拒绝回滚")
	}
	if item.PreviousBinary != "" && binaryDigest != item.PreviousBinary {
		return errors.New("上一版本可执行文件摘要不一致，已拒绝回滚")
	}
	wasRunning := m.isProcessAlive(id)
	previous := item
	activeKey := strings.TrimSpace(previous.PreviousPublisherKey)
	if activeKey == "" {
		activeKey = strings.TrimSpace(previous.PinnedPublisherKey)
	}
	item.ActiveVersion = item.PreviousVersion
	item.Version = manifest.Version
	item.Name = manifest.Name
	item.Manifest = manifest
	normalizedPermissions, _ := plugin.NormalizePermissions(manifest.Permissions)
	item.Permissions = normalizedPermissions
	item.GrantedPermissions = intersectStrings(item.GrantedPermissions, item.Permissions)
	item.PinnedPublisherKey = activeKey
	item.PublisherFingerprint = plugin.PublisherFingerprint(activeKey)
	item.InstalledDigest = previous.PreviousDigest
	item.PackageSize = previous.PreviousSize
	item.ContentDigest = digest
	item.BinaryDigest = binaryDigest
	item.PreviousVersion = previous.ActiveVersion
	item.PreviousPublisherKey = previous.PinnedPublisherKey
	item.PreviousFingerprint = previous.PublisherFingerprint
	item.PreviousDigest = previous.InstalledDigest
	item.PreviousContent = previous.ContentDigest
	item.PreviousBinary = previous.BinaryDigest
	item.PreviousSize = previous.PackageSize
	item.RolledBackVersion = previous.ActiveVersion
	item.UpdatedAt = m.now()
	m.cancelPendingStart(id)
	m.runtimeGate.Lock()
	oldProcess := m.detachProcess(id)
	stopErr := m.stopDetachedProcess(ctx, id, oldProcess)
	if stopErr != nil {
		m.retainFailedStop(id, oldProcess, stopErr)
		m.runtimeGate.Unlock()
		m.notifyChange()
		return fmt.Errorf("停止当前版本插件失败: %w", stopErr)
	}
	putErr := m.repo.PutPluginInstallation(item)
	m.runtimeGate.Unlock()
	if putErr != nil {
		if wasRunning && previous.Enabled {
			m.restartPluginProcess(previous)
		}
		return putErr
	}
	if item.Enabled && (wasRunning || manifest.Runtime.Activation == plugin.ActivationBackground) {
		if _, err := m.ensureProcess(ctx, item, true); err != nil {
			_ = m.repo.PutPluginInstallation(previous)
			m.restartPluginProcess(previous)
			return fmt.Errorf("回滚后启动失败: %w", err)
		}
	}
	m.mu.Lock()
	m.quarantined[id] = false
	m.crashTimes[id] = nil
	m.startupErrors[id] = ""
	delete(m.sessions, id)
	delete(m.lastSession, id)
	m.deletePluginLeasesLocked(id)
	m.mu.Unlock()
	m.recordLifecycle(item, "rollback", "success", "manual rollback to "+item.ActiveVersion)
	m.notifyChange()
	return nil
}

func (m *Manager) Event(ctx context.Context, id, entryID string, session application.PluginSession, event pluginapi.UIEvent) (pluginapi.UIResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return pluginapi.UIResponse{}, err
	}
	if !item.Enabled {
		return pluginapi.UIResponse{}, errPluginNotEnabled
	}
	if entryID == "" {
		entryID = firstEntryID(item.Manifest.Entries)
	}
	if !hasEntry(item.Manifest.Entries, entryID) {
		return pluginapi.UIResponse{}, errors.New("插件入口不存在")
	}
	if event.Kind == "" || len(event.Kind) > 64 || strings.ContainsFunc(event.Kind, unicode.IsControl) {
		return pluginapi.UIResponse{}, errors.New("插件事件无效")
	}
	if err := m.ensureCallable(item.ID); err != nil {
		return pluginapi.UIResponse{}, err
	}
	p, err := m.ensureProcess(ctx, item, false)
	if err != nil {
		if !isPluginTransitionError(err) {
			m.recordCrashAndSchedule(item)
		}
		return pluginapi.UIResponse{}, err
	}
	scopedSession := sessionForPlugin(item, session)
	m.rememberSession(id, pluginSessionValue(scopedSession))
	req := pluginapi.UIRequest{Action: "event", EntryID: entryID, Session: scopedSession, Value: mustJSON(event)}
	endInteractive := func() {}
	if event.Kind == "action" {
		endInteractive = p.BeginInteractive()
	}
	raw, err := p.Call(ctx, pluginapi.MethodUICall, req)
	endInteractive()
	if err != nil {
		return pluginapi.UIResponse{}, err
	}
	return decodeUIResponse(raw)
}

func (m *Manager) Open(ctx context.Context, id, entryID string, session application.PluginSession) (pluginapi.UIResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return pluginapi.UIResponse{}, err
	}
	if !item.Enabled {
		return pluginapi.UIResponse{}, errPluginNotEnabled
	}
	if entryID == "" {
		entryID = firstEntryID(item.Manifest.Entries)
	}
	if !hasEntry(item.Manifest.Entries, entryID) {
		return pluginapi.UIResponse{}, errors.New("插件入口不存在")
	}
	if err := m.ensureCallable(item.ID); err != nil {
		return pluginapi.UIResponse{}, err
	}
	p, err := m.ensureProcess(ctx, item, false)
	if err != nil {
		if !isPluginTransitionError(err) {
			m.recordCrashAndSchedule(item)
		}
		return pluginapi.UIResponse{}, err
	}
	scopedSession := sessionForPlugin(item, session)
	m.rememberSession(id, pluginSessionValue(scopedSession))
	req := pluginapi.UIRequest{Action: "open", EntryID: entryID, Session: scopedSession}
	endInteractive := p.BeginInteractive()
	raw, err := p.Call(ctx, pluginapi.MethodUICall, req)
	endInteractive()
	if err != nil {
		return pluginapi.UIResponse{}, err
	}
	return decodeUIResponse(raw)
}

func (m *Manager) ensureCallable(id string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.quarantined[id] {
		return errors.New("插件已隔离，请手动重启")
	}
	if message := m.startupErrors[id]; message != "" {
		return errors.New("插件当前不可用: " + message)
	}
	if rt := m.processes[id]; rt != nil && rt.process == nil {
		switch rt.state {
		case application.PluginStateError:
			return errors.New("插件当前处于错误状态，请重试或重启")
		case application.PluginStateStarting:
			return errors.New("插件正在启动，请稍后重试")
		}
	}
	return nil
}

func hasEntry(entries []plugin.Entry, id string) bool {
	for _, e := range entries {
		if e.ID == id {
			return true
		}
	}
	return false
}

func firstEntryID(entries []plugin.Entry) string {
	if len(entries) == 0 {
		return ""
	}
	return entries[0].ID
}

func toProtocolSession(s application.PluginSession) *pluginapi.SessionInfo {
	return &pluginapi.SessionInfo{
		Key: s.Key, TabKey: s.TabKey, PaneKey: s.PaneKey, Title: s.Title,
		HostID: s.HostID, HostName: s.HostName, Connected: s.Connected,
		Remote: s.Remote || strings.TrimSpace(s.HostID) != "",
	}
}

func sessionForPlugin(item plugin.Installation, session application.PluginSession) *pluginapi.SessionInfo {
	if !containsString(item.ActivePermissions(), plugin.PermissionSessionContext) {
		return &pluginapi.SessionInfo{
			Key: session.Key, TabKey: session.TabKey, PaneKey: session.PaneKey,
			Remote: session.Remote || strings.TrimSpace(session.HostID) != "",
		}
	}
	return toProtocolSession(session)
}

func pluginSessionValue(info *pluginapi.SessionInfo) application.PluginSession {
	if info == nil {
		return application.PluginSession{}
	}
	return application.PluginSession{
		Key: info.Key, TabKey: info.TabKey, PaneKey: info.PaneKey, Title: info.Title,
		HostID: info.HostID, HostName: info.HostName, Connected: info.Connected, Remote: info.Remote,
	}
}

func (m *Manager) decodeConfigSchema(item plugin.Installation) ([]byte, error) {
	if item.Manifest.Config == nil {
		return nil, nil
	}
	return m.readFileLocked(item, item.Manifest.Config.Schema)
}

func (m *Manager) Config(ctx context.Context, id string) (json.RawMessage, error) {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return nil, err
	}
	raw, err := m.repo.PluginState(hostStateOwner, hostConfigPrefix+id)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			if item.Manifest.Config != nil {
				if schema, schemaErr := m.decodeConfigSchema(item); schemaErr == nil {
					if defaults, defErr := plugin.ConfigDefaults(schema); defErr == nil {
						return defaults, nil
					}
				}
			}
			return json.RawMessage(`{}`), nil
		}
		return nil, err
	}
	return append(json.RawMessage(nil), raw...), nil
}

func (m *Manager) SetConfig(ctx context.Context, id string, config json.RawMessage) error {
	ctx, done, ok := m.beginOperation(ctx)
	if !ok {
		return errors.New("插件管理器已关闭")
	}
	defer done()
	if err := ctx.Err(); err != nil {
		return err
	}
	item, err := m.repo.PluginInstallation(id)
	if err != nil {
		return err
	}
	if len(config) == 0 || len(config) > plugin.MaxConfigBytes {
		return errors.New("插件配置为空或超过大小上限")
	}
	if !json.Valid(config) {
		return errors.New("插件配置不是合法 JSON")
	}
	if item.Manifest.Config != nil {
		schema, err := m.decodeConfigSchema(item)
		if err != nil {
			return err
		}
		if err := plugin.ValidateConfig(schema, config); err != nil {
			return err
		}
	} else if string(bytes.TrimSpace(config)) != "{}" {
		return errors.New("插件未声明配置 Schema")
	}
	old, oldErr := m.repo.PluginState(hostStateOwner, hostConfigPrefix+id)
	if err := m.repo.PutPluginState(hostStateOwner, hostConfigPrefix+id, config); err != nil {
		return err
	}
	if m.isProcessAlive(id) {
		p := m.currentProcess(id)
		if p != nil {
			req := pluginapi.UIRequest{Action: "config", Value: append(json.RawMessage(nil), config...)}
			endInteractive := p.BeginInteractive()
			_, callErr := p.Call(ctx, pluginapi.MethodUICall, req)
			endInteractive()
			if callErr != nil {
				if oldErr == nil {
					_ = m.repo.PutPluginState(hostStateOwner, hostConfigPrefix+id, old)
				} else {
					_ = m.repo.DeletePluginState(hostStateOwner, hostConfigPrefix+id)
				}
				return fmt.Errorf("插件拒绝配置更新: %w", callErr)
			}
		}
	}
	m.mu.Lock()
	m.startupErrors[id] = ""
	if rt := m.processes[id]; rt != nil && rt.process == nil && rt.state == application.PluginStateError {
		delete(m.processes, id)
	}
	m.mu.Unlock()
	m.recordLifecycle(item, "config", "success", "configuration updated")
	m.notifyChange()
	return nil
}

func (m *Manager) currentProcess(id string) *PluginProcess {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rt := m.processes[id]; rt != nil {
		return rt.process
	}
	return nil
}

func (m *Manager) SubscribeChanges(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	m.mu.Lock()
	m.nextListener++
	id := m.nextListener
	m.listeners[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.listeners, id)
		m.mu.Unlock()
	}
}

func (m *Manager) notifyChange() {
	m.mu.RLock()
	listeners := make([]func(), 0, len(m.listeners))
	for _, fn := range m.listeners {
		listeners = append(listeners, fn)
	}
	m.mu.RUnlock()
	for _, fn := range listeners {
		fn()
	}
}

func (m *Manager) appendLog(id, line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if !utf8.ValidString(line) {
		line = strings.ToValidUTF8(line, "�")
	}
	line = security.Redact(line)
	line = truncateTextBytes(line, maxLogLineBytes, "…")
	item, _ := m.repo.PluginInstallation(id)
	maxBytes := pluginapi.PluginLogMaxBytes
	if item.Manifest.Resources.MaxLogBytes > 0 && item.Manifest.Resources.MaxLogBytes <= 4<<20 {
		maxBytes = item.Manifest.Resources.MaxLogBytes
	}
	m.logMu.Lock()
	defer m.logMu.Unlock()
	m.logs[id] = append(m.logs[id], line)
	m.logBytes[id] += len(line)
	for m.logBytes[id] > maxBytes && len(m.logs[id]) > 1 {
		m.logBytes[id] -= len(m.logs[id][0])
		m.logs[id] = m.logs[id][1:]
	}
	path := m.logPath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, ok := m.logFiles[id]
	if !ok || f == nil {
		var err error
		f, err = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		m.logFiles[id] = f
	}
	if info, err := f.Stat(); err == nil && info.Size()+int64(len(line))+1 > int64(maxBytes) {
		_ = f.Close()
		delete(m.logFiles, id)
		keep := m.logs[id]
		var buf strings.Builder
		for _, entry := range keep {
			if buf.Len()+len(entry)+1 > maxBytes {
				break
			}
			buf.WriteString(entry)
			buf.WriteByte('\n')
		}
		_ = os.WriteFile(path+".tmp", []byte(buf.String()), 0o600)
		_ = os.Rename(path+".tmp", path)
		f, err = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		m.logFiles[id] = f
	}
	_, _ = f.WriteString(line + "\n")
}

func (m *Manager) logsFor(id string) []string {
	m.logMu.Lock()
	copied := append([]string(nil), m.logs[id]...)
	m.logMu.Unlock()
	if len(copied) > 0 {
		return copied
	}
	raw, err := os.ReadFile(m.logPath(id))
	if err != nil {
		return nil
	}
	if len(raw) > 256<<10 {
		raw = raw[len(raw)-256<<10:]
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) > 500 {
		lines = lines[len(lines)-500:]
	}
	for i := range lines {
		lines[i] = truncateTextBytes(security.Redact(lines[i]), maxLogLineBytes, "…")
	}
	return lines
}

func (m *Manager) recordLifecycle(item plugin.Installation, operation, status, detail string) {
	event := application.PluginAuditEvent{
		PluginID: item.ID, PluginVersion: item.ActiveVersion, PackageDigest: item.InstalledDigest,
		PublisherFingerprint: item.PublisherFingerprint, Source: item.Source,
		Operation: operation, Action: operation, TargetHost: "", GrantedPermissions: append([]string(nil), item.GrantedPermissions...),
		Risk: "plugin-lifecycle", Status: status, ArgumentsSummary: boundedText(detail, 512),
	}
	if status != "success" {
		event.Error = boundedText(detail, 512)
		event.ErrorCode = "plugin_" + operation + "_" + status
	}
	if m.config.Audit != nil {
		m.config.Audit(event)
	} else if m.config.HostPort != nil {
		m.config.HostPort.Audit(m.rootCtx, event)
	}
}

func (m *Manager) Close() error {
	m.startGate.Lock()
	m.opMu.Lock()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.opMu.Unlock()
		m.startGate.Unlock()
		return nil
	}
	m.closed = true
	if m.cancel != nil {
		m.cancel()
	}
	for id, timer := range m.restartTimers {
		if timer != nil {
			timer.Stop()
		}
		delete(m.restartTimers, id)
	}
	records := make([]*runtimeRecord, 0, len(m.processes))
	for _, r := range m.processes {
		if r != nil && r.process != nil {
			records = append(records, r)
		}
	}
	m.processes = map[string]*runtimeRecord{}
	m.leases = map[string]actionLeaseRecord{}
	preparedIDs := make([]string, 0, len(m.prepared))
	for id := range m.prepared {
		preparedIDs = append(preparedIDs, id)
	}
	m.mu.Unlock()
	m.opMu.Unlock()
	m.startGate.Unlock()
	for _, id := range preparedIDs {
		m.clearPrepared(id)
	}
	var errs []error
	for _, r := range records {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := r.process.Stop(ctx); err != nil {
			errs = append(errs, err)
		}
		cancel()
	}
	m.wg.Wait()
	m.activeOps.Wait()
	m.mu.Lock()
	var latePrepared []string
	for _, prepared := range m.prepared {
		latePrepared = append(latePrepared, prepared.Path)
	}
	m.prepared = map[string]preparedUpdate{}
	m.mu.Unlock()
	for _, path := range latePrepared {
		_ = os.Remove(path)
	}
	m.logMu.Lock()
	for id, f := range m.logFiles {
		if f != nil {
			_ = f.Close()
		}
		delete(m.logFiles, id)
	}
	m.logMu.Unlock()
	return errors.Join(errs...)
}

func appendUniqueStrings(base []string, values ...string) []string {
	seen := map[string]bool{}
	for _, v := range base {
		seen[v] = true
	}
	for _, v := range values {
		if !seen[v] {
			base = append(base, v)
			seen[v] = true
		}
	}
	return base
}

func intersectStrings(a, b []string) []string {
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

func containsString(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func safeJoin(root, rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, ":") {
		return "", errors.New("插件资源路径无效")
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return "", errors.New("插件资源路径越界")
	}
	full := filepath.Join(root, clean)
	check, err := filepath.Rel(root, full)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", errors.New("插件资源路径越界")
	}
	return full, nil
}

func boundedText(value string, maxBytes int) string {
	value = security.Redact(strings.TrimSpace(value))
	return truncateTextBytes(value, maxBytes, "…")
}
