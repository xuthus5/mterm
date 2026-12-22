package releasenotes

import (
	"path/filepath"
	"regexp"
	"strings"
)

var platformArchPattern = regexp.MustCompile(`-(windows|linux|darwin)-(amd64|arm64)(?:-|\.|$)`)

// ClassifyAsset identifies an mterm release asset by its file name.
func ClassifyAsset(name string) Asset {
	base := filepath.Base(name)
	lower := strings.ToLower(base)
	asset := Asset{
		Name:     base,
		Category: CategoryOther,
		Platform: "Unknown",
		Arch:     "any",
		Kind:     KindOther,
	}
	if lower == "mterm-manifest.json" {
		asset.Category, asset.Platform, asset.Kind = CategoryMetadata, "Any", KindManifest
		return asset
	}
	match := platformArchPattern.FindStringSubmatch(lower)
	if strings.HasSuffix(lower, "-sha256sums") {
		asset.Category, asset.Kind, asset.Platform = CategoryMetadata, KindChecksums, "Any"
		if len(match) == 3 {
			asset.Platform, asset.Arch = platformDisplay(match[1]), match[2]
		}
		return asset
	}
	if len(match) != 3 {
		return asset
	}
	platform, arch := match[1], match[2]
	asset.Arch = arch
	switch platform {
	case "windows":
		asset.Category, asset.Platform = CategoryWindows, "Windows"
		switch {
		case strings.HasSuffix(lower, "-setup.exe"):
			asset.Kind, asset.Recommended = KindWindowsInstaller, true
		case strings.HasSuffix(lower, "-portable.zip"):
			asset.Kind, asset.Recommended = KindWindowsPortable, true
		default:
			asset.Category, asset.Kind = CategoryOther, KindOther
		}
	case "linux":
		asset.Category, asset.Platform = CategoryLinux, "Linux"
		switch {
		case strings.HasSuffix(lower, ".deb"):
			asset.Kind, asset.Recommended = KindLinuxDeb, true
		case strings.HasSuffix(lower, ".rpm"):
			asset.Kind, asset.Recommended = KindLinuxRPM, true
		case strings.HasSuffix(lower, ".tar.gz"):
			asset.Kind, asset.Recommended = KindLinuxArchive, true
		default:
			asset.Category, asset.Kind = CategoryOther, KindOther
		}
	case "darwin":
		asset.Category, asset.Platform = CategoryMacOS, "macOS"
		switch {
		case strings.HasSuffix(lower, ".dmg"):
			asset.Kind, asset.Recommended = KindMacOSDMG, true
		case strings.HasSuffix(lower, ".app.zip"):
			asset.Kind, asset.Recommended = KindMacOSAppZip, true
		default:
			asset.Category, asset.Kind = CategoryOther, KindOther
		}
	}
	return asset
}

func platformDisplay(platform string) string {
	switch platform {
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "darwin":
		return "macOS"
	default:
		return "Unknown"
	}
}

func categoryRank(category string) int {
	switch category {
	case CategoryWindows:
		return 0
	case CategoryLinux:
		return 1
	case CategoryMacOS:
		return 2
	case CategoryMetadata:
		return 3
	default:
		return 4
	}
}

func kindRank(kind string) int {
	switch kind {
	case KindWindowsInstaller, KindLinuxDeb, KindMacOSDMG, KindChecksums:
		return 0
	case KindWindowsPortable, KindLinuxRPM, KindMacOSAppZip, KindManifest:
		return 1
	case KindLinuxArchive:
		return 2
	default:
		return 3
	}
}

func archRank(arch string) int {
	switch arch {
	case "amd64":
		return 0
	case "arm64":
		return 1
	default:
		return 2
	}
}
