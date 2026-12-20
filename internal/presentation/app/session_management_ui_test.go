package app

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/domain/sessionimport"
)

func writeSessionCSVFixture(t *testing.T, rows [][]string) string {
	t.Helper()
	var content bytes.Buffer
	writer := csv.NewWriter(&content)
	for _, row := range rows {
		if err := writer.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sessions.csv")
	if err := os.WriteFile(path, content.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOverviewSessionPageOnlyShowsSessionManagement(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.overview.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	for _, removed := range []string{uiT178, uiT181, uiT242, uiT243} {
		if _, ok := tt.Find(removed); ok {
			t.Fatalf("overview session page still renders removed summary content %q", removed)
		}
	}
	for _, expected := range []string{uiT635, uiT636, uiT637, uiT837, uiT850, uiT851, "web-1", "db-1", "deploy@127.0.0.1:1"} {
		if _, ok := tt.Find(expected); !ok {
			t.Fatalf("overview session page is missing %q", expected)
		}
	}
}

func TestOverviewSessionPageEmptyState(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.overview.Set(0)
	a.hosts.Set(nil)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	if !tt.HasExactText(uiT704) || !tt.HasExactText(uiT705) {
		t.Fatalf("empty session management state is missing: %v", tt.Texts())
	}
}

func TestSessionManagementColumnsDoNotOverlap(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.overview.Set(0)
	group := model.Group{ID: "g1", Name: "production / core-services"}
	if _, err := a.services.Groups.Save(group); err != nil {
		t.Fatal(err)
	}
	host := model.Host{
		ID: "h3", Name: "very-long-production-session-name-that-must-not-push-other-columns", GroupID: group.ID,
		Addr: "127.0.0.3", Port: 22, User: "administrator", Auth: model.AuthKey,
	}
	if _, err := a.services.Hosts.Save(host); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()

	cases := []struct {
		width     float32
		sidebar   float32
		fullTable bool
	}{
		{width: 1380, sidebar: 240, fullTable: true},
		{width: 1000, sidebar: 240, fullTable: true},
		{width: 1000, sidebar: 360, fullTable: true},
		{width: 820, sidebar: 360, fullTable: false},
		{width: 800, sidebar: 240, fullTable: false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("width-%d-sidebar-%d", int(tc.width), int(tc.sidebar)), func(t *testing.T) {
			a.winW.Set(tc.width)
			a.sideW.Set(tc.sidebar)
			tt := ui.NewTester(func() { a.view(nil) }, tc.width, 800)
			tt.Frame()
			defer tt.Close()

			name := textAccessInfo(t, tt, host.Name)
			if tc.fullTable {
				endpoint := textAccessInfo(t, tt, "administrator@127.0.0.3:22")
				group := textAccessInfo(t, tt, group.Name)
				actions := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT372, host.Name))
				assertColumnsOrdered(t, "name", name.Bounds, "endpoint", endpoint.Bounds)
				assertColumnsOrdered(t, "endpoint", endpoint.Bounds, "group", group.Bounds)
				assertColumnsOrdered(t, "group", group.Bounds, "actions", actions.Bounds)
			} else {
				endpoint := textAccessInfo(t, tt, "administrator@127.0.0.3:22")
				actions := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT372, host.Name))
				assertColumnsOrdered(t, "name", name.Bounds, "endpoint", endpoint.Bounds)
				assertColumnsOrdered(t, "endpoint", endpoint.Bounds, "actions", actions.Bounds)
			}
		})
	}
}

func textAccessInfo(t *testing.T, tt *ui.Tester, name string) ui.AccessInfo {
	t.Helper()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleText && info.Name == name {
			return info
		}
	}
	t.Fatalf("missing accessible text %q", name)
	return ui.AccessInfo{}
}

func accessInfo(t *testing.T, tt *ui.Tester, name string) ui.AccessInfo {
	t.Helper()
	info, ok := tt.AccessNamed(name)
	if !ok {
		t.Fatalf("missing accessible element %q", name)
	}
	return info
}

func assertColumnsOrdered(t *testing.T, leftName string, left ui.Rect, rightName string, right ui.Rect) {
	t.Helper()
	if left.W <= 0 || right.W <= 0 {
		t.Fatalf("%s or %s has no visible width: left=%+v right=%+v", leftName, rightName, left, right)
	}
	if left.X+left.W > right.X+0.01 {
		t.Fatalf("%s overlaps %s: left=%+v right=%+v", leftName, rightName, left, right)
	}
}

func TestSessionManagementEndpointUsesMostFlexSpace(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.overview.Set(0)
	a.winW.Set(1280)
	a.sideW.Set(240)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	name := textAccessInfo(t, tt, "web-1")
	endpoint := textAccessInfo(t, tt, "deploy@127.0.0.1:1")
	if math.Abs(float64(endpoint.Bounds.W-name.Bounds.W)) < 1 {
		t.Fatalf("endpoint column (%v) should receive more space than name column (%v)", endpoint.Bounds.W, name.Bounds.W)
	}
	if name.Bounds.W > sessionNameMaxWidth+0.01 {
		t.Fatalf("name column = %v, want at most %v", name.Bounds.W, sessionNameMaxWidth)
	}
}

func TestSessionManagementRowsOpenEditAndDuplicateHosts(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.overview.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)

	if err := tt.Click(fmt.Sprintf("%s %s", uiT321, "web-1")); err != nil {
		t.Fatal(err)
	}
	if !a.form.open.Peek() || a.form.id != "h1" || a.form.name.Peek() != "web-1" {
		t.Fatalf("edit action did not populate the host form: open=%v id=%q name=%q", a.form.open.Peek(), a.form.id, a.form.name.Peek())
	}

	a.form.open.Set(false)
	tt.Frame()
	if err := tt.Click(fmt.Sprintf("%s %s", uiT120, "web-1")); err != nil {
		t.Fatal(err)
	}
	if got := len(appHosts(a)); got != 3 {
		t.Fatalf("hosts after duplicate = %d, want 3", got)
	}
}

func TestOverviewCreateMenuCreatesGroupAndRejectsInvalidNames(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.overview.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(uiT837); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT838); err != nil {
		t.Fatalf("create menu is missing new group: %v", err)
	}
	tt.Frame()
	if !a.groupFormOpen.Peek() {
		t.Fatal("new group form did not open")
	}
	if err := tt.Click(uiT837); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.groupFormErr.Peek(); got != uiT080 {
		t.Fatalf("empty group error = %q, want %q", got, uiT080)
	}
	if !tt.HasExactText(uiT080) {
		t.Fatalf("empty group validation is not shown inline: %v", tt.Texts())
	}
	if !a.groupFormOpen.Peek() {
		t.Fatal("empty group submission closed the dialog")
	}

	a.groupFormName.Set("生产环境")
	tt.Frame()
	if err := tt.Click(uiT837); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.groupFormOpen.Peek() {
		t.Fatal("successful group creation left the dialog open")
	}
	if a.sessionAssetTab.Peek() != 1 {
		t.Fatalf("active overview tab = %d, want groups", a.sessionAssetTab.Peek())
	}
	groups := appGroups(a)
	created := false
	for _, group := range groups {
		if group.Name == "生产环境" {
			created = true
		}
	}
	if !created {
		t.Fatalf("groups after create = %+v", groups)
	}
	if !tt.HasExactText("生产环境") {
		t.Fatalf("new empty group is missing from the group tab: %v", tt.Texts())
	}

	if err := tt.Click(uiT837); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT838); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.groupFormName.Set("生产环境")
	tt.Frame()
	if err := tt.Click(uiT837); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.groupFormErr.Peek(); got != uiT081 {
		t.Fatalf("duplicate group error = %q, want %q", got, uiT081)
	}
	if !tt.HasExactText(uiT081) {
		t.Fatalf("duplicate group validation is not shown inline: %v", tt.Texts())
	}
	if !a.groupFormOpen.Peek() {
		t.Fatal("duplicate group submission closed the dialog")
	}
}

func TestGroupTabFiltersSessionsAndPrefillsNewSession(t *testing.T) {
	a := uiAppFixture(t)
	group, err := a.services.Groups.Save(model.Group{Name: "生产环境"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := a.services.Hosts.Get("h1")
	if err != nil {
		t.Fatal(err)
	}
	host.GroupID = group.ID
	if _, err := a.services.Hosts.Save(host); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	a.nav.Set(0)
	a.overview.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(uiT851); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sessionAssetTab.Peek() != 1 {
		t.Fatalf("group tab did not activate: %d", a.sessionAssetTab.Peek())
	}
	if err := tt.Click("生产环境"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sessionAssetTab.Peek() != 0 || a.sessionGroupFilter.Peek() != group.ID {
		t.Fatalf("group open state: tab=%d filter=%q", a.sessionAssetTab.Peek(), a.sessionGroupFilter.Peek())
	}
	if !tt.HasExactText(uiT841) {
		t.Fatalf("filtered session tab is missing its breadcrumb: %v", tt.Texts())
	}
	if _, ok := tt.Find("deploy@127.0.0.1:1"); !ok {
		t.Fatal("filtered session for the selected group is missing")
	}
	if _, ok := tt.Find("deploy@127.0.0.2:1"); ok {
		t.Fatal("session outside the selected group remained visible")
	}

	if err := tt.Click(uiT841); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sessionGroupFilter.Peek() != "" {
		t.Fatalf("clearing breadcrumb left filter %q", a.sessionGroupFilter.Peek())
	}
	if _, ok := tt.Find("deploy@127.0.0.2:1"); !ok {
		t.Fatal("clearing the filter did not restore all sessions")
	}

	a.sessionGroupFilter.Set(group.ID)
	tt.Frame()
	if err := tt.Click(uiT837); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(uiT227); err != nil {
		t.Fatalf("create menu is missing new session: %v", err)
	}
	tt.Frame()
	if !a.form.open.Peek() {
		t.Fatal("create > new session did not open the host form")
	}
	if got := a.form.group.Peek(); got != "生产环境" {
		t.Fatalf("new session group preset = %q, want 生产环境", got)
	}
}

func TestGroupFilterEmptyStateAndReturnAll(t *testing.T) {
	a := uiAppFixture(t)
	group, err := a.services.Groups.Save(model.Group{Name: "空分组"})
	if err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	a.nav.Set(0)
	a.overview.Set(0)
	a.sessionAssetTab.Set(1)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click("空分组"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sessionGroupFilter.Peek() != group.ID || a.sessionAssetTab.Peek() != 0 {
		t.Fatalf("empty group open state: filter=%q tab=%d", a.sessionGroupFilter.Peek(), a.sessionAssetTab.Peek())
	}
	if !tt.HasExactText(uiT842) {
		t.Fatalf("filtered empty state is missing its title: %v", tt.Texts())
	}
	if _, ok := tt.Find(uiT843); !ok {
		t.Fatal("filtered empty state is missing the return-all action")
	}
	if err := tt.Click(uiT843); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.sessionGroupFilter.Peek() != "" {
		t.Fatalf("return-all action left filter %q", a.sessionGroupFilter.Peek())
	}
	if _, ok := tt.Find("deploy@127.0.0.1:1"); !ok {
		t.Fatal("return-all action did not restore the session list")
	}
}

func TestGroupTabRenameDeleteEmptyAndMigrateNonEmpty(t *testing.T) {
	a := uiAppFixture(t)
	defaultGroup, ok, err := a.services.Groups.Default()
	if err != nil {
		t.Fatal(err)
	}
	if !ok || defaultGroup.ID != model.DefaultGroupID {
		t.Fatalf("preseeded default group = %+v, ok %v", defaultGroup, ok)
	}
	empty, err := a.services.Groups.Save(model.Group{ID: "g-empty", Name: "空分组", Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	nonEmpty, err := a.services.Groups.Save(model.Group{ID: "g-nonempty", Name: "待迁移", Sort: 3})
	if err != nil {
		t.Fatal(err)
	}
	host, err := a.services.Hosts.Get("h1")
	if err != nil {
		t.Fatal(err)
	}
	host.GroupID = nonEmpty.ID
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

	if err := tt.Click(fmt.Sprintf("%s %s", uiT385, empty.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.groupFormOpen.Peek() || a.groupFormEditID != empty.ID {
		t.Fatalf("rename dialog state: open=%v id=%q", a.groupFormOpen.Peek(), a.groupFormEditID)
	}
	a.groupFormName.Set("新空分组")
	tt.Frame()
	if err := tt.Click(uiT050); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("新空分组") {
		t.Fatalf("renamed group is missing: %v", tt.Texts())
	}

	if err := tt.Click(fmt.Sprintf("%s %s", uiT092, "新空分组")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(uiT847) || !tt.HasExactText(fmt.Sprintf(uiT848, "新空分组")) {
		t.Fatalf("empty group delete confirmation is incomplete: %v", tt.Texts())
	}
	if err := tt.Click(uiT088); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, group := range appGroups(a) {
		if group.ID == empty.ID {
			t.Fatal("empty group remained after delete confirmation")
		}
	}

	if err := tt.Click(fmt.Sprintf("%s %s", uiT092, nonEmpty.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(fmt.Sprintf(uiT859, 1)) || !tt.HasExactText(uiT357) {
		t.Fatalf("non-empty group delete dialog is incomplete: %v", tt.Texts())
	}
	if err := tt.Click(uiT357); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, group := range appGroups(a) {
		if group.ID == nonEmpty.ID {
			t.Fatal("non-empty group remained after migration delete")
		}
	}
	updated, err := a.services.Hosts.Get("h1")
	if err != nil {
		t.Fatal(err)
	}
	if updated.GroupID != defaultGroup.ID {
		t.Fatalf("host group after deleting its group = %q, want default %q", updated.GroupID, defaultGroup.ID)
	}
}

func TestGroupTableLongNameDoesNotOverlapActions(t *testing.T) {
	a := uiAppFixture(t)
	longName := "production-core-services-with-a-very-long-group-name-that-must-clip"
	if _, err := a.services.Groups.Save(model.Group{Name: longName}); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()
	a.nav.Set(0)
	a.overview.Set(0)
	a.sessionAssetTab.Set(1)
	a.winW.Set(820)
	a.sideW.Set(240)
	tt := ui.NewTester(func() { a.view(nil) }, 820, 800)
	tt.Frame()
	defer tt.Close()

	name := textAccessInfo(t, tt, longName)
	rename := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT385, longName))
	remove := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT092, longName))
	if name.Bounds.X+name.Bounds.W > 821 {
		t.Fatalf("long group name escapes the viewport: %+v", name.Bounds)
	}
	assertColumnsOrdered(t, "group name", name.Bounds, "rename action", rename.Bounds)
	assertColumnsOrdered(t, "rename action", rename.Bounds, "delete action", remove.Bounds)
	if remove.Bounds.X+remove.Bounds.W > 821 {
		t.Fatalf("group delete action escapes the viewport: %+v", remove.Bounds)
	}
}

func TestSessionCSVImportDialogMapsAndImportsHost(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.overview.Set(0)
	a.keyVault.dir = t.TempDir()
	path := writeSessionCSVFixture(t, [][]string{
		{"name", "host", "port", "username", "auth_method", "password", "key_name", "key_public_key", "folder_path", "environment", "project", "tags", "notes", "keep_alive", "term_type"},
		{"imported-web", "127.0.0.50", "2222", "deploy", "password", "  secret  ", "", "", `["prod","core"]`, "production", "billing", `["critical","web"]`, "imported note", "30", "xterm-256color"},
	})
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 900)
	if err := tt.Click(uiT637); err != nil {
		t.Fatal(err)
	}
	if !a.sessionCSV.open.Peek() {
		t.Fatal("import action did not open the CSV dialog")
	}

	a.loadSessionCSVFile(path)
	tt.Frame()
	if a.sessionCSV.provider.Peek() != sessionCSVProviderLabel(sessionimport.ProviderMSSH) {
		t.Fatalf("detected provider = %q, want MSSH", a.sessionCSV.provider.Peek())
	}
	if !tt.HasExactText(uiT638) || !tt.HasExactText(uiT644) || !tt.HasExactText(uiT288) {
		t.Fatalf("import dialog is missing mapping controls: %v", tt.Texts())
	}
	if missing := a.missingSessionCSVFields(false); len(missing) != 0 {
		t.Fatalf("required fields were not auto-mapped: %v", missing)
	}
	if err := tt.Click(uiT288); err != nil {
		t.Fatal(err)
	}

	summary := a.sessionCSV.summary.Peek()
	if summary == nil || summary.Total != 1 || summary.Imported != 1 || summary.Failed != 0 {
		t.Fatalf("import summary = %+v", summary)
	}
	if !tt.HasExactText(uiT658) {
		t.Fatal("import result summary is not rendered")
	}
	hosts := appHosts(a)
	groups := appGroups(a)
	var imported *model.Host
	for index := range hosts {
		if hosts[index].Name == "imported-web" {
			imported = &hosts[index]
			break
		}
	}
	if imported == nil {
		t.Fatalf("imported host was not stored: %#v", hosts)
	}
	if imported.Addr != "127.0.0.50" || imported.Port != 2222 || imported.User != "deploy" || imported.Auth != model.AuthPassword {
		t.Fatalf("imported host = %+v", imported)
	}
	if !reflect.DeepEqual(imported.Tags, []string{"critical", "web"}) || imported.Environment != "production" || imported.Project != "billing" || imported.Notes != "imported note" {
		t.Fatalf("imported metadata = %+v", imported)
	}
	var importedGroup model.Group
	for _, group := range groups {
		if group.Name == "prod / core" {
			importedGroup = group
			break
		}
	}
	if importedGroup.ID == "" || imported.GroupID != importedGroup.ID {
		t.Fatalf("imported group = %#v, host group = %q", groups, imported.GroupID)
	}
	if got := a.getSecret(imported.ID); got != "  secret  " {
		t.Fatalf("imported password = %q, want surrounding whitespace preserved", got)
	}
	if got := appCredential(a, imported.ID+"#password"); got != "  secret  " {
		t.Fatalf("imported persisted password = %q, want surrounding whitespace preserved", got)
	}
}

func TestApplySessionCSVImportDuplicatePolicies(t *testing.T) {
	a := uiAppFixture(t)
	a.keyVault.dir = t.TempDir()
	original := appHosts(a)[0]
	original.CreatedAt = time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	original.Sort = 7
	original.CertPath = "~/.ssh/id_ed25519-cert.pub"
	original.Startup = "tmux new -A -s main"
	original.AgentForwarding = true
	original.LastConnectedAt = time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)
	if _, err := a.services.Hosts.Save(original); err != nil {
		t.Fatal(err)
	}
	a.refreshStore()

	row := sessionimport.ParsedRow{Row: 2, Record: sessionimport.Record{
		Name: "WEB-1", Host: original.Addr, Port: original.Port, Username: "DEPLOY",
		AuthMethod: model.AuthPassword, FolderPath: []string{"prod", "core"}, Project: "billing",
		Tags: []string{"critical"}, Notes: "updated", Environment: "production", KeepAlive: 30,
		TermType: "xterm-256color",
	}}

	skipped, _ := a.applySessionCSVImport([]sessionimport.ParsedRow{row}, true)
	if skipped.Skipped != 1 || skipped.Updated != 0 || skipped.Imported != 0 {
		t.Fatalf("skip summary = %+v", skipped)
	}
	afterSkip := appHosts(a)[0]
	if afterSkip.Notes != original.Notes || afterSkip.GroupID != original.GroupID {
		t.Fatalf("skip policy changed the host: %+v", afterSkip)
	}

	updated, _ := a.applySessionCSVImport([]sessionimport.ParsedRow{row}, false)
	if updated.Updated != 1 || updated.Imported != 0 || updated.Failed != 0 {
		t.Fatalf("overwrite summary = %+v", updated)
	}
	afterOverwrite := appHosts(a)[0]
	if afterOverwrite.ID != original.ID || !afterOverwrite.CreatedAt.Equal(original.CreatedAt) {
		t.Fatalf("overwrite lost identity or creation time: %+v", afterOverwrite)
	}
	if afterOverwrite.Sort != original.Sort || afterOverwrite.CertPath != original.CertPath || afterOverwrite.Startup != original.Startup || !afterOverwrite.AgentForwarding || !afterOverwrite.LastConnectedAt.Equal(original.LastConnectedAt) {
		t.Fatalf("overwrite lost preserved fields: %+v", afterOverwrite)
	}
	if afterOverwrite.Notes != "updated" || afterOverwrite.Project != "billing" || afterOverwrite.Environment != "production" || !reflect.DeepEqual(afterOverwrite.Tags, []string{"critical"}) {
		t.Fatalf("overwrite did not update host metadata: %+v", afterOverwrite)
	}
}

func TestResolveSessionCSVKeyUsesPublicKeyNameAndRejectsAmbiguity(t *testing.T) {
	a, _ := newHarnessApp(t)
	prod, err := a.services.Identities.Upsert(model.Identity{Name: "prod-unique", Path: "/keys/a/mterm-import-key", PublicKey: "ssh-ed25519 AAAA prod"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := a.services.Identities.Upsert(model.Identity{Name: "dev-unique", Path: "/keys/b/mterm-import-key", PublicKey: "ssh-ed25519 BBBB dev"})
	if err != nil {
		t.Fatal(err)
	}
	path, identity, err := a.services.Imports.ResolveSessionCSVKey(sessionimport.Record{AuthMethod: model.AuthKey, KeyPublicKey: "ssh-ed25519 BBBB dev"})
	if err != nil || path != dev.Path || identity != dev.ID {
		t.Fatalf("public-key resolution = %q, %q, %v", path, identity, err)
	}
	path, identity, err = a.services.Imports.ResolveSessionCSVKey(sessionimport.Record{AuthMethod: model.AuthKey, KeyName: "prod-unique"})
	if err != nil || path != prod.Path || identity != prod.ID {
		t.Fatalf("name resolution = %q, %q, %v", path, identity, err)
	}
	if _, _, err := a.services.Imports.ResolveSessionCSVKey(sessionimport.Record{AuthMethod: model.AuthKey, KeyName: "mterm-import-key"}); err == nil {
		t.Fatal("ambiguous basename did not return an error")
	}
	if _, _, err := a.services.Imports.ResolveSessionCSVKey(sessionimport.Record{AuthMethod: model.AuthKey}); err == nil || !strings.Contains(err.Error(), "缺少密钥") {
		t.Fatalf("missing key error = %v", err)
	}
}
