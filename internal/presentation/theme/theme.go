// Package theme defines mterm's native light and dark visual themes.
package theme

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// newYorkTheme is mterm's warm editorial theme. The light palette is the
// product default; the dark palette keeps the same paper-and-ink hierarchy
// instead of switching to a saturated developer-tool palette.
func NewYork(dark bool) *ui.Theme {
	if dark {
		t := ui.DarkTheme()
		t.Background = style.Hex("#101113")
		t.Surface = style.Hex("#16181B")
		t.SurfaceHover = style.Hex("#1E2125")
		t.SurfacePressed = style.Hex("#25292E")
		t.Border = style.Hex("#2A2E33")
		t.BorderStrong = style.Hex("#5C626B")
		t.Text = style.Hex("#F3F1EB")
		t.TextMuted = style.Hex("#9B978E")
		t.Accent = style.Hex("#7EA6E8")
		t.AccentHover = style.Hex("#9BBBF0")
		t.AccentPressed = style.Hex("#6490D5")
		t.AccentText = style.Hex("#0C1523")
		t.Danger = style.Hex("#FF7A6E")
		t.Warning = style.Hex("#E5B454")
		t.Success = style.Hex("#70C99A")
		t.Selection = style.RGBA(126, 166, 232, 0.28)
		t.Focus = style.RGBA(126, 166, 232, 0.62)
		t.Scrollbar = style.RGBA(255, 255, 255, 0.18)
		t.Inverse = style.Hex("#F3F1EB")
		t.InverseText = style.Hex("#101113")
		t.Radius = 4
		t.Spacing = 4
		t.ScrollbarWidth = 8
		t.FocusRingWidth = 2
		t.FocusRingOffset = 1
		return t
	}

	t := ui.LightTheme()
	t.Background = style.Hex("#F6F5F1")
	t.Surface = style.Hex("#FBFAF7")
	t.SurfaceHover = style.Hex("#EFEEE8")
	t.SurfacePressed = style.Hex("#E6E4DD")
	t.Border = style.Hex("#D8D4C9")
	t.BorderStrong = style.Hex("#8A857A")
	t.Text = style.Hex("#171716")
	t.TextMuted = style.Hex("#6E6B63")
	t.Accent = style.Hex("#1D5AA6")
	t.AccentHover = style.Hex("#174A89")
	t.AccentPressed = style.Hex("#123C70")
	t.AccentText = style.Hex("#FFFFFF")
	t.Danger = style.Hex("#B42318")
	t.Warning = style.Hex("#9A5B00")
	t.Success = style.Hex("#177245")
	t.Selection = style.RGBA(29, 90, 166, 0.18)
	t.Focus = style.RGBA(29, 90, 166, 0.52)
	t.Scrollbar = style.RGBA(0, 0, 0, 0.18)
	t.Inverse = style.Hex("#171716")
	t.InverseText = style.Hex("#FBFAF7")
	t.Radius = 4
	t.Spacing = 4
	t.ScrollbarWidth = 8
	t.FocusRingWidth = 2
	t.FocusRingOffset = 1
	return t
}

// newYorkTerminalTheme uses a warm paper canvas in light mode and an ink
// canvas in dark mode, with an ANSI palette that stays legible on both.
func NewYorkTerminal(dark bool) *terminal.Theme {
	if dark {
		return &terminal.Theme{
			Foreground:         style.Hex("#EDEAE2"),
			Background:         style.Hex("#0B0C0E"),
			Cursor:             style.Hex("#7EA6E8"),
			CursorText:         style.Hex("#0B0C0E"),
			Selection:          style.Hex("#2A3F5C"),
			Search:             style.Hex("#6B5522"),
			SearchText:         style.Hex("#F3F1EB"),
			SearchSelected:     style.Hex("#9A762A"),
			SearchSelectedText: style.Hex("#101113"),
			Palette: [16]style.Color{
				style.Hex("#1A1C1F"), style.Hex("#D76B60"), style.Hex("#6FAE82"), style.Hex("#C7A557"),
				style.Hex("#7099D6"), style.Hex("#A98ABE"), style.Hex("#67B0B6"), style.Hex("#D9D4C8"),
				style.Hex("#565B63"), style.Hex("#EE857A"), style.Hex("#8AC79B"), style.Hex("#E0BF70"),
				style.Hex("#8FB2E5"), style.Hex("#C1A4D4"), style.Hex("#82C9CE"), style.Hex("#F3F1EB"),
			},
		}
	}
	return &terminal.Theme{
		Foreground:         style.Hex("#23211E"),
		Background:         style.Hex("#F1EFE8"),
		Cursor:             style.Hex("#1D5AA6"),
		CursorText:         style.Hex("#F1EFE8"),
		Selection:          style.Hex("#D8E4F4"),
		Search:             style.Hex("#F2D58B"),
		SearchText:         style.Hex("#171716"),
		SearchSelected:     style.Hex("#E2B85C"),
		SearchSelectedText: style.Hex("#171716"),
		Palette: [16]style.Color{
			style.Hex("#24221F"), style.Hex("#A63A32"), style.Hex("#3D6B4F"), style.Hex("#8A650F"),
			style.Hex("#2F5D9A"), style.Hex("#76507F"), style.Hex("#2E6D72"), style.Hex("#D9D4C8"),
			style.Hex("#5E5A52"), style.Hex("#C45449"), style.Hex("#4F8662"), style.Hex("#A57E20"),
			style.Hex("#3F74B8"), style.Hex("#92679C"), style.Hex("#3C8A90"), style.Hex("#FBFAF7"),
		},
	}
}
