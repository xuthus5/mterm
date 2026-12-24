package app

import (
	"errors"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

func TestMacroSidebarShowsDefaultGroupAndCollapsesMacros(t *testing.T) {
	a := uiAppFixture(t)
	a.refreshMacroBindings()
	a.nav.Set(2)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if !tt.HasExactText(model.DefaultGroupName) {
		t.Fatalf("macro sidebar is missing the default group: %v", tt.Texts())
	}
	if _, ok := tt.Find(uiT311); !ok {
		t.Fatal("macro sidebar is missing the group management action")
	}
	if _, ok := tt.Find(uiT228); !ok {
		t.Fatal("macro sidebar is missing the new-macro action")
	}
	a.openMacroForm("")
	if got := a.macroGroup.Peek(); got != model.DefaultGroupName {
		t.Fatalf("new macro group = %q, want %q", got, model.DefaultGroupName)
	}
	a.macroName.Set("disk")
	a.macroCommand.Set("df -h")
	a.saveMacroForm()
	tt.Frame()
	if !tt.HasText("disk") {
		t.Fatal("new macro is not visible under the default group")
	}
	macros, err := a.services.Macros.List()
	if err != nil || len(macros) != 1 || macros[0].GroupID != model.DefaultGroupID {
		t.Fatalf("saved macro = %+v, %v", macros, err)
	}

	if err := tt.Click(model.DefaultGroupName); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("disk"); ok {
		t.Fatal("collapsed macro group still shows its macros")
	}
	if err := tt.Click(model.DefaultGroupName); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("disk"); !ok {
		t.Fatal("expanded macro group did not restore its macros")
	}
}

func TestMacroDialogDefaultsToMarkedGroupAndMovesMacro(t *testing.T) {
	a := uiAppFixture(t)
	production, err := a.services.MacroGroups.Save(model.Group{ID: "mg-production", Name: "生产", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	staging, err := a.services.MacroGroups.Save(model.Group{ID: "mg-staging", Name: "测试", Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.services.MacroGroups.SetDefault(staging.ID); err != nil {
		t.Fatal(err)
	}
	a.refreshMacroBindings()

	a.openMacroForm("")
	tt := ui.NewTester(func() { a.macroDialog() }, 900, 700)
	tt.Frame()
	defer tt.Close()
	if got := a.macroGroup.Peek(); got != staging.Name {
		t.Fatalf("new macro group = %q, want %q", got, staging.Name)
	}
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT079)
	if !ok || trigger.Value != staging.Name {
		t.Fatalf("macro group dropdown = %+v, ok %v", trigger, ok)
	}
	a.macroName.Set("deploy")
	a.macroCommand.Set("echo deploy")
	a.saveMacroForm()
	tt.Frame()
	macros, err := a.services.Macros.List()
	if err != nil || len(macros) != 1 || macros[0].GroupID != staging.ID {
		t.Fatalf("created macro = %+v, %v; want group %q", macros, err, staging.ID)
	}

	a.openMacroForm(macros[0].ID)
	tt.Frame()
	if got := a.macroGroup.Peek(); got != staging.Name {
		t.Fatalf("edited macro group = %q, want %q", got, staging.Name)
	}
	a.macroGroup.Set(production.Name)
	a.saveMacroForm()
	tt.Frame()
	macros, err = a.services.Macros.List()
	if err != nil || len(macros) != 1 || macros[0].GroupID != production.ID {
		t.Fatalf("moved macro = %+v, %v; want group %q", macros, err, production.ID)
	}
}

func TestMacroGroupManagerDefaultProtectionAndDeletionModes(t *testing.T) {
	a := uiAppFixture(t)
	production, err := a.services.MacroGroups.Save(model.Group{ID: "mg-production", Name: "生产环境", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := a.services.MacroGroups.Save(model.Group{ID: "mg-temporary", Name: "临时分组", Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	moving, err := a.services.Macros.Upsert("", model.Macro{
		Name: "moving", Command: "echo moving", GroupID: temporary.ID, Scope: "session",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.refreshMacroBindings()
	a.nav.Set(2)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(uiT311); err != nil {
		t.Fatalf("could not open macro group manager: %v", err)
	}
	tt.Frame()
	if !a.macroGroupOpen.Peek() {
		t.Fatal("macro group manager did not open")
	}
	if !tt.HasExactText(uiT853) || !tt.HasExactText(uiT1237) {
		t.Fatalf("macro group manager is incomplete: %v", tt.Texts())
	}

	if err := tt.Click(fmt.Sprintf("%s %s", uiT854, production.Name)); err != nil {
		t.Fatalf("could not set macro default group: %v", err)
	}
	tt.Frame()
	defaultGroup, ok, err := a.services.MacroGroups.Default()
	if err != nil || !ok || defaultGroup.ID != production.ID {
		t.Fatalf("macro default group = %+v, ok %v, err %v", defaultGroup, ok, err)
	}
	removeDefault := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT092, production.Name))
	if !removeDefault.Disabled {
		t.Fatal("default macro group delete action is not disabled")
	}
	removeSeeded := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT092, model.DefaultGroupName))
	if removeSeeded.Disabled {
		t.Fatal("seeded macro group stayed protected after another group became default")
	}

	if err := tt.Click(fmt.Sprintf("%s %s", uiT092, temporary.Name)); err != nil {
		t.Fatalf("could not open macro group delete dialog: %v", err)
	}
	tt.Frame()
	if a.macroGroupDeleteMacros.Peek() {
		t.Fatal("delete-with-macros option is checked by default")
	}
	if !tt.HasExactText(fmt.Sprintf(uiT1239, 1)) || !tt.HasExactText(uiT1246) {
		t.Fatalf("migrate-to-default dialog is incomplete: %v", tt.Texts())
	}
	if err := tt.Click(uiT1246); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	macros, err := a.services.Macros.List()
	if err != nil || len(macros) != 1 || macros[0].ID != moving.ID || macros[0].GroupID != production.ID {
		t.Fatalf("macros after group migration = %+v, %v", macros, err)
	}
	if _, ok, err := a.services.MacroGroups.FindByName(temporary.Name); err != nil || ok {
		t.Fatalf("deleted macro group still exists: ok=%v err=%v", ok, err)
	}

	obsolete, err := a.services.MacroGroups.Save(model.Group{ID: "mg-obsolete", Name: "废弃分组", Sort: 3})
	if err != nil {
		t.Fatal(err)
	}
	doomed, err := a.services.Macros.Upsert("", model.Macro{
		Name: "doomed", Command: "echo doomed", GroupID: obsolete.ID, Scope: "session",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.refreshMacroBindings()
	tt.Frame()
	if err := tt.Click(fmt.Sprintf("%s %s", uiT092, obsolete.Name)); err != nil {
		t.Fatalf("could not open cascade macro group dialog: %v", err)
	}
	tt.Frame()
	if err := tt.Click(uiT1241); err != nil {
		t.Fatalf("could not check delete-with-macros: %v", err)
	}
	tt.Frame()
	if !a.macroGroupDeleteMacros.Peek() {
		t.Fatal("delete-with-macros switch did not turn on")
	}
	if !tt.HasExactText(fmt.Sprintf(uiT1240, 1)) || !tt.HasExactText(uiT1242) {
		t.Fatalf("cascade delete dialog is incomplete: %v", tt.Texts())
	}
	if err := tt.Click(uiT1242); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, macro := range mustMacros(t, a) {
		if macro.ID == doomed.ID {
			t.Fatalf("macro survived cascade group deletion: %+v", macro)
		}
	}
	if _, ok, err := a.services.MacroGroups.FindByName(obsolete.Name); err != nil || ok {
		t.Fatalf("obsolete macro group still exists: ok=%v err=%v", ok, err)
	}
	if _, err := a.services.MacroGroups.RemoveWithDelete(production.ID); !errors.Is(err, domain.ErrDefaultGroup) {
		t.Fatalf("service removed default macro group: %v", err)
	}
}

func mustMacros(t *testing.T, a *app) []model.Macro {
	t.Helper()
	macros, err := a.services.Macros.List()
	if err != nil {
		t.Fatal(err)
	}
	return macros
}
