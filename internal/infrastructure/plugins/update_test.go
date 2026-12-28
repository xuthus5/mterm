package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type faultOnceBody struct {
	data   []byte
	sent   int
	failAt int
}

func (b *faultOnceBody) Read(p []byte) (int, error) {
	if b.sent >= len(b.data) {
		return 0, io.EOF
	}
	if b.failAt > 0 && b.sent >= b.failAt {
		return 0, io.ErrUnexpectedEOF
	}
	limit := len(p)
	if b.failAt > 0 && b.failAt-b.sent < limit {
		limit = b.failAt - b.sent
	}
	if len(b.data)-b.sent < limit {
		limit = len(b.data) - b.sent
	}
	n := copy(p[:limit], b.data[b.sent:b.sent+limit])
	b.sent += n
	return n, nil
}

func (b *faultOnceBody) Close() error { return nil }

func TestPluginUpdateRetriesMidStreamNetworkFailure(t *testing.T) {
	indexBody := []byte(`{"schemaVersion":1,"pluginId":"com.example.midstream","releases":[]}`)
	packageBody := bytes.Repeat([]byte("package-bytes"), 128)
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		call := calls.Add(1)
		data := packageBody
		if req.URL.Path == "/index.json" {
			data = indexBody
		}
		body := io.NopCloser(bytes.NewReader(data))
		if call == 1 || call == 3 {
			body = &faultOnceBody{data: data, failAt: 64}
		}
		return &http.Response{
			Status: "200 OK", StatusCode: http.StatusOK, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
			Header: make(http.Header), Body: body, ContentLength: int64(len(data)), Request: req,
		}, nil
	})}
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.HTTPClient = client
		cfg.UpdateRetryBase = time.Millisecond
	})
	gotIndex, err := f.manager.cachedHTTP(context.Background(), "midstream-cache", "https://updates.example.test/index.json", false, nil, 1<<20)
	if err != nil || !bytes.Equal(gotIndex, indexBody) {
		t.Fatalf("mid-stream index retry = %q, %v", gotIndex, err)
	}
	dst := filepath.Join(t.TempDir(), "package.mterm-plugin")
	if err := f.manager.downloadFile(context.Background(), "https://updates.example.test/package.mterm-plugin", dst, int64(len(packageBody)), nil); err != nil {
		t.Fatalf("mid-stream download retry: %v", err)
	}
	gotPackage, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(gotPackage, packageBody) {
		t.Fatalf("downloaded package = %d bytes, %v", len(gotPackage), err)
	}
	if calls.Load() != 4 {
		t.Fatalf("network attempts = %d, want 4", calls.Load())
	}
}

func tlsClient(server *httptest.Server) *http.Client { return server.Client() }

func newUpdateFixture(t *testing.T, configure ...func(*Config)) *pluginFixture {
	t.Helper()
	return newPluginFixture(t, configure...)
}

func TestPluginHTTPSJSONProvider(t *testing.T) {
	var bodyMu sync.RWMutex
	var indexBody []byte
	var packageBody []byte
	var indexHits atomic.Int32
	var packageHits atomic.Int32
	var fail429 atomic.Int32
	var redirect atomic.Bool
	var seenConditional atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			indexHits.Add(1)
			if redirect.Load() {
				http.Redirect(w, r, "http://example.com/index.json", http.StatusFound)
				return
			}
			if fail429.Add(-1) >= 0 {
				w.Header().Set("Retry-After", "0")
				http.Error(w, "slow down", http.StatusTooManyRequests)
				return
			}
			bodyMu.RLock()
			etag := `"` + sha256Hex(indexBody)[:16] + `"`
			bodyMu.RUnlock()
			if r.Header.Get("If-None-Match") == etag {
				seenConditional.Store(true)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			bodyMu.RLock()
			data := append([]byte(nil), indexBody...)
			bodyMu.RUnlock()
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
		case "/pkg.mterm-plugin":
			packageHits.Add(1)
			bodyMu.RLock()
			data := append([]byte(nil), packageBody...)
			bodyMu.RUnlock()
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	f := newUpdateFixture(t, func(cfg *Config) {
		cfg.HTTPClient = tlsClient(server)
		cfg.UpdateRetryBase = time.Millisecond
	})
	manifest := processManifest("com.example.httpsjson", "1.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "https-json", URL: server.URL + "/index.json", Channel: "stable"}
	})
	_, v1 := installFakePlugin(t, f, manifest, fakeBehavior{})
	v2Manifest := processManifest("com.example.httpsjson", "2.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "https-json", URL: server.URL + "/index.json", Channel: "stable"}
	})
	v2 := buildFakePlugin(t, f, v2Manifest, nil, v1.PrivateKey)
	bodyMu.Lock()
	packageBody, _ = os.ReadFile(v2.Output)
	indexBody, _ = json.Marshal(plugin.UpdateIndex{
		SchemaVersion: plugin.UpdateSchema, PluginID: manifest.ID,
		Releases: []plugin.UpdateRelease{{Version: "2.0.0", Channel: "stable", Notes: "secure update", Artifacts: []plugin.UpdateArtifact{{
			Target: testTarget(), URL: server.URL + "/pkg.mterm-plugin", Size: int64(len(packageBody)), SHA256: sha256Hex(packageBody), Signature: "embedded",
		}}}},
	})
	bodyMu.Unlock()
	fail429.Store(2)
	status, err := f.manager.CheckUpdate(context.Background(), manifest.ID)
	if err != nil || status.Available != "2.0.0" || status.Candidate == nil {
		t.Fatalf("https-json check = %+v, %v", status, err)
	}
	status, err = f.manager.CheckUpdate(context.Background(), manifest.ID)
	if err != nil || !seenConditional.Load() {
		t.Fatalf("conditional check = %+v, %v conditional=%t", status, err, seenConditional.Load())
	}
	// A manifest digest mismatch is rejected while preserving the old version.
	bodyMu.Lock()
	var decoded plugin.UpdateIndex
	_ = json.Unmarshal(indexBody, &decoded)
	decoded.Releases[0].Artifacts[0].SHA256 = strings.Repeat("0", 64)
	indexBody, _ = json.Marshal(decoded)
	bodyMu.Unlock()
	status, err = f.manager.CheckUpdate(context.Background(), manifest.ID)
	if err == nil || status.Error == "" {
		t.Fatalf("bad digest update was not rejected: %+v, %v", status, err)
	}
	// Wrong platform artifact produces no candidate and never downloads a package.
	downloadsBefore := packageHits.Load()
	bodyMu.Lock()
	_ = json.Unmarshal(indexBody, &decoded)
	decoded.Releases[0].Artifacts[0].SHA256 = sha256Hex(packageBody)
	decoded.Releases[0].Artifacts[0].Target = "windows-amd64"
	if testTarget() == "windows-amd64" {
		decoded.Releases[0].Artifacts[0].Target = "linux-amd64"
	}
	indexBody, _ = json.Marshal(decoded)
	bodyMu.Unlock()
	status, err = f.manager.CheckUpdate(context.Background(), manifest.ID)
	if err != nil || status.Available != "" {
		t.Fatalf("wrong-platform update accepted: %+v, %v", status, err)
	}
	if packageHits.Load() != downloadsBefore {
		t.Fatal("wrong-platform package was downloaded")
	}
	// Redirect to plain HTTP is refused.
	redirect.Store(true)
	if _, err := f.manager.CheckUpdate(context.Background(), manifest.ID); err == nil {
		t.Fatal("HTTPS to HTTP redirect was accepted")
	}
	redirect.Store(false)
	// Oversized index is refused.
	bodyMu.Lock()
	indexBody = []byte(strings.Repeat("x", maxMarketIndexBytes+1))
	bodyMu.Unlock()
	if _, err := f.manager.CheckUpdate(context.Background(), manifest.ID); err == nil {
		t.Fatal("oversized update index accepted")
	}
}

func TestPluginGitHubReleaseProvider(t *testing.T) {
	var assetBody []byte
	var authSeen atomic.Bool
	var assetHits atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/releases":
			if r.Header.Get("Authorization") == "Bearer github-secret" {
				authSeen.Store(true)
			}
			base := server.URL + "/asset"
			digest := sha256Hex(assetBody)
			releases := []plugin.GitHubRelease{
				{
					TagName: "v3.0.0-beta.1", Prerelease: true, PublishedAt: time.Now().UTC().Format(time.RFC3339),
					Assets: []plugin.GitHubAsset{{Name: "demo-" + testTarget() + ".mterm-plugin", DownloadURL: base, Size: int64(len(assetBody)), Digest: "sha256:" + digest}},
				},
				{
					TagName: "v2.0.0", PublishedAt: time.Now().UTC().Format(time.RFC3339),
					Assets: []plugin.GitHubAsset{{Name: "demo-" + testTarget() + ".mterm-plugin", DownloadURL: base, Size: int64(len(assetBody)), Digest: "sha256:" + digest}},
				},
				{
					TagName: "v4.0.0", PublishedAt: time.Now().UTC().Format(time.RFC3339),
					Assets: []plugin.GitHubAsset{{Name: "demo-other-platform.mterm-plugin", DownloadURL: server.URL + "/other", Size: int64(len(assetBody)), Digest: "sha256:" + digest}},
				},
			}
			_ = json.NewEncoder(w).Encode(releases)
		case "/asset":
			assetHits.Add(1)
			_, _ = w.Write(assetBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GITHUB_TOKEN", "github-secret")
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.HTTPClient = tlsClient(server)
		cfg.GitHubAPIBase = server.URL
		cfg.UpdateRetryBase = time.Millisecond
	})
	makeManifest := func(channel string) plugin.Manifest {
		return processManifest("com.example.github", "1.0.0", func(m *plugin.Manifest) {
			m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "github-release", GitHub: "owner/repo", TagPrefix: "v", AssetPattern: "*{target}*.mterm-plugin", Channel: channel}
		})
	}
	v1Manifest := makeManifest("stable")
	_, v1 := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	v2Manifest := processManifest("com.example.github", "2.0.0", func(m *plugin.Manifest) {
		m.Update = v1Manifest.Update
	})
	v2 := buildFakePlugin(t, f, v2Manifest, nil, v1.PrivateKey)
	assetBody, _ = os.ReadFile(v2.Output)
	status, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "2.0.0" || !authSeen.Load() {
		t.Fatalf("github check = %+v, %v auth=%t", status, err, authSeen.Load())
	}
	if assetHits.Load() != 1 {
		t.Fatal("other-platform asset was downloaded or current asset downloaded more than once")
	}
	// Cached GitHub responses and diagnostics must never store the token.
	_ = filepath.WalkDir(filepath.Join(f.root, "plugins", "cache"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		raw, _ := os.ReadFile(path)
		if strings.Contains(string(raw), "github-secret") {
			t.Fatalf("github token cached in %s", path)
		}
		return nil
	})
	// Beta channel accepts a higher prerelease.
	betaManifest := makeManifest("beta")
	f2 := newPluginFixture(t, func(cfg *Config) {
		cfg.HTTPClient = tlsClient(server)
		cfg.GitHubAPIBase = server.URL
		cfg.UpdateRetryBase = time.Millisecond
	})
	_, betaV1 := installFakePlugin(t, f2, betaManifest, fakeBehavior{})
	betaV3 := buildFakePlugin(t, f2, processManifest("com.example.github", "3.0.0-beta.1", func(m *plugin.Manifest) { m.Update = betaManifest.Update }), nil, betaV1.PrivateKey)
	v3Body, _ := os.ReadFile(betaV3.Output)
	assetBody = v3Body
	status, err = f2.manager.CheckUpdate(context.Background(), betaManifest.ID)
	if err != nil || status.Available != "3.0.0-beta.1" {
		t.Fatalf("beta check = %+v, %v", status, err)
	}
}

func TestPluginGitHubChecksumAndSignatureAssets(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.githubassets", "1.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "github-release", GitHub: "owner/repo", TagPrefix: "v", Channel: "stable"}
	})
	_, v1 := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	v20 := processManifest("com.example.githubassets", "2.0.0", func(m *plugin.Manifest) { m.Update = v1Manifest.Update })
	v21 := processManifest("com.example.githubassets", "2.1.0", func(m *plugin.Manifest) { m.Update = v1Manifest.Update })
	v20Pkg := buildFakePlugin(t, f, v20, nil, v1.PrivateKey)
	v21Pkg := buildFakePlugin(t, f, v21, nil, v1.PrivateKey)
	v20Body, _ := os.ReadFile(v20Pkg.Output)
	v21Body, _ := os.ReadFile(v21Pkg.Output)
	assetName := func(version string) string { return "demo-" + version + "-" + testTarget() + ".mterm-plugin" }
	var sumsHits, shaHits, sigHits atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/releases":
			sums := sha256Hex(v21Body) + "  " + assetName("2.1.0") + "\n"
			sha := sha256Hex(v20Body) + "  " + assetName("2.0.0") + "\n"
			releases := []plugin.GitHubRelease{
				{TagName: "v2.1.0", PublishedAt: time.Now().UTC().Format(time.RFC3339), Assets: []plugin.GitHubAsset{
					{Name: assetName("2.1.0"), DownloadURL: server.URL + "/asset/2.1.0", Size: int64(len(v21Body))},
					{Name: "SHA256SUMS", DownloadURL: server.URL + "/SHA256SUMS", Size: int64(len(sums))},
					{Name: assetName("2.1.0") + ".sig", DownloadURL: server.URL + "/sig/2.1.0"},
				}},
				{TagName: "v2.0.0", PublishedAt: time.Now().UTC().Format(time.RFC3339), Assets: []plugin.GitHubAsset{
					{Name: assetName("2.0.0"), DownloadURL: server.URL + "/asset/2.0.0", Size: int64(len(v20Body))},
					{Name: assetName("2.0.0") + ".sha256", DownloadURL: server.URL + "/sha/2.0.0", Size: int64(len(sha))},
					{Name: assetName("2.0.0") + ".sig", DownloadURL: server.URL + "/sig/2.0.0"},
				}},
			}
			_ = json.NewEncoder(w).Encode(releases)
		case "/SHA256SUMS":
			sumsHits.Add(1)
			_, _ = io.WriteString(w, sha256Hex(v21Body)+"  "+assetName("2.1.0")+"\n")
		case "/sha/2.0.0":
			shaHits.Add(1)
			_, _ = io.WriteString(w, sha256Hex(v20Body)+"  "+assetName("2.0.0")+"\n")
		case "/sig/2.1.0":
			sigHits.Add(1)
			_, _ = io.WriteString(w, "signature-2.1.0")
		case "/sig/2.0.0":
			_, _ = io.WriteString(w, "signature-2.0.0")
		case "/asset/2.1.0":
			_, _ = w.Write(v21Body)
		case "/asset/2.0.0":
			_, _ = w.Write(v20Body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	f2 := newPluginFixture(t, func(cfg *Config) {
		cfg.HTTPClient = tlsClient(server)
		cfg.GitHubAPIBase = server.URL
		cfg.UpdateRetryBase = time.Millisecond
	})
	_, _ = installFakePlugin(t, f2, v1Manifest, fakeBehavior{}, v1.PrivateKey)
	status, err := f2.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "2.1.0" || status.Candidate == nil {
		t.Fatalf("github asset fallback = %+v, %v", status, err)
	}
	if sumsHits.Load() != 1 || shaHits.Load() != 1 || sigHits.Load() != 1 || status.Candidate.Signature != "signature-2.1.0" {
		t.Fatalf("github asset fetch counts sums=%d sha=%d sig=%d candidate=%+v", sumsHits.Load(), shaHits.Load(), sigHits.Load(), status.Candidate)
	}
}

func TestPluginCallbackUpdateProvider(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.callback", "1.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"}
	})
	_, v1Pkg := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	v2Manifest := processManifest("com.example.callback", "2.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"}
	})
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, v1Pkg.PrivateKey)
	pkgBytes, _ := os.ReadFile(v2Pkg.Output)
	behavior := fakeBehavior{
		UpdatePackageFile: v2Pkg.Output, UpdateVersion: "2.0.0", UpdateChannel: "stable",
		UpdateTarget: testTarget(), UpdateSize: int64(len(pkgBytes)), UpdateSHA256: sha256Hex(pkgBytes), UpdateChunkSize: 48 << 10,
	}
	writeBehavior(t, f, v1Manifest.ID, behavior)
	status, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "2.0.0" {
		t.Fatalf("callback check = %+v, %v", status, err)
	}
	if f.manager.isProcessAlive(v1Manifest.ID) {
		t.Fatal("temporary callback check process was not cleaned up")
	}
	installed, err := f.manager.InstallUpdate(context.Background(), v1Manifest.ID, false)
	if err != nil || installed.ActiveVersion != "2.0.0" {
		t.Fatalf("callback install = %+v, %v", installed, err)
	}
	// Bad digest returned by callback is rejected before installation.
	f2 := newPluginFixture(t)
	badV1 := processManifest("com.example.callbackbad", "1.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"}
	})
	_, badV1Pkg := installFakePlugin(t, f2, badV1, fakeBehavior{})
	badV2 := buildFakePlugin(t, f2, processManifest("com.example.callbackbad", "2.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"}
	}), nil, badV1Pkg.PrivateKey)
	badBehavior := fakeBehavior{
		UpdatePackageFile: badV2.Output, UpdateVersion: "2.0.0", UpdateTarget: testTarget(),
		UpdateSize: int64(len(pkgBytes)), UpdateBadSHA256: true, SlowOpenMs: 0,
	}
	writeBehavior(t, f2, badV1.ID, badBehavior)
	if _, err := f2.manager.CheckUpdate(context.Background(), badV1.ID); err == nil {
		t.Fatal("callback update with bad SHA-256 accepted")
	}
	current, _ := f2.repo.PluginInstallation(badV1.ID)
	if current.ActiveVersion != "1.0.0" {
		t.Fatalf("active version changed after bad callback update: %+v", current)
	}
	// Context cancellation stops callback download and leaves no live process.
	badBehavior.UpdateBadSHA256 = false
	badBehavior.UpdateDelayMs = 500
	cancelDir := t.TempDir()
	badBehavior.UpdateFetchRecord = filepath.Join(cancelDir, "fetch-operation")
	badBehavior.UpdateCancelRecord = filepath.Join(cancelDir, "cancel-operation")
	writeBehavior(t, f2, badV1.ID, badBehavior)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	_, err = f2.manager.CheckUpdate(ctx, badV1.ID)
	cancel()
	if err == nil {
		t.Fatal("slow callback update ignored cancellation")
	}
	waitFor(t, time.Second, func() bool {
		_, fetchErr := os.Stat(badBehavior.UpdateFetchRecord)
		_, cancelErr := os.Stat(badBehavior.UpdateCancelRecord)
		return fetchErr == nil && cancelErr == nil
	}, "callback download did not receive matching update cancel operation")
	fetchOperation, fetchErr := os.ReadFile(badBehavior.UpdateFetchRecord)
	cancelOperation, cancelErr := os.ReadFile(badBehavior.UpdateCancelRecord)
	if fetchErr != nil || cancelErr != nil || len(fetchOperation) == 0 || string(fetchOperation) != string(cancelOperation) {
		t.Fatalf("callback update operation ids fetch=%q cancel=%q errors=%v/%v", fetchOperation, cancelOperation, fetchErr, cancelErr)
	}
	waitFor(t, time.Second, func() bool { return !f2.manager.isProcessAlive(badV1.ID) }, "cancelled callback process leaked")
}

func TestPluginLocalUpdateProvider(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.local", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	_, v1 := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	v2Manifest := processManifest("com.example.local", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v2 := buildFakePlugin(t, f, v2Manifest, nil, v1.PrivateKey)
	raw, _ := os.ReadFile(v2.Output)
	index := plugin.UpdateIndex{SchemaVersion: plugin.UpdateSchema, PluginID: v1Manifest.ID, Releases: []plugin.UpdateRelease{{
		Version: "2.0.0", Channel: "stable", Artifacts: []plugin.UpdateArtifact{{Target: testTarget(), File: "v2.mterm-plugin", Size: int64(len(raw)), SHA256: sha256Hex(raw)}},
	}}}
	indexRaw, _ := json.Marshal(index)
	if err := os.WriteFile(filepath.Join(f.updatesDir, "index.json"), indexRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.updatesDir, "v2.mterm-plugin"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "2.0.0" {
		t.Fatalf("local update check = %+v, %v", status, err)
	}
	// Traversal and checksum mismatches in a local index are rejected.
	index.Releases[0].Artifacts[0].File = "../outside.mterm-plugin"
	badIndex, _ := json.Marshal(index)
	_ = os.WriteFile(filepath.Join(f.updatesDir, "index.json"), badIndex, 0o600)
	if _, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID); err == nil {
		t.Fatal("local update path traversal accepted")
	}
	index.Releases[0].Artifacts[0].File = "v2.mterm-plugin"
	index.Releases[0].Artifacts[0].SHA256 = strings.Repeat("0", 64)
	badIndex, _ = json.Marshal(index)
	_ = os.WriteFile(filepath.Join(f.updatesDir, "index.json"), badIndex, 0o600)
	if _, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID); err == nil {
		t.Fatal("local update checksum mismatch accepted")
	}
}

func TestPluginUpdateKeyRotation(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.rotation", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	_, v1 := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	newPub, newPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	v2Manifest := processManifest("com.example.rotation", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v2 := buildFakePlugin(t, f, v2Manifest, nil, newPriv, v1.PrivateKey)
	copyFile(t, v2.Output, filepath.Join(f.updatesDir, "rotated-2.0.0.mterm-plugin"))
	status, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "2.0.0" {
		t.Fatalf("rotation update check = %+v, %v", status, err)
	}
	installed, err := f.manager.InstallUpdate(context.Background(), v1Manifest.ID, false)
	if err != nil || installed.PinnedPublisherKey != newPub {
		t.Fatalf("rotated install = %+v, %v", installed, err)
	}
	// A package signed only by a third key cannot silently replace the new pin.
	_, thirdPriv, _ := GenerateKeyPair()
	v3Manifest := processManifest("com.example.rotation", "3.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v3 := buildFakePlugin(t, f, v3Manifest, nil, thirdPriv)
	copyFile(t, v3.Output, filepath.Join(f.updatesDir, "untrusted-3.0.0.mterm-plugin"))
	status, err = f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Available != "" {
		t.Fatalf("new-key-only update accepted: %+v, %v", status, err)
	}
	current, _ := f.repo.PluginInstallation(v1Manifest.ID)
	if current.ActiveVersion != "2.0.0" || current.PinnedPublisherKey != newPub {
		t.Fatalf("pin/version changed by rejected rotation: %+v", current)
	}
}

func TestPluginUpdatePreferencesPersistence(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.prefs", "1.0.0")
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	if installed.AutomaticInstall {
		t.Fatal("third-party plugin defaulted to automatic install")
	}
	if err := f.manager.SetAutomaticChecks(context.Background(), installed.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.SetAutomaticInstall(context.Background(), installed.ID, true); err != nil {
		t.Fatal(err)
	}
	updated, _ := f.repo.PluginInstallation(installed.ID)
	if !updated.AutomaticChecks || !updated.AutomaticInstall {
		t.Fatalf("plugin automation prefs = %+v", updated)
	}
	if err := f.manager.SetGlobalUpdateSettings(context.Background(), application.PluginUpdateSettings{AutomaticChecks: true, AutomaticInstall: true}); err != nil {
		t.Fatal(err)
	}
	cfg2 := f.manager.config
	cfg2.DisableScheduler = true
	manager2, err := NewManager(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	reloaded, _ := f.repo.PluginInstallation(installed.ID)
	if !reloaded.AutomaticChecks || !reloaded.AutomaticInstall {
		t.Fatalf("persisted plugin prefs = %+v", reloaded)
	}
	if got := manager2.GlobalUpdateSettings(); !got.AutomaticChecks || !got.AutomaticInstall {
		t.Fatalf("persisted global prefs = %+v", got)
	}
}

func TestPluginUpdateCandidateMetadataPersists(t *testing.T) {
	f := newPluginFixture(t)
	v1 := processManifest("com.example.candidatepersist", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	installed, v1Pkg := installFakePlugin(t, f, v1, fakeBehavior{})
	v2 := processManifest("com.example.candidatepersist", "2.0.0", func(m *plugin.Manifest) {
		m.Update.URL = f.updatesDir
		m.Description = "v2 release notes"
		m.Permissions = []string{plugin.PermissionHostsRead}
	})
	v2Pkg := buildFakePlugin(t, f, v2, nil, v1Pkg.PrivateKey)
	copyFile(t, v2Pkg.Output, filepath.Join(f.updatesDir, "candidatepersist-2.0.0.mterm-plugin"))
	status, err := f.manager.CheckUpdate(context.Background(), installed.ID)
	if err != nil || status.Available != "2.0.0" || status.Candidate == nil {
		t.Fatalf("check update = %+v, %v", status, err)
	}
	cfg := f.manager.config
	cfg.DisableScheduler = true
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	var persisted application.PluginUpdateStatus
	for _, item := range manager2.UpdateStatuses() {
		if item.PluginID == installed.ID {
			persisted = item
			break
		}
	}
	if persisted.Available != "2.0.0" || persisted.Candidate == nil {
		t.Fatalf("persisted update status = %+v", persisted)
	}
	if persisted.Candidate.Notes != "v2 release notes" || persisted.Candidate.Size <= 0 ||
		persisted.Candidate.URL != "" || persisted.Candidate.File != "" || persisted.Candidate.Token != "" {
		t.Fatalf("persisted update candidate = %+v", persisted.Candidate)
	}
	if len(persisted.AddedPermissions) != 1 || persisted.AddedPermissions[0] != plugin.PermissionHostsRead || !persisted.RequiresPermissionConfirmation {
		t.Fatalf("persisted update permission diff = %+v", persisted)
	}
}

func TestPluginUpdateErrorPersists(t *testing.T) {
	f := newPluginFixture(t)
	missingDir := filepath.Join(f.root, "missing-update-error-source")
	manifest := processManifest("com.example.updateerrorpersist", "1.0.0", func(m *plugin.Manifest) {
		m.Update.URL = missingDir
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	if _, err := f.manager.CheckUpdate(context.Background(), installed.ID); err == nil {
		t.Fatal("missing local update source did not fail")
	}
	cfg := f.manager.config
	cfg.DisableScheduler = true
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	findStatus := func(statuses []application.PluginUpdateStatus) application.PluginUpdateStatus {
		t.Helper()
		for _, status := range statuses {
			if status.PluginID == installed.ID {
				return status
			}
		}
		t.Fatalf("update status for %s not found in %+v", installed.ID, statuses)
		return application.PluginUpdateStatus{}
	}
	persisted := findStatus(manager2.UpdateStatuses())
	if persisted.Error == "" || persisted.LastCheckedAt.IsZero() {
		t.Fatalf("persisted failed update status = %+v", persisted)
	}
	if err := os.MkdirAll(missingDir, 0o700); err != nil {
		t.Fatal(err)
	}
	status, err := manager2.CheckUpdate(context.Background(), installed.ID)
	if err != nil || status.Error != "" {
		t.Fatalf("recovered update check = %+v, %v", status, err)
	}
	current, err := f.repo.PluginInstallation(installed.ID)
	if err != nil || current.AvailableError != "" {
		t.Fatalf("recovered installation error = %q, %v", current.AvailableError, err)
	}
	if err := os.RemoveAll(missingDir); err != nil {
		t.Fatal(err)
	}
	if _, err := manager2.CheckUpdate(context.Background(), installed.ID); err == nil {
		t.Fatal("removed local update source did not fail")
	}
	if err := manager2.SkipUpdate(context.Background(), installed.ID, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	skipped, err := f.repo.PluginInstallation(installed.ID)
	if err != nil || skipped.AvailableError != "" || skipped.SkippedVersion != "2.0.0" {
		t.Fatalf("skipped installation = %+v, %v", skipped, err)
	}
	if got := findStatus(manager2.UpdateStatuses()); got.Error != "" || !got.Skipped {
		t.Fatalf("skipped update status = %+v", got)
	}
}

func TestPluginSkipUpdatePersistsAndClearsPreparedCandidate(t *testing.T) {
	f := newPluginFixture(t)
	v1 := processManifest("com.example.skipupdate", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	installed, v1Pkg := installFakePlugin(t, f, v1, fakeBehavior{})
	v2 := processManifest("com.example.skipupdate", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v2Pkg := buildFakePlugin(t, f, v2, nil, v1Pkg.PrivateKey)
	copyFile(t, v2Pkg.Output, filepath.Join(f.updatesDir, "skipupdate-2.0.0.mterm-plugin"))
	if status, err := f.manager.CheckUpdate(context.Background(), installed.ID); err != nil || status.Available != "2.0.0" {
		t.Fatalf("precheck = %+v, %v", status, err)
	}
	if err := f.manager.SkipUpdate(context.Background(), installed.ID, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	current, err := f.repo.PluginInstallation(installed.ID)
	if err != nil || current.SkippedVersion != "2.0.0" || current.AvailableVersion != "" {
		t.Fatalf("skipped installation = %+v, %v", current, err)
	}
	f.manager.mu.RLock()
	_, stillPrepared := f.manager.prepared[installed.ID]
	status, hasStatus := f.manager.updates[installed.ID]
	f.manager.mu.RUnlock()
	if stillPrepared || !hasStatus || !status.Skipped || status.Available != "" {
		t.Fatalf("skip state prepared=%t status=%+v", stillPrepared, status)
	}
	if err := f.manager.SkipUpdate(context.Background(), installed.ID, "not-semver"); err == nil {
		t.Fatal("invalid skipped version accepted")
	}
	after, err := f.manager.CheckUpdate(context.Background(), installed.ID)
	if err != nil || after.Available != "" {
		t.Fatalf("skipped update reappeared: %+v, %v", after, err)
	}
}

func TestPluginUpdateSchedulerJitterBackoff(t *testing.T) {
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.UpdateCheckInterval = 20 * time.Millisecond
		cfg.UpdateRetryBase = 10 * time.Millisecond
	})
	manifests := []plugin.Manifest{
		processManifest("com.example.sched1", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = filepath.Join(f.root, "missing1") }),
		processManifest("com.example.sched2", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = filepath.Join(f.root, "missing2") }),
	}
	for _, manifest := range manifests {
		installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
		if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
			t.Fatal(err)
		}
		if err := f.manager.SetAutomaticChecks(context.Background(), installed.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	f.manager.runScheduledChecks(context.Background())
	f.manager.mu.RLock()
	failures1 := f.manager.updateFailures["com.example.sched1"]
	next1 := f.manager.nextUpdateAt["com.example.sched1"]
	f.manager.mu.RUnlock()
	if failures1 != 1 || next1.IsZero() {
		t.Fatalf("first scheduler failure state = %d %v", failures1, next1)
	}
	// Immediately running again must respect backoff and not hammer the source.
	f.manager.runScheduledChecks(context.Background())
	f.manager.mu.RLock()
	failures2 := f.manager.updateFailures["com.example.sched1"]
	f.manager.mu.RUnlock()
	if failures2 != 1 {
		t.Fatalf("backoff did not suppress immediate retry: failures=%d", failures2)
	}
	f.advance(11 * time.Millisecond)
	f.manager.runScheduledChecks(context.Background())
	f.manager.mu.RLock()
	failures3 := f.manager.updateFailures["com.example.sched1"]
	next3 := f.manager.nextUpdateAt["com.example.sched1"]
	f.manager.mu.RUnlock()
	if failures3 != 2 || next3.Sub(f.now) < 20*time.Millisecond {
		t.Fatalf("exponential backoff state = failures=%d next=%v now=%v", failures3, next3, f.now)
	}
}

func TestPluginUpdateFailureMatrix(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.failure", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	_, v1Pkg := installFakePlugin(t, f, manifest, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), manifest.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Open(context.Background(), manifest.ID, "main", application.PluginSession{Key: "s1"}); err != nil {
		t.Fatal(err)
	}
	v2Manifest := processManifest("com.example.failure", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, v1Pkg.PrivateKey)
	copyFile(t, v2Pkg.Output, filepath.Join(f.updatesDir, "failure-2.0.0.mterm-plugin"))
	status, err := f.manager.CheckUpdate(context.Background(), manifest.ID)
	if err != nil || status.Available != "2.0.0" {
		t.Fatalf("precheck = %+v, %v", status, err)
	}
	// Disk failure during activation leaves the running old version untouched.
	f.mu.Lock()
	f.freeDisk = 1
	f.mu.Unlock()
	if _, err := f.manager.InstallUpdate(context.Background(), manifest.ID, false); err == nil {
		t.Fatal("update succeeded without disk space")
	}
	current, _ := f.repo.PluginInstallation(manifest.ID)
	if current.ActiveVersion != "1.0.0" || !f.manager.isProcessAlive(manifest.ID) {
		t.Fatalf("old version disturbed by disk failure: %+v", current)
	}
	f.mu.Lock()
	f.freeDisk = 1 << 30
	f.mu.Unlock()
	// Cancellation while preparing a repeat check never changes the active version.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.manager.CheckUpdate(ctx, manifest.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled check error = %v", err)
	}
}

func TestPluginMarketSignedIndexValidation(t *testing.T) {
	var packageBody []byte
	var indexBody []byte
	var hits atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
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
	marketPub, marketPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	f := newPluginFixture(t, func(cfg *Config) { cfg.HTTPClient = tlsClient(server) })
	manifest := processManifest("com.example.market", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
		m.Category = "ops"
	})
	pkg := buildFakePlugin(t, f, manifest, nil)
	packageBody, _ = os.ReadFile(pkg.Output)
	index := plugin.MarketIndex{
		SchemaVersion: plugin.MarketSchema, SourceID: "community", GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Entries: []plugin.MarketEntry{{
			ID: manifest.ID, Name: manifest.Name, Version: manifest.Version, Summary: "market plugin",
			Publisher: manifest.Publisher, PublisherKey: pkg.PublicKey, Category: "ops", Targets: []string{testTarget()},
			Permissions: manifest.Permissions, Verified: true,
			Artifacts: []plugin.MarketArtifact{{Target: testTarget(), URL: server.URL + "/pkg.mterm-plugin", Size: int64(len(packageBody)), SHA256: sha256Hex(packageBody)}},
		}},
	}
	indexBody, err = SignMarketIndex(index, marketPriv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyMarketIndex(indexBody, ""); err == nil {
		t.Fatal("market index without a pinned source key was accepted")
	}
	source := application.PluginSource{ID: "community", Name: "Community", URL: server.URL + "/market.json", PublicKey: marketPub, Enabled: true}
	if err := f.manager.AddSource(application.PluginSource{ID: "bad", Name: "Bad", URL: "http://example.com/index.json", PublicKey: marketPub}); err == nil {
		t.Fatal("HTTP market source accepted")
	}
	if err := f.manager.AddSource(source); err != nil {
		t.Fatal(err)
	}
	catalog, err := f.manager.Catalog(context.Background())
	if err != nil || len(catalog.Entries) != 1 || catalog.Entries[0].Trust != plugin.TrustThirdPartyVerified || catalog.Entries[0].DownloadURL == "" {
		t.Fatalf("catalog = %+v, %v", catalog, err)
	}
	if _, err := f.manager.InstallCatalog(context.Background(), catalog.Entries[0], manifest.Permissions, false); err == nil {
		t.Fatal("market install without trust/permission consent succeeded")
	}
	installed, err := f.manager.InstallCatalog(context.Background(), catalog.Entries[0], manifest.Permissions, true)
	if err != nil || installed.Source != "community" || installed.Trust != plugin.TrustThirdPartyVerified {
		t.Fatalf("catalog install = %+v, %v", installed, err)
	}
	// Tampered index signature is never displayed as installable.
	rawIndex, _ := SignMarketIndex(index, marketPriv)
	var envelope map[string]any
	_ = json.Unmarshal(rawIndex, &envelope)
	signature, _ := envelope["signature"].(string)
	if strings.HasPrefix(signature, "A") {
		signature = "B" + signature[1:]
	} else {
		signature = "A" + signature[1:]
	}
	envelope["signature"] = signature
	rawIndex, _ = json.Marshal(envelope)
	indexBody = rawIndex
	catalog, _ = f.manager.Catalog(context.Background())
	if len(catalog.Entries) != 0 || len(catalog.Errors) == 0 {
		t.Fatalf("tampered market index was accepted: %+v", catalog)
	}
	// Source management persists and rejects reserved IDs.
	cfg2 := f.manager.config
	cfg2.DisableScheduler = true
	manager2, err := NewManager(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	found := false
	for _, persisted := range manager2.allSources() {
		if persisted.ID == "community" && persisted.PublicKey == marketPub {
			found = true
		}
	}
	if !found {
		t.Fatal("market source was not persisted")
	}
	if err := manager2.RemoveSource("community"); err != nil {
		t.Fatal(err)
	}
	if err := manager2.AddSource(application.PluginSource{ID: "official", Name: "bad", URL: server.URL + "/market.json", PublicKey: marketPub}); err == nil {
		t.Fatal("reserved official source ID accepted")
	}
	for _, mutate := range []func(*plugin.MarketEntry){
		func(entry *plugin.MarketEntry) { entry.Icon = "javascript:alert(1)" },
		func(entry *plugin.MarketEntry) { entry.Icon = "https://user:pass@example.com/icon.png" },
		func(entry *plugin.MarketEntry) { entry.Notes = strings.Repeat("n", 32<<10+1) },
		func(entry *plugin.MarketEntry) { entry.Notes = "bad\x00notes" },
	} {
		bad := index
		bad.Entries = append([]plugin.MarketEntry(nil), index.Entries...)
		mutate(&bad.Entries[0])
		if _, err := SignMarketIndex(bad, marketPriv); err == nil {
			t.Fatalf("invalid market metadata accepted: %+v", bad.Entries[0])
		}
	}
}

func TestPluginMarketTargetSelection(t *testing.T) {
	pub, _, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	otherTarget := "windows-amd64"
	if testTarget() == otherTarget {
		otherTarget = "linux-amd64"
	}
	index := plugin.MarketIndex{SchemaVersion: plugin.MarketSchema, SourceID: "community", Entries: []plugin.MarketEntry{{
		ID: "com.example.other", Name: "Other", Version: "1.0.0", PublisherKey: pub,
		Targets: []string{otherTarget}, Artifacts: []plugin.MarketArtifact{{Target: otherTarget, URL: "https://example.com/pkg", Size: 10, SHA256: strings.Repeat("a", 64)}},
	}}}
	if err := validateMarketIndex(index); err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("https://example.com/market.json")
	source := application.PluginSource{ID: "community", Name: "Community", URL: base.String(), PublicKey: pub, Enabled: true}
	entry, ok := marketCatalogEntry(index.Entries[0], source, base, testTarget(), pub)
	if !ok || entry.Unavailable == "" || entry.DownloadURL != "" {
		t.Fatalf("missing current-platform artifact = %+v", entry)
	}
	entry, ok = marketCatalogEntry(index.Entries[0], source, base, otherTarget, pub)
	if !ok || entry.Unavailable != "" || entry.DownloadURL != "https://example.com/pkg" {
		t.Fatalf("matching-platform artifact = %+v", entry)
	}
}

func TestPluginCatalogInstallRejectsPackageIdentityMismatch(t *testing.T) {
	var packageBody []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pkg.mterm-plugin" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(packageBody)
	}))
	defer server.Close()
	f := newPluginFixture(t, func(cfg *Config) { cfg.HTTPClient = server.Client() })
	manifest := processManifest("com.example.marketactual", "1.0.0")
	pkg := buildFakePlugin(t, f, manifest, nil)
	packageBody, err := os.ReadFile(pkg.Output)
	if err != nil {
		t.Fatal(err)
	}
	marketKey, _, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.manager.AddSource(application.PluginSource{
		ID: "community", Name: "Community", URL: "https://example.com/market.json", PublicKey: marketKey, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		id      string
		version string
	}{
		{name: "plugin-id", id: "com.example.marketclaimed", version: manifest.Version},
		{name: "plugin-version", id: manifest.ID, version: "2.0.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := plugin.CatalogEntry{
				ID: tc.id, Name: "Claimed", Version: tc.version, PublisherKey: pkg.PublicKey,
				Trust: plugin.TrustThirdParty, Source: "community", Targets: []string{testTarget()},
				Size: int64(len(packageBody)), SHA256: sha256Hex(packageBody),
				DownloadURL: server.URL + "/pkg.mterm-plugin", Permissions: manifest.Permissions,
			}
			if _, err := f.manager.InstallCatalog(context.Background(), entry, manifest.Permissions, true); err == nil {
				t.Fatalf("catalog identity mismatch %+v was installed", entry)
			}
			if _, err := f.repo.PluginInstallation(manifest.ID); err == nil {
				t.Fatalf("mismatched package was persisted under %s", manifest.ID)
			}
		})
	}
}

func TestPluginUpdateCenterStatus(t *testing.T) {
	f := newPluginFixture(t)
	good := processManifest("com.example.goodstatus", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir })
	missing := processManifest("com.example.missingstatus", "1.0.0", func(m *plugin.Manifest) { m.Update.URL = filepath.Join(f.root, "missing-update-dir") })
	_, goodPkg := installFakePlugin(t, f, good, fakeBehavior{})
	_, _ = installFakePlugin(t, f, missing, fakeBehavior{})
	v2 := buildFakePlugin(t, f, processManifest("com.example.goodstatus", "2.0.0", func(m *plugin.Manifest) { m.Update.URL = f.updatesDir }), nil, goodPkg.PrivateKey)
	copyFile(t, v2.Output, filepath.Join(f.updatesDir, "good-2.0.0.mterm-plugin"))
	statuses, err := f.manager.CheckAllUpdates(context.Background())
	if err == nil {
		t.Fatal("CheckAllUpdates did not report the failing provider")
	}
	if len(statuses) != 2 {
		t.Fatalf("statuses = %+v", statuses)
	}
	byID := map[string]application.PluginUpdateStatus{}
	for _, status := range statuses {
		byID[status.PluginID] = status
	}
	if byID[good.ID].Available != "2.0.0" || byID[good.ID].LastCheckedAt.IsZero() {
		t.Fatalf("good status = %+v", byID[good.ID])
	}
	if byID[missing.ID].Error == "" {
		t.Fatalf("missing status = %+v", byID[missing.ID])
	}
}

func TestPluginUpdateSchedulerExecutesBackoffRetry(t *testing.T) {
	f := newPluginFixture(t)
	manifest := processManifest("com.example.schedulerretry", "1.0.0", func(m *plugin.Manifest) {
		m.Update.URL = filepath.Join(f.root, "missing-scheduler-source")
	})
	installed, _ := installFakePlugin(t, f, manifest, fakeBehavior{})
	if err := f.manager.Enable(context.Background(), installed.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.SetAutomaticChecks(context.Background(), installed.ID, true); err != nil {
		t.Fatal(err)
	}
	cfg := f.manager.config
	cfg.DisableScheduler = false
	cfg.UpdateCheckInterval = 60 * time.Millisecond
	cfg.UpdateRetryBase = 10 * time.Millisecond
	cfg.UpdateJitter = func(time.Duration) time.Duration { return 0 }
	cfg.Now = time.Now
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	waitFor(t, 2*time.Second, func() bool {
		manager2.mu.RLock()
		defer manager2.mu.RUnlock()
		return manager2.updateFailures[installed.ID] >= 2
	}, "scheduler did not execute exponential backoff retry")
}

func TestPluginUpdateCacheIgnoresDifferentURLAndGatewayRetry(t *testing.T) {
	var calls atomic.Int32
	var crossURLConditional atomic.Bool
	body := []byte(`{"schemaVersion":1,"pluginId":"com.example.cacheurl","releases":[]}`)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/index-v2.json" && r.Header.Get("If-None-Match") != "" {
			crossURLConditional.Store(true)
		}
		w.Header().Set("ETag", `"cache-v1"`)
		_, _ = w.Write(body)
	}))
	defer server.Close()
	f := newPluginFixture(t, func(cfg *Config) { cfg.HTTPClient = server.Client() })
	first, err := f.manager.cachedHTTP(context.Background(), "cache-url", server.URL+"/index.json", false, nil, 1<<20)
	if err != nil || string(first) != string(body) {
		t.Fatalf("first cache fetch = %q, %v", first, err)
	}
	second, err := f.manager.cachedHTTP(context.Background(), "cache-url", server.URL+"/index-v2.json", false, nil, 1<<20)
	if err != nil || string(second) != string(body) || crossURLConditional.Load() {
		t.Fatalf("cross-URL cache reuse = %q err=%v conditional=%t", second, err, crossURLConditional.Load())
	}
}

func TestGitHubTokenHostGating(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "test-github-token")
	f := newPluginFixture(t)
	provider := &githubReleaseProvider{manager: f.manager}
	allowed := []string{
		"https://api.github.com/repos/example/project/releases",
		"https://github.com/example/project/releases/download/v1/pkg",
	}
	for _, raw := range allowed {
		if got := provider.githubHeaders(raw, nil)["Authorization"]; got != "Bearer test-github-token" {
			t.Fatalf("authorization missing for %s: %q", raw, got)
		}
	}
	denied := []string{
		"https://example.com/pkg.mterm-plugin",
		"https://objects.githubusercontent.com/release.pkg",
		"https://notgithub.com/pkg.mterm-plugin",
		"http://github.com/pkg.mterm-plugin",
	}
	for _, raw := range denied {
		if got := provider.githubHeaders(raw, nil)["Authorization"]; got != "" {
			t.Fatalf("authorization leaked to %s: %q", raw, got)
		}
	}
}

func TestPluginCallbackManifestDigest(t *testing.T) {
	f := newPluginFixture(t)
	v1Manifest := processManifest("com.example.callbackdigest", "1.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"}
	})
	_, v1Pkg := installFakePlugin(t, f, v1Manifest, fakeBehavior{})
	v2Manifest := processManifest("com.example.callbackdigest", "2.0.0", func(m *plugin.Manifest) {
		m.Update = plugin.UpdateSpec{APIVersion: plugin.UpdateAPIVersion, Provider: "plugin-callback", Channel: "stable"}
	})
	v2Pkg := buildFakePlugin(t, f, v2Manifest, nil, v1Pkg.PrivateKey)
	parsed, err := ReadPackage(v2Pkg.Output, testTarget(), v1Pkg.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pkgBytes, _ := os.ReadFile(v2Pkg.Output)
	behavior := fakeBehavior{
		UpdatePackageFile: v2Pkg.Output, UpdateVersion: "2.0.0", UpdateChannel: "stable",
		UpdateTarget: testTarget(), UpdateSize: int64(len(pkgBytes)), UpdateSHA256: sha256Hex(pkgBytes),
		UpdateManifestDigest: plugin.ManifestDigest(parsed.ManifestRaw),
	}
	writeBehavior(t, f, v1Manifest.ID, behavior)
	status, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID)
	if err != nil || status.Candidate == nil || status.Candidate.ManifestDigest != behavior.UpdateManifestDigest {
		t.Fatalf("callback manifest digest = %+v, %v", status, err)
	}
	behavior.UpdateManifestDigest = strings.Repeat("0", 64)
	writeBehavior(t, f, v1Manifest.ID, behavior)
	if _, err := f.manager.CheckUpdate(context.Background(), v1Manifest.ID); err == nil {
		t.Fatal("callback update with mismatched Manifest digest was accepted")
	}
}
