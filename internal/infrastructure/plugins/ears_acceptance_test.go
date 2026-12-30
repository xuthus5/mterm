package plugins

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

func repositoryRootForPluginTests(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "mygo.json")); err != nil {
		t.Fatalf("repository root not found from test working directory: %v", err)
	}
	return root
}

func TestPluginProcessDoesNotLinkPluginBinary(t *testing.T) {
	root := repositoryRootForPluginTests(t)
	cmd := exec.Command("go", "list", "-deps", "./cmd/mterm")
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./cmd/mterm: %v\n%s", err, output)
	}
	for _, dep := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		switch {
		case strings.HasPrefix(dep, "mterm/plugins/"), strings.HasPrefix(dep, "k8s.io/"),
			strings.HasPrefix(dep, "github.com/shirou/gopsutil/"), dep == "plugin":
			t.Fatalf("cmd/mterm links forbidden plugin/backend dependency %q", dep)
		}
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mod), "k8s.io/") || strings.Contains(string(mod), "gopsutil") {
		t.Fatal("root go.mod contains official plugin backend dependencies")
	}
	for _, dir := range []string{"cmd/mterm", "internal/application", "internal/domain", "internal/infrastructure/plugins"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return walkErr
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if strings.Contains(string(raw), "plugin."+"Open(") {
				t.Errorf("production source %s uses Go plugin.Open", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestPluginAPIHasNoInternalImports(t *testing.T) {
	root := repositoryRootForPluginTests(t)
	cmd := exec.Command("go", "list", "-deps", "./pkg/pluginapi/v1")
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list plugin API deps: %v\n%s", err, output)
	}
	for _, dep := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if dep == "" {
			continue
		}
		if dep == "mterm/pkg/pluginapi/v1" {
			continue
		}
		for _, forbidden := range []string{"mterm/", "github.com/", "k8s.io/", "go.etcd.io/", "golang.org/"} {
			if strings.HasPrefix(dep, forbidden) {
				t.Fatalf("public plugin API depends on non-stdlib package %q", dep)
			}
		}
	}
	err = filepath.WalkDir(filepath.Join(root, "pkg", "pluginapi", "v1"), func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return walkErr
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(raw), `"mterm/internal`) {
			t.Errorf("public API file %s imports mterm/internal", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPluginExampleBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("builds independent official example modules")
	}
	root := repositoryRootForPluginTests(t)
	for _, module := range []struct {
		dir, pkg, name string
	}{
		{"plugins/system-monitor", "./cmd/mterm-plugin-system-monitor", "mterm-plugin-system-monitor"},
		{"plugins/k8s", "./cmd/mterm-plugin-k8s", "mterm-plugin-k8s"},
	} {
		t.Run(module.dir, func(t *testing.T) {
			dir := filepath.Join(root, module.dir)
			list := exec.Command("go", "list", "-deps", "./...")
			list.Dir = dir
			deps, err := list.CombinedOutput()
			if err != nil {
				t.Fatalf("go list %s: %v\n%s", module.dir, err, deps)
			}
			for _, dep := range strings.Split(strings.TrimSpace(string(deps)), "\n") {
				if strings.HasPrefix(dep, "mterm/internal") || strings.HasPrefix(dep, "go.etcd.io/bbolt") ||
					strings.HasPrefix(dep, "github.com/egoist/mygo") || strings.HasPrefix(dep, "github.com/pkg/sftp") {
					t.Fatalf("official module %s imports forbidden package %q", module.dir, dep)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			out := filepath.Join(t.TempDir(), module.name)
			if runtime.GOOS == "windows" {
				out += ".exe"
			}
			build := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-o", out, module.pkg)
			build.Dir = dir
			build.Env = append(os.Environ(), "CGO_ENABLED=0")
			if output, err := build.CombinedOutput(); err != nil {
				t.Fatalf("official example build failed: %v\n%s", err, output)
			}
			if info, err := os.Stat(out); err != nil || info.Size() == 0 {
				t.Fatalf("official example binary missing or empty: %v", err)
			}
		})
	}
}

func TestPluginInstallDoesNotActivate(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.installonly", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{OpenText: "should not start"})
	if installed.Enabled || f.manager.isProcessAlive(installed.ID) {
		t.Fatalf("install activated plugin: enabled=%t alive=%t", installed.Enabled, f.manager.isProcessAlive(installed.ID))
	}
	contributions, err := application.NewPluginService(f.manager).ToolbarContributions(context.Background())
	if err != nil || len(contributions) != 0 {
		t.Fatalf("install registered toolbar contributions: %+v, %v", contributions, err)
	}
}

func TestPluginUpdateRollback(t *testing.T) {
	f := newPluginFixture(t)
	v1 := processManifest("com.example.rollback", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	installed, v1Pkg := installFakePlugin(t, f, v1, fakeBehavior{OpenText: "v1"})
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{Key: "s1"}); err != nil {
		t.Fatal(err)
	}
	v2Manifest := processManifest("com.example.rollback", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v2 := buildFakePlugin(t, f, v2Manifest, map[string][]byte{"README.md": []byte("# rollback v2\n")}, v1Pkg.PrivateKey)
	copyFile(t, v2.Output, filepath.Join(f.updatesDir, "rollback-2.0.0.mterm-plugin"))
	if _, err := f.manager.CheckUpdate(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	updated, err := f.manager.InstallUpdate(context.Background(), installed.ID, false)
	if err != nil || updated.ActiveVersion != "2.0.0" || !f.manager.isProcessAlive(installed.ID) {
		t.Fatalf("update v2 = %+v, %v alive=%t", updated, err, f.manager.isProcessAlive(installed.ID))
	}
	if err := f.manager.Rollback(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	current, err := f.repo.PluginInstallation(installed.ID)
	if err != nil || current.ActiveVersion != "1.0.0" || current.RolledBackVersion != "2.0.0" || !f.manager.isProcessAlive(installed.ID) {
		t.Fatalf("rollback state = %+v, %v alive=%t", current, err, f.manager.isProcessAlive(installed.ID))
	}
	rollbackAudits := 0
	for _, event := range f.audits {
		if event.PluginID == installed.ID && event.Operation == "rollback" && event.Status == "success" {
			rollbackAudits++
		}
	}
	if rollbackAudits != 1 {
		t.Fatalf("rollback notifications = %d, want 1", rollbackAudits)
	}
	// Tampering with the retained version directory must prevent roll-forward.
	v2Readme := filepath.Join(f.manager.versionDir(installed.ID, "2.0.0"), "README.md")
	if err := os.WriteFile(v2Readme, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Rollback(context.Background(), installed.ID); err == nil {
		t.Fatal("rollback accepted a tampered previous version")
	}
	still, _ := f.repo.PluginInstallation(installed.ID)
	if still.ActiveVersion != "1.0.0" {
		t.Fatalf("tampered rollback changed active version: %+v", still)
	}
}

func TestPluginHostUpgradeCompatibility(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.upgrade", "1.0.0", func(m *plugin.Manifest) {
		m.MinHostVersion = "0.2.0"
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), installed.ID); err == nil {
		t.Fatal("plugin requiring host 0.2.0 was enabled on host 0.1.0")
	}
	before, _ := f.repo.PluginInstallation(installed.ID)
	if before.Enabled || len(before.GrantedPermissions) != 1 {
		t.Fatalf("failed enable changed persisted state: %+v", before)
	}
	cfg := f.manager.config
	cfg.HostVersion = "0.2.0"
	cfg.DisableScheduler = true
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	if err := manager2.Enable(context.Background(), installed.ID); err != nil {
		t.Fatalf("host upgrade did not satisfy minHostVersion: %v", err)
	}
	after, _ := f.repo.PluginInstallation(installed.ID)
	if len(after.GrantedPermissions) != 1 || after.GrantedPermissions[0] != plugin.PermissionStorageSelf {
		t.Fatalf("host upgrade changed granted permissions: %+v", after.GrantedPermissions)
	}
	if err := f.manager.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPluginFakeLifecycle(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.fakelifecycle", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
		m.Config = &plugin.ConfigSpec{Schema: "config.schema.json"}
	})
	schema := []byte(`{"type":"object","additionalProperties":false,"properties":{"name":{"type":"string","default":"demo"}}}`)
	installed, _ := installFakePluginWithExtra(t, f, manifest, map[string][]byte{"config.schema.json": schema}, fakeBehavior{OpenText: "fake lifecycle panel"})
	if installed.Enabled {
		t.Fatal("fake plugin auto-enabled")
	}
	cfg, err := f.manager.Config(context.Background(), installed.ID)
	if err != nil || !strings.Contains(string(cfg), "demo") {
		t.Fatalf("config defaults = %s, %v", cfg, err)
	}
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if f.manager.isProcessAlive(installed.ID) {
		t.Fatal("lazy fake plugin started on enable")
	}
	response, err := f.manager.Open(context.Background(), installed.ID, "main", application.PluginSession{Key: "s1"})
	if err != nil || !strings.Contains(fmt.Sprint(response.View), "fake lifecycle panel") {
		t.Fatalf("fake open = %+v, %v", response, err)
	}
	if !f.manager.isProcessAlive(installed.ID) {
		t.Fatal("lazy fake plugin did not start on open")
	}
	event := pluginapiEventRefresh()
	if _, err := f.manager.Event(context.Background(), installed.ID, "main", application.PluginSession{Key: "s1"}, event); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.SetConfig(context.Background(), installed.ID, json.RawMessage(`{"name":"updated"}`)); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.Disable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if f.manager.isProcessAlive(installed.ID) {
		t.Fatal("disable left fake plugin process running")
	}
	contributions, _ := application.NewPluginService(f.manager).ToolbarContributions(context.Background())
	if len(contributions) != 0 {
		t.Fatalf("disabled fake plugin retained toolbar contribution: %+v", contributions)
	}
	if err := f.manager.Uninstall(context.Background(), installed.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.PluginInstallation(installed.ID); err == nil {
		t.Fatal("uninstall left installation record")
	}
}

func TestThirdPartyUpdateUsesPinnedPublisher(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.thirdpartyupdate", "1.0.0", func(m *plugin.Manifest) {
		m.Update.URL = f.updatesDir
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	_, v1 := installFakePlugin(t, f, manifest, fakeBehavior{})
	_, otherPriv, _ := GenerateKeyPair()
	v2Manifest := processManifest("com.example.thirdpartyupdate", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v2 := buildFakePlugin(t, f, v2Manifest, nil, otherPriv)
	copyFile(t, v2.Output, filepath.Join(f.updatesDir, "thirdparty-2.0.0.mterm-plugin"))
	status, err := f.manager.CheckUpdate(context.Background(), manifest.ID)
	if err != nil || status.Available != "" {
		t.Fatalf("update with changed publisher key was offered: %+v, %v", status, err)
	}
	if _, err := f.manager.InstallUpdate(context.Background(), manifest.ID, false); err == nil {
		t.Fatal("update with changed publisher key installed")
	}
	current, _ := f.repo.PluginInstallation(manifest.ID)
	if current.ActiveVersion != "1.0.0" || current.PinnedPublisherKey != v1.PublicKey {
		t.Fatalf("pinned trust changed after rejected update: %+v", current)
	}
}

func TestPluginHardDeniedCapabilities(t *testing.T) {
	f := newPluginFixture(t)
	permissions := make([]string, 0, len(plugin.PermissionCatalog()))
	for _, item := range plugin.PermissionCatalog() {
		permissions = append(permissions, item.Name)
	}
	item := plugin.Installation{
		ID: "com.example.harddenied", ActiveVersion: "1.0.0", Permissions: permissions, GrantedPermissions: permissions,
		InstalledDigest: "digest", PublisherFingerprint: "fp", Source: "test",
	}
	for _, method := range []string{
		"host.updater.read", "host.policy.write", "host.settings.get", "host.database.open",
		"host.terminal.read", "host.shell.run", "host.credentials.get", "host.secret.app.get",
		"host.hostcredential.get", "host.privatekey.read",
	} {
		_, err := f.manager.handleHostCall(context.Background(), item, method, json.RawMessage(`{}`))
		var hostErr *HostError
		if !errors.As(err, &hostErr) || hostErr.Code != hostErrPermission || !strings.Contains(hostErr.Message, "permission_denied") {
			t.Fatalf("hard-denied method %s error = %v", method, err)
		}
	}
	f.host.mu.Lock()
	invocations := len(f.host.invokes)
	f.host.mu.Unlock()
	if invocations != 0 {
		t.Fatalf("hard-denied method reached host port %d times", invocations)
	}
	if err := f.repo.SetCredential("plugin#other#token", "other-secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.hostSecretsGet(item.ID, json.RawMessage(`{"key":"token"}`)); err == nil {
		t.Fatal("plugin read another plugin credential")
	}
	if _, err := f.manager.hostStorageGet(item.ID, json.RawMessage(`{"namespace":"_host","key":"plugin-global-update"}`)); err == nil {
		t.Fatal("plugin read host configuration namespace")
	}
}

func TestPluginCannotDowngradeRisk(t *testing.T) {
	f := newPluginFixture(t)
	permissions := []string{plugin.PermissionSFTPWrite, plugin.PermissionNotifications, plugin.PermissionClipboardWrite}
	item := plugin.Installation{
		ID: "com.example.risk", ActiveVersion: "1.0.0", Permissions: permissions, GrantedPermissions: permissions,
		InstalledDigest: "digest", PublisherFingerprint: "fp", Source: "test",
	}
	params := json.RawMessage(fmt.Sprintf(`{"host_id":"h1","path":"/tmp/x","content":"x","risk":"low","policy":"allow","token":"secret-token"}`))
	if _, err := f.manager.handleHostCall(context.Background(), item, hostMethodSFTPWrite, params); err != nil {
		t.Fatalf("sftp write host call: %v", err)
	}
	if _, err := f.manager.handleHostCall(WithHostInteractive(context.Background()), item, hostMethodClipboardWrite, json.RawMessage(`{"text":"hello"}`)); err != nil {
		t.Fatalf("clipboard host call: %v", err)
	}
	f.mu.Lock()
	audits := append([]application.PluginAuditEvent(nil), f.audits...)
	f.mu.Unlock()
	if len(audits) < 2 {
		t.Fatalf("host audits = %+v", audits)
	}
	var sawHigh, sawElevated bool
	for _, event := range audits {
		switch event.Action {
		case hostMethodSFTPWrite:
			sawHigh = event.Risk == "high" && event.ApprovalResult == "delegated_core"
		case hostMethodClipboardWrite:
			sawElevated = event.Risk == "elevated"
		}
		if strings.Contains(event.ArgumentsSummary, "secret-token") {
			t.Fatalf("audit arguments leaked a secret: %+v", event)
		}
	}
	if !sawHigh || !sawElevated {
		t.Fatalf("plugin-controlled risk downgraded: high=%t elevated=%t audits=%+v", sawHigh, sawElevated, audits)
	}
}

func TestPluginAuditCoverageAndRedaction(t *testing.T) {
	f := newPluginFixture(t)
	item := plugin.Installation{
		ID: "com.example.auditcoverage", ActiveVersion: "2.3.4", Permissions: []string{plugin.PermissionHostsRead},
		GrantedPermissions: []string{plugin.PermissionHostsRead}, InstalledDigest: "pkg-sha", PublisherFingerprint: "sha256:fp", Source: "offline",
	}
	params := json.RawMessage(`{"host_id":"host-1","password":"super-secret","token":"abc123"}`)
	if _, err := f.manager.handleHostCall(context.Background(), item, hostMethodHostsList, params); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	audits := append([]application.PluginAuditEvent(nil), f.audits...)
	f.mu.Unlock()
	if len(audits) == 0 {
		t.Fatal("host call produced no audit event")
	}
	event := audits[len(audits)-1]
	if event.PluginID != item.ID || event.PluginVersion != item.ActiveVersion || event.PackageDigest != item.InstalledDigest ||
		event.PublisherFingerprint != item.PublisherFingerprint || event.Source != item.Source || event.Action != hostMethodHostsList ||
		event.TargetHost != "host-1" || event.Risk != "low" || event.PolicyResult != "host_permission" ||
		event.ApprovalResult != "allowed" || event.Status != "success" || len(event.GrantedPermissions) != 1 {
		t.Fatalf("incomplete host audit = %+v", event)
	}
	if strings.Contains(event.ArgumentsSummary, "super-secret") || strings.Contains(event.ArgumentsSummary, "abc123") {
		t.Fatalf("audit leaked secret: %q", event.ArgumentsSummary)
	}
	if _, err := f.manager.handleHostCall(context.Background(), item, hostMethodSSHExecute, json.RawMessage(`{"host_id":"h1"}`)); err == nil {
		t.Fatal("missing permission was allowed")
	}
	f.mu.Lock()
	denied := f.audits[len(f.audits)-1]
	f.mu.Unlock()
	if denied.Status != "denied" || denied.ErrorCode != "permission_denied" || denied.PolicyResult != "denied" {
		t.Fatalf("denied audit = %+v", denied)
	}
}

func TestPluginErrorRedaction(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.errorredact", "1.0.0")
	installFakePlugin(t, f, manifest, fakeBehavior{OpenError: "password=super-secret token=abc123 Authorization: Bearer bearer-value"})
	if err := f.manager.Enable(context.Background(), manifest.ID); err != nil {
		t.Fatal(err)
	}
	_, err := f.manager.Open(context.Background(), manifest.ID, "main", application.PluginSession{Key: "s1"})
	if err == nil {
		t.Fatal("plugin error was not surfaced")
	}
	for _, leaked := range []string{"super-secret", "abc123", "bearer-value"} {
		if strings.Contains(err.Error(), leaked) {
			t.Fatalf("plugin error leaked %q: %v", leaked, err)
		}
	}
	statuses, _ := f.manager.List(context.Background())
	for _, status := range statuses {
		for _, leaked := range []string{"super-secret", "abc123", "bearer-value"} {
			if strings.Contains(status.LastError, leaked) {
				t.Fatalf("plugin status leaked %q: %+v", leaked, status)
			}
		}
	}
	for _, line := range f.manager.logsFor(manifest.ID) {
		for _, leaked := range []string{"super-secret", "abc123", "bearer-value"} {
			if strings.Contains(line, leaked) {
				t.Fatalf("plugin log leaked %q: %q", leaked, line)
			}
		}
	}
	if !strings.Contains(err.Error(), "插件错误") {
		t.Fatalf("protocol error was not diagnostic: %v", err)
	}
}

func TestPluginUpdateProviderContract(t *testing.T) {
	f := newPluginFixture(t)
	local := t.TempDir()
	specs := []plugin.UpdateSpec{
		{APIVersion: plugin.UpdateAPIVersion, Provider: "https-json", URL: "https://example.com/plugin-index.json", Channel: "stable"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "github-release", GitHub: "owner/repo", TagPrefix: "v", Channel: "stable"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "local-directory", URL: local, Channel: "stable"},
	}
	for _, spec := range specs {
		item := plugin.Installation{ID: "com.example.providers", Manifest: plugin.Manifest{Update: spec}}
		provider, err := f.manager.updateProvider(item)
		if err != nil || provider == nil {
			t.Fatalf("provider %s = %v, %v", spec.Provider, provider, err)
		}
	}
	bad := plugin.Installation{ID: "com.example.providers", Manifest: plugin.Manifest{Update: plugin.UpdateSpec{APIVersion: "mterm.plugin-update/v2", Provider: "https-json"}}}
	if _, err := f.manager.updateProvider(bad); err == nil {
		t.Fatal("incompatible update API was accepted")
	}
	localItem := plugin.Installation{ID: "com.example.localempty", Manifest: plugin.Manifest{Update: specs[3]}}
	provider, _ := f.manager.updateProvider(localItem)
	candidates, err := provider.Check(context.Background(), localItem)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("empty local provider = %+v, %v", candidates, err)
	}
}

func TestPluginUpdateCandidateSelection(t *testing.T) {
	candidates := []plugin.UpdateCandidate{
		{PluginID: "com.example.select", Version: "2.0.0", Channel: "stable", Target: testTarget(), APIVersion: plugin.APIVersion, SHA256: strings.Repeat("a", 64)},
		{PluginID: "com.example.select", Version: "1.5.0", Channel: "stable", Target: testTarget(), APIVersion: plugin.APIVersion, SHA256: strings.Repeat("b", 64)},
		{PluginID: "com.example.select", Version: "3.0.0-beta.1", Channel: "beta", Target: testTarget(), APIVersion: plugin.APIVersion, SHA256: strings.Repeat("c", 64)},
		{PluginID: "com.example.select", Version: "4.0.0", Channel: "stable", Target: "windows-amd64", APIVersion: plugin.APIVersion, SHA256: strings.Repeat("d", 64)},
		{PluginID: "com.example.select", Version: "5.0.0", Channel: "stable", Target: testTarget(), APIVersion: "mterm.plugin/v2", SHA256: strings.Repeat("e", 64)},
		{PluginID: "com.example.select", Version: "6.0.0", Channel: "stable", Target: testTarget(), MinHostVersion: "9.0.0", APIVersion: plugin.APIVersion, SHA256: strings.Repeat("f", 64)},
		{PluginID: "com.example.other", Version: "9.0.0", Channel: "stable", Target: testTarget(), APIVersion: plugin.APIVersion, SHA256: strings.Repeat("1", 64)},
	}
	filtered := plugin.FilterCandidates("com.example.select", "1.0.0", testTarget(), "0.1.0", "stable", "2.0.0", candidates)
	if len(filtered) != 1 || filtered[0].Version != "1.5.0" {
		t.Fatalf("filtered candidates = %+v", filtered)
	}
	filtered = plugin.FilterCandidates("com.example.select", "1.0.0", testTarget(), "0.1.0", "beta", "", candidates)
	if len(filtered) != 3 || filtered[0].Version != "3.0.0-beta.1" {
		t.Fatalf("beta candidates = %+v", filtered)
	}
}

func TestPluginUpdateMatrix(t *testing.T) {
	item := plugin.Installation{ID: "com.example.matrix", ActiveVersion: "1.0.0", Manifest: plugin.Manifest{Target: testTarget()}}
	validArtifact := plugin.UpdateArtifact{
		Target: testTarget(), URL: "https://example.com/plugin.mterm-plugin", Size: 1024,
		SHA256: strings.Repeat("a", 64), Signature: "embedded",
	}
	base := func() plugin.UpdateIndex {
		return plugin.UpdateIndex{SchemaVersion: 1, PluginID: item.ID, Releases: []plugin.UpdateRelease{{
			Version: "2.0.0", Channel: "stable", PublishedAt: time.Now().UTC().Format(time.RFC3339),
			Artifacts: []plugin.UpdateArtifact{validArtifact},
		}}}
	}
	if err := validateUpdateIndex(item, base(), true, false); err != nil {
		t.Fatalf("valid index rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*plugin.UpdateIndex)
	}{
		{"schema", func(i *plugin.UpdateIndex) { i.SchemaVersion = 2 }},
		{"plugin-id", func(i *plugin.UpdateIndex) { i.PluginID = "com.example.other" }},
		{"version", func(i *plugin.UpdateIndex) { i.Releases[0].Version = "not-semver" }},
		{"channel", func(i *plugin.UpdateIndex) { i.Releases[0].Channel = "nightly" }},
		{"published-at", func(i *plugin.UpdateIndex) { i.Releases[0].PublishedAt = "yesterday" }},
		{"min-host", func(i *plugin.UpdateIndex) { i.Releases[0].MinHostVersion = "bad" }},
		{"api-version", func(i *plugin.UpdateIndex) { i.Releases[0].APIVersion = "mterm.plugin/v2" }},
		{"notes-control", func(i *plugin.UpdateIndex) { i.Releases[0].Notes = "bad\x00notes" }},
		{"no-artifacts", func(i *plugin.UpdateIndex) { i.Releases[0].Artifacts = nil }},
		{"target", func(i *plugin.UpdateIndex) { i.Releases[0].Artifacts[0].Target = "plan9-386" }},
		{"size", func(i *plugin.UpdateIndex) { i.Releases[0].Artifacts[0].Size = 0 }},
		{"sha", func(i *plugin.UpdateIndex) { i.Releases[0].Artifacts[0].SHA256 = "xyz" }},
		{"url", func(i *plugin.UpdateIndex) { i.Releases[0].Artifacts[0].URL = "http://example.com/plugin" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			index := base()
			tc.mutate(&index)
			if err := validateUpdateIndex(item, index, true, false); err == nil {
				t.Fatalf("invalid update index accepted: %+v", index)
			}
		})
	}
}

func TestPluginPackageSecurityMatrix(t *testing.T) {
	for _, name := range []string{
		"../evil", "/abs", "C:/evil", `\\server\share\evil`, "bin/..", "bin/CON", "bin/NUL.txt",
		"bin/COM1", "bin/AUX.log", "assets/icon.svg.", "assets/icon.svg ", "a//b",
	} {
		if _, ok := cleanArchiveName(name, false); ok {
			t.Fatalf("unsafe cross-platform archive name accepted: %q", name)
		}
	}
	pkg := buildTestPackage(t, plugin.Manifest{}, nil)
	if _, err := ReadPackage(pkg.Output, testTarget(), "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="); err == nil {
		t.Fatal("wrong publisher key accepted")
	}
	other := "linux-arm64"
	if testTarget() == other {
		other = "windows-amd64"
	}
	if _, err := ReadPackage(pkg.Output, other, ""); err == nil {
		t.Fatal("wrong target accepted")
	}
	tampered := filepath.Join(t.TempDir(), "tampered.mterm-plugin")
	writeRawPackage(t, tampered, func(files map[string][]byte) {
		files["bin/fake-plugin"] = []byte("changed")
	})
	if _, err := ReadPackage(tampered, testTarget(), pkg.PublicKey); err == nil {
		t.Fatal("tampered binary accepted")
	}
	// Windows CRLF text resources are accepted, while a non-executable runtime
	// binary must be rejected before installation.
	if _, err := buildPackageRaw(t, plugin.Manifest{}, map[string][]byte{"README.md": []byte("line 1\r\nline 2\r\n")}); err != nil {
		t.Fatalf("CRLF README rejected: %v", err)
	}
	noExec := filepath.Join(t.TempDir(), "no-exec.mterm-plugin")
	rawFile, err := os.Create(noExec)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(rawFile)
	base := map[string][]byte{
		"manifest.json": []byte(`{"schemaVersion":1,"apiVersion":"mterm.plugin/v1","id":"com.example.noexec","name":"NoExec","version":"1.0.0","target":"` + testTarget() + `","runtime":{"binary":"bin/demo","activation":"lazy"},"update":{"apiVersion":"mterm.plugin-update/v1","provider":"local-directory","url":"/tmp","channel":"stable"}}`),
		"bin/demo":      []byte("#!/bin/sh\n"),
	}
	for name, data := range base {
		writeZipEntry(t, zw, name, data, 0o644)
	}
	_ = zw.Close()
	_ = rawFile.Close()
	if _, err := ReadPackage(noExec, testTarget(), ""); err == nil {
		t.Fatal("non-executable runtime binary accepted")
	}
	badJSON := plugin.Manifest{Config: &plugin.ConfigSpec{Schema: "config.schema.json"}}
	if _, err := buildPackageRaw(t, badJSON, map[string][]byte{
		"config.schema.json": []byte(`{"type":"object","additionalProperties":false,"properties":{"x":{"type":"string","title":"bad\u0000title"}}}`),
	}); err == nil {
		t.Fatal("JSON resource with decoded control character accepted")
	}
	// A disk-space failure must not leave staged files, a version directory or
	// an installation record behind.
	f := newPluginFixture(t)
	manifest := processManifest("com.example.diskfail", "1.0.0")
	failPkg := buildFakePlugin(t, f, manifest, nil)
	f.mu.Lock()
	f.freeDisk = 1
	f.mu.Unlock()
	if _, err := f.manager.Install(context.Background(), application.PluginInstallRequest{
		Path: failPkg.Output, PublisherKey: failPkg.PublicKey, Trust: plugin.TrustThirdParty, Source: "offline",
		ConfirmedPublisher: true, ConfirmedPermissions: true,
	}); err == nil {
		t.Fatal("install succeeded without disk space")
	}
	if _, err := os.Stat(f.manager.versionDir(manifest.ID, manifest.Version)); !os.IsNotExist(err) {
		t.Fatalf("disk failure left version directory: %v", err)
	}
	if _, err := f.repo.PluginInstallation(manifest.ID); err == nil {
		t.Fatal("disk failure persisted installation record")
	}
	assertStagingEmpty(t, f.manager.repoRoot())
}

func TestOfficialPluginSignatureAndTargetValidation(t *testing.T) {
	officialPub, officialPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	_, otherPriv, _ := GenerateKeyPair()
	bundleDir := t.TempDir()
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.BundledDir = bundleDir
		cfg.officialPublisherKey = officialPub
	})
	manifest := processManifest("io.example.signaturecheck", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	good := buildFakePlugin(t, f, manifest, nil, officialPriv)
	otherPub, _, _ := GenerateKeyPair()
	bad := buildFakePlugin(t, f, manifest, nil, otherPriv)
	copyFile(t, good.Output, filepath.Join(bundleDir, "good.mterm-plugin"))
	copyFile(t, bad.Output, filepath.Join(bundleDir, "bad.mterm-plugin"))
	manager2, err := NewManager(f.manager.config)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	catalog, err := manager2.Catalog(context.Background())
	if err != nil || len(catalog.Entries) != 1 || catalog.Entries[0].ID != manifest.ID || catalog.Entries[0].Trust != plugin.TrustOfficial {
		t.Fatalf("bundled signature filter = %+v, %v", catalog, err)
	}
	otherTarget := "darwin-arm64"
	if testTarget() == otherTarget {
		otherTarget = "linux-amd64"
	}
	if _, err := ReadPackage(good.Output, otherTarget, officialPub); err == nil {
		t.Fatal("official package accepted for another target")
	}
	if _, err := ReadPackage(good.Output, testTarget(), otherPub); err == nil {
		t.Fatal("non-official signature accepted as official")
	}
	installed, err := manager2.InstallBundledWithConsent(context.Background(), manifest.ID, manifest.Permissions, true)
	if err != nil || installed.Enabled || installed.Trust != plugin.TrustOfficial {
		t.Fatalf("official bundled install = %+v, %v", installed, err)
	}
}

func TestPluginMarketPlatformMismatch(t *testing.T) {
	pub, _, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	other := "windows-amd64"
	if testTarget() == other {
		other = "linux-amd64"
	}
	entry, ok := marketCatalogEntry(plugin.MarketEntry{
		ID: "com.example.otherplatform", Name: "Other Platform", Version: "1.0.0", PublisherKey: pub,
		Targets: []string{other}, Artifacts: []plugin.MarketArtifact{{Target: other, URL: "https://example.com/pkg.mterm-plugin", Size: 10, SHA256: strings.Repeat("a", 64)}},
	}, application.PluginSource{ID: "community", Name: "Community", URL: "https://example.com/index.json", PublicKey: pub, Enabled: true},
		mustURL(t, "https://example.com/index.json"), testTarget(), OfficialPublisherKey)
	if !ok || entry.Unavailable == "" || entry.DownloadURL != "" {
		t.Fatalf("wrong-platform market entry = %+v", entry)
	}
}

func pluginapiEventRefresh() pluginapi.UIEvent {
	return pluginapi.UIEvent{EventID: "evt-refresh", Kind: "refresh"}
}

func sha256HexForTest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestPluginTrustAnchorPinned(t *testing.T) {
	pkg := buildTestPackage(t, plugin.Manifest{}, nil)
	otherPub, _, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPackage(pkg.Output, testTarget(), otherPub); err == nil {
		t.Fatal("package accepted under a different pinned publisher key")
	}
	parsed, err := ReadPackage(pkg.Output, testTarget(), pkg.PublicKey)
	if err != nil || parsed.PublisherKey != pkg.PublicKey {
		t.Fatalf("pinned package verification = %+v, %v", parsed, err)
	}
}

func TestPluginSignatureEnforcement(t *testing.T) {
	unsigned := filepath.Join(t.TempDir(), "unsigned.mterm-plugin")
	writeRawPackage(t, unsigned, func(files map[string][]byte) { delete(files, "signature.json") })
	if _, err := ReadPackage(unsigned, testTarget(), ""); err == nil {
		t.Fatal("unsigned plugin package was accepted")
	}
	corrupt := filepath.Join(t.TempDir(), "corrupt.mterm-plugin")
	writeRawPackage(t, corrupt, func(files map[string][]byte) {
		var signature PackageSignature
		_ = json.Unmarshal(files["signature.json"], &signature)
		signature.Signature = "AAAA"
		files["signature.json"], _ = json.Marshal(signature)
	})
	if _, err := ReadPackage(corrupt, testTarget(), ""); err == nil {
		t.Fatal("corrupt plugin signature was accepted")
	}
	pkg := buildTestPackage(t, plugin.Manifest{}, nil)
	otherPub, _, _ := GenerateKeyPair()
	if _, err := ReadPackage(pkg.Output, testTarget(), otherPub); err == nil {
		t.Fatal("publisher key mismatch was accepted")
	}
}

func TestPluginStorageNamespaceAndBounds(t *testing.T) {
	f := newPluginFixture(t)
	item := plugin.Installation{
		ID: "com.example.storage", ActiveVersion: "1.0.0", Permissions: []string{plugin.PermissionStorageSelf},
		GrantedPermissions: []string{plugin.PermissionStorageSelf},
	}
	for _, params := range []string{
		`{"namespace":"bad.namespace","key":"k","value":{"x":1}}`,
		`{"namespace":"settings","key":"bad key","value":{"x":1}}`,
		`{"namespace":"settings","key":"k","value":{"x":"` + strings.Repeat("a", plugin.MaxConfigBytes+1) + `"}}`,
		`{"namespace":"settings","key":"k","value":{"x":"bad\u0000value"}}`,
	} {
		_, err := f.manager.handleHostCall(context.Background(), item, hostMethodStorageSet, json.RawMessage(params))
		var hostErr *HostError
		if !errors.As(err, &hostErr) || hostErr.Code != hostErrInvalid {
			t.Fatalf("invalid storage params %q error = %v", params, err)
		}
	}
	if _, err := f.manager.handleHostCall(context.Background(), item, hostMethodStorageSet, json.RawMessage(`{"namespace":"settings","key":"theme","value":{"mode":"dark"}}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := f.manager.handleHostCall(context.Background(), item, hostMethodStorageGet, json.RawMessage(`{"namespace":"settings","key":"theme"}`))
	if err != nil || !strings.Contains(fmt.Sprint(raw), "dark") {
		t.Fatalf("storage get = %v, %v", raw, err)
	}
	if _, err := f.repo.PluginState("com.example.other", "data/settings/theme"); err == nil {
		t.Fatal("plugin state leaked across plugin IDs")
	}
	keys, err := f.manager.handleHostCall(context.Background(), item, hostMethodStorageList, json.RawMessage(`{"namespace":"settings"}`))
	if err != nil || !strings.Contains(fmt.Sprint(keys), "theme") {
		t.Fatalf("storage list = %v, %v", keys, err)
	}
}

func TestPluginUpdateContractValidation(t *testing.T) {
	valid := []plugin.UpdateSpec{
		{APIVersion: plugin.UpdateAPIVersion, Provider: "https-json", URL: "https://example.com/plugin-index.json", Channel: "stable"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "github-release", GitHub: "owner/repo", TagPrefix: "v", Channel: "beta"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "local-directory", URL: "/tmp/plugins", Channel: "stable"},
	}
	for _, spec := range valid {
		if err := plugin.ValidateUpdateSpec(spec); err != nil {
			t.Fatalf("valid update spec rejected: %+v: %v", spec, err)
		}
	}
	invalid := []plugin.UpdateSpec{
		{Provider: "https-json", URL: "https://example.com/index.json"},
		{APIVersion: "mterm.plugin-update/v2", Provider: "local-directory", URL: "/tmp"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "http", URL: "https://example.com/index.json"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "https-json", URL: "http://example.com/index.json"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "https-json", URL: "https://example.com/index.json?token=x"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "github-release", GitHub: "owner/repo"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "local-directory"},
		{APIVersion: plugin.UpdateAPIVersion, Provider: "https-json", URL: "https://example.com/index.json", Channel: "nightly"},
	}
	for _, spec := range invalid {
		if err := plugin.ValidateUpdateSpec(spec); err == nil {
			t.Fatalf("invalid update spec accepted: %+v", spec)
		}
	}
}

type memoryUpdateProvider struct {
	data      []byte
	candidate plugin.UpdateCandidate
}

func (p *memoryUpdateProvider) Check(context.Context, plugin.Installation) ([]plugin.UpdateCandidate, error) {
	return []plugin.UpdateCandidate{p.candidate}, nil
}

func (p *memoryUpdateProvider) Fetch(ctx context.Context, _ plugin.Installation, _ plugin.UpdateCandidate, dst io.Writer, progress func(int64, int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	n, err := dst.Write(p.data)
	if err == nil && progress != nil {
		progress(int64(n), int64(len(p.data)))
	}
	return err
}

func TestPluginUpdatePackageVerification(t *testing.T) {
	f := newPluginFixture(t)
	v1 := processManifest("com.example.verifyupdate", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	_, v1Pkg := installFakePlugin(t, f, v1, fakeBehavior{})
	current, _ := f.repo.PluginInstallation(v1.ID)
	v2 := buildFakePlugin(t, f, processManifest(v1.ID, "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir }), nil, v1Pkg.PrivateKey)
	data, _ := os.ReadFile(v2.Output)
	digest := sha256HexForTest(data)
	valid := plugin.UpdateCandidate{
		PluginID: v1.ID, Version: "2.0.0", Channel: "stable", Target: testTarget(), Size: int64(len(data)),
		SHA256: digest, Signature: "embedded-package", Source: "test",
	}
	prepared, err := f.manager.prepareUpdate(context.Background(), current, &memoryUpdateProvider{data: data, candidate: valid}, valid)
	if err != nil || prepared.Path == "" {
		t.Fatalf("valid update preparation = %+v, %v", prepared, err)
	}
	_ = os.Remove(prepared.Path)
	cases := []struct {
		name      string
		candidate plugin.UpdateCandidate
		payload   []byte
	}{
		{"size", func() plugin.UpdateCandidate { c := valid; c.Size++; return c }(), data},
		{"sha256", func() plugin.UpdateCandidate { c := valid; c.SHA256 = strings.Repeat("0", 64); return c }(), data},
		{"target", func() plugin.UpdateCandidate { c := valid; c.Target = "darwin-arm64"; return c }(), data},
		{"manifest-digest", func() plugin.UpdateCandidate { c := valid; c.ManifestDigest = strings.Repeat("0", 64); return c }(), data},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.manager.prepareUpdate(context.Background(), current, &memoryUpdateProvider{data: tc.payload, candidate: tc.candidate}, tc.candidate); err == nil {
				t.Fatal("invalid update candidate accepted")
			}
		})
	}
	// Packages whose embedded identity or version disagrees with the candidate
	// are rejected after full signature verification.
	otherPriv := v2.PrivateKey
	_, badPriv, _ := GenerateKeyPair()
	otherKeyPkg := buildFakePlugin(t, f, processManifest(v1.ID, "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir }), nil, badPriv)
	otherKeyData, _ := os.ReadFile(otherKeyPkg.Output)
	otherKeyCandidate := valid
	otherKeyCandidate.SHA256 = sha256HexForTest(otherKeyData)
	otherKeyCandidate.Size = int64(len(otherKeyData))
	otherKeyPrepared, err := f.manager.prepareUpdate(context.Background(), current, &memoryUpdateProvider{data: otherKeyData, candidate: otherKeyCandidate}, otherKeyCandidate)
	if err != nil || len(otherKeyPrepared.Mismatches) == 0 {
		t.Fatalf("different publisher update was not surfaced as explicit mismatch: %+v, %v", otherKeyPrepared, err)
	}
	_ = os.Remove(otherKeyPrepared.Path)
	otherID := buildFakePlugin(t, f, processManifest("com.example.otherupdate", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir }), nil, otherPriv)
	otherIDData, _ := os.ReadFile(otherID.Output)
	otherIDCandidate := valid
	otherIDCandidate.SHA256 = sha256HexForTest(otherIDData)
	otherIDCandidate.Size = int64(len(otherIDData))
	if _, err := f.manager.prepareUpdate(context.Background(), current, &memoryUpdateProvider{data: otherIDData, candidate: otherIDCandidate}, otherIDCandidate); err == nil {
		t.Fatal("update package with a different plugin ID accepted")
	}
	otherVersion := buildFakePlugin(t, f, processManifest(v1.ID, "2.1.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir }), nil, otherPriv)
	otherVersionData, _ := os.ReadFile(otherVersion.Output)
	otherVersionCandidate := valid
	otherVersionCandidate.SHA256 = sha256HexForTest(otherVersionData)
	otherVersionCandidate.Size = int64(len(otherVersionData))
	if _, err := f.manager.prepareUpdate(context.Background(), current, &memoryUpdateProvider{data: otherVersionData, candidate: otherVersionCandidate}, otherVersionCandidate); err == nil {
		t.Fatal("update package with a mismatched version accepted")
	}
}

func TestPluginUpdateCacheAndRetry(t *testing.T) {
	var calls atomic.Int32
	var conditional atomic.Bool
	body := []byte(`{"schemaVersion":1,"pluginId":"com.example.cache","releases":[]}`)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n <= 2 {
			http.Error(w, "temporary", http.StatusInternalServerError)
			return
		}
		if r.Header.Get("If-None-Match") == `"cache-v1"` {
			conditional.Store(true)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"cache-v1"`)
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		_, _ = w.Write(body)
	}))
	defer server.Close()
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.HTTPClient = server.Client()
		cfg.UpdateRetryBase = time.Millisecond
	})
	first, err := f.manager.cachedHTTP(context.Background(), "cache-test", server.URL+"/index.json", false, nil, 1<<20)
	if err != nil || string(first) != string(body) || calls.Load() != 3 {
		t.Fatalf("retry/cache first fetch = %q calls=%d err=%v", first, calls.Load(), err)
	}
	second, err := f.manager.cachedHTTP(context.Background(), "cache-test", server.URL+"/index.json", false, nil, 1<<20)
	if err != nil || string(second) != string(body) || !conditional.Load() {
		t.Fatalf("conditional cache fetch = %q conditional=%t err=%v", second, conditional.Load(), err)
	}
}

func TestPluginStartupFailureBacksOffAndQuarantines(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.startupfail", "1.0.0", func(m *plugin.Manifest) {
		m.Runtime.Activation = plugin.ActivationBackground
		m.Entries = nil
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{CrashOnInit: true})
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
	if err := manager2.Restore(context.Background()); err != nil {
		t.Fatalf("restore returned a blocking error: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		statuses, _ := manager2.List(context.Background())
		return len(statuses) == 1 && statuses[0].State == application.PluginStateQuarantined
	}, "startup failures did not reach quarantine")
	manager2.mu.RLock()
	failures := len(manager2.crashTimes[manifest.ID])
	manager2.mu.RUnlock()
	if failures != crashQuarantine {
		t.Fatalf("startup crash count = %d, want %d", failures, crashQuarantine)
	}
}

func TestPluginSessionContextRequiresPermission(t *testing.T) {
	session := application.PluginSession{Key: "pane-1", TabKey: "tab-1", PaneKey: "pane-1", Title: "prod", HostID: "h1", HostName: "web-1", Connected: true}
	base := plugin.Installation{
		ID: "com.example.sessionpermission", Permissions: []string{plugin.PermissionSessionContext},
		Manifest: plugin.Manifest{Permissions: []string{plugin.PermissionSessionContext}},
	}
	without := sessionForPlugin(base, session)
	if without == nil || without.Key != "pane-1" || without.HostID != "" || without.HostName != "" || without.Title != "" || without.Connected {
		t.Fatalf("session metadata leaked without session:context: %+v", without)
	}
	base.GrantedPermissions = []string{plugin.PermissionSessionContext}
	with := sessionForPlugin(base, session)
	if with == nil || with.HostID != "h1" || with.HostName != "web-1" || with.Title != "prod" || !with.Connected {
		t.Fatalf("granted session:context did not expose sanitized context: %+v", with)
	}
}
