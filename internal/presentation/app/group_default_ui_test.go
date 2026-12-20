package app

import (
	"errors"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

func TestNewSessionGroupDropdownDefaultsToMarkedGroup(t *testing.T) {
	a := uiAppFixture(t)
	production, err := a.services.Groups.Save(model.Group{ID: "g-production", Name: "生产环境", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	staging, err := a.services.Groups.Save(model.Group{ID: "g-staging", Name: "测试环境", Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.services.Groups.SetDefault(staging.ID); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	a.nav.Set(0)
	a.overview.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(uiT837); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT227); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.form.open.Peek() {
		t.Fatal("new session dialog did not open")
	}
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT079)
	if !ok {
		t.Fatalf("new session group field is not a dropdown: %v", tt.AccessAll())
	}
	if trigger.Value != staging.Name {
		t.Fatalf("group dropdown value = %q, want default %q", trigger.Value, staging.Name)
	}

	a.form.name.Set("default-host")
	a.form.addr.Set("127.0.0.20")
	a.form.user.Set("deploy")
	tt.Frame()
	if err := tt.Click(uiT053); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	saved := appHostByName(t, a, "default-host")
	if saved.GroupID != staging.ID {
		t.Fatalf("new session group = %q, want default %q", saved.GroupID, staging.ID)
	}

	secondHost, err := a.services.Hosts.Get("h2")
	if err != nil {
		t.Fatal(err)
	}
	a.openHostForm(&secondHost)
	tt.Frame()
	trigger, ok = tt.AccessByRole(ui.RolePopUpButton, uiT079)
	if !ok {
		t.Fatal("edit session group dropdown is missing")
	}
	tt.ClickAt(trigger.Bounds.Center())
	tt.Frame()
	if err := tt.Click(production.Name); err != nil {
		t.Fatalf("could not choose production group from dropdown: %v", err)
	}
	tt.Frame()
	if got := a.form.group.Peek(); got != production.Name {
		t.Fatalf("selected group = %q, want %q", got, production.Name)
	}
	a.form.name.Set("production-host")
	a.form.addr.Set("127.0.0.21")
	a.form.user.Set("deploy")
	tt.Frame()
	if err := tt.Click(uiT052); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	secondHost, err = a.services.Hosts.Get("h2")
	if err != nil {
		t.Fatal(err)
	}
	if secondHost.GroupID != production.ID {
		t.Fatalf("selected session group = %q, want %q", secondHost.GroupID, production.ID)
	}

	firstHost, err := a.services.Hosts.Get("h1")
	if err != nil {
		t.Fatal(err)
	}
	a.openHostForm(&firstHost)
	a.form.group.Set("")
	tt.Frame()
	if err := tt.Click(uiT052); err != nil {
		t.Fatal(err)
	}
	firstHost, err = a.services.Hosts.Get("h1")
	if err != nil {
		t.Fatal(err)
	}
	if firstHost.GroupID != staging.ID {
		t.Fatalf("unselected session group = %q, want default %q", firstHost.GroupID, staging.ID)
	}
}

func TestGroupManagementMarksDefaultAndDeletesWithChoice(t *testing.T) {
	a := uiAppFixture(t)
	production, err := a.services.Groups.Save(model.Group{ID: "g-production", Name: "生产环境", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	temporary, err := a.services.Groups.Save(model.Group{ID: "g-temporary", Name: "临时分组", Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	host, err := a.services.Hosts.Get("h1")
	if err != nil {
		t.Fatal(err)
	}
	host.GroupID = temporary.ID
	if _, err := a.services.Hosts.Save(host); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	a.nav.Set(0)
	a.overview.Set(0)
	a.sessionAssetTab.Set(1)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(fmt.Sprintf("%s %s", uiT854, production.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	groups := appGroups(a)
	defaultCount := 0
	for _, group := range groups {
		if group.IsDefault {
			defaultCount++
			if group.ID != production.ID {
				t.Fatalf("default group = %q, want %q", group.ID, production.ID)
			}
		}
	}
	if defaultCount != 1 {
		t.Fatalf("default group count = %d, want 1", defaultCount)
	}
	if !tt.HasExactText(uiT853) || !tt.HasExactText(uiT857) {
		t.Fatalf("default group marker or toast is missing: %v", tt.Texts())
	}
	removeDefault := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT092, production.Name))
	if !removeDefault.Disabled {
		t.Fatal("default group delete action is not disabled")
	}
	removeSeeded := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT092, model.DefaultGroupName))
	if removeSeeded.Disabled {
		t.Fatal("seeded default group remained protected after another group became default")
	}
	if err := tt.Click(fmt.Sprintf("%s %s", uiT092, model.DefaultGroupName)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(uiT847) {
		t.Fatalf("seeded empty group delete confirmation is missing: %v", tt.Texts())
	}
	if err := tt.Click(uiT088); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, group := range appGroups(a) {
		if group.ID == model.DefaultGroupID {
			t.Fatal("non-default seeded group remained after delete")
		}
	}

	if err := tt.Click(fmt.Sprintf("%s %s", uiT092, temporary.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(fmt.Sprintf(uiT859, 1)) || !tt.HasExactText(uiT357) {
		t.Fatalf("migrate-to-default delete dialog is incomplete: %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, uiT861); !ok {
		t.Fatal("group delete mode dropdown is missing")
	}
	if err := tt.Click(uiT357); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	updated, err := a.services.Hosts.Get("h1")
	if err != nil {
		t.Fatal(err)
	}
	if updated.GroupID != production.ID {
		t.Fatalf("session after moving group = %q, want default %q", updated.GroupID, production.ID)
	}

	obsolete, err := a.services.Groups.Save(model.Group{ID: "g-obsolete", Name: "废弃分组", Sort: 3})
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.services.Hosts.Get("h2")
	if err != nil {
		t.Fatal(err)
	}
	second.GroupID = obsolete.ID
	if _, err := a.services.Hosts.Save(second); err != nil {
		t.Fatal(err)
	}
	if err := a.services.Credentials.Set(second.ID+"#password", "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "web", HostID: second.ID, Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 8090,
		TargetHost: "127.0.0.1", TargetPort: 80,
	}); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	tt.Frame()

	if err := tt.Click(fmt.Sprintf("%s %s", uiT092, obsolete.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	mode, ok := tt.AccessByRole(ui.RolePopUpButton, uiT861)
	if !ok {
		t.Fatal("group delete mode dropdown is missing")
	}
	tt.ClickAt(mode.Bounds.Center())
	tt.Frame()
	if err := tt.Click(uiT863); err != nil {
		t.Fatalf("could not choose delete-with-sessions mode: %v", err)
	}
	tt.Frame()
	if a.groupDeleteMode.Peek() != uiT863 {
		t.Fatalf("delete mode = %q, want %q", a.groupDeleteMode.Peek(), uiT863)
	}
	if !tt.HasExactText(fmt.Sprintf(uiT860, 1)) || !tt.HasExactText(uiT864) {
		t.Fatalf("delete-with-sessions dialog is incomplete: %v", tt.Texts())
	}
	if err := tt.Click(uiT864); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if _, err := a.services.Hosts.Get("h2"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("session after delete-with-group error = %v, want ErrNotFound", err)
	}
	if value, err := a.services.Credentials.Get("h2#password"); err != nil || value != "" {
		t.Fatalf("credential after delete-with-group = %q, %v, want empty", value, err)
	}
	if profiles, err := a.services.TunnelProfiles.ListForHost("h2"); err != nil || len(profiles) != 0 {
		t.Fatalf("tunnel profiles after delete-with-group = %+v, %v", profiles, err)
	}
	for _, group := range appGroups(a) {
		if group.ID == obsolete.ID {
			t.Fatal("obsolete group remained after delete-with-sessions")
		}
	}
	for _, tab := range a.tabs.Peek() {
		if tab.key == "h2" {
			t.Fatal("deleted session tab remained open")
		}
	}
}

func TestSidebarGroupManagerMarksDefaultAndProtectsIt(t *testing.T) {
	a := uiAppFixture(t)
	group, err := a.services.Groups.Save(model.Group{ID: "g-sidebar", Name: "生产环境", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	a.groupOpen.Set(true)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(fmt.Sprintf("%s %s", uiT854, group.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	groups := appGroups(a)
	marked := false
	for _, candidate := range groups {
		if candidate.ID == group.ID {
			marked = candidate.IsDefault
		}
	}
	if !marked {
		t.Fatalf("sidebar group manager did not mark default: %+v", groups)
	}
	if !tt.HasExactText(uiT853) {
		t.Fatalf("sidebar group manager is missing the default badge: %v", tt.Texts())
	}
	remove := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT092, group.Name))
	if !remove.Disabled {
		t.Fatal("sidebar group manager allows deleting the default group")
	}
}

func TestGroupListKeepsVirtualUngroupedBucket(t *testing.T) {
	a := uiAppFixture(t)
	local, err := a.services.Groups.Save(model.Group{ID: "g-local", Name: "local", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.services.Groups.SetDefault(local.ID); err != nil {
		t.Fatal(err)
	}
	host, err := a.services.Hosts.Get("h1")
	if err != nil {
		t.Fatal(err)
	}
	host.GroupID = local.ID
	if _, err := a.services.Hosts.Save(host); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	a.nav.Set(0)
	a.overview.Set(0)
	a.sessionAssetTab.Set(1)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if !tt.HasExactText(local.Name) || !tt.HasExactText(uiT244) {
		t.Fatalf("group list is missing local or ungrouped: %v", tt.Texts())
	}
	for _, action := range []string{uiT854, uiT385, uiT092} {
		if _, ok := tt.AccessNamed(fmt.Sprintf("%s %s", action, uiT244)); ok {
			t.Fatalf("virtual ungrouped row exposes management action %q", action)
		}
	}

	if err := tt.Click(uiT244); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sessionGroupFilter.Peek() != ungroupedGroupID || a.sessionAssetTab.Peek() != 0 {
		t.Fatalf("ungrouped open state: filter=%q tab=%d", a.sessionGroupFilter.Peek(), a.sessionAssetTab.Peek())
	}
	if _, ok := tt.Find("deploy@127.0.0.1:1"); ok {
		t.Fatal("session assigned to local remained under ungrouped filter")
	}
	if _, ok := tt.Find("deploy@127.0.0.2:1"); !ok {
		t.Fatal("ungrouped session is missing from the ungrouped filter")
	}

	if err := tt.Click(uiT837); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT227); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.form.group.Peek(); got != uiT244 {
		t.Fatalf("new session group from ungrouped filter = %q, want %q", got, uiT244)
	}
}

func TestPreseededDefaultGroupIsAvailableOnFirstLaunch(t *testing.T) {
	a := uiAppFixture(t)
	a.refreshStore()
	groups := appGroups(a)
	var defaultGroup model.Group
	for _, group := range groups {
		if group.ID == model.DefaultGroupID {
			defaultGroup = group
			break
		}
	}
	if defaultGroup.ID == "" || defaultGroup.Name != model.DefaultGroupName || !defaultGroup.IsDefault {
		t.Fatalf("preseeded default group = %+v, groups = %+v", defaultGroup, groups)
	}
	a.nav.Set(0)
	a.overview.Set(0)
	a.sessionAssetTab.Set(1)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if !tt.HasExactText(uiT866) {
		t.Fatalf("group list is missing the built-in default group: %v", tt.Texts())
	}
	remove := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT092, model.DefaultGroupName))
	if !remove.Disabled {
		t.Fatal("built-in default group delete action is not disabled")
	}
	a.openHostForm(nil)
	tt.Frame()
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT079)
	if !ok {
		t.Fatal("new session group dropdown is missing")
	}
	if trigger.Value != model.DefaultGroupName {
		t.Fatalf("new session group default = %q, want %q", trigger.Value, model.DefaultGroupName)
	}
}

func appHostByName(t *testing.T, a *app, name string) model.Host {
	t.Helper()
	for _, host := range appHosts(a) {
		if host.Name == name {
			return host
		}
	}
	t.Fatalf("host %q not found in %+v", name, appHosts(a))
	return model.Host{}
}
