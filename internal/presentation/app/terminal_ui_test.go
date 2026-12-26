package app

import (
	"bytes"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
)

type inputRecorder struct {
	mu  sync.Mutex
	buf bytes.Buffer
	r   *io.PipeReader
	w   *io.PipeWriter
}

func newInputRecorder() *inputRecorder {
	pr, pw := io.Pipe()
	return &inputRecorder{r: pr, w: pw}
}

func (r *inputRecorder) Read(p []byte) (int, error) { return r.r.Read(p) }
func (r *inputRecorder) Close() error {
	_ = r.w.Close()
	return r.r.Close()
}
func (r *inputRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}
func (r *inputRecorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

func terminalInputFixture(t *testing.T) (*terminal.Terminal, *inputRecorder) {
	t.Helper()
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	conn := newInputRecorder()
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	return term, conn
}

func waitInput(t *testing.T, conn *inputRecorder, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if bytes.Contains([]byte(conn.String()), []byte(want)) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("input bytes = %q, want %q", conn.String(), want)
}

func TestTerminalIMECommitWritesText(t *testing.T) {
	term, conn := terminalInputFixture(t)
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 640, 360)
	tt.Compose("你好", 2)
	tt.Type("你好")
	waitInput(t, conn, "你好")
}

func TestTerminalRightClickReachesTrackingProgram(t *testing.T) {
	term, conn := terminalInputFixture(t)
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 640, 360)
	term.Feed([]byte("\x1b[?1000h\x1b[?1006h"))
	tt.Frame()
	tt.RightClickAt(ui.Point{X: 120, Y: 80})
	waitInput(t, conn, "\x1b[<2;")
}

func TestTerminalSetRightClickPasteAppliesLive(t *testing.T) {
	term, conn := terminalInputFixture(t)
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 640, 360)
	tt.SetClipboard("right-click-paste")
	term.SetRightClick(terminal.RightClickPaste)
	tt.RightClickAt(ui.Point{X: 120, Y: 80})
	waitInput(t, conn, "right-click-paste")
}

func TestTerminalCursorBlinksWhenFocused(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	conn := newInputRecorder()
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).AutoFocus()
	}, 640, 360)
	tt.Frame()
	visible := tt.Image()
	tt.Advance(650 * time.Millisecond)
	hidden := tt.Image()
	if imageDiff(visible, hidden) == 0 {
		t.Fatal("cursor did not blink after 600ms")
	}
	tt.Advance(650 * time.Millisecond)
	visibleAgain := tt.Image()
	if imageDiff(visible, visibleAgain) != 0 {
		t.Fatal("cursor did not return to its visible phase")
	}
}

func TestTerminalCursorBlinkSurvivesRerender(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	conn := newInputRecorder()
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	rev := ui.NewSignal(0)
	tt := ui.NewTester(func() {
		ui.Dynamic(func() {
			rev.Get()
			terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).AutoFocus()
		})
	}, 640, 360)
	tt.Frame()
	visible := tt.Image()
	tt.Advance(300 * time.Millisecond)
	rev.Set(1)
	tt.Frame()
	tt.Advance(350 * time.Millisecond)
	hidden := tt.Image()
	if imageDiff(visible, hidden) == 0 {
		t.Fatal("cursor stopped blinking after its view was rebuilt")
	}
}

func TestConnectedTerminalReceivesDeferredFocus(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	a := uiAppFixture(t)
	term, err := terminal.New(terminal.Options{Conn: newInputRecorder(), NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	a.setTerminal("h1", term)
	a.setPaneStatus("h1", "h1", "connected", "")
	term.Focus()
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatal("terminal did not take focus when its view mounted")
	}
	visible := tt.Image()
	tt.Advance(650 * time.Millisecond)
	if imageDiff(visible, tt.Image()) == 0 {
		t.Fatal("focused terminal cursor did not blink")
	}
}

func TestConnectionHookFocusesActiveTerminalWhenViewMounts(t *testing.T) {
	term, _ := terminalInputFixture(t)
	defer term.Close()
	a := uiAppFixture(t)
	a.setTerminal("h1", term)
	a.setPaneStatus("h1", "h1", "connected", "")

	background := fakes.NewTerminal()
	a.setTerminal("h2", background)
	hooks := a.connectionHooks()
	hooks.OnTerminal("h2", model.Host{ID: "h2"}, background)
	if background.Focused {
		t.Fatal("background connection stole focus from the active terminal")
	}
	hooks.OnTerminal("h1", model.Host{ID: "h1"}, term)

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	if !tt.Focused("Terminal") {
		t.Fatal("active terminal did not take focus after connection completed")
	}
}

func TestTerminalOSC7ReportsWorkingDirectory(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	reported := make(chan string, 1)
	term, err := terminal.New(terminal.Options{
		Conn:          newInputRecorder(),
		NoExitMessage: true,
		OnDirChange: func(dir string) {
			select {
			case reported <- dir:
			default:
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("\x1b]7;file://host/srv/my%20app\x07"))
	select {
	case got := <-reported:
		if got != "/srv/my app" {
			t.Fatalf("reported directory = %q, want /srv/my app", got)
		}
	default:
		t.Fatal("OSC 7 did not invoke OnDirChange")
	}
	if got := term.Dir(); got != "/srv/my app" {
		t.Fatalf("terminal directory = %q, want /srv/my app", got)
	}
}
