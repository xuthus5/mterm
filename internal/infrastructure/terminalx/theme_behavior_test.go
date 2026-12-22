package terminalx

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

type themeTestConn struct {
	reader  *io.PipeReader
	writer  *io.PipeWriter
	mu      sync.Mutex
	output  bytes.Buffer
	changed chan struct{}
	closed  bool
}

func newThemeTestConn() *themeTestConn {
	reader, writer := io.Pipe()
	return &themeTestConn{reader: reader, writer: writer, changed: make(chan struct{}, 1)}
}

func (c *themeTestConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func (c *themeTestConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	n, err := c.output.Write(p)
	c.mu.Unlock()
	select {
	case c.changed <- struct{}{}:
	default:
	}
	return n, err
}

func (c *themeTestConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	_ = c.reader.Close()
	return c.writer.Close()
}

func (c *themeTestConn) outputString() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.output.String()
}

func (c *themeTestConn) resetOutput() {
	c.mu.Lock()
	c.output.Reset()
	c.mu.Unlock()
}

func (c *themeTestConn) waitContains(t *testing.T, want string) string {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		if got := c.outputString(); strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
			return got
		}
		select {
		case <-c.changed:
		case <-deadline:
			t.Fatalf("terminal output %q does not contain %q", c.outputString(), want)
		}
	}
}

func TestTerminalThemePairAnswersOSCQueriesAndColorScheme(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	light := &terminal.Theme{
		Background: style.Hex("#F1EFE8"), Foreground: style.Hex("#23211E"),
		Cursor: style.Hex("#1D5AA6"), CursorText: style.Hex("#F1EFE8"),
		Palette: [16]style.Color{style.Hex("#FF0000")},
	}
	dark := &terminal.Theme{
		Background: style.Hex("#0B0C0E"), Foreground: style.Hex("#EDEAE2"),
		Cursor: style.Hex("#7EA6E8"), CursorText: style.Hex("#0B0C0E"),
		Palette: [16]style.Color{style.Hex("#00FF00")},
	}
	port := NewNativePort(func(model.Settings) (*terminal.Theme, *terminal.Theme, []string) {
		return light, dark, nil
	})
	conn := newThemeTestConn()
	created, err := port.Create(application.TerminalSpec{
		Settings: model.DefaultSettings(), Conn: conn,
	})
	if err != nil {
		t.Fatal(err)
	}
	term := created.(*terminal.Terminal)
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 640, 360)
	defer tt.Close()
	tt.Frame()

	// Enable color-scheme reporting (mode 2031).
	if _, err := conn.writer.Write([]byte("\x1b[?2031h")); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.writer.Write([]byte("\x1b]11;?\a")); err != nil {
		t.Fatal(err)
	}
	conn.waitContains(t, "]11;rgb:f1f1/efef/e8e8")
	if _, err := conn.writer.Write([]byte("\x1b]10;?\a")); err != nil {
		t.Fatal(err)
	}
	conn.waitContains(t, "]10;rgb:2323/2121/1e1e")
	if _, err := conn.writer.Write([]byte("\x1b]12;?\a")); err != nil {
		t.Fatal(err)
	}
	conn.waitContains(t, "]12;rgb:1d1d/5a5a/a6a6")
	if _, err := conn.writer.Write([]byte("\x1b]4;0;?\a")); err != nil {
		t.Fatal(err)
	}
	conn.waitContains(t, "]4;0;rgb:ffff/0000/0000")

	conn.resetOutput()
	tt.SetDark(true)
	tt.Frame()
	conn.waitContains(t, "\x1b[?997;1n")
	if _, err := conn.writer.Write([]byte("\x1b]11;?\a")); err != nil {
		t.Fatal(err)
	}
	conn.waitContains(t, "]11;rgb:0b0b/0c0c/0e0e")
	if _, err := conn.writer.Write([]byte("\x1b]12;?\a")); err != nil {
		t.Fatal(err)
	}
	conn.waitContains(t, "]12;rgb:7e7e/a6a6/e8e8")
	if _, err := conn.writer.Write([]byte("\x1b]4;0;?\a")); err != nil {
		t.Fatal(err)
	}
	conn.waitContains(t, "]4;0;rgb:0000/ffff/0000")

	conn.resetOutput()
	tt.SetDark(false)
	tt.Frame()
	conn.waitContains(t, "\x1b[?997;2n")
}
