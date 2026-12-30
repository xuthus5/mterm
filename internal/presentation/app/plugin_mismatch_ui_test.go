package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/plugin"
)

func testPluginMismatch(kind, message, expected, actual string) application.PluginInstallMismatch {
	return application.PluginInstallMismatch{
		Kind: kind, Message: message, Expected: expected, Actual: actual,
		ExpectedFingerprint: plugin.PublisherFingerprint(expected),
		ActualFingerprint:   plugin.PublisherFingerprint(actual),
	}
}

func TestPluginOfflineInstallMismatchRequiresExplicitForce(t *testing.T) {
	mismatch := testPluginMismatch(
		application.PluginInstallMismatchPublisherKey,
		"插件发布者公钥与已固定信任根不一致，缺少固定公钥的轮换签名",
		"old-key", "new-key",
	)
	var installReq application.PluginInstallRequest
	installCalls := 0
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.InspectFn = func(ctx context.Context, path string) (application.PluginPackagePreview, error) {
			return application.PluginPackagePreview{
				Path: path, Manifest: processManifestForUITest("com.example.offlinemismatch", "2.0.0"),
				PackageDigest: strings.Repeat("e", 64), PackageSize: 2048,
				PublisherKey: "new-key", PublisherFingerprint: plugin.PublisherFingerprint("new-key"),
				Trust: plugin.TrustThirdParty, Mismatches: []application.PluginInstallMismatch{mismatch},
			}, nil
		}
		manager.InstallFn = func(ctx context.Context, req application.PluginInstallRequest) (plugin.Installation, error) {
			installCalls++
			installReq = req
			return plugin.Installation{ID: req.ExpectedPluginID, Name: "Offline Mismatch", ActiveVersion: req.ExpectedVersion}, nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginOfflineImport); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.plugins.importDialog.Peek().path.Set("/tmp/offline-mismatch.mterm-plugin")
	tt.Frame()
	if err := tt.Click(uiPluginInspectContinue); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return a.plugins.installDialog.Peek() != nil })
	tt.Frame()
	if !tt.HasExactText(uiPluginMismatchWarning) || !tt.HasExactText(mismatch.Message) || !tt.HasExactText(uiPluginMismatchForceCheckbox) {
		t.Fatalf("install mismatch warning missing: %v", tt.Texts())
	}
	if info := accessInfo(t, tt, uiPluginConfirmInstall); !info.Disabled {
		t.Fatalf("mismatch install confirm was enabled before force confirmation: %+v", info)
	}
	// Force confirmation and normal publisher confirmation are both required.
	clickAccessRole(t, tt, ui.RoleCheckBox, uiPluginMismatchForceCheckbox)
	if info := accessInfo(t, tt, uiPluginConfirmInstall); !info.Disabled {
		t.Fatalf("third-party mismatch install skipped publisher confirmation: %+v", info)
	}
	scroll, ok := tt.AccessByRole(ui.RoleScroll, "")
	if !ok {
		t.Fatal("install consent dialog has no scroll container")
	}
	tt.Scroll(scroll.Bounds.Center(), 0, 600)
	tt.Frame()
	clickAccessRole(t, tt, ui.RoleCheckBox, uiPluginConfirmPublisher)
	if info := accessInfo(t, tt, uiPluginConfirmInstall); info.Disabled {
		t.Fatalf("mismatch install stayed disabled after explicit confirmation: %+v", info)
	}
	if err := tt.Click(uiPluginConfirmInstall); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return installCalls == 1 && a.plugins.installDialog.Peek() == nil })
	if !installReq.ForceMismatch || installReq.Source != "offline" {
		t.Fatalf("offline mismatch install request = %+v", installReq)
	}
}

func TestPluginCatalogInstallSurfacesBackendMismatch(t *testing.T) {
	entry := plugin.CatalogEntry{
		ID: "com.example.catalogmismatch", Name: "Catalog Mismatch", Version: "2.0.0", Source: "official",
		Publisher: "mterm", PublisherKey: "catalog-key", Trust: plugin.TrustOfficialMarket,
		Targets: []string{"linux-amd64"}, Size: 4096, SHA256: strings.Repeat("d", 64),
		DownloadURL: "https://example.com/catalog-mismatch.mterm-plugin",
	}
	mismatch := testPluginMismatch(
		application.PluginInstallMismatchSource,
		"插件来源与首次安装记录不一致", "bundled", "official",
	)
	var forces []bool
	var calls int
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.CatalogData = application.PluginCatalog{Entries: []plugin.CatalogEntry{entry}}
		manager.InstallCatalogFn = func(ctx context.Context, got plugin.CatalogEntry, granted []string, confirmed bool, force bool) (plugin.Installation, error) {
			calls++
			forces = append(forces, force)
			if !force {
				return plugin.Installation{}, &application.PluginInstallMismatchRequired{
					PluginID: got.ID, Mismatches: []application.PluginInstallMismatch{mismatch},
				}
			}
			manager.Statuses = append(manager.Statuses, pluginTestStatus(got.ID, got.Name, got.Version, application.PluginStateDisabled, false, false, granted))
			return plugin.Installation{ID: got.ID, Name: got.Name, ActiveVersion: got.Version}, nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click("Catalog Mismatch 2.0.0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiPluginInstall); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if info := accessInfo(t, tt, uiPluginConfirmInstall); info.Disabled {
		t.Fatalf("official market install initially disabled: %+v", info)
	}
	if err := tt.Click(uiPluginConfirmInstall); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool {
		dialog := a.plugins.installDialog.Peek()
		return calls == 1 && dialog != nil && len(dialog.mismatches.Peek()) == 1
	})
	tt.Frame()
	if !tt.HasExactText(uiPluginMismatchWarning) || !tt.HasExactText(mismatch.Message) {
		t.Fatalf("backend mismatch warning missing: %v", tt.Texts())
	}
	if info := accessInfo(t, tt, uiPluginConfirmInstall); !info.Disabled {
		t.Fatalf("backend mismatch install confirm was enabled without force: %+v", info)
	}
	clickAccessRole(t, tt, ui.RoleCheckBox, uiPluginMismatchForceCheckbox)
	if info := accessInfo(t, tt, uiPluginConfirmInstall); info.Disabled {
		t.Fatalf("backend mismatch install stayed disabled after force: %+v", info)
	}
	if err := tt.Click(uiPluginConfirmInstall); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return calls == 2 && a.plugins.installDialog.Peek() == nil })
	if len(forces) != 2 || forces[0] || !forces[1] {
		t.Fatalf("catalog install force flags = %v", forces)
	}
}

func TestPluginUpdateMismatchConsentRequiresExplicitForce(t *testing.T) {
	status := pluginTestStatus("com.example.updatemismatchui", "Update Mismatch", "1.0.0",
		application.PluginStateStopped, true, true, nil,
		pluginTestEntry("main", "Update Mismatch", plugin.SurfaceSessionDock, plugin.ScopeApplication))
	mismatch := testPluginMismatch(
		application.PluginInstallMismatchPublisherKey,
		"更新包发布者公钥与已固定信任根不一致，缺少固定公钥的轮换签名",
		"old-update-key", "new-update-key",
	)
	update := application.PluginUpdateStatus{
		PluginID: status.Installation.ID, Installed: "1.0.0", Available: "2.0.0", LastCheckedAt: time.Now(),
		Candidate: &plugin.UpdateCandidate{
			PluginID: status.Installation.ID, Version: "2.0.0", Channel: "stable", Target: "linux-amd64",
			Size: 4096, SHA256: strings.Repeat("c", 64), Notes: "security update",
		},
		Mismatches: []application.PluginInstallMismatch{mismatch}, RequiresPermissionConfirmation: true,
	}
	type updateCall struct {
		allow bool
		force bool
	}
	var calls []updateCall
	a, h, _ := newPluginScreenFixture(t, func(manager *fakes.PluginManager) {
		manager.Statuses = []application.PluginStatus{status}
		manager.Updates = []application.PluginUpdateStatus{update}
		manager.InstallUpdateFn = func(ctx context.Context, id string, allow bool, force bool) (plugin.Installation, error) {
			calls = append(calls, updateCall{allow: allow, force: force})
			if !force {
				return plugin.Installation{}, &application.PluginUpdateConsentRequired{
					PluginID: id, Version: "2.0.0",
					Mismatches: []application.PluginInstallMismatch{mismatch},
				}
			}
			manager.Updates[0].Candidate = nil
			manager.Updates[0].Available = ""
			manager.Updates[0].Mismatches = nil
			manager.Updates[0].RequiresPermissionConfirmation = false
			manager.Statuses[0].Installation.ActiveVersion = "2.0.0"
			manager.Statuses[0].Installation.Version = "2.0.0"
			return plugin.Installation{ID: id, ActiveVersion: "2.0.0"}, nil
		}
	})
	tt := ui.NewTester(a.pluginCenterWindowView, 1060, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiPluginUpdatesTab); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(uiPluginMismatchWarning) || !tt.HasExactText(mismatch.Message) {
		t.Fatalf("update card mismatch warning missing: %v", tt.Texts())
	}
	if err := tt.Click(uiPluginUpdateNow); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(calls) == 1 && a.plugins.updateDialog.Peek() != nil })
	tt.Frame()
	if !tt.HasExactText(uiPluginMismatchWarning) || !tt.HasExactText(mismatch.Message) || !tt.HasExactText(uiPluginMismatchForceCheckbox) {
		t.Fatalf("update consent mismatch warning missing: %v", tt.Texts())
	}
	if info := accessInfo(t, tt, uiPluginUpdateConsentConfirm); !info.Disabled {
		t.Fatalf("update mismatch confirm was enabled without force: %+v", info)
	}
	clickAccessRole(t, tt, ui.RoleCheckBox, uiPluginMismatchForceCheckbox)
	if info := accessInfo(t, tt, uiPluginUpdateConsentConfirm); info.Disabled {
		t.Fatalf("update mismatch confirm stayed disabled after force: %+v", info)
	}
	if err := tt.Click(uiPluginUpdateConsentConfirm); err != nil {
		t.Fatal(err)
	}
	waitForApp(t, h, func() bool { return len(calls) == 2 && a.plugins.updateDialog.Peek() == nil })
	if calls[0].allow || calls[0].force || !calls[1].allow || !calls[1].force {
		t.Fatalf("update mismatch force flags = %+v", calls)
	}
	if !tt.HasExactText(uiPluginUpdateSucceeded) {
		t.Fatalf("update mismatch success notice missing: %v", tt.Texts())
	}
}
