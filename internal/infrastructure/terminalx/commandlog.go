package terminalx

import (
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"
)

// CommandCapture observes bytes typed into a terminal and reports complete
// commands when the user presses Enter. It does not inspect or change the
// remote program's output.
type CommandCapture struct {
	conn io.ReadWriteCloser
	on   func(string)

	mu     sync.Mutex
	line   []byte
	esc    byte
	csi    bool
	lastCR bool
}

// NewCommandCapture wraps conn. on runs for every non-empty submitted line.
func NewCommandCapture(conn io.ReadWriteCloser, on func(string)) *CommandCapture {
	return &CommandCapture{conn: conn, on: on}
}

func (c *CommandCapture) Read(p []byte) (int, error) { return c.conn.Read(p) }
func (c *CommandCapture) Close() error               { return c.conn.Close() }

func (c *CommandCapture) Resize(cols, rows int) error {
	if resizer, ok := c.conn.(interface {
		Resize(cols, rows int) error
	}); ok {
		return resizer.Resize(cols, rows)
	}
	return nil
}

func (c *CommandCapture) ResizePixels(cols, rows, cellWidth, cellHeight int) error {
	if resizer, ok := c.conn.(interface {
		ResizePixels(cols, rows, cellWidth, cellHeight int) error
	}); ok {
		return resizer.ResizePixels(cols, rows, cellWidth, cellHeight)
	}
	if resizer, ok := c.conn.(interface {
		Resize(cols, rows int) error
	}); ok {
		return resizer.Resize(cols, rows)
	}
	return nil
}

func (c *CommandCapture) UseTheme(theme *terminal.Theme) error {
	if user, ok := c.conn.(interface {
		UseTheme(theme *terminal.Theme) error
	}); ok {
		return user.UseTheme(theme)
	}
	return nil
}

func (c *CommandCapture) Write(p []byte) (int, error) {
	c.observe(p)
	return c.conn.Write(p)
}

func (c *CommandCapture) observe(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range p {
		if c.esc != 0 {
			c.escape(b)
			continue
		}
		if c.csi {
			if b >= 0x40 && b <= 0x7e {
				c.csi = false
			}
			continue
		}
		switch b {
		case 0x1b:
			c.esc = 1
			continue
		case '\r':
			c.submit()
			c.lastCR = true
			continue
		case '\n':
			if c.lastCR {
				c.lastCR = false
				continue
			}
			c.submit()
			continue
		case 0x03, 0x15: // Ctrl+C, Ctrl+U
			c.line = c.line[:0]
		case 0x08, 0x7f:
			if len(c.line) > 0 {
				_, n := utf8.DecodeLastRune(c.line)
				c.line = c.line[:len(c.line)-n]
			}
		default:
			if b >= 0x20 {
				c.line = append(c.line, b)
			}
		}
		c.lastCR = false
	}
}

func (c *CommandCapture) escape(b byte) {
	switch c.esc {
	case 1:
		if b == '[' {
			c.csi, c.esc = true, 0
			return
		}
		if b == ']' {
			c.esc = 2 // OSC
			return
		}
		c.esc = 0
	case 2:
		if b == 0x07 {
			c.esc = 0
		} else if b == 0x1b {
			c.esc = 3
		}
	case 3:
		if b == '\\' {
			c.esc = 0
		} else {
			c.esc = 2
		}
	}
}

func (c *CommandCapture) submit() {
	command := strings.TrimSpace(string(c.line))
	c.line = c.line[:0]
	if command != "" && c.on != nil {
		c.on(command)
	}
}
