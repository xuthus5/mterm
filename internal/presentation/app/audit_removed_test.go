package app

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
)

func TestAuditLoggingIsRemovedFromUIAndSettings(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	root := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	if _, ok := root.Find("审计日志"); ok {
		t.Fatal("overview navigation still exposes audit logs")
	}

	a.loadSettingsForm()
	a.settingsTab.Set(3)
	settings := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	if _, ok := settings.Find("启用安全审计"); ok {
		t.Fatal("security settings still expose the audit toggle")
	}

	raw, err := json.Marshal(model.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	lowered := bytes.ToLower(raw)
	for _, legacy := range [][]byte{[]byte("auditlog"), []byte("auditpath"), []byte("auditfile")} {
		if bytes.Contains(lowered, legacy) {
			t.Fatalf("default settings still serialize legacy shell audit fields: %s", raw)
		}
	}
}
