// Command mterm-plugin-pack builds, stages, signs and indexes the independent
// official plugin modules shipped with mterm. Private keys are read from files
// or environment variables and are never printed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	pluginmanager "mterm/internal/infrastructure/plugins"
)

const (
	pluginKeyEnv = "MTERM_OFFICIAL_PLUGIN_PRIVATE_KEY"
	marketKeyEnv = "MTERM_OFFICIAL_MARKET_PRIVATE_KEY"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mterm-plugin-pack:", err)
		os.Exit(1)
	}
}

func run() error {
	targetsFlag := flag.String("targets", "all", "comma-separated target list (linux/amd64 style or linux-amd64) or all")
	outputDir := flag.String("output", "dist/official-plugins", "output directory for packages, indexes and release assets")
	resourceRoot := flag.String("resources", "resources", "repository resources root for embedded signed packages; empty disables")
	assetBaseURL := flag.String("asset-base-url", "https://github.com/xuthus5/mterm/releases/latest/download", "public URL prefix for package assets")
	pluginKeyFile := flag.String("plugin-key-file", "", "file containing the base64 official plugin publisher private key")
	marketKeyFile := flag.String("market-key-file", "", "file containing the base64 official market private key")
	expectedPublisher := flag.String("expected-publisher-key", pluginmanager.OfficialPublisherKey, "expected official plugin publisher public key")
	expectedMarket := flag.String("expected-market-key", pluginmanager.OfficialMarketKey, "expected official market public key")
	generatedAt := flag.String("generated-at", "", "RFC3339 index generation time (default now)")
	flag.Parse()

	targets, err := parseTargets(*targetsFlag)
	if err != nil {
		return err
	}
	pluginKey, err := readSecret(*pluginKeyFile, pluginKeyEnv)
	if err != nil {
		return err
	}
	marketKey, err := readSecret(*marketKeyFile, marketKeyEnv)
	if err != nil {
		return err
	}
	now := time.Time{}
	if raw := strings.TrimSpace(*generatedAt); raw != "" {
		now, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return fmt.Errorf("generated-at 必须为 RFC3339: %w", err)
		}
	}
	result, err := pluginmanager.BuildOfficialDistribution(context.Background(), pluginmanager.OfficialBuildConfig{
		Targets: targets, OutputDir: *outputDir, ResourceRoot: *resourceRoot,
		AssetBaseURL: *assetBaseURL, PublisherPrivateKey: pluginKey, MarketPrivateKey: marketKey,
		ExpectedPublisherKey: *expectedPublisher, ExpectedMarketKey: *expectedMarket,
		GeneratedAt: now,
	})
	if err != nil {
		return err
	}
	fmt.Printf("mterm-plugin-pack: built %d signed packages for %d targets\n", len(result.Packages), len(targets))
	for _, item := range result.Packages {
		fmt.Printf("  %s %s %s (%d bytes, sha256 %s)\n", item.ID, item.Version, item.Target, item.Size, item.SHA256)
	}
	fmt.Printf("mterm-plugin-pack: update indexes: %d, market index: %s\n", len(result.UpdateIndexes), result.MarketIndex)
	return nil
}

func readSecret(file, env string) (string, error) {
	if path := strings.TrimSpace(file); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("读取密钥文件失败: %w", err)
		}
		value := strings.TrimSpace(string(raw))
		if value == "" {
			return "", errors.New("密钥文件为空")
		}
		return value, nil
	}
	value := strings.TrimSpace(os.Getenv(env))
	if value == "" {
		return "", fmt.Errorf("缺少环境变量 %s 或对应 -key-file 参数", env)
	}
	return value, nil
}

func parseTargets(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "all") {
		return pluginmanager.AllOfficialTargets(), nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		target := strings.TrimSpace(part)
		target = strings.ReplaceAll(target, "/", "-")
		if target == "" {
			continue
		}
		out = append(out, target)
	}
	if len(out) == 0 {
		return nil, errors.New("targets 不能为空")
	}
	return out, nil
}
