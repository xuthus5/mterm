package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizeAISettingsDefaultsAndInvalidValues(t *testing.T) {
	def := DefaultAISettings()
	if def.Enabled || def.BindHost != "127.0.0.1" || def.Port != 8765 ||
		def.AuthMode != AIAuthBearer || def.PolicyMode != AIPolicyApproval ||
		def.ApprovalTimeoutSecs != 120 || !def.AuditEnabled || def.AuditRetentionDays != 30 {
		t.Fatalf("default AI settings = %+v", def)
	}
	invalid := AISettings{
		BindHost: "", Port: 70000, AuthMode: "cookie", PolicyMode: "anything",
		ApprovalTimeoutSecs: 2, AuditRetentionDays: 999, AuditEnabled: false,
	}
	fixed, warnings := NormalizeAISettings(invalid)
	if fixed.BindHost != def.BindHost || fixed.Port != def.Port || fixed.AuthMode != def.AuthMode || fixed.PolicyMode != def.PolicyMode ||
		fixed.ApprovalTimeoutSecs != def.ApprovalTimeoutSecs || fixed.AuditRetentionDays != def.AuditRetentionDays {
		t.Fatalf("normalized AI settings = %+v", fixed)
	}
	if fixed.AuditEnabled {
		t.Fatal("explicit AuditEnabled=false was overwritten")
	}
	if len(warnings) == 0 {
		t.Fatal("expected normalization warnings")
	}
	nonLoopback := AISettings{BindHost: "0.0.0.0", Port: 8765}
	kept, _ := NormalizeAISettings(nonLoopback)
	if kept.BindHost != "0.0.0.0" {
		t.Fatalf("normalization silently switched non-loopback host to %q", kept.BindHost)
	}
	if IsLoopbackBindHost("0.0.0.0") || IsLoopbackBindHost("192.168.1.10") || !IsLoopbackBindHost("127.0.0.1") || !IsLoopbackBindHost("::1") {
		t.Fatal("loopback classification is incorrect")
	}
}

func TestDefaultAISettingsSerializationContainsNoToken(t *testing.T) {
	raw, err := json.Marshal(DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "token") {
		t.Fatalf("default settings JSON contains token field: %s", raw)
	}
	if !strings.Contains(string(raw), `"ai"`) || !strings.Contains(string(raw), `"auditEnabled":true`) {
		t.Fatalf("AI settings missing from serialized defaults: %s", raw)
	}
}

func TestAssistantSettingsDefaultsAndProtocols(t *testing.T) {
	cases := []struct {
		protocol string
		baseURL  string
	}{
		{AssistantProtocolOpenAIChat, DefaultAssistantBaseURLOpenAI},
		{AssistantProtocolOpenAIResponses, DefaultAssistantBaseURLOpenAI},
		{AssistantProtocolAnthropic, DefaultAssistantBaseURLAnthropic},
		{AssistantProtocolGemini, DefaultAssistantBaseURLGemini},
	}
	for _, tc := range cases {
		def := DefaultAssistantProviderProfile(tc.protocol)
		if def.Protocol != tc.protocol || def.BaseURL != tc.baseURL ||
			!AssistantStreamingEnabled(def) || def.TimeoutSecs != DefaultAssistantTimeoutSecs ||
			def.MaxOutput != DefaultAssistantMaxOutput || def.MaxToolRounds != DefaultAssistantMaxToolRounds {
			t.Fatalf("default profile %s = %+v", tc.protocol, def)
		}
	}
	disabled := AssistantProviderProfile{Streaming: AssistantBoolPtr(false)}
	if AssistantStreamingEnabled(disabled) {
		t.Fatal("explicit streaming=false was not preserved")
	}
}

func TestAssistantSettingsNormalizeAndValidate(t *testing.T) {
	in := AssistantSettings{
		ActiveProviderID: "missing",
		Providers: []AssistantProviderProfile{
			{ID: "bad id", Name: "", Protocol: "bogus", BaseURL: "http://remote.example/v1", Model: "m",
				TimeoutSecs: 1, MaxOutput: 1, MaxToolRounds: 99, Streaming: AssistantBoolPtr(false)},
			{ID: "dup", Name: "one", Protocol: AssistantProtocolGemini, BaseURL: "http://127.0.0.1:8080/v1beta",
				Model: "gemini", TimeoutSecs: 30, MaxOutput: 1024, MaxToolRounds: 3},
			{ID: "dup", Name: "two", Protocol: AssistantProtocolAnthropic, BaseURL: "",
				Model: "claude", TimeoutSecs: 30, MaxOutput: 1024, MaxToolRounds: 3},
		},
	}
	fixed, warnings := NormalizeAssistantSettings(in)
	if len(warnings) == 0 {
		t.Fatal("expected normalization warnings")
	}
	if len(fixed.Providers) != 3 {
		t.Fatalf("normalized providers = %+v", fixed.Providers)
	}
	seen := map[string]bool{}
	for _, provider := range fixed.Providers {
		if provider.ID == "" || seen[provider.ID] {
			t.Fatalf("provider IDs are not unique: %+v", fixed.Providers)
		}
		seen[provider.ID] = true
		if err := ValidateAssistantProviderProfile(provider); err != nil {
			t.Fatalf("normalized provider invalid: %+v: %v", provider, err)
		}
	}
	first := fixed.Providers[0]
	if first.ID != "provider-1" || first.Protocol != AssistantProtocolOpenAIChat ||
		first.BaseURL != DefaultAssistantBaseURLOpenAI || first.TimeoutSecs != DefaultAssistantTimeoutSecs ||
		first.MaxOutput != DefaultAssistantMaxOutput || first.MaxToolRounds != DefaultAssistantMaxToolRounds ||
		AssistantStreamingEnabled(first) {
		t.Fatalf("normalized first provider = %+v", first)
	}
	if fixed.Providers[1].BaseURL != "http://127.0.0.1:8080/v1beta" {
		t.Fatalf("loopback HTTP base URL was not preserved: %+v", fixed.Providers[1])
	}
	if fixed.Providers[2].BaseURL != DefaultAssistantBaseURLAnthropic {
		t.Fatalf("empty Anthropic base URL not defaulted: %+v", fixed.Providers[2])
	}
	if fixed.ActiveProviderID != first.ID {
		t.Fatalf("invalid active provider not repaired: %q", fixed.ActiveProviderID)
	}

	valid := DefaultAssistantProviderProfile(AssistantProtocolAnthropic)
	valid.ID = "p1"
	valid.Name = "Primary"
	valid.Model = "claude"
	if err := ValidateAssistantProviderProfile(valid); err != nil {
		t.Fatalf("valid provider rejected: %v", err)
	}
	remoteHTTP := valid
	remoteHTTP.BaseURL = "http://models.example:11434/v1"
	if err := ValidateAssistantProviderProfile(remoteHTTP); err == nil {
		t.Fatal("remote HTTP provider was accepted without explicit opt-in")
	}
	remoteHTTP.AllowInsecureHTTP = true
	if err := ValidateAssistantProviderProfile(remoteHTTP); err != nil {
		t.Fatalf("explicitly allowed remote HTTP provider rejected: %v", err)
	}
	normalized, warnings := NormalizeAssistantSettings(AssistantSettings{
		ActiveProviderID: remoteHTTP.ID,
		Providers:        []AssistantProviderProfile{remoteHTTP},
	})
	if len(warnings) != 0 || !normalized.Providers[0].AllowInsecureHTTP ||
		normalized.Providers[0].BaseURL != remoteHTTP.BaseURL {
		t.Fatalf("normalized insecure provider = %+v, warnings=%v", normalized, warnings)
	}
	for _, raw := range []string{"ftp://models.example/v1", "https://user:pass@models.example/v1", "models.example/v1"} {
		if err := ValidateAssistantModelBaseURL(raw, true); err == nil {
			t.Errorf("insecure opt-in accepted invalid base URL %q", raw)
		}
	}
	invalidCases := []AssistantProviderProfile{
		func() AssistantProviderProfile { p := valid; p.ID = ""; return p }(),
		func() AssistantProviderProfile { p := valid; p.ID = "bad id"; return p }(),
		func() AssistantProviderProfile { p := valid; p.Name = ""; return p }(),
		func() AssistantProviderProfile { p := valid; p.Protocol = "bogus"; return p }(),
		func() AssistantProviderProfile { p := valid; p.BaseURL = "http://remote.example"; return p }(),
		func() AssistantProviderProfile { p := valid; p.Model = ""; return p }(),
		func() AssistantProviderProfile { p := valid; p.TimeoutSecs = 1; return p }(),
		func() AssistantProviderProfile { p := valid; p.MaxOutput = 1; return p }(),
		func() AssistantProviderProfile { p := valid; p.MaxToolRounds = 99; return p }(),
	}
	for i, profile := range invalidCases {
		if err := ValidateAssistantProviderProfile(profile); err == nil {
			t.Errorf("invalid provider case %d accepted: %+v", i, profile)
		}
	}
}
