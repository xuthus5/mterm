package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/presentation/theme"
)

func isolateAppTerminalThemes(t *testing.T) string {
	t.Helper()
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	theme.InvalidateTerminalThemeCache()
	t.Cleanup(theme.InvalidateTerminalThemeCache)
	dir := filepath.Join(config, "ghostty", "themes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func openSettingsForTest(a *app) *fakeSettingsWindow {
	win := &fakeSettingsWindow{}
	a.newSettingsWin = func(onClosed func()) settingsWindowHandle {
		win.onClosed = onClosed
		return win
	}
	a.openSettings()
	return win
}

func TestSettingsAppearancePreviewCancelAndSave(t *testing.T) {
	a := uiAppFixture(t)
	mainBackground := &fakeThemeBackground{}
	a.mainWindowBackground = mainBackground
	win := openSettingsForTest(a)
	rev := a.rev.Peek()
	original := appSettings(a)

	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleRadio, "New York"); !ok {
		t.Fatal("settings page is missing the New York application theme option")
	}
	if _, ok := tt.AccessByRole(ui.RoleRadio, "Graphite"); !ok {
		t.Fatal("settings page is missing the Graphite application theme option")
	}
	if _, ok := tt.Find("Dracula"); ok {
		t.Fatal("Ghostty terminal themes must not appear in the application theme selector")
	}
	focusBefore := tt.Image()
	if err := tt.Focus("Graphite"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if imageDiff(focusBefore, tt.Image()) == 0 {
		t.Fatal("keyboard focus on an application theme radio is not visible")
	}

	if err := tt.Click("Graphite"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT085); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.appTheme.Peek() != theme.AppThemeGraphite || !a.dark.Peek() {
		t.Fatalf("preview appearance = preset %q dark %v", a.appTheme.Peek(), a.dark.Peek())
	}
	if a.windowBackground != "#0E1116" || mainBackground.Color() != "#0E1116" || win.background != "#0E1116" {
		t.Fatalf("preview backgrounds = app:%q main:%q settings:%q", a.windowBackground, mainBackground.Color(), win.background)
	}
	if got := appSettings(a); got.ThemePreset != original.ThemePreset || got.Dark != original.Dark {
		t.Fatal("preview wrote appearance settings to storage")
	}
	if a.rev.Peek() != rev {
		t.Fatal("appearance preview incremented rev")
	}

	if err := tt.Click(uiT098); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.appTheme.Peek() != theme.AppThemeNewYork || a.dark.Peek() || a.windowBackground != "#F6F5F1" {
		t.Fatalf("cancel did not restore appearance: preset=%q dark=%v bg=%q", a.appTheme.Peek(), a.dark.Peek(), a.windowBackground)
	}
	if got := appSettings(a); got.ThemePreset != original.ThemePreset || got.Dark != original.Dark {
		t.Fatal("cancel changed persisted appearance")
	}

	openSettingsForTest(a)
	tt = ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	if err := tt.Click("Graphite"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT085); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT050); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	got := appSettings(a)
	if got.ThemePreset != theme.AppThemeGraphite || !got.Dark {
		t.Fatalf("saved appearance = preset %q dark %v", got.ThemePreset, got.Dark)
	}
	if a.appTheme.Peek() != theme.AppThemeGraphite || !a.dark.Peek() {
		t.Fatal("save did not retain applied appearance")
	}
	if a.rev.Peek() != rev {
		t.Fatalf("theme-only save incremented rev from %d to %d", rev, a.rev.Peek())
	}
}

func TestMainDarkToggleKeepsSettingsDraftInSync(t *testing.T) {
	a := uiAppFixture(t)
	openSettingsForTest(a)
	original := appSettings(a)
	a.toggleTheme()
	if !a.dark.Peek() || !a.settingsForm.appDark.Peek() {
		t.Fatalf("main toggle draft mismatch: applied=%v draft=%v", a.dark.Peek(), a.settingsForm.appDark.Peek())
	}
	if got := appSettings(a); got.Dark != original.Dark {
		t.Fatal("main toggle persisted while settings preview was open")
	}
	a.cancelSettingsWindow()
	if a.dark.Peek() || a.settingsForm.appDark.Peek() {
		t.Fatal("cancel did not restore dark toggle and draft")
	}
}

func TestTerminalThemeSettingsModesSearchVirtualListAndKeyboard(t *testing.T) {
	dir := isolateAppTerminalThemes(t)
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsTab.Set(1)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	defer tt.Close()

	if _, ok := tt.Find(uiT1187); !ok {
		t.Fatal("terminal settings page is missing the terminal theme section")
	}
	if _, ok := tt.AccessByRole(ui.RoleRadio, uiT1191); !ok {
		t.Fatal("follow-app mode control is missing")
	}
	if _, ok := tt.Find(uiT1190); ok {
		t.Fatal("follow-app mode should not show a Ghostty theme picker")
	}
	if err := tt.Click(uiT1192); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f := a.settingsForm
	if f.terminalThemeMode.Peek() != model.TerminalThemeSingle ||
		f.terminalThemeLight.Peek() != defaultSingleTerminalTheme {
		t.Fatalf("single mode draft = mode:%q light:%q", f.terminalThemeMode.Peek(), f.terminalThemeLight.Peek())
	}

	if err := tt.Click(uiT1190); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	p := f.terminalPicker
	if !p.open.Peek() {
		t.Fatal("terminal theme picker did not open")
	}
	if _, ok := tt.AccessByRole(ui.RoleList, uiT1201); !ok {
		t.Fatal("terminal theme picker list has no accessible name")
	}
	names := p.names.Peek()
	if len(names) < 600 {
		t.Fatalf("theme catalog has %d entries, want 600+", len(names))
	}
	rendered := 0
	for _, text := range tt.Texts() {
		if slices.Contains(names, text) {
			rendered++
		}
	}
	if rendered == 0 || rendered >= 100 {
		t.Fatalf("rendered catalog rows = %d, want virtualized 1..99 of %d", rendered, len(names))
	}

	if err := tt.Focus(uiT1198); err != nil {
		t.Fatal(err)
	}
	tt.Type("Dracula")
	tt.Frame()
	if got := p.visible(); len(got) < 2 || got[0] != "Dracula" || !slices.Contains(got, "Dracula+") {
		t.Fatalf("search results = %v", got)
	}
	if p.selected.Peek() != "Dracula" {
		t.Fatalf("search selection = %q", p.selected.Peek())
	}
	if countImageColor(tt.Image(), "#282A36") == 0 {
		t.Fatal("terminal preview did not paint Dracula's resolved background")
	}
	const added = "ZZ Custom Refreshed Theme"
	if err := os.WriteFile(filepath.Join(dir, added), []byte("background = #123456\nforeground = #FFFFFF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(p.names.Peek(), added) {
		t.Fatal("picker rescanned the theme directory before explicit refresh")
	}
	if err := tt.Click(uiT1202); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Contains(p.names.Peek(), added) {
		t.Fatal("refresh did not discover the new user theme")
	}
	if err := tt.Focus(uiT1198); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if p.open.Peek() || f.terminalThemeLight.Peek() != "Dracula" {
		t.Fatalf("Enter confirm = open:%v light:%q", p.open.Peek(), f.terminalThemeLight.Peek())
	}

	if err := tt.Click(uiT1190); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Focus(uiT1198); err != nil {
		t.Fatal(err)
	}
	tt.Type("Monokai")
	tt.Frame()
	if p.selected.Peek() == "" || p.selected.Peek() == "Dracula" {
		t.Fatalf("second search did not update selection: %q", p.selected.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if p.open.Peek() || f.terminalThemeLight.Peek() != "Dracula" {
		t.Fatalf("Escape cancel changed draft: open:%v light:%q", p.open.Peek(), f.terminalThemeLight.Peek())
	}

	saveSettingsInTest(t, a)
	if got := appSettings(a).TerminalTheme; got.Mode != model.TerminalThemeSingle || got.Light != "Dracula" {
		t.Fatalf("saved terminal theme = %+v", got)
	}
	a.loadSettingsForm()
	if f.terminalThemeMode.Peek() != model.TerminalThemeSingle || f.terminalThemeLight.Peek() != "Dracula" {
		t.Fatalf("reloaded terminal theme = mode:%q light:%q", f.terminalThemeMode.Peek(), f.terminalThemeLight.Peek())
	}
}

func TestAppThemePreviewCardResolvesSelectedVariantColors(t *testing.T) {
	a := uiAppFixture(t)
	a.settingsForm.appTheme.Set(theme.AppThemeGraphite)
	a.settingsForm.appDark.Set(true)
	tt := ui.NewTesterWith(func() { a.appThemePreviewCard()() }, 420, 120, ui.TesterOptions{})
	tt.Frame()
	if countImageColor(tt.Image(), "#0E1116") == 0 {
		t.Fatal("dark Graphite preview did not use the resolved background")
	}
	if countImageColor(tt.Image(), "#FF8275") == 0 {
		t.Fatal("dark Graphite preview did not use the resolved danger color")
	}
	a.settingsForm.appDark.Set(false)
	tt.Frame()
	if countImageColor(tt.Image(), "#F4F5F7") == 0 || countImageColor(tt.Image(), "#B42318") == 0 {
		t.Fatal("light Graphite preview did not update resolved colors")
	}
}

func TestTerminalThemePickerArrowKeysAndFocusRestore(t *testing.T) {
	isolateAppTerminalThemes(t)
	a := uiAppFixture(t)
	openSettingsForTest(a)
	a.settingsTab.Set(1)
	a.settingsForm.terminalThemeMode.Set(model.TerminalThemeSingle)
	a.settingsForm.terminalThemeLight.Set("Dracula")
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiT1190); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	p := a.settingsForm.terminalPicker
	p.query.Set("Dracula")
	tt.Frame()
	if err := tt.Focus(uiT1201); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if got := p.selected.Peek(); got != "Dracula+" {
		t.Fatalf("Down selected %q, want Dracula+", got)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if got := p.selected.Peek(); got != "Dracula" {
		t.Fatalf("Up selected %q, want Dracula", got)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if p.open.Peek() || a.settingsForm.terminalThemeLight.Peek() != "Dracula" {
		t.Fatalf("Enter did not confirm: open=%v light=%q", p.open.Peek(), a.settingsForm.terminalThemeLight.Peek())
	}
	if !tt.Focused(uiT1190) {
		t.Fatal("closing the picker did not restore focus to its trigger")
	}
}

func TestTerminalThemePickerLongNameDoesNotOverlap(t *testing.T) {
	dir := isolateAppTerminalThemes(t)
	longName := "zz-" + strings.Repeat("long-terminal-theme-name-", 5)
	if err := os.WriteFile(filepath.Join(dir, longName), []byte("background = #102030\nforeground = #F0F0F0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsForm.terminalThemeMode.Set(model.TerminalThemeSingle)
	a.settingsForm.terminalThemeLight.Set(longName)
	a.settingsTab.Set(1)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiT1190); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	p := a.settingsForm.terminalPicker
	p.query.Set("zz-")
	tt.Frame()
	if p.selected.Peek() != longName {
		t.Fatalf("selected = %q, want long theme", p.selected.Peek())
	}

	var rowName ui.AccessInfo
	found := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleText && info.Name == longName {
			if !found || info.Bounds.X < rowName.Bounds.X {
				rowName, found = info, true
			}
		}
	}
	if !found {
		t.Fatal("long theme row was not rendered")
	}
	status := textAccessInfo(t, tt, uiT1216)
	assertColumnsOrdered(t, "theme name", rowName.Bounds, "current status", status.Bounds)
	if rowName.Bounds.W <= 0 || rowName.Bounds.W > 320 {
		t.Fatalf("long theme name was not clipped to the flexible column: %+v", rowName.Bounds)
	}
	preview := accessInfo(t, tt, uiT1218)
	if rowName.Bounds.X+rowName.Bounds.W > preview.Bounds.X+0.01 {
		t.Fatalf("long theme row escaped its list column: row=%+v preview=%+v", rowName.Bounds, preview.Bounds)
	}
}

func TestTerminalThemeMissingWarningAndFallbackPreview(t *testing.T) {
	isolateAppTerminalThemes(t)
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsForm.terminalThemeMode.Set(model.TerminalThemeSingle)
	a.settingsForm.terminalThemeLight.Set("Missing User Theme")
	a.settingsTab.Set(1)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	defer tt.Close()
	if _, ok := tt.Find(uiT1203); !ok {
		t.Fatalf("settings page did not show fallback warning: %v", tt.Texts())
	}
	if err := tt.Click(uiT1190); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	p := a.settingsForm.terminalPicker
	p.selected.Set("Missing User Theme")
	tt.Frame()
	if _, ok := tt.Find(uiT1203); !ok {
		t.Fatal("picker did not show missing theme fallback warning")
	}
	if p.catalog.Preview("Missing User Theme", false).Theme == nil {
		t.Fatal("missing theme preview returned nil instead of New York fallback")
	}
}

func TestSettingsUnknownAppThemeShowsFallbackWarning(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsForm.appTheme.Set("legacy-preset")
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	defer tt.Close()
	warning := fmt.Sprintf(uiT1186, "legacy-preset")
	if _, ok := tt.Find(warning); !ok {
		t.Fatalf("unknown preset warning missing: %v", tt.Texts())
	}
	a.appTheme.Set("legacy-preset")
	if got := a.theme().Background; got != theme.ResolveAppTheme(theme.AppThemeNewYork, false).Theme.Background {
		t.Fatalf("unknown preset did not render New York fallback: %v", got)
	}
}

func TestSettingsRejectIncompleteTerminalThemeDraft(t *testing.T) {
	isolateAppTerminalThemes(t)
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsForm.terminalThemeMode.Set(model.TerminalThemeSingle)
	a.settingsForm.terminalThemeLight.Set("")
	tt := ui.NewTester(func() { a.saveSettingsForm() }, 320, 200)
	tt.Frame()
	if got := appSettings(a).TerminalTheme.Mode; got != model.TerminalThemeFollowApp {
		t.Fatalf("incomplete draft was saved as mode %q", got)
	}
}

func TestResetSettingsRestoresThemeDefaults(t *testing.T) {
	a := uiAppFixture(t)
	custom := model.DefaultSettings()
	custom.ThemePreset = theme.AppThemeGraphite
	custom.Dark = true
	custom.TerminalTheme = model.TerminalThemeSettings{
		Mode: model.TerminalThemeDual, Light: "Catppuccin Latte", Dark: "Catppuccin Mocha",
	}
	if err := a.services.Settings.Save(custom); err != nil {
		t.Fatal(err)
	}
	a.appTheme.Set(custom.ThemePreset)
	a.dark.Set(custom.Dark)
	a.terminalThemeSettings.Set(custom.TerminalTheme)
	a.loadSettingsForm()
	tt := ui.NewTester(func() { a.resetSettings() }, 320, 200)
	tt.Frame()
	if got := appSettings(a); got.ThemePreset != model.ThemePresetNewYork || got.Dark ||
		got.TerminalTheme.Mode != model.TerminalThemeFollowApp {
		t.Fatalf("reset did not restore theme defaults: %+v", got)
	}
	if a.appTheme.Peek() != model.ThemePresetNewYork || a.dark.Peek() ||
		a.terminalThemeSettings.Peek().Mode != model.TerminalThemeFollowApp {
		t.Fatalf("reset applied state = preset:%q dark:%v terminal:%+v", a.appTheme.Peek(), a.dark.Peek(), a.terminalThemeSettings.Peek())
	}
	if a.settingsForm.appTheme.Peek() != model.ThemePresetNewYork || a.settingsForm.appDark.Peek() ||
		a.settingsForm.terminalThemeMode.Peek() != model.TerminalThemeFollowApp {
		t.Fatal("reset did not reload theme form defaults")
	}
}
