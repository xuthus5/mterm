package plugins

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

type testTunnelProxy struct {
	server   *httptest.Server
	connects atomic.Int32
	mu       sync.Mutex
	conns    []net.Conn
	auth     []string
}

func newTestTunnelProxy(t *testing.T) *testTunnelProxy {
	t.Helper()
	p := &testTunnelProxy{}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "proxy requires CONNECT", http.StatusMethodNotAllowed)
			return
		}
		p.connects.Add(1)
		if header := r.Header.Get("Proxy-Authorization"); header != "" {
			p.mu.Lock()
			p.auth = append(p.auth, header)
			p.mu.Unlock()
		}
		upstream, err := net.DialTimeout("tcp", r.Host, 2*time.Second)
		if err != nil {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			_ = upstream.Close()
			http.Error(w, "hijack unavailable", http.StatusInternalServerError)
			return
		}
		clientConn, _, err := hijacker.Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		p.track(clientConn)
		p.track(upstream)
		_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		go func() {
			defer clientConn.Close()
			defer upstream.Close()
			_, _ = io.Copy(upstream, clientConn)
		}()
		go func() {
			defer clientConn.Close()
			defer upstream.Close()
			_, _ = io.Copy(clientConn, upstream)
		}()
	}))
	t.Cleanup(func() {
		p.server.Close()
		p.mu.Lock()
		conns := append([]net.Conn(nil), p.conns...)
		p.mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return p
}

func (p *testTunnelProxy) track(conn net.Conn) {
	p.mu.Lock()
	p.conns = append(p.conns, conn)
	p.mu.Unlock()
}

func managerProxyForRequest(t *testing.T, manager *Manager, target string) *url.URL {
	t.Helper()
	transport, ok := manager.config.HTTPClient.Transport.(*http.Transport)
	if !ok || transport.Proxy == nil {
		t.Fatalf("plugin HTTP transport = %T, proxy=%v", manager.config.HTTPClient.Transport, ok)
	}
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := transport.Proxy(req)
	if err != nil {
		t.Fatalf("resolve proxy for %s: %v", target, err)
	}
	return proxy
}

func TestPluginCenterProxySettingsPersistenceIsolation(t *testing.T) {
	f := newPluginFixture(t)
	if got := f.manager.PluginCenterSettings(); got.ProxyURL != "" {
		t.Fatalf("default plugin center settings = %+v", got)
	}
	if err := f.manager.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{
		ProxyURL: "http://alice:super-secret@127.0.0.1:7890/path",
	}); err == nil || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("invalid proxy error = %v", err)
	}
	if got := f.manager.PluginCenterSettings(); got.ProxyURL != "" {
		t.Fatalf("invalid proxy modified settings: %+v", got)
	}

	const proxyA = "http://alice:super-secret@127.0.0.1:7890"
	if err := f.manager.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{
		ProxyURL: "  " + proxyA + "/  ",
	}); err != nil {
		t.Fatalf("save proxy A: %v", err)
	}
	if got := f.manager.PluginCenterSettings().ProxyURL; got != proxyA {
		t.Fatalf("saved proxy = %q, want %q", got, proxyA)
	}
	if got := managerProxyForRequest(t, f.manager, "https://plugins.example.test/index.json"); got == nil || got.String() != proxyA {
		t.Fatalf("active proxy = %v, want %s", got, proxyA)
	}

	cfg := f.manager.config
	cfg.DisableScheduler = true
	manager2, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer manager2.Close()
	if got := manager2.PluginCenterSettings().ProxyURL; got != proxyA {
		t.Fatalf("persisted proxy after restart = %q, want %q", got, proxyA)
	}
	const proxyB = "socks5://bob:other-secret@127.0.0.1:1080"
	if err := manager2.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{ProxyURL: proxyB}); err != nil {
		t.Fatalf("save proxy B: %v", err)
	}
	if got := f.manager.PluginCenterSettings().ProxyURL; got != proxyA {
		t.Fatalf("manager1 proxy changed with manager2: %q", got)
	}
	if got := managerProxyForRequest(t, f.manager, "https://plugins.example.test/index.json"); got == nil || got.String() != proxyA {
		t.Fatalf("manager1 transport leaked manager2 proxy: %v", got)
	}
	if got := managerProxyForRequest(t, manager2, "https://plugins.example.test/index.json"); got == nil || got.String() != proxyB {
		t.Fatalf("manager2 transport = %v, want %s", got, proxyB)
	}

	if err := f.manager.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{}); err != nil {
		t.Fatalf("clear proxy: %v", err)
	}
	if got := manager2.PluginCenterSettings().ProxyURL; got != proxyB {
		t.Fatalf("manager2 proxy changed when manager1 cleared: %q", got)
	}
}

func TestPluginCenterProxyRestoresInjectedFallback(t *testing.T) {
	fallback, err := url.Parse("http://fallback.example:3128")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) { return fallback, nil },
	}}
	f := newPluginFixture(t, func(cfg *Config) { cfg.HTTPClient = client })
	if got := managerProxyForRequest(t, f.manager, "https://plugins.example.test/index.json"); got == nil || got.String() != fallback.String() {
		t.Fatalf("default fallback proxy = %v, want %s", got, fallback)
	}
	const custom = "http://127.0.0.1:7890"
	if err := f.manager.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{ProxyURL: custom}); err != nil {
		t.Fatal(err)
	}
	if got := managerProxyForRequest(t, f.manager, "https://plugins.example.test/index.json"); got == nil || got.String() != custom {
		t.Fatalf("custom proxy = %v, want %s", got, custom)
	}
	if err := f.manager.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{}); err != nil {
		t.Fatal(err)
	}
	if got := managerProxyForRequest(t, f.manager, "https://plugins.example.test/index.json"); got == nil || got.String() != fallback.String() {
		t.Fatalf("cleared proxy did not restore fallback: %v", got)
	}
}

func TestPluginCenterProxyRoutesCatalogInstallAndUpdates(t *testing.T) {
	var (
		rawMu           sync.RWMutex
		marketBody      []byte
		packageV1Body   []byte
		updateIndexBody []byte
		packageV2Body   []byte
		targetHits      atomic.Int32
		marketHits      atomic.Int32
		packageV1Hits   atomic.Int32
		updateIndexHits atomic.Int32
		packageV2Hits   atomic.Int32
	)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		rawMu.RLock()
		defer rawMu.RUnlock()
		switch r.URL.Path {
		case "/market.json":
			marketHits.Add(1)
			_, _ = w.Write(marketBody)
		case "/pkg-v1.mterm-plugin":
			packageV1Hits.Add(1)
			_, _ = w.Write(packageV1Body)
		case "/updates/index.json":
			updateIndexHits.Add(1)
			_, _ = w.Write(updateIndexBody)
		case "/pkg-v2.mterm-plugin":
			packageV2Hits.Add(1)
			_, _ = w.Write(packageV2Body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	client := target.Client()
	if transport, ok := client.Transport.(*http.Transport); ok {
		transport.DisableKeepAlives = true
	}
	proxy := newTestTunnelProxy(t)
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.HTTPClient = client
		cfg.UpdateRetryBase = time.Millisecond
	})

	manifestV1 := processManifest("com.example.proxyroute", "1.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
		m.Update.Provider = "https-json"
		m.Update.URL = target.URL + "/updates/index.json"
	})
	_, privateKey, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	pkgV1 := buildFakePlugin(t, f, manifestV1, nil, privateKey)
	rawV1, err := os.ReadFile(pkgV1.Output)
	if err != nil {
		t.Fatal(err)
	}
	manifestV2 := processManifest("com.example.proxyroute", "2.0.0", func(m *plugin.Manifest) {
		m.Permissions = []string{plugin.PermissionStorageSelf}
		m.Update.Provider = "https-json"
		m.Update.URL = target.URL + "/updates/index.json"
	})
	pkgV2 := buildFakePlugin(t, f, manifestV2, nil, privateKey)
	rawV2, err := os.ReadFile(pkgV2.Output)
	if err != nil {
		t.Fatal(err)
	}

	marketPub, marketPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	marketIndex := plugin.MarketIndex{
		SchemaVersion: plugin.MarketSchema, SourceID: "proxy-market",
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Entries: []plugin.MarketEntry{{
			ID: manifestV1.ID, Name: manifestV1.Name, Version: manifestV1.Version,
			Summary: "proxy route test", Publisher: manifestV1.Publisher,
			PublisherKey: pkgV1.PublicKey, Category: "ops", Targets: []string{testTarget()},
			Permissions: manifestV1.Permissions, Verified: true,
			Artifacts: []plugin.MarketArtifact{{
				Target: testTarget(), URL: target.URL + "/pkg-v1.mterm-plugin",
				Size: int64(len(rawV1)), SHA256: sha256Hex(rawV1),
			}},
		}},
	}
	rawMarket, err := SignMarketIndex(marketIndex, marketPriv)
	if err != nil {
		t.Fatal(err)
	}
	rawUpdateIndex, err := json.Marshal(plugin.UpdateIndex{
		SchemaVersion: plugin.UpdateSchema, PluginID: manifestV1.ID,
		Releases: []plugin.UpdateRelease{{
			Version: "2.0.0", Channel: "stable", PublishedAt: time.Now().UTC().Format(time.RFC3339),
			APIVersion: plugin.APIVersion,
			Artifacts: []plugin.UpdateArtifact{{
				Target: testTarget(), URL: target.URL + "/pkg-v2.mterm-plugin",
				Size: int64(len(rawV2)), SHA256: sha256Hex(rawV2),
			}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawMu.Lock()
	marketBody, packageV1Body, updateIndexBody, packageV2Body = rawMarket, rawV1, rawUpdateIndex, rawV2
	rawMu.Unlock()

	source := application.PluginSource{ID: "proxy-market", Name: "Proxy Market", URL: target.URL + "/market.json", PublicKey: marketPub}
	if err := f.manager.AddSource(source); err != nil {
		t.Fatal(err)
	}
	proxyURL, err := url.Parse(proxy.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxyURL.User = url.UserPassword("proxy-user", "proxy-pass")
	if err := f.manager.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{ProxyURL: proxyURL.String()}); err != nil {
		t.Fatal(err)
	}

	catalog, err := f.manager.Catalog(context.Background())
	if err != nil || len(catalog.Entries) != 1 || catalog.Entries[0].ID != manifestV1.ID {
		t.Fatalf("proxied catalog = %+v, %v", catalog, err)
	}
	installed, err := f.manager.InstallCatalog(context.Background(), catalog.Entries[0], manifestV1.Permissions, true)
	if err != nil || installed.ActiveVersion != "1.0.0" {
		t.Fatalf("proxied catalog install = %+v, %v", installed, err)
	}
	update, err := f.manager.CheckUpdate(context.Background(), manifestV1.ID)
	if err != nil || update.Available != "2.0.0" {
		t.Fatalf("proxied update check = %+v, %v", update, err)
	}
	updated, err := f.manager.InstallUpdate(context.Background(), manifestV1.ID, false)
	if err != nil || updated.ActiveVersion != "2.0.0" {
		t.Fatalf("proxied update install = %+v, %v", updated, err)
	}
	if got := proxy.connects.Load(); got != 4 {
		t.Fatalf("proxy CONNECT count = %d, want 4 (market, install, update index, update package)", got)
	}
	if targetHits.Load() != 4 || marketHits.Load() != 1 || packageV1Hits.Load() != 1 || updateIndexHits.Load() != 1 || packageV2Hits.Load() != 1 {
		t.Fatalf("target hits total=%d market=%d v1=%d updateIndex=%d v2=%d",
			targetHits.Load(), marketHits.Load(), packageV1Hits.Load(), updateIndexHits.Load(), packageV2Hits.Load())
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("proxy-user:proxy-pass"))
	proxy.mu.Lock()
	authHeaders := append([]string(nil), proxy.auth...)
	proxy.mu.Unlock()
	if len(authHeaders) != 4 {
		t.Fatalf("proxy auth header count = %d, want 4 (%v)", len(authHeaders), authHeaders)
	}
	for _, header := range authHeaders {
		if header != wantAuth {
			t.Fatalf("proxy auth header = %q, want %q", header, wantAuth)
		}
	}

	if err := f.manager.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{}); err != nil {
		t.Fatal(err)
	}
	connectsBeforeDirect := proxy.connects.Load()
	if _, err := f.manager.Catalog(context.Background()); err != nil {
		t.Fatalf("direct catalog after clearing proxy: %v", err)
	}
	if proxy.connects.Load() != connectsBeforeDirect || marketHits.Load() != 2 || targetHits.Load() != 5 {
		t.Fatalf("cleared proxy still routed: connects=%d->%d market=%d total=%d",
			connectsBeforeDirect, proxy.connects.Load(), marketHits.Load(), targetHits.Load())
	}
}

func TestPluginCenterProxyErrorsDoNotLeakCredentials(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.HTTPClient = target.Client()
		cfg.UpdateRetryBase = time.Millisecond
	})
	marketPub, _, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.manager.AddSource(application.PluginSource{ID: "secret-proxy", Name: "Secret Proxy", URL: target.URL + "/market.json", PublicKey: marketPub}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddress := listener.Addr().String()
	_ = listener.Close()
	proxyURL := "http://proxy-user:proxy-pass-secret@" + deadAddress
	if err := f.manager.SetPluginCenterSettings(context.Background(), application.PluginCenterSettings{ProxyURL: proxyURL}); err != nil {
		t.Fatal(err)
	}
	catalog, _ := f.manager.Catalog(context.Background())
	if len(catalog.Errors) == 0 {
		t.Fatal("unavailable proxy did not produce a catalog error")
	}
	joined := strings.Join(catalog.Errors, "\n")
	if strings.Contains(joined, "proxy-pass-secret") || strings.Contains(joined, "proxy-user") {
		t.Fatalf("catalog error leaked proxy credentials: %s", joined)
	}
}
