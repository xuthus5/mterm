package app

import (
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/buildinfo"
	"mterm/internal/domain/security"
)

const (
	settingsAboutTab = 8

	aboutRepoURL     = "https://github.com/xuthus5/mterm"
	aboutIssuesURL   = aboutRepoURL + "/issues"
	aboutReleasesURL = aboutRepoURL + "/releases"
	aboutDocsURL     = aboutRepoURL + "/tree/main/docs"
	aboutLicenseURL  = aboutRepoURL + "/blob/main/LICENSE"
	aboutLicenseName = "MIT"
)

var (
	aboutIconOnce sync.Once
	aboutIconSrc  ui.ImageSource
)

func aboutAppIconSource() ui.ImageSource {
	aboutIconOnce.Do(func() {
		src, err := ui.DecodeImage(appIconPNG())
		if err == nil {
			aboutIconSrc = src
		}
	})
	return aboutIconSrc
}

func (a *app) aboutBuildInfo() buildinfo.Info {
	info := a.buildInfo
	fallback := buildinfo.Resolve(buildinfo.Input{})
	if strings.TrimSpace(info.Version) == "" {
		info.Version = fallback.Version
	}
	if strings.TrimSpace(info.Channel) == "" {
		info.Channel = buildinfo.ChannelOf(info.Version)
	}
	if strings.TrimSpace(info.GoVersion) == "" {
		info.GoVersion = fallback.GoVersion
	}
	if strings.TrimSpace(info.Platform) == "" {
		info.Platform = fallback.Platform
	}
	if strings.TrimSpace(info.Arch) == "" {
		info.Arch = fallback.Arch
	}
	return info
}

func aboutChannelLabel(channel string) string {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case buildinfo.ChannelStable:
		return uiT1142
	case buildinfo.ChannelNightly:
		return uiT1143
	case buildinfo.ChannelPrerelease:
		return uiT1144
	default:
		return uiT1145
	}
}

func aboutChannelColor(channel string) s.Color {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case buildinfo.ChannelStable:
		return s.Palette.Success
	case buildinfo.ChannelNightly:
		return s.Palette.Warning
	case buildinfo.ChannelPrerelease:
		return s.Palette.Accent
	default:
		return s.Palette.TextMuted
	}
}

func aboutPlatformLabel(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "linux":
		return "Linux"
	case "windows":
		return "Windows"
	case "darwin":
		return "macOS"
	default:
		return strings.TrimSpace(platform)
	}
}

func aboutBuildTime(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return uiT1146, uiT1146
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw, raw
	}
	return parsed.Local().Format("2006-01-02 15:04"), parsed.UTC().Format(time.RFC3339)
}

func aboutCommitDisplay(info buildinfo.Info) (string, string) {
	short := info.ShortCommit()
	if short == "" {
		return uiT1146, uiT1146
	}
	tooltip := strings.TrimSpace(info.Commit)
	display := short
	if info.Dirty {
		display += "-dirty"
		tooltip += " (" + uiT1147 + ")"
	}
	return display, tooltip
}

func aboutMyGoDisplay(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return uiT1146
	}
	return "MyGo " + version
}

func aboutPlatformDisplay(info buildinfo.Info) string {
	platform := aboutPlatformLabel(info.Platform)
	arch := strings.TrimSpace(info.Arch)
	switch {
	case platform == "" && arch == "":
		return uiT1146
	case arch == "":
		return platform
	case platform == "":
		return arch
	default:
		return platform + " / " + arch
	}
}

func aboutActionButton(visible, accessible string, fn func()) {
	if strings.TrimSpace(accessible) == "" {
		accessible = visible
	}
	ui.Button(visible).Label(accessible).Tooltip(accessible).Style(s.Of(
		s.Height(30), s.Padding(0, 12), s.Radius(6), s.FontSize(12), s.NoShrink(true),
		s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
		s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)).OnClick(fn)
}

func aboutValueControl(text, tooltip string, monoFont bool) {
	if strings.TrimSpace(tooltip) == "" {
		tooltip = text
	}
	attrs := []s.Attr{s.TextColor(s.Palette.Text), s.MaxWidth(360)}
	if monoFont {
		attrs = append(attrs, mono, s.FontSize(11))
	} else {
		attrs = append(attrs, s.FontSize(12))
	}
	ui.Text(text).Tooltip(tooltip).Style(listCellStyle(attrs...)).TooltipTruncated()
}

func (a *app) copyAboutBuildInfo() {
	info := a.aboutBuildInfo()
	a.writeClipboard(info.Diagnostics(buildinfo.AppName))
	a.toast(uiT1124)
}

func (a *app) openAboutURL(raw string) {
	target, err := security.HTTPURL(raw)
	if err != nil || !strings.HasPrefix(strings.ToLower(target), "https://") {
		a.toast(uiT1157)
		return
	}
	if a.openURL != nil {
		a.openURL(target)
		return
	}
	if c := ui.Current(); c != nil {
		c.OpenURL(target)
	}
}

func (a *app) toast(text string) {
	if a != nil && a.showToast != nil {
		a.showToast(text)
		return
	}
	ui.Current().Toast(text)
}

func (a *app) aboutAppIcon() {
	if src := aboutAppIconSource(); src != nil {
		ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).
			Style(s.Width(64), s.Height(64), s.NoShrink(true), s.Radius(14),
				s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong))
		return
	}
	ui.Box().Style(s.Width(64), s.Height(64), s.NoShrink(true), s.Radius(14),
		s.Background(s.Palette.SurfaceHover), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(iconTerminal).Style(iconStyle(28), s.TextColor(s.Palette.Accent))
	})
}

func (a *app) aboutHero(info buildinfo.Info) {
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(16), s.Width(s.Fill),
		s.Padding(16), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Radius(12), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: a.appTokens().ShadowSoft})).Children(func() {
		a.aboutAppIcon()
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Text("mterm").Style(s.Of(s.FontSize(20), s.FontWeight(s.Semibold)))
				ui.Badge(info.DisplayVersion()).Style(s.Of(s.FontSize(10), s.Padding(1, 6), mono,
					s.TextColor(s.Palette.Accent), s.NoShrink(true)))
				ui.Badge(aboutChannelLabel(info.Channel)).Style(s.Of(s.FontSize(10), s.Padding(1, 6),
					s.TextColor(aboutChannelColor(info.Channel)), s.NoShrink(true)))
			})
			ui.Text(uiT1122).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				aboutActionButton(uiT1123, uiT1123, a.copyAboutBuildInfo)
				aboutActionButton(uiT1126, uiT1126, func() { a.openAboutURL(aboutRepoURL) })
			})
		})
	})
}

func (a *app) aboutCard(rows ...func()) {
	ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.Surface), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: a.appTokens().ShadowSoft})).Children(func() {
		for i, row := range rows {
			if i > 0 {
				ui.Divider()
			}
			row()
		}
	})
}

func (a *app) aboutLinkRow(label, url, buttonLabel, accessibleLabel string) {
	display := strings.TrimPrefix(strings.TrimPrefix(url, "https://"), "http://")
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Gap(16), s.Padding(12, 16)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(label).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium)))
			ui.Text(display).Tooltip(url).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0),
				mono, s.FontSize(11), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
		})
		ui.Box().Style(s.NoShrink(true)).Children(func() {
			aboutActionButton(buttonLabel, accessibleLabel, func() { a.openAboutURL(url) })
		})
	})
}

func (a *app) aboutLicenseRow() {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Gap(16), s.Padding(12, 16)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(uiT1132).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium)))
			ui.Text(aboutLicenseName).Style(s.Of(mono, s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
		})
		ui.Box().Style(s.NoShrink(true)).Children(func() {
			aboutActionButton(uiT1133, uiT1156, func() { a.openAboutURL(aboutLicenseURL) })
		})
	})
}

func aboutSectionTitle(title string) {
	ui.Text(title).Style(s.Of(s.FontSize(13), s.FontWeight(s.Semibold)))
}

func (a *app) aboutProjectSection() {
	aboutSectionTitle(uiT1127)
	a.aboutCard(
		func() { a.aboutLinkRow(uiT1128, aboutRepoURL, uiT192, uiT1126) },
		func() { a.aboutLinkRow(uiT1129, aboutIssuesURL, uiT192, uiT1153) },
		func() { a.aboutLinkRow(uiT1130, aboutReleasesURL, uiT192, uiT1154) },
		func() { a.aboutLinkRow(uiT1131, aboutDocsURL, uiT192, uiT1155) },
		func() { a.aboutLicenseRow() },
	)
}

func (a *app) aboutBuildSection(info buildinfo.Info) {
	commit, commitTooltip := aboutCommitDisplay(info)
	buildTime, buildTimeTooltip := aboutBuildTime(info.BuildDate)
	a.settingsSection(uiT1134, "",
		settingsRowView{
			label: uiT1135,
			control: func() {
				aboutValueControl(info.DisplayVersion(), info.Version, true)
			},
		},
		settingsRowView{
			label: uiT1136,
			control: func() {
				aboutValueControl(aboutChannelLabel(info.Channel), info.Channel, false)
			},
		},
		settingsRowView{
			label: uiT1137,
			control: func() {
				aboutValueControl(commit, commitTooltip, true)
			},
		},
		settingsRowView{
			label: uiT1138,
			control: func() {
				aboutValueControl(buildTime, buildTimeTooltip, true)
			},
		},
		settingsRowView{
			label: uiT1139,
			control: func() {
				value := strings.TrimSpace(info.GoVersion)
				if value == "" {
					value = uiT1146
				}
				aboutValueControl(value, value, true)
			},
		},
		settingsRowView{
			label: uiT1140,
			control: func() {
				value := aboutMyGoDisplay(info.MyGoVersion)
				aboutValueControl(value, value, true)
			},
		},
		settingsRowView{
			label: uiT1141,
			control: func() {
				value := aboutPlatformDisplay(info)
				aboutValueControl(value, value, true)
			},
		},
	)()
}

func (a *app) settingsAboutPage() {
	info := a.aboutBuildInfo()
	settingsPageHeader(uiT1120, uiT1121)()
	a.aboutHero(info)
	a.aboutProjectSection()
	a.aboutBuildSection(info)
	a.settingsSection(uiT1148, uiT1151,
		settingsRowView{
			label: uiT1149,
			control: func() {
				aboutValueControl(uiT1150, uiT1150, false)
			},
		},
	)()
	ui.Text(uiT1152).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
}
