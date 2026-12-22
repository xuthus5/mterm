package theme

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"

	"mterm/internal/domain/model"
)

func isolateGhosttyThemes(t *testing.T) string {
	t.Helper()
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	InvalidateTerminalThemeCache()
	t.Cleanup(InvalidateTerminalThemeCache)
	return filepath.Join(config, "ghostty", "themes")
}

func TestResolveTerminalThemesModes(t *testing.T) {
	isolateGhosttyThemes(t)
	follow := ResolveTerminalThemes(model.Settings{
		ThemePreset:   AppThemeNewYork,
		TerminalTheme: model.TerminalThemeSettings{Mode: model.TerminalThemeFollowApp},
	})
	if len(follow.Warnings) != 0 || follow.Light.Background != NewYorkTerminal(false).Background ||
		follow.Dark.Background != NewYorkTerminal(true).Background {
		t.Fatalf("follow_app resolution = %+v", follow)
	}
	graphite := ResolveTerminalThemes(model.Settings{
		ThemePreset:   AppThemeGraphite,
		TerminalTheme: model.TerminalThemeSettings{Mode: model.TerminalThemeFollowApp},
	})
	if len(graphite.Warnings) != 0 || graphite.Light.Background != follow.Light.Background ||
		graphite.Dark.Background != follow.Dark.Background {
		t.Fatalf("preset without paired terminal palette did not fall back to New York: %+v", graphite)
	}

	singleBefore := ResolveTerminalThemes(model.Settings{
		ThemePreset: AppThemeNewYork,
		TerminalTheme: model.TerminalThemeSettings{
			Mode: model.TerminalThemeSingle, Light: "Dracula",
		},
	})
	if len(singleBefore.Warnings) != 0 || singleBefore.Dark != nil ||
		singleBefore.Light.Background != style.Hex("#282A36") {
		t.Fatalf("single resolution = %+v", singleBefore)
	}
	singleAfter := ResolveTerminalThemes(model.Settings{
		ThemePreset: AppThemeGraphite,
		TerminalTheme: model.TerminalThemeSettings{
			Mode: model.TerminalThemeSingle, Light: "Dracula",
		},
	})
	if singleAfter.Dark != nil || singleAfter.Light != singleBefore.Light {
		t.Fatal("single terminal theme changed with application preset")
	}

	dualBefore := ResolveTerminalThemes(model.Settings{
		ThemePreset: AppThemeNewYork,
		TerminalTheme: model.TerminalThemeSettings{
			Mode: model.TerminalThemeDual, Light: "Catppuccin Latte", Dark: "Catppuccin Mocha",
		},
	})
	if len(dualBefore.Warnings) != 0 || dualBefore.Light.Background != style.Hex("#EFF1F5") ||
		dualBefore.Dark.Background != style.Hex("#1E1E2E") {
		t.Fatalf("dual resolution = %+v", dualBefore)
	}
	dualAfter := ResolveTerminalThemes(model.Settings{
		ThemePreset: AppThemeGraphite,
		TerminalTheme: model.TerminalThemeSettings{
			Mode: model.TerminalThemeDual, Light: "Catppuccin Latte", Dark: "Catppuccin Mocha",
		},
	})
	if dualAfter.Light != dualBefore.Light || dualAfter.Dark != dualBefore.Dark {
		t.Fatal("dual terminal themes changed with application preset")
	}
}

func TestTerminalThemeFallbackAndUnsafeNames(t *testing.T) {
	directories := isolateGhosttyThemes(t)
	if err := os.MkdirAll(directories, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directories, "Broken Theme"), []byte("this is not a theme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Missing Theme", "Broken Theme", "../escape", "/etc/passwd", "bad\x00name"} {
		res := ResolveTerminalThemes(model.Settings{TerminalTheme: model.TerminalThemeSettings{
			Mode: model.TerminalThemeSingle, Light: name,
		}})
		if len(res.Warnings) == 0 || res.Light == nil || res.Dark == nil ||
			res.Light.Background != NewYorkTerminal(false).Background ||
			res.Dark.Background != NewYorkTerminal(true).Background {
			t.Fatalf("unsafe/missing theme %q fallback = %+v", name, res)
		}
	}
	dual := ResolveTerminalThemes(model.Settings{TerminalTheme: model.TerminalThemeSettings{
		Mode: model.TerminalThemeDual, Light: "Dracula", Dark: "Missing Dark",
	}})
	if len(dual.Warnings) == 0 || dual.Light.Background != style.Hex("#282A36") ||
		dual.Dark.Background != NewYorkTerminal(true).Background {
		t.Fatalf("per-slot dual fallback = %+v", dual)
	}
	invalidMode := ResolveTerminalThemes(model.Settings{TerminalTheme: model.TerminalThemeSettings{Mode: "custom"}})
	if len(invalidMode.Warnings) == 0 || invalidMode.Light.Background != NewYorkTerminal(false).Background {
		t.Fatalf("invalid mode fallback = %+v", invalidMode)
	}
}

func TestTerminalThemeCatalogOverrideAndRefresh(t *testing.T) {
	directories := isolateGhosttyThemes(t)
	if err := os.MkdirAll(directories, 0o755); err != nil {
		t.Fatal(err)
	}
	catalog := NewTerminalThemeCatalog()
	names := catalog.Names()
	if len(names) < 600 {
		t.Fatalf("built-in catalog has %d names, want 600+", len(names))
	}
	path := filepath.Join(directories, "Dracula")
	writeTheme := func(background string) {
		t.Helper()
		data := []byte("background = " + background + "\nforeground = #F0F0F0\n")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeTheme("#112233")
	refreshed := catalog.Refresh()
	if count := countString(refreshed, "Dracula"); count != 1 {
		t.Fatalf("Dracula appears %d times after override refresh", count)
	}
	if got := catalog.Preview("Dracula", false).Theme.Background; got != style.Hex("#112233") {
		t.Fatalf("user override background = %v", got)
	}
	writeTheme("#445566")
	if got := catalog.Preview("Dracula", false).Theme.Background; got != style.Hex("#112233") {
		t.Fatalf("preview cache was not used: %v", got)
	}
	catalog.Refresh()
	if got := catalog.Preview("Dracula", false).Theme.Background; got != style.Hex("#445566") {
		t.Fatalf("refresh did not pick up changed file: %v", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	catalog.Refresh()
	if got := catalog.Preview("Dracula", false).Theme.Background; got != style.Hex("#282A36") {
		t.Fatalf("deleted override did not restore built-in theme: %v", got)
	}
}

func TestFilterTerminalThemeNamesPrefersPrefix(t *testing.T) {
	names := []string{"Catppuccin Mocha", "Dracula", "Monokai", "Tokyo Night", "One Mono"}
	got := FilterTerminalThemeNames(names, "mo")
	want := []string{"Monokai", "Catppuccin Mocha", "One Mono"}
	if !slices.Equal(got, want) {
		t.Fatalf("filtered = %v, want %v", got, want)
	}
	if got := FilterTerminalThemeNames(names, ""); !slices.Equal(got, names) {
		t.Fatalf("empty query = %v", got)
	}
}

func TestTerminalPreviewColorsFillDocumentedDefaults(t *testing.T) {
	colors := PreviewColors(&terminal.Theme{
		Background: style.Hex("#102030"), Foreground: style.Hex("#F0F0F0"),
	})
	checks := []style.Color{
		colors.Cursor, colors.CursorText, colors.Selection, colors.SelectionText,
		colors.Search, colors.SearchText, colors.SearchSelected, colors.SearchSelectedText,
	}
	for i, c := range checks {
		if c.A == 0 {
			t.Errorf("preview fallback color %d is unset", i)
		}
	}
	if colors.Selection == colors.Foreground {
		t.Fatal("selection must be translucent when the theme leaves it unset")
	}
}

func countString(values []string, target string) int {
	n := 0
	for _, value := range values {
		if strings.EqualFold(value, target) {
			n++
		}
	}
	return n
}
