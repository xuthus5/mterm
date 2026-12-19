package main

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

	"mterm/internal/model"
	"mterm/internal/sessionimport"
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
	for _, expected := range []string{uiT635, uiT636, uiT637, uiT227, "web-1", "db-1", "deploy@127.0.0.1:1"} {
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
	if err := a.store.PutGroup(group); err != nil {
		t.Fatal(err)
	}
	host := model.Host{
		ID: "h3", Name: "very-long-production-session-name-that-must-not-push-other-columns", GroupID: group.ID,
		Addr: "127.0.0.3", Port: 22, User: "administrator", Auth: model.AuthKey,
	}
	if _, err := a.store.AddHost(host); err != nil {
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
	if got := len(a.store.Snapshot().Hosts); got != 3 {
		t.Fatalf("hosts after duplicate = %d, want 3", got)
	}
}

func TestSessionCSVImportDialogMapsAndImportsHost(t *testing.T) {
	a := uiAppFixture(t)
	a.nav.Set(0)
	a.overview.Set(0)
	a.keyVault.dir = t.TempDir()
	a.keys = nil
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
	snapshot := a.store.Snapshot()
	var imported *model.Host
	for index := range snapshot.Hosts {
		if snapshot.Hosts[index].Name == "imported-web" {
			imported = &snapshot.Hosts[index]
			break
		}
	}
	if imported == nil {
		t.Fatalf("imported host was not stored: %#v", snapshot.Hosts)
	}
	if imported.Addr != "127.0.0.50" || imported.Port != 2222 || imported.User != "deploy" || imported.Auth != model.AuthPassword {
		t.Fatalf("imported host = %+v", imported)
	}
	if !reflect.DeepEqual(imported.Tags, []string{"critical", "web"}) || imported.Environment != "production" || imported.Project != "billing" || imported.Notes != "imported note" {
		t.Fatalf("imported metadata = %+v", imported)
	}
	if len(snapshot.Groups) != 1 || snapshot.Groups[0].Name != "prod / core" || imported.GroupID != snapshot.Groups[0].ID {
		t.Fatalf("imported group = %#v, host group = %q", snapshot.Groups, imported.GroupID)
	}
	if got := a.getSecret(imported.ID); got != "  secret  " {
		t.Fatalf("imported password = %q, want surrounding whitespace preserved", got)
	}
}

func TestApplySessionCSVImportDuplicatePolicies(t *testing.T) {
	a := uiAppFixture(t)
	a.keyVault.dir = t.TempDir()
	snapshot := a.store.Snapshot()
	original := snapshot.Hosts[0]
	original.CreatedAt = time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	original.Sort = 7
	original.CertPath = "~/.ssh/id_ed25519-cert.pub"
	original.Startup = "tmux new -A -s main"
	original.AgentForwarding = true
	original.LastConnectedAt = time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := a.store.PutHost(original); err != nil {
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
	afterSkip := a.store.Snapshot().Hosts[0]
	if afterSkip.Notes != original.Notes || afterSkip.GroupID != original.GroupID {
		t.Fatalf("skip policy changed the host: %+v", afterSkip)
	}

	updated, _ := a.applySessionCSVImport([]sessionimport.ParsedRow{row}, false)
	if updated.Updated != 1 || updated.Imported != 0 || updated.Failed != 0 {
		t.Fatalf("overwrite summary = %+v", updated)
	}
	afterOverwrite := a.store.Snapshot().Hosts[0]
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
	keys := []keyInventoryItem{
		{Name: "prod", Path: "/keys/prod/id_ed25519", PublicKey: "ssh-ed25519 AAAA prod"},
		{Name: "dev", Path: "/keys/dev/id_ed25519", PublicKey: "ssh-ed25519 BBBB dev"},
	}
	path, identity, err := resolveSessionCSVKey(sessionimport.Record{AuthMethod: model.AuthKey, KeyPublicKey: "ssh-ed25519 BBBB dev"}, keys)
	if err != nil || path != keys[1].Path || identity != keys[1].ID {
		t.Fatalf("public-key resolution = %q, %q, %v", path, identity, err)
	}
	path, identity, err = resolveSessionCSVKey(sessionimport.Record{AuthMethod: model.AuthKey, KeyName: "prod"}, keys)
	if err != nil || path != keys[0].Path || identity != keys[0].ID {
		t.Fatalf("name resolution = %q, %q, %v", path, identity, err)
	}
	if _, _, err := resolveSessionCSVKey(sessionimport.Record{AuthMethod: model.AuthKey, KeyName: "id_ed25519"}, keys); err == nil {
		t.Fatal("ambiguous basename did not return an error")
	}
	if _, _, err := resolveSessionCSVKey(sessionimport.Record{AuthMethod: model.AuthKey}, keys); err == nil || !strings.Contains(err.Error(), uiT694) {
		t.Fatalf("missing key error = %v", err)
	}
}
