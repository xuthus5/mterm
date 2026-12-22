package theme

import (
	"log"
	"strings"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"

	"mterm/internal/domain/model"
)

// TerminalThemeResolution is the resolved terminal theme pair for one
// terminal configuration.
type TerminalThemeResolution struct {
	Light    *terminal.Theme
	Dark     *terminal.Theme
	Warnings []string
}

// TerminalThemePreview is the lazy preview result for one selectable theme.
type TerminalThemePreview struct {
	Theme    *terminal.Theme
	Warnings []string
}

// TerminalPreviewColors is the effective palette a terminal renderer would
// use for a resolved theme, including the documented fallbacks for colors a
// Ghostty theme leaves unset. The settings preview consumes this type rather
// than reimplementing terminal color fallback rules in the UI.
type TerminalPreviewColors struct {
	Background, Foreground                                 style.Color
	Cursor, CursorText                                     style.Color
	Selection, SelectionText                               style.Color
	Search, SearchText, SearchSelected, SearchSelectedText style.Color
	Palette                                                [16]style.Color
}

type terminalThemeCacheEntry struct {
	theme    *terminal.Theme
	err      error
	warnings []string
}

var terminalThemeCache struct {
	sync.Mutex
	parsed map[string]terminalThemeCacheEntry
	slots  map[string]TerminalThemePreview
	app    map[string]TerminalThemeResolution
}

// TerminalThemeCatalog is a selector-session snapshot of Ghostty theme names.
// Names are discovered once and only refreshed explicitly; previews are
// resolved lazily and cached by the shared terminal theme cache.
type TerminalThemeCatalog struct {
	mu     sync.Mutex
	names  []string
	loaded bool
}

// NewTerminalThemeCatalog creates an empty catalog snapshot.
func NewTerminalThemeCatalog() *TerminalThemeCatalog { return &TerminalThemeCatalog{} }

// TerminalThemeNames returns the Ghostty built-in and user theme names in
// the plugin's deterministic display order. UI code should prefer a
// TerminalThemeCatalog so opening or filtering a picker never rescans disk.
func TerminalThemeNames() []string {
	return terminal.GhosttyThemes()
}

// Names returns the catalog snapshot, discovering Ghostty themes once per
// selector session.
func (c *TerminalThemeCatalog) Names() []string {
	if c == nil {
		return TerminalThemeNames()
	}
	c.mu.Lock()
	if !c.loaded {
		c.names = terminal.GhosttyThemes()
		c.loaded = true
	}
	out := append([]string(nil), c.names...)
	c.mu.Unlock()
	return out
}

// Refresh invalidates parsed theme and preview caches, then discovers the
// Ghostty user and built-in theme directories again.
func (c *TerminalThemeCatalog) Refresh() []string {
	InvalidateTerminalThemeCache()
	if c == nil {
		return TerminalThemeNames()
	}
	c.mu.Lock()
	c.loaded = false
	c.names = nil
	c.mu.Unlock()
	return c.Names()
}

// Preview resolves one theme lazily for the selector's preview card. Missing,
// unsafe or malformed names fall back to NewYorkTerminal for the requested
// appearance and return a warning.
func (c *TerminalThemeCatalog) Preview(name string, dark bool) TerminalThemePreview {
	return ResolveTerminalThemeName(name, dark)
}

// PreviewColors returns the effective colors for th with the same fallback
// semantics MyGo's terminal renderer uses.
func PreviewColors(th *terminal.Theme) TerminalPreviewColors {
	if th == nil {
		th = NewYorkTerminal(false)
	}
	bg := th.Background
	if bg.A == 0 {
		bg = style.Hex("#FFFFFF")
	}
	fg := th.Foreground
	if fg.A == 0 {
		fg = style.Hex("#000000")
	}
	withDefault := func(c, fallback style.Color) style.Color {
		if c.A == 0 {
			return fallback
		}
		return c
	}
	out := TerminalPreviewColors{
		Background:         bg,
		Foreground:         fg,
		Cursor:             withDefault(th.Cursor, fg),
		CursorText:         withDefault(th.CursorText, bg),
		Selection:          withDefault(th.Selection, fg.Alpha(0.3)),
		SelectionText:      withDefault(th.SelectionText, fg),
		Search:             withDefault(th.Search, style.Hex("#FFE082")),
		SearchText:         withDefault(th.SearchText, style.Hex("#000000")),
		SearchSelected:     withDefault(th.SearchSelected, style.Hex("#F2A57E")),
		SearchSelectedText: withDefault(th.SearchSelectedText, style.Hex("#000000")),
	}
	for i, c := range th.Palette {
		if c.A == 0 {
			c = fg
		}
		out.Palette[i] = c
	}
	return out
}

// FilterTerminalThemeNames filters names case-insensitively. Prefix matches
// come before contains matches while preserving the catalog order within
// each group.
func FilterTerminalThemeNames(names []string, query string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return append([]string(nil), names...)
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if strings.HasPrefix(strings.ToLower(name), q) {
			out = append(out, name)
		}
	}
	for _, name := range names {
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, q) && strings.Contains(lower, q) {
			out = append(out, name)
		}
	}
	return out
}

// ResolveTerminalThemeName resolves one catalog theme name into a concrete
// theme and caches the result until InvalidateTerminalThemeCache is called.
func ResolveTerminalThemeName(name string, dark bool) TerminalThemePreview {
	name = model.NormalizeTerminalThemeName(name)
	key := name + "\x00" + boolKey(dark)
	terminalThemeCache.Lock()
	if terminalThemeCache.slots != nil {
		if cached, ok := terminalThemeCache.slots[key]; ok {
			terminalThemeCache.Unlock()
			return cloneTerminalThemePreview(cached)
		}
	}
	terminalThemeCache.Unlock()

	res := TerminalThemePreview{}
	if name == "" {
		res.Theme = NewYorkTerminal(dark)
		res.Warnings = []string{WarningTerminalThemeFallback}
	} else if th, err := cachedGhosttyTheme(name); err != nil {
		res.Theme = NewYorkTerminal(dark)
		res.Warnings = []string{WarningTerminalThemeFallback}
	} else {
		res.Theme = th
	}

	terminalThemeCache.Lock()
	if terminalThemeCache.slots == nil {
		terminalThemeCache.slots = map[string]TerminalThemePreview{}
	}
	if cached, ok := terminalThemeCache.slots[key]; ok {
		terminalThemeCache.Unlock()
		return cloneTerminalThemePreview(cached)
	}
	terminalThemeCache.slots[key] = res
	terminalThemeCache.Unlock()
	return cloneTerminalThemePreview(res)
}

// ResolveTerminalThemes resolves follow_app, single, and dual terminal theme
// settings into the pair MyGo's terminal expects. It never returns nil
// themes for follow_app or dual; missing or malformed choices fall back to
// NewYorkTerminal and produce a warning.
func ResolveTerminalThemes(settings model.Settings) TerminalThemeResolution {
	t := settings.TerminalTheme
	mode := strings.TrimSpace(t.Mode)
	if mode == "" {
		mode = model.TerminalThemeFollowApp
	}
	lightName := model.NormalizeTerminalThemeName(t.Light)
	darkName := model.NormalizeTerminalThemeName(t.Dark)
	cacheKey := strings.Join([]string{mode, lightName, darkName, strings.TrimSpace(settings.ThemePreset)}, "\x00")
	terminalThemeCache.Lock()
	if terminalThemeCache.app != nil {
		if cached, ok := terminalThemeCache.app[cacheKey]; ok {
			terminalThemeCache.Unlock()
			return cloneTerminalResolution(cached)
		}
	}
	terminalThemeCache.Unlock()

	res := TerminalThemeResolution{}
	switch mode {
	case model.TerminalThemeFollowApp:
		res = resolveFollowAppTerminalTheme(settings.ThemePreset)
	case model.TerminalThemeSingle:
		name := lightName
		if name == "" {
			res.Light, res.Dark = NewYorkTerminal(false), NewYorkTerminal(true)
			res.Warnings = append(res.Warnings, WarningTerminalThemeFallback)
			break
		}
		preview := ResolveTerminalThemeName(name, false)
		if len(preview.Warnings) > 0 {
			res.Light, res.Dark = NewYorkTerminal(false), NewYorkTerminal(true)
			res.Warnings = append(res.Warnings, preview.Warnings...)
			break
		}
		res.Light = preview.Theme
	case model.TerminalThemeDual:
		light := ResolveTerminalThemeName(lightName, false)
		dark := ResolveTerminalThemeName(darkName, true)
		res.Light, res.Dark = light.Theme, dark.Theme
		res.Warnings = append(res.Warnings, light.Warnings...)
		res.Warnings = append(res.Warnings, dark.Warnings...)
	default:
		res = resolveFollowAppTerminalTheme(settings.ThemePreset)
		res.Warnings = append(res.Warnings, WarningTerminalThemeFallback)
	}

	terminalThemeCache.Lock()
	if terminalThemeCache.app == nil {
		terminalThemeCache.app = map[string]TerminalThemeResolution{}
	}
	if cached, ok := terminalThemeCache.app[cacheKey]; ok {
		terminalThemeCache.Unlock()
		return cloneTerminalResolution(cached)
	}
	terminalThemeCache.app[cacheKey] = cloneTerminalResolution(res)
	terminalThemeCache.Unlock()
	return cloneTerminalResolution(res)
}

// InvalidateTerminalThemeCache clears parsed Ghostty themes, preview slots
// and resolved terminal pairs. Directory refresh and settings reloads call
// this before reading theme names again.
func InvalidateTerminalThemeCache() {
	terminalThemeCache.Lock()
	terminalThemeCache.parsed = nil
	terminalThemeCache.slots = nil
	terminalThemeCache.app = nil
	terminalThemeCache.Unlock()
}

func resolveFollowAppTerminalTheme(preset string) TerminalThemeResolution {
	spec := appThemeSpec(preset)
	if spec.TerminalLight != nil && spec.TerminalDark != nil {
		return TerminalThemeResolution{Light: spec.TerminalLight, Dark: spec.TerminalDark}
	}
	return TerminalThemeResolution{Light: NewYorkTerminal(false), Dark: NewYorkTerminal(true)}
}

func cachedGhosttyTheme(name string) (*terminal.Theme, error) {
	name = model.NormalizeTerminalThemeName(name)
	if name == "" {
		return nil, errInvalidTerminalThemeName
	}
	terminalThemeCache.Lock()
	if terminalThemeCache.parsed != nil {
		if entry, ok := terminalThemeCache.parsed[name]; ok {
			terminalThemeCache.Unlock()
			return entry.theme, entry.err
		}
	}
	terminalThemeCache.Unlock()

	th, err := terminal.GhosttyTheme(name)
	if err != nil {
		log.Printf("terminal theme %q unavailable: %v", name, err)
	}
	entry := terminalThemeCacheEntry{theme: th, err: err}
	terminalThemeCache.Lock()
	if terminalThemeCache.parsed == nil {
		terminalThemeCache.parsed = map[string]terminalThemeCacheEntry{}
	}
	if existing, ok := terminalThemeCache.parsed[name]; ok {
		terminalThemeCache.Unlock()
		return existing.theme, existing.err
	}
	terminalThemeCache.parsed[name] = entry
	terminalThemeCache.Unlock()
	return th, err
}

type terminalThemeNameError string

func (e terminalThemeNameError) Error() string { return string(e) }

const errInvalidTerminalThemeName terminalThemeNameError = "terminal theme name is empty or unsafe"

func cloneTerminalResolution(in TerminalThemeResolution) TerminalThemeResolution {
	return TerminalThemeResolution{
		Light: in.Light, Dark: in.Dark,
		Warnings: append([]string(nil), in.Warnings...),
	}
}

func cloneTerminalThemePreview(in TerminalThemePreview) TerminalThemePreview {
	return TerminalThemePreview{
		Theme:    in.Theme,
		Warnings: append([]string(nil), in.Warnings...),
	}
}
