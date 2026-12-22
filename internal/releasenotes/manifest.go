package releasenotes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const ManifestFileName = "mterm-manifest.json"

// AggregateChecksumName returns the versioned aggregate checksum file name.
func AggregateChecksumName(version string) string {
	return "mterm-" + strings.TrimSpace(version) + "-SHA256SUMS"
}

// WriteManifest writes mterm-manifest.json with the installable assets.
func WriteManifest(path string, assets []Asset, opts ManifestOptions) error {
	distributable := make([]Asset, 0, len(assets))
	for _, asset := range assets {
		if asset.Category == CategoryMetadata {
			continue
		}
		distributable = append(distributable, asset)
	}
	manifest := Manifest{
		SchemaVersion: 1,
		Name:          "mterm",
		Version:       opts.Version,
		ReleaseTag:    opts.ReleaseTag,
		Repository:    opts.Repository,
		Channel:       opts.Channel,
		Commit:        opts.Commit,
		PublishedAt:   opts.PublishedAt,
		Assets:        distributable,
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode release manifest: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create manifest directory: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write release manifest: %w", err)
	}
	return nil
}

// WriteChecksums writes the aggregate SHA-256 file covering all installable
// assets plus mterm-manifest.json.
func WriteChecksums(path, assetsDir string, assets []Asset, manifestPath string) error {
	files := make([]string, 0, len(assets)+1)
	for _, asset := range assets {
		if asset.Category == CategoryMetadata {
			continue
		}
		files = append(files, asset.Name)
	}
	if manifestPath != "" {
		files = append(files, filepath.Base(manifestPath))
	}
	sort.Strings(files)
	var out strings.Builder
	for _, name := range files {
		localPath := filepath.Join(assetsDir, name)
		if manifestPath != "" && name == filepath.Base(manifestPath) {
			localPath = manifestPath
		}
		digest, err := fileSHA256(localPath)
		if err != nil {
			return err
		}
		fmt.Fprintf(&out, "%s  %s\n", digest, name)
	}
	if err := os.WriteFile(path, []byte(out.String()), 0o644); err != nil {
		return fmt.Errorf("write aggregate checksums: %w", err)
	}
	return nil
}
