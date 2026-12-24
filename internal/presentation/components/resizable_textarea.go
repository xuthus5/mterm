package components

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	ResizableTextAreaMinHeight     float32 = 64
	ResizableTextAreaDefaultHeight float32 = 88
	ResizableTextAreaMaxHeight     float32 = 240
	ResizableTextAreaKeyboardStep  float32 = 12
)

// NewResizableTextAreaHeight returns a height signal with the default
// compact multi-line size.
func NewResizableTextAreaHeight() *ui.Signal[float32] {
	return ui.NewSignal(ResizableTextAreaDefaultHeight)
}

// ResizableTextArea adds a vertically resizable wrapper around a
// multi-line text area. The bottom-right grip supports pointer dragging
// and keyboard resizing with Up/Down, Home and End.
func ResizableTextArea(value *ui.Signal[string], height *ui.Signal[float32], label, placeholder, resizeLabel string) {
	if value == nil || height == nil {
		return
	}
	clamp := func(v float32) float32 {
		if v < ResizableTextAreaMinHeight {
			v = ResizableTextAreaMinHeight
		}
		if v > ResizableTextAreaMaxHeight {
			v = ResizableTextAreaMaxHeight
		}
		return float32(math.Round(float64(v)))
	}
	setHeight := func(v float32) {
		v = clamp(v)
		if v != height.Peek() {
			height.Set(v)
		}
	}

	held := ui.NewSignal(false)
	hovered := ui.NewSignal(false)
	focused := ui.NewSignal(false)
	var dragY, dragHeight float32

	ui.Box().Style(
		s.Width(s.Fill),
		s.Position(s.Relative),
		s.Height(func() float32 { return clamp(height.Get()) }),
		s.MinHeight(ResizableTextAreaMinHeight),
		s.MaxHeight(ResizableTextAreaMaxHeight),
		s.NoShrink(true),
	).Children(func() {
		input := ui.TextArea(value)
		input.Placeholder(placeholder)
		input.Label(label)
		input.Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.MinHeight(0),
			s.Padding(6, 18, 18, 10),
			s.FontSize(12),
		)
		ui.Box().
			Role(ui.RoleSplitter).
			Label(resizeLabel).
			Tooltip(resizeLabel).
			Orientation(ui.Horizontal).
			Focusable().
			FocusRing(false).
			KeepFocus().
			Style(s.Of(
				s.Position(s.Absolute), s.Right(3), s.Bottom(3),
				s.Width(20), s.Height(20), s.ZIndex(2),
				s.Cursor(s.CursorResizeNS), s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					if held.Get() || hovered.Get() || focused.Get() {
						return s.Of(s.Background(s.Palette.SurfaceHover), s.Radius(3))
					}
					return s.Of(s.Background(s.Transparent), s.Radius(3))
				}),
			)).
			Draw(func(p *ui.Painter, r ui.Rect) {
				color := p.Theme().TextMuted
				if held.Peek() || hovered.Peek() || focused.Peek() {
					color = p.Theme().Accent
				}
				x1, y1 := r.X+r.W-4, r.Y+r.H-4
				for i := 0; i < 3; i++ {
					gap := float32(3 + i*3)
					p.Line(x1, y1-gap, x1-gap, y1, 1.25, color)
				}
			}).
			OnHover(hovered.Set).
			OnFocus(focused.Set).
			OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button != 0 {
						return
					}
					dragY = ev.Window.Y
					dragHeight = height.Peek()
					held.Set(true)
				case ui.PointerMove:
					if !held.Peek() {
						return
					}
					setHeight(dragHeight + ev.Window.Y - dragY)
				case ui.PointerRelease, ui.PointerCancel:
					held.Set(false)
				}
			}).
			OnKey(func(k ui.KeyEvent) bool {
				if k.Mods != 0 {
					return false
				}
				switch k.Key {
				case ui.KeyUp:
					setHeight(height.Peek() - ResizableTextAreaKeyboardStep)
				case ui.KeyDown:
					setHeight(height.Peek() + ResizableTextAreaKeyboardStep)
				case ui.KeyHome:
					setHeight(ResizableTextAreaMinHeight)
				case ui.KeyEnd:
					setHeight(ResizableTextAreaMaxHeight)
				default:
					return false
				}
				return true
			})
	})
}
