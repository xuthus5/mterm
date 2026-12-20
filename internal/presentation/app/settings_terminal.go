package app

import "github.com/egoist/mygo/plugins/terminal"

type terminalFontImpl = terminal.Font
type terminalCopyImpl = terminal.CopyOnSelect
type terminalRightClickImpl = terminal.RightClickAction

const (
	terminalCopyNone        = terminal.CopyOnSelectNone
	terminalCopyClipboard   = terminal.CopyOnSelectClipboard
	terminalRightClickMenu  = terminal.RightClickContextMenu
	terminalRightClickPaste = terminal.RightClickPaste
)
