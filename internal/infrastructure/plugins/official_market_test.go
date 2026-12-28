package plugins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mterm/internal/domain/plugin"
)

func TestOfficialMarketDistributionEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds fixture plugin binaries")
	}
	moduleDir := writeOfficialFixtureModule(t)
	publisherPub, publisherPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	marketPub, marketPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.RWMutex
	var indexBody []byte
	assets := map[string][]byte{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		defer mu.RUnlock()
		if r.URL.Path == "/plugin-market-index.json" {
			_, _ = w.Write(indexBody)
			return
		}
		if body, ok := assets[strings.TrimPrefix(r.URL.Path, "/")]; ok {
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	result, err := BuildOfficialDistribution(context.Background(), OfficialBuildConfig{
		Targets: []string{testTarget()}, OutputDir: filepath.Join(t.TempDir(), "out"),
		AssetBaseURL: server.URL, PublisherPrivateKey: publisherPriv, MarketPrivateKey: marketPriv,
		ExpectedPublisherKey: publisherPub, ExpectedMarketKey: marketPub,
		Modules: []OfficialModuleSpec{{
			Dir: moduleDir, BuildPackage: "./cmd/demo-plugin", BinaryName: "demo-plugin",
			PackagePrefix: "demo-plugin", UpdateIndexFile: "plugin-demo-index.json",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	indexBody, err = os.ReadFile(result.MarketIndex)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(result.PluginAssetsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".mterm-plugin") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(result.PluginAssetsDir, entry.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		mu.Lock()
		assets[entry.Name()] = raw
		mu.Unlock()
	}
	f := newPluginFixture(t, func(cfg *Config) {
		cfg.OfficialMarketURL = server.URL + "/plugin-market-index.json"
		cfg.officialPublisherKey = publisherPub
		cfg.officialMarketKey = marketPub
		cfg.HTTPClient = server.Client()
	})
	catalog, err := f.manager.Catalog(context.Background())
	if err != nil || len(catalog.Entries) != 1 {
		t.Fatalf("official catalog = %+v, %v", catalog, err)
	}
	entry := catalog.Entries[0]
	if entry.ID != "com.example.officialdemo" || entry.Trust != plugin.TrustOfficialMarket || entry.DownloadURL == "" || entry.PublisherKey != publisherPub {
		t.Fatalf("official catalog entry = %+v", entry)
	}
	installed, err := f.manager.InstallCatalog(context.Background(), entry, entry.Permissions, true)
	if err != nil {
		t.Fatal(err)
	}
	if installed.Enabled || installed.Trust != plugin.TrustOfficialMarket || installed.PinnedPublisherKey != publisherPub {
		t.Fatalf("official market install = %+v", installed)
	}
}
