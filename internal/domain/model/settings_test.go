package model

import "testing"

func TestDefaultTerminalFontAndLegacyMigration(t *testing.T) {
	def := DefaultSettings()
	if def.FontFamily != "Consolas,'Courier New','Droid Sans Mono', monospace" || def.FontSize != 16 ||
		def.TerminalConfigVersion != 2 {
		t.Fatalf("default terminal font = %+v", def)
	}

	legacy := def
	legacy.TerminalConfigVersion = 1
	legacy.FontFamily = "JetBrains Mono"
	legacy.FontSize = 13
	migrated, warnings := NormalizeSettings(legacy)
	if migrated.FontFamily != def.FontFamily || migrated.FontSize != def.FontSize ||
		migrated.TerminalConfigVersion != def.TerminalConfigVersion || len(warnings) != 0 {
		t.Fatalf("legacy defaults migrated=%+v warnings=%v", migrated, warnings)
	}

	custom := legacy
	custom.FontFamily = "Fira Code"
	custom.FontSize = 14
	preserved, warnings := NormalizeSettings(custom)
	if preserved.FontFamily != "Fira Code" || preserved.FontSize != 14 ||
		preserved.TerminalConfigVersion != def.TerminalConfigVersion || len(warnings) != 0 {
		t.Fatalf("custom font was overwritten: %+v warnings=%v", preserved, warnings)
	}
}
