package store

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

func TestAISettingsRoundTripAndNormalize(t *testing.T) {
	s, path := openTestStore(t)
	cfg := model.DefaultSettings()
	cfg.AI = model.AISettings{
		Enabled: true, BindHost: "::1", Port: 9876, AuthMode: model.AIAuthAnonymous,
		PolicyMode: model.AIPolicyYOLO, ApprovalTimeoutSecs: 45,
		AuditEnabled: false, AuditRetentionDays: 14,
	}
	cfg.Assistant = model.AssistantSettings{
		BuiltinAssistantEnabled: true, ActiveProviderID: "provider-a",
		Providers: []model.AssistantProviderProfile{{
			ID: "provider-a", Name: "Primary", Protocol: model.AssistantProtocolOpenAIResponses,
			BaseURL: "http://models.example/v1", AllowInsecureHTTP: true, Model: "gpt-test",
			Streaming: model.AssistantBoolPtr(false), TimeoutSecs: 90,
			MaxOutput: 4096, MaxToolRounds: 5,
		}},
	}
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(bucketSettings))
		raw := b.Get([]byte(settingsMCP))
		if raw == nil {
			t.Fatal("settings/mcp group missing")
		}
		lower := bytes.ToLower(raw)
		if bytes.Contains(lower, []byte("token")) || bytes.Contains(lower, []byte("password")) {
			t.Fatalf("settings/mcp serialized secret material: %s", raw)
		}
		var stored model.AISettings
		if err := decode(raw, &stored); err != nil {
			return err
		}
		if stored != cfg.AI {
			t.Fatalf("stored AI settings = %+v, want %+v", stored, cfg.AI)
		}
		assistantRaw := b.Get([]byte(settingsAIAssistant))
		if assistantRaw == nil {
			t.Fatal("settings/ai-assistant group missing")
		}
		assistantLower := bytes.ToLower(assistantRaw)
		if bytes.Contains(assistantLower, []byte("apikey")) || bytes.Contains(assistantLower, []byte("api_key")) {
			t.Fatalf("settings/ai-assistant serialized secret material: %s", assistantRaw)
		}
		var storedAssistant model.AssistantSettings
		if err := decode(assistantRaw, &storedAssistant); err != nil {
			return err
		}
		if !reflect.DeepEqual(storedAssistant, cfg.Assistant) {
			t.Fatalf("stored assistant settings = %+v, want %+v", storedAssistant, cfg.Assistant)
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
	if got.AI != cfg.AI {
		t.Fatalf("reopened AI settings = %+v, want %+v", got.AI, cfg.AI)
	}
	if !reflect.DeepEqual(got.Assistant, cfg.Assistant) {
		t.Fatalf("reopened assistant settings = %+v, want %+v", got.Assistant, cfg.Assistant)
	}

	invalid := model.Settings{AI: model.AISettings{
		Enabled: true, BindHost: "", Port: 99999, AuthMode: "basic",
		PolicyMode: "junk", ApprovalTimeoutSecs: 1, AuditRetentionDays: 999,
	}}
	if err := reopened.SaveSettings(invalid); err != nil {
		t.Fatal(err)
	}
	fixed, err := reopened.Settings()
	if err != nil {
		t.Fatal(err)
	}
	def := model.DefaultAISettings()
	if fixed.AI.BindHost != def.BindHost || fixed.AI.Port != def.Port || fixed.AI.AuthMode != def.AuthMode ||
		fixed.AI.PolicyMode != def.PolicyMode || fixed.AI.ApprovalTimeoutSecs != def.ApprovalTimeoutSecs ||
		fixed.AI.AuditRetentionDays != def.AuditRetentionDays {
		t.Fatalf("invalid AI settings were not normalized: %+v", fixed.AI)
	}
	if fixed.AI.AuditEnabled {
		t.Fatal("explicit AuditEnabled=false was not preserved")
	}
}

func TestAISchemaMigrationV2ToV4(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, name := range []string{bucketMeta, bucketHosts, bucketCredentials, bucketSettings, bucketHistory, bucketTunnels, bucketSessions} {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		meta := tx.Bucket([]byte(bucketMeta))
		if err := meta.Put([]byte(metaSchemaVersion), []byte("2")); err != nil {
			return err
		}
		if err := putJSON(tx.Bucket([]byte(bucketHosts)), "h-legacy", model.Host{
			ID: "h-legacy", Name: "legacy", Addr: "10.0.0.9", Port: 22, User: "ops",
		}); err != nil {
			return err
		}
		if err := tx.Bucket([]byte(bucketCredentials)).Put([]byte("h-legacy#password"), []byte("legacy-secret")); err != nil {
			return err
		}
		if err := tx.Bucket([]byte(bucketSettings)).Put([]byte(settingsUI), []byte(`{"dark":true}`)); err != nil {
			return err
		}
		if err := putJSON(tx.Bucket([]byte(bucketTunnels)), "tunnel-legacy", model.TunnelProfile{
			ID: "tunnel-legacy", Name: "legacy", HostID: "h-legacy", Protocol: "local",
			ListenHost: "127.0.0.1", ListenPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80,
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for round := 0; round < 2; round++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open round %d: %v", round, err)
		}
		host, err := s.Host("h-legacy")
		if err != nil || host.Name != "legacy" {
			t.Fatalf("round %d legacy host = %+v, %v", round, host, err)
		}
		cred, err := s.Credential("h-legacy#password")
		if err != nil || cred != "legacy-secret" {
			t.Fatalf("round %d legacy credential = %q, %v", round, cred, err)
		}
		settings, err := s.Settings()
		if err != nil || !settings.Dark {
			t.Fatalf("round %d legacy UI settings = %+v, %v", round, settings, err)
		}
		if settings.AI != model.DefaultAISettings() {
			t.Fatalf("round %d AI defaults missing: %+v", round, settings.AI)
		}
		tunnels, err := s.Tunnels()
		if err != nil || len(tunnels) != 1 || tunnels[0].ID != "tunnel-legacy" {
			t.Fatalf("round %d tunnels = %+v, %v", round, tunnels, err)
		}
		if err := s.db.View(func(tx *bolt.Tx) error {
			if got := string(tx.Bucket([]byte(bucketMeta)).Get([]byte(metaSchemaVersion))); got != "4" {
				t.Fatalf("round %d schema = %q, want 4", round, got)
			}
			if tx.Bucket([]byte(bucketAudit)) == nil {
				t.Fatalf("round %d audit bucket missing", round)
			}
			if tx.Bucket([]byte(bucketSettings)).Get([]byte(settingsMCP)) == nil {
				t.Fatalf("round %d settings/mcp group missing", round)
			}
			if tx.Bucket([]byte(bucketSettings)).Get([]byte(settingsAIAssistant)) == nil {
				t.Fatalf("round %d settings/ai-assistant group missing", round)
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

func TestLegacyAISettingsMigratesToMCPAndAssistantGroups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacy := model.AISettings{
		Enabled: true, BindHost: "127.0.0.1", Port: 8899, AuthMode: model.AIAuthAnonymous,
		PolicyMode: model.AIPolicyReadOnly, ApprovalTimeoutSecs: 60,
		AuditEnabled: true, AuditRetentionDays: 15,
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, name := range []string{bucketMeta, bucketSettings} {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		meta := tx.Bucket([]byte(bucketMeta))
		if err := meta.Put([]byte(metaSchemaVersion), []byte("3")); err != nil {
			return err
		}
		legacyDTO := legacyAISettingsDTO{AISettings: legacy, BuiltinAssistantEnabled: true}
		raw, err := encode(legacyDTO)
		if err != nil {
			return err
		}
		return tx.Bucket([]byte(bucketSettings)).Put([]byte(settingsLegacyAI), raw)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for round := 0; round < 2; round++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("open round %d: %v", round, err)
		}
		got, err := s.Settings()
		if err != nil {
			t.Fatalf("settings round %d: %v", round, err)
		}
		if got.AI != legacy {
			t.Fatalf("round %d MCP settings = %+v, want %+v", round, got.AI, legacy)
		}
		if !got.Assistant.BuiltinAssistantEnabled || got.Assistant.ActiveProviderID != "" || len(got.Assistant.Providers) != 0 {
			t.Fatalf("round %d assistant settings = %+v", round, got.Assistant)
		}
		if err := s.db.View(func(tx *bolt.Tx) error {
			b := tx.Bucket([]byte(bucketSettings))
			if b.Get([]byte(settingsMCP)) == nil || b.Get([]byte(settingsAIAssistant)) == nil {
				t.Fatalf("round %d migrated groups missing", round)
			}
			if b.Get([]byte(settingsLegacyAI)) != nil {
				t.Fatalf("round %d legacy settings/ai group was not removed", round)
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

func TestDeleteHostCredentialsPreservesApplicationSecrets(t *testing.T) {
	s, _ := openTestStore(t)
	secrets := map[string]string{
		"mcp#server_token":              "mcp-token",
		"assistant#provider#p1#api_key": "model-key",
		"mcp#password":                  "host-mcp-password",
		"assistant#password":            "host-assistant-password",
		"other#password":                "other-host-password",
	}
	for account, value := range secrets {
		if err := s.SetCredential(account, value); err != nil {
			t.Fatalf("set %s: %v", account, err)
		}
	}
	if err := s.DeleteHostCredentials("mcp"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Credential("mcp#server_token"); err != nil || got != "mcp-token" {
		t.Fatalf("MCP token removed by host deletion: %q, %v", got, err)
	}
	if got, err := s.Credential("mcp#password"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("host mcp#password was not removed: %q, %v", got, err)
	}
	if err := s.DeleteHostCredentials("assistant"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Credential("assistant#provider#p1#api_key"); err != nil || got != "model-key" {
		t.Fatalf("assistant provider key removed by host deletion: %q, %v", got, err)
	}
	if got, err := s.Credential("assistant#password"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("host assistant#password was not removed: %q, %v", got, err)
	}
	if got, err := s.Credential("other#password"); err != nil || got != "other-host-password" {
		t.Fatalf("unrelated host credential removed: %q, %v", got, err)
	}
}

func TestAIAuditRetentionAndConcurrency(t *testing.T) {
	s, path := openTestStore(t)
	now := time.Unix(2_000_000_000, 0).UTC()
	old := model.AIAuditRecord{ID: "aud-old", At: now.Add(-40 * 24 * time.Hour), Tool: "list_hosts", Status: model.AuditStatusSuccess}
	recent := model.AIAuditRecord{ID: "aud-recent", At: now.Add(-time.Hour), Tool: "get_host", Status: model.AuditStatusSuccess}
	if err := s.PutAudit(old, 30, 100, now); err != nil {
		t.Fatal(err)
	}
	if err := s.PutAudit(recent, 30, 100, now); err != nil {
		t.Fatal(err)
	}
	records, err := s.AuditRecords(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != "aud-recent" {
		t.Fatalf("retention records = %+v", records)
	}

	for i := 0; i < 12; i++ {
		record := model.AIAuditRecord{
			ID: fmt.Sprintf("aud-%02d", i), At: now.Add(time.Duration(i) * time.Second),
			Tool: "run_remote_command", Client: "anonymous", AuthMode: model.AIAuthAnonymous,
			ArgumentsSummary: `{"command":"echo ok"}`, Status: model.AuditStatusSuccess,
		}
		if err := s.PutAudit(record, 30, 5, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	records, err = s.AuditRecords(20)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 5 || records[0].ID != "aud-11" || records[4].ID != "aud-07" {
		t.Fatalf("bounded newest records = %+v", records)
	}

	// Updating an existing row must not create a duplicate and must keep the
	// completed fields.
	updated := records[0]
	updated.Status = model.AuditStatusError
	updated.ErrorCode = "remote_timeout"
	updated.DurationMS = 30000
	if err := s.PutAudit(updated, 30, 5, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	records, _ = s.AuditRecords(20)
	if len(records) != 5 || records[0].Status != model.AuditStatusError || records[0].ErrorCode != "remote_timeout" || records[0].DurationMS != 30000 {
		t.Fatalf("upserted audit record = %+v", records)
	}

	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				record := model.AIAuditRecord{
					ID: fmt.Sprintf("aud-c-%d-%d", worker, i), At: now.Add(time.Duration(worker*100+i) * time.Second),
					Tool: "search_history", Status: model.AuditStatusSuccess,
				}
				if err := s.PutAudit(record, 30, 100, now.Add(time.Hour)); err != nil {
					t.Errorf("PutAudit: %v", err)
				}
				if _, err := s.AuditRecords(20); err != nil {
					t.Errorf("AuditRecords: %v", err)
				}
			}
		}(worker)
	}
	wg.Wait()

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	records, err = reopened.AuditRecords(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 || records[0].ID == "" {
		t.Fatalf("audit records did not persist: %+v", records)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.AuditRecords(10); !errors.Is(err, ErrClosed) {
		t.Fatalf("AuditRecords after close = %v, want ErrClosed", err)
	}
}
