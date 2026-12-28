package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	bolt "go.etcd.io/bbolt"

	"mterm/internal/application"
	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mterm.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestOpenCreatesPrivateDatabaseAndBuckets(t *testing.T) {
	s, path := openTestStore(t)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("file mode = %o, want 600", got)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("dir mode = %o, want 700", got)
	}
	if err := s.db.View(func(tx *bolt.Tx) error {
		for _, name := range buckets {
			if tx.Bucket([]byte(name)) == nil {
				t.Fatalf("missing bucket %s", name)
			}
		}
		raw := tx.Bucket([]byte(bucketMeta)).Get([]byte(metaSchemaVersion))
		if string(raw) != "5" {
			t.Fatalf("schema_version = %q, want 5", string(raw))
		}
		top := 0
		if err := tx.ForEach(func(_ []byte, _ *bolt.Bucket) error {
			top++
			return nil
		}); err != nil {
			return err
		}
		if top != len(buckets) {
			t.Fatalf("bucket count = %d, want %d", top, len(buckets))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	settings, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(settings, model.DefaultSettings()) {
		t.Fatalf("default settings mismatch: %+v", settings)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "mterm.db" {
		t.Fatalf("unexpected files in new data directory: %v", entries)
	}
}

func TestOpenRejectsInvalidFilesystemPaths(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(parent, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(parent, "mterm.db")); err == nil {
		t.Fatal("Open accepted a database path below a regular file")
	}
	if _, err := Open("  "); err == nil {
		t.Fatal("Open accepted an empty database path")
	}
}

func TestSettingsGroupsRoundTripAndNormalize(t *testing.T) {
	s, path := openTestStore(t)
	cfg := model.DefaultSettings()
	cfg.Dark = true
	cfg.SideWidth = 310
	cfg.FilePanelWidth = 480
	cfg.Nav = 2
	cfg.AppFontFamily = "Noto Serif CJK SC, serif"
	cfg.AppFontSize = 14
	cfg.FontFamily = "Fira Code"
	cfg.FontSize = 15
	cfg.LocalShell = "/usr/bin/zsh"
	cfg.Scrollback = 1 << 21
	cfg.CopyOnSelect = false
	cfg.RightClickAction = model.RightClickPaste
	cfg.OSC52Read = model.OSC52Ask
	cfg.Reconnect = true
	cfg.HistoryEnabled = true
	cfg.HistoryMaxEntries = 2500
	cfg.ReduceMotion = true
	cfg.CloseBehavior = model.CloseBehaviorTray
	cfg.ReconnectContent = model.ReconnectContentPreserve
	cfg.TerminalTheme = model.TerminalThemeSettings{
		Mode: model.TerminalThemeDual, Light: "Catppuccin Latte", Dark: "Catppuccin Mocha",
	}
	cfg.Shortcuts = map[string]string{"terminal.copy": "Ctrl+Alt+c"}
	cfg.Transfer.NoProgressSecs = 0
	cfg.Transfer.MaxRetries = 6
	cfg.Transfer.PersistenceMode = model.TransferPersistenceStrict
	cfg.Transfer.ConnectionMode = model.TransferConnectionDedicated
	cfg.Transfer.SFTPPacketKiB = 64
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucketSettings))
		for _, key := range []string{"ui", "terminal", "connection", "security", "transfer", "shortcuts"} {
			if b.Get([]byte(key)) == nil {
				t.Fatalf("missing settings group %s", key)
			}
		}
		if b.Get([]byte("settings")) != nil || b.Get([]byte("all")) != nil {
			t.Fatal("settings stored as one global document")
		}
		if !bytes.Contains(b.Get([]byte(settingsTerminal)), []byte(`"theme"`)) {
			t.Fatal("terminal theme is missing from settings/terminal")
		}
		if bytes.Contains(b.Get([]byte(settingsUI)), []byte(`"terminalTheme"`)) {
			t.Fatal("terminal theme leaked into settings/ui")
		}
		if !bytes.Contains(b.Get([]byte(settingsUI)), []byte(`"appFontFamily"`)) ||
			bytes.Contains(b.Get([]byte(settingsUI)), []byte(`"fontFamily"`)) {
			t.Fatalf("application font was not isolated in settings/ui: %s", b.Get([]byte(settingsUI)))
		}
		if !bytes.Contains(b.Get([]byte(settingsTerminal)), []byte(`"fontFamily"`)) ||
			bytes.Contains(b.Get([]byte(settingsTerminal)), []byte(`"appFontFamily"`)) {
			t.Fatalf("terminal font was not isolated in settings/terminal: %s", b.Get([]byte(settingsTerminal)))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("settings round trip:\n got=%+v\nwant=%+v", got, cfg)
	}

	invalid := model.DefaultSettings()
	invalid.SideWidth = 1
	invalid.AppFontSize = 200
	invalid.FontSize = 200
	invalid.LocalShell = "bad\x00shell"
	invalid.RightClickAction = "invalid"
	invalid.CloseBehavior = "invalid"
	invalid.ReconnectContent = "invalid"
	invalid.ThemePreset = "not-a-preset"
	invalid.TerminalTheme = model.TerminalThemeSettings{Mode: "invalid", Light: "../bad"}
	invalid.Transfer.MaxRetries = 99
	if err := reopened.SaveSettings(invalid); err != nil {
		t.Fatal(err)
	}
	fixed, err := reopened.Settings()
	if err != nil {
		t.Fatal(err)
	}
	def := model.DefaultSettings()
	if fixed.SideWidth != def.SideWidth || fixed.AppFontSize != def.AppFontSize || fixed.FontSize != def.FontSize || fixed.LocalShell != def.LocalShell ||
		fixed.RightClickAction != def.RightClickAction ||
		fixed.CloseBehavior != def.CloseBehavior || fixed.Transfer.MaxRetries != def.Transfer.MaxRetries ||
		fixed.TerminalTheme.Mode != model.TerminalThemeFollowApp || fixed.ThemePreset != "not-a-preset" ||
		fixed.ReconnectContent != model.ReconnectContentClear {
		t.Fatalf("invalid settings were not normalized: %+v", fixed)
	}
	if len(reopened.Warnings()) == 0 {
		t.Fatal("normalization warnings were not recorded")
	}
}

func TestLegacyTerminalSettingsWithoutThemeDefaultToFollowApp(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucketSettings))
		var group map[string]any
		if err := json.Unmarshal(b.Get([]byte(settingsTerminal)), &group); err != nil {
			return err
		}
		delete(group, "theme")
		raw, err := encode(group)
		if err != nil {
			return err
		}
		return b.Put([]byte(settingsTerminal), raw)
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got.TerminalTheme != (model.TerminalThemeSettings{Mode: model.TerminalThemeFollowApp}) {
		t.Fatalf("legacy terminal theme = %+v", got.TerminalTheme)
	}
	if got.ThemePreset != model.ThemePresetNewYork || got.Dark {
		t.Fatalf("legacy appearance = preset %q dark %v", got.ThemePreset, got.Dark)
	}
}

func TestLegacyUISettingsWithoutApplicationFontDefaultToNormalizedFont(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucketSettings))
		var uiGroup map[string]any
		if err := json.Unmarshal(b.Get([]byte(settingsUI)), &uiGroup); err != nil {
			return err
		}
		delete(uiGroup, "appFontFamily")
		delete(uiGroup, "appFontSize")
		raw, err := encode(uiGroup)
		if err != nil {
			return err
		}
		if err := b.Put([]byte(settingsUI), raw); err != nil {
			return err
		}
		var terminalGroup map[string]any
		if err := json.Unmarshal(b.Get([]byte(settingsTerminal)), &terminalGroup); err != nil {
			return err
		}
		terminalGroup["fontFamily"] = "Fira Code"
		terminalGroup["fontSize"] = 18
		raw, err = encode(terminalGroup)
		if err != nil {
			return err
		}
		return b.Put([]byte(settingsTerminal), raw)
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got.AppFontFamily != model.DefaultAppFontFamily || got.AppFontSize != model.DefaultAppFontSize {
		t.Fatalf("legacy application font = %q/%v", got.AppFontFamily, got.AppFontSize)
	}
	if got.FontFamily != "Fira Code" || got.FontSize != 18 {
		t.Fatalf("legacy terminal font = %q/%v", got.FontFamily, got.FontSize)
	}
}

func TestLegacyConnectionSettingsWithoutReconnectContentDefaultToClear(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucketSettings))
		var group map[string]any
		if err := json.Unmarshal(b.Get([]byte(settingsConnection)), &group); err != nil {
			return err
		}
		delete(group, "reconnectContent")
		raw, err := encode(group)
		if err != nil {
			return err
		}
		return b.Put([]byte(settingsConnection), raw)
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got.ReconnectContent != model.ReconnectContentClear {
		t.Fatalf("legacy reconnect content = %q, want %q", got.ReconnectContent, model.ReconnectContentClear)
	}
}

func TestFailedSettingsSaveKeepsPreviousGroups(t *testing.T) {
	s, path := openTestStore(t)
	want := model.DefaultSettings()
	want.SideWidth = 321
	want.FontSize = 17
	if err := s.SaveSettings(want); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	changed := model.DefaultSettings()
	changed.SideWidth = 210
	if err := s.SaveSettings(changed); !errors.Is(err, ErrClosed) {
		t.Fatalf("SaveSettings after close = %v, want ErrClosed", err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got.SideWidth != want.SideWidth || got.FontSize != want.FontSize {
		t.Fatalf("failed settings save changed stored groups: %+v", got)
	}
}

func TestHostsGroupsCredentialsAndOrdering(t *testing.T) {
	s, path := openTestStore(t)
	g1 := model.Group{ID: "g1", Name: "prod", Sort: 2}
	g2 := model.Group{ID: "g2", Name: "dev", Sort: 1}
	for _, g := range []model.Group{g1, g2} {
		if err := s.PutGroup(g); err != nil {
			t.Fatal(err)
		}
	}
	h1, err := s.AddHost(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy", GroupID: "g1", Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.AddHost(model.Host{ID: "h2", Name: "db", Addr: "10.0.0.2", User: "deploy", GroupID: "g1", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddHost(model.Host{ID: "h1", Name: "dup"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate AddHost error = %v, want conflict", err)
	}
	if _, err := s.AddHost(model.Host{ID: "orphan", Name: "orphan", Addr: "10.0.0.9", User: "deploy", GroupID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AddHost with missing group error = %v, want ErrNotFound", err)
	}
	if _, err := s.Host("orphan"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed AddHost committed a host: %v", err)
	}
	broken := h1
	broken.GroupID = "missing"
	if err := s.PutHost(broken); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PutHost with missing group error = %v, want ErrNotFound", err)
	}
	if got, _ := s.Host("h1"); got.GroupID != "g1" {
		t.Fatalf("failed PutHost changed group: %+v", got)
	}
	if err := s.SetCredential("h1#password", "secret"); err != nil {
		t.Fatal(err)
	}
	sorted, err := s.SortedHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(sorted) != 2 || sorted[0].ID != "h2" || sorted[1].ID != "h1" {
		t.Fatalf("sorted hosts = %+v", sorted)
	}
	if err := s.SortHosts([]string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	sorted, _ = s.SortedHosts()
	if sorted[0].ID != "h1" || sorted[1].ID != "h2" {
		t.Fatalf("SortHosts order = %+v", sorted)
	}
	if err := s.MoveHosts([]string{"h1"}, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MoveHosts missing group error = %v", err)
	}
	if err := s.MoveHosts([]string{"h1"}, "g2"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Host("h1")
	if err != nil || got.GroupID != "g2" {
		t.Fatalf("moved host = %+v, %v", got, err)
	}
	if !got.CreatedAt.Equal(h1.CreatedAt) || got.UpdatedAt.Before(got.CreatedAt) {
		t.Fatalf("host timestamps not preserved: %+v", got)
	}
	if err := s.RemoveGroupWithMove("g2", "g1"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Host("h1")
	if got.GroupID != "g1" {
		t.Fatalf("RemoveGroupWithMove host group = %q", got.GroupID)
	}
	if err := s.RemoveHost("h1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Host("h1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed host error = %v", err)
	}
	if value, err := s.Credential("h1#password"); !errors.Is(err, ErrNotFound) || value != "" {
		t.Fatalf("host credential survived removal: %q, %v", value, err)
	}
	// A failed transaction must not leave partial host changes.
	if err := s.MoveHosts([]string{"h2"}, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("transaction failure = %v", err)
	}
	if got, _ := s.Host("h2"); got.GroupID != "g1" {
		t.Fatalf("failed move changed host: %+v", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if hosts, _ := reopened.Hosts(); len(hosts) != 1 || hosts[0].ID != "h2" {
		t.Fatalf("reopened hosts = %+v", hosts)
	}
}

func TestDefaultGroupPersistenceAndCascadeDeletion(t *testing.T) {
	s, path := openTestStore(t)
	seeded, err := s.Groups()
	if err != nil {
		t.Fatal(err)
	}
	if len(seeded) != 1 || seeded[0].ID != model.DefaultGroupID || seeded[0].Name != model.DefaultGroupName || !seeded[0].IsDefault {
		t.Fatalf("seeded default group = %+v", seeded)
	}
	if err := s.RemoveGroupWithMove(model.DefaultGroupID, ""); !errors.Is(err, ErrDefaultGroup) {
		t.Fatalf("RemoveGroupWithMove(built-in default) error = %v, want ErrDefaultGroup", err)
	}
	if err := s.RemoveGroupWithDelete(model.DefaultGroupID); !errors.Is(err, ErrDefaultGroup) {
		t.Fatalf("RemoveGroupWithDelete(built-in default) error = %v, want ErrDefaultGroup", err)
	}
	g1 := model.Group{ID: "g1", Name: "default"}
	g2 := model.Group{ID: "g2", Name: "obsolete"}
	g3 := model.Group{ID: "g3", Name: "moved"}
	for _, group := range []model.Group{g1, g2, g3} {
		if err := s.PutGroup(group); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetDefaultGroup("g1"); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGroupWithMove("g1", "g2"); !errors.Is(err, ErrDefaultGroup) {
		t.Fatalf("RemoveGroupWithMove(default) error = %v, want ErrDefaultGroup", err)
	}
	if err := s.RemoveGroupWithDelete("g1"); !errors.Is(err, ErrDefaultGroup) {
		t.Fatalf("RemoveGroupWithDelete(default) error = %v, want ErrDefaultGroup", err)
	}
	if _, err := s.AddHost(model.Host{ID: "doomed", Name: "doomed", Addr: "10.0.0.20", User: "deploy", GroupID: "g2"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCredential("doomed#password", "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutTunnel(model.TunnelProfile{ID: "tunnel-1", Name: "web", HostID: "doomed", Protocol: "local"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGroupWithDelete("g2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Host("doomed"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("host after group delete error = %v, want ErrNotFound", err)
	}
	if _, err := s.Credential("doomed#password"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("credential after group delete error = %v, want ErrNotFound", err)
	}
	tunnels, err := s.Tunnels()
	if err != nil || len(tunnels) != 0 {
		t.Fatalf("tunnels after group delete = %+v, %v", tunnels, err)
	}

	if _, err := s.AddHost(model.Host{ID: "moved", Name: "moved", Addr: "10.0.0.21", User: "deploy", GroupID: "g3"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGroupWithMove("g3", "g1"); err != nil {
		t.Fatal(err)
	}
	moved, err := s.Host("moved")
	if err != nil || moved.GroupID != "g1" {
		t.Fatalf("host after group migration = %+v, %v", moved, err)
	}

	g4 := model.Group{ID: "g4", Name: "replacement", IsDefault: true}
	if err := s.PutGroup(g4); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	groups, err := reopened.Groups()
	if err != nil {
		t.Fatal(err)
	}
	builtInCount := 0
	for _, group := range groups {
		if group.ID == model.DefaultGroupID {
			builtInCount++
			if group.Name != model.DefaultGroupName {
				t.Fatalf("reopened built-in default = %+v", group)
			}
		}
	}
	if builtInCount != 1 {
		t.Fatalf("reopened built-in default count = %d, want 1", builtInCount)
	}
	defaultCount := 0
	for _, group := range groups {
		if group.IsDefault {
			defaultCount++
			if group.ID != "g4" {
				t.Fatalf("reopened default group = %q, want g4", group.ID)
			}
		}
	}
	if defaultCount != 1 {
		t.Fatalf("reopened default count = %d, want 1", defaultCount)
	}
}

func TestOpenSeedsDefaultGroupWithoutOverridingExistingDefault(t *testing.T) {
	s, path := openTestStore(t)
	custom := model.Group{ID: "g-custom", Name: "custom", Sort: 1}
	if err := s.PutGroup(custom); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultGroup(custom.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket([]byte(bucketGroups)).Delete([]byte(model.DefaultGroupID)); err != nil {
			return err
		}
		return tx.Bucket([]byte(bucketMeta)).Delete([]byte(metaDefaultSeeded))
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	groups, err := reopened.Groups()
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]model.Group, len(groups))
	for _, group := range groups {
		byID[group.ID] = group
	}
	builtIn, ok := byID[model.DefaultGroupID]
	if !ok || builtIn.Name != model.DefaultGroupName || builtIn.IsDefault {
		t.Fatalf("migrated built-in default = %+v, ok %v", builtIn, ok)
	}
	if selected := byID[custom.ID]; !selected.IsDefault {
		t.Fatalf("existing custom default was overridden: %+v", selected)
	}
}

func TestDeletedDefaultGroupIsNotResurrectedAfterReopen(t *testing.T) {
	s, path := openTestStore(t)
	custom := model.Group{ID: "g-custom", Name: "custom", Sort: 1}
	if err := s.PutGroup(custom); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDefaultGroup(custom.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGroupWithMove(model.DefaultGroupID, custom.ID); err != nil {
		t.Fatalf("deleting non-default seeded group = %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	groups, err := reopened.Groups()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range groups {
		if group.ID == model.DefaultGroupID {
			t.Fatalf("deleted seeded group was resurrected: %+v", groups)
		}
		if group.ID == custom.ID && !group.IsDefault {
			t.Fatalf("custom default changed after reopen: %+v", group)
		}
	}
}

func TestIdentityPathIndexAndUpserts(t *testing.T) {
	s, _ := openTestStore(t)
	firstPath := "/tmp/keys/id_one"
	secondPath := "/tmp/keys/id_two"
	first, err := s.PutIdentity(model.Identity{Name: "one", Path: firstPath, PublicKey: "ssh-ed25519 AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	byPath, err := s.FindIdentityByPath(firstPath)
	if err != nil || byPath.ID != first.ID {
		t.Fatalf("FindIdentityByPath = %+v, %v", byPath, err)
	}
	// Same path updates the existing record instead of duplicating it.
	updated, err := s.PutIdentity(model.Identity{Name: "renamed", Path: firstPath, PublicKey: "ssh-ed25519 BBBB"})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != first.ID || !updated.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("path upsert changed identity: %+v vs %+v", updated, first)
	}
	// Moving the same ID to a new path removes the old path index.
	moved, err := s.PutIdentity(model.Identity{ID: first.ID, Name: "moved", Path: secondPath, PublicKey: "ssh-ed25519 CCCC"})
	if err != nil {
		t.Fatal(err)
	}
	if moved.ID != first.ID {
		t.Fatalf("moved identity ID = %q, want %q", moved.ID, first.ID)
	}
	if _, err := s.FindIdentityByPath(firstPath); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old path index survived: %v", err)
	}
	if _, err := s.FindIdentityByPath(secondPath); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveIdentity(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FindIdentityByPath(secondPath); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed identity path index survived: %v", err)
	}
}

func TestSessionsAndMacrosPreserveOrder(t *testing.T) {
	s, path := openTestStore(t)
	records := []model.SessionRecord{
		{ID: "s1", HostID: "h1", Title: "one"},
		{ID: "s2", HostID: "h2", Title: "two"},
		{ID: "s3", HostID: "h3", Title: "three"},
	}
	if err := s.SaveSessions(records, 9); err != nil {
		t.Fatal(err)
	}
	if active, err := s.ActiveTab(); err != nil || active != 2 {
		t.Fatalf("active tab = %d, %v; want 2", active, err)
	}
	macros := []model.Macro{
		{ID: "m2", GroupID: model.DefaultGroupID, Name: "two", Command: "pwd"},
		{ID: "m1", GroupID: model.DefaultGroupID, Name: "one", Command: "ls"},
	}
	if err := s.SaveMacros(macros); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	gotRecords, err := reopened.Sessions()
	if err != nil || !reflect.DeepEqual(gotRecords, records) {
		t.Fatalf("sessions = %+v, %v", gotRecords, err)
	}
	gotMacros, err := reopened.Macros()
	if err != nil || !reflect.DeepEqual(gotMacros, macros) {
		t.Fatalf("macros = %+v, %v", gotMacros, err)
	}
	if err := reopened.SaveSessions(nil, 5); err != nil {
		t.Fatal(err)
	}
	if active, _ := reopened.ActiveTab(); active != 0 {
		t.Fatalf("empty session active tab = %d, want 0", active)
	}
}

func TestFailedSessionAndMacroSavesKeepPreviousData(t *testing.T) {
	s, path := openTestStore(t)
	records := []model.SessionRecord{{ID: "s1", HostID: "h1", Title: "one"}}
	macros := []model.Macro{{ID: "m1", GroupID: model.DefaultGroupID, Name: "one", Command: "pwd"}}
	if err := s.SaveSessions(records, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMacros(macros); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSessions([]model.SessionRecord{{ID: "s2", HostID: "h2"}}, 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("SaveSessions after close = %v", err)
	}
	if err := s.SaveMacros([]model.Macro{{ID: "m2", GroupID: model.DefaultGroupID, Name: "two", Command: "ls"}}); !errors.Is(err, ErrClosed) {
		t.Fatalf("SaveMacros after close = %v", err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Sessions(); err != nil || !reflect.DeepEqual(got, records) {
		t.Fatalf("sessions after failed replace = %+v, %v", got, err)
	}
	if got, err := reopened.Macros(); err != nil || !reflect.DeepEqual(got, macros) {
		t.Fatalf("macros after failed replace = %+v, %v", got, err)
	}
}

func TestHistoryLimitOrderingAndSearch(t *testing.T) {
	s, path := openTestStore(t)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// Same-millisecond entries must still order by monotonic sequence.
	for i := 0; i < 3; i++ {
		if _, err := s.AppendHistory(model.HistoryEntry{HostID: "h1", Command: fmt.Sprintf("cmd-%d", i), At: base}, MaxHistoryEntries); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.SearchHistory("", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Command != "cmd-2" || got[2].Command != "cmd-0" {
		t.Fatalf("same-millisecond order = %+v", got)
	}
	if _, err := s.AppendHistory(model.HistoryEntry{HostID: "h2", Command: "ls -la", At: base.Add(time.Second)}, MaxHistoryEntries); err != nil {
		t.Fatal(err)
	}
	got, err = s.SearchHistory("h2", "ls", 10)
	if err != nil || len(got) != 1 || got[0].Command != "ls -la" {
		t.Fatalf("filtered history = %+v, %v", got, err)
	}
	if err := s.TrimHistory(2); err != nil {
		t.Fatal(err)
	}
	all, err := s.History()
	if err != nil || len(all) != 2 || all[0].Command != "cmd-2" || all[1].Command != "ls -la" {
		t.Fatalf("trimmed history = %+v, %v", all, err)
	}

	for i := 0; i < MaxHistoryEntries+5; i++ {
		if _, err := s.AppendHistory(model.HistoryEntry{HostID: "bulk", Command: fmt.Sprintf("bulk-%d", i), At: base.Add(time.Duration(i+2) * time.Second)}, MaxHistoryEntries); err != nil {
			t.Fatal(err)
		}
	}
	all, err = s.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != MaxHistoryEntries {
		t.Fatalf("history count = %d, want %d", len(all), MaxHistoryEntries)
	}
	if all[0].Command != "bulk-5" || all[len(all)-1].Command != fmt.Sprintf("bulk-%d", MaxHistoryEntries+4) {
		t.Fatalf("history trim endpoints = first:%q last:%q", all[0].Command, all[len(all)-1].Command)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if all, err := reopened.History(); err != nil || len(all) != MaxHistoryEntries {
		t.Fatalf("reopened history count = %d, %v", len(all), err)
	}
}

func TestHistoryConcurrentSameMillisecondAppend(t *testing.T) {
	s, _ := openTestStore(t)
	base := time.Date(2026, 2, 3, 4, 5, 6, 123_000_000, time.UTC)
	const writers, perWriter = 8, 25
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		writer := writer
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				if _, err := s.AppendHistory(model.HistoryEntry{
					HostID: "h1", Command: fmt.Sprintf("cmd-%d-%d", writer, i), At: base,
				}, MaxHistoryEntries); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	entries, err := s.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != writers*perWriter {
		t.Fatalf("history count = %d, want %d", len(entries), writers*perWriter)
	}
	seenIDs := map[string]bool{}
	seenCommands := map[string]bool{}
	for _, entry := range entries {
		if seenIDs[entry.ID] {
			t.Fatalf("duplicate history ID %q", entry.ID)
		}
		seenIDs[entry.ID] = true
		seenCommands[entry.Command] = true
	}
	if len(seenCommands) != writers*perWriter {
		t.Fatalf("history lost commands: %d unique", len(seenCommands))
	}
	// Sequence keys must be strictly monotonic even when timestamps match.
	for i := 1; i < len(entries); i++ {
		if entries[i-1].At.After(entries[i].At) {
			t.Fatalf("history is not chronological at %d", i)
		}
	}
}

func TestHistoryDeduplicatesByHostAndMovesToNewest(t *testing.T) {
	s, _ := openTestStore(t)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	appendEntry := func(hostID, command string, at time.Time) {
		t.Helper()
		if _, err := s.AppendHistory(model.HistoryEntry{HostID: hostID, Command: command, At: at}, 1000); err != nil {
			t.Fatal(err)
		}
	}
	appendEntry("h1", "tail -n 20 app.log", base)
	appendEntry("h1", "pwd", base.Add(time.Millisecond))
	appendEntry("h2", "tail -n 20 app.log", base.Add(2*time.Millisecond))
	appendEntry("h1", "tail -n 20 app.log", base.Add(3*time.Millisecond))

	got, err := s.SearchHistory("h1", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Command != "tail -n 20 app.log" || got[1].Command != "pwd" {
		t.Fatalf("h1 history = %+v", got)
	}
	if got[0].At != base.Add(3*time.Millisecond) {
		t.Fatalf("deduplicated command time = %s, want newest", got[0].At)
	}
	other, err := s.SearchHistory("h2", "", 10)
	if err != nil || len(other) != 1 || other[0].Command != "tail -n 20 app.log" {
		t.Fatalf("h2 history = %+v, %v", other, err)
	}
	all, err := s.History()
	if err != nil || len(all) != 3 {
		t.Fatalf("stored history count = %d, %v; want 3", len(all), err)
	}
}

func TestHistoryCustomLimitAndLegacyDuplicateSearch(t *testing.T) {
	s, _ := openTestStore(t)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 0; i < 8; i++ {
		entry := model.HistoryEntry{
			HostID: "h1", Command: fmt.Sprintf("cmd-%d", i), At: base.Add(time.Duration(i) * time.Millisecond),
		}
		if _, err := s.AppendHistory(entry, 3); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.History()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Command != "cmd-5" || all[2].Command != "cmd-7" {
		t.Fatalf("limited history = %+v", all)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucketHistory))
		duplicate := model.HistoryEntry{
			ID: "legacy-duplicate", HostID: "h1", Command: "cmd-7",
			Source: "terminal", At: base.Add(20 * time.Millisecond),
		}
		return putJSONBytes(b, historyKey(21, 999), duplicate)
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.SearchHistory("h1", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Command != "cmd-7" || got[1].Command != "cmd-6" || got[2].Command != "cmd-5" {
		t.Fatalf("deduplicated search = %+v", got)
	}
}

func TestCredentialsPersistDeleteAndEmptyValue(t *testing.T) {
	s, path := openTestStore(t)
	if err := s.SetCredential("h1#password", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCredential("h1#passphrase", "phrase"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCredential("h2#password", "other"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Credential("h1#password"); err != nil || got != "secret" {
		t.Fatalf("credential = %q, %v", got, err)
	}
	if err := s.SetCredential("h1#password", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Credential("h1#password"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty value did not delete credential: %v", err)
	}
	if err := s.DeleteHostCredentials("h1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Credential("h1#passphrase"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("host credential deletion failed: %v", err)
	}
	if got, err := s.Credential("h2#password"); err != nil || got != "other" {
		t.Fatalf("unrelated credential removed: %q, %v", got, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Credential("h2#password"); err != nil || got != "other" {
		t.Fatalf("reopened credential = %q, %v", got, err)
	}
}

func TestWindowStatesPersistAllFields(t *testing.T) {
	s, path := openTestStore(t)
	states := map[string]mygo.WindowState{
		"mterm.main": {
			X: 10, Y: 20, Width: 1380, Height: 860, Maximized: true, FullScreen: false,
			PixelX: 15, PixelY: 30, PixelWidth: 2070, PixelHeight: 1290,
		},
		"mterm.settings": {X: 100, Y: 120, Width: 980, Height: 720, FullScreen: true},
	}
	if err := s.SaveWindowStates(states); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "window-state.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("window-state.json was created: %v", err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var loaded map[string]mygo.WindowState
	loaded, err = reopened.LoadWindowStates()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, states) {
		t.Fatalf("window states = %+v, want %+v", loaded, states)
	}
	modelRepo := ModelWindowStateRepository{Store: reopened}
	modelStates, err := modelRepo.WindowStates()
	if err != nil || modelStates["mterm.main"].PixelHeight != 1290 {
		t.Fatalf("model window states = %+v, %v", modelStates, err)
	}
}

func TestApplyImportUpsertsAndPreservesUnrelatedRecords(t *testing.T) {
	s, _ := openTestStore(t)
	if _, err := s.AddHost(model.Host{ID: "old", Name: "old", Addr: "10.0.0.1", User: "deploy"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCredential("old#password", "keep"); err != nil {
		t.Fatal(err)
	}
	batch := application.ImportBatch{
		Groups: []model.Group{{ID: "g1", Name: "imported"}},
		Hosts: []model.Host{
			{ID: "h1", Name: "web", Addr: "10.0.0.2", User: "deploy", GroupID: "g1"},
			{ID: "h2", Name: "db", Addr: "10.0.0.3", User: "deploy", GroupID: "g1"},
		},
		Credentials: map[string]string{"h1#password": "secret"},
		Identities:  []model.Identity{{ID: "k1", Name: "key", Path: "/tmp/key"}},
	}
	if err := s.ApplyImport(batch); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Host("old"); err != nil {
		t.Fatalf("import removed unrelated host: %v", err)
	}
	if got, err := s.Credential("old#password"); err != nil || got != "keep" {
		t.Fatalf("import removed unrelated credential: %q, %v", got, err)
	}
	if got, err := s.Credential("h1#password"); err != nil || got != "secret" {
		t.Fatalf("imported credential = %q, %v", got, err)
	}
	if _, err := s.FindIdentityByPath("/tmp/key"); err != nil {
		t.Fatalf("imported identity missing: %v", err)
	}
	existingIdentity, err := s.PutIdentity(model.Identity{ID: "k-existing", Name: "existing", Path: "/tmp/same-key"})
	if err != nil {
		t.Fatal(err)
	}
	pathBatch := application.ImportBatch{Identities: []model.Identity{{ID: "k-new", Name: "ignored", Path: "/tmp/same-key", PublicKey: "ssh-ed25519 AAAA"}}}
	if err := s.ApplyImport(pathBatch); err != nil {
		t.Fatal(err)
	}
	byPath, err := s.FindIdentityByPath("/tmp/same-key")
	if err != nil || byPath.ID != existingIdentity.ID || byPath.PublicKey != "ssh-ed25519 AAAA" {
		t.Fatalf("import did not upsert identity by path: %+v, %v", byPath, err)
	}
	// Invalid batch must be atomic and leave the database unchanged.
	bad := application.ImportBatch{Hosts: []model.Host{{ID: "h3", Name: "bad", Addr: "10.0.0.4", User: "deploy", GroupID: "missing"}}}
	if err := s.ApplyImport(bad); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid import error = %v", err)
	}
	if _, err := s.Host("h3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("invalid import wrote a host: %v", err)
	}
}

func TestFutureSchemaRejectedWithoutModification(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		meta, err := tx.CreateBucketIfNotExists([]byte(bucketMeta))
		if err != nil {
			return err
		}
		return meta.Put([]byte(metaSchemaVersion), []byte("999"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(path)
	if !errors.Is(err, ErrFutureSchema) {
		t.Fatalf("Open error = %v, want ErrFutureSchema", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("future schema database was modified")
	}
}

func TestInvalidSchemaVersionRejectedWithoutModification(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		meta, err := tx.CreateBucketIfNotExists([]byte(bucketMeta))
		if err != nil {
			return err
		}
		return meta.Put([]byte(metaSchemaVersion), []byte("abc"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Open invalid schema error = %v, want ErrCorrupt", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("invalid schema database was modified")
	}
}

func TestMissingBucketReturnsCorruptError(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(bucketHosts)) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Hosts(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Hosts with missing bucket = %v, want ErrCorrupt", err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(bucketSettings)) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Settings(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Settings with missing bucket = %v, want ErrCorrupt", err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(bucketMeta)) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActiveTab(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("ActiveTab with missing meta bucket = %v, want ErrCorrupt", err)
	}
	if _, err := s.AppendHistory(model.HistoryEntry{HostID: "h1", Command: "pwd"}, MaxHistoryEntries); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("AppendHistory with missing meta bucket = %v, want ErrCorrupt", err)
	}
}

func TestSchemaVersionZeroMigrates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		meta, err := tx.CreateBucketIfNotExists([]byte(bucketMeta))
		if err != nil {
			return err
		}
		return meta.Put([]byte(metaSchemaVersion), []byte("0"))
	}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.db.View(func(tx *bolt.Tx) error {
		if got := string(tx.Bucket([]byte(bucketMeta)).Get([]byte(metaSchemaVersion))); got != "5" {
			t.Fatalf("migrated schema = %q, want 5", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaVersionOneMigratesToFive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		meta, err := tx.CreateBucketIfNotExists([]byte(bucketMeta))
		if err != nil {
			return err
		}
		if err := meta.Put([]byte(metaSchemaVersion), []byte("1")); err != nil {
			return err
		}
		_, err = tx.CreateBucketIfNotExists([]byte(bucketHosts))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.db.View(func(tx *bolt.Tx) error {
		if got := string(tx.Bucket([]byte(bucketMeta)).Get([]byte(metaSchemaVersion))); got != "5" {
			t.Fatalf("migrated schema = %q, want 5", got)
		}
		if tx.Bucket([]byte(bucketTunnels)) == nil {
			t.Fatal("migration did not create tunnels bucket")
		}
		if tx.Bucket([]byte(bucketAudit)) == nil {
			t.Fatal("migration did not create audit bucket")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTunnelProfilesCRUDOrderAndHostCleanup(t *testing.T) {
	s, _ := openTestStore(t)
	host, err := s.AddHost(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.PutTunnel(model.TunnelProfile{
		Name: "web", HostID: host.ID, Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 8080,
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	if err != nil || first.ID == "" || first.Sort == 0 {
		t.Fatalf("first tunnel = %+v, %v", first, err)
	}
	second, err := s.PutTunnel(model.TunnelProfile{
		Name: "proxy", HostID: host.ID, Protocol: "socks5", ListenHost: "127.0.0.1", ListenPort: 1080,
	})
	if err != nil || second.ID == first.ID {
		t.Fatalf("second tunnel = %+v, %v", second, err)
	}
	items, err := s.Tunnels()
	if err != nil || len(items) != 2 {
		t.Fatalf("tunnels = %+v, %v", items, err)
	}
	first.Name = "web-updated"
	updated, err := s.PutTunnel(first)
	if err != nil || updated.CreatedAt.IsZero() || updated.UpdatedAt.Before(updated.CreatedAt) {
		t.Fatalf("updated tunnel = %+v, %v", updated, err)
	}
	if err := s.RemoveTunnel(second.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveTunnel(second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second RemoveTunnel = %v, want ErrNotFound", err)
	}
	if err := s.RemoveHost(host.ID); err != nil {
		t.Fatal(err)
	}
	items, err = s.Tunnels()
	if err != nil || len(items) != 0 {
		t.Fatalf("tunnels after host removal = %+v, %v", items, err)
	}
}

func TestCorruptDatabaseAndValueErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	if err := os.WriteFile(path, []byte("not a bbolt database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt Open error = %v, want ErrCorrupt", err)
	}

	s, _ := openTestStore(t)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(bucketHosts)).Put([]byte("bad"), []byte("{not-json"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Hosts(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt host decode error = %v, want ErrCorrupt", err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(bucketMeta)).Put([]byte(metaActiveTab), []byte("bad"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActiveTab(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt active tab error = %v, want ErrCorrupt", err)
	}
}

func TestClosedStoreAndConcurrentAccess(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
	if _, err := s.Hosts(); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed Hosts error = %v, want ErrClosed", err)
	}

	s, _ = openTestStore(t)
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for reader := 0; reader < 8; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if _, err := s.Hosts(); err != nil {
					errs <- err
					return
				}
				if _, err := s.Settings(); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	for writer := 0; writer < 4; writer++ {
		writer := writer
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				id := fmt.Sprintf("h-%d-%d", writer, i)
				if _, err := s.AddHost(model.Host{ID: id, Name: id, Addr: "10.0.0.1", User: "deploy"}); err != nil {
					errs <- err
					return
				}
				if _, err := s.AppendHistory(model.HistoryEntry{HostID: id, Command: "pwd"}, MaxHistoryEntries); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestOpenIgnoresLegacyJSONFiles(t *testing.T) {
	dir := t.TempDir()
	legacy := map[string]string{
		"mterm.json":        `{"version":2,"hosts":[{"id":"old","name":"legacy"}]}`,
		"history.json":      `[{"command":"legacy"}]`,
		"window-state.json": `{"mterm.main":{"x":1,"y":2}}`,
	}
	for name, content := range legacy {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(filepath.Join(dir, "mterm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if hosts, err := s.Hosts(); err != nil || len(hosts) != 0 {
		t.Fatalf("legacy JSON was imported: %+v, %v", hosts, err)
	}
	if entries, err := s.History(); err != nil || len(entries) != 0 {
		t.Fatalf("legacy history was imported: %+v, %v", entries, err)
	}
	for name, content := range legacy {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != content {
			t.Fatalf("legacy file %s was modified: %q, %v", name, data, err)
		}
	}
}

func TestClosedDatabaseReturnsTypedErrors(t *testing.T) {
	s, _ := openTestStore(t)
	_ = s.Close()
	if _, err := s.Host("missing"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Host after close = %v", err)
	}
	if err := s.PutHost(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("PutHost after close = %v", err)
	}
	_ = domain.ErrClosed
}
