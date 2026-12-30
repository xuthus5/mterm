package app

import (
	"bytes"
	"fmt"
	"image/png"
	"sort"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

type pluginTypography struct {
	family  string
	body    float32
	control float32
	title   float32
	heading float32
	meta    float32
}

func (a *app) pluginTypography() pluginTypography {
	family, size := a.applicationFont()
	body := size
	return pluginTypography{
		family: family, body: body, control: body, title: body + 3, heading: body + 1,
		meta: max(body-1, float32(8)),
	}
}

func (typ pluginTypography) style(size float32, attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+2)
	all = append(all, s.Font(typ.family), s.FontSize(size))
	all = append(all, attrs...)
	return s.Of(all...)
}

func (a *app) pluginCenterWindowView() {
	ui.Shortcut(0, ui.KeyEscape, a.pluginCenterEscape)
	ui.Watch(a.plugins.proxyInput.Get, func(value, _ string) {
		if a.plugins == nil {
			return
		}
		a.plugins.proxyDirty.Set(value != a.plugins.centerSettings.Peek().ProxyURL)
	})
	ui.Dynamic(func() {
		a.appTheme.Get()
		a.dark.Get()
		a.appFontFamily.Get()
		a.appFontSize.Get()
		a.applyTheme()
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
		s.TextColor(s.Palette.Text), a.reactiveApplicationFontStyle()).Children(func() {
		a.pluginCenterTitleBar()
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Grow(1), s.MinHeight(0),
			s.Padding(18), s.Gap(18)).Children(func() {
			a.pluginCenterSidebar()
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Gap(10)).Children(func() {
				a.pluginCenterBanner()
				ui.Dynamic(func() {
					a.plugins.tab.Get()
					a.plugins.revision.Get()
					switch a.plugins.tab.Get() {
					case 0:
						a.pluginMarketPage()
					case 1:
						a.pluginInstalledPage()
					case 2:
						a.pluginUpdatesPage()
					default:
						a.pluginCenterSettingsPage()
					}
				})
			})
		})
	})
	a.pluginCenterDialogs()
}

func (a *app) pluginCenterEscape() {
	if a == nil || a.plugins == nil {
		return
	}
	switch {
	case a.plugins.installDialog.Peek() != nil:
		a.plugins.installDialog.Set(nil)
	case a.plugins.importDialog.Peek() != nil:
		a.plugins.importDialog.Set(nil)
	case a.plugins.updateDialog.Peek() != nil:
		a.plugins.updateDialog.Set(nil)
	case a.plugins.uninstallDialog.Peek() != nil:
		a.plugins.uninstallDialog.Set(nil)
	case a.plugins.configDialog.Peek() != nil:
		a.plugins.configDialog.Set(nil)
	case a.plugins.logsDialog.Peek() != nil:
		a.plugins.logsDialog.Set(nil)
	case a.plugins.sourceDialog.Peek() != nil:
		a.plugins.sourceDialog.Set(nil)
	default:
		a.closePluginCenter()
	}
}

func (a *app) pluginCenterTitleBar() {
	typ := a.pluginTypography()
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(48), s.Width(s.Fill),
		s.Padding(0, 16), s.NoShrink(true), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).DragWindow().Children(func() {
		ui.Icon(iconPlugins).Style(iconStyle(16), s.TextColor(s.Palette.Accent))
		ui.Text(uiPluginCenter).Style(typ.style(typ.title, s.FontWeight(s.Semibold), s.NoShrink(true)))
		ui.Dynamic(func() {
			busy := a.plugins.busy.Get()
			if busy == "" {
				return
			}
			ui.Spacer()
			ui.Text(busy).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
		})
		ui.Spacer()
		ui.Button("").Label(uiPluginClose).Tooltip(uiPluginClose).Style(s.Of(
			s.Width(28), s.Height(28), s.Padding(0), s.NoShrink(true), s.Radius(6),
			s.Align(s.Center), s.Justify(s.Center), s.Background(s.Transparent), s.BorderWidth(0),
			s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		)).OnClick(a.closePluginCenter).Children(func() {
			ui.Icon(iconX).Style(iconStyle(15))
		})
	})
}

func (a *app) pluginCenterSidebar() {
	typ := a.pluginTypography()
	ui.Column().Style(s.Width(220), s.Height(s.Fill), s.NoShrink(true), s.Gap(8), s.Padding(8),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
		ui.Dynamic(func() {
			a.plugins.tab.Get()
			a.plugins.statuses.Get()
			a.plugins.catalog.Get()
			a.plugins.updates.Get()
			a.plugins.revision.Get()
			labels := []string{uiPluginMarketTab, uiPluginInstalledTab, uiPluginUpdatesTab, uiPluginSettingsTab}
			counts := []int{
				len(a.plugins.catalog.Peek().Entries),
				len(a.plugins.statuses.Peek()),
				a.pluginUpdateAttentionCount(),
				0,
			}
			for i, label := range labels {
				i, label := i, label
				ui.Button("").Label(label).Tooltip(label).Style(s.Of(
					s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.Gap(8), s.NoShrink(true),
					s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Start), s.Radius(7),
					s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
					s.Checked(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text), s.FontWeight(s.Medium)),
				)).Checked(func() bool { return a.plugins.tab.Get() == i }).OnClick(func() {
					a.plugins.tab.Set(i)
					if i == 0 {
						a.refreshPluginCatalog()
					} else if i == 2 {
						a.refreshPluginStatuses()
					}
				}).Children(func() {
					ui.Text(label).Style(typ.style(typ.body, s.Grow(1), s.MinWidth(0)))
					if counts[i] > 0 {
						ui.Text(fmt.Sprint(counts[i])).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
					}
				})
			}
		})
		ui.Divider()
		ui.Dynamic(func() {
			catalog := a.plugins.catalog.Get()
			ui.Text(uiPluginSourcesTitle).Style(typ.style(typ.meta, s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
			if len(catalog.Sources) == 0 {
				ui.Text(uiPluginNoSources).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
			}
			for _, source := range catalog.Sources {
				source := source
				ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(4))).Children(func() {
					ui.Text(source.Name).Tooltip(source.Name + " · " + source.ID).Style(listGrowCellStyle(1, 0,
						typ.style(typ.meta, s.TextColor(s.Palette.Text)))).TooltipTruncated()
					if !source.Official {
						ui.Button("").Label(uiPluginRemoveSource).Tooltip(uiPluginRemoveSource).Style(s.Of(
							s.Width(22), s.Height(22), s.Padding(0), s.NoShrink(true), s.Radius(4),
							s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
						)).OnClick(func() { a.removePluginSource(source) }).Children(func() {
							ui.Icon(iconX).Style(iconStyle(12))
						})
					}
				})
			}
		})
		ui.Button(uiPluginAddSource).Label(uiPluginAddSource).Tooltip(uiPluginAddSource).Style(s.Of(
			s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(6), s.Background(s.Transparent),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.TextColor(s.Palette.Text),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
		)).OnClick(a.openPluginSourceDialog)
		ui.Spacer()
		ui.Button(uiPluginOfflineImport).Label(uiPluginOfflineImport).Tooltip(uiPluginOfflineImport).Style(s.Of(
			s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(6), s.Background(s.Transparent),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.TextColor(s.Palette.Text),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
		)).OnClick(a.openPluginImportDialog)
	})
}

func (a *app) pluginUpdateAttentionCount() int {
	count := 0
	for _, update := range a.plugins.updates.Peek() {
		if update.Available != "" || update.Error != "" {
			count++
		}
	}
	return count
}

func (a *app) pluginCenterBanner() {
	typ := a.pluginTypography()
	ui.Dynamic(func() {
		errText := a.plugins.err.Get()
		notice := a.plugins.notice.Get()
		busy := a.plugins.busy.Get()
		if busy != "" {
			pluginBanner(uiPluginActionRunning, s.Palette.Accent, iconRefresh, typ)
		}
		if errText != "" {
			pluginBanner(errText, s.Palette.Danger, iconInfo, typ)
		}
		if notice != "" {
			pluginBanner(notice, s.Palette.Success, iconInfo, typ)
		}
	})
}

func pluginBanner(text string, color s.Color, icon *ui.SVG, typ pluginTypography) {
	if strings.TrimSpace(text) == "" {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		s.Padding(8, 10), s.Radius(6), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(color)).Children(func() {
		ui.Icon(icon).Style(iconStyle(13), s.TextColor(color), s.NoShrink(true))
		ui.Text(text).Tooltip(text).Style(listGrowCellStyle(1, 0,
			typ.style(typ.meta, s.TextColor(color)))).TooltipTruncated()
	})
}

func (a *app) pluginMarketPage() {
	typ := a.pluginTypography()
	ui.Dynamic(func() {
		a.plugins.catalog.Get()
		a.plugins.search.Get()
		a.plugins.category.Get()
		a.plugins.source.Get()
		a.plugins.statuses.Get()
		a.plugins.revision.Get()
		catalog := a.plugins.catalog.Peek()
		entries := a.filteredPluginCatalog()
		categories := pluginCatalogCategories(catalog.Entries)
		sources := append([]string{"", "bundled"}, pluginSourceIDs(catalog.Sources)...)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(10), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.TextInput(a.plugins.search).Placeholder(uiPluginSearchPlaceholder).Label(uiPluginSearchLabel).
					Style(s.Width(220), s.Height(30))
				ui.SelectNamed(a.plugins.category, categories, func(value string) string {
					if value == "" {
						return uiPluginCategoryAll
					}
					return value
				}).Label(uiPluginCategoryLabel).Style(s.Width(130), s.Height(30))
				ui.SelectNamed(a.plugins.source, sources, a.pluginSourceOptionName).
					Label(uiPluginSourceFilterLabel).Style(s.Width(150), s.Height(30))
				ui.Spacer()
				ui.Button(uiT094).Label(uiT094).Tooltip(uiT094).Style(pluginOutlineButtonStyle()).OnClick(a.refreshPluginCatalog)
				ui.Button(uiPluginAddSource).Label(uiPluginAddSource).Tooltip(uiPluginAddSource).Style(pluginOutlineButtonStyle()).OnClick(a.openPluginSourceDialog)
			})
			for _, message := range catalog.Errors {
				pluginBanner(pluginErrorSummary("PLG-MARKET", message), s.Palette.Warning, iconInfo, typ)
			}
			if len(catalog.Sources) == 0 {
				pluginBanner(uiPluginNoMarketSources, s.Palette.TextMuted, iconInfo, typ)
			}
			if len(entries) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					ui.Icon(iconPlugins).Style(iconStyle(32), s.TextColor(s.Palette.TextMuted))
					ui.Text(uiPluginNoMarketSources).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
					ui.Button(uiPluginOfflineImport).Label(uiPluginOfflineImport).OnClick(a.openPluginImportDialog)
				})
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Direction(s.Horizontal), s.Gap(12)).Children(func() {
				ui.ScrollView().Style(s.Width(330), s.NoShrink(true), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						for _, entry := range entries {
							entry := entry
							a.pluginMarketCard(entry)
						}
					})
				})
				ui.ScrollView().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 12, 0)).Children(func() {
						if entry, ok := a.pluginCatalogEntryByID(a.plugins.selected.Get()); ok {
							a.pluginMarketDetail(entry)
						} else {
							ui.Text(uiPluginSelectPluginHint).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
						}
					})
				})
			})
		})
	})
}

func pluginOutlineButtonStyle() s.Attr {
	return s.Of(s.Height(28), s.Padding(0, 10), s.Radius(5), s.Background(s.Transparent),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.TextColor(s.Palette.Text),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)))
}

func (a *app) pluginMarketCard(entry plugin.CatalogEntry) {
	typ := a.pluginTypography()
	selected := a.plugins.selected.Peek() == entry.ID
	_, installed := a.pluginStatusByID(entry.ID)
	label := entry.Name + " " + entry.Version
	border := s.Palette.Border
	if selected {
		border = s.Palette.Accent
	}
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(
		s.Width(s.Fill), s.Padding(10), s.Gap(6), s.Direction(s.Vertical), s.Align(s.Start),
		s.Justify(s.Start), s.Radius(8), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(border), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)).OnClick(func() { a.plugins.selected.Set(entry.ID) }).Children(func() {
		ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8))).Children(func() {
			pluginIconBytes(entry.IconData, entry.IconMIME, entry.Name, 24)
			ui.Text(entry.Name).Tooltip(entry.Name).Style(listGrowCellStyle(1, 0,
				typ.style(typ.body, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))).TooltipTruncated()
			ui.Text(entry.Version).Tooltip(entry.Version).TooltipTruncated().Style(listFixedCellStyle(52, typ.style(typ.meta, s.TextColor(s.Palette.TextMuted))))
		})
		ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
			ui.Text(entry.Trust.Label()).Style(listGrowCellStyle(1, 0,
				typ.style(typ.meta, s.TextColor(pluginTrustColor(entry.Trust))))).TooltipTruncated()
			if installed {
				ui.Text(uiPluginInstalledBadge).Style(listFixedCellStyle(58, typ.style(typ.meta, s.TextColor(s.Palette.Success))))
			} else if entry.Bundled {
				ui.Text(uiPluginNotInstalledBadge).Style(listFixedCellStyle(58, typ.style(typ.meta, s.TextColor(s.Palette.TextMuted))))
			} else if entry.Unavailable != "" {
				ui.Text(uiPluginStatusUnavailable).Style(listFixedCellStyle(58, typ.style(typ.meta, s.TextColor(s.Palette.Warning))))
			}
		})
		ui.Text(entry.Description).Tooltip(entry.Description).Style(listGrowCellStyle(1, 0,
			typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
	})
}

func (a *app) pluginMarketDetail(entry plugin.CatalogEntry) {
	typ := a.pluginTypography()
	ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.Padding(14), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(12)).Children(func() {
			pluginIconBytes(entry.IconData, entry.IconMIME, entry.Name, 44)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text(entry.Name).Style(typ.style(typ.title, s.FontWeight(s.Semibold), s.Wrap(true)))
				ui.Text(entry.ID + " · " + entry.Version).Tooltip(entry.ID + " · " + entry.Version).Style(listGrowCellStyle(1, 0,
					typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
			})
		})
		meta := []struct{ label, value string }{
			{uiPluginPublisher, entry.Publisher},
			{uiPluginTrustSource, entry.Trust.Label()},
			{uiPluginPlatform, entryTargetsLabel(entry.Targets)},
			{uiPluginSize, formatPluginSize(entry.Size)},
			{uiPluginPublisherKey, entry.PublisherKey},
			{uiPluginPublisherFingerprint, plugin.PublisherFingerprint(entry.PublisherKey)},
			{uiPluginSignatureStatus, pluginCatalogSignatureStatus(entry)},
			{uiPluginSourceFilterLabel, entry.Source},
		}
		for _, row := range meta {
			pluginMetadataRow(row.label, row.value, typ)
		}
		pluginDetailParagraph(entry.Description, typ)
		pluginPermissionSummary(entry.Permissions, typ)
		if entry.ReleaseNotes != "" {
			a.pluginSafeMarkdown("", entry.ReleaseNotes, typ)
		}
		if status, installed := a.pluginStatusByID(entry.ID); installed {
			pluginBanner(pluginStateLabel(status.State, status), pluginStatusColor(status), iconInfo, typ)
		} else if entry.Bundled {
			pluginBanner(uiPluginNotInstalledBadge, s.Palette.TextMuted, iconInfo, typ)
			if entry.Unavailable != "" {
				pluginBanner(entry.Unavailable, s.Palette.Warning, iconInfo, typ)
			}
		} else if entry.Unavailable != "" {
			pluginBanner(entry.Unavailable, s.Palette.Warning, iconInfo, typ)
			ui.Button(uiPluginInstall).Label(uiPluginInstall).Tooltip(entry.Unavailable).Disabled(true)
		} else if !pluginCatalogEntryInstallable(entry) {
			pluginBanner(uiPluginStatusUnavailable, s.Palette.Warning, iconInfo, typ)
			ui.Button(uiPluginInstall).Label(uiPluginInstall).Tooltip(uiPluginStatusUnavailable).Disabled(true)
		} else {
			ui.PrimaryButton(uiPluginInstall).Label(uiPluginInstall).Tooltip(uiPluginInstall).Style(s.Of(
				s.Height(32), s.Padding(0, 16), s.Radius(6), s.FontSize(typ.body),
			)).OnClick(func() { a.openPluginInstallConsentForCatalog(entry) })
		}
	})
}

func (a *app) pluginCenterSettingsPage() {
	typ := a.pluginTypography()
	ui.Dynamic(func() {
		settings := a.plugins.centerSettings.Get()
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 20, 0), s.Gap(16)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(uiPluginSettingsTitle).Style(typ.style(typ.title, s.FontWeight(s.Semibold), s.Wrap(true)))
					ui.Text(uiPluginSettingsDescription).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
				})
				ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12), s.Background(s.Palette.Surface),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
					ui.Text(uiPluginProxySectionTitle).Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
					ui.Text(uiPluginProxySectionDescription).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
					ui.Text(uiPluginProxyURLLabel).Style(typ.style(typ.meta, s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
					ui.TextInput(a.plugins.proxyInput).Placeholder(uiPluginProxyURLPlaceholder).
						OnSubmit(func() { a.savePluginProxy(a.plugins.proxyInput.Peek()) }).Label(uiPluginProxyURLLabel).
						Style(s.Width(s.Fill), s.Height(34))
					pluginMetadataRow(uiPluginProxyCurrent, pluginProxyStatusText(settings.ProxyURL), typ)
					ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						ui.Button(uiPluginProxyClear).Label(uiPluginProxyClear).Tooltip(uiPluginProxyClear).Disabled(func() bool {
							return settings.ProxyURL == "" || a.plugins.busy.Peek() != ""
						}).OnClick(func() { a.savePluginProxy("") })
						ui.PrimaryButton(uiPluginSave).Label(uiPluginSave).Tooltip(uiPluginSave).Disabled(func() bool {
							return a.plugins.busy.Peek() != ""
						}).OnClick(func() { a.savePluginProxy(a.plugins.proxyInput.Peek()) })
					})
					ui.Text(uiPluginProxyCredentialsNote).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
				})
			})
		})
	})
}

func pluginProxyStatusText(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return uiPluginProxySystem
	}
	if redacted := plugin.RedactProxyURL(raw); redacted != "" {
		return fmt.Sprintf(uiPluginProxyActive, redacted)
	}
	return uiPluginProxySystem
}

func pluginCatalogSignatureStatus(entry plugin.CatalogEntry) string {
	if entry.Bundled {
		return uiPluginSignatureVerified
	}
	return uiPluginSignatureInstallTime
}

func pluginCatalogEntryInstallable(entry plugin.CatalogEntry) bool {
	if entry.Unavailable != "" {
		return false
	}
	switch entry.Trust {
	case plugin.TrustOfficial, plugin.TrustOfficialMarket, plugin.TrustThirdPartyVerified, plugin.TrustThirdParty:
		return true
	default:
		return false
	}
}

func pluginMismatchSummary(mismatches []application.PluginInstallMismatch, typ pluginTypography) {
	if len(mismatches) == 0 {
		return
	}
	pluginBanner(uiPluginMismatchWarning, s.Palette.Danger, iconInfo, typ)
	for _, mismatch := range mismatches {
		ui.Text(mismatch.Message).Style(typ.style(typ.meta, s.TextColor(s.Palette.Danger), s.Wrap(true), s.MinWidth(0)))
		if mismatch.Expected != "" || mismatch.Actual != "" {
			expected := mismatch.Expected
			if mismatch.ExpectedFingerprint != "" {
				expected += " (" + mismatch.ExpectedFingerprint + ")"
			}
			actual := mismatch.Actual
			if mismatch.ActualFingerprint != "" {
				actual += " (" + mismatch.ActualFingerprint + ")"
			}
			ui.Text(uiPluginMismatchExpected + ": " + expected).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
			ui.Text(uiPluginMismatchActual + ": " + actual).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
		}
	}
}

func pluginMismatchForceBlock(mismatches *ui.Signal[[]application.PluginInstallMismatch], force *ui.Signal[bool], typ pluginTypography) {
	if mismatches == nil || force == nil {
		return
	}
	ui.Dynamic(func() {
		items := mismatches.Get()
		if len(items) == 0 {
			return
		}
		pluginMismatchSummary(items, typ)
		ui.Checkbox(force, uiPluginMismatchForceCheckbox).Label(uiPluginMismatchForceCheckbox)
		ui.Text(uiPluginMismatchForceHint).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
	})
}

func pluginMetadataRow(label, value string, typ pluginTypography) {
	if value == "" {
		value = "-"
	}
	ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10))).Children(func() {
		ui.Text(label).Style(listFixedCellStyle(118, typ.style(typ.meta, s.TextColor(s.Palette.TextMuted))))
		ui.Text(value).Tooltip(value).Style(listGrowCellStyle(1, 0,
			typ.style(typ.body, s.TextColor(s.Palette.Text)))).TooltipTruncated()
	})
}

func pluginDetailParagraph(text string, typ pluginTypography) {
	if strings.TrimSpace(text) == "" {
		text = uiPluginNoDescription
	}
	ui.Text(text).Style(typ.style(typ.body, s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
}

func pluginPermissionSummary(permissions []string, typ pluginTypography) {
	ui.Text(uiPluginPermissions).Style(typ.style(typ.meta, s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
	if len(permissions) == 0 {
		ui.Text(uiPluginNoPermissions).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
		return
	}
	for _, name := range permissions {
		info, ok := plugin.PermissionInfoByName(name)
		if !ok {
			info = plugin.PermissionInfo{Name: name, Title: name}
		}
		ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(8))).Children(func() {
			ui.Text(info.Title).Style(listFixedCellStyle(140, typ.style(typ.meta, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))).Tooltip(info.Title)
			ui.Text(info.Description).Tooltip(info.Description).Style(listGrowCellStyle(1, 0,
				typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
		})
	}
}

func (a *app) pluginInstalledPage() {
	typ := a.pluginTypography()
	ui.Dynamic(func() {
		a.plugins.statuses.Get()
		a.plugins.search.Get()
		a.plugins.selected.Get()
		a.plugins.revision.Get()
		statuses := a.filteredPluginStatuses()
		if len(statuses) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
				ui.Icon(iconPlugins).Style(iconStyle(32), s.TextColor(s.Palette.TextMuted))
				ui.Text(uiPluginSelectPluginHint).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
				ui.Button(uiPluginOfflineImport).Label(uiPluginOfflineImport).OnClick(a.openPluginImportDialog)
			})
			return
		}
		selected := a.plugins.selected.Get()
		var chosen *application.PluginStatus
		for i := range statuses {
			if statuses[i].Installation.ID == selected {
				chosen = &statuses[i]
				break
			}
		}
		if chosen == nil {
			chosen = &statuses[0]
		}
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Direction(s.Horizontal), s.Gap(12)).Children(func() {
			ui.ScrollView().Style(s.Width(310), s.NoShrink(true), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					for _, status := range statuses {
						status := status
						a.pluginInstalledCard(status)
					}
				})
			})
			ui.ScrollView().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, 14, 0)).Children(func() {
					a.pluginInstalledDetail(*chosen)
				})
			})
		})
	})
}

func (a *app) pluginInstalledCard(status application.PluginStatus) {
	typ := a.pluginTypography()
	item := status.Installation
	selected := a.plugins.selected.Peek() == item.ID
	border := s.Palette.Border
	if selected {
		border = s.Palette.Accent
	}
	label := item.Name + " " + item.ActiveVersion
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(
		s.Width(s.Fill), s.Padding(10), s.Gap(6), s.Direction(s.Vertical), s.Align(s.Start),
		s.Justify(s.Start), s.Radius(8), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(border), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)).OnClick(func() { a.plugins.selected.Set(item.ID) }).Children(func() {
		ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8))).Children(func() {
			pluginIconBytes(status.Icon, status.IconMIME, item.Name, 24)
			ui.Text(item.Name).Tooltip(item.Name).Style(listGrowCellStyle(1, 0,
				typ.style(typ.body, s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)))).TooltipTruncated()
			ui.Text(item.ActiveVersion).Tooltip(item.ActiveVersion).TooltipTruncated().Style(listFixedCellStyle(52, typ.style(typ.meta, s.TextColor(s.Palette.TextMuted))))
		})
		ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6))).Children(func() {
			ui.Text(pluginStateLabel(status.State, status)).Tooltip(pluginStateLabel(status.State, status)).
				Style(listGrowCellStyle(1, 0, typ.style(typ.meta, s.TextColor(pluginStatusColor(status))))).TooltipTruncated()
			ui.Text(item.Trust.Label()).Style(listFixedCellStyle(86, typ.style(typ.meta, s.TextColor(pluginTrustColor(item.Trust)))))
		})
		if status.LastError != "" || status.ConfigError != "" {
			text := status.LastError
			if text == "" {
				text = status.ConfigError
			}
			ui.Text(text).Tooltip(text).Style(listGrowCellStyle(1, 0,
				typ.style(typ.meta, s.TextColor(s.Palette.Danger)))).TooltipTruncated()
		}
	})
}

func (a *app) pluginInstalledDetail(status application.PluginStatus) {
	typ := a.pluginTypography()
	item := status.Installation
	update, _ := a.pluginUpdateStatusByID(item.ID)
	ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.Padding(14), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(12)).Children(func() {
			pluginIconBytes(status.Icon, status.IconMIME, item.Name, 44)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text(item.Name).Style(typ.style(typ.title, s.FontWeight(s.Semibold), s.Wrap(true)))
				ui.Text(item.ID + " · " + item.ActiveVersion).Tooltip(item.ID + " · " + item.ActiveVersion).
					Style(listGrowCellStyle(1, 0, typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
			})
			pluginTrustPill(item.Trust, typ)
		})
		stateLabel := pluginStateLabel(status.State, status)
		if !item.Enabled && !a.pluginHostCompatible(item) {
			stateLabel = uiPluginStateIncompatible
		}
		pluginBanner(stateLabel, pluginStatusColor(status), iconInfo, typ)
		if status.LastError != "" {
			pluginBanner(pluginErrorSummary("PLG-RUNTIME", status.LastError), s.Palette.Danger, iconInfo, typ)
		}
		if status.ConfigError != "" {
			pluginBanner(pluginErrorSummary("PLG-CONFIG", status.ConfigError), s.Palette.Danger, iconInfo, typ)
		}
		a.pluginInstalledActions(status, update, typ)
		ui.Divider()
		pluginMetadataRow(uiPluginActiveVersion, item.ActiveVersion, typ)
		if item.PreviousVersion != "" {
			pluginMetadataRow(uiPluginPreviousVersion, item.PreviousVersion, typ)
		}
		pluginMetadataRow(uiPluginStateLabel, stateLabel, typ)
		pluginMetadataRow(uiPluginPublisher, item.Manifest.Publisher, typ)
		pluginMetadataRow(uiPluginPublisherFingerprint, item.PublisherFingerprint, typ)
		pluginMetadataRow(uiPluginPublisherKey, item.PinnedPublisherKey, typ)
		pluginMetadataRow(uiPluginPlatform, item.Manifest.Target, typ)
		pluginMetadataRow(uiPluginSize, formatPluginSize(item.PackageSize), typ)
		pluginMetadataRow(uiPluginSignatureStatus, uiPluginSignatureVerified, typ)
		pluginDetailParagraph(item.Manifest.Description, typ)
		ui.Divider()
		a.pluginInstalledPermissions(status, typ)
		if update.Candidate != nil || update.Available != "" || update.Error != "" {
			ui.Divider()
			a.pluginUpdateSummary(item, update, typ, false)
		}
		ui.Divider()
		a.pluginInstalledAutomation(status, typ)
	})
}

func (a *app) pluginInstalledActions(status application.PluginStatus, update application.PluginUpdateStatus, typ pluginTypography) {
	item := status.Installation
	ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
		if item.Enabled {
			a.pluginActionButton(uiPluginDisable, uiPluginDisable, false, false, func() { a.setPluginEnabled(item.ID, false) })
		} else {
			compatible := a.pluginHostCompatible(item)
			disabled := status.State == application.PluginStateError || status.State == application.PluginStateQuarantined || status.ConfigError != "" || !compatible
			tooltip := uiPluginEnable
			if disabled {
				if !compatible {
					tooltip = uiPluginStateIncompatible
				} else {
					tooltip = uiPluginInvalidStateHint
				}
			}
			a.pluginActionButton(uiPluginEnable, tooltip, disabled, true, func() { a.setPluginEnabled(item.ID, true) })
		}
		restartDisabled := !item.Enabled
		restartTooltip := uiPluginRestart
		if restartDisabled {
			restartTooltip = uiPluginEnableFirstHint
		}
		a.pluginActionButton(uiPluginRestart, restartTooltip, restartDisabled, false, func() { a.restartPlugin(item.ID) })
		configDisabled := item.Manifest.Config == nil
		configTooltip := uiPluginConfigure
		if configDisabled {
			configTooltip = uiPluginNoConfig
		}
		a.pluginActionButton(uiPluginConfigure, configTooltip, configDisabled, false, func() { a.openPluginConfig(status) })
		a.pluginActionButton(uiPluginLogs, uiPluginLogs, false, false, func() { a.openPluginLogs(status) })
		a.pluginActionButton(uiPluginCheckUpdate, uiPluginCheckUpdate, false, false, func() { a.checkPluginUpdate(item.ID) })
		updateDisabled := update.Candidate == nil && update.Available == ""
		updateTooltip := uiPluginUpdateNow
		if updateDisabled {
			updateTooltip = uiPluginNoUpdateReady
		}
		a.pluginActionButton(uiPluginUpdateNow, updateTooltip, updateDisabled, false, func() { a.installPluginUpdate(item.ID, false) })
		if update.Candidate != nil {
			a.pluginActionButton(uiPluginLater, uiPluginLater, false, false, func() { a.pluginLaterUpdate(item.ID, update.Candidate.Version) })
			a.pluginActionButton(uiPluginSkipVersion, uiPluginSkipVersion, false, false, func() { a.skipPluginUpdate(item.ID, update.Candidate.Version) })
		}
		rollbackDisabled := item.PreviousVersion == ""
		rollbackTooltip := uiPluginRollback
		if rollbackDisabled {
			rollbackTooltip = uiPluginNoRollback
		}
		a.pluginActionButton(uiPluginRollback, rollbackTooltip, rollbackDisabled, false, func() { a.rollbackPlugin(item.ID) })
		if pluginHasWindowEntry(item.Manifest) {
			openWindowTooltip := uiPluginOwnWindowNotice
			if !item.Enabled {
				openWindowTooltip = uiPluginEnableFirstHint
			}
			a.pluginActionButton(uiPluginOpenWindow, openWindowTooltip, !item.Enabled, false, func() { a.openPluginOwnWindow(status) })
		}
		a.pluginActionButton(uiPluginUninstall, uiPluginUninstall, false, false, func() { a.openPluginUninstallDialog(status) })
	})
}

func (a *app) pluginActionButton(label, tooltip string, disabled, primary bool, fn func()) {
	var element ui.Element
	if primary {
		element = ui.PrimaryButton(label)
	} else {
		element = ui.Button(label)
	}
	element.Label(label).Tooltip(tooltip).Disabled(disabled).Style(s.Of(
		s.Height(30), s.Padding(0, 12), s.Radius(5), s.FontSize(a.pluginTypography().body),
	)).OnClick(func() {
		if a.plugins.busy.Peek() != "" {
			return
		}
		fn()
	})
}

func pluginTrustPill(trust plugin.TrustLevel, typ pluginTypography) {
	ui.Text(trust.Label()).Style(typ.style(typ.meta, s.Padding(3, 7), s.Radius(999),
		s.Background(s.Palette.SurfaceHover), s.TextColor(pluginTrustColor(trust)), s.NoShrink(true)))
}

func (a *app) pluginInstalledPermissions(status application.PluginStatus, typ pluginTypography) {
	item := status.Installation
	ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
		ui.Text(uiPluginPermissions).Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
		ui.Text(uiPluginGrantHint).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		if len(item.Permissions) == 0 {
			ui.Text(uiPluginNoPermissions).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
			return
		}
		for _, name := range item.Permissions {
			info, ok := plugin.PermissionInfoByName(name)
			if !ok {
				info = plugin.PermissionInfo{Name: name, Title: name}
			}
			signals := a.plugins.permissionChecks[item.ID]
			var signal *ui.Signal[bool]
			if signals != nil {
				signal = signals[name]
			}
			if signal == nil {
				signal = ui.NewSignal(containsPermission(item.GrantedPermissions, name))
				if signals != nil {
					signals[name] = signal
				}
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.Checkbox(signal, info.Title).Label(info.Title)
				ui.Text(info.Description).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
			})
		}
		a.pluginActionButton(uiPluginSavePermissions, uiPluginSavePermissions, false, true, func() { a.savePluginPermissions(item.ID) })
	})
}

func (a *app) pluginInstalledAutomation(status application.PluginStatus, typ pluginTypography) {
	id := status.Installation.ID
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(uiPluginAutomaticChecks).Style(typ.style(typ.heading, s.FontWeight(s.Semibold)))
		checks := a.plugins.autoChecks[id]
		install := a.plugins.autoInstall[id]
		if checks == nil {
			checks = ui.NewSignal(status.Installation.AutomaticChecks)
			a.plugins.autoChecks[id] = checks
		}
		if install == nil {
			install = ui.NewSignal(status.Installation.AutomaticInstall)
			a.plugins.autoInstall[id] = install
		}
		ui.Watch(checks.Get, func(value, _ bool) {
			current, ok := a.pluginStatusByID(id)
			if !ok || current.Installation.AutomaticChecks == value {
				return
			}
			a.setPluginAutomaticChecks(id, value)
		})
		ui.Watch(install.Get, func(value, _ bool) {
			current, ok := a.pluginStatusByID(id)
			if !ok || current.Installation.AutomaticInstall == value {
				return
			}
			a.setPluginAutomaticInstall(id, value)
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
			ui.Switch(checks, uiPluginAutomaticChecks).Label(uiPluginAutomaticChecks)
			ui.Switch(install, uiPluginAutomaticInstall).Label(uiPluginAutomaticInstall)
		})
		ui.Text(uiPluginAutomaticInstallHint).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
	})
}

func (a *app) pluginUpdatesPage() {
	typ := a.pluginTypography()
	ui.Dynamic(func() {
		updates := a.plugins.updates.Get()
		statuses := a.plugins.statuses.Get()
		a.plugins.revision.Get()
		a.plugins.globalAutoChecks.Get()
		a.plugins.globalAutoInstall.Get()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(10), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Text(uiPluginUpdatesTitle).Style(typ.style(typ.title, s.FontWeight(s.Semibold)))
				ui.Spacer()
				ui.Button(uiPluginCheckAll).Label(uiPluginCheckAll).Style(pluginOutlineButtonStyle()).OnClick(a.checkAllPluginUpdates)
				ui.Button(uiT094).Label(uiT094).Tooltip(uiT094).Style(pluginOutlineButtonStyle()).OnClick(a.refreshPluginStatuses)
			})
			ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(16), s.Wrap(true)).Children(func() {
				ui.Switch(a.plugins.globalAutoChecks, uiPluginGlobalAutoChecks).Label(uiPluginGlobalAutoChecks)
				ui.Switch(a.plugins.globalAutoInstall, uiPluginGlobalAutoInstall).Label(uiPluginGlobalAutoInstall)
			})
			ui.Watch(a.plugins.globalAutoChecks.Get, func(value, _ bool) {
				settings := a.services.Plugins.GlobalUpdateSettings()
				if settings.AutomaticChecks == value {
					return
				}
				a.setGlobalPluginUpdateSettings(value, value && settings.AutomaticInstall)
			})
			ui.Watch(a.plugins.globalAutoInstall.Get, func(value, _ bool) {
				settings := a.services.Plugins.GlobalUpdateSettings()
				if settings.AutomaticInstall == value {
					return
				}
				a.setGlobalPluginUpdateSettings(value || settings.AutomaticChecks, value)
			})
			ui.Text(uiPluginAutomaticInstallHint).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
			if len(updates) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(uiPluginNoUpdates).Style(typ.style(typ.body, s.TextColor(s.Palette.TextMuted)))
				})
				return
			}
			statusByID := map[string]application.PluginStatus{}
			for _, status := range statuses {
				statusByID[status.Installation.ID] = status
			}
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 0, 12, 0)).Children(func() {
					for _, update := range updates {
						update := update
						if a.pluginUpdateIsLater(update) && update.Error == "" {
							continue
						}
						status := statusByID[update.PluginID]
						a.pluginUpdateCard(status, update, typ)
					}
				})
			})
		})
	})
}

func (a *app) pluginUpdateCard(status application.PluginStatus, update application.PluginUpdateStatus, typ pluginTypography) {
	name := a.pluginDisplayName(update.PluginID)
	ui.Column().Style(s.Width(s.Fill), s.Padding(14), s.Gap(8), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(9)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(name).Style(typ.style(typ.heading, s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.Wrap(true)))
			ui.Text(pluginUpdateHeadline(update)).Style(typ.style(typ.meta, s.TextColor(pluginUpdateColor(update)), s.NoShrink(true)))
		})
		provider := "-"
		if status.Installation.ID != "" {
			provider = status.Installation.Manifest.Update.Provider
		}
		pluginMetadataRow(uiPluginUpdateProvider, provider, typ)
		lastChecked := "-"
		if !update.LastCheckedAt.IsZero() {
			lastChecked = update.LastCheckedAt.Local().Format("2006-01-02 15:04:05")
		}
		pluginMetadataRow(uiPluginLastChecked, lastChecked, typ)
		if update.Error != "" {
			pluginBanner(pluginErrorSummary("PLG-UPDATE", update.Error), s.Palette.Danger, iconInfo, typ)
		}
		if update.Candidate != nil || update.Available != "" || len(update.Mismatches) > 0 {
			a.pluginUpdateSummary(status.Installation, update, typ, true)
		} else if update.Error == "" {
			ui.Text(uiPluginNoUpdateDetail).Style(typ.style(typ.meta, s.TextColor(s.Palette.TextMuted)))
		}
	})
}

func (a *app) pluginUpdateSummary(item plugin.Installation, update application.PluginUpdateStatus, typ pluginTypography, showActions bool) {
	if update.Candidate == nil {
		if update.Available != "" {
			ui.Text(fmt.Sprintf(uiPluginUpdateAvailableSummary, item.ActiveVersion, update.Available)).
				Style(typ.style(typ.body, s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent), s.Wrap(true), s.MinWidth(0)))
			pluginMismatchSummary(update.Mismatches, typ)
			if showActions {
				ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					a.pluginActionButton(uiPluginUpdateNow, uiPluginUpdateNow, false, true, func() { a.installPluginUpdate(item.ID, false) })
					a.pluginActionButton(uiPluginLater, uiPluginLater, false, false, func() { a.pluginLaterUpdate(item.ID, update.Available) })
					a.pluginActionButton(uiPluginSkipVersion, uiPluginSkipVersion, false, false, func() { a.skipPluginUpdate(item.ID, update.Available) })
				})
			}
		} else {
			pluginMismatchSummary(update.Mismatches, typ)
		}
		return
	}
	candidate := update.Candidate
	ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(10), s.Radius(7),
		s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Text(fmt.Sprintf(uiPluginUpdateAvailableSummary, item.ActiveVersion, candidate.Version)).
			Style(typ.style(typ.body, s.FontWeight(s.Semibold), s.TextColor(s.Palette.Accent), s.Wrap(true), s.MinWidth(0)))
		pluginMetadataRow(uiPluginSize, formatPluginSize(candidate.Size), typ)
		pluginMetadataRow(uiPluginPublisher, item.Manifest.Publisher, typ)
		pluginMetadataRow(uiPluginSignatureStatus, uiPluginSignatureVerified, typ)
		if !candidate.PublishedAt.IsZero() {
			pluginMetadataRow(uiPluginUpdatePublishedAt, candidate.PublishedAt.Local().Format("2006-01-02 15:04"), typ)
		}
		if len(update.AddedPermissions) > 0 {
			ui.Text(uiPluginAddedPermissions).Style(typ.style(typ.meta, s.FontWeight(s.Semibold), s.TextColor(s.Palette.Warning)))
			for _, name := range update.AddedPermissions {
				title := name
				if info, ok := plugin.PermissionInfoByName(name); ok {
					title = info.Title
				}
				ui.Text("• " + title).Style(typ.style(typ.meta, s.TextColor(s.Palette.Warning)))
			}
		}
		if update.AddedBackground {
			pluginBanner(uiPluginAddedBackground, s.Palette.Warning, iconInfo, typ)
		}
		pluginMismatchSummary(update.Mismatches, typ)
		if candidate.Notes != "" {
			ui.Text(uiPluginUpdateNotes).Style(typ.style(typ.meta, s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
			a.pluginSafeMarkdown("", candidate.Notes, typ)
		}
		if showActions {
			ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				a.pluginActionButton(uiPluginUpdateNow, uiPluginUpdateNow, false, true, func() { a.installPluginUpdate(item.ID, false) })
				a.pluginActionButton(uiPluginLater, uiPluginLater, false, false, func() { a.pluginLaterUpdate(item.ID, candidate.Version) })
				a.pluginActionButton(uiPluginSkipVersion, uiPluginSkipVersion, false, false, func() { a.skipPluginUpdate(item.ID, candidate.Version) })
			})
		}
	})
}

func (a *app) pluginSafeMarkdown(pluginID, text string, typ pluginTypography) {
	text = pluginTrimMarkdown(text)
	theme := markdown.DefaultTheme(a.theme())
	theme.Font = typ.family
	theme.FontSize = typ.meta
	theme.CodeFont = monoFontFamily
	options := &markdown.Options{
		Theme: theme, PreserveLineBreaks: true,
		OnLink: func(dest string) bool {
			if strings.HasPrefix(dest, "#") {
				return false
			}
			a.openPluginLink(pluginID, dest)
			return true
		},
	}
	ui.ScrollView().Style(s.Width(s.Fill), s.Padding(8), s.Radius(6), s.Background(s.Palette.Background),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		markdown.View(text, options)
	})
}

func pluginTrimMarkdown(text string) string {
	if len(text) > 16<<10 {
		cut := 16 << 10
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "…"
	}
	return text
}

func (a *app) filteredPluginCatalog() []plugin.CatalogEntry {
	catalog := a.plugins.catalog.Peek()
	query := strings.ToLower(strings.TrimSpace(a.plugins.search.Peek()))
	category := a.plugins.category.Peek()
	source := a.plugins.source.Peek()
	out := make([]plugin.CatalogEntry, 0, len(catalog.Entries))
	for _, entry := range catalog.Entries {
		if source == "bundled" && !entry.Bundled {
			continue
		}
		if source != "" && source != "bundled" && entry.Source != source {
			continue
		}
		if category != "" && entry.Category != category {
			continue
		}
		if query != "" {
			haystack := strings.ToLower(strings.Join([]string{entry.ID, entry.Name, entry.Publisher, entry.Description}, "\n"))
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		out = append(out, entry)
	}
	return out
}

func (a *app) filteredPluginStatuses() []application.PluginStatus {
	statuses := a.plugins.statuses.Peek()
	query := strings.ToLower(strings.TrimSpace(a.plugins.search.Peek()))
	if query == "" {
		return statuses
	}
	out := make([]application.PluginStatus, 0, len(statuses))
	for _, status := range statuses {
		haystack := strings.ToLower(strings.Join([]string{status.Installation.ID, status.Installation.Name, status.Installation.Manifest.Publisher, status.Installation.Manifest.Description}, "\n"))
		if strings.Contains(haystack, query) {
			out = append(out, status)
		}
	}
	return out
}

func pluginCatalogCategories(entries []plugin.CatalogEntry) []string {
	set := map[string]bool{}
	for _, entry := range entries {
		if entry.Category != "" {
			set[entry.Category] = true
		}
	}
	categories := make([]string, 0, len(set)+1)
	categories = append(categories, "")
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return append(categories, keys...)
}

func pluginSourceIDs(sources []application.PluginSource) []string {
	ids := make([]string, 0, len(sources))
	for _, source := range sources {
		ids = append(ids, source.ID)
	}
	sort.Strings(ids)
	return ids
}

func (a *app) pluginSourceOptionName(value string) string {
	switch value {
	case "":
		return uiPluginSourceAll
	case "bundled":
		return uiPluginSourceBundled
	}
	for _, source := range a.plugins.catalog.Peek().Sources {
		if source.ID == value {
			if source.Official {
				return source.Name
			}
			return source.Name + " · " + source.ID
		}
	}
	return value
}

func (a *app) pluginUpdateStatusByID(id string) (application.PluginUpdateStatus, bool) {
	for _, update := range a.plugins.updates.Peek() {
		if update.PluginID == id {
			return update, true
		}
	}
	return application.PluginUpdateStatus{PluginID: id}, false
}

func (a *app) pluginUpdateIsLater(update application.PluginUpdateStatus) bool {
	version := update.Available
	if update.Candidate != nil {
		version = update.Candidate.Version
	}
	return version != "" && a.plugins.laterVersions[update.PluginID] == version
}

func pluginUpdateHeadline(update application.PluginUpdateStatus) string {
	switch {
	case update.Error != "":
		return uiPluginStateError
	case update.Candidate != nil || update.Available != "":
		return uiPluginStateUpdateAvailable
	default:
		return uiPluginNoUpdateDetail
	}
}

func pluginUpdateColor(update application.PluginUpdateStatus) s.Color {
	switch {
	case update.Error != "":
		return s.Palette.Danger
	case update.Candidate != nil || update.Available != "":
		return s.Palette.Accent
	default:
		return s.Palette.TextMuted
	}
}

func pluginStateColor(state string) s.Color {
	switch state {
	case application.PluginStateRunning:
		return s.Palette.Success
	case application.PluginStateStarting:
		return s.Palette.Warning
	case application.PluginStateError, application.PluginStateQuarantined:
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

func pluginStatusColor(status application.PluginStatus) s.Color {
	if status.RolledBack && status.State != application.PluginStateError && status.State != application.PluginStateQuarantined {
		return s.Palette.Warning
	}
	return pluginStateColor(status.State)
}

func pluginTrustColor(trust plugin.TrustLevel) s.Color {
	if trust.Official() {
		return s.Palette.Accent
	}
	if trust == plugin.TrustThirdPartyVerified {
		return s.Palette.Success
	}
	return s.Palette.Warning
}

func formatPluginSize(size int64) string {
	switch {
	case size <= 0:
		return "-"
	case size < 1024:
		return fmt.Sprintf("%d B", size)
	case size < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(size)/1024)
	case size < 1024*1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(size)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GiB", float64(size)/(1024*1024*1024))
	}
}

func entryTargetsLabel(targets []string) string {
	if len(targets) == 0 {
		return "-"
	}
	return strings.Join(targets, ", ")
}

func pluginHasWindowEntry(manifest plugin.Manifest) bool {
	for _, entry := range manifest.Entries {
		if entry.Surface == plugin.SurfaceWindow {
			return true
		}
	}
	return false
}

func pluginIconBytes(data []byte, mime, label string, size float32) {
	if len(data) > 0 {
		if mime == "image/svg+xml" {
			if svg, err := ui.ParseSVG(data); err == nil {
				ui.Icon(svg).Style(iconStyle(size), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				return
			}
		} else if mime == "image/png" || (len(data) > 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})) {
			if img, err := png.Decode(bytes.NewReader(data)); err == nil {
				ui.Image(ui.NewBitmap(img)).Fit(ui.Contain).Style(iconStyle(size), s.NoShrink(true))
				return
			}
		}
	}
	initial := "?"
	for _, r := range strings.TrimSpace(label) {
		initial = strings.ToUpper(string(r))
		break
	}
	ui.Box().Label(label).Tooltip(label).Style(s.Of(
		s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(size/4),
		s.Background(s.Palette.SurfacePressed), s.Align(s.Center), s.Justify(s.Center),
		s.FontSize(size*0.42), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text),
	)).Children(func() {
		ui.Text(initial).Style(s.FontSize(size*0.42), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	})
}
