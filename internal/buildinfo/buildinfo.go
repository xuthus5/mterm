// Package buildinfo resolves static application build metadata for the About
// page, diagnostics copy and MCP server identification. It only depends on
// the Go standard library.
package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

const (
	AppName        = "mterm"
	defaultVer     = "dev"
	myGoModule     = "github.com/egoist/mygo"
	vcsRevision    = "vcs.revision"
	vcsTime        = "vcs.time"
	vcsModified    = "vcs.modified"
	shortCommitLen = 7
)

const (
	ChannelStable     = "stable"
	ChannelNightly    = "nightly"
	ChannelPrerelease = "prerelease"
	ChannelDev        = "dev"
)

// Input supplies build-time overrides from ldflags and the packaging tool.
type Input struct {
	Version         string
	PackagedVersion string
	Commit          string
	BuildDate       string
}

// Info is the immutable build metadata shown by the application.
type Info struct {
	Version     string
	Channel     string
	Commit      string
	BuildDate   string
	Dirty       bool
	GoVersion   string
	MyGoVersion string
	Platform    string
	Arch        string
}

// Resolve reads runtime and VCS build information from the current binary.
func Resolve(in Input) Info {
	bi, _ := debug.ReadBuildInfo()
	return resolve(in, bi)
}

func resolve(in Input, bi *debug.BuildInfo) Info {
	info := Info{
		Version:   resolveVersion(in.Version, in.PackagedVersion),
		Commit:    strings.TrimSpace(in.Commit),
		BuildDate: strings.TrimSpace(in.BuildDate),
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
	info.Channel = ChannelOf(info.Version)
	if bi == nil {
		return info
	}
	for _, setting := range bi.Settings {
		switch setting.Key {
		case vcsRevision:
			if info.Commit == "" {
				info.Commit = strings.TrimSpace(setting.Value)
			}
		case vcsTime:
			if info.BuildDate == "" {
				info.BuildDate = strings.TrimSpace(setting.Value)
			}
		case vcsModified:
			info.Dirty = strings.EqualFold(strings.TrimSpace(setting.Value), "true")
		}
	}
	for _, dep := range bi.Deps {
		if dep == nil || dep.Path != myGoModule {
			continue
		}
		version := strings.TrimSpace(dep.Version)
		if dep.Replace != nil && strings.TrimSpace(dep.Replace.Version) != "" {
			version = strings.TrimSpace(dep.Replace.Version)
		}
		info.MyGoVersion = version
		break
	}
	return info
}

func resolveVersion(explicit, packaged string) string {
	explicit = strings.TrimSpace(explicit)
	packaged = strings.TrimSpace(packaged)
	if explicit != "" && !strings.EqualFold(explicit, defaultVer) {
		return explicit
	}
	if packaged != "" {
		return packaged
	}
	return defaultVer
}

// ChannelOf derives a release channel from a version string.
func ChannelOf(version string) string {
	v := strings.ToLower(strings.TrimSpace(version))
	switch {
	case v == "" || v == defaultVer:
		return ChannelDev
	case strings.Contains(v, "-nightly.") || strings.HasSuffix(v, "-nightly"):
		return ChannelNightly
	case strings.Contains(v, "-"):
		return ChannelPrerelease
	default:
		return ChannelStable
	}
}

// ShortCommit returns a compact commit identifier.
func (i Info) ShortCommit() string {
	commit := strings.TrimSpace(i.Commit)
	if len(commit) > shortCommitLen {
		return commit[:shortCommitLen]
	}
	return commit
}

// DisplayVersion returns the version with a leading v for released builds.
func (i Info) DisplayVersion() string {
	version := strings.TrimSpace(i.Version)
	if version == "" {
		version = defaultVer
	}
	if strings.EqualFold(version, defaultVer) || strings.HasPrefix(strings.ToLower(version), "v") {
		return version
	}
	return "v" + version
}

// Diagnostics formats a plain-text summary suitable for bug reports. It never
// includes local paths, configuration, credentials or tokens.
func (i Info) Diagnostics(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = AppName
	}
	var b strings.Builder
	channel := i.Channel
	if channel == "" {
		channel = ChannelOf(i.Version)
	}
	fmt.Fprintf(&b, "%s %s (%s)\n", name, i.Version, channel)
	if commit := i.ShortCommit(); commit != "" {
		if i.Dirty {
			commit += "-dirty"
		}
		fmt.Fprintf(&b, "commit: %s\n", commit)
	}
	if i.BuildDate != "" {
		fmt.Fprintf(&b, "build: %s\n", i.BuildDate)
	}
	if i.GoVersion != "" {
		fmt.Fprintf(&b, "go: %s\n", i.GoVersion)
	}
	if i.MyGoVersion != "" {
		fmt.Fprintf(&b, "mygo: %s\n", i.MyGoVersion)
	}
	if i.Platform != "" {
		platform := i.Platform
		if i.Arch != "" {
			platform += "/" + i.Arch
		}
		fmt.Fprintf(&b, "platform: %s\n", platform)
	}
	return strings.TrimRight(b.String(), "\n")
}
