package app

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
	"mterm/internal/presentation/theme"
)

type fakeThemeBackground struct {
	mu    sync.Mutex
	color string
	sets  int
}

func (f *fakeThemeBackground) SetBackgroundColor(color string) error {
	f.mu.Lock()
	f.color = color
	f.sets++
	f.mu.Unlock()
	return nil
}

func (f *fakeThemeBackground) Color() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.color
}

type recordingTerminalThemeCall struct {
	light *terminal.Theme
	dark  *terminal.Theme
}

type recordingTerminal struct {
	*fakes.Terminal
	mu    sync.Mutex
	calls []recordingTerminalThemeCall
}

func newRecordingTerminal() *recordingTerminal {
	return &recordingTerminal{Terminal: fakes.NewTerminal()}
}

func (t *recordingTerminal) SetTheme(light, dark *terminal.Theme) {
	t.mu.Lock()
	t.calls = append(t.calls, recordingTerminalThemeCall{light: light, dark: dark})
	t.mu.Unlock()
}

func (t *recordingTerminal) resetThemeCalls() {
	t.mu.Lock()
	t.calls = nil
	t.mu.Unlock()
}

func (t *recordingTerminal) themeCalls() []recordingTerminalThemeCall {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]recordingTerminalThemeCall(nil), t.calls...)
}

type recordingTerminalPort struct {
	mu      sync.Mutex
	result  *recordingTerminal
	created []application.TerminalSpec
}

func (p *recordingTerminalPort) Create(spec application.TerminalSpec) (application.Terminal, error) {
	p.mu.Lock()
	p.created = append(p.created, spec)
	result := p.result
	p.mu.Unlock()
	if result == nil {
		result = newRecordingTerminal()
	}
	return result, nil
}

func TestApplyThemeSyncsWindowsAndBackgroundWithoutRev(t *testing.T) {
	a := uiAppFixture(t)
	mainBackground := &fakeThemeBackground{}
	settingsWindow := &fakeSettingsWindow{}
	a.mainWindowBackground = mainBackground
	a.settingsWin = settingsWindow
	rev := a.rev.Peek()

	a.appTheme.Set(theme.AppThemeGraphite)
	a.dark.Set(true)
	mainTester := ui.NewTesterWith(func() { a.view(nil) }, 900, 640, ui.TesterOptions{})
	mainTester.Frame()
	settingsTester := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	settingsTester.Frame()

	const darkBackground = "#0E1116"
	if got := a.windowBackground; got != darkBackground || mainBackground.Color() != darkBackground ||
		settingsWindow.background != darkBackground {
		t.Fatalf("dark backgrounds = app:%q main:%q settings:%q", got, mainBackground.Color(), settingsWindow.background)
	}
	if countImageColor(mainTester.Image(), darkBackground) == 0 || countImageColor(settingsTester.Image(), darkBackground) == 0 {
		t.Fatal("themed dark background was not painted in both windows")
	}

	a.dark.Set(false)
	mainTester.Frame()
	settingsTester.Frame()
	const lightBackground = "#F4F5F7"
	if got := a.windowBackground; got != lightBackground || mainBackground.Color() != lightBackground ||
		settingsWindow.background != lightBackground {
		t.Fatalf("light backgrounds = app:%q main:%q settings:%q", got, mainBackground.Color(), settingsWindow.background)
	}
	if countImageColor(mainTester.Image(), lightBackground) == 0 || countImageColor(settingsTester.Image(), lightBackground) == 0 {
		t.Fatal("themed light background was not painted in both windows")
	}
	if a.rev.Peek() != rev {
		t.Fatalf("theme changes incremented rev from %d to %d", rev, a.rev.Peek())
	}
}

func TestThemeSwitchUpdatesExistingTerminalsWithoutRebuild(t *testing.T) {
	port := &recordingTerminalPort{result: newRecordingTerminal()}
	a, h := newHarnessAppWithTerminalPort(t, port)
	h.ssh.DialFunc = func(context.Context, application.SSHRequest) (application.SSHConn, error) {
		return &fakes.SSHConn{}, nil
	}
	a.appTheme.Set(theme.AppThemeNewYork)
	a.dark.Set(false)
	a.terminalThemeSettings.Set(model.TerminalThemeSettings{Mode: model.TerminalThemeFollowApp})
	a.applyTheme()

	host := model.Host{ID: "h1", Name: "web", Addr: "127.0.0.1", Port: 22, User: "deploy", Auth: model.AuthAgent}
	a.services.Connections.Open("h1", "h1", host, false)
	term := waitForRecordingTerminal(t, a, h)
	rev := a.rev.Peek()
	term.resetThemeCalls()

	a.appTheme.Set(theme.AppThemeGraphite)
	a.dark.Set(true)
	a.applyTheme()
	calls := term.themeCalls()
	if len(calls) != 1 || calls[0].light == nil || calls[0].dark == nil {
		t.Fatalf("follow_app preset switch theme calls = %+v", calls)
	}

	term.resetThemeCalls()
	a.terminalThemeSettings.Set(model.TerminalThemeSettings{Mode: model.TerminalThemeSingle, Light: "Dracula"})
	a.appTheme.Set(theme.AppThemeNewYork)
	a.dark.Set(false)
	a.applyTheme()
	calls = term.themeCalls()
	if len(calls) != 1 || calls[0].light == nil || calls[0].dark != nil {
		t.Fatalf("single terminal theme calls = %+v", calls)
	}
	term.resetThemeCalls()
	a.appTheme.Set(theme.AppThemeGraphite)
	a.dark.Set(true)
	a.applyTheme()
	if calls := term.themeCalls(); len(calls) != 0 {
		t.Fatalf("single theme changed after app preset switch: %+v", calls)
	}

	term.resetThemeCalls()
	a.terminalThemeSettings.Set(model.TerminalThemeSettings{
		Mode: model.TerminalThemeDual, Light: "Catppuccin Latte", Dark: "Catppuccin Mocha",
	})
	a.applyTheme()
	calls = term.themeCalls()
	if len(calls) != 1 || calls[0].light == nil || calls[0].dark == nil {
		t.Fatalf("dual terminal theme calls = %+v", calls)
	}
	term.resetThemeCalls()
	a.appTheme.Set(theme.AppThemeNewYork)
	a.dark.Set(false)
	a.applyTheme()
	if calls := term.themeCalls(); len(calls) != 0 {
		t.Fatalf("dual theme changed after app preset switch: %+v", calls)
	}

	if got := a.services.Connections.Terminal("h1"); got != term {
		t.Fatal("theme switch replaced the terminal instance")
	}
	term.mu.Lock()
	closed := term.CloseCount
	term.mu.Unlock()
	if closed != 0 {
		t.Fatalf("theme switch closed/recreated terminal %d times", closed)
	}
	if a.rev.Peek() != rev {
		t.Fatalf("terminal theme switch incremented rev from %d to %d", rev, a.rev.Peek())
	}
}

func TestThemeLifecyclePersistsAcrossRestart(t *testing.T) {
	themesDir := isolateAppTerminalThemes(t)
	const customTheme = "E2E Custom Theme"
	if err := os.WriteFile(filepath.Join(themesDir, customTheme),
		[]byte("background = #123456\nforeground = #F0F0F0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	port := &recordingTerminalPort{result: newRecordingTerminal()}
	a, h := newHarnessAppWithTerminalPort(t, port)
	host := model.Host{ID: "h1", Name: "web", Addr: "127.0.0.1", Port: 22, User: "deploy", Auth: model.AuthAgent}
	if _, err := h.store.AddHost(host); err != nil {
		t.Fatal(err)
	}
	if err := a.initState(); err != nil {
		t.Fatal(err)
	}
	if a.appTheme.Peek() != theme.AppThemeNewYork || a.dark.Peek() ||
		a.terminalThemeSettings.Peek().Mode != model.TerminalThemeFollowApp {
		t.Fatalf("default startup theme = preset:%q dark:%v terminal:%+v", a.appTheme.Peek(), a.dark.Peek(), a.terminalThemeSettings.Peek())
	}

	h.ssh.DialFunc = func(context.Context, application.SSHRequest) (application.SSHConn, error) {
		return &fakes.SSHConn{}, nil
	}
	a.services.Connections.Open("h1", "h1", host, false)
	existing := waitForRecordingTerminal(t, a, h)
	existing.resetThemeCalls()
	rev := a.rev.Peek()

	win := openSettingsForTest(a)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	f := a.settingsForm
	f.appTheme.Set(theme.AppThemeGraphite)
	f.terminalThemeMode.Set(model.TerminalThemeDual)
	f.terminalThemeLight.Set(customTheme)
	f.terminalThemeDark.Set("Dracula")
	tt.Frame()
	if a.appTheme.Peek() != theme.AppThemeGraphite {
		t.Fatal("settings appearance preview did not update applied app theme")
	}
	if got := appSettings(a); got.ThemePreset != theme.AppThemeNewYork ||
		got.TerminalTheme.Mode != model.TerminalThemeFollowApp {
		t.Fatal("theme preview persisted before save")
	}
	for _, call := range existing.themeCalls() {
		if call.light != nil && call.light.Background == s.Hex("#123456") {
			t.Fatal("terminal theme draft applied to existing terminal before save")
		}
	}
	existing.resetThemeCalls()

	if err := tt.Click(uiT050); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if win.visible || a.settingsWin != nil {
		t.Fatal("save did not close the settings window")
	}
	saved := appSettings(a)
	if saved.ThemePreset != theme.AppThemeGraphite || saved.Dark ||
		saved.TerminalTheme.Mode != model.TerminalThemeDual ||
		saved.TerminalTheme.Light != customTheme || saved.TerminalTheme.Dark != "Dracula" {
		t.Fatalf("saved theme settings = %+v", saved)
	}
	calls := existing.themeCalls()
	if len(calls) != 1 || calls[0].light == nil || calls[0].dark == nil ||
		calls[0].light.Background != s.Hex("#123456") || calls[0].dark.Background != s.Hex("#282A36") {
		t.Fatalf("existing terminal did not receive saved dual theme: %+v", calls)
	}
	if a.rev.Peek() != rev {
		t.Fatalf("theme-only lifecycle save incremented rev from %d to %d", rev, a.rev.Peek())
	}

	secondHost := model.Host{ID: "h2", Name: "db", Addr: "127.0.0.2", Port: 22, User: "deploy", Auth: model.AuthAgent}
	a.services.Connections.Open("h2", "h2", secondHost, false)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.main.pump()
		if len(port.created) >= 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	port.mu.Lock()
	if len(port.created) < 2 {
		port.mu.Unlock()
		t.Fatal("new terminal was not created after saving theme")
	}
	newSpec := port.created[len(port.created)-1]
	port.mu.Unlock()
	if newSpec.Settings.TerminalTheme != saved.TerminalTheme {
		t.Fatalf("new terminal settings = %+v, want %+v", newSpec.Settings.TerminalTheme, saved.TerminalTheme)
	}

	restarted, restartedHarness := newHarnessApp(t)
	if err := restartedHarness.store.SaveSettings(saved); err != nil {
		t.Fatal(err)
	}
	if _, err := restartedHarness.store.AddHost(host); err != nil {
		t.Fatal(err)
	}
	if err := restarted.initState(); err != nil {
		t.Fatal(err)
	}
	if restarted.appTheme.Peek() != theme.AppThemeGraphite || restarted.dark.Peek() ||
		restarted.terminalThemeSettings.Peek() != saved.TerminalTheme {
		t.Fatalf("restart theme state = preset:%q dark:%v terminal:%+v", restarted.appTheme.Peek(), restarted.dark.Peek(), restarted.terminalThemeSettings.Peek())
	}
	resolved := restarted.resolvedTerminalThemes()
	if len(resolved.Warnings) != 0 || resolved.Light.Background != s.Hex("#123456") ||
		resolved.Dark.Background != s.Hex("#282A36") {
		t.Fatalf("restart resolved terminal themes = %+v", resolved)
	}

	if err := os.Remove(filepath.Join(themesDir, customTheme)); err != nil {
		t.Fatal(err)
	}
	theme.InvalidateTerminalThemeCache()
	fallback := restarted.resolvedTerminalThemes()
	if len(fallback.Warnings) == 0 || fallback.Light.Background != theme.NewYorkTerminal(false).Background ||
		fallback.Dark.Background != s.Hex("#282A36") {
		t.Fatalf("missing user theme fallback = %+v", fallback)
	}
}

func waitForRecordingTerminal(t *testing.T, a *app, h *appHarness) *recordingTerminal {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.main.pump()
		if term, ok := a.services.Connections.Terminal("h1").(*recordingTerminal); ok && term != nil {
			h.main.pump()
			return term
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("terminal connection did not complete")
	return nil
}

func countImageColor(img *image.RGBA, hex string) int {
	c, err := s.ParseHex(hex)
	if err != nil {
		return 0
	}
	want := [3]uint8{c.R, c.G, c.B}
	n := 0
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y += 2 {
		for x := b.Min.X; x < b.Max.X; x += 2 {
			p := img.RGBAAt(x, y)
			if p.A == 255 && p.R == want[0] && p.G == want[1] && p.B == want[2] {
				n++
			}
		}
	}
	return n
}
