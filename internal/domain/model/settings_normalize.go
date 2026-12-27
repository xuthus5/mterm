package model

import (
	"crypto/rand"
	"encoding/binary"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

// NormalizeSettings repairs missing or out-of-range settings without
// discarding the rest. It returns human-readable names for repaired fields.
func NormalizeSettings(v Settings) (Settings, []string) {
	return normalizeSettingsTheme(v, strings.TrimSpace(v.ThemePreset) == "")
}

func normalizeSettingsTheme(v Settings, legacyTheme bool) (Settings, []string) {
	def := DefaultSettings()
	tdef := DefaultTransferSettings()
	var warnings []string
	warn := func(name string) { warnings = append(warnings, name) }
	if legacyTheme {
		v.ThemePreset = def.ThemePreset
		v.Dark = def.Dark
	} else {
		v.ThemePreset = strings.TrimSpace(v.ThemePreset)
		if v.ThemePreset == "" || len(v.ThemePreset) > 128 || strings.ContainsFunc(v.ThemePreset, unicode.IsControl) {
			v.ThemePreset = def.ThemePreset
			warn("主题")
		}
	}
	v.TerminalTheme = normalizeTerminalTheme(v.TerminalTheme, warn)
	if v.ThemePreset == "" {
		v.ThemePreset = def.ThemePreset
		warn("主题")
	}
	if v.SideWidth < 200 || v.SideWidth > 360 {
		v.SideWidth = def.SideWidth
		warn("侧栏宽度")
	}
	if v.FilePanelWidth == 0 {
		v.FilePanelWidth = def.FilePanelWidth
	} else if v.FilePanelWidth < 280 || v.FilePanelWidth > 720 {
		v.FilePanelWidth = def.FilePanelWidth
		warn("文件面板宽度")
	}
	if v.Nav < 0 || v.Nav > 2 {
		v.Nav = def.Nav
		warn("导航页")
	}
	switch v.CloseBehavior {
	case "":
		v.CloseBehavior = def.CloseBehavior
	case CloseBehaviorQuit, CloseBehaviorTray:
	default:
		v.CloseBehavior = def.CloseBehavior
		warn("关闭主窗口行为")
	}
	v.AppFontFamily = strings.TrimSpace(v.AppFontFamily)
	if v.AppFontFamily == "" || len(v.AppFontFamily) > 512 || strings.ContainsFunc(v.AppFontFamily, unicode.IsControl) {
		v.AppFontFamily = def.AppFontFamily
		warn("应用字体")
	}
	if v.AppFontSize < MinAppFontSize || v.AppFontSize > MaxAppFontSize {
		v.AppFontSize = def.AppFontSize
		warn("应用字号")
	}
	// TerminalConfigVersion 1 shipped JetBrains Mono at 13 DIPs. Upgrade an
	// untouched default block once while preserving any user customization.
	if v.TerminalConfigVersion < terminalConfigVersion {
		if strings.TrimSpace(v.FontFamily) == legacyTerminalFontFamily && v.FontSize == legacyTerminalFontSize {
			v.FontFamily = def.FontFamily
			v.FontSize = def.FontSize
		}
		v.TerminalConfigVersion = terminalConfigVersion
	}
	if v.FontFamily == "" {
		v.FontFamily = def.FontFamily
		warn("字体")
	}
	if v.FontSize < 8 || v.FontSize > 40 {
		v.FontSize = def.FontSize
		warn("字号")
	}
	v.LocalShell = strings.TrimSpace(v.LocalShell)
	if len(v.LocalShell) > 4096 || strings.ContainsFunc(v.LocalShell, unicode.IsControl) {
		v.LocalShell = ""
		warn("本地终端路径")
	}
	if v.Scrollback <= 0 {
		v.Scrollback = def.Scrollback
		warn("滚动回看")
	}
	if v.KeepaliveSecs < 0 || v.KeepaliveSecs > 600 {
		v.KeepaliveSecs = def.KeepaliveSecs
		warn("keepalive 间隔")
	}
	if v.ConnectSecs < 3 || v.ConnectSecs > 120 {
		v.ConnectSecs = def.ConnectSecs
		warn("连接超时")
	}
	switch v.CursorStyle {
	case "block", "bar", "underline":
	default:
		v.CursorStyle = def.CursorStyle
		warn("光标样式")
	}
	if v.PaddingX < -1 || v.PaddingX > 64 {
		v.PaddingX = def.PaddingX
		warn("水平内边距")
	}
	if v.PaddingY < -1 || v.PaddingY > 64 {
		v.PaddingY = def.PaddingY
		warn("垂直内边距")
	}
	switch v.RightClickAction {
	case "":
		v.RightClickAction = def.RightClickAction
	case RightClickMenu, RightClickPaste:
	default:
		v.RightClickAction = def.RightClickAction
		warn("鼠标右键行为")
	}
	switch v.OSC52Write {
	case OSC52Deny, OSC52Allow:
	default:
		v.OSC52Write = def.OSC52Write
		warn("OSC 52 写入策略")
	}
	switch v.OSC52Read {
	case OSC52Deny, OSC52Ask, OSC52Allow:
	default:
		v.OSC52Read = def.OSC52Read
		warn("OSC 52 读取策略")
	}
	if v.ReconnectMax < 0 || v.ReconnectMax > 100 {
		v.ReconnectMax = def.ReconnectMax
		warn("最大重连次数")
	}
	if v.ReconnectBaseSecs < 1 || v.ReconnectBaseSecs > 60 {
		v.ReconnectBaseSecs = def.ReconnectBaseSecs
		warn("重连基础间隔")
	}
	switch v.ReconnectContent {
	case "":
		v.ReconnectContent = def.ReconnectContent
	case ReconnectContentPreserve, ReconnectContentClear:
	default:
		v.ReconnectContent = def.ReconnectContent
		warn("重连终端内容")
	}
	if v.KeepaliveFails < 1 || v.KeepaliveFails > 20 {
		v.KeepaliveFails = def.KeepaliveFails
		warn("keepalive 失败阈值")
	}
	if v.HistoryMaxEntries < 1 || v.HistoryMaxEntries > HistoryMaxEntries {
		v.HistoryMaxEntries = def.HistoryMaxEntries
		warn("历史记录上限")
	}
	t := v.Transfer
	if t.ConfigVersion == 0 {
		t = tdef
		warn("文件传输")
	}
	if t.ConfigVersion != tdef.ConfigVersion {
		t.ConfigVersion = tdef.ConfigVersion
	}
	if t.NoProgressSecs != 0 && (t.NoProgressSecs < 30 || t.NoProgressSecs > 3600) {
		t.NoProgressSecs = tdef.NoProgressSecs
		warn("无进展超时")
	}
	if t.MaxRetries < 0 || t.MaxRetries > 10 {
		t.MaxRetries = tdef.MaxRetries
		warn("传输重试次数")
	}
	if t.RetryBaseSecs < 1 || t.RetryBaseSecs > 60 {
		t.RetryBaseSecs = tdef.RetryBaseSecs
		warn("传输重试间隔")
	}
	switch t.TempRetentionDays {
	case -1, 0, 1, 3, 7, 30:
	default:
		t.TempRetentionDays = tdef.TempRetentionDays
		warn("中断临时文件保留")
	}
	switch t.PersistenceMode {
	case TransferPersistencePerformance, TransferPersistenceStrict:
	default:
		t.PersistenceMode = tdef.PersistenceMode
		warn("文件持久化策略")
	}
	if t.MaxConcurrentFiles < 1 || t.MaxConcurrentFiles > 16 {
		t.MaxConcurrentFiles = tdef.MaxConcurrentFiles
		warn("最大并发文件数")
	}
	if t.MaxRequestsPerFile < 1 || t.MaxRequestsPerFile > 256 {
		t.MaxRequestsPerFile = tdef.MaxRequestsPerFile
		warn("单文件请求数")
	}
	if t.MaxGlobalRequests < 16 || t.MaxGlobalRequests > 1024 {
		t.MaxGlobalRequests = tdef.MaxGlobalRequests
		warn("全局请求上限")
	}
	if t.MemoryBudgetMiB < 8 || t.MemoryBudgetMiB > 512 {
		t.MemoryBudgetMiB = tdef.MemoryBudgetMiB
		warn("传输内存预算")
	}
	if t.MaxRequestsPerFile > t.MaxGlobalRequests {
		t.MaxRequestsPerFile = t.MaxGlobalRequests
		warn("单文件请求数")
	}
	switch t.ConnectionMode {
	case TransferConnectionShared, TransferConnectionDedicated:
	default:
		t.ConnectionMode = tdef.ConnectionMode
		warn("传输连接方式")
	}
	switch t.SFTPPacketKiB {
	case 32, 64, 128:
	default:
		t.SFTPPacketKiB = tdef.SFTPPacketKiB
		warn("SFTP 请求包大小")
	}
	if t.LocalBufferKiB < 64 || t.LocalBufferKiB > 8192 {
		t.LocalBufferKiB = tdef.LocalBufferKiB
		warn("本地 I/O 缓冲")
	}
	switch t.CompatibilityMode {
	case TransferCompatibilityAuto, TransferCompatibilityForce:
	default:
		t.CompatibilityMode = tdef.CompatibilityMode
		warn("SFTP 兼容模式")
	}
	if t.CompatibilityMode == TransferCompatibilityForce {
		t.AutoConcurrency = false
		t.MaxRequestsPerFile = 1
		t.SFTPPacketKiB = 32
	}
	v.Transfer = t
	aiSettings, aiWarnings := NormalizeAISettings(v.AI)
	v.AI = aiSettings
	warnings = append(warnings, aiWarnings...)
	assistantSettings, assistantWarnings := NormalizeAssistantSettings(v.Assistant)
	v.Assistant = assistantSettings
	warnings = append(warnings, assistantWarnings...)
	return v, warnings
}

func normalizeTerminalTheme(t TerminalThemeSettings, warn func(string)) TerminalThemeSettings {
	t.Mode = strings.TrimSpace(t.Mode)
	t.Light = NormalizeTerminalThemeName(t.Light)
	t.Dark = NormalizeTerminalThemeName(t.Dark)
	if t.Mode == "" {
		t.Mode = TerminalThemeFollowApp
	}
	switch t.Mode {
	case TerminalThemeFollowApp:
		return t
	case TerminalThemeSingle:
		if t.Light == "" {
			t.Mode = TerminalThemeFollowApp
			warn("终端主题")
		}
		return t
	case TerminalThemeDual:
		if t.Light == "" || t.Dark == "" {
			t.Mode = TerminalThemeFollowApp
			warn("终端主题")
		}
		return t
	default:
		t.Mode = TerminalThemeFollowApp
		warn("终端主题")
		return t
	}
}

// NormalizeTerminalThemeName trims a Ghostty theme name and rejects empty,
// overlong, control-character, dot-only and path-like values. Theme choices
// are catalog names, never arbitrary filesystem paths.
func NormalizeTerminalThemeName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || len(name) > 512 ||
		strings.ContainsAny(name, `/\`) || strings.ContainsFunc(name, unicode.IsControl) {
		return ""
	}
	return name
}

const idAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

var idFallbackCounter atomic.Uint64

// NewID returns a short unique ID with prefix, such as "h-3k9x2m7q8v1a".
func NewID(prefix string) string {
	const mask = uint64(1<<62 - 1)
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return prefix + "-" + encodeID(binary.BigEndian.Uint64(raw[:])&mask)
	}
	n := (uint64(time.Now().UnixNano()) + idFallbackCounter.Add(1)) & mask
	return prefix + "-" + encodeID(n)
}

func encodeID(n uint64) string {
	const base = uint64(len(idAlphabet))
	var b [12]byte
	for i := len(b) - 1; i >= 0; i-- {
		b[i] = idAlphabet[n%base]
		n /= base
	}
	return string(b[:])
}

// NormalizeAddress trims a host name and strips an accidental scheme.
func NormalizeAddress(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "ssh://")
	if i := strings.LastIndex(v, "@"); i >= 0 {
		v = v[i+1:]
	}
	return v
}
