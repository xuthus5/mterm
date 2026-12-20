package terminalx

import (
	"bytes"
	"io"
	"reflect"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

type captureConn struct{ bytes.Buffer }

func (c *captureConn) Close() error { return nil }

type resizingConn struct {
	captureConn
	cols, rows       int
	cellW, cellH     int
	pixelResizeCalls int
	resizeCalls      int
	theme            *terminal.Theme
}

func (c *resizingConn) Resize(cols, rows int) error {
	c.resizeCalls++
	c.cols, c.rows = cols, rows
	return nil
}

func (c *resizingConn) ResizePixels(cols, rows, cellW, cellH int) error {
	c.pixelResizeCalls++
	c.cols, c.rows, c.cellW, c.cellH = cols, rows, cellW, cellH
	return nil
}

func (c *resizingConn) UseTheme(theme *terminal.Theme) error {
	c.theme = theme
	return nil
}

func TestCommandCaptureRecordsSubmittedLines(t *testing.T) {
	var got []string
	conn := &captureConn{}
	c := NewCommandCapture(conn, func(command string) { got = append(got, command) })
	for _, chunk := range []string{"echo hel", "lo", "\r\n", "ls -la\r", "\x1b[A", "pwd\n"} {
		if _, err := io.WriteString(c, chunk); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(got, []string{"echo hello", "ls -la", "pwd"}) {
		t.Fatalf("commands = %#v", got)
	}
	if conn.String() != "echo hello\r\nls -la\r\x1b[Apwd\n" {
		t.Fatalf("connection received %q", conn.String())
	}
}

func TestCommandCaptureBackspaceAndSensitiveFilter(t *testing.T) {
	var got []string
	c := NewCommandCapture(&captureConn{}, func(command string) { got = append(got, command) })
	_, _ = c.Write([]byte("ecxo\x7f\x7fho ok\r"))
	if !reflect.DeepEqual(got, []string{"echo ok"}) {
		t.Fatalf("commands = %#v", got)
	}
}

func TestCommandCaptureForwardsTerminalConnectionCapabilities(t *testing.T) {
	conn := &resizingConn{}
	c := NewCommandCapture(conn, nil)

	if err := c.Resize(120, 36); err != nil {
		t.Fatal(err)
	}
	if conn.cols != 120 || conn.rows != 36 || conn.resizeCalls != 1 {
		t.Fatalf("Resize forwarded as cols=%d rows=%d calls=%d", conn.cols, conn.rows, conn.resizeCalls)
	}

	if err := c.ResizePixels(100, 30, 9, 20); err != nil {
		t.Fatal(err)
	}
	if conn.cols != 100 || conn.rows != 30 || conn.cellW != 9 || conn.cellH != 20 || conn.pixelResizeCalls != 1 {
		t.Fatalf("ResizePixels forwarded as %+v", conn)
	}

	theme := &terminal.Theme{}
	if err := c.UseTheme(theme); err != nil {
		t.Fatal(err)
	}
	if conn.theme != theme {
		t.Fatal("UseTheme was not forwarded")
	}
}

func TestCommandCaptureResizePixelsFallsBackToResize(t *testing.T) {
	conn := &resizeOnlyConn{}
	c := NewCommandCapture(conn, nil)
	if err := c.ResizePixels(110, 32, 10, 21); err != nil {
		t.Fatal(err)
	}
	if conn.cols != 110 || conn.rows != 32 || conn.resizeCalls != 1 {
		t.Fatalf("fallback resize was cols=%d rows=%d calls=%d", conn.cols, conn.rows, conn.resizeCalls)
	}
}

type resizeOnlyConn struct {
	captureConn
	cols, rows  int
	resizeCalls int
}

func (c *resizeOnlyConn) Resize(cols, rows int) error {
	c.resizeCalls++
	c.cols, c.rows = cols, rows
	return nil
}
