package plugin

import (
	"encoding/json"
	"strings"
	"testing"
)

func testManifest() Manifest {
	return Manifest{
		SchemaVersion: SchemaVersion,
		APIVersion:    APIVersion,
		ID:            "com.example.demo",
		Name:          "Demo Plugin",
		Version:       "1.2.3",
		Publisher:     "Example Studio",
		Description:   "A demo plugin",
		Target:        "linux-amd64",
		Runtime:       RuntimeSpec{Binary: "bin/demo", Activation: ActivationLazy},
		Permissions:   []string{PermissionHostsRead, PermissionStorageSelf},
		Entries: []Entry{{
			ID: "demo", Location: EntrySessionToolbar, Label: "Demo", Icon: "assets/demo.svg",
			Surface: SurfaceSessionDock, Scope: ScopeApplication,
		}},
		Config: &ConfigSpec{Schema: "config.schema.json"},
		Update: UpdateSpec{APIVersion: UpdateAPIVersion, Provider: "https-json", URL: "https://plugins.example.com/index.json", Channel: "stable"},
	}
}

func TestPluginManifestValidateAndLimits(t *testing.T) {
	valid := testManifest()
	if err := ValidateManifest(valid, "linux-amd64"); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	raw, _ := json.Marshal(valid)
	var object map[string]any
	_ = json.Unmarshal(raw, &object)
	object["futureField"] = map[string]any{"nested": true}
	future, _ := json.Marshal(object)
	if decoded, err := DecodeManifest(future); err != nil || decoded.ID != valid.ID {
		t.Fatalf("unknown field must be ignored: %+v, %v", decoded, err)
	}
	if _, err := DecodeManifest([]byte(strings.Repeat("x", MaxManifestBytes+1))); err == nil {
		t.Fatal("oversized manifest accepted")
	}
	bad := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"schema", func(m *Manifest) { m.SchemaVersion = 2 }},
		{"api", func(m *Manifest) { m.APIVersion = "mterm.plugin/v2" }},
		{"id", func(m *Manifest) { m.ID = "UPPER" }},
		{"name-empty", func(m *Manifest) { m.Name = " " }},
		{"name-long", func(m *Manifest) { m.Name = strings.Repeat("a", MaxNameRunes+1) }},
		{"publisher-control", func(m *Manifest) { m.Publisher = "bad\x00name" }},
		{"description-long", func(m *Manifest) { m.Description = strings.Repeat("a", MaxDescriptionRunes+1) }},
		{"version", func(m *Manifest) { m.Version = "1.2" }},
		{"target", func(m *Manifest) { m.Target = "solaris-sparc" }},
		{"target-mismatch", func(m *Manifest) { m.Target = "windows-amd64" }},
		{"binary-outside-bin", func(m *Manifest) { m.Runtime.Binary = "demo" }},
		{"binary-long", func(m *Manifest) { m.Runtime.Binary = "bin/" + strings.Repeat("a", MaxBinaryPathBytes) }},
		{"config-path", func(m *Manifest) { m.Config = &ConfigSpec{Schema: "../config.json"} }},
		{"homepage", func(m *Manifest) { m.Homepage = "javascript:alert(1)" }},
		{"resources", func(m *Manifest) { m.Resources.MaxInflight = 100 }},
		{"too-many-entries", func(m *Manifest) {
			for i := 0; i <= MaxEntries; i++ {
				m.Entries = append(m.Entries, Entry{ID: string(rune('a' + i)), Location: EntrySessionToolbar, Label: "x", Surface: SurfaceSessionDock, Scope: ScopeApplication})
			}
		}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			m := testManifest()
			tc.mutate(&m)
			if err := ValidateManifest(m, "linux-amd64"); err == nil {
				t.Fatalf("invalid manifest %s accepted: %+v", tc.name, m)
			}
		})
	}
}

func TestPluginManifestRejectsUnknownEnumsAndPaths(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{"activation", func(m *Manifest) { m.Runtime.Activation = "eager" }},
		{"permission", func(m *Manifest) { m.Permissions = []string{"root:all"} }},
		{"entry-location", func(m *Manifest) { m.Entries[0].Location = "global.toolbar" }},
		{"entry-surface", func(m *Manifest) { m.Entries[0].Surface = "native-webview" }},
		{"entry-scope", func(m *Manifest) { m.Entries[0].Scope = "all-users" }},
		{"entry-icon-ext", func(m *Manifest) { m.Entries[0].Icon = "assets/icon.exe" }},
		{"entry-icon-traversal", func(m *Manifest) { m.Entries[0].Icon = "assets/../secret.svg" }},
		{"binary-traversal", func(m *Manifest) { m.Runtime.Binary = "bin/../demo" }},
		{"binary-drive", func(m *Manifest) { m.Runtime.Binary = "bin/C:demo" }},
		{"duplicate-entry", func(m *Manifest) { m.Entries = append(m.Entries, m.Entries[0]) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := testManifest()
			tc.mutate(&m)
			if err := ValidateManifest(m, "linux-amd64"); err == nil {
				t.Fatalf("invalid manifest accepted: %+v", m)
			}
		})
	}
}

func TestPluginManifestRequiresUpdateContract(t *testing.T) {
	invalid := []UpdateSpec{
		{},
		{APIVersion: "v2", Provider: "https-json", URL: "https://example.com/i.json", Channel: "stable"},
		{APIVersion: UpdateAPIVersion, Provider: "missing", URL: "https://example.com/i.json", Channel: "stable"},
		{APIVersion: UpdateAPIVersion, Provider: "https-json", URL: "http://example.com/i.json", Channel: "stable"},
		{APIVersion: UpdateAPIVersion, Provider: "https-json", URL: "https://user:pass@example.com/i.json", Channel: "stable"},
		{APIVersion: UpdateAPIVersion, Provider: "https-json", URL: "https://example.com/i.json?token=x", Channel: "stable"},
		{APIVersion: UpdateAPIVersion, Provider: "github-release", GitHub: "bad", TagPrefix: "v", Channel: "stable"},
		{APIVersion: UpdateAPIVersion, Provider: "github-release", GitHub: "owner/repo", Channel: "stable"},
		{APIVersion: UpdateAPIVersion, Provider: "local-directory", Channel: "stable"},
		{APIVersion: UpdateAPIVersion, Provider: "https-json", URL: "https://example.com/i.json", Channel: "nightly"},
	}
	for i, spec := range invalid {
		m := testManifest()
		m.Update = spec
		if err := ValidateManifest(m, "linux-amd64"); err == nil {
			t.Fatalf("invalid update spec %d accepted: %+v", i, spec)
		}
	}
	for _, provider := range []string{"plugin-callback", "local-directory"} {
		m := testManifest()
		m.Update = UpdateSpec{APIVersion: UpdateAPIVersion, Provider: provider, Channel: "stable", URL: "/tmp/plugins"}
		if provider == "plugin-callback" {
			m.Update.URL = ""
		}
		if err := ValidateManifest(m, "linux-amd64"); err != nil {
			t.Fatalf("provider %s rejected: %v", provider, err)
		}
	}
}

func TestPluginSemVerAndCandidateSelection(t *testing.T) {
	if CompareVersions("1.0.0", "1.0.0-beta.2") <= 0 || CompareVersions("1.0.0-beta.11", "1.0.0-beta.2") <= 0 {
		t.Fatal("SemVer precedence incorrect")
	}
	for _, bad := range []string{"", "1.2", "01.2.3", "1.2.3-", "1.2.3-01", "1.2.3+", "v"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Fatalf("invalid SemVer %q accepted", bad)
		}
	}
	candidates := []UpdateCandidate{
		{PluginID: "com.example.demo", Version: "1.3.0", Channel: "stable", APIVersion: APIVersion, Target: "linux-amd64", Size: 1, SHA256: strings.Repeat("a", 64)},
		{PluginID: "com.example.demo", Version: "1.2.0", Channel: "stable", APIVersion: APIVersion, Target: "linux-amd64", Size: 1, SHA256: strings.Repeat("b", 64)},
		{PluginID: "com.example.demo", Version: "2.0.0", Channel: "beta", APIVersion: APIVersion, Target: "linux-amd64", Size: 1, SHA256: strings.Repeat("c", 64)},
		{PluginID: "com.example.demo", Version: "1.5.0", Channel: "stable", APIVersion: APIVersion, Target: "windows-amd64", Size: 1, SHA256: strings.Repeat("d", 64)},
		{PluginID: "com.example.demo", Version: "1.6.0", Channel: "stable", APIVersion: "mterm.plugin/v2", Target: "linux-amd64", Size: 1, SHA256: strings.Repeat("e", 64)},
		{PluginID: "com.example.demo", Version: "1.7.0", Channel: "stable", APIVersion: APIVersion, Target: "linux-amd64", MinHostVersion: "9.0.0", Size: 1, SHA256: strings.Repeat("f", 64)},
		{PluginID: "com.example.demo", Version: "1.4.0", Channel: "stable", APIVersion: APIVersion, Target: "linux-amd64", Size: 1, SHA256: strings.Repeat("1", 64)},
		{PluginID: "com.example.demo", Version: "1.2.4", Channel: "stable", APIVersion: APIVersion, Target: "linux-amd64", Size: 1, SHA256: strings.Repeat("2", 64)},
		{PluginID: "com.example.demo", Version: "1.2.5", Channel: "stable", APIVersion: APIVersion, Target: "linux-amd64", Size: 1, SHA256: strings.Repeat("3", 64)},
	}
	got := FilterCandidates("com.example.demo", "1.2.3", "linux-amd64", "1.0.0", "stable", "1.2.5", candidates)
	if len(got) == 0 || got[0].Version != "1.4.0" {
		t.Fatalf("filtered candidates = %+v, want 1.4.0 first", got)
	}
	for _, candidate := range got {
		if candidate.Version == "1.2.5" || candidate.Version == "2.0.0" || candidate.Version == "1.5.0" || candidate.Version == "1.6.0" || candidate.Version == "1.7.0" {
			t.Fatalf("unexpected candidate survived filter: %+v", candidate)
		}
	}
}

func TestPluginPermissionCatalog(t *testing.T) {
	required := []string{
		PermissionHostsRead, PermissionSessionContext, PermissionSessionSystemRead, PermissionSessionK8sRead,
		PermissionSessionTerminalInsert,
		PermissionSSHExecute, PermissionSFTPWrite, PermissionTunnelsManage, PermissionSecretsSelf,
		PermissionClipboardWrite, PermissionLinksOpen,
	}
	for _, name := range required {
		info, ok := PermissionInfoByName(name)
		if !ok || info.Title == "" || info.Description == "" || info.Risk == "" {
			t.Fatalf("permission %s missing catalog metadata: %+v", name, info)
		}
	}
	normalized, err := NormalizePermissions([]string{PermissionStorageSelf, PermissionHostsRead, PermissionStorageSelf})
	if err != nil || len(normalized) != 2 || normalized[0] != PermissionHostsRead {
		t.Fatalf("normalize = %v, %v", normalized, err)
	}
	if _, err := NormalizePermissions([]string{"*"}); err == nil {
		t.Fatal("wildcard permission accepted")
	}
}

func TestPluginConfigSchemaForm(t *testing.T) {
	schema := []byte(`{
      "type":"object","additionalProperties":false,"required":["path","refresh"],
      "properties":{
        "path":{"type":"string","title":"Kubeconfig","minLength":1,"maxLength":512,"default":"/home/user/.kube/config"},
        "refresh":{"type":"integer","title":"Refresh","minimum":5,"maximum":120,"default":15},
        "mode":{"type":"string","enum":["default","all"]}
      }
    }`)
	fields, err := ConfigFields(schema)
	if err != nil || len(fields) != 3 {
		t.Fatalf("fields = %+v, %v", fields, err)
	}
	defaults, err := ConfigDefaults(schema)
	if err != nil || !strings.Contains(string(defaults), "/home/user/.kube/config") {
		t.Fatalf("defaults = %s, %v", defaults, err)
	}
	if err := ValidateConfig(schema, []byte(`{"path":"/tmp/kubeconfig","refresh":15,"mode":"all"}`)); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, invalid := range []string{
		`{"path":"/tmp/k","refresh":15,"unknown":true}`,
		`{"path":"","refresh":15}`,
		`{"path":"/tmp/k","refresh":1}`,
		`{"path":"/tmp/k","refresh":"15"}`,
		`{"path":"/tmp/k","refresh":15,"mode":"bad"}`,
		`{"path":"/tmp/k","refresh":15,"extra":"\u0000"}`,
	} {
		if err := ValidateConfig(schema, []byte(invalid)); err == nil {
			t.Fatalf("invalid config accepted: %s", invalid)
		}
	}
	for _, invalidSchema := range []string{
		`{"type":"object","properties":{"x":{"type":"string"}}}`,
		`{"type":"object","additionalProperties":false,"required":["missing"],"properties":{"x":{"type":"string"}}}`,
		`{"type":"object","additionalProperties":false,"properties":{"x":{"type":"string","minLength":5,"maxLength":3}}}`,
		`{"type":"object","additionalProperties":false,"properties":{"x":{"type":"integer","default":"bad"}}}`,
	} {
		if _, err := ConfigFields([]byte(invalidSchema)); err == nil {
			t.Fatalf("invalid config schema accepted: %s", invalidSchema)
		}
	}
}

func TestPluginTrustLabels(t *testing.T) {
	want := map[TrustLevel]string{
		TrustOfficial: "内置官方", TrustOfficialMarket: "官方市场",
		TrustThirdPartyVerified: "第三方已验证", TrustThirdParty: "第三方自签名",
	}
	for level, label := range want {
		if got := level.Label(); got != label {
			t.Fatalf("%s label = %q, want %q", level, got, label)
		}
	}
}

func TestPluginPublisherFingerprint(t *testing.T) {
	a := PublisherFingerprint("key-a")
	if !strings.HasPrefix(a, "sha256:") || a != PublisherFingerprint(" key-a ") || a == PublisherFingerprint("key-b") {
		t.Fatalf("fingerprint unstable: %s", a)
	}
}
