package mcp_test

import (
	"context"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

func TestMCPHardDeniedToolsAbsent(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	session := env.connect(env.token)
	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	exposed := map[string]bool{}
	for _, tool := range tools.Tools {
		exposed[tool.Name] = true
		if tool.InputSchema == nil || tool.Annotations == nil {
			t.Fatalf("tool %s is missing schema or annotations", tool.Name)
		}
	}
	for _, denied := range ai.HardDeniedTools() {
		if exposed[denied] {
			t.Fatalf("hard-denied capability %q is exposed over MCP", denied)
		}
	}
	for _, required := range []string{
		ai.ToolListHosts, ai.ToolGetHost, ai.ToolListGroups, ai.ToolListIdentities,
		ai.ToolListSessions, ai.ToolGetConnectionState, ai.ToolListTunnels,
		ai.ToolSearchHistory, ai.ToolListTrustedHosts, ai.ToolRunRemoteCommand,
		ai.ToolListRemoteDir, ai.ToolStatRemotePath, ai.ToolReadRemoteText,
		ai.ToolStartTunnel, ai.ToolStopTunnel, ai.ToolWriteRemoteText,
		ai.ToolDeleteRemotePath, ai.ToolSaveHost, ai.ToolDeleteHost,
		ai.ToolSaveGroup, ai.ToolDeleteGroup,
	} {
		if !exposed[required] {
			t.Fatalf("required tool %q is not exposed", required)
		}
	}
}

func TestAnonymousAudit(t *testing.T) {
	env := newMCPTestEnv(t, func(cfg *model.AISettings) {
		cfg.AuthMode = model.AIAuthAnonymous
	})
	env.seedHostAndTunnel()
	session := env.connect("")
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name: ai.ToolListHosts, Arguments: map[string]any{"limit": 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	decoded, _ := decodeResult(t, res)
	if !decoded.OK {
		t.Fatalf("anonymous list_hosts = %+v", decoded)
	}
	waitForAudit(t, env, func(record model.AIAuditRecord) bool {
		return record.Tool == ai.ToolListHosts && record.AuthMode == model.AIAuthAnonymous &&
			record.Client == "anonymous" && record.Status == model.AuditStatusSuccess
	})
}

func TestMCPSessionDisconnectClearsGrants(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	env.seedHostAndTunnel()
	env.services.AI.SetUIAvailable(true)
	session := env.connect(env.token)

	resultCh := make(chan error, 1)
	var toolResult *sdk.CallToolResult
	go func() {
		var err error
		toolResult, err = session.CallTool(context.Background(), &sdk.CallToolParams{
			Name: ai.ToolRunRemoteCommand,
			Arguments: map[string]any{
				"host_id": "h1", "command": "echo disconnect-scope",
			},
		})
		resultCh <- err
	}()
	var pending []application.PendingApproval
	deadline := time.Now().Add(3 * time.Second)
	for len(pending) == 0 {
		pending = env.services.AI.Approval().Pending()
		if time.Now().After(deadline) {
			t.Fatal("approval request was not queued")
		}
		time.Sleep(time.Millisecond)
	}
	if !env.services.AI.Approval().Resolve(pending[0].ID, ai.ApprovalAllowSession) {
		t.Fatal("resolve allow_session failed")
	}
	select {
	case err := <-resultCh:
		if err != nil {
			t.Fatalf("approved tool call failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("approved tool call did not finish")
	}
	decoded, _ := decodeResult(t, toolResult)
	if !decoded.OK || decoded.Meta.Approval != ai.ApprovalApprovedSession {
		t.Fatalf("approved tool result = %+v", decoded)
	}
	if got := env.services.AI.Policy().GrantCount(); got != 1 {
		t.Fatalf("grant count before disconnect = %d, want 1", got)
	}

	if err := session.Close(); err != nil {
		t.Fatalf("close MCP session: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for env.services.AI.Policy().GrantCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("session grants survived disconnect: %d", env.services.AI.Policy().GrantCount())
		}
		time.Sleep(time.Millisecond)
	}
	if env.server.TrackedSessionCount() != 0 {
		t.Fatalf("tracked sessions after disconnect = %d", env.server.TrackedSessionCount())
	}
}

func TestMCPStopCancelsInFlight(t *testing.T) {
	env := newMCPTestEnv(t, func(cfg *model.AISettings) {
		cfg.PolicyMode = model.AIPolicyYOLO
	})
	env.seedHostAndTunnel()
	session := env.connect(env.token)
	started := make(chan struct{})
	cancelObserved := make(chan struct{})
	env.exec.ExecFunc = func(ctx context.Context, _ application.SSHTransport, _ application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		close(started)
		<-ctx.Done()
		close(cancelObserved)
		return application.RemoteExecOutput{}, ctx.Err()
	}
	callDone := make(chan error, 1)
	go func() {
		_, err := session.CallTool(context.Background(), &sdk.CallToolParams{
			Name: ai.ToolRunRemoteCommand,
			Arguments: map[string]any{
				"host_id": "h1", "command": "sleep 1000",
			},
		})
		callDone <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("remote command did not start")
	}
	env.services.AI.StopServer()
	select {
	case <-cancelObserved:
	case <-time.After(3 * time.Second):
		t.Fatal("service stop did not cancel in-flight remote execution")
	}
	select {
	case <-callDone:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight MCP call did not return after service stop")
	}
	if status := env.services.AI.Status(); status.Running || status.State != "stopped" {
		t.Fatalf("status after stop = %+v", status)
	}
	if env.server.Status().Running {
		t.Fatal("MCP server still running after stop")
	}
	waitForAudit(t, env, func(record model.AIAuditRecord) bool {
		return record.Tool == ai.ToolRunRemoteCommand &&
			(record.Status == model.AuditStatusCancelled || record.ErrorCode == string(ai.ErrCodeCancelled))
	})
}

func TestMCPProtocolRejectsMalformedJSONRPC(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	auth := map[string]string{"Authorization": "Bearer " + env.token}
	for _, tc := range []struct {
		name string
		body string
		code int
	}{
		{"invalid-jsonrpc-version", `{"jsonrpc":"1.0","id":1,"method":"ping"}`, -32600},
		{"missing-jsonrpc-version", `{"id":1,"method":"ping"}`, -32600},
		{"missing-method", `{"jsonrpc":"2.0","id":1}`, -32600},
		{"wrong-method-type", `{"jsonrpc":"2.0","id":1,"method":42}`, -32600},
		{"non-object", `[1,2,3]`, -32600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := rawHTTP(t, "POST", env.endpoint, []byte(tc.body), auth)
			if resp.StatusCode < 400 {
				t.Fatalf("status = %d body=%s", resp.StatusCode, body)
			}
			errEnv := decodeRPCError(t, body)
			if errEnv.Error.Code != tc.code {
				t.Fatalf("error = %+v body=%s", errEnv, body)
			}
		})
	}
}
