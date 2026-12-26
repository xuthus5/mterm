package terminalx

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"

	"mterm/internal/domain/model"
	"mterm/internal/domain/security"
)

func TestOptionsMapSafeDefaults(t *testing.T) {
	s := model.DefaultSettings()
	opts := Options(Policy{Settings: s, Font: terminal.Font{Family: s.FontFamily, Size: s.FontSize}})
	if opts.Font.Family != s.FontFamily || opts.Font.Size != s.FontSize {
		t.Fatalf("font mapping = %+v, want %s %.0f", opts.Font, s.FontFamily, s.FontSize)
	}
	if opts.NoClipboardWrite != true {
		t.Fatal("OSC 52 writes must be denied by default")
	}
	if opts.ClipboardRead != terminal.ClipboardDeny {
		t.Fatalf("clipboard read = %v, want deny", opts.ClipboardRead)
	}
	if opts.Cursor != terminal.CursorBlock {
		t.Fatalf("cursor = %v", opts.Cursor)
	}
	if opts.CopyOnSelect != terminal.CopyOnSelectClipboard {
		t.Fatalf("copy-on-select = %v", opts.CopyOnSelect)
	}
	if opts.RightClick != terminal.RightClickContextMenu {
		t.Fatalf("right-click = %v, want context menu", opts.RightClick)
	}
}

func TestOptionsMapping(t *testing.T) {
	s := model.DefaultSettings()
	s.CursorStyle = "bar"
	s.CursorBlink = false
	s.CopyOnSelect = true
	s.RightClickAction = model.RightClickPaste
	s.OSC52Write = model.OSC52Allow
	s.OSC52Read = model.OSC52Ask
	opts := Options(Policy{Settings: s})
	if opts.Cursor != terminal.CursorBar || !opts.NoBlink {
		t.Fatalf("cursor mapping: %+v", opts)
	}
	if opts.CopyOnSelect != terminal.CopyOnSelectClipboard {
		t.Fatal("copy-on-select not mapped")
	}
	if opts.RightClick != terminal.RightClickPaste {
		t.Fatalf("right-click = %v, want paste", opts.RightClick)
	}
	if opts.NoClipboardWrite {
		t.Fatal("explicit clipboard write allow was ignored")
	}
	if opts.ClipboardRead != terminal.ClipboardAsk {
		t.Fatalf("clipboard read = %v, want ask", opts.ClipboardRead)
	}
}

func TestOptionsDisableCopyOnSelect(t *testing.T) {
	s := model.DefaultSettings()
	s.CopyOnSelect = false
	opts := Options(Policy{Settings: s})
	if opts.CopyOnSelect != terminal.CopyOnSelectNone {
		t.Fatalf("copy-on-select = %v, want none", opts.CopyOnSelect)
	}
}

func TestOptionsMapsDirChangeCallback(t *testing.T) {
	got := ""
	opts := Options(Policy{Settings: model.DefaultSettings(), OnDirChange: func(dir string) { got = dir }})
	if opts.OnDirChange == nil {
		t.Fatal("OnDirChange callback was not mapped")
	}
	opts.OnDirChange("/srv/app")
	if got != "/srv/app" {
		t.Fatalf("OnDirChange = %q, want /srv/app", got)
	}
}

func TestOpenLinkRejectsUnsafeSchemes(t *testing.T) {
	opts := Options(Policy{Settings: model.DefaultSettings(), OpenLink: func(raw string) bool {
		_, err := security.HTTPURL(raw)
		return err == nil
	}})
	if !opts.OpenLink("https://example.com") {
		t.Fatal("https link rejected")
	}
	if opts.OpenLink("javascript:alert(1)") {
		t.Fatal("javascript link accepted")
	}
	if opts.OpenLink("file:///etc/passwd") {
		t.Fatal("file link accepted")
	}
	closed := Options(Policy{Settings: model.DefaultSettings()})
	if closed.OpenLink("https://example.com") {
		t.Fatal("a terminal without a link handler must not open links")
	}
}
