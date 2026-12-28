package store

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

func TestPluginSchemaV4ToV5Migration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	settings := model.DefaultSettings()
	settings.Dark = true
	settings.AppFontSize = 15
	groups, err := encodeSettingsGroups(settings)
	if err != nil {
		t.Fatal(err)
	}
	host := model.Host{ID: "keep-host", Name: "keep", Addr: "10.0.0.8", Port: 22, User: "deploy", GroupID: model.DefaultGroupID}
	macro := model.Macro{ID: "keep-macro", Name: "keep", Command: "pwd", GroupID: model.DefaultGroupID}
	history := model.HistoryEntry{ID: "hist-keep", HostID: "keep-host", Command: "uname -a", At: time.Now().UTC()}
	audit := model.AIAuditRecord{ID: "aud-keep", At: time.Now().UTC(), Client: "legacy", Tool: "list_hosts", Risk: "L0", Status: model.AuditStatusSuccess}
	if err := db.Update(func(tx *bolt.Tx) error {
		meta, err := tx.CreateBucketIfNotExists([]byte(bucketMeta))
		if err != nil {
			return err
		}
		if err := meta.Put([]byte(metaSchemaVersion), []byte("4")); err != nil {
			return err
		}
		if err := meta.Put([]byte(metaHistorySeq), []byte("1")); err != nil {
			return err
		}
		if err := meta.Put([]byte(metaHistoryCount), []byte("1")); err != nil {
			return err
		}
		for _, name := range []string{bucketHosts, bucketGroups, bucketCredentials, bucketSettings, bucketHistory, bucketMacros, bucketAudit} {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		if err := putJSON(tx.Bucket([]byte(bucketGroups)), model.DefaultGroupID, model.Group{ID: model.DefaultGroupID, Name: model.DefaultGroupName, IsDefault: true}); err != nil {
			return err
		}
		if err := putJSON(tx.Bucket([]byte(bucketHosts)), host.ID, host); err != nil {
			return err
		}
		if err := tx.Bucket([]byte(bucketCredentials)).Put([]byte("keep-host#password"), []byte("legacy-secret")); err != nil {
			return err
		}
		for key, value := range groups {
			if err := tx.Bucket([]byte(bucketSettings)).Put([]byte(key), value); err != nil {
				return err
			}
		}
		if err := putJSONBytes(tx.Bucket([]byte(bucketHistory)), historyKey(history.At.UnixMilli(), 1), history); err != nil {
			return err
		}
		if err := putJSONBytes(tx.Bucket([]byte(bucketMacros)), orderKey(0), macro); err != nil {
			return err
		}
		if err := putJSON(tx.Bucket([]byte(bucketAudit)), audit.ID, audit); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	for round := 0; round < 2; round++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("round %d open: %v", round, err)
		}
		h, err := s.Host("keep-host")
		if err != nil || h.Name != "keep" {
			t.Fatalf("round %d host = %+v, %v", round, h, err)
		}
		if got, err := s.Credential("keep-host#password"); err != nil || got != "legacy-secret" {
			t.Fatalf("round %d credential = %q, %v", round, got, err)
		}
		gotSettings, err := s.Settings()
		if err != nil || !gotSettings.Dark || gotSettings.AppFontSize != 15 {
			t.Fatalf("round %d settings = %+v, %v", round, gotSettings, err)
		}
		historyEntries, err := s.History()
		if err != nil || len(historyEntries) != 1 || historyEntries[0].Command != "uname -a" {
			t.Fatalf("round %d history = %+v, %v", round, historyEntries, err)
		}
		macros, err := s.Macros()
		if err != nil || len(macros) != 1 || macros[0].ID != "keep-macro" {
			t.Fatalf("round %d macros = %+v, %v", round, macros, err)
		}
		audits, err := s.AuditRecords(10)
		if err != nil || len(audits) != 1 || audits[0].ID != audit.ID {
			t.Fatalf("round %d audits = %+v, %v", round, audits, err)
		}
		if err := s.db.View(func(tx *bolt.Tx) error {
			if got := string(tx.Bucket([]byte(bucketMeta)).Get([]byte(metaSchemaVersion))); got != "5" {
				t.Fatalf("round %d schema = %q, want 5", round, got)
			}
			for _, bucket := range []string{bucketPlugins, bucketPluginState} {
				if tx.Bucket([]byte(bucket)) == nil {
					t.Fatalf("round %d missing bucket %s", round, bucket)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPluginStateNamespaceAndBounds(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "mterm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.PluginState("com.example.demo", "@user.secret"); !errors.Is(err, domain.ErrNotFound) || got != nil {
		t.Fatalf("missing state = %q, %v", got, err)
	}
	if err := s.PutPluginState("com.example.demo", "data/default/key", []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PluginState("com.example.demo", "data/default/key"); err != nil || !bytes.Equal(got, []byte(`{"ok":true}`)) {
		t.Fatalf("state = %q, %v", got, err)
	}
	if got, err := s.PluginStateKeys("com.example.demo", "data/default/", 10); err != nil || len(got) != 1 || got[0] != "data/default/key" {
		t.Fatalf("state keys = %v, %v", got, err)
	}
	if got, err := s.PluginStateKeys("com.example.other", "data/default/", 10); err != nil || len(got) != 0 {
		t.Fatalf("cross-plugin state keys = %v, %v", got, err)
	}
	if err := s.PutPluginState("com.example.demo", "too-large", bytes.Repeat([]byte("x"), maxPluginStateBytes+1)); err == nil {
		t.Fatal("oversized plugin state accepted")
	}
	for _, key := range []string{"", "bad#key", "bad\nkey"} {
		if err := s.PutPluginState("com.example.demo", key, []byte("x")); err == nil {
			t.Fatalf("invalid key %q accepted", key)
		}
	}
	if err := s.PutPluginState("bad#id", "key", []byte("x")); err == nil {
		t.Fatal("invalid plugin id accepted")
	}
	if err := s.DeleteAllPluginState("com.example.demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PluginState("com.example.demo", "data/default/key"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("state after delete = %v, want ErrNotFound", err)
	}
}

func TestPluginCredentialsSurviveHostDeletion(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "mterm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.AddHost(model.Host{ID: "mcp", Name: "user-host", Addr: "10.0.0.1", User: "u"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCredential("mcp#server_token", "mcp-secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCredential("plugin#com.example.demo#token", "plugin-secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteHostCredentials("mcp"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Credential("mcp#server_token"); err != nil || got != "mcp-secret" {
		t.Fatalf("MCP token deleted with host: %q, %v", got, err)
	}
	if got, err := s.Credential("plugin#com.example.demo#token"); err != nil || got != "plugin-secret" {
		t.Fatalf("plugin token deleted with host: %q, %v", got, err)
	}
	if err := s.DeletePluginCredentials("com.example.demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Credential("plugin#com.example.demo#token"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("plugin credential after cleanup = %v, want ErrNotFound", err)
	}
	if got, _ := s.Credential("mcp#server_token"); got != "mcp-secret" {
		t.Fatal("plugin credential cleanup deleted MCP token")
	}
}
