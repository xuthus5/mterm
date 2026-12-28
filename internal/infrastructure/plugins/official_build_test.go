package plugins

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeOfficialFixtureModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	module := filepath.Join(root, "plugins", "demo")
	if err := os.MkdirAll(filepath.Join(module, "cmd", "demo-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte("module example.invalid/demo-plugin\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "cmd", "demo-plugin", "main.go"), []byte("package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"demo\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"schemaVersion": 1,
		"apiVersion":    "mterm.plugin/v1",
		"id":            "com.example.officialdemo",
		"name":          "Official Demo",
		"version":       "1.2.3",
		"description":   "Fixture plugin for official packaging tests",
		"publisher":     "mterm",
		"target":        "linux-amd64",
		"runtime":       map[string]any{"binary": "bin/demo-plugin", "activation": "lazy"},
		"entries": []map[string]any{{
			"id": "main", "location": "session.toolbar", "label": "Demo",
			"surface": "session.dock", "scope": "application", "priority": 10,
		}},
		"permissions": []string{"system:read"},
		"update": map[string]any{
			"apiVersion": "mterm.plugin-update/v1", "provider": "https-json",
			"url": "https://example.com/plugin-demo-index.json", "channel": "stable",
		},
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(module, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return module
}

func TestOfficialPluginDistributionBuildAndSigning(t *testing.T) {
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
	outputDir := filepath.Join(t.TempDir(), "out")
	resourceRoot := filepath.Join(t.TempDir(), "resources")
	generatedAt := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	result, err := BuildOfficialDistribution(context.Background(), OfficialBuildConfig{
		RepoRoot: t.TempDir(), Targets: []string{"linux-amd64", "windows-arm64"},
		OutputDir: outputDir, ResourceRoot: resourceRoot,
		AssetBaseURL:        "https://example.com/releases/download/v1.2.3",
		PublisherPrivateKey: publisherPriv, MarketPrivateKey: marketPriv,
		ExpectedPublisherKey: publisherPub, ExpectedMarketKey: marketPub,
		GeneratedAt: generatedAt,
		Modules: []OfficialModuleSpec{{
			Dir: moduleDir, BuildPackage: "./cmd/demo-plugin", BinaryName: "demo-plugin",
			PackagePrefix: "demo-plugin", UpdateIndexFile: "plugin-demo-index.json",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Packages) != 2 || len(result.UpdateIndexes) != 1 {
		t.Fatalf("distribution = %+v", result)
	}
	byTarget := map[string]OfficialBuiltPackage{}
	for _, item := range result.Packages {
		byTarget[item.Target] = item
		if item.ID != "com.example.officialdemo" || item.Version != "1.2.3" || item.PublisherKey != publisherPub {
			t.Fatalf("built package metadata = %+v", item)
		}
		if !strings.Contains(item.FileName, item.Target) || !strings.HasSuffix(item.FileName, ".mterm-plugin") {
			t.Fatalf("package file name = %q", item.FileName)
		}
		parsed, err := ReadPackage(item.PackagePath, item.Target, publisherPub)
		if err != nil {
			t.Fatalf("verify generated package: %v", err)
		}
		wantBinary := "bin/demo-plugin"
		if item.Target == "windows-arm64" {
			wantBinary += ".exe"
		}
		if parsed.Preview.Target != item.Target || parsed.Preview.Runtime.Binary != wantBinary {
			t.Fatalf("rewritten manifest = target %q binary %q", parsed.Preview.Target, parsed.Preview.Runtime.Binary)
		}
		if _, err := ReadPackage(item.PackagePath, "darwin-arm64", publisherPub); err == nil {
			t.Fatal("package accepted for the wrong target")
		}
		otherPub, _, _ := GenerateKeyPair()
		if _, err := ReadPackage(item.PackagePath, item.Target, otherPub); err == nil {
			t.Fatal("package accepted under the wrong official publisher key")
		}
		resourcePkg := filepath.Join(resourceRoot, item.Target, "plugins", "official", item.Target, item.FileName)
		if got, err := fileDigest(resourcePkg); err != nil || got != item.SHA256 {
			t.Fatalf("embedded resource package %s digest = %q, %v", resourcePkg, got, err)
		}
		assetPkg := filepath.Join(result.PluginAssetsDir, item.FileName)
		if info, err := os.Stat(assetPkg); err != nil || info.Size() != item.Size {
			t.Fatalf("release asset %s = %v, %v", assetPkg, info, err)
		}
	}
	if byTarget["linux-amd64"].Size <= 0 || byTarget["windows-arm64"].Size <= 0 {
		t.Fatal("generated package size missing")
	}

	indexRaw, err := os.ReadFile(result.UpdateIndexes["com.example.officialdemo"])
	if err != nil {
		t.Fatal(err)
	}
	var index struct {
		SchemaVersion int    `json:"schemaVersion"`
		PluginID      string `json:"pluginId"`
		Releases      []struct {
			Version   string `json:"version"`
			Artifacts []struct {
				Target string `json:"target"`
				URL    string `json:"url"`
				Size   int64  `json:"size"`
				SHA256 string `json:"sha256"`
			} `json:"artifacts"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(indexRaw, &index); err != nil {
		t.Fatal(err)
	}
	if index.SchemaVersion != 1 || index.PluginID != "com.example.officialdemo" || len(index.Releases) != 1 || len(index.Releases[0].Artifacts) != 2 {
		t.Fatalf("update index = %s", indexRaw)
	}
	for _, artifact := range index.Releases[0].Artifacts {
		if !strings.HasPrefix(artifact.URL, "https://example.com/releases/download/v1.2.3/") || artifact.Size <= 0 || !validSHA256(artifact.SHA256) {
			t.Fatalf("update artifact = %+v", artifact)
		}
	}

	marketRaw, err := os.ReadFile(result.MarketIndex)
	if err != nil {
		t.Fatal(err)
	}
	market, err := VerifyMarketIndex(marketRaw, marketPub)
	if err != nil {
		t.Fatal(err)
	}
	if market.SourceID != "official" || len(market.Entries) != 1 || len(market.Entries[0].Artifacts) != 2 || !market.Entries[0].Verified {
		t.Fatalf("market index = %+v", market)
	}
	if market.Entries[0].PublisherKey != publisherPub || market.Entries[0].Publisher != "mterm" {
		t.Fatalf("market publisher = %+v", market.Entries[0])
	}
	otherMarketPub, _, _ := GenerateKeyPair()
	if _, err := VerifyMarketIndex(marketRaw, otherMarketPub); err == nil {
		t.Fatal("market index verified with a different key")
	}

	// A signing key that does not match the embedded official public key must
	// be rejected before any release asset is produced.
	otherPub, otherPriv, _ := GenerateKeyPair()
	badOut := filepath.Join(t.TempDir(), "bad")
	_, err = BuildOfficialDistribution(context.Background(), OfficialBuildConfig{
		Targets: []string{"linux-amd64"}, OutputDir: badOut,
		AssetBaseURL:        "https://example.com/releases/download/v1.2.3",
		PublisherPrivateKey: otherPriv, MarketPrivateKey: marketPriv,
		ExpectedPublisherKey: otherPub, ExpectedMarketKey: marketPub,
		Modules: []OfficialModuleSpec{{Dir: moduleDir, BuildPackage: "./cmd/demo-plugin", BinaryName: "demo-plugin", PackagePrefix: "demo-plugin", UpdateIndexFile: "plugin-demo-index.json"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = BuildOfficialDistribution(context.Background(), OfficialBuildConfig{
		Targets: []string{"linux-amd64"}, OutputDir: filepath.Join(t.TempDir(), "mismatch"),
		AssetBaseURL:        "https://example.com/releases/download/v1.2.3",
		PublisherPrivateKey: otherPriv, MarketPrivateKey: marketPriv,
		ExpectedPublisherKey: publisherPub, ExpectedMarketKey: marketPub,
		Modules: []OfficialModuleSpec{{Dir: moduleDir, BuildPackage: "./cmd/demo-plugin", BinaryName: "demo-plugin", PackagePrefix: "demo-plugin", UpdateIndexFile: "plugin-demo-index.json"}},
	})
	if err == nil || !strings.Contains(err.Error(), "公钥不匹配") {
		t.Fatalf("mismatched publisher key error = %v", err)
	}
	_, otherMarketPriv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	_, err = BuildOfficialDistribution(context.Background(), OfficialBuildConfig{
		Targets: []string{"linux-amd64"}, OutputDir: filepath.Join(t.TempDir(), "market-mismatch"),
		AssetBaseURL:        "https://example.com/releases/download/v1.2.3",
		PublisherPrivateKey: publisherPriv, MarketPrivateKey: otherMarketPriv,
		ExpectedPublisherKey: publisherPub, ExpectedMarketKey: marketPub,
		Modules: []OfficialModuleSpec{{Dir: moduleDir, BuildPackage: "./cmd/demo-plugin", BinaryName: "demo-plugin", PackagePrefix: "demo-plugin", UpdateIndexFile: "plugin-demo-index.json"}},
	})
	if err == nil || !strings.Contains(err.Error(), "公钥不匹配") {
		t.Fatalf("mismatched market key error = %v", err)
	}
}
