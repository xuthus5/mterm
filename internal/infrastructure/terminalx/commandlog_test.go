package terminalx

import (
	"bytes"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"

	"mterm/internal/infrastructure/shellhistory"
)

type captureConn struct {
	input  bytes.Buffer
	output bytes.Buffer
	chunk  int
}

func (c *captureConn) Read(p []byte) (int, error) {
	if c.chunk > 0 && len(p) > c.chunk {
		p = p[:c.chunk]
	}
	return c.input.Read(p)
}

func (c *captureConn) Write(p []byte) (int, error) { return c.output.Write(p) }
func (c *captureConn) Close() error                { return nil }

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

func captureMarker(token, encoded, terminator string) string {
	return string(shellhistory.MarkerPrefix(token)) + encoded + terminator
}

func TestCommandCaptureReadsAuthenticatedBashReports(t *testing.T) {
	const token = "test-token"
	commands := []struct {
		encoded string
		want    string
	}{
		{encoded: `tail\ -n\ 20\ /var/log/app.log`, want: "tail -n 20 /var/log/app.log"},
		{encoded: `$'echo "hi"\nprintf "%%s\\n" ok'`, want: "echo \"hi\"\nprintf \"%%s\\n\" ok"},
		{encoded: `echo\ 中文\ test`, want: "echo 中文 test"},
	}
	var input strings.Builder
	input.WriteString("ordinary output\r\n")
	for i, command := range commands {
		input.WriteString(captureMarker(token, command.encoded, "\a"))
		input.WriteString("between")
		if i == 0 {
			input.WriteString(captureMarker(token, `pwd`, "\x1b\\"))
		}
	}
	input.WriteString(strings.Join([]string{"\x1b]8;;https://example.com\a", "link", "\x1b]8;;\a"}, ""))
	conn := &captureConn{chunk: 1}
	_, _ = io.WriteString(&conn.input, input.String())

	var got []string
	c := NewCommandCapture(conn, token, func(command string) { got = append(got, command) })
	var forwarded bytes.Buffer
	buf := make([]byte, 17)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			forwarded.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{commands[0].want, "pwd", commands[1].want, commands[2].want}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %#v, want %#v", got, want)
	}
	if forwarded.String() != input.String() {
		t.Fatal("the capture wrapper modified terminal output")
	}
}

func TestCommandCaptureRejectsInvalidAndOversizedReports(t *testing.T) {
	const token = "good-token"
	var input strings.Builder
	input.WriteString(captureMarker("wrong-token", `tail`, "\a"))
	input.WriteString("ordinary")
	input.WriteString(captureMarker(token, strings.Repeat("x", shellhistory.MaxEncodedBytes+1), "\a"))
	input.WriteString(captureMarker(token, `ok`, "\a"))
	input.WriteString(captureMarker(token, `unterminated`, ""))
	conn := &captureConn{}
	_, _ = io.WriteString(&conn.input, input.String())

	var got []string
	c := NewCommandCapture(conn, token, func(command string) { got = append(got, command) })
	_, _ = io.ReadAll(c)
	if !reflect.DeepEqual(got, []string{"ok"}) {
		t.Fatalf("commands = %#v, want only ok", got)
	}
}

func TestCommandCaptureIgnoresTerminalInput(t *testing.T) {
	conn := &captureConn{}
	var got []string
	c := NewCommandCapture(conn, "token", func(command string) { got = append(got, command) })
	for _, chunk := range []string{"echo hel", "lo\rtail\r", "\t"} {
		if _, err := io.WriteString(c, chunk); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 0 {
		t.Fatalf("input was recorded as a command: %#v", got)
	}
	if conn.output.String() != "echo hello\rtail\r\t" {
		t.Fatalf("connection received %q", conn.output.String())
	}
}

func TestBashHistoryMarkerDoesNotRender(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	conn := &captureConn{}
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte(captureMarker("token", `tail\ -f\ app.log`, "\a") + "visible"))
	if got := strings.TrimSpace(term.Text()); got != "visible" {
		t.Fatalf("terminal text = %q, want only visible", got)
	}
}

func TestCommandCaptureForwardsTerminalConnectionCapabilities(t *testing.T) {
	conn := &resizingConn{}
	c := NewCommandCapture(conn, "", nil)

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
	c := NewCommandCapture(conn, "", nil)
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
