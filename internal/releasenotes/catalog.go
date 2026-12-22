package releasenotes

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Catalog scans assetsDir and builds a deterministic release catalog. Every
// asset's download URL is derived from the repository and release tag, so a
// manifest can be prepared before the GitHub Release exists.
func Catalog(assetsDir, repository, tag string) ([]Asset, error) {
	repository = strings.TrimSpace(repository)
	tag = strings.TrimSpace(tag)
	if repository == "" {
		return nil, fmt.Errorf("repository is required")
	}
	if tag == "" {
		return nil, fmt.Errorf("release tag is required")
	}
	entries, err := os.ReadDir(assetsDir)
	if err != nil {
		return nil, fmt.Errorf("read release assets: %w", err)
	}
	assets := make([]Asset, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(assetsDir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("stat release asset %s: %w", entry.Name(), err)
		}
		digest, err := fileSHA256(path)
		if err != nil {
			return nil, err
		}
		asset := ClassifyAsset(entry.Name())
		asset.DownloadURL = releaseAssetURL(repository, tag, asset.Name)
		asset.Size = info.Size()
		asset.SHA256 = digest
		assets = append(assets, asset)
	}
	SortAssets(assets)
	return assets, nil
}

// SortAssets orders assets by platform, architecture, package kind and name.
func SortAssets(assets []Asset) {
	sort.SliceStable(assets, func(i, j int) bool {
		left, right := assets[i], assets[j]
		if a, b := categoryRank(left.Category), categoryRank(right.Category); a != b {
			return a < b
		}
		if left.Platform != right.Platform {
			return left.Platform < right.Platform
		}
		if a, b := archRank(left.Arch), archRank(right.Arch); a != b {
			return a < b
		}
		if a, b := kindRank(left.Kind), kindRank(right.Kind); a != b {
			return a < b
		}
		return left.Name < right.Name
	})
}

func releaseAssetURL(repository, tag, name string) string {
	repository = strings.Trim(strings.TrimSpace(repository), "/")
	return "https://github.com/" + repository + "/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(name)
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
