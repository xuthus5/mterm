// Package releasenotes builds the release asset catalog, manifest and
// Markdown release notes for mterm's GitHub releases.
package releasenotes

const (
	CategoryWindows  = "Windows"
	CategoryLinux    = "Linux"
	CategoryMacOS    = "macOS"
	CategoryMetadata = "校验与元数据"
	CategoryOther    = "其他"
)

const (
	KindWindowsInstaller = "Windows 安装包"
	KindWindowsPortable  = "Windows 便携包"
	KindLinuxDeb         = "Debian / Ubuntu 包"
	KindLinuxRPM         = "Fedora / RHEL 包"
	KindLinuxArchive     = "Linux 通用归档"
	KindMacOSDMG         = "macOS 磁盘镜像"
	KindMacOSAppZip      = "macOS 应用包"
	KindChecksums        = "SHA-256 校验文件"
	KindManifest         = "发布清单"
	KindOther            = "其他文件"
)

// Asset is one downloadable release file.
type Asset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"downloadUrl"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Category    string `json:"category"`
	Platform    string `json:"platform"`
	Arch        string `json:"arch"`
	Kind        string `json:"kind"`
	Recommended bool   `json:"recommended"`
}

// Manifest is the machine-readable summary attached to each release.
type Manifest struct {
	SchemaVersion int     `json:"schemaVersion"`
	Name          string  `json:"name"`
	Version       string  `json:"version"`
	ReleaseTag    string  `json:"releaseTag"`
	Repository    string  `json:"repository"`
	Channel       string  `json:"channel"`
	Commit        string  `json:"commit"`
	PublishedAt   string  `json:"publishedAt"`
	Assets        []Asset `json:"assets"`
}

// ManifestOptions configures WriteManifest.
type ManifestOptions struct {
	Version     string
	ReleaseTag  string
	Repository  string
	Channel     string
	Commit      string
	PublishedAt string
}

// RenderOptions configures Render.
type RenderOptions struct {
	Version    string
	Tag        string
	Repository string
	Channel    string
	Commit     string
	Published  string
	Changelog  string
}
