package terminalx

import (
	"bytes"
	"io"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"

	"mterm/internal/infrastructure/shellhistory"
)

const (
	captureScan = iota
	capturePayload
	capturePayloadEscape
	captureDiscard
	captureDiscardEscape
)

// CommandCapture observes authenticated OSC command reports emitted by the
// Bash integration on the terminal's output stream. Input bytes are forwarded
// untouched and are never interpreted as commands.
type CommandCapture struct {
	conn   io.ReadWriteCloser
	on     func(string)
	prefix []byte

	mu      sync.Mutex
	state   int
	matched int
	payload []byte
}

// NewCommandCapture wraps conn. Only reports carrying token are accepted.
func NewCommandCapture(conn io.ReadWriteCloser, token string, on func(string)) *CommandCapture {
	c := &CommandCapture{conn: conn, on: on}
	c.prefix = shellhistory.MarkerPrefix(token)
	return c
}

func (c *CommandCapture) Read(p []byte) (int, error) {
	n, err := c.conn.Read(p)
	if n > 0 && c.on != nil && len(c.prefix) > 0 {
		for _, command := range c.observe(p[:n]) {
			c.on(command)
		}
	}
	return n, err
}

func (c *CommandCapture) Close() error                { return c.conn.Close() }
func (c *CommandCapture) Write(p []byte) (int, error) { return c.conn.Write(p) }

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

func (c *CommandCapture) observe(data []byte) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ready []string
	for i := 0; i < len(data); {
		b := data[i]
		switch c.state {
		case captureScan:
			if c.matched == 0 {
				next := bytes.IndexByte(data[i:], c.prefix[0])
				if next < 0 {
					return ready
				}
				i += next
				b = data[i]
			}
			if b == c.prefix[c.matched] {
				c.matched++
				if c.matched == len(c.prefix) {
					c.matched = 0
					c.payload = c.payload[:0]
					c.state = capturePayload
				}
			} else if b == c.prefix[0] {
				c.matched = 1
			} else {
				c.matched = 0
			}
			i++
		case capturePayload:
			switch b {
			case 0x07:
				if command, ok := c.finishPayload(); ok {
					ready = append(ready, command)
				}
				i++
			case 0x1b:
				c.state = capturePayloadEscape
				i++
			case 0x18, 0x1a:
				c.reset()
				i++
			default:
				if len(c.payload) >= shellhistory.MaxEncodedBytes {
					c.state = captureDiscard
					i++
					continue
				}
				c.payload = append(c.payload, b)
				i++
			}
		case capturePayloadEscape:
			if b == '\\' {
				if command, ok := c.finishPayload(); ok {
					ready = append(ready, command)
				}
				i++
				continue
			}
			c.reset()
		case captureDiscard:
			switch b {
			case 0x07:
				c.reset()
			case 0x1b:
				c.state = captureDiscardEscape
			case 0x18, 0x1a:
				c.reset()
			}
			i++
		case captureDiscardEscape:
			if b == '\\' || b == 0x07 || b == 0x18 || b == 0x1a {
				c.reset()
			} else {
				c.state = captureDiscard
			}
			i++
		}
	}
	return ready
}

func (c *CommandCapture) finishPayload() (string, bool) {
	command, ok := shellhistory.DecodeCommand(string(c.payload))
	c.reset()
	return command, ok
}

func (c *CommandCapture) reset() {
	c.state = captureScan
	c.matched = 0
	c.payload = c.payload[:0]
}
