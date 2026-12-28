package plugins

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

func TestPluginStartupRestoreAndIncompatibleQuarantine(t *testing.T) {
	f := newPluginFixture(t)
	good := processManifest("com.example.restore-bg", "1.0.0", func(m *plugin.Manifest) {
		m.Runtime.Activation = plugin.ActivationBackground
		m.Entries = nil
	})
	if _, _ = installFakePlugin(t, f, good, fakeBehavior{}); true {
		if err := f.manager.Enable(context.Background(), good.ID); err != nil {
			t.Fatal(err)
		}
	}
	lazy := processManifest("com.example.restore-lazy", "1.0.0")
	lazyInstalled, _ := installFakePlugin(t, f, lazy, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), lazyInstalled.ID); err != nil {
		t.Fatal(err)
	}
	bad := processManifest("com.example.restore-bad", "1.0.0", func(m *plugin.Manifest) {
		m.Runtime.Activation = plugin.ActivationBackground
		m.Entries = nil
	})
	badInstalled, _ := installFakePlugin(t, f, bad, fakeBehavior{})
	badInstalled.Enabled = true
	badInstalled.Manifest.MinHostVersion = "9.0.0"
	if err := f.repo.PutPluginInstallation(badInstalled); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := f.manager.config
	cfg.DisableScheduler = true
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	restoreErr := manager2.Restore(context.Background())
	if restoreErr == nil || !strings.Contains(restoreErr.Error(), bad.ID) {
		t.Fatalf("restore error = %v, want incompatible plugin diagnostic", restoreErr)
	}
	waitFor(t, 3*time.Second, func() bool { return manager2.isProcessAlive(good.ID) }, "compatible background plugin was not restored")
	if manager2.isProcessAlive(lazyInstalled.ID) {
		t.Fatal("lazy session plugin started eagerly during startup restore")
	}
	statuses, _ := manager2.List(context.Background())
	byID := map[string]application.PluginStatus{}
	for _, status := range statuses {
		byID[status.Installation.ID] = status
	}
	if byID[bad.ID].State != application.PluginStateError || byID[bad.ID].LastError == "" {
		t.Fatalf("incompatible plugin status = %+v", byID[bad.ID])
	}
	if byID[lazyInstalled.ID].State != application.PluginStateStopped || !byID[lazyInstalled.ID].Healthy {
		t.Fatalf("lazy restore status = %+v", byID[lazyInstalled.ID])
	}
}

func TestPluginRestoreDoesNotBlockOnSlowPlugin(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.slow-init", "1.0.0", func(m *plugin.Manifest) {
		m.Runtime.Activation = plugin.ActivationBackground
		m.Entries = nil
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	installed.Enabled = true
	if err := f.repo.PutPluginInstallation(installed); err != nil {
		t.Fatal(err)
	}
	cfg := f.manager.config
	cfg.DisableScheduler = true
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	start := time.Now()
	_ = manager2.Restore(context.Background())
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Restore blocked on slow plugin for %v", elapsed)
	}
	statuses, _ := manager2.List(context.Background())
	if len(statuses) != 1 || statuses[0].State != application.PluginStateStarting {
		t.Fatalf("slow plugin status immediately after restore = %+v", statuses)
	}
}

func TestPluginShutdownAndNoOrphanProcesses(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.childtree", "1.0.0", func(m *plugin.Manifest) {
		m.Runtime.Activation = plugin.ActivationBackground
		m.Entries = nil
	})
	_, _ = installFakePlugin(t, f, manifest, fakeBehavior{SpawnChild: true})
	if err := f.manager.Enable(context.Background(), manifest.ID); err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(f.manager.dataDir(manifest.ID), "child.pid")
	waitFor(t, 3*time.Second, func() bool {
		_, err := os.Stat(pidPath)
		return err == nil
	}, "fake plugin did not spawn child process")
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || childPID <= 0 {
		t.Fatalf("child pid = %q, %v", raw, err)
	}
	if !testProcessAlive(childPID) {
		t.Fatal("child process was not alive before shutdown")
	}
	if err := f.manager.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, func() bool { return !testProcessAlive(childPID) }, "plugin child process became an orphan")
	if f.manager.isProcessAlive(manifest.ID) {
		t.Fatal("plugin parent process survived shutdown")
	}
}

func TestPluginBundledUninstallNoAutoRestore(t *testing.T) {
	officialPub, officialPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := t.TempDir()
	f := newPluginFixture(t)
	manifest := processManifest("io.example.bundle", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	pkg := buildFakePlugin(t, f, manifest, nil, officialPriv)
	copyFile(t, pkg.Output, filepath.Join(bundleDir, "bundle.mterm-plugin"))
	cfg := f.manager.config
	cfg.BundledDir = bundleDir
	cfg.officialPublisherKey = officialPub
	cfg.DisableScheduler = true
	manager1, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager1.InstallBundledWithConsent(context.Background(), manifest.ID, manifest.Permissions, true); err != nil {
		t.Fatal(err)
	}
	if err := manager1.Uninstall(context.Background(), manifest.ID, true); err != nil {
		t.Fatal(err)
	}
	catalog, _ := manager1.Catalog(context.Background())
	if len(catalog.Entries) != 1 || !catalog.Entries[0].Bundled {
		t.Fatalf("bundled catalog after uninstall = %+v", catalog)
	}
	_ = manager1.Close()
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	_ = manager2.Restore(context.Background())
	if items, err := manager2.repo.PluginInstallations(); err != nil || len(items) != 0 {
		t.Fatalf("uninstalled bundled plugin was restored automatically: %+v, %v", items, err)
	}
	reinstalled, err := manager2.InstallBundledWithConsent(context.Background(), manifest.ID, manifest.Permissions, true)
	if err != nil || reinstalled.Enabled {
		t.Fatalf("bundled plugin reinstall = %+v, %v", reinstalled, err)
	}
}

func TestPluginLifecycleAudit(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.audit", "1.0.0")
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{}); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Restart(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Disable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Uninstall(context.Background(), installed.ID, true); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"install": false, "enable": false, "restart": false, "disable": false, "uninstall": false}
	f.mu.Lock()
	audits := append([]application.PluginAuditEvent(nil), f.audits...)
	f.mu.Unlock()
	for _, event := range audits {
		if event.PluginID != installed.ID {
			continue
		}
		if _, ok := want[event.Operation]; !ok {
			continue
		}
		want[event.Operation] = true
		if event.PluginVersion == "" || event.PackageDigest == "" || event.PublisherFingerprint == "" || event.Source == "" || event.Status != "success" {
			t.Fatalf("incomplete lifecycle audit %s: %+v", event.Operation, event)
		}
	}
	for operation, seen := range want {
		if !seen {
			t.Fatalf("lifecycle audit missing %s", operation)
		}
	}
}

func TestPluginMarketBadgeDoesNotReplacePinnedKey(t *testing.T) {
	marketPub, marketPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	indexBody := []byte{}
	packageBody := []byte{}
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/market.json":
			_, _ = w.Write(indexBody)
		case "/pkg.mterm-plugin":
			_, _ = w.Write(packageBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	f := newPluginFixture(t, func(cfg *Config) { cfg.HTTPClient = tlsClient(server) })
	manifest := processManifest("com.example.marketpinned", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	pkgA := buildFakePlugin(t, f, manifest, nil)
	bodyA, _ := os.ReadFile(pkgA.Output)
	otherTarget := "windows-amd64"
	if testTarget() == otherTarget {
		otherTarget = "linux-amd64"
	}
	idx := plugin.MarketIndex{SchemaVersion: plugin.MarketSchema, SourceID: "community2", GeneratedAt: time.Now().UTC().Format(time.RFC3339), Entries: []plugin.MarketEntry{{
		ID: manifest.ID, Name: manifest.Name, Version: "1.0.0", Publisher: manifest.Publisher, PublisherKey: pkgA.PublicKey,
		Targets: []string{testTarget(), otherTarget}, Permissions: manifest.Permissions, Verified: true,
		Artifacts: []plugin.MarketArtifact{
			{Target: testTarget(), URL: server.URL + "/pkg.mterm-plugin", Size: int64(len(bodyA)), SHA256: sha256Hex(bodyA)},
			{Target: otherTarget, URL: server.URL + "/pkg.mterm-plugin", Size: int64(len(bodyA)), SHA256: sha256Hex(bodyA)},
		},
	}}}
	rawIndex, _ := SignMarketIndex(idx, marketPriv)
	mu.Lock()
	indexBody, packageBody = rawIndex, bodyA
	mu.Unlock()
	if err := f.manager.AddSource(application.PluginSource{ID: "community2", Name: "Community2", URL: server.URL + "/market.json", PublicKey: marketPub, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	catalog, err := f.manager.Catalog(context.Background())
	if err != nil || len(catalog.Entries) != 1 || catalog.Entries[0].Targets[0] != testTarget() {
		t.Fatalf("catalog target selection = %+v, %v", catalog, err)
	}
	if _, err := f.manager.InstallCatalog(context.Background(), catalog.Entries[0], manifest.Permissions, true); err != nil {
		t.Fatal(err)
	}
	// Verified badge and a new publisher key in the market cannot replace the
	// locally pinned key during an update.
	v2Manifest := processManifest("com.example.marketpinned", "2.0.0", func(m *plugin.Manifest) { m.Permissions = manifest.Permissions })
	pkgB := buildFakePlugin(t, f, v2Manifest, nil)
	bodyB, _ := os.ReadFile(pkgB.Output)
	idx.Entries[0].Version = "2.0.0"
	idx.Entries[0].PublisherKey = pkgB.PublicKey
	idx.Entries[0].Verified = true
	for i := range idx.Entries[0].Artifacts {
		idx.Entries[0].Artifacts[i].Size = int64(len(bodyB))
		idx.Entries[0].Artifacts[i].SHA256 = sha256Hex(bodyB)
	}
	rawIndex, _ = SignMarketIndex(idx, marketPriv)
	mu.Lock()
	indexBody, packageBody = rawIndex, bodyB
	mu.Unlock()
	catalog, _ = f.manager.Catalog(context.Background())
	if len(catalog.Entries) != 1 {
		t.Fatalf("updated catalog = %+v", catalog)
	}
	if _, err := f.manager.InstallCatalog(context.Background(), catalog.Entries[0], manifest.Permissions, true); err == nil {
		t.Fatal("market verified badge replaced pinned publisher key")
	}
	current, _ := f.repo.PluginInstallation(manifest.ID)
	if current.ActiveVersion != "1.0.0" || current.PinnedPublisherKey != pkgA.PublicKey {
		t.Fatalf("pinned install changed after badge update: %+v", current)
	}
	// An entry without the current platform artifact is marked unavailable.
	entry, ok := marketCatalogEntry(plugin.MarketEntry{ID: "com.example.x", Name: "X", Version: "1.0.0", PublisherKey: pkgA.PublicKey, Targets: []string{otherTarget}, Artifacts: []plugin.MarketArtifact{{Target: otherTarget, URL: server.URL + "/pkg.mterm-plugin", Size: 1, SHA256: strings.Repeat("a", 64)}}}, application.PluginSource{ID: "community2", URL: server.URL + "/market.json"}, mustURL(t, server.URL+"/market.json"), testTarget(), f.manager.officialKey())
	if !ok || entry.Unavailable == "" || entry.DownloadURL != "" {
		t.Fatalf("missing-target market entry = %+v", entry)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestPluginMarketNetworkPolicyAndSecretHandling(t *testing.T) {
	f := newPluginFixture(t)
	transport, ok := f.manager.config.HTTPClient.Transport.(*http.Transport)
	if !ok || transport.Proxy == nil {
		t.Fatal("plugin HTTP client does not use system proxy environment")
	}
	key, _, _ := GenerateKeyPair()
	for _, source := range []application.PluginSource{
		{ID: "bad-user", Name: "Bad", URL: "https://user:secret@example.com/index.json", PublicKey: key},
		{ID: "bad-query", Name: "Bad", URL: "https://example.com/index.json?token=secret", PublicKey: key},
	} {
		if err := f.manager.AddSource(source); err == nil {
			t.Fatalf("secret-bearing source URL accepted: %+v", source)
		}
	}
}

func TestPluginUpdateBackgroundConsentAndNotesSafety(t *testing.T) {
	f := newPluginFixture(t)
	v1 := processManifest("com.example.bgupdate", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	_, v1Pkg := installFakePlugin(t, f, v1, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), v1.ID); err != nil {
		t.Fatal(err)
	}
	v2 := processManifest("com.example.bgupdate", "2.0.0", func(m *plugin.Manifest) {
		m.Update.URL = f.updatesDir
		m.Runtime.Activation = plugin.ActivationBackground
		m.Entries = nil
	})
	v2Pkg := buildFakePlugin(t, f, v2, nil, v1Pkg.PrivateKey)
	copyFile(t, v2Pkg.Output, filepath.Join(f.updatesDir, "background-2.0.0.mterm-plugin"))
	status, err := f.manager.CheckUpdate(context.Background(), v1.ID)
	if err != nil || !status.AddedBackground || !status.RequiresPermissionConfirmation {
		t.Fatalf("background change status = %+v, %v", status, err)
	}
	if _, err := f.manager.InstallUpdate(context.Background(), v1.ID, false); err == nil {
		t.Fatal("new background capability installed without confirmation")
	}
	if _, err := f.manager.InstallUpdate(context.Background(), v1.ID, true); err != nil {
		t.Fatalf("confirmed background update failed: %v", err)
	}
	if !f.manager.isProcessAlive(v1.ID) {
		t.Fatal("updated background plugin did not start")
	}
	// Update notes cannot contain NUL or exceed their protocol bounds.
	oversized := plugin.UpdateIndex{SchemaVersion: 1, PluginID: v1.ID, Releases: []plugin.UpdateRelease{{
		Version: "3.0.0", Channel: "stable", Notes: strings.Repeat("a", 32<<10+1),
		Artifacts: []plugin.UpdateArtifact{{Target: testTarget(), URL: "https://example.com/p.mterm-plugin", Size: 1, SHA256: strings.Repeat("a", 64)}},
	}}}
	v1Item := plugin.Installation{ID: v1.ID, Manifest: v1, Version: "1.0.0", ActiveVersion: "1.0.0"}
	if err := validateUpdateIndex(v1Item, oversized, true, false); err == nil {
		t.Fatal("oversized update notes accepted")
	}
	oversized.Releases[0].Notes = "bad\x00note"
	if err := validateUpdateIndex(v1Item, oversized, true, false); err == nil {
		t.Fatal("control-character update notes accepted")
	}
}

func TestPluginOfflineInstallUsesSameValidation(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.offline", "1.0.0")
	pkg := buildFakePlugin(t, f, manifest, nil)
	// Wrong target and missing publisher confirmation both fail before files
	// enter the version directory.
	parsed, err := ReadPackage(pkg.Output, testTarget(), "")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Preview.Target != testTarget() {
		t.Fatal("fixture target mismatch")
	}
	if _, err := f.manager.Install(context.Background(), application.PluginInstallRequest{
		Path: pkg.Output, PublisherKey: pkg.PublicKey, Trust: plugin.TrustThirdParty, Source: "offline",
		ConfirmedPermissions: true,
	}); err == nil {
		t.Fatal("offline third-party install skipped publisher confirmation")
	}
	if _, err := os.Stat(f.manager.versionDir(manifest.ID, manifest.Version)); !os.IsNotExist(err) {
		t.Fatal("rejected offline package left executable files behind")
	}
}

func TestOfficialPluginKeySeparation(t *testing.T) {
	if OfficialPublisherKey == OfficialMarketKey {
		t.Fatal("official plugin publisher key and market index key must differ")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "mygo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Updates struct {
			PublicKey string `json:"publicKey"`
		} `json:"updates"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Updates.PublicKey == "" || cfg.Updates.PublicKey == OfficialPublisherKey || cfg.Updates.PublicKey == OfficialMarketKey {
		t.Fatal("plugin signing keys must be independent of the main updater key")
	}
	for _, key := range []string{OfficialPublisherKey, OfficialMarketKey} {
		if _, err := decodePublicKey(key); err != nil {
			t.Fatalf("invalid embedded key %q: %v", key, err)
		}
	}
}

func TestPluginLifecycleMutationCancelsPendingStart(t *testing.T) {
	for _, operation := range []string{"disable", "uninstall"} {
		t.Run(operation, func(t *testing.T) {
			f := newPluginFixture(t)
			manifest := processManifest("com.example.startcancel-"+operation, "1.0.0", func(m *plugin.Manifest) {
				m.Runtime.HealthTimeoutMs = 8000
			})
			installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{InitDelayMs: 1500})
			if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
				t.Fatal(err)
			}
			openDone := make(chan error, 1)
			go func() {
				_, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{Key: "h1"})
				openDone <- err
			}()
			waitFor(t, 2*time.Second, func() bool {
				f.manager.mu.Lock()
				defer f.manager.mu.Unlock()
				return f.manager.startCancels[installed.ID] != nil
			}, "Open did not enter plugin startup")
			start := time.Now()
			var err error
			if operation == "disable" {
				err = f.manager.Disable(context.Background(), installed.ID)
			} else {
				err = f.manager.Uninstall(context.Background(), installed.ID, true)
			}
			if err != nil {
				t.Fatalf("%s failed: %v", operation, err)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("%s waited for slow plugin initialization for %v", operation, elapsed)
			}
			select {
			case <-openDone:
			case <-time.After(3 * time.Second):
				t.Fatal("concurrent Open did not finish after cancellation")
			}
			if f.manager.isProcessAlive(installed.ID) {
				t.Fatalf("%s left a process running after cancelling startup", operation)
			}
			current, lookupErr := f.repo.PluginInstallation(installed.ID)
			if operation == "disable" {
				if lookupErr != nil || current.Enabled {
					t.Fatalf("disabled plugin state = %+v, %v", current, lookupErr)
				}
			} else if lookupErr == nil {
				t.Fatalf("uninstalled plugin record remains: %+v", current)
			}
		})
	}
}

func TestPluginSessionStoreFiltersWithoutPermission(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.sessionfilter", "1.0.0")
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{
		Key: "pane-1", TabKey: "tab-1", PaneKey: "pane-1", Title: "prod", HostID: "h1", HostName: "web-1", Connected: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.manager.mu.RLock()
	stored := f.manager.lastSession[installed.ID]
	f.manager.mu.RUnlock()
	if stored.Key != "pane-1" || stored.Title != "" || stored.HostID != "" || stored.HostName != "" || stored.Connected {
		t.Fatalf("stored session metadata bypassed session:context permission: %+v", stored)
	}
}

func TestPluginOfficialRotationInspectAndBundle(t *testing.T) {
	officialPub, officialPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	newPub, newPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := t.TempDir()
	f := newPluginFixture(t)
	manifest := processManifest("io.example.officialrotation", "1.1.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	rotated := buildFakePlugin(t, f, manifest, nil, newPriv, officialPriv)
	copyFile(t, rotated.Output, filepath.Join(bundleDir, "rotated.mterm-plugin"))
	cfg := f.manager.config
	cfg.BundledDir = bundleDir
	cfg.officialPublisherKey = officialPub
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	preview, err := manager2.Inspect(context.Background(), rotated.Output)
	if err != nil || preview.Trust != plugin.TrustOfficial || preview.PublisherKey != officialPub ||
		preview.RotatedPublisherKey != newPub || preview.PublisherFingerprint != plugin.PublisherFingerprint(newPub) {
		t.Fatalf("official rotation preview = %+v, %v", preview, err)
	}
	catalog, err := manager2.Catalog(context.Background())
	if err != nil || len(catalog.Entries) != 1 || catalog.Entries[0].Trust != plugin.TrustOfficial || catalog.Entries[0].PublisherKey != newPub {
		t.Fatalf("official rotation catalog = %+v, %v", catalog, err)
	}
	installed, err := manager2.InstallBundledWithConsent(context.Background(), manifest.ID, manifest.Permissions, true)
	if err != nil || installed.PinnedPublisherKey != newPub || installed.PublisherFingerprint != plugin.PublisherFingerprint(newPub) {
		t.Fatalf("official rotation install = %+v, %v", installed, err)
	}
}

func TestPluginStatusIgnoresStaleEnabledError(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.staleerror", "1.0.0")
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	installed.Enabled = true
	installed.LastError = "stale failure from an older run"
	if err := f.repo.PutPluginInstallation(installed); err != nil {
		t.Fatal(err)
	}
	statuses, err := f.manager.List(context.Background())
	if err != nil || len(statuses) != 1 {
		t.Fatalf("statuses = %+v, %v", statuses, err)
	}
	if statuses[0].State != application.PluginStateStopped || statuses[0].LastError != "" {
		t.Fatalf("enabled plugin exposed stale persisted error: %+v", statuses[0])
	}
}

func TestPluginNaturalExitKillsDescendants(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.natural-exit-tree", "1.0.0")
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{SpawnChild: true, CrashAfterOpen: true})
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{Key: "h1"}); err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(f.manager.dataDir(installed.ID), "child.pid")
	waitFor(t, 3*time.Second, func() bool {
		_, err := os.Stat(pidPath)
		return err == nil
	}, "fake plugin did not spawn child process")
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || childPID <= 0 {
		t.Fatalf("child pid = %q, %v", raw, err)
	}
	waitFor(t, 3*time.Second, func() bool { return !f.manager.isProcessAlive(installed.ID) }, "parent process did not exit")
	waitFor(t, 3*time.Second, func() bool { return !testProcessAlive(childPID) }, "natural plugin exit left an orphan child process")
}

func TestPluginCloseCancelsInFlightUpdate(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.closeupdate", "1.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"}
	})
	_, v1Pkg := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	v2Manifest := processManifest("com.example.closeupdate", "2.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"}
	})
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, v1Pkg.PrivateKey)
	pkgBytes, _ := os.ReadFile(v2Pkg.Output)
	writeBehavior(t, f, v1Manifest.ID, fakeBehavior{
		UpdatePackageFile: v2Pkg.Output, UpdateVersion: "2.0.0", UpdateChannel: "stable",
		UpdateTarget: testTarget(), UpdateSize: int64(len(pkgBytes)), UpdateSHA256: sha256Hex(pkgBytes),
		UpdateDelayMs: 5000,
	})
	done := make(chan error, 1)
	go func() {
		_, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
		done <- err
	}()
	waitFor(t, 2*time.Second, func() bool { return f.manager.isProcessAlive(v1Manifest.ID) }, "callback update process did not start")
	start := time.Now()
	if err := f.manager.Close(); err != nil {
		t.Fatalf("Close during update: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("Close waited %v for in-flight update", elapsed)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("in-flight update reported success after manager close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight update did not stop after manager close")
	}
	if f.manager.isProcessAlive(v1Manifest.ID) {
		t.Fatal("closed manager left callback process alive")
	}
}
