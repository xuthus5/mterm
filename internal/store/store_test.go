package store

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"mterm/internal/model"
)

func TestOpenCreatesPrivateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o, want 600", got)
	}
	if s.Settings().ConnectSecs != model.DefaultSettings().ConnectSecs {
		t.Fatalf("defaults not applied: %+v", s.Settings())
	}
}

func TestOpenMigratesV1AndKeepsBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mterm.json")
	original := []byte(`{"version":1,"hosts":[{"id":"h1","name":"web","addr":"10.0.0.1","user":"deploy","auth":"agent"}]}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Snapshot().Version; got != model.SchemaVersion {
		t.Fatalf("version = %d, want %d", got, model.SchemaVersion)
	}
	if _, ok := s.Host("h1"); !ok {
		t.Fatal("host lost during migration")
	}
	backup, err := os.ReadFile(schemaBackupPath(path, 1))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backup, original) {
		t.Fatal("backup is not the original v1 file")
	}
	info, err := os.Stat(schemaBackupPath(path, 1))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %o, want 600", info.Mode().Perm())
	}
}

func TestOpenRejectsFutureSchemaWithoutTouchingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	original := []byte(`{"version":999,"hosts":[]}`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(path)
	if !errors.Is(err, ErrFutureSchema) {
		t.Fatalf("error = %v, want ErrFutureSchema", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, original) {
		t.Fatal("future schema file was modified")
	}
}

func TestNormalizeSettingsWarnings(t *testing.T) {
	got, warnings := NormalizeSettings(model.Settings{SideWidth: 1, Nav: 9, FontSize: 99, Scrollback: 0, ConnectSecs: 1,
		CursorStyle: "bad", OSC52Write: "yes", OSC52Read: "maybe", ReconnectMax: 999, ReconnectBaseSecs: 0, KeepaliveFails: 0})
	def := model.DefaultSettings()
	if got.SideWidth != def.SideWidth || got.Nav != def.Nav || got.FontSize != def.FontSize || got.Scrollback != def.Scrollback || got.ConnectSecs != def.ConnectSecs {
		t.Fatalf("settings not repaired: %+v", got)
	}
	if got.CursorStyle != def.CursorStyle || got.OSC52Write != def.OSC52Write || got.OSC52Read != def.OSC52Read {
		t.Fatalf("terminal settings not repaired: %+v", got)
	}
	if got.ReconnectMax != def.ReconnectMax || got.ReconnectBaseSecs != def.ReconnectBaseSecs || got.KeepaliveFails != def.KeepaliveFails {
		t.Fatalf("reconnect settings not repaired: %+v", got)
	}
	if len(warnings) == 0 {
		t.Fatal("no warnings for invalid settings")
	}
}

func TestOpenMigratesMissingTransferSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"settings":{"themePreset":"new_york"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := s.Settings().Transfer, model.DefaultTransferSettings(); !reflect.DeepEqual(got, want) {
		t.Fatalf("migrated transfer settings = %+v, want %+v", got, want)
	}
}

func TestOpenRepairsInvalidTransferSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	settings := model.DefaultSettings()
	settings.Transfer.NoProgressSecs = 12
	settings.Transfer.MaxRetries = 99
	settings.Transfer.RetryBaseSecs = 0
	settings.Transfer.TempRetentionDays = 2
	settings.Transfer.PersistenceMode = "unsafe"
	settings.Transfer.AutoConcurrency = true
	settings.Transfer.MaxConcurrentFiles = 0
	settings.Transfer.MaxRequestsPerFile = 999
	settings.Transfer.MaxGlobalRequests = 5
	settings.Transfer.MemoryBudgetMiB = 1
	settings.Transfer.ConnectionMode = "invalid"
	settings.Transfer.SFTPPacketKiB = 256
	settings.Transfer.LocalBufferKiB = 1
	settings.Transfer.CompatibilityMode = "invalid"
	payload, err := json.Marshal(model.File{Version: model.SchemaVersion, Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	want := model.DefaultTransferSettings()
	if got := s.Settings().Transfer; !reflect.DeepEqual(got, want) {
		t.Fatalf("repaired transfer settings = %+v, want %+v", got, want)
	}
}

func TestTransferCompatibilityForceConstraintsAreNormalized(t *testing.T) {
	settings := model.DefaultSettings()
	settings.Transfer.CompatibilityMode = model.TransferCompatibilityForce
	settings.Transfer.AutoConcurrency = true
	settings.Transfer.MaxRequestsPerFile = 32
	settings.Transfer.SFTPPacketKiB = 128
	got, _ := NormalizeSettings(settings)
	if got.Transfer.CompatibilityMode != model.TransferCompatibilityForce || got.Transfer.AutoConcurrency ||
		got.Transfer.MaxRequestsPerFile != 1 || got.Transfer.SFTPPacketKiB != 32 {
		t.Fatalf("force compatibility settings = %+v", got.Transfer)
	}
}

func TestStorePersistsAllTransferSettingsAndDisabledStall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	settings := s.Settings()
	settings.Transfer = model.TransferSettings{
		ConfigVersion:      model.DefaultTransferSettings().ConfigVersion,
		NoProgressSecs:     0,
		MaxRetries:         6,
		RetryBaseSecs:      9,
		Resume:             false,
		TempRetentionDays:  -1,
		PersistenceMode:    model.TransferPersistenceStrict,
		AutoConcurrency:    false,
		MaxConcurrentFiles: 9,
		MaxRequestsPerFile: 37,
		MaxGlobalRequests:  300,
		MemoryBudgetMiB:    96,
		ConnectionMode:     model.TransferConnectionDedicated,
		SFTPPacketKiB:      64,
		LocalBufferKiB:     2048,
		CompatibilityMode:  model.TransferCompatibilityAuto,
	}
	if err := s.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Settings().Transfer
	if !reflect.DeepEqual(got, settings.Transfer) {
		t.Fatalf("persisted transfer settings = %+v, want %+v", got, settings.Transfer)
	}
	if got.NoProgressSecs != 0 {
		t.Fatalf("disabled no-progress stall was not preserved: %d", got.NoProgressSecs)
	}
}

func TestHostRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.AddHost(model.Host{Name: "web", Addr: "10.0.0.1", User: "deploy", Auth: model.AuthAgent})
	if err != nil {
		t.Fatal(err)
	}
	if h.ID == "" || h.Port != 22 {
		t.Fatalf("host = %+v", h)
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Host(h.ID)
	if !ok || got.Name != "web" || got.User != "deploy" {
		t.Fatalf("reopened host = %+v", got)
	}
}

func TestUpdateRollsBackWhenSaveFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mterm.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutHost(model.Host{ID: "h1", Name: "a", Addr: "a", User: "u"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Skip(err)
	}
	defer os.Chmod(dir, 0o700)
	err = s.PutHost(model.Host{ID: "h2", Name: "b", Addr: "b", User: "u"})
	if err == nil {
		t.Skip("running as root or directory still writable")
	}
	if _, ok := s.Host("h2"); ok {
		t.Fatal("failed save kept the new host in memory")
	}
	if _, ok := s.Host("h1"); !ok {
		t.Fatal("failed save lost the old host")
	}
}

func TestRemoveGroupKeepsHosts(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := model.Group{ID: "g1", Name: "prod"}
	if err := s.PutGroup(g); err != nil {
		t.Fatal(err)
	}
	h, err := s.AddHost(model.Host{GroupID: "g1", Name: "web", Addr: "a", User: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGroup("g1"); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Host(h.ID)
	if !ok {
		t.Fatal("host disappeared with its group")
	}
	if got.GroupID != "" {
		t.Fatalf("host group = %q, want ungrouped", got.GroupID)
	}
}

func TestCorruptFileIsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("corrupt data file was accepted")
	}
}

func TestAddressBracketsIPv6(t *testing.T) {
	h := model.Host{Addr: "2001:db8::1", Port: 2222}
	if got := h.Address(); got != "[2001:db8::1]:2222" {
		t.Fatalf("address = %q", got)
	}
}

func TestOpenNormalizesSettingsAndFixesMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"settings":{"dark":false,"sideWidth":10,"nav":99,"connectSecs":0}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Settings()
	if got.SideWidth != model.DefaultSettings().SideWidth || got.Nav != model.DefaultSettings().Nav || got.ConnectSecs != model.DefaultSettings().ConnectSecs {
		t.Fatalf("settings not normalized: %+v", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
}

func TestOpenMigratesLegacyThemeToNewYorkLight(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"settings":{"dark":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Settings()
	if got.ThemePreset != "new_york" || got.Dark {
		t.Fatalf("legacy theme = %q dark=%v, want new_york light", got.ThemePreset, got.Dark)
	}
}

func TestOpenPreservesDarkWhenThemeIsExplicit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"settings":{"themePreset":"new_york","dark":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Settings()
	if got.ThemePreset != "new_york" || !got.Dark {
		t.Fatalf("explicit theme = %q dark=%v, want new_york dark", got.ThemePreset, got.Dark)
	}
}

func TestExportImportAndNoSecrets(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := model.Group{ID: "g1", Name: "prod", Sort: 1}
	if err := s.PutGroup(g); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddHost(model.Host{ID: "h1", GroupID: "g1", Name: "web", Addr: "10.0.0.1", User: "deploy", KeyPath: "/secret/key", IdentityID: "i1"}); err != nil {
		t.Fatal(err)
	}
	b, err := s.Export()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("/secret/key")) || bytes.Contains(b, []byte("i1")) {
		t.Fatalf("export leaked identity: %s", b)
	}
	other, err := Open(filepath.Join(t.TempDir(), "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Import(b); err != nil {
		t.Fatal(err)
	}
	if _, ok := other.Host("h1"); !ok {
		t.Fatal("imported host missing")
	}
	if got := other.Snapshot().Groups[0].Name; got != "prod" {
		t.Fatalf("group = %q", got)
	}
}

func TestExportCSVOmitsSecretsAndEscapesFormulas(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutGroup(model.Group{ID: "g1", Name: "prod"}); err != nil {
		t.Fatal(err)
	}
	_, err = s.AddHost(model.Host{ID: "h1", GroupID: "g1", Name: "=web", Addr: "10.0.0.1", User: "deploy",
		Auth: model.AuthKey, KeyPath: "/secret/key", IdentityID: "i1", Tags: []string{"prod", "+ops"},
		Notes: "@SUM(1,1)", Environment: "production", Project: "billing"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.ExportCSV()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("/secret/key")) || bytes.Contains(b, []byte("i1")) {
		t.Fatalf("CSV leaked identity: %s", b)
	}
	rows, err := csv.NewReader(bytes.NewReader(b)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[1][0] != "'=web" || rows[1][1] != "prod" || rows[1][6] != "prod|+ops" || rows[1][10] != "'@SUM(1,1)" {
		t.Fatalf("CSV rows = %#v", rows)
	}
}

func TestIdentityInventoryUpsertsByPath(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.PutIdentity(model.Identity{Name: "old", Path: "/home/u/.ssh/id_ed25519", PublicKey: "ssh-ed25519 A"})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == "" || got.CreatedAt.IsZero() {
		t.Fatalf("identity = %+v", got)
	}
	updated, err := s.PutIdentity(model.Identity{Name: "new", Path: "/home/u/.ssh/id_ed25519", PublicKey: "ssh-ed25519 B"})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != got.ID {
		t.Fatalf("identity ID changed: %s -> %s", got.ID, updated.ID)
	}
	all := s.Identities()
	if len(all) != 1 || all[0].Name != "new" || all[0].PublicKey != "ssh-ed25519 B" {
		t.Fatalf("identities = %#v", all)
	}
	if err := s.RemoveIdentity(got.ID); err != nil {
		t.Fatal(err)
	}
	if len(s.Identities()) != 0 {
		t.Fatal("identity not removed")
	}
}

func TestImportFailureKeepsData(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddHost(model.Host{ID: "old", Name: "old", Addr: "a", User: "u"}); err != nil {
		t.Fatal(err)
	}
	bad := []byte(`{"format":"mterm.assets","version":2,"hosts":[{"id":"x","addr":"","user":"u"}]}`)
	if err := s.Import(bad); err == nil {
		t.Fatal("invalid import accepted")
	}
	if _, ok := s.Host("old"); !ok {
		t.Fatal("failed import changed data")
	}
	if err := s.Import([]byte(`{"format":"mterm.assets","version":99}`)); err == nil {
		t.Fatal("future import accepted")
	}
}

func TestBackupAndRestore(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddHost(model.Host{ID: "h1", Name: "web", Addr: "a", User: "u"}); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "backup.json")
	if err := s.WriteBackup(backup); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RemoveHost("h1"); err != nil {
		t.Fatal(err)
	}
	if err := s.RestoreBackup(backup); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Host("h1"); !ok {
		t.Fatal("restore did not bring host back")
	}
	info, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %o", info.Mode().Perm())
	}
}

func TestGroupMoveAndSorting(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "mterm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutGroup(model.Group{ID: "g1", Name: "one"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutGroup(model.Group{ID: "g2", Name: "two"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddHost(model.Host{ID: "h1", GroupID: "g1", Name: "a", Addr: "a", User: "u"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGroupWithMove("g1", "g2"); err != nil {
		t.Fatal(err)
	}
	h, _ := s.Host("h1")
	if h.GroupID != "g2" {
		t.Fatalf("host group = %q", h.GroupID)
	}
	if _, err := s.AddHost(model.Host{ID: "h2", GroupID: "g2", Name: "b", Addr: "b", User: "u"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SortHosts([]string{"h2", "h1"}); err != nil {
		t.Fatal(err)
	}
	hosts := s.SortedHosts()
	if hosts[0].ID != "h2" || hosts[1].ID != "h1" {
		t.Fatalf("order = %+v", hosts)
	}
	if err := s.MoveHosts([]string{"h1", "h2"}, ""); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.Host("h1"); h.GroupID != "" {
		t.Fatalf("move to ungrouped failed: %+v", h)
	}
	n, err := s.RemoveHosts([]string{"h1", "h2"})
	if err != nil || n != 2 {
		t.Fatalf("remove hosts = %d, %v", n, err)
	}
}
