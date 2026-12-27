package terminalx

import (
	"bytes"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type recordingConn struct {
	r   *io.PipeReader
	w   *io.PipeWriter
	mu  sync.Mutex
	out bytes.Buffer
}

type recordingResizeConn struct {
	*recordingConn
	mu      sync.Mutex
	cols    int
	rows    int
	resizes int
}

func (c *recordingResizeConn) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cols, c.rows = cols, rows
	c.resizes++
	return nil
}

func (c *recordingResizeConn) size() (cols, rows, resizes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cols, c.rows, c.resizes
}

func newRecordingConn() *recordingConn {
	r, w := io.Pipe()
	return &recordingConn{r: r, w: w}
}

func (c *recordingConn) Read(p []byte) (int, error) { return c.r.Read(p) }
func (c *recordingConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.Write(p)
}
func (c *recordingConn) Close() error  { _ = c.w.Close(); return c.r.Close() }
func (c *recordingConn) feed(p []byte) { _, _ = c.w.Write(p) }
func (c *recordingConn) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.out.Bytes()...)
}

func newInputTerminal(t *testing.T) (*terminal.Terminal, *recordingConn) {
	t.Helper()
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	conn := newRecordingConn()
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	return term, conn
}

func waitForBytes(t *testing.T, conn *recordingConn, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(string(conn.bytes()), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("written bytes = %q, want %q", conn.bytes(), want)
}

func TestKeyboardCtrlAltAndPasteAreWritten(t *testing.T) {
	term, conn := newInputTerminal(t)
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 640, 360)
	tt.KeyPress(ui.Ctrl, ui.KeyA)
	tt.KeyRelease(ui.Ctrl, ui.KeyA)
	waitForBytes(t, conn, "\x01")
	tt.KeyPress(ui.Alt, ui.KeyA)
	tt.KeyRelease(ui.Alt, ui.KeyA)
	waitForBytes(t, conn, "\x1ba")
	term.Paste("hello")
	waitForBytes(t, conn, "hello")
}

func TestMouseReportingWritesProgramSequence(t *testing.T) {
	term, conn := newInputTerminal(t)
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 640, 360)
	conn.feed([]byte("\x1b[?1000h\x1b[?1006h"))
	tt.Frame()
	tt.ClickAt(ui.Point{X: 120, Y: 80})
	waitForBytes(t, conn, "\x1b[<0;")
}

func TestTenMiBurstOutputDoesNotBlockInputP95(t *testing.T) {
	term, conn := newInputTerminal(t)
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 640, 360)
	payload := []byte(strings.Repeat("0123456789abcdef", 64<<10))
	done := make(chan struct{})
	go func() {
		for i := 0; i < 10; i++ {
			conn.feed(payload)
		}
		close(done)
	}()
	var lat []time.Duration
	for i := 0; i < 200; i++ {
		start := time.Now()
		tt.KeyPress(ui.Ctrl, ui.KeyA)
		tt.KeyRelease(ui.Ctrl, ui.KeyA)
		lat = append(lat, time.Since(start))
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("10 MiB fixture did not finish")
	}
	waitForBytes(t, conn, "\x01")
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	p95 := lat[len(lat)*95/100-1]
	if p95 > 50*time.Millisecond {
		t.Fatalf("input P95 = %s during 10 MiB output, want <= 50ms", p95)
	}
}

func TestTerminalViewResizeReachesCapturedConnection(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	target := &recordingResizeConn{recordingConn: newRecordingConn()}
	conn := NewCommandCapture(target, "", nil)
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 777, 411)
	tt.Frame()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cols, rows, resizes := target.size()
		if resizes > 0 && cols > 0 && rows > 0 && (cols != 80 || rows != 24) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	cols, rows, resizes := target.size()
	t.Fatalf("captured connection resize = %dx%d after %d calls, want the view size", cols, rows, resizes)
}
