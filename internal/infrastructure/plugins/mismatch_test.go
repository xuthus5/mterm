package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

func newMarketTestServer(t *testing.T, indexBody, packageBody *[]byte) *httptest.Server {
	t.Helper()
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/market.json":
			_, _ = w.Write(*indexBody)
		case "/pkg.mterm-plugin":
			_, _ = w.Write(*packageBody)
		default:
			http.NotFound(w, r)
		}
	}))
}

func auditHasOperation(f *pluginFixture, pluginID, operation string) (application.PluginAuditEvent, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, event := range f.audits {
		if event.PluginID == pluginID && event.Operation == operation {
			return event, true
		}
	}
	return application.PluginAuditEvent{}, false
}

func TestPluginInstallMismatchSourceRequiresExplicitForce(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.sourcemismatch", "1.0.0")
	_, v1Pkg := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	v2Manifest := processManifest(v1Manifest.ID, "2.0.0")
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, v1Pkg.PrivateKey)
	req := application.PluginInstallRequest{
		Path: v2Pkg.Output, PublisherKey: v2Pkg.PublicKey, Trust: plugin.TrustThirdParty,
		Source: "another-source", ConfirmedPublisher: true, ConfirmedPermissions: true,
	}
	_, err := f.manager.Install(context.Background(), req)
	var mismatch *application.PluginInstallMismatchRequired
	if !errors.As(err, &mismatch) || len(mismatch.Mismatches) != 1 || mismatch.Mismatches[0].Kind != application.PluginInstallMismatchSource {
		t.Fatalf("source mismatch error = %#v, %v", err, err)
	}
	if mismatch.Mismatches[0].Expected != "test" || mismatch.Mismatches[0].Actual != "another-source" {
		t.Fatalf("source mismatch details = %+v", mismatch.Mismatches[0])
	}
	current, _ := f.repo.PluginInstallation(v1Manifest.ID)
	if current.ActiveVersion != "1.0.0" || current.Source != "test" {
		t.Fatalf("source mismatch changed installation: %+v", current)
	}
	if _, ok := auditHasOperation(f, v1Manifest.ID, "trust_override"); ok {
		t.Fatal("denied source mismatch recorded a trust override")
	}
	req.ForceMismatch = true
	updated, err := f.manager.Install(context.Background(), req)
	if err != nil {
		t.Fatalf("forced source mismatch install: %v", err)
	}
	if updated.ActiveVersion != "2.0.0" || updated.Source != "another-source" || updated.PreviousVersion != "1.0.0" {
		t.Fatalf("forced source update = %+v", updated)
	}
	event, ok := auditHasOperation(f, v1Manifest.ID, "trust_override")
	if !ok || !strings.Contains(event.ArgumentsSummary, "source") {
		t.Fatalf("forced source update audit = %+v, present=%t", event, ok)
	}
}

func TestPluginInstallMismatchPublisherKeyForceAndBoundaries(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.keymismatch", "1.0.0")
	installed, v1Pkg := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	oldFingerprint := installed.PublisherFingerprint

	_, otherPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	v2Manifest := processManifest(v1Manifest.ID, "2.0.0")
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, otherPriv)
	preview, err := f.manager.Inspect(context.Background(), v2Pkg.Output)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Trust != plugin.TrustThirdParty || len(preview.Mismatches) != 1 {
		t.Fatalf("key mismatch preview = %+v", preview)
	}
	keyMismatch := preview.Mismatches[0]
	if keyMismatch.Kind != application.PluginInstallMismatchPublisherKey ||
		keyMismatch.Expected != v1Pkg.PublicKey || keyMismatch.Actual != v2Pkg.PublicKey ||
		keyMismatch.ExpectedFingerprint != oldFingerprint ||
		keyMismatch.ActualFingerprint != plugin.PublisherFingerprint(v2Pkg.PublicKey) {
		t.Fatalf("key mismatch details = %+v", keyMismatch)
	}
	req := application.PluginInstallRequest{
		Path: v2Pkg.Output, PublisherKey: preview.PublisherKey, Trust: plugin.TrustThirdParty,
		Source: "test", ConfirmedPublisher: true, ConfirmedPermissions: true,
	}
	_, err = f.manager.Install(context.Background(), req)
	var required *application.PluginInstallMismatchRequired
	if !errors.As(err, &required) || len(required.Mismatches) != 1 || required.Mismatches[0].Kind != application.PluginInstallMismatchPublisherKey {
		t.Fatalf("publisher mismatch error = %#v, %v", err, err)
	}
	current, _ := f.repo.PluginInstallation(v1Manifest.ID)
	if current.ActiveVersion != "1.0.0" || current.PinnedPublisherKey != v1Pkg.PublicKey {
		t.Fatalf("publisher mismatch changed installation: %+v", current)
	}

	// A tampered package cannot be forced through even when ForceMismatch is set.
	parsed, err := ReadPackage(v2Pkg.Output, testTarget(), "")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for name, data := range parsed.Files {
		files[name] = append([]byte(nil), data...)
	}
	files[v2Manifest.Runtime.Binary] = []byte("#!/bin/sh\necho tampered\n")
	tamperedPath := filepath.Join(t.TempDir(), "tampered.mterm-plugin")
	writeZipFiles(t, tamperedPath, files)
	req.Path = tamperedPath
	req.PublisherKey = v2Pkg.PublicKey
	req.ForceMismatch = true
	if _, err := f.manager.Install(context.Background(), req); err == nil {
		t.Fatal("tampered package installed with ForceMismatch")
	}
	current, _ = f.repo.PluginInstallation(v1Manifest.ID)
	if current.ActiveVersion != "1.0.0" || current.PinnedPublisherKey != v1Pkg.PublicKey {
		t.Fatalf("tampered package changed installation: %+v", current)
	}

	// An invalid rotation countersignature is a signature failure, not a
	// source/publisher mismatch and must be rejected even with ForceMismatch.
	newPub, newPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	rotationManifest := processManifest(v1Manifest.ID, "2.0.0")
	rotated := buildFakePlugin(t, f, rotationManifest, nil, newPriv, v1Pkg.PrivateKey)
	rotatedParsed, err := ReadPackage(rotated.Output, testTarget(), "")
	if err != nil {
		t.Fatal(err)
	}
	badFiles := map[string][]byte{}
	for name, data := range rotatedParsed.Files {
		badFiles[name] = append([]byte(nil), data...)
	}
	var sig PackageSignature
	if err := json.Unmarshal(badFiles["signature.json"], &sig); err != nil {
		t.Fatal(err)
	}
	if len(sig.Countersignatures) != 1 {
		t.Fatalf("rotation countersignatures = %+v", sig.Countersignatures)
	}
	sig.Countersignatures[0].Signature = strings.Repeat("A", 88)
	rawSig, _ := json.MarshalIndent(sig, "", "  ")
	badFiles["signature.json"] = append(rawSig, '\n')
	badRotationPath := filepath.Join(t.TempDir(), "bad-rotation.mterm-plugin")
	writeZipFiles(t, badRotationPath, badFiles)
	req.Path = badRotationPath
	req.PublisherKey = newPub
	req.ForceMismatch = true
	if _, err := f.manager.Install(context.Background(), req); err == nil || !strings.Contains(err.Error(), "轮换签名") {
		t.Fatalf("invalid rotation countersignature error = %v", err)
	}

	// Forcing a valid publisher-key mismatch updates the pin, preserves the
	// previous trust metadata, and writes a trust_override audit entry.
	req.Path = v2Pkg.Output
	req.PublisherKey = v2Pkg.PublicKey
	req.ForceMismatch = true
	updated, err := f.manager.Install(context.Background(), req)
	if err != nil {
		t.Fatalf("forced publisher key install: %v", err)
	}
	if updated.ActiveVersion != "2.0.0" || updated.PinnedPublisherKey != v2Pkg.PublicKey ||
		updated.PublisherFingerprint != plugin.PublisherFingerprint(v2Pkg.PublicKey) ||
		updated.PreviousPublisherKey != v1Pkg.PublicKey || updated.PreviousFingerprint != oldFingerprint ||
		updated.Trust != plugin.TrustThirdParty {
		t.Fatalf("forced key update = %+v", updated)
	}
	event, ok := auditHasOperation(f, v1Manifest.ID, "trust_override")
	if !ok || !strings.Contains(event.ArgumentsSummary, "publisher-key") {
		t.Fatalf("forced key update audit = %+v, present=%t", event, ok)
	}
}

func TestPluginUpdateMismatchConsentForceAndSchedulerBoundary(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.updatemismatch", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	installed, v1Pkg := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	oldFingerprint := installed.PublisherFingerprint
	_, otherPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	v2Manifest := processManifest(v1Manifest.ID, "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, otherPriv)
	const updateFile = "update-mismatch-2.0.0.mterm-plugin"
	copyFile(t, v2Pkg.Output, filepath.Join(f.updatesDir, updateFile))
	rawV2, _ := os.ReadFile(v2Pkg.Output)
	index := plugin.UpdateIndex{
		SchemaVersion: plugin.UpdateSchema, PluginID: v1Manifest.ID,
		Releases: []plugin.UpdateRelease{{Version: "2.0.0", Channel: "stable", PublishedAt: time.Now().UTC().Format(time.RFC3339), Artifacts: []plugin.UpdateArtifact{{
			Target: testTarget(), File: updateFile, Size: int64(len(rawV2)), SHA256: sha256Hex(rawV2), Signature: "embedded",
		}}}},
	}
	indexRaw, _ := json.Marshal(index)
	if err := os.WriteFile(filepath.Join(f.updatesDir, "index.json"), indexRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	status, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "2.0.0" || len(status.Mismatches) != 1 ||
		status.Mismatches[0].Kind != application.PluginInstallMismatchPublisherKey || !status.RequiresPermissionConfirmation {
		t.Fatalf("mismatch update check = %+v, %v", status, err)
	}
	persisted, _ := f.repo.PluginInstallation(v1Manifest.ID)
	if len(persisted.AvailableMismatches) != 1 {
		t.Fatalf("persisted available mismatches = %+v", persisted.AvailableMismatches)
	}
	_, err = f.manager.InstallUpdate(context.Background(), v1Manifest.ID, false)
	var consent *application.PluginUpdateConsentRequired
	if !errors.As(err, &consent) || len(consent.Mismatches) != 1 ||
		consent.Mismatches[0].Kind != application.PluginInstallMismatchPublisherKey {
		t.Fatalf("update mismatch consent error = %#v, %v", err, err)
	}
	current, _ := f.repo.PluginInstallation(v1Manifest.ID)
	if current.ActiveVersion != "1.0.0" || current.PinnedPublisherKey != v1Pkg.PublicKey {
		t.Fatalf("denied mismatch update changed installation: %+v", current)
	}

	// Scheduler-driven auto install must not force a mismatch update.
	if err := f.manager.SetGlobalUpdateSettings(context.Background(), application.PluginUpdateSettings{AutomaticChecks: true, AutomaticInstall: true}); err != nil {
		t.Fatal(err)
	}
	item, _ := f.repo.PluginInstallation(v1Manifest.ID)
	item.Enabled = true
	item.AutomaticChecks = true
	item.AutomaticInstall = true
	if err := f.repo.PutPluginInstallation(item); err != nil {
		t.Fatal(err)
	}
	f.manager.runScheduled(context.Background(), false)
	current, _ = f.repo.PluginInstallation(v1Manifest.ID)
	if current.ActiveVersion != "1.0.0" || current.PinnedPublisherKey != v1Pkg.PublicKey {
		t.Fatalf("scheduler auto-installed mismatch update: %+v", current)
	}

	updated, err := f.manager.InstallUpdate(context.Background(), v1Manifest.ID, false, true)
	if err != nil {
		t.Fatalf("forced mismatch update: %v", err)
	}
	if updated.ActiveVersion != "2.0.0" || updated.PinnedPublisherKey != v2Pkg.PublicKey ||
		updated.PreviousPublisherKey != v1Pkg.PublicKey || updated.PreviousFingerprint != oldFingerprint ||
		updated.Trust != plugin.TrustThirdParty {
		t.Fatalf("forced mismatch update result = %+v", updated)
	}
	event, ok := auditHasOperation(f, v1Manifest.ID, "trust_override")
	if !ok || !strings.Contains(event.ArgumentsSummary, "publisher-key") {
		t.Fatalf("forced mismatch update audit = %+v, present=%t", event, ok)
	}
	after, _ := f.repo.PluginInstallation(v1Manifest.ID)
	if len(after.AvailableMismatches) != 0 {
		t.Fatalf("mismatch persisted after successful forced update: %+v", after.AvailableMismatches)
	}
}

func TestPluginBundledOfficialForcedKeyMismatchClearsBundled(t *testing.T) {
	officialPub, officialPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	bundleDir := t.TempDir()
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.BundledDir = bundleDir
		cfg.officialPublisherKey = officialPub
	})
	manifest := processManifest("io.example.officialforce", "1.0.0")
	pkg := buildFakePlugin(t, f, manifest, nil, officialPriv)
	raw, _ := os.ReadFile(pkg.Output)
	if err := os.WriteFile(filepath.Join(bundleDir, "official.mterm-plugin"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	f2, err := NewManager(f.manager.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f2.Close() })
	installed, err := f2.InstallBundledWithConsent(context.Background(), manifest.ID, nil, true)
	if err != nil || !installed.Bundled || installed.Trust != plugin.TrustOfficial {
		t.Fatalf("official bundled install = %+v, %v", installed, err)
	}
	_, otherPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	v2 := buildFakePlugin(t, f, processManifest(manifest.ID, "2.0.0"), nil, otherPriv)
	if _, err := f2.Install(context.Background(), application.PluginInstallRequest{
		Path: v2.Output, PublisherKey: v2.PublicKey, Trust: plugin.TrustThirdParty,
		Source: "offline", ConfirmedPublisher: true, ConfirmedPermissions: true, ForceMismatch: true,
	}); err != nil {
		t.Fatalf("forced official key override: %v", err)
	}
	current, _ := f2.repo.PluginInstallation(manifest.ID)
	if current.Bundled || current.Trust != plugin.TrustThirdParty || current.PinnedPublisherKey != v2.PublicKey {
		t.Fatalf("forced official key override record = %+v", current)
	}
}

func TestPluginMarketSourceIDMismatchNotBypassable(t *testing.T) {
	var packageBody []byte
	var indexBody []byte
	var server = newMarketTestServer(t, &indexBody, &packageBody)
	defer server.Close()
	marketPub, marketPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	f := newPluginFixture(t, func(cfg *Config) { cfg.HTTPClient = tlsClient(server) })
	manifest := processManifest("com.example.sourceid", "1.0.0")
	pkg := buildFakePlugin(t, f, manifest, nil)
	packageBody, _ = os.ReadFile(pkg.Output)
	index := plugin.MarketIndex{
		SchemaVersion: plugin.MarketSchema, SourceID: "different-source", GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Entries: []plugin.MarketEntry{{
			ID: manifest.ID, Name: manifest.Name, Version: manifest.Version, Publisher: manifest.Publisher,
			PublisherKey: pkg.PublicKey, Targets: []string{testTarget()},
			Artifacts: []plugin.MarketArtifact{{
				Target: testTarget(), URL: server.URL + "/pkg.mterm-plugin", Size: int64(len(packageBody)), SHA256: sha256Hex(packageBody),
			}},
		}},
	}
	indexBody, err = SignMarketIndex(index, marketPriv)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.manager.AddSource(application.PluginSource{
		ID: "community", Name: "Community", URL: server.URL + "/market.json", PublicKey: marketPub, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	catalog, err := f.manager.Catalog(context.Background())
	if err != nil || len(catalog.Entries) != 0 || len(catalog.Errors) == 0 || !strings.Contains(strings.Join(catalog.Errors, " "), "来源 ID") {
		t.Fatalf("source ID mismatch catalog = %+v, %v", catalog, err)
	}
}
