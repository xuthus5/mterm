// Package theme defines mterm's native light and dark visual themes.
package theme

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// NewYork returns the default application framework theme.
func NewYork(dark bool) *ui.Theme {
	return ResolveAppTheme(AppThemeNewYork, dark).Theme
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
