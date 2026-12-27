package application_test

import (
	"context"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	. "mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain"
	"mterm/internal/domain/model"
	"mterm/internal/domain/sessionimport"
	"mterm/internal/domain/sshconfig"
)

type serviceFixture struct {
	store       *fakes.Store
	keyring     *fakes.Keyring
	keyFiles    *fakes.KeyFiles
	hostKeys    *fakes.HostKeyStore
	ssh         *fakes.SSH
	terminals   *fakes.TerminalPort
	services    *Services
	promptValue string
	promptCalls int
}

func newServiceFixture(t *testing.T) *serviceFixture {
	t.Helper()
	f := &serviceFixture{
		store: fakes.NewStore(), keyring: fakes.NewKeyring(), keyFiles: fakes.NewKeyFiles(),
		hostKeys: &fakes.HostKeyStore{Status: model.HostKeyMatch}, ssh: &fakes.SSH{}, terminals: &fakes.TerminalPort{},
		promptValue: "prompt-secret",
	}
	prompter := fakes.SecretPrompterFunc(func(_ context.Context, _ string, kind, _ string) (string, error) {
		f.promptCalls++
		if kind == "password" {
			return f.promptValue, nil
		}
		return "prompt-passphrase", nil
	})
	confirmer := fakes.HostKeyConfirmerFunc(func(context.Context, HostKeyPrompt) (bool, error) { return true, nil })
	f.services = NewServices(ServicesDeps{
		Hosts: f.store, Groups: f.store, Identities: f.store, Settings: f.store, Tunnels: f.store,
		Sessions: f.store, History: f.store, Macros: f.store, Credentials: f.store,
		WindowState: f.store, Imports: f.store,
		Keyring: f.keyring, KeyFiles: f.keyFiles, SSH: f.ssh, Terminal: f.terminals,
		Shell: fakes.Shell{}, HostKeyStore: f.hostKeys, HostKeyConfirmer: confirmer,
		SecretPrompter: prompter, SSHConfig: testSSHConfigPort{}, SessionCSV: testSessionCSVPort{},
	})
	return f
}

func TestHostGroupAndIdentityServices(t *testing.T) {
	f := newServiceFixture(t)
	group, err := f.services.Groups.Save(model.Group{Name: "prod"})
	if err != nil || group.ID == "" {
		t.Fatalf("Save group = %+v, %v", group, err)
	}
	if _, err := f.services.Groups.Save(model.Group{Name: " PROD "}); err == nil {
		t.Fatal("duplicate group name accepted")
	}
	resolved, err := f.services.Groups.ResolveOrCreate("stage")
	if err != nil || resolved.Name != "stage" {
		t.Fatalf("ResolveOrCreate = %+v, %v", resolved, err)
	}

	if _, err := f.services.Hosts.Save(model.Host{Addr: "", User: "deploy"}); err == nil {
		t.Fatal("empty address accepted")
	}
	if _, err := f.services.Hosts.Save(model.Host{Addr: "ssh://deploy@10.0.0.1", User: "deploy", Port: 22, Auth: model.AuthAgent, ProxyJump: "bad jump"}); err == nil {
		t.Fatal("invalid ProxyJump accepted")
	}
	saved, err := f.services.Hosts.Save(model.Host{Name: "web", GroupID: group.ID, Addr: "ssh://deploy@10.0.0.1", User: "deploy", Port: 2222, Auth: model.AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Addr != "10.0.0.1" || saved.Port != 2222 || saved.ID == "" {
		t.Fatalf("saved host = %+v", saved)
	}
	if err := f.services.Credentials.Set(saved.ID+"#password", "secret"); err != nil {
		t.Fatal(err)
	}
	duplicate, err := f.services.Hosts.Duplicate(saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate.ID == saved.ID || duplicate.Name == saved.Name {
		t.Fatalf("duplicate = %+v", duplicate)
	}
	if got, err := f.services.Credentials.Get(duplicate.ID + "#password"); err != nil || got != "secret" {
		t.Fatalf("duplicate credential = %q, %v", got, err)
	}
	host2, err := f.services.Hosts.Save(model.Host{Name: "db", GroupID: resolved.ID, Addr: "10.0.0.2", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.services.Hosts.Move([]string{host2.ID}, group.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Hosts.Sort([]string{host2.ID, saved.ID}); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Hosts.Reorder(host2.ID, saved.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Groups.RemoveWithMove(group.ID, resolved.ID); err != nil {
		t.Fatal(err)
	}
	hosts, _ := f.services.Hosts.List()
	for _, h := range hosts {
		if h.GroupID == group.ID {
			t.Fatalf("deleted group still referenced: %+v", h)
		}
	}
	if err := f.services.Hosts.Delete(host2.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Hosts.Delete("does-not-exist"); err == nil {
		t.Fatal("deleting missing host did not error")
	}

	dir := t.TempDir()
	identity, err := f.services.Identities.Generate(dir, "id_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(identity.Path); err != nil {
		t.Fatalf("generated private key missing: %v", err)
	}
	if _, err := os.Stat(identity.Path + ".pub"); err != nil {
		t.Fatalf("generated public key missing: %v", err)
	}
	pathUpdate, err := f.services.Identities.Upsert(model.Identity{Name: "renamed", Path: identity.Path, PublicKey: "ssh-ed25519 UPDATED"})
	if err != nil {
		t.Fatal(err)
	}
	if pathUpdate.ID != identity.ID {
		t.Fatalf("path upsert ID = %q, want %q", pathUpdate.ID, identity.ID)
	}
	if info, err := f.services.Identities.CheckKey(identity.Path); err != nil || !info.Exists || info.PublicKey == "" {
		t.Fatalf("CheckKey = %+v, %v", info, err)
	}
	if keys, err := f.services.Identities.ScanDir(dir); err != nil || len(keys) != 1 {
		t.Fatalf("ScanDir = %+v, %v", keys, err)
	}
	if err := f.services.Identities.DeleteFile(dir, identity.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(identity.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted private key still exists: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Identities.DeleteFile(dir, outside); err == nil {
		t.Fatal("DeleteFile removed a file outside the key directory")
	}
}

func TestGroupDefaultProtectionAndDeletionModes(t *testing.T) {
	f := newServiceFixture(t)
	initial, ok, err := f.services.Groups.Default()
	if err != nil || !ok || initial.ID != model.DefaultGroupID || initial.Name != model.DefaultGroupName || !initial.IsDefault {
		t.Fatalf("initial Default = %+v, ok %v, err %v", initial, ok, err)
	}
	first, err := f.services.Groups.Save(model.Group{ID: "g-first", Name: "first", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.services.Groups.Save(model.Group{ID: "g-second", Name: "second", Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.services.Groups.Remove(model.DefaultGroupID); !errors.Is(err, domain.ErrDefaultGroup) {
		t.Fatalf("Remove(active default) error = %v, want ErrDefaultGroup", err)
	}
	if err := f.services.Groups.SetDefault(first.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Groups.Remove(model.DefaultGroupID); err != nil {
		t.Fatalf("non-default seeded group should be deletable: %v", err)
	}
	if err := f.services.Groups.SetDefault(second.ID); err != nil {
		t.Fatal(err)
	}
	groups, err := f.services.Groups.List()
	if err != nil {
		t.Fatal(err)
	}
	defaultCount := 0
	for _, group := range groups {
		if group.IsDefault {
			defaultCount++
			if group.ID != second.ID {
				t.Fatalf("default group = %q, want %q", group.ID, second.ID)
			}
		}
	}
	if defaultCount != 1 {
		t.Fatalf("default group count = %d, want 1", defaultCount)
	}
	if err := f.services.Groups.Remove(second.ID); !errors.Is(err, domain.ErrDefaultGroup) {
		t.Fatalf("Remove(default) error = %v, want ErrDefaultGroup", err)
	}
	if err := f.services.Groups.RemoveWithMove(second.ID, first.ID); !errors.Is(err, domain.ErrDefaultGroup) {
		t.Fatalf("RemoveWithMove(default) error = %v, want ErrDefaultGroup", err)
	}
	if _, err := f.services.Groups.RemoveWithDelete(second.ID); !errors.Is(err, domain.ErrDefaultGroup) {
		t.Fatalf("RemoveWithDelete(default) error = %v, want ErrDefaultGroup", err)
	}

	host, err := f.services.Hosts.Save(model.Host{ID: "h-moved", Name: "moved", GroupID: first.ID, Addr: "10.0.0.10", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.services.Groups.RemoveWithDefault(first.ID); err != nil {
		t.Fatal(err)
	}
	moved, err := f.services.Hosts.Get(host.ID)
	if err != nil || moved.GroupID != second.ID {
		t.Fatalf("host after RemoveWithDefault = %+v, %v", moved, err)
	}

	third, err := f.services.Groups.Save(model.Group{ID: "g-third", Name: "third", Sort: 3})
	if err != nil {
		t.Fatal(err)
	}
	doomed, err := f.services.Hosts.Save(model.Host{ID: "h-doomed", Name: "doomed", GroupID: third.ID, Addr: "10.0.0.11", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.services.Credentials.Set(doomed.ID+"#password", "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "web", HostID: doomed.ID, Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 8080,
		TargetHost: "127.0.0.1", TargetPort: 80,
	}); err != nil {
		t.Fatal(err)
	}
	removed, err := f.services.Groups.RemoveWithDelete(third.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0] != doomed.ID {
		t.Fatalf("removed hosts = %v, want [%s]", removed, doomed.ID)
	}
	if _, err := f.services.Hosts.Get(doomed.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("host after RemoveWithDelete error = %v, want ErrNotFound", err)
	}
	if value, err := f.services.Credentials.Get(doomed.ID + "#password"); err != nil || value != "" {
		t.Fatalf("credential after RemoveWithDelete = %q, %v, want empty", value, err)
	}
	if profiles, err := f.services.TunnelProfiles.ListForHost(doomed.ID); err != nil || len(profiles) != 0 {
		t.Fatalf("tunnel profiles after RemoveWithDelete = %+v, %v", profiles, err)
	}
}

func TestSettingsHistoryAndMacroServices(t *testing.T) {
	f := newServiceFixture(t)
	if got, err := f.services.Settings.Get(); err != nil || !reflect.DeepEqual(got, model.DefaultSettings()) {
		t.Fatalf("default settings = %+v, %v", got, err)
	}
	cfg := model.DefaultSettings()
	cfg.FontSize = 99
	cfg.ThemePreset = "graphite"
	cfg.Dark = true
	cfg.TerminalTheme = model.TerminalThemeSettings{
		Mode: model.TerminalThemeDual, Light: "Catppuccin Latte", Dark: "Catppuccin Mocha",
	}
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	got, _ := f.services.Settings.Get()
	if got.FontSize != model.DefaultSettings().FontSize || got.ThemePreset != "graphite" || !got.Dark ||
		got.TerminalTheme.Mode != model.TerminalThemeDual {
		t.Fatalf("settings not normalized: %+v", got)
	}
	if _, err := f.services.Settings.Reset(); err != nil {
		t.Fatal(err)
	}
	if reset, err := f.services.Settings.Get(); err != nil || !reflect.DeepEqual(reset, model.DefaultSettings()) {
		t.Fatalf("reset settings = %+v, %v", reset, err)
	}

	if _, err := f.services.History.Append(model.HistoryEntry{HostID: "h1", Command: "password=hunter2"}, false); err == nil {
		t.Fatal("sensitive history accepted without force")
	}
	if _, ok, err := f.services.History.Record(model.HistoryEntry{HostID: "h1", Command: "ls"}); err != nil || ok {
		t.Fatalf("disabled history recorded: ok=%v err=%v", ok, err)
	}
	cfg = model.DefaultSettings()
	cfg.HistoryEnabled = true
	_ = f.services.Settings.Save(cfg)
	entry, ok, err := f.services.History.Record(model.HistoryEntry{HostID: "h1", Command: "ls -la"})
	if err != nil || !ok || entry.ID == "" {
		t.Fatalf("enabled history record = %+v, %v, %v", entry, ok, err)
	}
	if _, err := f.services.History.Append(model.HistoryEntry{HostID: "h2", Command: "pwd"}, false); err != nil {
		t.Fatal(err)
	}
	found, err := f.services.History.Search("h1", "LS", 10)
	if err != nil || len(found) != 1 || found[0].Command != "ls -la" {
		t.Fatalf("history search = %+v, %v", found, err)
	}
	base := time.Now()
	for i := 0; i < model.HistoryDefaultMaxEntries+5; i++ {
		if _, err := f.services.History.Append(model.HistoryEntry{HostID: "bulk", Command: fmt.Sprintf("cmd-%d", i), At: base.Add(time.Duration(i) * time.Millisecond)}, false); err != nil {
			t.Fatal(err)
		}
	}
	found, _ = f.services.History.Search("bulk", "", 1)
	if len(found) != 1 || found[0].Command != "cmd-1004" {
		t.Fatalf("newest bulk history = %+v", found)
	}
	if err := f.services.History.Trim(); err != nil {
		t.Fatal(err)
	}

	if _, err := f.services.Macros.Upsert("", model.Macro{Name: "disk", Command: "df -h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.services.Macros.Upsert("", model.Macro{Name: "DANGER", Command: "rm -rf /"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.services.Macros.Upsert("", model.Macro{Name: "disk", Command: "pwd"}); err == nil {
		t.Fatal("duplicate macro name accepted")
	}
	macros, _ := f.services.Macros.List()
	if len(macros) != 2 || !macros[1].Dangerous {
		t.Fatalf("macros = %+v", macros)
	}
	if err := f.services.Macros.Remove("missing"); err == nil {
		t.Fatal("removing missing macro succeeded")
	}
}

func TestHistoryServiceDeduplicatesTrimsAndQueues(t *testing.T) {
	f := newServiceFixture(t)
	cfg := model.DefaultSettings()
	cfg.HistoryEnabled = true
	cfg.HistoryMaxEntries = 3
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	for i, command := range []string{"alpha", "beta", "gamma", "alpha"} {
		entry, ok, err := f.services.History.Record(model.HistoryEntry{
			HostID: "h1", Command: command, Source: "terminal",
			At: base.Add(time.Duration(i) * time.Millisecond),
		})
		if err != nil || !ok || entry.ID == "" {
			t.Fatalf("record %q = %+v, %v, %v", command, entry, ok, err)
		}
	}
	got, err := f.services.History.Search("h1", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Command != "alpha" || got[1].Command != "gamma" || got[2].Command != "beta" {
		t.Fatalf("deduplicated history = %+v", got)
	}

	f.services.History.Enqueue(model.HistoryEntry{
		HostID: "h1", Command: "delta", Source: "terminal", At: base.Add(time.Second),
	})
	f.services.History.Enqueue(model.HistoryEntry{
		HostID: "h1", Command: "password=hunter2", Source: "terminal", At: base.Add(2 * time.Second),
	})
	f.services.History.Close()
	got, err = f.services.History.Search("h1", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Command != "delta" || got[1].Command != "alpha" || got[2].Command != "gamma" {
		t.Fatalf("queued history = %+v", got)
	}

	cfg.HistoryMaxEntries = 2
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	got, err = f.services.History.Search("h1", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Command != "delta" || got[1].Command != "alpha" {
		t.Fatalf("history after lowering limit = %+v", got)
	}
}

func TestMacroGroupsDefaultProtectionAndDeletionModes(t *testing.T) {
	f := newServiceFixture(t)
	initial, ok, err := f.services.MacroGroups.Default()
	if err != nil || !ok || initial.ID != model.DefaultGroupID || initial.Name != model.DefaultGroupName || !initial.IsDefault {
		t.Fatalf("initial macro default = %+v, ok %v, err %v", initial, ok, err)
	}
	first, err := f.services.MacroGroups.Save(model.Group{ID: "mg-first", Name: "first", Sort: 1})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.services.MacroGroups.Save(model.Group{ID: "mg-second", Name: "second", Sort: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.services.MacroGroups.SetDefault(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.services.MacroGroups.RemoveWithDelete(first.ID); !errors.Is(err, domain.ErrDefaultGroup) {
		t.Fatalf("RemoveWithDelete(default) = %v, want ErrDefaultGroup", err)
	}
	if err := f.services.MacroGroups.RemoveWithDefault(first.ID); !errors.Is(err, domain.ErrDefaultGroup) {
		t.Fatalf("RemoveWithDefault(default) = %v, want ErrDefaultGroup", err)
	}

	defaulted, err := f.services.Macros.Upsert("", model.Macro{Name: "defaulted", Command: "pwd"})
	if err != nil || defaulted.GroupID != first.ID {
		t.Fatalf("new macro default group = %q, %v; want %q", defaulted.GroupID, err, first.ID)
	}
	if _, err := f.services.Macros.Upsert("", model.Macro{Name: "bad", Command: "ls", GroupID: "missing"}); err == nil {
		t.Fatal("macro accepted an unknown group")
	}
	moving, err := f.services.Macros.Upsert("", model.Macro{Name: "moving", Command: "ls", GroupID: second.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.services.MacroGroups.RemoveWithDefault(second.ID); err != nil {
		t.Fatal(err)
	}
	macros, err := f.services.Macros.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, macro := range macros {
		if macro.ID == moving.ID && macro.GroupID != first.ID {
			t.Fatalf("moving macro group = %q, want %q", macro.GroupID, first.ID)
		}
	}

	third, err := f.services.MacroGroups.Save(model.Group{ID: "mg-third", Name: "third", Sort: 3})
	if err != nil {
		t.Fatal(err)
	}
	doomed, err := f.services.Macros.Upsert("", model.Macro{Name: "doomed", Command: "df -h", GroupID: third.ID})
	if err != nil {
		t.Fatal(err)
	}
	removed, err := f.services.MacroGroups.RemoveWithDelete(third.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0] != doomed.ID {
		t.Fatalf("removed macros = %v, want [%s]", removed, doomed.ID)
	}
	macros, err = f.services.Macros.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, macro := range macros {
		if macro.ID == doomed.ID {
			t.Fatalf("macro survived group cascade: %+v", macros)
		}
	}
}

func TestCredentialServiceFlow(t *testing.T) {
	f := newServiceFixture(t)
	if err := f.services.Credentials.Set("h1#password", "disk"); err != nil {
		t.Fatal(err)
	}
	if got, err := f.services.Credentials.Get("h1#password"); err != nil || got != "disk" {
		t.Fatalf("credential = %q, %v", got, err)
	}
	f.keyring.Values["mterm/h2#password"] = "keyring"
	if got := f.services.Credentials.Resolve("session", "h2", "", "#password"); got != "keyring" {
		t.Fatalf("keyring fallback = %q", got)
	}
	if got := f.services.Credentials.MemoryGet("session"); got != "keyring" {
		t.Fatalf("keyring value not cached: %q", got)
	}
	if got, _ := f.services.Credentials.Get("h2#password"); got != "keyring" {
		t.Fatalf("keyring value not migrated: %q", got)
	}
	host := model.Host{ID: "h3", Auth: model.AuthPassword}
	f.services.Credentials.RememberPrompted(host, "password", "deploy@host 的密码", "prompted")
	if got := f.services.Credentials.StoredHost("h3", "#password"); got != "prompted" {
		t.Fatalf("prompted credential = %q", got)
	}
	if err := f.services.Credentials.CopyHost("h1", "h4"); err != nil {
		t.Fatal(err)
	}
	if got := f.services.Credentials.StoredHost("h4", "#password"); got != "disk" {
		t.Fatalf("copied credential = %q", got)
	}
	if err := f.services.Credentials.SaveKeyring("h5", "pw", "pp"); err != nil {
		t.Fatal(err)
	}
	if f.keyring.Values["mterm/h5#password"] != "pw" || f.keyring.Values["mterm/h5#passphrase"] != "pp" {
		t.Fatalf("keyring values = %v", f.keyring.Values)
	}
	if err := f.services.Credentials.DeleteHost("h5"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.keyring.Values["mterm/h5#password"]; ok {
		t.Fatal("DeleteHost left keyring credential")
	}
}

func TestHostKeyServiceConfirmsAndAddsUnknownKey(t *testing.T) {
	f := newServiceFixture(t)
	f.hostKeys.Status = model.HostKeyUnknown
	confirmed := 0
	f.services.HostKeys.SetConfirmer(fakes.HostKeyConfirmerFunc(func(context.Context, HostKeyPrompt) (bool, error) {
		confirmed++
		return true, nil
	}))
	key := model.HostKeyMaterial{Type: "ssh-ed25519", Fingerprint: "SHA256:test", Raw: []byte("key")}
	if err := f.services.HostKeys.Verify(context.Background(), "h1", "host:22", key); err != nil {
		t.Fatal(err)
	}
	if confirmed != 1 || len(f.hostKeys.Entries) != 1 {
		t.Fatalf("confirmed=%d entries=%+v", confirmed, f.hostKeys.Entries)
	}

	old := model.TrustedHostEntry{Host: "host", Type: "ssh-ed25519", Fingerprint: "SHA256:old"}
	f.hostKeys.Entries = []model.TrustedHostEntry{old}
	f.hostKeys.Status = model.HostKeyChanged
	var changedPrompt HostKeyPrompt
	f.services.HostKeys.SetConfirmer(fakes.HostKeyConfirmerFunc(func(_ context.Context, prompt HostKeyPrompt) (bool, error) {
		changedPrompt = prompt
		return true, nil
	}))
	newKey := model.HostKeyMaterial{Type: "ssh-ed25519", Fingerprint: "SHA256:new", Raw: []byte("new-key")}
	if err := f.services.HostKeys.Verify(context.Background(), "h1", "host:22", newKey); err != nil {
		t.Fatalf("confirmed changed host key: %v", err)
	}
	if changedPrompt.Status != model.HostKeyChanged || changedPrompt.Host != "host:22" ||
		changedPrompt.Type != newKey.Type || changedPrompt.Fingerprint != newKey.Fingerprint ||
		len(changedPrompt.Known) != 1 || changedPrompt.Known[0].Fingerprint != old.Fingerprint {
		t.Fatalf("changed host-key prompt = %+v", changedPrompt)
	}
	if len(f.hostKeys.Entries) != 1 || f.hostKeys.Entries[0].Fingerprint != newKey.Fingerprint {
		t.Fatalf("changed host key did not replace old entry: %+v", f.hostKeys.Entries)
	}

	f.hostKeys.Entries = []model.TrustedHostEntry{old}
	f.services.HostKeys.SetConfirmer(fakes.HostKeyConfirmerFunc(func(context.Context, HostKeyPrompt) (bool, error) {
		return false, nil
	}))
	if err := f.services.HostKeys.Verify(context.Background(), "h1", "host:22", newKey); !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("rejected changed host key error = %v, want ErrHostKeyChanged", err)
	}
	if len(f.hostKeys.Entries) != 1 || f.hostKeys.Entries[0].Fingerprint != old.Fingerprint {
		t.Fatalf("rejected changed host key modified entries: %+v", f.hostKeys.Entries)
	}

	strictPrompted := false
	f.services.HostKeys.SetConfirmer(fakes.HostKeyConfirmerFunc(func(context.Context, HostKeyPrompt) (bool, error) {
		strictPrompted = true
		return true, nil
	}))
	if err := f.services.HostKeys.StrictVerifier("ai").Verify(context.Background(), "host:22", newKey); !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("strict changed host key error = %v", err)
	}
	f.hostKeys.Status = model.HostKeyUnknown
	if err := f.services.HostKeys.StrictVerifier("ai").Verify(context.Background(), "host:22", newKey); !errors.Is(err, ErrHostKeyUnknown) {
		t.Fatalf("strict unknown host key error = %v", err)
	}
	if strictPrompted {
		t.Fatal("strict verifier prompted for a changed or unknown host key")
	}
}

type failingImportRepo struct {
	inner *fakes.Store
	err   error
}

type testSSHConfigPort struct{}

func (testSSHConfigPort) ParseFile(path, fallbackUser string) (SSHConfigPreview, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SSHConfigPreview{}, err
	}
	hosts, diagnostics := sshconfig.Parse(data, fallbackUser)
	return SSHConfigPreview{Data: data, Hosts: hosts, Diagnostics: diagnostics}, nil
}

type testSessionCSVPort struct{}

func (testSessionCSVPort) PreviewFile(path string) (sessionimport.Preview, error) {
	records, err := testCSVRecords(path)
	if err != nil {
		return sessionimport.Preview{}, err
	}
	return sessionimport.PreviewRecords(records), nil
}

func (testSessionCSVPort) ParseFile(path string, mapping, defaults map[sessionimport.Field]string) ([]sessionimport.ParsedRow, error) {
	records, err := testCSVRecords(path)
	if err != nil {
		return nil, err
	}
	return sessionimport.ParseRecords(records, mapping, defaults)
}

func testCSVRecords(path string) ([][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(data), "\ufeff")))
	return reader.ReadAll()
}

type testSFTPPort struct {
	opened []SSHTransport
}

func (p *testSFTPPort) Open(_ context.Context, transport SSHTransport, _ int) (SFTPClient, error) {
	p.opened = append(p.opened, transport)
	return &testSFTPClient{}, nil
}
func (p *testSFTPPort) IsLogicalError(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, context.Canceled)
}
func (p *testSFTPPort) Owner(fs.FileInfo) string { return "" }

type testSFTPClient struct{}

func (*testSFTPClient) Lstat(string) (fs.FileInfo, error)     { return nil, os.ErrNotExist }
func (*testSFTPClient) Open(string) (io.ReadCloser, error)    { return nil, errors.New("not used") }
func (*testSFTPClient) Create(string) (io.WriteCloser, error) { return nil, errors.New("not used") }
func (*testSFTPClient) Rename(string, string) error           { return errors.New("not used") }
func (*testSFTPClient) Remove(string) error                   { return errors.New("not used") }
func (*testSFTPClient) Mkdir(string, fs.FileMode) error       { return errors.New("not used") }
func (*testSFTPClient) ReadDir(string) ([]fs.DirEntry, error) { return nil, errors.New("not used") }
func (*testSFTPClient) Getwd() (string, error)                { return "/", nil }
func (*testSFTPClient) CreateExclusive(string) (io.WriteCloser, error) {
	return nil, errors.New("not used")
}
func (*testSFTPClient) OpenFile(string, int) (io.ReadWriteCloser, error) {
	return nil, errors.New("not used")
}
func (*testSFTPClient) PosixRename(string, string) error { return errors.New("not used") }
func (*testSFTPClient) Chmod(string, fs.FileMode) error  { return errors.New("not used") }
func (*testSFTPClient) Abort()                           {}
func (*testSFTPClient) Close() error                     { return nil }

type testSSHClient struct {
	transport SSHTransport
}

func (c *testSSHClient) Close() error            { return c.transport.Close() }
func (c *testSSHClient) Transport() SSHTransport { return c.transport }

func (r *failingImportRepo) ApplyImport(batch ImportBatch) error {
	if r.err != nil {
		return r.err
	}
	return r.inner.ApplyImport(batch)
}

func TestImportServices(t *testing.T) {
	f := newServiceFixture(t)
	existing, err := f.services.Hosts.Save(model.Host{Name: "web", Addr: "10.0.0.1", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	cfgRows, err := f.services.Imports.PreviewSSHConfig(filepath.Join(t.TempDir(), "missing"), "fallback")
	_ = cfgRows
	if err == nil {
		t.Fatal("missing SSH config did not error")
	}
	cfgPath := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(cfgPath, []byte("Host web\n HostName 10.0.0.1\n User deploy\nHost db\n HostName 10.0.0.2\n User deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	preview, err := f.services.Imports.PreviewSSHConfig(cfgPath, "fallback")
	if err != nil || len(preview.Hosts) != 2 {
		t.Fatalf("config preview = %+v, %v", preview, err)
	}
	result, err := f.services.Imports.ImportSSHConfig(preview.Hosts, false, "SSH 配置导入")
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 || result.Skipped != 1 {
		t.Fatalf("config import result = %+v", result)
	}
	hosts, _ := f.services.Hosts.List()
	if len(hosts) != 2 {
		t.Fatalf("hosts after config import = %+v", hosts)
	}
	if _, err := f.store.Host(existing.ID); err != nil {
		t.Fatalf("existing host lost: %v", err)
	}

	// Key resolution and CSV import.
	dir := t.TempDir()
	key, err := f.services.Identities.Generate(dir, "id_csv", "csv")
	if err != nil {
		t.Fatal(err)
	}
	rows := []sessionimport.ParsedRow{
		{Row: 2, Record: sessionimport.Record{Name: "csv-web", Host: "10.0.0.5", Port: 2222, Username: "deploy",
			AuthMethod: model.AuthKey, KeyPublicKey: key.PublicKey, Password: " csv-secret ",
			FolderPath: []string{"prod", "core"}, Tags: []string{"critical"}}},
		{Row: 3, Error: "bad row"},
	}
	summary, _, err := f.services.Imports.ApplySessionCSV(rows, false)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Total != 2 || summary.Imported != 1 || summary.Failed != 1 {
		t.Fatalf("CSV import summary = %+v", summary)
	}
	imported, err := f.store.Host("csv-web-host")
	_ = imported
	hosts, _ = f.services.Hosts.List()
	var csvHost *model.Host
	for i := range hosts {
		if hosts[i].Name == "csv-web" {
			csvHost = &hosts[i]
		}
	}
	if csvHost == nil || csvHost.Port != 2222 || csvHost.GroupID == "" || csvHost.KeyPath != key.Path {
		t.Fatalf("imported CSV host = %+v", csvHost)
	}
	if csvHost.IdentityID != key.ID {
		t.Fatalf("imported CSV identity = %q, want %q", csvHost.IdentityID, key.ID)
	}
	if got := appCredentialFrom(f.services, csvHost.ID+"#password"); got != " csv-secret " {
		t.Fatalf("imported CSV password = %q", got)
	}
	groups, _ := f.services.Groups.List()
	foundGroup := false
	for _, group := range groups {
		if group.Name == "prod / core" {
			foundGroup = true
		}
	}
	if !foundGroup {
		t.Fatalf("imported CSV group missing: %+v", groups)
	}

	// OpenSSH config import indexes a readable identity path in the same batch.
	configKeyDir := t.TempDir()
	configKey, err := f.services.Identities.Generate(configKeyDir, "id_config", "config")
	if err != nil {
		t.Fatal(err)
	}
	configEntries := []sshconfig.Host{{Name: "config-key", Addr: "10.0.0.8", Port: 22, User: "deploy", KeyPath: configKey.Path}}
	configResult, err := f.services.Imports.ImportSSHConfig(configEntries, false, "")
	if err != nil || configResult.Imported != 1 {
		t.Fatalf("config identity import = %+v, %v", configResult, err)
	}
	configHost, err := f.store.FindIdentityByPath(configKey.Path)
	if err != nil || configHost.ID != configKey.ID {
		t.Fatalf("config import identity index = %+v, %v", configHost, err)
	}

	// A repository failure rolls the whole batch back.
	failing := &failingImportRepo{inner: f.store, err: errors.New("disk full")}
	importSvc := NewImportService(failing, nil, nil, f.services.Hosts, f.services.Groups, f.services.Identities, f.services.Credentials)
	before, _ := f.services.Hosts.List()
	failedRows := []sessionimport.ParsedRow{{Row: 2, Record: sessionimport.Record{Name: "rolled-back", Host: "10.0.0.9", Port: 22, Username: "deploy", AuthMethod: model.AuthPassword}}}
	if _, _, err := importSvc.ApplySessionCSV(failedRows, false); err == nil {
		t.Fatal("import repository failure was ignored")
	}
	after, _ := f.services.Hosts.List()
	if len(after) != len(before) {
		t.Fatalf("failed import partially wrote hosts: before=%d after=%d", len(before), len(after))
	}
}

func TestConnectionManagerOpenCancelAndAuthCleanup(t *testing.T) {
	f := newServiceFixture(t)
	host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy", Auth: model.AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.services.Credentials.Set(host.ID+"#password", "bad-secret"); err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	f.ssh.DialFunc = func(ctx context.Context, req SSHRequest) (SSHConn, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-block:
			return nil, errors.New("unable to authenticate")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.services.Connections.Open("h1", "h1", host, false)
	f.services.Connections.Open("h1", "h1", host, false)
	if !f.services.Connections.Attempting("h1") {
		t.Fatal("attempt was not recorded")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("dial did not start")
	}
	f.services.Connections.CancelAttempt("h1")
	f.services.Connections.Wait()
	if f.services.Connections.Attempting("h1") {
		t.Fatal("cancelled attempt remained active")
	}

	// Authentication failure clears the rejected local credential.
	f.ssh.DialFunc = func(ctx context.Context, req SSHRequest) (SSHConn, error) {
		return nil, errors.New("unable to authenticate")
	}
	f.services.Connections.Open("h1", "h1", host, false)
	deadline := time.Now().Add(time.Second)
	for f.services.Connections.Attempting("h1") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	f.services.Connections.Wait()
	if got := appCredentialFrom(f.services, "h1#password"); got != "" {
		t.Fatalf("auth failure left credential %q", got)
	}
	if got := f.services.Connections.State("h1").Status; got != "failed" {
		t.Fatalf("state after auth failure = %q", got)
	}
}

func TestConnectionDialUsesBashHistoryTokenOnlyWhenEnabled(t *testing.T) {
	f := newServiceFixture(t)
	host, err := f.services.Hosts.Save(model.Host{
		Name: "web", Addr: "10.0.0.1", User: "deploy", Auth: model.AuthAgent,
	})
	if err != nil {
		t.Fatal(err)
	}
	dialed := make(chan SSHRequest, 4)
	f.ssh.DialFunc = func(_ context.Context, req SSHRequest) (SSHConn, error) {
		dialed <- req
		return nil, errors.New("stop after capture")
	}
	cfg := model.DefaultSettings()
	cfg.HistoryEnabled = true
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	f.services.Connections.Open("h1", "h1", host, false)
	select {
	case req := <-dialed:
		if len(req.ShellHistoryToken) != 32 {
			t.Fatalf("history token length = %d, want 32 hex characters", len(req.ShellHistoryToken))
		}
		if _, err := hex.DecodeString(req.ShellHistoryToken); err != nil {
			t.Fatalf("history token is not hex: %q", req.ShellHistoryToken)
		}
	case <-time.After(time.Second):
		t.Fatal("dial with history enabled did not start")
	}
	f.services.Connections.Wait()

	cfg.HistoryEnabled = false
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	f.services.Connections.Open("h1", "h1", host, false)
	select {
	case req := <-dialed:
		if req.ShellHistoryToken != "" {
			t.Fatalf("disabled history still sent token %q", req.ShellHistoryToken)
		}
	case <-time.After(time.Second):
		t.Fatal("dial with history disabled did not start")
	}
	f.services.Connections.Wait()
}

func appCredentialFrom(s *Services, account string) string {
	v, _ := s.Credentials.Get(account)
	return v
}

func TestConnectionManagerConnectedTerminalAndLocalShell(t *testing.T) {
	f := newServiceFixture(t)
	host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var dials int
	f.ssh.DialFunc = func(ctx context.Context, req SSHRequest) (SSHConn, error) {
		mu.Lock()
		dials++
		mu.Unlock()
		return &fakes.SSHConn{TransportRef: &fakes.Transport{}}, nil
	}
	f.services.Connections.Open("h1", "h1", host, false)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if f.services.Connections.Terminal("h1") != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if f.services.Connections.Terminal("h1") == nil || f.services.Connections.State("h1").Status != "connected" {
		t.Fatalf("connected state=%+v terminal=%v", f.services.Connections.State("h1"), f.services.Connections.Terminal("h1"))
	}
	if len(f.terminals.Created) != 1 || f.terminals.Created[0].Conn == nil {
		t.Fatalf("terminal creations = %+v", f.terminals.Created)
	}
	mu.Lock()
	if dials != 1 {
		t.Fatalf("dials = %d, want 1", dials)
	}
	mu.Unlock()
	f.services.Connections.Close("h1")
	f.services.Connections.Wait()
	if f.services.Connections.Terminal("h1") != nil {
		t.Fatal("close left terminal attached")
	}

	if err := f.services.Connections.OpenLocalShell("local-1", "local-1"); err != nil {
		t.Fatal(err)
	}
	if f.services.Connections.State("local-1").Status != "connected" {
		t.Fatalf("local shell state = %+v", f.services.Connections.State("local-1"))
	}
	if len(f.terminals.Created) != 2 || len(f.terminals.Created[1].Command) != 1 || f.terminals.Created[1].Command[0] != "/bin/sh" {
		t.Fatalf("default local shell command = %+v", f.terminals.Created)
	}
	cfg := model.DefaultSettings()
	cfg.LocalShell = "/opt/custom/zsh"
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Connections.OpenLocalShell("local-2", "local-2"); err != nil {
		t.Fatal(err)
	}
	if len(f.terminals.Created) != 3 || len(f.terminals.Created[2].Command) != 1 || f.terminals.Created[2].Command[0] != "/opt/custom/zsh" {
		t.Fatalf("configured local shell command = %+v", f.terminals.Created)
	}
	f.services.Connections.CloseAll()
	f.services.Connections.Wait()
}

func TestConnectionManagerForwardsTerminalKeyHook(t *testing.T) {
	f := newServiceFixture(t)
	host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	f.services.Connections.SetHooks(ConnectionHooks{
		OnTerminalKey: func(event TerminalKeyEvent) bool {
			called = event.Modifiers == 3 && event.Key == 7
			return true
		},
	})
	f.ssh.DialFunc = func(context.Context, SSHRequest) (SSHConn, error) {
		return &fakes.SSHConn{TransportRef: &fakes.Transport{}}, nil
	}
	f.services.Connections.Open("h1", "h1", host, false)
	deadline := time.Now().Add(time.Second)
	for f.services.Connections.Terminal("h1") == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(f.terminals.Created) != 1 || f.terminals.Created[0].OnKey == nil {
		t.Fatalf("terminal specs = %+v", f.terminals.Created)
	}
	if !f.terminals.Created[0].OnKey(TerminalKeyEvent{Modifiers: 3, Key: 7}) || !called {
		t.Fatal("terminal OnKey hook was not forwarded")
	}
	f.services.Connections.CloseAll()
	f.services.Connections.Wait()
}

func TestTunnelServiceLifecycle(t *testing.T) {
	f := newServiceFixture(t)
	host, _ := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
	transport := &fakes.Transport{}
	f.ssh.DialFunc = func(context.Context, SSHRequest) (SSHConn, error) {
		return &fakes.SSHConn{TransportRef: transport}, nil
	}
	f.services.Connections.Open("h1", "h1", host, false)
	deadline := time.Now().Add(time.Second)
	for f.services.Connections.Transport("h1") == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	tunnelPort := &testTunnelPort{}
	f.services.Tunnels = NewTunnelService(tunnelPort, f.services.Connections)
	snap, err := f.services.Tunnels.Start(context.Background(), "h1", TunnelConfig{ID: "t1", Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80})
	if err != nil || snap.ID != "t1" || snap.State != "running" {
		t.Fatalf("tunnel start = %+v, %v", snap, err)
	}
	if got := f.services.Tunnels.Snapshots("h1"); len(got) != 1 {
		t.Fatalf("tunnel snapshots = %+v", got)
	}
	if err := f.services.Tunnels.Stop("h1"); err != nil {
		t.Fatal(err)
	}
	if tunnelPort.closed != 1 {
		t.Fatalf("tunnel close count = %d", tunnelPort.closed)
	}
	f.services.Connections.CloseAll()
	f.services.Connections.Wait()
}

func TestTransferServicePendingStartsHonorsLimit(t *testing.T) {
	f := newServiceFixture(t)
	cfg := model.DefaultSettings()
	cfg.Transfer.MaxConcurrentFiles = 2
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	items := []TransferScheduleItem{
		{ID: "a", State: TransferRunning, HasTask: true},
		{ID: "b", State: TransferPending, HasTask: true},
		{ID: "c", State: TransferPending, HasTask: true},
		{ID: "d", State: TransferPending, HasTask: false},
	}
	starts := f.services.Transfer.PendingStarts(items, 3)
	if !reflect.DeepEqual(starts, []string{"b", "c"}) {
		t.Fatalf("PendingStarts = %v, want [b c]", starts)
	}
	items[0].State = TransferPending
	items[1].State = TransferRunning
	items[2].State = TransferRunning
	if starts := f.services.Transfer.PendingStarts(items, 2); len(starts) != 0 {
		t.Fatalf("PendingStarts at limit = %v, want none", starts)
	}
	if got := f.services.Transfer.MaxConcurrentFiles(); got != 2 {
		t.Fatalf("MaxConcurrentFiles = %d, want 2", got)
	}
}

func TestTransferServiceDedicatedPlanUsesStoredCredential(t *testing.T) {
	f := newServiceFixture(t)
	cfg := model.DefaultSettings()
	cfg.Transfer.ConnectionMode = model.TransferConnectionDedicated
	if err := f.store.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy", Auth: model.AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.services.Credentials.Set(host.ID+"#password", "dedicated-secret"); err != nil {
		t.Fatal(err)
	}
	sftp := &testSFTPPort{}
	var captured SSHRequest
	f.ssh.DialClientFunc = func(_ context.Context, req SSHRequest) (SSHClient, error) {
		captured = req
		return &testSSHClient{transport: &fakes.Transport{}}, nil
	}
	prompter := fakes.SecretPrompterFunc(func(context.Context, string, string, string) (string, error) {
		return "", errors.New("unexpected prompt")
	})
	services := NewServices(ServicesDeps{
		Hosts: f.store, Groups: f.store, Identities: f.store, Settings: f.store, Tunnels: f.store,
		Sessions: f.store, History: f.store, Macros: f.store, Credentials: f.store,
		WindowState: f.store, Imports: f.store,
		Keyring: f.keyring, KeyFiles: f.keyFiles, SSH: f.ssh, SFTP: sftp,
		Terminal: f.terminals, Shell: fakes.Shell{}, HostKeyStore: f.hostKeys,
		HostKeyConfirmer: fakes.HostKeyConfirmerFunc(func(context.Context, HostKeyPrompt) (bool, error) { return true, nil }),
		SecretPrompter:   prompter,
	})
	plan, err := services.Transfer.NewPlanSnapshot(host.ID, host.ID, host)
	if err != nil {
		t.Fatal(err)
	}
	remote := plan.NewRemote()
	if remote == nil {
		t.Fatal("dedicated plan did not create a lazy remote")
	}
	if _, err := remote.Lstat("/probe"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat error = %v, want not exist", err)
	}
	if captured.Password != "dedicated-secret" || captured.Host.ID != host.ID || captured.HostKey == nil {
		t.Fatalf("dedicated dial request = %+v", captured)
	}
	if len(sftp.opened) != 1 {
		t.Fatalf("SFTP opens = %d, want 1", len(sftp.opened))
	}
	_ = remote.Dispose()
}

func TestConnectionManagerReconnectsAfterTerminalExit(t *testing.T) {
	f := newServiceFixture(t)
	cfg := model.DefaultSettings()
	cfg.Reconnect = true
	cfg.ReconnectMax = 2
	cfg.ReconnectBaseSecs = 1
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	dials := 0
	f.ssh.DialFunc = func(context.Context, SSHRequest) (SSHConn, error) {
		mu.Lock()
		dials++
		mu.Unlock()
		return &fakes.SSHConn{TransportRef: &fakes.Transport{}}, nil
	}
	var terminals []*fakes.Terminal
	f.terminals.CreateFunc = func(TerminalSpec) (Terminal, error) {
		term := fakes.NewTerminal()
		mu.Lock()
		terminals = append(terminals, term)
		mu.Unlock()
		return term, nil
	}
	f.services.Connections.Open(host.ID, host.ID, host, false)
	wait := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	wait("initial connection", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(terminals) == 1 && f.services.Connections.State(host.ID).Status == "connected"
	})
	mu.Lock()
	first := terminals[0]
	mu.Unlock()
	_ = first.Close()
	wait("automatic reconnect", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(terminals) >= 2 && f.services.Connections.State(host.ID).Status == "connected"
	})
	mu.Lock()
	if dials < 2 {
		t.Fatalf("dials = %d, want >= 2", dials)
	}
	mu.Unlock()
	f.services.Connections.CloseAll()
	f.services.Connections.Wait()
}

func TestReconnectTerminalContentModes(t *testing.T) {
	const previous = "previous terminal screen and scrollback"
	cases := []struct {
		name     string
		mode     string
		auto     bool
		discard  bool
		wantFeed bool
	}{
		{name: "preserve-auto", mode: model.ReconnectContentPreserve, auto: true, wantFeed: true},
		{name: "clear-auto", mode: model.ReconnectContentClear, auto: true},
		{name: "preserve-manual", mode: model.ReconnectContentPreserve, wantFeed: true},
		{name: "clear-manual", mode: model.ReconnectContentClear},
		{name: "preserve-discard", mode: model.ReconnectContentPreserve, discard: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceFixture(t)
			cfg := model.DefaultSettings()
			cfg.Reconnect = tc.auto
			cfg.ReconnectMax = 2
			cfg.ReconnectBaseSecs = 1
			cfg.ReconnectContent = tc.mode
			if err := f.services.Settings.Save(cfg); err != nil {
				t.Fatal(err)
			}
			host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
			if err != nil {
				t.Fatal(err)
			}
			f.ssh.DialFunc = func(context.Context, SSHRequest) (SSHConn, error) {
				return &fakes.SSHConn{TransportRef: &fakes.Transport{}}, nil
			}
			var mu sync.Mutex
			var terminals []*fakes.Terminal
			f.terminals.CreateFunc = func(TerminalSpec) (Terminal, error) {
				term := fakes.NewTerminal()
				mu.Lock()
				if len(terminals) == 0 {
					term.SnapshotValue = []byte(previous)
				}
				terminals = append(terminals, term)
				mu.Unlock()
				return term, nil
			}
			wait := func(what string, cond func() bool) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					if cond() {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatalf("timed out waiting for %s", what)
			}
			terminalCount := func() int {
				mu.Lock()
				defer mu.Unlock()
				return len(terminals)
			}
			terminalAt := func(i int) *fakes.Terminal {
				mu.Lock()
				defer mu.Unlock()
				return terminals[i]
			}
			f.services.Connections.Open(host.ID, host.ID, host, false)
			wait("initial connection", func() bool {
				return terminalCount() == 1 && f.services.Connections.State(host.ID).Status == "connected"
			})
			first := terminalAt(0)
			_ = first.Close()
			if tc.auto {
				wait("automatic reconnect", func() bool {
					return terminalCount() >= 2 && f.services.Connections.State(host.ID).Status == "connected"
				})
			} else {
				wait("disconnect cleanup", func() bool {
					return f.services.Connections.Terminal(host.ID) == nil &&
						f.services.Connections.State(host.ID).Status == "disconnected"
				})
				if tc.discard {
					f.services.Connections.DiscardReconnectContent(host.ID)
				}
				f.services.Connections.Open(host.ID, host.ID, host, false)
				wait("manual reconnect", func() bool {
					return terminalCount() >= 2 && f.services.Connections.State(host.ID).Status == "connected"
				})
			}
			second := terminalAt(1)
			feedCalls, fed := second.FeedResult()
			if tc.wantFeed {
				if feedCalls != 1 || string(fed) != previous {
					t.Fatalf("reconnected terminal feed = calls:%d data:%q, want %q", feedCalls, fed, previous)
				}
			} else if feedCalls != 0 || len(fed) != 0 {
				t.Fatalf("reconnected terminal unexpectedly received content: calls:%d data:%q", feedCalls, fed)
			}
			f.services.Connections.CloseAll()
			f.services.Connections.Wait()
		})
	}
}

type testTunnelPort struct {
	closed int
}

func (p *testTunnelPort) NewManager(SSHTransport) (TunnelManager, error) {
	return &testTunnelManager{port: p}, nil
}

type testTunnelManager struct {
	port   *testTunnelPort
	states []TunnelSnapshot
}

func (m *testTunnelManager) Start(_ context.Context, cfg TunnelConfig) (TunnelSnapshot, error) {
	snap := TunnelSnapshot{ID: cfg.ID, ProfileID: cfg.ProfileID, Name: cfg.Name, Protocol: cfg.Protocol,
		Listen: fmt.Sprintf("%s:%d", cfg.ListenHost, cfg.ListenPort), Target: fmt.Sprintf("%s:%d", cfg.TargetHost, cfg.TargetPort), State: "running"}
	m.states = append(m.states, snap)
	return snap, nil
}
func (m *testTunnelManager) Stop(id string) error {
	kept := m.states[:0]
	for _, snap := range m.states {
		if snap.ID != id {
			kept = append(kept, snap)
		}
	}
	m.states = kept
	return nil
}
func (m *testTunnelManager) Close() error { m.port.closed++; return nil }
func (m *testTunnelManager) Snapshots() []TunnelSnapshot {
	return append([]TunnelSnapshot(nil), m.states...)
}
