package main

import "github.com/egoist/mygo/plugins/terminal"

type terminalFontImpl = terminal.Font
type terminalCopyImpl = terminal.CopyOnSelect

const (
	terminalCopyNone      = terminal.CopyOnSelectNone
	terminalCopyClipboard = terminal.CopyOnSelectClipboard
)
