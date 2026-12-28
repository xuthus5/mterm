package plugins

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain"
	"mterm/internal/domain/plugin"
	storepkg "mterm/internal/infrastructure/store/bbolt"
)

type hostInvokeRecord struct {
	Caller    application.PluginHostCaller
	Operation string
	Params    json.RawMessage
}

type fakePluginHostPort struct {
	mu        sync.Mutex
	invokes   []hostInvokeRecord
	actions   []application.PluginAuditEvent
	leases    []pluginapi.ActionRequest
	audits    []application.PluginAuditEvent
	result    any
	invokeErr error
	actionErr error
	lease     pluginapi.ActionLease
}

func (f *fakePluginHostPort) Invoke(ctx context.Context, caller application.PluginHostCaller, operation string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invokes = append(f.invokes, hostInvokeRecord{Caller: caller, Operation: operation, Params: append(json.RawMessage(nil), params...)})
	if f.invokeErr != nil {
		return nil, f.invokeErr
	}
	if f.result != nil {
		return f.result, nil
	}
	return map[string]any{"ok": true, "operation": operation}, nil
}

func (f *fakePluginHostPort) RequestAction(ctx context.Context, caller application.PluginHostCaller, req pluginapi.ActionRequest) (pluginapi.ActionLease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leases = append(f.leases, req)
	if f.actionErr != nil {
		return pluginapi.ActionLease{}, f.actionErr
	}
	if f.lease.ID != "" {
		return f.lease, nil
	}
	return pluginapi.ActionLease{ID: "lease-1", ExpiresAt: time.Now().UTC().Add(time.Minute).Format(time.RFC3339)}, nil
}

func (f *fakePluginHostPort) Audit(ctx context.Context, event application.PluginAuditEvent) {
	f.mu.Lock()
	f.audits = append(f.audits, event)
	f.mu.Unlock()
}

type pluginFixture struct {
	root       string
	repo       *storepkg.Store
	manager    *Manager
	host       *fakePluginHostPort
	updatesDir string
	mu         sync.Mutex
	now        time.Time
	audits     []application.PluginAuditEvent
	notified   []string
	clipboard  []string
	urls       []string
	freeDisk   uint64
}

func newPluginFixture(t *testing.T, configure ...func(*Config)) *pluginFixture {
	t.Helper()
	root := t.TempDir()
	repo, err := storepkg.Open(filepath.Join(root, "mterm.db"))
	if err != nil {
		t.Fatal(err)
	}
	f := &pluginFixture{
		root: root, repo: repo, host: &fakePluginHostPort{},
		updatesDir: filepath.Join(root, "updates"), now: time.Now().UTC(),
		freeDisk: 1 << 30,
	}
	if err := os.MkdirAll(f.updatesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Root: root, Target: testTarget(), HostVersion: "0.1.0", Repository: repo,
		HostPort: f.host, DisableScheduler: true, UpdateRetryBase: 5 * time.Millisecond,
		UpdateJitter: func(time.Duration) time.Duration { return 0 },
		Now:          func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now },
		FreeDisk:     func(string) (uint64, error) { f.mu.Lock(); defer f.mu.Unlock(); return f.freeDisk, nil },
		Notify: func(pluginID, title, body, tone string) {
			f.mu.Lock()
			f.notified = append(f.notified, pluginID+":"+title)
			f.mu.Unlock()
		},
		WriteClipboard: func(pluginID, text string) error {
			f.mu.Lock()
			f.clipboard = append(f.clipboard, pluginID+":"+text)
			f.mu.Unlock()
			return nil
		},
		OpenURL: func(url string) error { f.mu.Lock(); f.urls = append(f.urls, url); f.mu.Unlock(); return nil },
		Audit: func(event application.PluginAuditEvent) {
			f.mu.Lock()
			f.audits = append(f.audits, event)
			f.mu.Unlock()
		},
	}
	for _, apply := range configure {
		apply(&cfg)
	}
	manager, err := NewManager(cfg)
	if err != nil {
		_ = repo.Close()
		t.Fatal(err)
	}
	f.manager = manager
	t.Cleanup(func() {
		_ = manager.Close()
		_ = repo.Close()
	})
	return f
}

func (f *pluginFixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

type fakeBinaryOnce struct {
	once sync.Once
	data []byte
	err  error
}

var sharedFakeBinary fakeBinaryOnce

func fakeBinaryBytes(t *testing.T) []byte {
	t.Helper()
	sharedFakeBinary.once.Do(func() {
		if fakePluginExecutable == "" {
			sharedFakeBinary.err = errors.New("fake plugin executable is unavailable")
			return
		}
		sharedFakeBinary.data, sharedFakeBinary.err = os.ReadFile(fakePluginExecutable)
	})
	if sharedFakeBinary.err != nil {
		t.Fatal(sharedFakeBinary.err)
	}
	return append([]byte(nil), sharedFakeBinary.data...)
}

func processManifest(id, version string, extra ...func(*plugin.Manifest)) plugin.Manifest {
	manifest := plugin.Manifest{
		SchemaVersion: plugin.SchemaVersion, APIVersion: plugin.APIVersion,
		ID: id, Name: "Fake " + id, Version: version, Publisher: "Fake Publisher",
		Target:  testTarget(),
		Runtime: plugin.RuntimeSpec{Binary: "bin/fake-plugin", Activation: plugin.ActivationLazy},
		Entries: []plugin.Entry{{ID: "main", Location: plugin.EntrySessionToolbar, Label: "Fake", Surface: plugin.SurfaceSessionDock, Scope: plugin.ScopeApplication}},
	}
	for _, apply := range extra {
		apply(&manifest)
	}
	return manifest
}

func buildFakePlugin(t *testing.T, f *pluginFixture, manifest plugin.Manifest, extra map[string][]byte, keys ...string) testPluginPackage {
	t.Helper()
	if manifest.Update.APIVersion == "" {
		manifest.Update.APIVersion = plugin.UpdateAPIVersion
	}
	if manifest.Update.Provider == "" {
		manifest.Update.Provider = "local-directory"
	}
	if manifest.Update.Channel == "" {
		manifest.Update.Channel = "stable"
	}
	if manifest.Update.Provider == "local-directory" && manifest.Update.URL == "" {
		manifest.Update.URL = f.updatesDir
	}
	files := map[string][]byte{manifest.Runtime.Binary: fakeBinaryBytes(t)}
	for name, data := range extra {
		files[name] = data
	}
	return buildTestPackage(t, manifest, files, keys...)
}

func writeBehavior(t *testing.T, f *pluginFixture, id string, behavior fakeBehavior) {
	t.Helper()
	dir := f.manager.dataDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(behavior)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "behavior.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func installFakePlugin(t *testing.T, f *pluginFixture, manifest plugin.Manifest, behavior fakeBehavior, keys ...string) (plugin.Installation, testPluginPackage) {
	return installFakePluginWithExtra(t, f, manifest, nil, behavior, keys...)
}

func installFakePluginWithExtra(t *testing.T, f *pluginFixture, manifest plugin.Manifest, extra map[string][]byte, behavior fakeBehavior, keys ...string) (plugin.Installation, testPluginPackage) {
	t.Helper()
	pkg := buildFakePlugin(t, f, manifest, extra, keys...)
	preview, err := f.manager.Inspect(context.Background(), pkg.Output)
	if err != nil {
		t.Fatal(err)
	}
	req := application.PluginInstallRequest{
		Path: pkg.Output, PublisherKey: preview.PublisherKey, Trust: preview.Trust,
		Source: "test", GrantedPermissions: append([]string(nil), manifest.Permissions...),
		ConfirmedPublisher: true, ConfirmedPermissions: true,
	}
	installed, err := f.manager.Install(context.Background(), req)
	if err != nil {
		t.Fatalf("install fake plugin: %v", err)
	}
	writeBehavior(t, f, manifest.ID, behavior)
	return installed, pkg
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(message)
}

func TestPluginInstallLayoutAndPersistence(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.layout", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionHostsRead, plugin.PermissionStorageSelf}
	})
	installed, pkg := installFakePlugin(t, f, manifest, fakeBehavior{})
	if installed.Enabled || installed.ActiveVersion != "1.0.0" || installed.PinnedPublisherKey != pkg.PublicKey {
		t.Fatalf("installed record = %+v", installed)
	}
	if len(installed.GrantedPermissions) != 2 || installed.InstalledDigest == "" || installed.ContentDigest == "" || installed.BinaryDigest == "" {
		t.Fatalf("installed digests/grants missing: %+v", installed)
	}
	versionDir := filepath.Join(f.root, "plugins", manifest.ID, manifest.Version)
	if info, err := os.Stat(versionDir); err != nil || !info.IsDir() {
		t.Fatalf("version dir missing: %v", err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("version dir permissions = %o", info.Mode().Perm())
	}
	exe := filepath.Join(versionDir, filepath.FromSlash(manifest.Runtime.Binary))
	if info, err := os.Stat(exe); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("installed executable invalid: %+v %v", info, err)
	}
	if f.manager.isProcessAlive(manifest.ID) {
		t.Fatal("fresh installation started a process")
	}
	statuses, err := f.manager.List(context.Background())
	if err != nil || len(statuses) != 1 || statuses[0].State != application.PluginStateDisabled || statuses[0].Healthy {
		t.Fatalf("status after install = %+v, %v", statuses, err)
	}
	assertStagingEmpty(t, f.manager.repoRoot())
	// Persistence survives a new Manager over the same store and root.
	cfg2 := f.manager.config
	cfg2.DisableScheduler = true
	manager2, err := NewManager(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	reloaded, err := manager2.repo.PluginInstallation(manifest.ID)
	if err != nil || reloaded.ActiveVersion != "1.0.0" || reloaded.PinnedPublisherKey != pkg.PublicKey || reloaded.Manifest.Update.Provider != "local-directory" {
		t.Fatalf("persisted installation = %+v, %v", reloaded, err)
	}
}

func assertStagingEmpty(t *testing.T, repoRoot string) {
	t.Helper()
	empty := true
	_ = filepath.WalkDir(filepath.Join(repoRoot, ".staging"), func(path string, d os.DirEntry, err error) error {
		if err == nil && path != filepath.Join(repoRoot, ".staging") && !d.IsDir() {
			t.Errorf("staging file left behind: %s", path)
			empty = false
		}
		return nil
	})
	if !empty {
		t.FailNow()
	}
}

func TestPluginPublisherKeyPinning(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.pinned", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionHostsRead}
	})
	pkg := buildFakePlugin(t, f, manifest, nil)
	preview, err := f.manager.Inspect(context.Background(), pkg.Output)
	if err != nil || preview.Trust != plugin.TrustThirdParty || preview.PublisherFingerprint != plugin.PublisherFingerprint(pkg.PublicKey) {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	base := application.PluginInstallRequest{Path: pkg.Output, PublisherKey: pkg.PublicKey, Trust: plugin.TrustThirdParty, Source: "offline", GrantedPermissions: manifest.Permissions}
	if _, err := f.manager.Install(context.Background(), base); err == nil {
		t.Fatal("third-party install without publisher confirmation was accepted")
	}
	base.ConfirmedPublisher = true
	if _, err := f.manager.Install(context.Background(), base); err == nil {
		t.Fatal("plugin permissions installed without permission confirmation")
	}
	base.ConfirmedPermissions = true
	installed, err := f.manager.Install(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	if installed.PinnedPublisherKey != pkg.PublicKey || installed.PublisherFingerprint != preview.PublisherFingerprint || installed.Trust != plugin.TrustThirdParty {
		t.Fatalf("pinned trust = %+v", installed)
	}
	// An update signed by a different key must be rejected and preserve v1.
	_, otherPriv, _ := GenerateKeyPair()
	v2 := processManifest("com.example.pinned", "2.0.0")
	other := buildFakePlugin(t, f, v2, nil, otherPriv)
	if _, err := f.manager.Install(context.Background(), application.PluginInstallRequest{
		Path: other.Output, PublisherKey: other.PublicKey, Trust: plugin.TrustThirdParty, Source: "offline",
		ConfirmedPublisher: true, ConfirmedPermissions: true,
	}); err == nil {
		t.Fatal("update with changed publisher key was accepted")
	}
	current, err := f.repo.PluginInstallation(manifest.ID)
	if err != nil || current.ActiveVersion != "1.0.0" || current.PinnedPublisherKey != pkg.PublicKey {
		t.Fatalf("old version not preserved after key change: %+v, %v", current, err)
	}
}

func TestBundledOfficialPluginNoDowngrade(t *testing.T) {
	officialPub, officialPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := t.TempDir()
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.BundledDir = bundleDir
		cfg.officialPublisherKey = officialPub
	})
	manifest := processManifest("io.example.official", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	pkg := buildFakePlugin(t, f, manifest, nil, officialPriv)
	packaged, err := os.ReadFile(pkg.Output)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "official.mterm-plugin"), packaged, 0o600); err != nil {
		t.Fatal(err)
	}
	f2, err := NewManager(f.manager.config)
	if err != nil {
		t.Fatal(err)
	}
	f.manager = f2
	t.Cleanup(func() { _ = f2.Close() })
	catalog, err := f2.Catalog(context.Background())
	if err != nil || len(catalog.Entries) != 1 || !catalog.Entries[0].Bundled || catalog.Entries[0].Trust != plugin.TrustOfficial {
		t.Fatalf("bundled catalog = %+v, %v", catalog, err)
	}
	if _, err := f2.InstallBundledWithConsent(context.Background(), manifest.ID, manifest.Permissions, false); err == nil {
		t.Fatal("bundled plugin with declared permission installed without granting/confirming")
	}
	installed, err := f2.InstallBundledWithConsent(context.Background(), manifest.ID, manifest.Permissions, true)
	if err != nil {
		t.Fatal(err)
	}
	if installed.Enabled || installed.Trust != plugin.TrustOfficial || !installed.Bundled {
		t.Fatalf("bundled install = %+v", installed)
	}
	v2Manifest := processManifest("io.example.official", "2.0.0", func(m *plugin.Manifest) { m.Permissions = manifest.Permissions })
	v2 := buildFakePlugin(t, f, v2Manifest, nil, officialPriv)
	// A newer signed bundled package without permission expansion is offered as
	// an update candidate and can be installed explicitly.
	copyFile(t, v2.Output, filepath.Join(bundleDir, "official.mterm-plugin"))
	f2.discoverBundled()
	status, err := f2.CheckUpdate(context.Background(), manifest.ID)
	if err != nil || status.Available != "2.0.0" || status.Candidate == nil || status.Candidate.Source != "bundled" || len(status.AddedPermissions) != 0 {
		t.Fatalf("bundled update candidate = %+v, %v", status, err)
	}
	updated, err := f2.InstallUpdate(context.Background(), manifest.ID, false)
	if err != nil || updated.ActiveVersion != "2.0.0" {
		t.Fatalf("install bundled update: %+v, %v", updated, err)
	}
	// A lower bundled version shipped by an older app snapshot must never
	// downgrade the user's newer installation.
	copyFile(t, pkg.Output, filepath.Join(bundleDir, "official.mterm-plugin"))
	cfg3 := f2.config
	cfg3.DisableScheduler = true
	manager3, err := NewManager(cfg3)
	if err != nil {
		t.Fatal(err)
	}
	defer manager3.Close()
	status, err = manager3.CheckUpdate(context.Background(), manifest.ID)
	if err != nil || status.Available != "" || status.Candidate != nil {
		t.Fatalf("lower bundled package offered as update: %+v, %v", status, err)
	}
	if _, err := manager3.InstallBundledWithConsent(context.Background(), manifest.ID, manifest.Permissions, true); err == nil {
		t.Fatal("bundled lower version was allowed to downgrade")
	}
}

func TestPluginEnableDisableLifecycle(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.lifecycle", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	_, _ = installFakePlugin(t, f, manifest, fakeBehavior{OpenText: "lifecycle panel"})
	writeBehavior(t, f, manifest.ID, fakeBehavior{OpenText: "lifecycle panel"})
	if err := f.manager.Enable(context.Background(), manifest.ID); err != nil {
		t.Fatal(err)
	}
	if f.manager.isProcessAlive(manifest.ID) {
		t.Fatal("lazy plugin started eagerly on enable")
	}
	status := statusOf(t, f, manifest.ID)
	if status.State != application.PluginStateStopped || !status.Healthy || !status.Installation.Enabled {
		t.Fatalf("enabled lazy status = %+v", status)
	}
	response, err := f.manager.Open(context.Background(), manifest.ID, "main", application.PluginSession{Key: "pane-1", Title: "shell", HostID: "h1", Connected: true})
	if err != nil || response.View.Type != "page" {
		t.Fatalf("open = %+v, %v", response, err)
	}
	if !strings.Contains(mustJSONString(response.View), "lifecycle panel") {
		t.Fatalf("open response text = %s", mustJSONString(response.View))
	}
	if !f.manager.isProcessAlive(manifest.ID) {
		t.Fatal("lazy plugin did not start on open")
	}
	if _, err := f.manager.Event(context.Background(), manifest.ID, "main", application.PluginSession{Key: "pane-1"}, pluginapi.UIEvent{EventID: "e1", Kind: "refresh"}); err != nil {
		t.Fatalf("event failed: %v", err)
	}
	pid := currentPID(f, manifest.ID)
	if err := f.manager.Disable(context.Background(), manifest.ID); err != nil {
		t.Fatal(err)
	}
	if f.manager.isProcessAlive(manifest.ID) || pid == 0 {
		t.Fatal("disable left plugin process running")
	}
	if status := statusOf(t, f, manifest.ID); status.State != application.PluginStateDisabled || status.Installation.Enabled {
		t.Fatalf("disabled status = %+v", status)
	}
	if _, err := f.manager.Open(context.Background(), manifest.ID, "main", application.PluginSession{}); err == nil {
		t.Fatal("disabled plugin opened")
	}

	background := processManifest("com.example.background", "1.0.0", func(m *plugin.Manifest) {
		m.Runtime.Activation = plugin.ActivationBackground
		m.Entries = nil
	})
	_, _ = installFakePlugin(t, f, background, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), background.ID); err != nil {
		t.Fatal(err)
	}
	if !f.manager.isProcessAlive(background.ID) {
		t.Fatal("background plugin did not start on enable")
	}
	if err := f.manager.Disable(context.Background(), background.ID); err != nil {
		t.Fatal(err)
	}
}

func statusOf(t *testing.T, f *pluginFixture, id string) application.PluginStatus {
	t.Helper()
	statuses, err := f.manager.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range statuses {
		if status.Installation.ID == id {
			return status
		}
	}
	t.Fatalf("plugin %s not found", id)
	return application.PluginStatus{}
}

func currentPID(f *pluginFixture, id string) int {
	f.manager.mu.RLock()
	defer f.manager.mu.RUnlock()
	if rt := f.manager.processes[id]; rt != nil && rt.process != nil {
		return rt.process.PID()
	}
	return 0
}

func mustJSONString(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestPluginCrashLoopQuarantine(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.crashloop", "1.0.0", func(m *plugin.Manifest) {
		m.Runtime.Activation = plugin.ActivationBackground
		m.Entries = nil
	})
	_, _ = installFakePlugin(t, f, manifest, fakeBehavior{ExitAfterInitMs: 15})
	writeBehavior(t, f, manifest.ID, fakeBehavior{ExitAfterInitMs: 15})
	if err := f.manager.Enable(context.Background(), manifest.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, func() bool {
		statuses, _ := f.manager.List(context.Background())
		return len(statuses) == 1 && statuses[0].State == application.PluginStateQuarantined
	}, "crash loop was not quarantined")
	writeBehavior(t, f, manifest.ID, fakeBehavior{})
	if err := f.manager.Restart(context.Background(), manifest.ID); err != nil {
		t.Fatalf("manual restart after quarantine: %v", err)
	}
	if !f.manager.isProcessAlive(manifest.ID) {
		t.Fatal("manual restart did not clear quarantine")
	}
	if status := statusOf(t, f, manifest.ID); status.State != application.PluginStateRunning {
		t.Fatalf("restarted state = %s", status.State)
	}
}

func TestPluginUpdateAtomicInstallHealthAndRollback(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.update", "1.0.0", func(m *plugin.Manifest) {
		m.Update.URL = f.updatesDir
	})
	_, v1Pkg := installFakePlugin(t, f, v1Manifest, fakeBehavior{OpenText: "version one"})
	writeBehavior(t, f, v1Manifest.ID, fakeBehavior{OpenText: "version one"})
	if err := f.manager.Enable(context.Background(), v1Manifest.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), v1Manifest.ID, "main", application.PluginSession{Key: "s1"}); err != nil {
		t.Fatal(err)
	}
	v2Manifest := processManifest("com.example.update", "2.0.0", func(m *plugin.Manifest) {
		m.Update.URL = f.updatesDir
	})
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, v1Pkg.PrivateKey)
	copyFile(t, v2Pkg.Output, filepath.Join(f.updatesDir, "update-2.0.0.mterm-plugin"))
	writeBehavior(t, f, v1Manifest.ID, fakeBehavior{CrashOnVersion: "2.0.0"})
	status, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "2.0.0" || status.Candidate == nil {
		t.Fatalf("check update = %+v, %v", status, err)
	}
	if _, err := f.manager.InstallUpdate(context.Background(), v1Manifest.ID, false); err == nil {
		t.Fatal("update with failed new-version handshake unexpectedly succeeded")
	}
	current, err := f.repo.PluginInstallation(v1Manifest.ID)
	if err != nil || current.ActiveVersion != "1.0.0" || current.RolledBackVersion != "2.0.0" || !current.Enabled {
		t.Fatalf("rollback record = %+v, %v", current, err)
	}
	if _, err := os.Stat(f.manager.versionDir(v1Manifest.ID, "2.0.0")); !os.IsNotExist(err) {
		t.Fatalf("failed new version directory left behind: %v", err)
	}
	if !f.manager.isProcessAlive(v1Manifest.ID) {
		t.Fatal("old version was not restarted after rollback")
	}
	f.mu.Lock()
	rollbackAudits := 0
	for _, event := range f.audits {
		if event.PluginID == v1Manifest.ID && event.Operation == "rollback" {
			rollbackAudits++
		}
	}
	f.mu.Unlock()
	if rollbackAudits != 1 {
		t.Fatalf("rollback audit count = %d, want 1", rollbackAudits)
	}

	writeBehavior(t, f, v1Manifest.ID, fakeBehavior{})
	status, err = f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "2.0.0" {
		t.Fatalf("recheck update = %+v, %v", status, err)
	}
	updated, err := f.manager.InstallUpdate(context.Background(), v1Manifest.ID, false)
	if err != nil || updated.ActiveVersion != "2.0.0" || updated.PreviousVersion != "1.0.0" {
		t.Fatalf("successful update = %+v, %v", updated, err)
	}
	if !f.manager.isProcessAlive(v1Manifest.ID) || currentPID(f, v1Manifest.ID) == 0 {
		t.Fatal("updated plugin is not running")
	}
	if _, err := os.Stat(f.manager.versionDir(v1Manifest.ID, "1.0.0")); err != nil {
		t.Fatalf("previous version was not retained: %v", err)
	}
	if err := f.manager.Rollback(context.Background(), v1Manifest.ID); err != nil {
		t.Fatalf("manual rollback: %v", err)
	}
	rolled, err := f.repo.PluginInstallation(v1Manifest.ID)
	if err != nil || rolled.ActiveVersion != "1.0.0" || rolled.PreviousVersion != "2.0.0" || rolled.RolledBackVersion != "2.0.0" {
		t.Fatalf("manual rollback record = %+v, %v", rolled, err)
	}
}

func TestPluginUpdatePermissionDiffRequiresConsent(t *testing.T) {
	f := newPluginFixture(t)
	v1 := processManifest("com.example.permissions", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	_, v1Pkg := installFakePlugin(t, f, v1, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), v1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), v1.ID, "main", application.PluginSession{Key: "s1"}); err != nil {
		t.Fatal(err)
	}
	pidBefore := currentPID(f, v1.ID)
	v2 := processManifest("com.example.permissions", "2.0.0", func(m *plugin.Manifest) {
		m.Update.URL = f.updatesDir
		m.Permissions = []string{plugin.PermissionHostsRead}
	})
	v2Pkg := buildFakePlugin(t, f, v2, nil, v1Pkg.PrivateKey)
	copyFile(t, v2Pkg.Output, filepath.Join(f.updatesDir, "permissions-2.0.0.mterm-plugin"))
	status, err := f.manager.CheckUpdate(context.Background(), v1.ID)
	if err != nil || !status.RequiresPermissionConfirmation || len(status.AddedPermissions) != 1 || status.AddedPermissions[0] != plugin.PermissionHostsRead {
		t.Fatalf("permission diff status = %+v, %v", status, err)
	}
	_, err = f.manager.InstallUpdate(context.Background(), v1.ID, false)
	var consent *application.PluginUpdateConsentRequired
	if !errors.As(err, &consent) {
		t.Fatalf("unconfirmed update error = %v, want consent required", err)
	}
	current, _ := f.repo.PluginInstallation(v1.ID)
	if current.ActiveVersion != "1.0.0" || !f.manager.isProcessAlive(v1.ID) || currentPID(f, v1.ID) != pidBefore {
		t.Fatalf("old version disturbed by denied permission update: %+v", current)
	}
	updated, err := f.manager.InstallUpdate(context.Background(), v1.ID, true)
	if err != nil || updated.ActiveVersion != "2.0.0" {
		t.Fatalf("confirmed update = %+v, %v", updated, err)
	}
	if len(updated.GrantedPermissions) != 1 || updated.GrantedPermissions[0] != plugin.PermissionHostsRead {
		t.Fatalf("granted permissions after update = %v", updated.GrantedPermissions)
	}
}

func TestPluginSetPermissionsRestartsAndClearsSessionState(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.permissionrestart", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionHostsRead, plugin.PermissionSessionContext}
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{OpenText: "permission panel"})
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{
		Key: "pane-1", TabKey: "tab-1", PaneKey: "pane-1", Title: "prod", HostID: "h1", HostName: "web", Connected: true,
	}); err != nil {
		t.Fatal(err)
	}
	pidBefore := currentPID(f, installed.ID)
	if err := f.manager.SetPermissions(context.Background(), installed.ID, []string{plugin.PermissionHostsRead}); err != nil {
		t.Fatal(err)
	}
	current, err := f.repo.PluginInstallation(installed.ID)
	if err != nil || len(current.GrantedPermissions) != 1 || current.GrantedPermissions[0] != plugin.PermissionHostsRead {
		t.Fatalf("permissions after update = %+v, %v", current, err)
	}
	if !f.manager.isProcessAlive(installed.ID) || currentPID(f, installed.ID) == pidBefore {
		t.Fatalf("running plugin was not restarted with new permissions: alive=%t old=%d new=%d", f.manager.isProcessAlive(installed.ID), pidBefore, currentPID(f, installed.ID))
	}
	f.manager.mu.RLock()
	_, cached := f.manager.sessions[installed.ID]
	f.manager.mu.RUnlock()
	if cached {
		t.Fatal("permission change retained stale session context")
	}
	if _, err := f.manager.handleHostCall(context.Background(), current, hostMethodSessionGet, nil); err == nil {
		t.Fatal("session context remained callable after permission revocation")
	}
	if err := f.manager.SetPermissions(context.Background(), installed.ID, []string{plugin.PermissionSFTPWrite}); err == nil {
		t.Fatal("undeclared permission accepted")
	}
	if err := f.manager.Disable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.SetPermissions(context.Background(), installed.ID, nil); err != nil {
		t.Fatal(err)
	}
	if f.manager.isProcessAlive(installed.ID) {
		t.Fatal("permission change started a disabled plugin")
	}
	stopped, _ := f.repo.PluginInstallation(installed.ID)
	if len(stopped.GrantedPermissions) != 0 {
		t.Fatalf("stopped plugin permissions = %v", stopped.GrantedPermissions)
	}
}

func TestPluginUpdateInvalidConfigRollsBack(t *testing.T) {
	f := newPluginFixture(t)
	v1Schema := []byte(`{"type":"object","additionalProperties":false,"properties":{"name":{"type":"string","default":"demo"}}}`)
	v1Manifest := processManifest("com.example.configrollback", "1.0.0", func(m *plugin.Manifest) {
		m.Update.URL = f.updatesDir
		m.Config = &plugin.ConfigSpec{Schema: "config.schema.json"}
	})
	installed, v1Pkg := installFakePluginWithExtra(t, f, v1Manifest, map[string][]byte{"config.schema.json": v1Schema}, fakeBehavior{OpenText: "config v1"})
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{Key: "s1"}); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.SetConfig(context.Background(), installed.ID, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	v2Schema := []byte(`{"type":"object","additionalProperties":false,"required":["name"],"properties":{"name":{"type":"string","minLength":1}}}`)
	v2Manifest := processManifest("com.example.configrollback", "2.0.0", func(m *plugin.Manifest) {
		m.Update.URL = f.updatesDir
		m.Config = &plugin.ConfigSpec{Schema: "config.schema.json"}
	})
	v2Pkg := buildFakePlugin(t, f, v2Manifest, map[string][]byte{"config.schema.json": v2Schema}, v1Pkg.PrivateKey)
	copyFile(t, v2Pkg.Output, filepath.Join(f.updatesDir, "configrollback-2.0.0.mterm-plugin"))
	if status, err := f.manager.CheckUpdate(context.Background(), installed.ID); err != nil || status.Available != "2.0.0" {
		t.Fatalf("config update precheck = %+v, %v", status, err)
	}
	if _, err := f.manager.InstallUpdate(context.Background(), installed.ID, false); err == nil {
		t.Fatal("update with invalid stored config unexpectedly succeeded")
	}
	current, err := f.repo.PluginInstallation(installed.ID)
	if err != nil || current.ActiveVersion != "1.0.0" || current.RolledBackVersion != "2.0.0" || !f.manager.isProcessAlive(installed.ID) {
		t.Fatalf("config rollback state = %+v, %v alive=%t", current, err, f.manager.isProcessAlive(installed.ID))
	}
}

func TestPluginInstallAtomicAndRollback(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.atomic", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	_, pkg := installFakePlugin(t, f, manifest, fakeBehavior{})
	v2 := processManifest("com.example.atomic", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v2Pkg := buildFakePlugin(t, f, v2, nil, pkg.PrivateKey)
	tampered := filepath.Join(t.TempDir(), "tampered.mterm-plugin")
	files := map[string][]byte{}
	for name, data := range v2Pkg.Parsed.Files {
		files[name] = append([]byte(nil), data...)
	}
	files[v2.Runtime.Binary] = append(files[v2.Runtime.Binary], []byte("# tampered")...)
	writeZipFiles(t, tampered, files)
	if _, err := f.manager.Install(context.Background(), application.PluginInstallRequest{
		Path: tampered, PublisherKey: pkg.PublicKey, Trust: plugin.TrustThirdParty, Source: "test",
		ConfirmedPublisher: true, ConfirmedPermissions: true,
	}); err == nil {
		t.Fatal("tampered package accepted during update")
	}
	f.mu.Lock()
	f.freeDisk = 1
	f.mu.Unlock()
	if _, err := f.manager.Install(context.Background(), application.PluginInstallRequest{
		Path: v2Pkg.Output, PublisherKey: pkg.PublicKey, Trust: plugin.TrustThirdParty, Source: "test",
		ConfirmedPublisher: true, ConfirmedPermissions: true,
	}); err == nil {
		t.Fatal("update accepted despite insufficient disk space")
	}
	current, err := f.repo.PluginInstallation(manifest.ID)
	if err != nil || current.ActiveVersion != "1.0.0" {
		t.Fatalf("active version changed after failed updates: %+v, %v", current, err)
	}
	if _, err := os.Stat(f.manager.versionDir(manifest.ID, "1.0.0")); err != nil {
		t.Fatalf("old version directory lost: %v", err)
	}
	assertStagingEmpty(t, f.manager.repoRoot())
}

func TestPluginUninstallCleanupChoices(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.uninstall", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf, plugin.PermissionSecretsSelf}
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{}); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.PutPluginState(installed.ID, "data/default/key", []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.SetCredential("plugin#"+installed.ID+"#token", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Uninstall(context.Background(), installed.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.PluginInstallation(installed.ID); !errors.Is(err, errNotFound()) {
		t.Fatalf("installation after uninstall = %v", err)
	}
	if _, err := os.Stat(f.manager.versionDir(installed.ID, installed.ActiveVersion)); !os.IsNotExist(err) {
		t.Fatalf("version directory not removed: %v", err)
	}
	if value, err := f.repo.PluginState(installed.ID, "data/default/key"); err != nil || string(value) != `{"ok":true}` {
		t.Fatalf("preserved plugin state = %q, %v", value, err)
	}
	if value, err := f.repo.Credential("plugin#" + installed.ID + "#token"); err != nil || value != "secret" {
		t.Fatalf("preserved plugin credential = %q, %v", value, err)
	}
	// Fresh install then removeData deletes state, credentials and private data.
	installed2, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	if err := f.repo.PutPluginState(installed2.ID, "data/default/key", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.SetCredential("plugin#"+installed2.ID+"#token", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Uninstall(context.Background(), installed2.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.PluginState(installed2.ID, "data/default/key"); !errors.Is(err, errNotFound()) {
		t.Fatalf("state survived removeData: %v", err)
	}
	if _, err := f.repo.Credential("plugin#" + installed2.ID + "#token"); !errors.Is(err, errNotFound()) {
		t.Fatalf("credential survived removeData: %v", err)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeZipFiles(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range files {
		mode := os.FileMode(0o644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		writeZipEntry(t, zw, name, data, mode)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func errNotFound() error { return domain.ErrNotFound }
