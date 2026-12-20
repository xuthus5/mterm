package app

import (
	s "github.com/egoist/mygo/style"

	"mterm/internal/presentation/components"
)

func listCellStyle(attrs ...s.Attr) s.Attr        { return components.CellStyle(attrs...) }
func listGrowStyle(grow, maxWidth float32) s.Attr { return components.GrowStyle(grow, maxWidth) }
func listGrowCellStyle(grow, maxWidth float32, attrs ...s.Attr) s.Attr {
	return components.GrowCellStyle(grow, maxWidth, attrs...)
}
func listFixedCellStyle(width float32, attrs ...s.Attr) s.Attr {
	return components.FixedCellStyle(width, attrs...)
}
func listRowStyle(attrs ...s.Attr) s.Attr { return components.RowStyle(attrs...) }
