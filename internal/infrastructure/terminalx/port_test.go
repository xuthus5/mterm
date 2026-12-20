package terminalx

import (
	"io"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

type portTestConn struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func newPortTestConn() *portTestConn {
	r, w := io.Pipe()
	return &portTestConn{r: r, w: w}
}

func (c *portTestConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *portTestConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *portTestConn) Close() error {
	_ = c.w.Close()
	return c.r.Close()
}

func TestNativePortForwardsOnKeyToTerminalOptions(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	port := NewNativePort(nil)
	var got application.TerminalKeyEvent
	created, err := port.Create(application.TerminalSpec{
		Settings:      model.DefaultSettings(),
		NoExitMessage: true,
		Conn:          newPortTestConn(),
		OnKey: func(event application.TerminalKeyEvent) bool {
			got = event
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	term := created.(*terminal.Terminal)
	defer term.Close()
	tt := ui.NewTester(func() {
		terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).Focus()
	}, 640, 360)
	tt.Key(ui.Ctrl|ui.Alt, ui.Key1)
	if got.Modifiers != uint32(ui.Ctrl|ui.Alt) || got.Key != uint32(ui.Key1) {
		t.Fatalf("OnKey event = %+v, want Ctrl+Alt+1", got)
	}
}
