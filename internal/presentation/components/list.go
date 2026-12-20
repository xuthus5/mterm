// Package components holds reusable MyGo UI helpers shared by mterm pages.
package components

import s "github.com/egoist/mygo/style"

// CellStyle forces list text to single-line clipping. MyGo's NoWrap(true)
// overrides SingleLine(true), so this helper always disables NoWrap.
func CellStyle(attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+3)
	all = append(all, attrs...)
	all = append(all, s.NoWrap(false), s.SingleLine(true), s.Overflow(s.ClipX))
	return s.Of(all...)
}

// GrowStyle constrains a flexible column container so it can shrink to zero.
func GrowStyle(grow, maxWidth float32) s.Attr {
	attrs := []s.Attr{s.Grow(grow), s.MinWidth(0), s.NoShrink(false)}
	if maxWidth > 0 {
		attrs = append(attrs, s.MaxWidth(maxWidth))
	}
	return s.Of(attrs...)
}

func GrowCellStyle(grow, maxWidth float32, attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+1)
	all = append(all, GrowStyle(grow, maxWidth))
	all = append(all, attrs...)
	return CellStyle(all...)
}

func FixedCellStyle(width float32, attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+2)
	all = append(all, s.Width(width), s.NoShrink(true))
	all = append(all, attrs...)
	return CellStyle(all...)
}

// RowStyle constrains list rows so long content cannot widen adjacent columns.
func RowStyle(attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+2)
	all = append(all, attrs...)
	all = append(all, s.MinWidth(0), s.Overflow(s.ClipX))
	return s.Of(all...)
}
