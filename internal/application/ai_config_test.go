package application_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
)

func TestMCPServerStartStopAndPortConflict(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	status := f.ai.Status()
	if !status.Running || status.State != "running" || status.Endpoint != "http://127.0.0.1:8765/mcp" {
		t.Fatalf("running status = %+v", status)
	}
	f.saveAI(func(cfg *model.AISettings) { cfg.Enabled = false })
	status = f.ai.Status()
	if status.Running || status.State != "stopped" || status.Error != "" {
		t.Fatalf("disabled status = %+v", status)
	}

	f.runtime.SetStartError(errors.New("listen tcp 127.0.0.1:8765: bind: address already in use"))
	f.saveAI(func(cfg *model.AISettings) { cfg.Enabled = true })
	status = f.ai.Status()
	if status.Running || status.State != "error" || !strings.Contains(status.Error, "address already in use") {
		t.Fatalf("port conflict status = %+v", status)
	}
	configs := f.runtime.Configs()
	if len(configs) == 0 || configs[len(configs)-1].Port != 8765 {
		t.Fatalf("server silently switched ports: %+v", configs)
	}
	if got := f.ai.CurrentConfig().Port; got != 8765 {
		t.Fatalf("persisted port = %d, want 8765", got)
	}

	f.runtime.SetStartError(nil)
	beforeStarts, _ := f.runtime.Counts()
	f.saveAI(func(cfg *model.AISettings) {
		cfg.BindHost = "192.168.1.25"
		cfg.Port = 9999
	})
	status = f.ai.Status()
	if status.Running || status.State != "error" || !strings.Contains(status.Error, "回环") {
		t.Fatalf("non-loopback status = %+v", status)
	}
	afterStarts, _ := f.runtime.Counts()
	if afterStarts != beforeStarts {
		t.Fatal("non-loopback address was passed to the listener instead of being rejected")
	}
}

func TestMCPAuthModeAndTokenRotation(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	token, err := f.ai.EnsureToken()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) < 32 {
		t.Fatalf("token does not carry 256 bits: len=%d err=%v", len(decoded), err)
	}
	if got := f.keyring.Values["mterm/mcp#server_token"]; got != "" {
		t.Fatalf("MCP token was written to the OS keyring: %q", got)
	}
	if stored, err := f.services.Credentials.Get("mcp#server_token"); err != nil || stored != token {
		t.Fatalf("bbolt MCP token = %q, %v", stored, err)
	}
	if id, ok := f.ai.AuthenticateBearer(token); !ok || !strings.HasPrefix(id, "bearer:") {
		t.Fatalf("AuthenticateBearer valid token = %q, %t", id, ok)
	}
	if _, ok := f.ai.AuthenticateBearer(token + "x"); ok {
		t.Fatal("wrong token authenticated")
	}
	if _, ok := f.ai.AuthenticateBearer(""); ok {
		t.Fatal("empty token authenticated")
	}
	settingsJSON, _ := json.Marshal(f.ai.CurrentConfig())
	if strings.Contains(string(settingsJSON), token) {
		t.Fatal("token serialized into AI settings")
	}

	f.ai.Policy().AllowSession("bearer:test", "conn", "run_remote_command", "host:h1", "{}")
	if f.ai.Policy().GrantCount() != 1 {
		t.Fatal("test grant not stored")
	}
	if err := f.ai.RotateToken(); err != nil {
		t.Fatal(err)
	}
	newToken, err := f.ai.EnsureToken()
	if err != nil {
		t.Fatal(err)
	}
	if newToken == token {
		t.Fatal("token rotation returned the same token")
	}
	if _, ok := f.ai.AuthenticateBearer(token); ok {
		t.Fatal("old token still authenticates after rotation")
	}
	if _, ok := f.ai.AuthenticateBearer(newToken); !ok {
		t.Fatal("new token does not authenticate")
	}
	if f.ai.Policy().GrantCount() != 0 {
		t.Fatalf("session grants survived token rotation: %d", f.ai.Policy().GrantCount())
	}
	records := f.records()
	found := false
	for _, record := range records {
		if record.Tool == "settings.ai" && strings.Contains(record.ArgumentsSummary, "token_rotated=true") {
			found = true
			if strings.Contains(record.ArgumentsSummary, token) || strings.Contains(record.ArgumentsSummary, newToken) {
				t.Fatalf("audit leaked token: %+v", record)
			}
		}
	}
	if !found {
		t.Fatalf("token rotation audit missing: %+v", records)
	}

	f.saveAI(func(cfg *model.AISettings) { cfg.AuthMode = model.AIAuthAnonymous })
	if f.ai.Status().AuthMode != model.AIAuthAnonymous {
		t.Fatalf("auth mode did not hot-update: %+v", f.ai.Status())
	}
}

func TestAnonymousRequiresLoopback(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) {
		cfg.AuthMode = model.AIAuthAnonymous
		cfg.BindHost = "127.0.0.1"
	})
	if status := f.ai.Status(); !status.Running || status.AuthMode != model.AIAuthAnonymous {
		t.Fatalf("loopback anonymous status = %+v", status)
	}
	f.saveAI(func(cfg *model.AISettings) { cfg.BindHost = "0.0.0.0" })
	status := f.ai.Status()
	if status.Running || status.State != "error" || !strings.Contains(status.Error, "回环") {
		t.Fatalf("anonymous non-loopback status = %+v", status)
	}
}

func TestMCPTokenAutoProvisionStoresOnlyInBbolt(t *testing.T) {
	f := newAITestFixture(t)
	f.keyring.AvailableFlag = false
	f.enableAI(nil)
	token, err := f.ai.EnsureToken()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) < 32 {
		t.Fatalf("fallback token entropy invalid: %d bytes, %v", len(decoded), err)
	}
	stored, err := f.services.Credentials.Get("mcp#server_token")
	if err != nil || stored != token {
		t.Fatalf("credentials fallback token = %q, %v", stored, err)
	}
	status := f.ai.Status()
	if status.TokenStorage != application.MCPTokenStorageCredentials || status.TokenMasked == "" {
		t.Fatalf("token status = %+v", status)
	}

	// A fresh service using the same repositories must reuse the persisted
	// fallback token across restart.
	services2 := application.NewServices(application.ServicesDeps{
		Hosts: f.store, Groups: f.store, Identities: f.store, Settings: f.store, Sessions: f.store,
		History: f.store, Macros: f.store, Tunnels: f.store, Credentials: f.store, Imports: f.store,
		Audit: f.store, Keyring: f.keyring, KeyFiles: fakes.NewKeyFiles(), SSH: f.ssh,
		SFTP: f.sftp, Tunnel: f.tunnelPort, RemoteExec: f.exec, HostKeyStore: f.hostKeys,
	})
	defer services2.AI.Close()
	restarted, err := services2.AI.EnsureToken()
	if err != nil || restarted != token {
		t.Fatalf("restarted token = %q, %v; want persisted fallback token", restarted, err)
	}

	// Rotation must keep writing to bbolt even when an OS keyring exists.
	f.keyring.AvailableFlag = true
	f.keyring.SetErr = errors.New("keyring locked")
	if err := f.ai.RotateToken(); err != nil {
		t.Fatalf("rotation with unrelated failing keyring: %v", err)
	}
	rotated, _ := f.ai.EnsureToken()
	storedRotated, err := f.services.Credentials.Get("mcp#server_token")
	if err != nil || storedRotated != rotated || rotated == token {
		t.Fatalf("rotated bbolt token = %q, %v (old=%q new=%q)", storedRotated, err, token, rotated)
	}
	if got := f.keyring.Values["mterm/mcp#server_token"]; got != "" {
		t.Fatalf("rotated MCP token was written to the OS keyring: %q", got)
	}
}

func TestMCPAutoStartAndLiveReload(t *testing.T) {
	f := newAITestFixture(t)
	cfg := model.DefaultSettings()
	cfg.AI = model.DefaultAISettings()
	cfg.AI.Enabled = true
	cfg.AI.Port = 8765
	if err := f.store.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	// Direct repository writes do not notify the service, simulating a fresh
	// process start with Enabled=true persisted.
	if f.runtime.Status().Running {
		t.Fatal("server auto-started before AutoStart")
	}
	f.runtime.SetStartError(errors.New("port busy"))
	if err := f.ai.AutoStart(context.Background()); err == nil {
		t.Fatal("AutoStart ignored bind failure")
	}
	if status := f.ai.Status(); status.Running || status.State != "error" {
		t.Fatalf("failed AutoStart status = %+v", status)
	}
	f.runtime.SetStartError(nil)
	if err := f.ai.AutoStart(context.Background()); err != nil {
		t.Fatalf("AutoStart retry: %v", err)
	}
	status := f.ai.Status()
	if !status.Running || status.Endpoint != "http://127.0.0.1:8765/mcp" {
		t.Fatalf("AutoStart status = %+v", status)
	}
	startBefore, stopBefore := f.runtime.Counts()

	f.saveAI(func(cfg *model.AISettings) {
		cfg.AuthMode = model.AIAuthAnonymous
		cfg.PolicyMode = model.AIPolicyYOLO
		cfg.ApprovalTimeoutSecs = 45
		cfg.AuditRetentionDays = 60
	})
	startAfter, stopAfter := f.runtime.Counts()
	if startAfter != startBefore || stopAfter != stopBefore {
		t.Fatalf("hot reload rebuilt listener: start %d->%d stop %d->%d", startBefore, startAfter, stopBefore, stopAfter)
	}
	status = f.ai.Status()
	if !status.Running || status.AuthMode != model.AIAuthAnonymous || status.PolicyMode != model.AIPolicyYOLO {
		t.Fatalf("hot reload status = %+v", status)
	}
	if timeout := f.ai.CurrentConfig().ApprovalTimeoutSecs; timeout != 45 {
		t.Fatalf("approval timeout not applied immediately: %d", timeout)
	}

	f.saveAI(func(cfg *model.AISettings) { cfg.Port = 8766 })
	status = f.ai.Status()
	if !status.Running || status.Endpoint != "http://127.0.0.1:8766/mcp" {
		t.Fatalf("port change status = %+v", status)
	}
	startAfter, stopAfter = f.runtime.Counts()
	if startAfter != startBefore+1 || stopAfter != stopBefore+1 {
		t.Fatalf("port change counts start=%d stop=%d", startAfter, stopAfter)
	}
}

func TestAISettingsChangeAudit(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	token, _ := f.ai.EnsureToken()
	f.saveAI(func(cfg *model.AISettings) {
		cfg.AuthMode = model.AIAuthAnonymous
		cfg.PolicyMode = model.AIPolicyYOLO
		cfg.ApprovalTimeoutSecs = 45
		cfg.AuditRetentionDays = 60
		cfg.AuditEnabled = false
	})
	if err := f.ai.RotateToken(); err != nil {
		t.Fatal(err)
	}
	f.ai.RecordHighRiskConfirmation("anonymous_yolo", true)
	f.ai.RecordHighRiskConfirmation("yolo", false)
	records := f.records()
	var configSummary string
	var rotatedSummary string
	confirmResults := map[string]bool{}
	for _, record := range records {
		raw, _ := json.Marshal(record)
		if bytes.Contains(raw, []byte(token)) {
			t.Fatalf("audit record leaked token: %s", raw)
		}
		if record.Tool == "settings.ai" {
			if strings.Contains(record.ArgumentsSummary, "auth_mode=anonymous") &&
				strings.Contains(record.ArgumentsSummary, "policy_mode=yolo") {
				configSummary = record.ArgumentsSummary
			}
			if strings.Contains(record.ArgumentsSummary, "token_rotated=true") {
				rotatedSummary = record.ArgumentsSummary
			}
		}
		if record.Tool == "settings.ai.confirm" {
			for _, result := range []string{"confirmed", "cancelled"} {
				if strings.Contains(record.ArgumentsSummary, "result="+result) {
					confirmResults[result] = true
				}
			}
		}
	}
	for _, expected := range []string{"auth_mode=anonymous", "policy_mode=yolo", "approval_timeout=45", "audit_enabled=false", "audit_retention=60"} {
		if !strings.Contains(configSummary, expected) {
			t.Fatalf("config audit summary missing %q: %q", expected, configSummary)
		}
	}
	if rotatedSummary == "" {
		t.Fatal("token rotation change audit missing")
	}
	if !confirmResults["confirmed"] || !confirmResults["cancelled"] {
		t.Fatalf("high-risk confirmation results missing: %+v", confirmResults)
	}
}
