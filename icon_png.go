package main

import _ "embed"

//go:embed assets/icon.png
var iconPNG []byte

func appIconPNG() []byte { return iconPNG }
