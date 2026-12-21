package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"mterm/internal/domain/model"
)

func TestAIPolicyMatrix(t *testing.T) {
	cases := []struct {
		policy string
		risk   RiskLevel
		want   PolicyOutcome
	}{
		{model.AIPolicyReadOnly, RiskL0, PolicyAllow},
		{model.AIPolicyReadOnly, RiskL1, PolicyAllow},
		{model.AIPolicyReadOnly, RiskL2, PolicyDeny},
		{model.AIPolicyReadOnly, RiskL3, PolicyDeny},
		{model.AIPolicyApproval, RiskL0, PolicyAllow},
		{model.AIPolicyApproval, RiskL1, PolicyAllow},
		{model.AIPolicyApproval, RiskL2, PolicyApproval},
		{model.AIPolicyApproval, RiskL3, PolicyApproval},
		{model.AIPolicyYOLO, RiskL0, PolicyAllow},
		{model.AIPolicyYOLO, RiskL1, PolicyAllow},
		{model.AIPolicyYOLO, RiskL2, PolicyAllow},
		{model.AIPolicyYOLO, RiskL3, PolicyAllow},
		{"unknown", RiskL0, PolicyDeny},
		{model.AIPolicyYOLO, RiskLevel("L9"), PolicyDeny},
		{model.AIPolicyYOLO, "", PolicyDeny},
	}
	for _, tc := range cases {
		if got := Decide(tc.policy, tc.risk); got != tc.want {
			t.Errorf("Decide(%q, %q) = %q, want %q", tc.policy, tc.risk, got, tc.want)
		}
	}
}

func TestToolCatalogRiskAnnotationsAndHardDeniedBoundary(t *testing.T) {
	specs := Tools()
	if len(specs) != 21 {
		t.Fatalf("tool count = %d, want 21", len(specs))
	}
	names := map[string]bool{}
	for _, spec := range specs {
		if spec.Name == "" || names[spec.Name] {
			t.Fatalf("duplicate or empty tool name %q", spec.Name)
		}
		names[spec.Name] = true
		if !ValidRisk(spec.Risk) {
			t.Errorf("tool %s has unclassified risk %q", spec.Name, spec.Risk)
		}
		if spec.ReadOnly != (spec.Risk == RiskL0 || spec.Risk == RiskL1) {
			t.Errorf("tool %s readOnly=%t risk=%s", spec.Name, spec.ReadOnly, spec.Risk)
		}
		if spec.InputSchema == nil || spec.InputSchema["type"] != "object" {
			t.Errorf("tool %s missing object input schema", spec.Name)
		}
		if IsHardDenied(spec.Name) {
			t.Errorf("hard-denied tool %s is exposed", spec.Name)
		}
	}
	for _, denied := range HardDeniedTools() {
		if names[denied] {
			t.Errorf("hard-denied tool %s appears in catalog", denied)
		}
		if _, ok := Lookup(denied); ok {
			t.Errorf("Lookup(%q) accepted hard-denied tool", denied)
		}
	}
	for _, mutating := range []string{ToolRunRemoteCommand, ToolStartTunnel, ToolWriteRemoteText, ToolDeleteRemotePath, ToolSaveHost, ToolDeleteHost, ToolSaveGroup, ToolDeleteGroup} {
		spec, ok := Lookup(mutating)
		if !ok || !spec.Destructive || spec.ReadOnly || !IsMutating(spec.Risk) {
			t.Errorf("mutating tool %s spec = %+v ok=%t", mutating, spec, ok)
		}
	}
}

func TestAIAuditRedaction(t *testing.T) {
	raw := []byte(`{
		"host_id":"h1",
		"command":"curl -H 'Authorization: Bearer abc.def.ghi' 'https://user:hunter2@example.com/?token=tok123'",
		"password":"hunter2",
		"passwd":"pw-secret",
		"passphrase":"key-secret",
		"content":"-----BEGIN OPENSSH PRIVATE KEY-----\nsecret-key\n-----END OPENSSH PRIVATE KEY-----",
		"stdout":"full remote output",
		"nested":{"token":"nested-token","safe":"value"}
	}`)
	summary, truncated := RedactArguments(raw)
	if truncated {
		t.Fatalf("short arguments unexpectedly truncated: %s", summary)
	}
	for _, secret := range []string{"hunter2", "pw-secret", "key-secret", "tok123", "abc.def.ghi", "secret-key", "full remote output", "nested-token"} {
		if strings.Contains(summary, secret) {
			t.Errorf("redacted summary leaked %q: %s", secret, summary)
		}
	}
	if !strings.Contains(summary, "h1") || !strings.Contains(summary, `"safe":"value"`) {
		t.Errorf("non-secret fields were removed: %s", summary)
	}
	huge := []byte(`{"command":"` + strings.Repeat("a", 5000) + `"}`)
	summary, truncated = RedactArguments(huge)
	if !truncated || len(summary) > maxAuditArgumentsBytes+10 {
		t.Fatalf("huge arguments not bounded: len=%d truncated=%t", len(summary), truncated)
	}
}

func TestInteractiveCommandGuidance(t *testing.T) {
	rejected := []string{
		"", "sudo systemctl restart nginx", "vim /etc/hosts", "top", "htop", "less /var/log/syslog",
		"ssh root@other", "bash", "python3", "passwd", "tmux new", "docker exec -it web sh",
		"kubectl exec -it pod -- sh", "cmd\x00",
		"sudo -n vim /etc/hosts", "bash -c 'read answer'", "python3 -c 'input()'",
	}
	for _, command := range rejected {
		if reason, interactive := InteractiveCommandReason(command); !interactive || reason == "" {
			t.Errorf("command %q accepted as non-interactive", command)
		}
	}
	allowed := []string{
		"ls -la /srv", "systemctl status nginx", "sudo -n systemctl restart nginx",
		"sudo -n -u deploy systemctl status nginx", "bash -c 'echo ok'", "bash -lc 'echo ok'",
		"python3 -c 'print(1)'", "docker ps", "kubectl get pods",
	}
	for _, command := range allowed {
		if reason, interactive := InteractiveCommandReason(command); interactive {
			t.Errorf("command %q rejected: %s", command, reason)
		}
	}
}

func TestRemotePathTraversalAndDeleteSafety(t *testing.T) {
	valid := []string{"/var/log/app.log", "~/notes/todo.txt", "relative/file.txt", "~"}
	for _, raw := range valid {
		if _, err := ValidateRemotePath(raw, false); err != nil {
			t.Errorf("ValidateRemotePath(%q) = %v", raw, err)
		}
	}
	if got, err := ValidateRemotePath("", true); err != nil || got != "." {
		t.Errorf("empty allowed path = %q, %v", got, err)
	}
	unsafe := []string{"../secret", "/etc/../passwd", "a/../../b", "~root/.ssh", "bad\npath", "bad\x00path", ""}
	for _, raw := range unsafe {
		if _, err := ValidateRemotePath(raw, false); err == nil {
			t.Errorf("ValidateRemotePath(%q) accepted unsafe path", raw)
		}
	}
	for _, raw := range []string{"/", ".", "~", "/a/.."} {
		if _, err := ValidateRemoteDeletePath(raw); err == nil {
			t.Errorf("ValidateRemoteDeletePath(%q) accepted unsafe delete", raw)
		}
	}
	if got := ExpandRemoteHome("/home/ops", "~/file.txt"); got != "/home/ops/file.txt" {
		t.Fatalf("ExpandRemoteHome = %q", got)
	}
}

func TestToolResultJSONShape(t *testing.T) {
	result := ErrorResult("req_1", ErrCodeApprovalDenied, "denied", ResultMeta{DurationMS: 7})
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"ok":false`) || !strings.Contains(string(raw), `"request_id":"req_1"`) ||
		!strings.Contains(string(raw), `"error":{"code":"approval_denied"`) || !strings.Contains(string(raw), `"data":null`) {
		t.Fatalf("unexpected result JSON: %s", raw)
	}
}
