package main

import (
	"github.com/egoist/mygo/ui"
)

func (a *app) exportKeyDialog() {
	ui.AlertDialog(a.exportKey, uiT148,
		uiT151,
		ui.AlertButton{Label: uiT098, OnClick: func() { a.exportKeyAck.Set(false) }},
		ui.AlertButton{Label: uiT318, Destructive: true, OnClick: a.exportAssetsWithSecretsTrue},
	)
}

func (a *app) exportAssetsWithSecretsTrue() {
	a.exportKeyAck.Set(false)
	a.exportAssetsWithSecrets(true)
}
