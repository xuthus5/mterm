package terminalx

import (
	"testing"

	"mterm/internal/domain/model"
)

func TestCellSizeFollowsConfiguredFont(t *testing.T) {
	smallSettings := model.DefaultSettings()
	smallSettings.FontSize = 13
	smallW, smallH := CellSize(smallSettings)

	largeSettings := smallSettings
	largeSettings.FontSize = 26
	largeW, largeH := CellSize(largeSettings)

	if smallW <= 0 || smallH <= 0 || largeW <= smallW || largeH <= smallH {
		t.Fatalf("cell sizes = %dx%d and %dx%d, want positive growth with font size", smallW, smallH, largeW, largeH)
	}
}
