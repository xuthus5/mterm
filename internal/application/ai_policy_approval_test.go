package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

func TestAIPolicyApplyAndYOLOConfirmation(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyReadOnly })
	f.seedHost()
	if res := f.call(ai.ToolListHosts, map[string]any{}); !res.OK {
		t.Fatalf("readonly L0 call failed: %+v", res)
	}
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodePolicyDenied {
		t.Fatalf("readonly L2 result = %+v", res)
	}
	if len(f.exec.Calls) != 0 {
		t.Fatal("policy-denied command executed")
	}
	records := f.records()
	found := false
	for _, record := range records {
		if record.Tool == ai.ToolRunRemoteCommand && record.Status == model.AuditStatusDenied && record.ErrorCode == string(ai.ErrCodePolicyDenied) {
			found = true
		}
	}
	if !found {
		t.Fatalf("policy denial not audited: %+v", records)
	}

	f.ai.SetUIAvailable(false)
	f.saveAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyApproval })
	if f.ai.Status().PolicyMode != model.AIPolicyApproval {
		t.Fatalf("policy did not apply immediately: %+v", f.ai.Status())
	}
	res = f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeApprovalDenied {
		t.Fatalf("approval-unavailable result = %+v", res)
	}
	if len(f.exec.Calls) != 0 {
		t.Fatal("call executed without approval UI")
	}

	f.saveAI(func(cfg *model.AISettings) {
		cfg.PolicyMode = model.AIPolicyYOLO
		cfg.ApprovalTimeoutSecs = 45
	})
	status := f.ai.Status()
	if status.PolicyMode != model.AIPolicyYOLO || status.State != "running" || f.ai.CurrentConfig().ApprovalTimeoutSecs != 45 {
		t.Fatalf("YOLO/timeout hot update status = %+v", status)
	}
	res = f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	if !res.OK || res.Meta.Approval != ai.ApprovalYOLO {
		t.Fatalf("YOLO command result = %+v", res)
	}
	if len(f.exec.Calls) != 1 {
		t.Fatalf("YOLO command exec calls = %d, want 1", len(f.exec.Calls))
	}
}

func TestPolicyServiceRejectsUnknownAndHardDeniedTools(t *testing.T) {
	policy := application.NewPolicyService()
	if got := policy.Decide(model.AIPolicyYOLO, "unclassified_tool", ai.RiskL0); got != ai.PolicyDeny {
		t.Fatalf("unknown tool decision = %s, want deny", got)
	}
	if got := policy.Decide(model.AIPolicyYOLO, "read_credential", ai.RiskL0); got != ai.PolicyDeny {
		t.Fatalf("hard-denied tool decision = %s, want deny", got)
	}
	for _, tc := range []struct {
		policy string
		tool   string
		risk   ai.RiskLevel
		want   ai.PolicyOutcome
	}{
		{model.AIPolicyReadOnly, ai.ToolListHosts, ai.RiskL0, ai.PolicyAllow},
		{model.AIPolicyReadOnly, ai.ToolReadRemoteText, ai.RiskL1, ai.PolicyAllow},
		{model.AIPolicyReadOnly, ai.ToolRunRemoteCommand, ai.RiskL2, ai.PolicyDeny},
		{model.AIPolicyReadOnly, ai.ToolDeleteRemotePath, ai.RiskL3, ai.PolicyDeny},
		{model.AIPolicyApproval, ai.ToolRunRemoteCommand, ai.RiskL2, ai.PolicyApproval},
		{model.AIPolicyApproval, ai.ToolDeleteRemotePath, ai.RiskL3, ai.PolicyApproval},
		{model.AIPolicyYOLO, ai.ToolRunRemoteCommand, ai.RiskL2, ai.PolicyAllow},
		{model.AIPolicyYOLO, ai.ToolDeleteRemotePath, ai.RiskL3, ai.PolicyAllow},
	} {
		if got := policy.Decide(tc.policy, tc.tool, tc.risk); got != tc.want {
			t.Errorf("Decide(%s, %s, %s) = %s, want %s", tc.policy, tc.tool, tc.risk, got, tc.want)
		}
	}
}

func TestMCPApprovalAllowDenyTimeout(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	f.seedHost()
	f.ai.SetUIAvailable(true)

	resultCh := make(chan ai.ToolResult, 1)
	go func() {
		resultCh <- f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	}()
	pending := f.waitPending(1)
	request := pending[0]
	if !strings.HasPrefix(request.ID, "apr_") || !strings.HasPrefix(request.RequestID, "req_") {
		t.Fatalf("approval identifiers = %+v", request)
	}
	if request.Client != "bearer:test" || request.Tool != ai.ToolRunRemoteCommand || request.Risk != ai.RiskL2 ||
		request.TargetType != "host" || request.TargetID != "h1" {
		t.Fatalf("approval metadata = %+v", request)
	}
	if !strings.Contains(request.Arguments, "uname -a") {
		t.Fatalf("approval arguments omitted full command: %q", request.Arguments)
	}
	if time.Until(request.Deadline) <= 0 {
		t.Fatalf("approval deadline already expired: %v", request.Deadline)
	}
	if !f.ai.Approval().Resolve(request.ID, ai.ApprovalAllowOnce) {
		t.Fatal("Resolve returned false for pending request")
	}
	res := waitResult(t, resultCh)
	if !res.OK || res.Meta.Approval != ai.ApprovalApprovedOnce {
		t.Fatalf("allow-once result = %+v", res)
	}
	if len(f.exec.Calls) != 1 || f.exec.Calls[0].Command != "uname -a" {
		t.Fatalf("exec calls = %+v", f.exec.Calls)
	}

	// "allow once" does not authorize a retry or another identical call.
	go func() {
		resultCh <- f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	}()
	pending = f.waitPending(1)
	if !f.ai.Approval().Resolve(pending[0].ID, ai.ApprovalDeny) {
		t.Fatal("Resolve deny returned false")
	}
	res = waitResult(t, resultCh)
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeApprovalDenied {
		t.Fatalf("deny result = %+v", res)
	}
	if len(f.exec.Calls) != 1 {
		t.Fatalf("denied call executed: %d", len(f.exec.Calls))
	}
	if f.ai.Approval().Resolve(pending[0].ID, ai.ApprovalAllowOnce) {
		t.Fatal("already handled approval resolved twice")
	}

	// Direct approval request timeout path (the public ExecuteTool uses the
	// configured 15-600 second timeout, so use the service's timeout argument).
	timeoutErr := make(chan error, 1)
	go func() {
		_, err := f.ai.Approval().Request(context.Background(), application.PendingApproval{
			ID: "apr-timeout", RequestID: "req-timeout", Client: "test", Tool: "run_remote_command", Risk: ai.RiskL2,
		}, 25*time.Millisecond)
		timeoutErr <- err
	}()
	select {
	case err := <-timeoutErr:
		if !errors.Is(err, application.ErrAIApprovalTimeout) {
			t.Fatalf("approval timeout error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approval request did not time out")
	}
}

func TestAISessionApprovalScopeAndExpiry(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	f.seedHost()
	f.ai.SetUIAvailable(true)

	runApprovedSession := func(command string) {
		t.Helper()
		resultCh := make(chan ai.ToolResult, 1)
		go func() {
			resultCh <- f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": command})
		}()
		pending := f.waitPending(1)
		if !f.ai.Approval().Resolve(pending[0].ID, ai.ApprovalAllowSession) {
			t.Fatal("resolve allow_session failed")
		}
		if res := waitResult(t, resultCh); !res.OK || res.Meta.Approval != ai.ApprovalApprovedSession {
			t.Fatalf("allow-session result = %+v", res)
		}
	}
	runApprovedSession("echo one")
	if f.ai.Policy().GrantCount() != 1 {
		t.Fatalf("grant count = %d, want 1", f.ai.Policy().GrantCount())
	}
	// The exact same call runs without a new approval request.
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "echo one"})
	if !res.OK || res.Meta.Approval != ai.ApprovalApprovedSession || len(f.exec.Calls) != 2 {
		t.Fatalf("session-granted repeat = %+v calls=%d", res, len(f.exec.Calls))
	}
	// Different arguments require a fresh approval.
	resultCh := make(chan ai.ToolResult, 1)
	go func() {
		resultCh <- f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "echo two"})
	}()
	pending := f.waitPending(1)
	if !f.ai.Approval().Resolve(pending[0].ID, ai.ApprovalDeny) {
		t.Fatal("resolve second command failed")
	}
	if res := waitResult(t, resultCh); res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeApprovalDenied {
		t.Fatalf("different arguments reused session grant: %+v", res)
	}

	// Direct scope checks: every dimension is part of the grant key.
	policy := application.NewPolicyService()
	policy.AllowSession("client-a", "conn-a", ai.ToolRunRemoteCommand, "host:h1", `{"command":"ls"}`)
	if !policy.HasSessionGrant("client-a", "conn-a", ai.ToolRunRemoteCommand, "host:h1", `{"command":"ls"}`) {
		t.Fatal("exact session grant did not match")
	}
	for _, check := range []struct{ client, conn, tool, target, args string }{
		{"client-b", "conn-a", ai.ToolRunRemoteCommand, "host:h1", `{"command":"ls"}`},
		{"client-a", "conn-b", ai.ToolRunRemoteCommand, "host:h1", `{"command":"ls"}`},
		{"client-a", "conn-a", ai.ToolGetHost, "host:h1", `{"command":"ls"}`},
		{"client-a", "conn-a", ai.ToolRunRemoteCommand, "host:h2", `{"command":"ls"}`},
		{"client-a", "conn-a", ai.ToolRunRemoteCommand, "host:h1", `{"command":"whoami"}`},
	} {
		if policy.HasSessionGrant(check.client, check.conn, check.tool, check.target, check.args) {
			t.Fatalf("session grant leaked across %+v", check)
		}
	}
	restarted := application.NewPolicyService()
	if restarted.HasSessionGrant("client-a", "conn-a", ai.ToolRunRemoteCommand, "host:h1", `{"command":"ls"}`) {
		t.Fatal("session grant survived service restart")
	}
}

func TestMCPApprovalFailsClosed(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	f.seedHost()

	// No UI available: immediate default deny.
	f.ai.SetUIAvailable(false)
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeApprovalDenied {
		t.Fatalf("unavailable UI result = %+v", res)
	}
	if len(f.exec.Calls) != 0 {
		t.Fatal("command executed without approval UI")
	}

	// Closing the UI while a request is pending denies it.
	f.ai.SetUIAvailable(true)
	resultCh := make(chan ai.ToolResult, 1)
	go func() {
		resultCh <- f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -b"})
	}()
	f.waitPending(1)
	f.ai.SetUIAvailable(false)
	res = waitResult(t, resultCh)
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeApprovalDenied {
		t.Fatalf("UI close result = %+v", res)
	}

	// Stopping the MCP service denies pending approvals.
	f.ai.SetUIAvailable(true)
	go func() {
		resultCh <- f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -c"})
	}()
	f.waitPending(1)
	f.saveAI(func(cfg *model.AISettings) { cfg.Enabled = false })
	res = waitResult(t, resultCh)
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeApprovalDenied {
		t.Fatalf("service stop result = %+v", res)
	}
	if len(f.exec.Calls) != 0 {
		t.Fatalf("fails-closed calls executed command: %+v", f.exec.Calls)
	}
}

func TestMCPConcurrentApprovals(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	f.seedHost()
	f.ai.SetUIAvailable(true)
	results := make(chan ai.ToolResult, 2)
	go func() {
		results <- f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "echo A"})
	}()
	go func() {
		results <- f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "echo B"})
	}()
	pending := f.waitPending(2)
	if pending[0].ID == pending[1].ID || pending[0].RequestID == pending[1].RequestID {
		t.Fatalf("concurrent approvals share IDs: %+v", pending)
	}
	byCommand := map[string]application.PendingApproval{}
	for _, item := range pending {
		switch {
		case strings.Contains(item.Arguments, "echo A"):
			byCommand["A"] = item
		case strings.Contains(item.Arguments, "echo B"):
			byCommand["B"] = item
		default:
			t.Fatalf("unexpected approval arguments: %q", item.Arguments)
		}
	}
	if len(byCommand) != 2 {
		t.Fatalf("concurrent approvals not mapped by command: %+v", pending)
	}
	if f.ai.Approval().Resolve("apr-unknown", ai.ApprovalAllowOnce) {
		t.Fatal("unknown approval ID resolved")
	}
	if !f.ai.Approval().Resolve(byCommand["A"].ID, ai.ApprovalAllowOnce) {
		t.Fatal("resolve A failed")
	}
	if !f.ai.Approval().Resolve(byCommand["B"].ID, ai.ApprovalDeny) {
		t.Fatal("resolve B failed")
	}
	first, second := waitResult(t, results), waitResult(t, results)
	okCount, deniedCount := 0, 0
	for _, res := range []ai.ToolResult{first, second} {
		if res.OK {
			okCount++
		} else if res.Error != nil && res.Error.Code == ai.ErrCodeApprovalDenied {
			deniedCount++
		}
	}
	if okCount != 1 || deniedCount != 1 || len(f.exec.Calls) != 1 || f.exec.Calls[0].Command != "echo A" {
		t.Fatalf("concurrent results ok=%d denied=%d exec=%+v", okCount, deniedCount, f.exec.Calls)
	}
	if len(f.ai.Approval().Pending()) != 0 {
		t.Fatalf("pending approvals left behind: %+v", f.ai.Approval().Pending())
	}
}

func TestSessionApprovalInvalidation(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	f.seedHost()
	grant := func() {
		t.Helper()
		f.ai.Policy().AllowSession("bearer:test", "conn-1", ai.ToolRunRemoteCommand, "host:h1", `{"command":"ls"}`)
		if f.ai.Policy().GrantCount() != 1 {
			t.Fatalf("grant count = %d", f.ai.Policy().GrantCount())
		}
	}
	grant()
	if err := f.ai.RotateToken(); err != nil {
		t.Fatal(err)
	}
	if f.ai.Policy().GrantCount() != 0 {
		t.Fatal("token rotation did not clear grants")
	}
	grant()
	f.saveAI(func(cfg *model.AISettings) { cfg.AuthMode = model.AIAuthAnonymous })
	if f.ai.Policy().GrantCount() != 0 {
		t.Fatal("auth mode change did not clear grants")
	}
	grant()
	f.saveAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyReadOnly })
	if f.ai.Policy().GrantCount() != 0 {
		t.Fatal("policy change did not clear grants")
	}
	grant()
	f.saveAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyApproval })
	if f.ai.Policy().GrantCount() != 0 {
		t.Fatal("policy change back did not clear grants")
	}
	grant()
	f.ai.Policy().ClearConnection("conn-1")
	if f.ai.Policy().GrantCount() != 0 {
		t.Fatal("connection disconnect did not clear grants")
	}
	grant()
	f.ai.StopServer()
	if f.ai.Policy().GrantCount() != 0 {
		t.Fatal("service stop did not clear grants")
	}
}

func TestYOLOHardBoundariesAndAudit(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	f.seedHost()
	f.ai.SetUIAvailable(false)

	f.hostKeys.Status = model.HostKeyChanged
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeHostKeyChanged {
		t.Fatalf("changed host key result = %+v", res)
	}
	if len(f.exec.Calls) != 0 {
		t.Fatal("YOLO executed command despite changed host key")
	}
	f.hostKeys.Status = model.HostKeyUnknown
	res = f.call(ai.ToolReadRemoteText, map[string]any{"host_id": "h1", "path": "/etc/hosts"})
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeHostKeyUnknown || !strings.Contains(res.Error.Message, "手动确认") {
		t.Fatalf("unknown host key result = %+v", res)
	}
	if len(f.hostKeys.Entries) != 0 {
		t.Fatalf("YOLO auto-trusted unknown host key: %+v", f.hostKeys.Entries)
	}
	f.hostKeys.Status = model.HostKeyMatch
	res = f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	if !res.OK || len(f.exec.Calls) != 1 {
		t.Fatalf("YOLO allowed command failed: %+v", res)
	}
	auditOK := false
	for _, record := range f.records() {
		if record.Tool == ai.ToolRunRemoteCommand && record.Status == model.AuditStatusSuccess &&
			record.ApprovalMode == ai.ApprovalYOLO && record.Risk == string(ai.RiskL2) {
			auditOK = true
		}
	}
	if !auditOK {
		t.Fatalf("YOLO success audit missing: %+v", f.records())
	}

	// Hard-denied capabilities remain absent/rejected in YOLO.
	for _, name := range []string{"read_credential", "write_credential", "read_private_key", "trust_host_key", "set_ai_settings", "execute_local_shell", "reset_settings"} {
		res := f.callRaw(name, json.RawMessage(`{}`))
		if res.OK {
			t.Errorf("hard-denied tool %q executed in YOLO: %+v", name, res)
		}
	}
	if res := f.callRaw(ai.ToolSaveHost, json.RawMessage(`{"addr":"127.0.0.1","user":"ops","password":"secret"}`)); res.OK {
		t.Fatalf("save_host accepted credential field: %+v", res)
	}
	if hosts, _ := f.services.Hosts.List(); len(hosts) != 1 {
		t.Fatalf("hard-boundary rejected host mutation still created host: %+v", hosts)
	}
}

func TestAIAuditFailureFailsClosed(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) {
		cfg.PolicyMode = model.AIPolicyYOLO
		cfg.AuditEnabled = true
	})
	f.seedHost()
	f.store.SetAuditPutError(errors.New("audit disk full"))
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -a"})
	if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodeAuditUnavailable {
		t.Fatalf("audit failure result = %+v", res)
	}
	if len(f.exec.Calls) != 0 {
		t.Fatalf("tool executed despite audit write failure: %+v", f.exec.Calls)
	}

	f.store.SetAuditPutError(nil)
	f.saveAI(func(cfg *model.AISettings) { cfg.AuditEnabled = false })
	f.store.SetAuditPutError(errors.New("audit disabled should not be touched"))
	res = f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "uname -b"})
	if !res.OK || len(f.exec.Calls) != 1 {
		t.Fatalf("audit-disabled call = %+v calls=%d", res, len(f.exec.Calls))
	}
}

func TestAIAuditCoverage(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) {
		cfg.PolicyMode = model.AIPolicyYOLO
		cfg.AuditEnabled = true
	})
	f.seedHost()
	f.exec.ExecFunc = func(context.Context, application.SSHTransport, application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		return application.RemoteExecOutput{
			ExitCode: 2, Stdout: []byte("hello"), Stderr: []byte("warn"),
			StdoutBytes: 5, StderrBytes: 4, Encoding: "utf-8", Duration: 3 * time.Millisecond,
		}, nil
	}
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": "printf hi", "timeout_secs": 9})
	if !res.OK || res.Meta.OutputBytes != 9 || res.Meta.Approval != ai.ApprovalYOLO {
		t.Fatalf("command result = %+v", res)
	}
	// Invalid argument and authentication failure are also audited.
	_ = f.call(ai.ToolGetHost, map[string]any{})
	f.ai.RecordAuthFailure(application.ToolClient{Client: "unknown", AuthMode: model.AIAuthBearer}, "/mcp", string(ai.ErrCodeAuthRequired))

	records := f.records()
	foundSuccess := false
	foundInvalid := false
	foundAuth := false
	for _, record := range records {
		if record.At.IsZero() || record.ID == "" || record.DurationMS < 0 {
			t.Errorf("audit record missing basic fields: %+v", record)
		}
		switch {
		case record.Tool == ai.ToolRunRemoteCommand && record.Status == model.AuditStatusSuccess:
			foundSuccess = true
			if record.Client != "bearer:test" || record.AuthMode != model.AIAuthBearer ||
				record.Risk != string(ai.RiskL2) || record.TargetType != "host" || record.TargetID != "h1" ||
				!strings.Contains(record.ArgumentsSummary, "printf hi") ||
				record.Decision != "allow" || record.ApprovalMode != ai.ApprovalYOLO ||
				record.ExitCode != 2 || record.OutputBytes != 9 || record.ErrorCode != "" ||
				record.Truncated {
				t.Errorf("successful audit record incomplete: %+v", record)
			}
		case record.Tool == ai.ToolGetHost && (record.Status == model.AuditStatusDenied || record.Status == model.AuditStatusError):
			foundInvalid = true
			if record.ErrorCode != string(ai.ErrCodeInvalidArgument) {
				t.Errorf("invalid argument audit = %+v", record)
			}
		case record.Tool == "http_request" && record.ErrorCode == string(ai.ErrCodeAuthRequired):
			foundAuth = true
			if record.Client != "unknown" || record.Status != model.AuditStatusDenied || record.TargetID != "/mcp" {
				t.Errorf("auth failure audit = %+v", record)
			}
		}
	}
	if !foundSuccess || !foundInvalid || !foundAuth {
		t.Fatalf("audit coverage missing success=%t invalid=%t auth=%t: %+v", foundSuccess, foundInvalid, foundAuth, records)
	}
}

func TestAIAuditRedaction(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	f.seedHost()
	const secretOutput = "SUPER_SECRET_STDOUT_VALUE"
	f.exec.ExecFunc = func(context.Context, application.SSHTransport, application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		return application.RemoteExecOutput{
			Stdout: []byte(secretOutput), StdoutBytes: int64(len(secretOutput)), Encoding: "utf-8",
		}, nil
	}
	command := `echo password=hunter2 token=abc123 "https://user:urlpass@example.com" && printf 'Authorization: Bearer raw-token'`
	res := f.call(ai.ToolRunRemoteCommand, map[string]any{"host_id": "h1", "command": command})
	if !res.OK {
		t.Fatalf("redaction command failed: %+v", res)
	}
	writeRes := f.call(ai.ToolWriteRemoteText, map[string]any{
		"host_id": "h1", "path": "/srv/app/secret.txt", "content": "TOP_SECRET_FILE_CONTENT",
	})
	if !writeRes.OK {
		t.Fatalf("write_remote_text failed: %+v", writeRes)
	}
	token, _ := f.ai.EnsureToken()
	for _, record := range f.records() {
		raw, _ := json.Marshal(record)
		text := string(raw)
		for _, secret := range []string{"hunter2", "abc123", "urlpass", "raw-token", secretOutput, "TOP_SECRET_FILE_CONTENT", token} {
			if strings.Contains(text, secret) {
				t.Fatalf("audit leaked %q: %s", secret, text)
			}
		}
		if record.Tool == ai.ToolRunRemoteCommand && record.Status == model.AuditStatusSuccess && !strings.Contains(record.ArgumentsSummary, "[REDACTED]") {
			t.Fatalf("command arguments were not redacted: %+v", record)
		}
	}
}
