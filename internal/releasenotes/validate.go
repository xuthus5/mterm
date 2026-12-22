package releasenotes

import (
	"fmt"
	"strings"
)

// ValidateCatalog checks the invariants every asset entry must satisfy.
func ValidateCatalog(assets []Asset) error {
	seen := make(map[string]struct{}, len(assets))
	for _, asset := range assets {
		if asset.Name == "" {
			return fmt.Errorf("release asset has no name")
		}
		if _, ok := seen[asset.Name]; ok {
			return fmt.Errorf("release contains duplicate asset %s", asset.Name)
		}
		seen[asset.Name] = struct{}{}
		if asset.Size <= 0 {
			return fmt.Errorf("release asset %s is empty", asset.Name)
		}
		if len(asset.SHA256) != 64 {
			return fmt.Errorf("release asset %s has an invalid SHA-256", asset.Name)
		}
		if !strings.HasPrefix(asset.DownloadURL, "https://") {
			return fmt.Errorf("release asset %s has an insecure or empty download URL", asset.Name)
		}
	}
	return nil
}

// ValidateRequired checks that every supported platform, architecture and
// package kind is present in the release.
func ValidateRequired(assets []Asset, channel string) error {
	if channel != "stable" && channel != "nightly" {
		return fmt.Errorf("unsupported release channel %q", channel)
	}
	required := []struct {
		category, platform, arch, kind string
	}{
		{CategoryWindows, "Windows", "amd64", KindWindowsInstaller},
		{CategoryWindows, "Windows", "amd64", KindWindowsPortable},
		{CategoryWindows, "Windows", "arm64", KindWindowsInstaller},
		{CategoryWindows, "Windows", "arm64", KindWindowsPortable},
		{CategoryLinux, "Linux", "amd64", KindLinuxDeb},
		{CategoryLinux, "Linux", "amd64", KindLinuxRPM},
		{CategoryLinux, "Linux", "amd64", KindLinuxArchive},
		{CategoryLinux, "Linux", "arm64", KindLinuxDeb},
		{CategoryLinux, "Linux", "arm64", KindLinuxRPM},
		{CategoryLinux, "Linux", "arm64", KindLinuxArchive},
		{CategoryMacOS, "macOS", "amd64", KindMacOSDMG},
		{CategoryMacOS, "macOS", "amd64", KindMacOSAppZip},
		{CategoryMacOS, "macOS", "arm64", KindMacOSDMG},
		{CategoryMacOS, "macOS", "arm64", KindMacOSAppZip},
	}
	seen := make(map[string]bool, len(required))
	for _, asset := range assets {
		seen[asset.Category+"\x00"+asset.Platform+"\x00"+asset.Arch+"\x00"+asset.Kind] = true
	}
	for _, item := range required {
		key := item.category + "\x00" + item.platform + "\x00" + item.arch + "\x00" + item.kind
		if !seen[key] {
			return fmt.Errorf("%s release is missing required asset: %s %s %s", channel, item.platform, item.arch, item.kind)
		}
	}
	return nil
}

// ValidateNote rejects incomplete notes and broken Markdown tables.
func ValidateNote(note string) error {
	required := []string{
		"## 快速下载",
		"## 本次更新",
		"## 全部下载",
		"## 安装与升级",
		"## 校验下载",
		"## 系统要求",
		"## 已知限制",
		"查看完整 SHA-256",
	}
	for _, section := range required {
		if !strings.Contains(note, section) {
			return fmt.Errorf("release note is missing section %q", section)
		}
	}
	for _, placeholder := range []string{"undefined", "{{", "TBD", "TODO", "<nil>"} {
		if strings.Contains(note, placeholder) {
			return fmt.Errorf("release note contains placeholder %q", placeholder)
		}
	}
	for index, line := range strings.Split(note, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			continue
		}
		if strings.Contains(trimmed, "|  |") || strings.HasSuffix(trimmed, "| |") {
			return fmt.Errorf("release note contains an empty table cell on line %d", index+1)
		}
	}
	return nil
}
