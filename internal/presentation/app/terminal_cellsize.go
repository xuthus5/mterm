package app

import (
	"math"
	"strings"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

const terminalASCII = " !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~"

func terminalCellSize(settings model.Settings) (width, height int) {
	family := strings.TrimSpace(settings.FontFamily)
	if family == "" {
		family = "monospace"
	}
	size := settings.FontSize
	if size <= 0 {
		size = model.DefaultSettings().FontSize
	}
	font := ui.Font{Family: family, Size: size, Weight: 400}
	advance := float32(0)
	for _, glyph := range ui.Shape(terminalASCII, font) {
		if glyph.Advance > advance {
			advance = glyph.Advance
		}
	}
	metrics := font.Metrics()
	width = max(int(math.Ceil(float64(advance)-0.05)), 1)
	height = max(int(math.Ceil(float64(metrics.Ascent+metrics.Descent+metrics.LineGap)-0.05)), 1)
	return width, height
}
