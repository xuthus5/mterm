package releasenotes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeReleaseFixture(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	names := []string{
		"mterm-" + version + "-windows-amd64-setup.exe",
		"mterm-" + version + "-windows-amd64-portable.zip",
		"mterm-" + version + "-windows-amd64-SHA256SUMS",
		"mterm-" + version + "-windows-arm64-setup.exe",
		"mterm-" + version + "-windows-arm64-portable.zip",
		"mterm-" + version + "-windows-arm64-SHA256SUMS",
		"mterm-" + version + "-linux-amd64.deb",
		"mterm-" + version + "-linux-amd64.rpm",
		"mterm-" + version + "-linux-amd64.tar.gz",
		"mterm-" + version + "-linux-amd64-SHA256SUMS",
		"mterm-" + version + "-linux-arm64.deb",
		"mterm-" + version + "-linux-arm64.rpm",
		"mterm-" + version + "-linux-arm64.tar.gz",
		"mterm-" + version + "-linux-arm64-SHA256SUMS",
		"mterm-" + version + "-darwin-amd64.dmg",
		"mterm-" + version + "-darwin-amd64.app.zip",
		"mterm-" + version + "-darwin-amd64-SHA256SUMS",
		"mterm-" + version + "-darwin-arm64.dmg",
		"mterm-" + version + "-darwin-arm64.app.zip",
		"mterm-" + version + "-darwin-arm64-SHA256SUMS",
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture:"+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestClassifyAsset(t *testing.T) {
	cases := []struct {
		name, category, platform, arch, kind string
		recommended                          bool
	}{
		{"mterm-0.1.0-windows-amd64-setup.exe", CategoryWindows, "Windows", "amd64", KindWindowsInstaller, true},
		{"mterm-0.1.0-windows-arm64-portable.zip", CategoryWindows, "Windows", "arm64", KindWindowsPortable, true},
		{"mterm-0.1.0-linux-amd64.deb", CategoryLinux, "Linux", "amd64", KindLinuxDeb, true},
		{"mterm-0.1.0-linux-arm64.rpm", CategoryLinux, "Linux", "arm64", KindLinuxRPM, true},
		{"mterm-0.1.0-linux-amd64.tar.gz", CategoryLinux, "Linux", "amd64", KindLinuxArchive, true},
		{"mterm-0.1.0-darwin-arm64.dmg", CategoryMacOS, "macOS", "arm64", KindMacOSDMG, true},
		{"mterm-0.1.0-darwin-amd64.app.zip", CategoryMacOS, "macOS", "amd64", KindMacOSAppZip, true},
		{"mterm-0.1.0-linux-amd64-SHA256SUMS", CategoryMetadata, "Linux", "amd64", KindChecksums, false},
		{"mterm-manifest.json", CategoryMetadata, "Any", "any", KindManifest, false},
		{"notes.txt", CategoryOther, "Unknown", "any", KindOther, false},
	}
	for _, tc := range cases {
		got := ClassifyAsset(tc.name)
		if got.Category != tc.category || got.Platform != tc.platform || got.Arch != tc.arch ||
			got.Kind != tc.kind || got.Recommended != tc.recommended {
			t.Errorf("ClassifyAsset(%q) = %+v", tc.name, got)
		}
	}
}

func TestCatalogRequiredAndURLs(t *testing.T) {
	dir := writeReleaseFixture(t, "0.1.0")
	assets, err := Catalog(dir, "xuthus5/mterm", "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 20 {
		t.Fatalf("catalog assets = %d, want 20", len(assets))
	}
	if err := ValidateCatalog(assets); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRequired(assets, "stable"); err != nil {
		t.Fatalf("required stable assets rejected: %v", err)
	}
	if err := ValidateRequired(assets, "nightly"); err != nil {
		t.Fatalf("required nightly assets rejected: %v", err)
	}
	wantURL := "https://github.com/xuthus5/mterm/releases/download/v0.1.0/mterm-0.1.0-linux-amd64.deb"
	found := false
	for _, asset := range assets {
		if asset.Name == "mterm-0.1.0-linux-amd64.deb" {
			found = true
			if asset.DownloadURL != wantURL {
				t.Fatalf("download URL = %q, want %q", asset.DownloadURL, wantURL)
			}
		}
	}
	if !found {
		t.Fatal("linux deb missing from catalog")
	}
	filtered := make([]Asset, 0, len(assets)-1)
	for _, asset := range assets {
		if asset.Name != "mterm-0.1.0-darwin-arm64.dmg" {
			filtered = append(filtered, asset)
		}
	}
	if err := ValidateRequired(filtered, "stable"); err == nil {
		t.Fatal("ValidateRequired accepted a release missing macOS arm64 dmg")
	}
}

func TestWriteManifestAndChecksums(t *testing.T) {
	dir := writeReleaseFixture(t, "0.1.0")
	assets, err := Catalog(dir, "xuthus5/mterm", "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, ManifestFileName)
	if err := WriteManifest(manifestPath, assets, ManifestOptions{
		Version: "0.2.0", ReleaseTag: "v0.2.0", Repository: "xuthus5/mterm",
		Channel: "stable", Commit: "abcdef1234567890", PublishedAt: "2026-12-22T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.SchemaVersion != 1 || manifest.Name != "mterm" || manifest.Version != "0.2.0" ||
		manifest.ReleaseTag != "v0.2.0" || len(manifest.Assets) != 14 {
		t.Fatalf("manifest = %+v", manifest)
	}
	for _, asset := range manifest.Assets {
		if asset.Category == CategoryMetadata {
			t.Fatalf("manifest includes metadata asset %s", asset.Name)
		}
	}
	checksumPath := filepath.Join(dir, AggregateChecksumName("0.2.0"))
	if err := WriteChecksums(checksumPath, dir, assets, manifestPath); err != nil {
		t.Fatal(err)
	}
	checksumData, err := os.ReadFile(checksumPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(checksumData)), "\n")
	if len(lines) != 15 {
		t.Fatalf("aggregate checksum lines = %d, want 15", len(lines))
	}
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:]) + "  " + ManifestFileName
	if !strings.Contains(string(checksumData), want) {
		t.Fatalf("checksum file does not contain manifest digest %q", want)
	}
}

func TestRenderStableReleaseNote(t *testing.T) {
	dir := writeReleaseFixture(t, "1.2.3")
	assets, err := Catalog(dir, "xuthus5/mterm", "v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	note, err := Render(assets, RenderOptions{
		Version: "1.2.3", Tag: "v1.2.3", Repository: "xuthus5/mterm", Channel: "stable",
		Commit: "abcdef1234567890", Published: "2026-12-22T10:00:00Z",
		Changelog: "### Features\n\n- Preserve terminal content on reconnect",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# mterm v1.2.3", "| 使用场景 | 平台 | 推荐产物 | 大小 | SHA-256 | 下载 |",
		"Windows 安装版", "Windows 绿色版", "Debian / Ubuntu", "Fedora / RHEL", "Linux 通用归档",
		"macOS 磁盘镜像", "macOS 应用包", "Preserve terminal content on reconnect",
		"sudo apt install ./mterm-1.2.3-linux-amd64.deb",
		"sudo rpm -Uvh ./mterm-1.2.3-linux-amd64.rpm",
		"tar -xzf mterm-1.2.3-linux-amd64.tar.gz",
		"mterm-1.2.3-SHA256SUMS", "查看完整 SHA-256", "## 系统要求", "## 已知限制",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("stable note does not contain %q", want)
		}
	}
	if strings.Contains(note, "[!WARNING]") || strings.Contains(note, "Nightly 自动构建") {
		t.Fatal("stable note must not contain the nightly warning")
	}
}

func TestRenderNightlyReleaseNote(t *testing.T) {
	dir := writeReleaseFixture(t, "0.1.0-nightly.42")
	assets, err := Catalog(dir, "xuthus5/mterm", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	note, err := Render(assets, RenderOptions{
		Version: "0.1.0-nightly.42", Tag: "nightly", Repository: "xuthus5/mterm",
		Channel: "nightly", Commit: "1234567890abcdef", Published: "2026-12-22T10:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# mterm 0.1.0-nightly.42", "> [!WARNING]", "不建议用于生产环境",
		"由 `main` 分支提交 `1234567890ab` 自动构建", "本次构建的 Release 记录为全新创建",
		"https://github.com/xuthus5/mterm/releases/download/nightly/mterm-0.1.0-nightly.42-linux-amd64.deb",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("nightly note does not contain %q", want)
		}
	}
}

func TestRejectsMissingAssetsAndBrokenTables(t *testing.T) {
	dir := writeReleaseFixture(t, "0.1.0")
	assets, err := Catalog(dir, "xuthus5/mterm", "v0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(assets[1:], RenderOptions{Version: "0.1.0", Tag: "v0.1.0", Repository: "xuthus5/mterm", Channel: "stable"}); err == nil {
		t.Fatal("Render accepted an incomplete asset catalog")
	}
	if err := ValidateNote("## 快速下载\n\n| a | b |\n|---|---|\n| x |  |\n"); err == nil {
		t.Fatal("ValidateNote accepted an empty table cell")
	}
	if err := ValidateNote("## 快速下载\n\nTODO\n"); err == nil {
		t.Fatal("ValidateNote accepted a placeholder")
	}
}
