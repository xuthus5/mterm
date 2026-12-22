package theme

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// AppThemeNewYork is the default warm paper-and-ink application theme.
	AppThemeNewYork = "new_york"
	// AppThemeGraphite is a neutral high-contrast application theme.
	AppThemeGraphite = "graphite"
)

const (
	// WarningAppThemeFallback is returned when an unknown app preset falls
	// back to New York.
	WarningAppThemeFallback = "app-theme-fallback"
	// WarningTerminalThemeFallback is returned when a selected Ghostty theme
	// cannot be resolved.
	WarningTerminalThemeFallback = "terminal-theme-fallback"
)

// AppPalette is the complete semantic color set of one application theme
// variant. A zero color keeps the corresponding MyGo base theme color; all
// shipped presets set the required colors explicitly.
type AppPalette struct {
	Background, Surface, SurfaceHover, SurfacePressed style.Color
	Border, BorderStrong                              style.Color
	Text, TextMuted                                   style.Color
	Accent, AccentHover, AccentPressed, AccentText    style.Color
	InactiveAccent                                    style.Color
	Danger, Warning, Success                          style.Color
	Selection, Focus                                  style.Color
	FocusRingWidth, FocusRingOffset                   float32
	Scrollbar                                         style.Color
	ScrollbarWidth                                    float32
	Inverse, InverseText                              style.Color
	Scrim, Shadow, ShadowSoft, ShadowStrong           style.Color
	ShadowPanel                                       style.Color
	OnDanger                                          style.Color
	OverlaySurface, OverlayText                       style.Color
}

// AppGeometry is the small set of non-color application tokens shipped with
// an app preset. Fonts, terminal fonts and motion deliberately live outside
// this type so theme switches cannot change them as a side effect.
type AppGeometry struct {
	Radius  float32
	Spacing float32
}

// AppTokens are the mterm-only visual tokens that MyGo's ui.Theme does
// not expose. They are kept separate from ui.Theme so every component uses
// one semantic source of truth.
type AppTokens struct {
	Scrim          style.Color
	Shadow         style.Color
	ShadowSoft     style.Color
	ShadowStrong   style.Color
	ShadowPanel    style.Color
	OnDanger       style.Color
	OverlaySurface style.Color
	OverlayText    style.Color
}

// AppThemeInfo describes a selectable application theme.
type AppThemeInfo struct {
	ID   string
	Name string
}

// AppThemeSpec defines one application theme preset with both variants.
type AppThemeSpec struct {
	ID       string
	Name     string
	Light    AppPalette
	Dark     AppPalette
	Geometry AppGeometry
	// TerminalLight and TerminalDark are used only by terminal follow_app.
	// They are optional; the resolver falls back to NewYorkTerminal.
	TerminalLight *terminal.Theme
	TerminalDark  *terminal.Theme
}

// AppThemeResolution is the result of resolving an application preset.
type AppThemeResolution struct {
	Theme    *ui.Theme
	Tokens   AppTokens
	Geometry AppGeometry
	Warnings []string
}

var appThemes = []AppThemeSpec{
	{
		ID:   AppThemeNewYork,
		Name: "New York",
		Light: AppPalette{
			Background: style.Hex("#F6F5F1"), Surface: style.Hex("#FBFAF7"),
			SurfaceHover: style.Hex("#EFEEE8"), SurfacePressed: style.Hex("#E6E4DD"),
			Border: style.Hex("#D8D4C9"), BorderStrong: style.Hex("#8A857A"),
			Text: style.Hex("#171716"), TextMuted: style.Hex("#6E6B63"),
			Accent: style.Hex("#1D5AA6"), AccentHover: style.Hex("#174A89"),
			AccentPressed: style.Hex("#123C70"), AccentText: style.Hex("#FFFFFF"), InactiveAccent: style.RGBA(29, 90, 166, 0.38),
			Danger: style.Hex("#B42318"), Warning: style.Hex("#9A5B00"), Success: style.Hex("#177245"),
			Selection: style.RGBA(29, 90, 166, 0.18), Focus: style.RGBA(29, 90, 166, 0.52),
			FocusRingWidth: 2, FocusRingOffset: 1,
			Scrollbar: style.RGBA(0, 0, 0, 0.18), ScrollbarWidth: 8,
			Inverse: style.Hex("#171716"), InverseText: style.Hex("#FBFAF7"),
			Scrim: style.RGBA(0, 0, 0, 0.4), Shadow: style.RGBA(0, 0, 0, 0.14),
			ShadowSoft: style.RGBA(0, 0, 0, 0.06), ShadowStrong: style.RGBA(0, 0, 0, 0.28), ShadowPanel: style.RGBA(0, 0, 0, 0.08),
			OnDanger: style.Hex("#FFFFFF"), OverlaySurface: style.RGBA(24, 24, 24, 0.82),
			OverlayText: style.RGBA(255, 255, 255, 0.95),
		},
		Dark: AppPalette{
			Background: style.Hex("#101113"), Surface: style.Hex("#16181B"),
			SurfaceHover: style.Hex("#1E2125"), SurfacePressed: style.Hex("#25292E"),
			Border: style.Hex("#2A2E33"), BorderStrong: style.Hex("#5C626B"),
			Text: style.Hex("#F3F1EB"), TextMuted: style.Hex("#9B978E"),
			Accent: style.Hex("#7EA6E8"), AccentHover: style.Hex("#9BBBF0"),
			AccentPressed: style.Hex("#6490D5"), AccentText: style.Hex("#0C1523"), InactiveAccent: style.RGBA(126, 166, 232, 0.38),
			Danger: style.Hex("#FF7A6E"), Warning: style.Hex("#E5B454"), Success: style.Hex("#70C99A"),
			Selection: style.RGBA(126, 166, 232, 0.28), Focus: style.RGBA(126, 166, 232, 0.62),
			FocusRingWidth: 2, FocusRingOffset: 1,
			Scrollbar: style.RGBA(255, 255, 255, 0.18), ScrollbarWidth: 8,
			Inverse: style.Hex("#F3F1EB"), InverseText: style.Hex("#101113"),
			Scrim: style.RGBA(0, 0, 0, 0.4), Shadow: style.RGBA(0, 0, 0, 0.14),
			ShadowSoft: style.RGBA(0, 0, 0, 0.06), ShadowStrong: style.RGBA(0, 0, 0, 0.28), ShadowPanel: style.RGBA(0, 0, 0, 0.08),
			OnDanger: style.Hex("#1B0906"), OverlaySurface: style.RGBA(24, 24, 24, 0.88),
			OverlayText: style.RGBA(255, 255, 255, 0.95),
		},
		Geometry:      AppGeometry{Radius: 4, Spacing: 4},
		TerminalLight: NewYorkTerminal(false),
		TerminalDark:  NewYorkTerminal(true),
	},
	{
		ID:   AppThemeGraphite,
		Name: "Graphite",
		Light: AppPalette{
			Background: style.Hex("#F4F5F7"), Surface: style.Hex("#FFFFFF"),
			SurfaceHover: style.Hex("#ECEFF3"), SurfacePressed: style.Hex("#E1E5EB"),
			Border: style.Hex("#D3D8E0"), BorderStrong: style.Hex("#68717E"),
			Text: style.Hex("#111418"), TextMuted: style.Hex("#505862"),
			Accent: style.Hex("#2457B8"), AccentHover: style.Hex("#1D489B"),
			AccentPressed: style.Hex("#173A7E"), AccentText: style.Hex("#FFFFFF"), InactiveAccent: style.RGBA(36, 87, 184, 0.38),
			Danger: style.Hex("#B42318"), Warning: style.Hex("#8A5100"), Success: style.Hex("#176B45"),
			Selection: style.RGBA(36, 87, 184, 0.18), Focus: style.RGBA(36, 87, 184, 0.55),
			FocusRingWidth: 2, FocusRingOffset: 1,
			Scrollbar: style.RGBA(0, 0, 0, 0.18), ScrollbarWidth: 8,
			Inverse: style.Hex("#111418"), InverseText: style.Hex("#FFFFFF"),
			Scrim: style.RGBA(0, 0, 0, 0.42), Shadow: style.RGBA(0, 0, 0, 0.16),
			ShadowSoft: style.RGBA(0, 0, 0, 0.07), ShadowStrong: style.RGBA(0, 0, 0, 0.30), ShadowPanel: style.RGBA(0, 0, 0, 0.08),
			OnDanger: style.Hex("#FFFFFF"), OverlaySurface: style.RGBA(20, 24, 31, 0.86),
			OverlayText: style.RGBA(255, 255, 255, 0.95),
		},
		Dark: AppPalette{
			Background: style.Hex("#0E1116"), Surface: style.Hex("#151A21"),
			SurfaceHover: style.Hex("#1C232C"), SurfacePressed: style.Hex("#242D38"),
			Border: style.Hex("#29323E"), BorderStrong: style.Hex("#59687A"),
			Text: style.Hex("#EDF2F7"), TextMuted: style.Hex("#9BA8B8"),
			Accent: style.Hex("#7FB0FF"), AccentHover: style.Hex("#9AC2FF"),
			AccentPressed: style.Hex("#679BEF"), AccentText: style.Hex("#08111F"), InactiveAccent: style.RGBA(127, 176, 255, 0.38),
			Danger: style.Hex("#FF8275"), Warning: style.Hex("#E7B85A"), Success: style.Hex("#73CFA3"),
			Selection: style.RGBA(127, 176, 255, 0.27), Focus: style.RGBA(127, 176, 255, 0.62),
			FocusRingWidth: 2, FocusRingOffset: 1,
			Scrollbar: style.RGBA(255, 255, 255, 0.18), ScrollbarWidth: 8,
			Inverse: style.Hex("#EDF2F7"), InverseText: style.Hex("#0E1116"),
			Scrim: style.RGBA(0, 0, 0, 0.50), Shadow: style.RGBA(0, 0, 0, 0.24),
			ShadowSoft: style.RGBA(0, 0, 0, 0.13), ShadowStrong: style.RGBA(0, 0, 0, 0.40), ShadowPanel: style.RGBA(0, 0, 0, 0.12),
			OnDanger: style.Hex("#1B0906"), OverlaySurface: style.RGBA(16, 20, 27, 0.90),
			OverlayText: style.RGBA(255, 255, 255, 0.95),
		},
		Geometry: AppGeometry{Radius: 4, Spacing: 4},
	},
}

var appThemeCache struct {
	sync.Mutex
	values map[string]*ui.Theme
}

// AppThemePresets returns the application preset catalog in UI order.
func AppThemePresets() []AppThemeInfo {
	out := make([]AppThemeInfo, 0, len(appThemes))
	for _, t := range appThemes {
		out = append(out, AppThemeInfo{ID: t.ID, Name: t.Name})
	}
	return out
}

// AppThemeLabel returns the display name of a preset, falling back to the
// default preset name for an unknown ID.
func AppThemeLabel(id string) string {
	for _, t := range appThemes {
		if strings.EqualFold(strings.TrimSpace(id), t.ID) {
			return t.Name
		}
	}
	return appThemes[0].Name
}

// KnownAppTheme reports whether id names an application preset.
func KnownAppTheme(id string) bool {
	key := appThemeKey(id)
	for _, t := range appThemes {
		if t.ID == key {
			return true
		}
	}
	return false
}

// AppThemeID maps a displayed preset name back to its stable ID.
func AppThemeID(label string) string {
	label = strings.TrimSpace(label)
	for _, t := range appThemes {
		if strings.EqualFold(label, t.ID) || strings.EqualFold(label, t.Name) {
			return t.ID
		}
	}
	return appThemes[0].ID
}

// ResolveAppTheme returns the MyGo UI theme and mterm-only visual tokens for
// a preset and light/dark variant. Unknown presets fall back to New York and
// produce a warning rather than failing the window.
func ResolveAppTheme(preset string, dark bool) AppThemeResolution {
	info := appThemeSpec(preset)
	warnings := []string(nil)
	if info.ID != appThemeKey(preset) {
		warnings = append(warnings, WarningAppThemeFallback)
	}
	palette := info.Light
	if dark {
		palette = info.Dark
	}
	cacheKey := info.ID + "\x00" + boolKey(dark)
	appThemeCache.Lock()
	if appThemeCache.values == nil {
		appThemeCache.values = map[string]*ui.Theme{}
	}
	th := appThemeCache.values[cacheKey]
	if th == nil {
		th = palette.toUITheme(dark, info.Geometry)
		appThemeCache.values[cacheKey] = th
	}
	appThemeCache.Unlock()
	return AppThemeResolution{Theme: th, Tokens: palette.toTokens(), Geometry: info.Geometry, Warnings: warnings}
}

// ResolveAppTokens returns only the mterm-specific tokens for the preset.
func ResolveAppTokens(preset string, dark bool) AppTokens {
	return ResolveAppTheme(preset, dark).Tokens
}

func appThemeSpec(preset string) AppThemeSpec {
	preset = strings.TrimSpace(preset)
	for _, t := range appThemes {
		if strings.EqualFold(preset, t.ID) {
			return t
		}
	}
	return appThemes[0]
}

func appThemeKey(id string) string { return strings.ToLower(strings.TrimSpace(id)) }
func boolKey(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func (p AppPalette) toUITheme(dark bool, geometry AppGeometry) *ui.Theme {
	var t *ui.Theme
	if dark {
		t = ui.DarkTheme()
	} else {
		t = ui.LightTheme()
	}
	set := func(dst *style.Color, src style.Color) {
		if src.IsSet() {
			*dst = src
		}
	}
	set(&t.Background, p.Background)
	set(&t.Surface, p.Surface)
	set(&t.SurfaceHover, p.SurfaceHover)
	set(&t.SurfacePressed, p.SurfacePressed)
	set(&t.Border, p.Border)
	set(&t.BorderStrong, p.BorderStrong)
	set(&t.Text, p.Text)
	set(&t.TextMuted, p.TextMuted)
	set(&t.Accent, p.Accent)
	set(&t.AccentHover, p.AccentHover)
	set(&t.AccentPressed, p.AccentPressed)
	set(&t.AccentText, p.AccentText)
	set(&t.InactiveAccent, p.InactiveAccent)
	set(&t.Danger, p.Danger)
	set(&t.Warning, p.Warning)
	set(&t.Success, p.Success)
	set(&t.Selection, p.Selection)
	set(&t.Focus, p.Focus)
	set(&t.Scrollbar, p.Scrollbar)
	set(&t.Inverse, p.Inverse)
	set(&t.InverseText, p.InverseText)
	if p.FocusRingWidth != 0 {
		t.FocusRingWidth = p.FocusRingWidth
	}
	if p.FocusRingOffset != 0 || dark {
		t.FocusRingOffset = p.FocusRingOffset
	}
	if p.ScrollbarWidth != 0 {
		t.ScrollbarWidth = p.ScrollbarWidth
	}
	if geometry.Radius != 0 {
		t.Radius = geometry.Radius
	}
	if geometry.Spacing != 0 {
		t.Spacing = geometry.Spacing
	}
	return t
}

func (p AppPalette) toTokens() AppTokens {
	return AppTokens{
		Scrim:          p.Scrim,
		Shadow:         p.Shadow,
		ShadowSoft:     p.ShadowSoft,
		ShadowStrong:   p.ShadowStrong,
		ShadowPanel:    p.ShadowPanel,
		OnDanger:       p.OnDanger,
		OverlaySurface: p.OverlaySurface,
		OverlayText:    p.OverlayText,
	}
}
