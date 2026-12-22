package releasenotes

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Render produces the Markdown body for a stable or nightly GitHub Release.
func Render(assets []Asset, opts RenderOptions) (string, error) {
	if err := ValidateCatalog(assets); err != nil {
		return "", err
	}
	channel := strings.ToLower(strings.TrimSpace(opts.Channel))
	if channel == "" {
		channel = "stable"
	}
	if err := ValidateRequired(assets, channel); err != nil {
		return "", err
	}
	repository := strings.Trim(strings.TrimSpace(opts.Repository), "/")
	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = strings.TrimPrefix(strings.TrimSpace(opts.Tag), "v")
	}
	if version == "" {
		return "", fmt.Errorf("release version is empty")
	}
	titleVersion := version
	if channel == "nightly" {
		titleVersion = strings.TrimPrefix(titleVersion, "v")
	} else if !strings.HasPrefix(titleVersion, "v") {
		titleVersion = "v" + titleVersion
	}
	prerelease := channel != "nightly" && strings.Contains(strings.TrimPrefix(version, "v"), "-")
	status := "正式版本"
	if prerelease {
		status = "预发布版本"
	}
	if channel == "nightly" {
		status = "Nightly 自动构建"
	}
	channelLabel := "Stable"
	if channel == "nightly" {
		channelLabel = "Nightly"
	}
	commit := strings.TrimSpace(opts.Commit)
	shortCommit := shortValue(commit, "unknown")
	if len(shortCommit) > 12 {
		shortCommit = shortCommit[:12]
	}
	checksumName := AggregateChecksumName(version)
	repoURL := ""
	if repository != "" {
		repoURL = "https://github.com/" + repository
	}

	var out strings.Builder
	fmt.Fprintf(&out, "# mterm %s\n\n", titleVersion)
	fmt.Fprintf(&out, "> 发布日期：%s · 提交：`%s` · 发布通道：%s · %s\n\n",
		formatReleaseDate(opts.Published), shortCommit, channelLabel, status)
	if channel == "nightly" {
		out.WriteString("> [!WARNING]\n")
		out.WriteString("> 这是自动构建的 nightly 版本，可能包含未完成或尚未验证的改动。\n")
		out.WriteString("> 每次构建都会重写本 Release；不建议用于生产环境。\n\n")
	}

	out.WriteString("## 快速下载\n\n")
	out.WriteString("| 使用场景 | 平台 | 推荐产物 | 大小 | SHA-256 | 下载 |\n")
	out.WriteString("|---|---|---|---|---|---|\n")
	for _, asset := range quickPicks(assets) {
		fmt.Fprintf(&out, "| %s | %s %s | `%s` | %s | `%s` | [下载](%s) |\n",
			quickScenario(asset), asset.Platform, asset.Arch, asset.Name,
			humanSize(asset.Size), shortSHA(asset.SHA256), asset.DownloadURL)
	}
	out.WriteString("\n")

	out.WriteString("## 本次更新\n\n")
	changelog := strings.TrimSpace(opts.Changelog)
	if changelog != "" {
		out.WriteString(changelog)
		out.WriteString("\n\n")
	} else if channel == "nightly" {
		fmt.Fprintf(&out, "- 由 `main` 分支提交 `%s` 自动构建", shortCommit)
		if repoURL != "" && commit != "" {
			fmt.Fprintf(&out, "（[查看提交](%s/commit/%s)）", repoURL, commit)
		}
		out.WriteString("。\n- 本次构建的 Release 记录为全新创建，包含本表列出的最新产物。\n\n")
	} else {
		out.WriteString("_本次发布没有提供额外的变更说明。_\n\n")
	}

	out.WriteString("## 全部下载\n\n")
	for _, category := range []string{CategoryWindows, CategoryLinux, CategoryMacOS, CategoryMetadata, CategoryOther} {
		group := assetsInCategory(assets, category)
		if len(group) == 0 {
			continue
		}
		fmt.Fprintf(&out, "### %s\n\n", category)
		out.WriteString("| 产物 | 平台 / 架构 | 类型 | 大小 | SHA-256 | 下载 |\n")
		out.WriteString("|---|---|---|---|---|---|\n")
		for _, asset := range group {
			fmt.Fprintf(&out, "| `%s` | %s / %s | %s | %s | `%s` | [下载](%s) |\n",
				asset.Name, asset.Platform, asset.Arch, asset.Kind, humanSize(asset.Size),
				shortSHA(asset.SHA256), asset.DownloadURL)
		}
		out.WriteString("\n")
	}

	out.WriteString("<details>\n<summary>查看完整 SHA-256</summary>\n\n")
	out.WriteString("| 产物 | SHA-256 |\n|---|---|\n")
	for _, asset := range assets {
		fmt.Fprintf(&out, "| `%s` | `%s` |\n", asset.Name, asset.SHA256)
	}
	out.WriteString("\n</details>\n\n")

	winSetup := assetName(assets, KindWindowsInstaller, "amd64")
	winPortable := assetName(assets, KindWindowsPortable, "amd64")
	linuxDeb := assetName(assets, KindLinuxDeb, "amd64")
	linuxRPM := assetName(assets, KindLinuxRPM, "amd64")
	linuxTar := assetName(assets, KindLinuxArchive, "amd64")
	macDMG := assetName(assets, KindMacOSDMG, "arm64")
	macZip := assetName(assets, KindMacOSAppZip, "arm64")

	out.WriteString("## 安装与升级\n\n")
	out.WriteString("### Windows\n\n")
	fmt.Fprintf(&out, "- 安装版：运行 `%s`，按向导完成安装；安装包已包含 Ghostty 终端运行库。\n", winSetup)
	fmt.Fprintf(&out, "- 便携版：解压 `%s` 后直接运行 `mterm.exe`。\n", winPortable)
	out.WriteString("- 表格中的 arm64 产物适用于 Windows on Arm；其余步骤相同。\n\n")
	out.WriteString("### Debian / Ubuntu\n\n")
	out.WriteString("```bash\n")
	fmt.Fprintf(&out, "sudo apt install ./%s\n", linuxDeb)
	out.WriteString("```\n\n")
	out.WriteString("### Fedora / RHEL\n\n")
	out.WriteString("```bash\n")
	fmt.Fprintf(&out, "sudo rpm -Uvh ./%s\n", linuxRPM)
	out.WriteString("```\n\n")
	out.WriteString("### Linux 通用归档\n\n")
	out.WriteString("```bash\n")
	fmt.Fprintf(&out, "tar -xzf %s\n", linuxTar)
	out.WriteString("./mterm\n")
	out.WriteString("```\n\n")
	out.WriteString("### macOS\n\n")
	fmt.Fprintf(&out, "- 打开 `%s`，将 `mterm.app` 拖入 Applications。\n", macDMG)
	fmt.Fprintf(&out, "- 也可以解压 `%s` 后手动移动 `mterm.app`。\n", macZip)
	out.WriteString("- 表格中的 amd64 产物适用于 Intel Mac，arm64 适用于 Apple Silicon。\n\n")

	out.WriteString("## 校验下载\n\n")
	fmt.Fprintf(&out, "下载 `%s` 与所需产物到同一目录，然后执行：\n\n", checksumName)
	out.WriteString("```bash\n")
	fmt.Fprintf(&out, "sha256sum -c %s\n", checksumName)
	out.WriteString("```\n\n")
	out.WriteString("macOS 可使用 `shasum -a 256 -c`，Windows PowerShell 可使用 `Get-FileHash -Algorithm SHA256` 对照上表校验。\n")
	out.WriteString("每个平台目录还附带独立的 `-SHA256SUMS` 文件；`mterm-manifest.json` 记录版本、提交和各产物 SHA-256。\n\n")

	out.WriteString("## 系统要求\n\n")
	out.WriteString("- Windows 10/11（amd64 或 arm64）。\n")
	out.WriteString("- macOS 13 或更高版本（Intel / Apple Silicon）。\n")
	out.WriteString("- Linux 需要 GTK 4.14+ 与 glibc，提供 amd64 / arm64 产物；Ghostty 终端运行库随包提供。\n\n")
	out.WriteString("## 已知限制\n\n")
	out.WriteString("- Windows 安装包当前未进行代码签名，SmartScreen 可能显示未知发布者提示。\n")
	out.WriteString("- macOS 应用当前未签名、未公证，首次启动可能需要在系统设置中允许打开。\n")
	if channel == "nightly" {
		out.WriteString("- Nightly 产物不提供长期支持，数据格式和功能均可能变化。\n")
	}
	if repoURL != "" {
		out.WriteString("\n## 项目与反馈\n\n")
		fmt.Fprintf(&out, "- 代码仓库：%s\n", repoURL)
		fmt.Fprintf(&out, "- 问题反馈：%s/issues\n", repoURL)
		fmt.Fprintf(&out, "- 使用文档：%s/blob/main/README.md\n", repoURL)
	}

	note := out.String()
	if err := ValidateNote(note); err != nil {
		return "", err
	}
	return note, nil
}

func quickPicks(assets []Asset) []Asset {
	picks := make([]Asset, 0, len(assets))
	for _, asset := range assets {
		if asset.Recommended && asset.Category != CategoryMetadata {
			picks = append(picks, asset)
		}
	}
	return picks
}

func quickScenario(asset Asset) string {
	switch asset.Kind {
	case KindWindowsInstaller:
		return "Windows 安装版"
	case KindWindowsPortable:
		return "Windows 绿色版"
	case KindLinuxDeb:
		return "Debian / Ubuntu"
	case KindLinuxRPM:
		return "Fedora / RHEL"
	case KindLinuxArchive:
		return "Linux 通用归档"
	case KindMacOSDMG:
		return "macOS 磁盘镜像"
	case KindMacOSAppZip:
		return "macOS 应用包"
	default:
		return "其他"
	}
}

func assetsInCategory(assets []Asset, category string) []Asset {
	result := make([]Asset, 0)
	for _, asset := range assets {
		if asset.Category == category {
			result = append(result, asset)
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

func assetName(assets []Asset, kind, arch string) string {
	for _, asset := range assets {
		if asset.Kind == kind && asset.Arch == arch {
			return asset.Name
		}
	}
	for _, asset := range assets {
		if asset.Kind == kind {
			return asset.Name
		}
	}
	return "mterm-" + strings.ToLower(kind)
}

func humanSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for value := size / unit; value >= unit; value /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(size)/float64(div), "KMGTPE"[exp])
}

func shortSHA(value string) string {
	if len(value) > 12 {
		return value[:12]
	}
	return value
}

func shortValue(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func formatReleaseDate(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Now().UTC().Format("2006-01-02")
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.UTC().Format("2006-01-02")
	}
	return value
}
