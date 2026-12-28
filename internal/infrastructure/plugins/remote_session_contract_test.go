package plugins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

func TestPluginSessionContextFlagsRemoteAndStripsHostDetails(t *testing.T) {
	remote := application.PluginSession{
		Key: "pane-1", TabKey: "tab-1", PaneKey: "pane-1", Title: "prod shell",
		HostID: "h1", HostName: "web-1", Connected: true, Remote: true,
	}
	withPermission := plugin.Installation{
		Permissions:        []string{plugin.PermissionSessionContext},
		GrantedPermissions: []string{plugin.PermissionSessionContext},
	}
	granted := sessionForPlugin(withPermission, remote)
	if granted == nil || granted.HostID != "h1" || granted.HostName != "web-1" || granted.Title != "prod shell" || !granted.Connected || !granted.Remote {
		t.Fatalf("session with session:context = %+v", granted)
	}

	withoutPermission := plugin.Installation{}
	stripped := sessionForPlugin(withoutPermission, remote)
	if stripped == nil || stripped.Key != "pane-1" || stripped.HostID != "" || stripped.HostName != "" || stripped.Title != "" || stripped.Connected || !stripped.Remote {
		t.Fatalf("session without session:context = %+v", stripped)
	}
	if roundTrip := pluginSessionValue(stripped); roundTrip.HostID != "" || !roundTrip.Remote {
		t.Fatalf("stripped session round trip = %+v", roundTrip)
	}
}

func TestBundledOfficialUpdateWithPermissionsRequiresConsent(t *testing.T) {
	officialPub, officialPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := t.TempDir()
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.BundledDir = bundleDir
		cfg.officialPublisherKey = officialPub
	})
	ctx := context.Background()
	id := "io.example.bundlepermissions"
	v1Manifest := processManifest(id, "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
	})
	v1Pkg := buildFakePlugin(t, f, v1Manifest, nil, officialPriv)
	copyFile(t, v1Pkg.Output, filepath.Join(bundleDir, "official.mterm-plugin"))
	f.manager.discoverBundled()
	installed, err := f.manager.InstallBundledWithConsent(ctx, id, v1Manifest.Permissions, true)
	if err != nil {
		t.Fatal(err)
	}
	if installed.ActiveVersion != "1.0.0" || len(installed.GrantedPermissions) != 1 {
		t.Fatalf("installed v1 = %+v", installed)
	}

	v2Manifest := processManifest(id, "2.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf, plugin.PermissionSessionContext, plugin.PermissionSessionSystemRead}
	})
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, officialPriv)
	copyFile(t, v2Pkg.Output, filepath.Join(bundleDir, "official.mterm-plugin"))
	f.manager.discoverBundled()

	status, err := f.manager.CheckUpdate(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if status.Available != "2.0.0" || status.Candidate == nil || status.Candidate.Source != "bundled" || !status.RequiresPermissionConfirmation {
		t.Fatalf("bundled update status = %+v", status)
	}
	if len(status.AddedPermissions) != 2 || status.AddedPermissions[0] != plugin.PermissionSessionContext || status.AddedPermissions[1] != plugin.PermissionSessionSystemRead {
		t.Fatalf("bundled added permissions = %v", status.AddedPermissions)
	}
	_, err = f.manager.InstallUpdate(ctx, id, false)
	var consent *application.PluginUpdateConsentRequired
	if !errors.As(err, &consent) || len(consent.AddedPermissions) != 2 {
		t.Fatalf("unconfirmed bundled permission update error = %v, consent=%+v", err, consent)
	}
	current, err := f.repo.PluginInstallation(id)
	if err != nil || current.ActiveVersion != "1.0.0" {
		t.Fatalf("plugin changed before consent: %+v, %v", current, err)
	}
	updated, err := f.manager.InstallUpdate(ctx, id, true)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ActiveVersion != "2.0.0" || len(updated.GrantedPermissions) != 3 {
		t.Fatalf("updated bundled plugin = %+v", updated)
	}
	if _, err := os.Stat(filepath.Join(f.manager.versionDir(id, "2.0.0"), "manifest.json")); err != nil {
		t.Fatalf("updated bundle files missing: %v", err)
	}
}
