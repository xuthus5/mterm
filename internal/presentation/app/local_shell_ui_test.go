package app

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
)

func localShellTestCandidates() []application.LocalShellCandidate {
	return []application.LocalShellCandidate{
		{Name: "Bash", Path: "/bin/bash"},
		{Name: "Zsh", Path: "/usr/bin/zsh"},
	}
}

func TestLocalShellSettingsDetectionAndSelection(t *testing.T) {
	a := uiAppFixture(t)
	a.services.Shell = fakes.Shell{Path: "/bin/sh", Candidates: localShellTestCandidates()}
	a.loadSettingsForm()
	a.settingsTab.Set(1)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()

	for _, text := range []string{uiT1172, uiT1173, uiT1174, "当前使用：/bin/sh"} {
		if !tt.HasExactText(text) {
			t.Errorf("terminal settings page is missing %q", text)
		}
	}
	if got := a.settingsForm.localShellOption.Peek(); got != uiT1170 {
		t.Fatalf("default local shell option = %q", got)
	}
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT1174)
	if !ok {
		t.Fatal("local shell selector has no accessible label")
	}
	zshOption := fmt.Sprintf(uiT1177, "Zsh", "/usr/bin/zsh")
	tt.ClickAt(trigger.Bounds.Center())
	tt.Frame()
	if err := tt.Click(zshOption); err != nil {
		t.Fatalf("choose zsh: %v", err)
	}
	tt.Frame()
	if got := a.settingsForm.localShellOption.Peek(); got != zshOption {
		t.Fatalf("selected local shell option = %q", got)
	}
	if !tt.HasExactText("当前使用：/usr/bin/zsh") {
		t.Fatalf("selected local shell preview missing: %v", tt.Texts())
	}
	saveSettingsInTest(t, a)
	if got := appSettings(a).LocalShell; got != "/usr/bin/zsh" {
		t.Fatalf("saved local shell = %q", got)
	}

	a.loadSettingsForm()
	if got := a.settingsForm.localShellOption.Peek(); got != zshOption {
		t.Fatalf("reloaded local shell option = %q", got)
	}
}

func TestLocalShellSettingsManualPathAndValidation(t *testing.T) {
	a := uiAppFixture(t)
	a.services.Shell = fakes.Shell{Path: "/bin/sh", Candidates: localShellTestCandidates()}
	cfg := a.settings()
	cfg.LocalShell = "/opt/custom/shell"
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	a.loadSettingsForm()
	a.settingsTab.Set(1)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	if got := a.settingsForm.localShellOption.Peek(); got != uiT1171 {
		t.Fatalf("unmatched configured shell option = %q, want manual", got)
	}
	if got := a.settingsForm.localShellPath.Peek(); got != "/opt/custom/shell" {
		t.Fatalf("manual shell path = %q", got)
	}
	if _, ok := tt.AccessByRole(ui.RoleTextField, uiT1176); !ok {
		t.Fatal("manual local shell path field has no accessible label")
	}

	var toasts []string
	a.showToast = func(text string) { toasts = append(toasts, text) }
	a.settingsForm.localShellPath.Set("")
	a.saveSettingsForm()
	if len(toasts) != 1 || toasts[0] != uiT1178 {
		t.Fatalf("empty manual shell toasts = %v", toasts)
	}
	if got := appSettings(a).LocalShell; got != "/opt/custom/shell" {
		t.Fatalf("invalid manual shell changed persisted setting: %q", got)
	}

	a.settingsForm.localShellOption.Set(uiT1170)
	saveSettingsInTest(t, a)
	if got := appSettings(a).LocalShell; got != "" {
		t.Fatalf("auto local shell persisted %q, want empty", got)
	}
	if got := appSettings(a).LocalShell; got != model.DefaultSettings().LocalShell {
		t.Fatalf("auto local shell != default: %q", got)
	}
}
