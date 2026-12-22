package theme

import (
	"math"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAppThemeCatalogIsComplete(t *testing.T) {
	presets := AppThemePresets()
	if len(presets) < 2 {
		t.Fatalf("application preset catalog has %d entries, want at least 2", len(presets))
	}
	if presets[0].ID != AppThemeNewYork {
		t.Fatalf("first preset = %q, want default %q", presets[0].ID, AppThemeNewYork)
	}
	seen := map[string]bool{}
	for _, preset := range presets {
		if preset.ID == "" || preset.Name == "" {
			t.Fatalf("incomplete preset metadata: %+v", preset)
		}
		if seen[preset.ID] {
			t.Fatalf("duplicate preset ID %q", preset.ID)
		}
		seen[preset.ID] = true
		for _, dark := range []bool{false, true} {
			resolved := ResolveAppTheme(preset.ID, dark)
			if resolved.Theme == nil {
				t.Fatalf("%s dark=%v returned nil theme", preset.ID, dark)
			}
			if len(resolved.Warnings) != 0 {
				t.Fatalf("%s dark=%v unexpected warnings: %v", preset.ID, dark, resolved.Warnings)
			}
			if resolved.Geometry.Radius <= 0 || resolved.Geometry.Spacing <= 0 {
				t.Fatalf("%s dark=%v incomplete geometry: %+v", preset.ID, dark, resolved.Geometry)
			}
			if resolved.Theme.Dark != dark {
				t.Fatalf("%s dark=%v resolved Dark=%v", preset.ID, dark, resolved.Theme.Dark)
			}
			for name, color := range map[string]style.Color{
				"background": resolved.Theme.Background, "surface": resolved.Theme.Surface,
				"surfaceHover": resolved.Theme.SurfaceHover, "surfacePressed": resolved.Theme.SurfacePressed,
				"border": resolved.Theme.Border, "borderStrong": resolved.Theme.BorderStrong,
				"text": resolved.Theme.Text, "textMuted": resolved.Theme.TextMuted,
				"accent": resolved.Theme.Accent, "accentHover": resolved.Theme.AccentHover,
				"accentPressed": resolved.Theme.AccentPressed, "accentText": resolved.Theme.AccentText,
				"inactiveAccent": resolved.Theme.InactiveAccent, "danger": resolved.Theme.Danger,
				"warning": resolved.Theme.Warning, "success": resolved.Theme.Success,
				"selection": resolved.Theme.Selection, "focus": resolved.Theme.Focus,
				"scrollbar": resolved.Theme.Scrollbar, "inverse": resolved.Theme.Inverse,
				"inverseText": resolved.Theme.InverseText,
			} {
				if !color.IsSet() {
					t.Errorf("%s dark=%v missing %s", preset.ID, dark, name)
				}
			}
			for name, color := range map[string]style.Color{
				"scrim": resolved.Tokens.Scrim, "shadow": resolved.Tokens.Shadow,
				"shadowSoft": resolved.Tokens.ShadowSoft, "shadowStrong": resolved.Tokens.ShadowStrong,
				"shadowPanel": resolved.Tokens.ShadowPanel,
				"onDanger":    resolved.Tokens.OnDanger, "overlaySurface": resolved.Tokens.OverlaySurface,
				"overlayText": resolved.Tokens.OverlayText,
			} {
				if !color.IsSet() {
					t.Errorf("%s dark=%v missing app token %s", preset.ID, dark, name)
				}
			}
		}
	}
}

func TestResolveAppThemeDefaultsAndFallback(t *testing.T) {
	light := ResolveAppTheme("", false)
	if len(light.Warnings) == 0 || light.Warnings[0] != WarningAppThemeFallback {
		t.Fatalf("empty preset warnings = %v", light.Warnings)
	}
	if light.Theme.Background != style.Hex("#F6F5F1") {
		t.Fatalf("fallback background = %v", light.Theme.Background)
	}
	unknown := ResolveAppTheme("does-not-exist", true)
	if len(unknown.Warnings) == 0 || unknown.Theme.Background != style.Hex("#101113") {
		t.Fatalf("unknown dark fallback = %+v", unknown)
	}
	uppercase := ResolveAppTheme("  NEW_YORK ", false)
	if len(uppercase.Warnings) != 0 || uppercase.Theme != light.Theme {
		t.Fatalf("case-insensitive canonical preset did not share cached theme")
	}
	graphite := ResolveAppTheme(" Graphite ", false)
	if len(graphite.Warnings) != 0 || graphite.Theme.Background != style.Hex("#F4F5F7") {
		t.Fatalf("graphite resolution = %+v", graphite)
	}
	if !KnownAppTheme(AppThemeGraphite) || KnownAppTheme("missing") {
		t.Fatal("KnownAppTheme returned wrong answer")
	}
	if AppThemeLabel("missing") != "New York" || AppThemeID("Graphite") != AppThemeGraphite {
		t.Fatal("preset label/ID mapping is inconsistent")
	}
}

func TestAllAppThemesMeetContrastRequirements(t *testing.T) {
	for _, preset := range AppThemePresets() {
		for _, dark := range []bool{false, true} {
			resolved := ResolveAppTheme(preset.ID, dark)
			th := resolved.Theme
			for _, check := range []struct {
				name string
				fg   style.Color
				bg   style.Color
				min  float64
			}{
				{"text/background", th.Text, th.Background, 4.5},
				{"muted/surface", th.TextMuted, th.Surface, 4.5},
				{"strong border/background", th.BorderStrong, th.Background, 3},
				{"accent text/accent", th.AccentText, th.Accent, 4.5},
				{"danger text/danger", resolved.Tokens.OnDanger, th.Danger, 4.5},
			} {
				if got := themeContrast(check.fg, check.bg); got < check.min {
					t.Errorf("%s dark=%v %s contrast %.2f < %.1f", preset.ID, dark, check.name, got, check.min)
				}
			}
			if !th.Focus.IsSet() || !th.Danger.IsSet() {
				t.Errorf("%s dark=%v focus/danger token missing", preset.ID, dark)
			}
		}
	}
}

func TestNewYorkVisualBaseline(t *testing.T) {
	light := ResolveAppTheme(AppThemeNewYork, false).Theme
	if light.Dark || light.Background != style.Hex("#F6F5F1") || light.Accent != style.Hex("#1D5AA6") {
		t.Fatalf("New York light baseline changed: %+v", light)
	}
	dark := ResolveAppTheme(AppThemeNewYork, true).Theme
	if !dark.Dark || dark.Background != style.Hex("#101113") || dark.Accent != style.Hex("#7EA6E8") {
		t.Fatalf("New York dark baseline changed: %+v", dark)
	}
	if NewYork(false) != light || NewYork(true) != dark {
		t.Fatal("NewYork helper must resolve through the preset registry")
	}
	var _ *ui.Theme = light
}

func themeContrast(a, b style.Color) float64 {
	l1, l2 := themeLuminance(a), themeLuminance(b)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func themeLuminance(c style.Color) float64 {
	channel := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
}
