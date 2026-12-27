package model

import (
	"strings"
	"testing"
)

func TestDefaultTerminalFontAndLegacyMigration(t *testing.T) {
	def := DefaultSettings()
	if def.AppFontFamily != DefaultAppFontFamily || def.AppFontSize != DefaultAppFontSize {
		t.Fatalf("default application font = %q/%v", def.AppFontFamily, def.AppFontSize)
	}
	if def.FontFamily != "Consolas,'Courier New','Droid Sans Mono', monospace" || def.FontSize != 16 ||
		def.TerminalConfigVersion != 2 {
		t.Fatalf("default terminal font = %+v", def)
	}

	legacy := def
	legacy.TerminalConfigVersion = 1
	legacy.FontFamily = "JetBrains Mono"
	legacy.FontSize = 13
	migrated, warnings := NormalizeSettings(legacy)
	if migrated.FontFamily != def.FontFamily || migrated.FontSize != def.FontSize ||
		migrated.TerminalConfigVersion != def.TerminalConfigVersion || len(warnings) != 0 {
		t.Fatalf("legacy defaults migrated=%+v warnings=%v", migrated, warnings)
	}

	custom := legacy
	custom.FontFamily = "Fira Code"
	custom.FontSize = 14
	preserved, warnings := NormalizeSettings(custom)
	if preserved.FontFamily != "Fira Code" || preserved.FontSize != 14 ||
		preserved.TerminalConfigVersion != def.TerminalConfigVersion || len(warnings) != 0 {
		t.Fatalf("custom font was overwritten: %+v warnings=%v", preserved, warnings)
	}
}

func TestApplicationAndTerminalFontNormalization(t *testing.T) {
	def := DefaultSettings()
	custom := def
	custom.AppFontFamily = "Noto Serif CJK SC, serif"
	custom.AppFontSize = 14
	custom.FontFamily = "Fira Code"
	custom.FontSize = 18
	got, warnings := NormalizeSettings(custom)
	if got.AppFontFamily != custom.AppFontFamily || got.AppFontSize != 14 ||
		got.FontFamily != custom.FontFamily || got.FontSize != 18 || len(warnings) != 0 {
		t.Fatalf("independent fonts normalized to %+v, warnings=%v", got, warnings)
	}

	invalid := def
	invalid.AppFontFamily = "bad\x00font"
	invalid.AppFontSize = MaxAppFontSize + 1
	got, warnings = NormalizeSettings(invalid)
	if got.AppFontFamily != def.AppFontFamily || got.AppFontSize != def.AppFontSize || len(warnings) < 2 {
		t.Fatalf("invalid application font normalized to %+v, warnings=%v", got, warnings)
	}
	if got.FontFamily != def.FontFamily || got.FontSize != def.FontSize {
		t.Fatalf("application font normalization changed terminal font: %+v", got)
	}
}

func TestDefaultThemeSettings(t *testing.T) {
	def := DefaultSettings()
	if def.ThemePreset != ThemePresetNewYork || def.Dark {
		t.Fatalf("default appearance = preset %q dark %v", def.ThemePreset, def.Dark)
	}
	if def.HistoryMaxEntries != 1000 {
		t.Fatalf("default history limit = %d, want 1000", def.HistoryMaxEntries)
	}
	if def.TerminalTheme != (TerminalThemeSettings{Mode: TerminalThemeFollowApp}) {
		t.Fatalf("default terminal theme = %+v", def.TerminalTheme)
	}
}

func TestHistoryLimitNormalization(t *testing.T) {
	def := DefaultSettings()
	for _, invalid := range []int{0, -1, HistoryMaxEntries + 1} {
		cfg := def
		cfg.HistoryMaxEntries = invalid
		got, warnings := NormalizeSettings(cfg)
		if got.HistoryMaxEntries != HistoryDefaultMaxEntries || len(warnings) == 0 {
			t.Fatalf("history limit %d normalized to %d with warnings %v", invalid, got.HistoryMaxEntries, warnings)
		}
	}
	cfg := def
	cfg.HistoryMaxEntries = 2500
	got, warnings := NormalizeSettings(cfg)
	if got.HistoryMaxEntries != 2500 || len(warnings) != 0 {
		t.Fatalf("valid history limit = %d warnings=%v", got.HistoryMaxEntries, warnings)
	}
}

func TestReconnectContentNormalization(t *testing.T) {
	def := DefaultSettings()
	if def.ReconnectContent != ReconnectContentClear {
		t.Fatalf("default reconnect content = %q, want %q", def.ReconnectContent, ReconnectContentClear)
	}
	cases := []struct {
		name     string
		in       string
		want     string
		wantWarn bool
	}{
		{name: "empty", in: "", want: ReconnectContentClear},
		{name: "clear", in: ReconnectContentClear, want: ReconnectContentClear},
		{name: "preserve", in: ReconnectContentPreserve, want: ReconnectContentPreserve},
		{name: "invalid", in: "keep-buffer", want: ReconnectContentClear, wantWarn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := def
			settings.ReconnectContent = tc.in
			got, warnings := NormalizeSettings(settings)
			if got.ReconnectContent != tc.want {
				t.Fatalf("reconnect content = %q, want %q", got.ReconnectContent, tc.want)
			}
			if tc.wantWarn != (len(warnings) > 0) {
				t.Fatalf("warnings = %v, wantWarn=%v", warnings, tc.wantWarn)
			}
		})
	}
}

func TestTerminalThemeNormalization(t *testing.T) {
	base := DefaultSettings()
	cases := []struct {
		name     string
		in       TerminalThemeSettings
		wantMode string
		wantWarn bool
	}{
		{name: "default-empty", in: TerminalThemeSettings{}, wantMode: TerminalThemeFollowApp},
		{name: "single-valid", in: TerminalThemeSettings{Mode: TerminalThemeSingle, Light: " Dracula "}, wantMode: TerminalThemeSingle},
		{name: "single-missing-light", in: TerminalThemeSettings{Mode: TerminalThemeSingle}, wantMode: TerminalThemeFollowApp, wantWarn: true},
		{name: "dual-valid", in: TerminalThemeSettings{Mode: TerminalThemeDual, Light: "Catppuccin Latte", Dark: "Catppuccin Mocha"}, wantMode: TerminalThemeDual},
		{name: "dual-missing-dark", in: TerminalThemeSettings{Mode: TerminalThemeDual, Light: "Dracula"}, wantMode: TerminalThemeFollowApp, wantWarn: true},
		{name: "unknown-mode", in: TerminalThemeSettings{Mode: "anything", Light: "Dracula"}, wantMode: TerminalThemeFollowApp, wantWarn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := base
			settings.TerminalTheme = tc.in
			got, warnings := NormalizeSettings(settings)
			if got.TerminalTheme.Mode != tc.wantMode {
				t.Fatalf("mode = %q, want %q", got.TerminalTheme.Mode, tc.wantMode)
			}
			if tc.wantWarn && len(warnings) == 0 {
				t.Fatal("expected a normalization warning")
			}
			if !tc.wantWarn && len(warnings) != 0 {
				t.Fatalf("unexpected warnings: %v", warnings)
			}
			if tc.name == "single-valid" && got.TerminalTheme.Light != "Dracula" {
				t.Fatalf("theme name not trimmed: %q", got.TerminalTheme.Light)
			}
		})
	}
}

func TestTerminalThemeNameSafetyAndPresetFallback(t *testing.T) {
	settings := DefaultSettings()
	settings.ThemePreset = "future-preset"
	settings.Dark = true
	settings.TerminalTheme = TerminalThemeSettings{
		Mode: TerminalThemeDual, Light: "../etc/passwd", Dark: "Bad\x00Name",
	}
	got, warnings := NormalizeSettings(settings)
	if got.ThemePreset != "future-preset" || !got.Dark {
		t.Fatalf("unknown preset should stay for presentation fallback: %+v", got)
	}
	if got.TerminalTheme.Mode != TerminalThemeFollowApp || got.TerminalTheme.Light != "" || got.TerminalTheme.Dark != "" {
		t.Fatalf("unsafe terminal names were not cleared: %+v", got.TerminalTheme)
	}
	if len(warnings) == 0 {
		t.Fatal("unsafe terminal names produced no warning")
	}
	if name := NormalizeTerminalThemeName(strings.Repeat("x", 513)); name != "" {
		t.Fatal("overlong theme name was accepted")
	}
	if name := NormalizeTerminalThemeName("Catppuccin Mocha"); name != "Catppuccin Mocha" {
		t.Fatalf("valid name changed to %q", name)
	}

	unknown := DefaultSettings()
	unknown.TerminalTheme = TerminalThemeSettings{
		Mode: TerminalThemeDual, Light: "Future Light", Dark: "Future Dark",
	}
	preserved, warnings := NormalizeSettings(unknown)
	if len(warnings) != 0 || preserved.TerminalTheme != unknown.TerminalTheme {
		t.Fatalf("safe unknown terminal theme names were not preserved: %+v warnings=%v", preserved.TerminalTheme, warnings)
	}
}
