package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
	mcpapp "mterm/internal/presentation/mcp"
)

func withHeaders(base map[string]string, extra ...string) map[string]string {
	out := map[string]string{}
	for key, value := range base {
		out[key] = value
	}
	for i := 0; i+1 < len(extra); i += 2 {
		out[extra[i]] = extra[i+1]
	}
	return out
}

func endpointPort(t *testing.T, endpoint string) string {
	t.Helper()
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	_, port, ok := strings.Cut(u.Host, ":")
	if !ok || port == "" {
		t.Fatalf("endpoint %q has no port", endpoint)
	}
	return port
}

func initializeBody(protocolVersion string) []byte {
	return []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":%q,"capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`, protocolVersion))
}

type rpcErrorEnvelope struct {
	JSONRPC string `json:"jsonrpc"`
	Error   struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	} `json:"error"`
}

func decodeRPCError(t *testing.T, body []byte) rpcErrorEnvelope {
	t.Helper()
	var envelope rpcErrorEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode RPC error %s: %v", body, err)
	}
	if envelope.Error.Code == 0 || envelope.Error.Message == "" {
		t.Fatalf("missing JSON-RPC error in %s", body)
	}
	return envelope
}

func TestMCPProtocolLifecycleAndCompliance(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	env.seedHostAndTunnel()
	auth := map[string]string{"Authorization": "Bearer " + env.token}

	resp, body := rawHTTP(t, http.MethodPost, env.endpoint, initializeBody("2025-11-25"), auth)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initialize status = %d body=%s", resp.StatusCode, body)
	}
	sessionID := resp.Header.Get("Mcp-Session-Id")
	if sessionID == "" {
		t.Fatal("initialize did not return Mcp-Session-Id")
	}
	var init struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			Instructions    string `json:"instructions"`
			ServerInfo      struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
			Capabilities map[string]any `json:"capabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &init); err != nil {
		t.Fatalf("decode initialize %s: %v", body, err)
	}
	if init.Result.ProtocolVersion != "2025-11-25" || init.Result.ServerInfo.Name != "mterm" ||
		init.Result.Instructions == "" || init.Result.Capabilities["tools"] == nil || init.Result.Capabilities["resources"] == nil {
		t.Fatalf("initialize result = %+v", init.Result)
	}
	sessionHeaders := withHeaders(auth, "Mcp-Session-Id", sessionID)

	// notifications/initialized is accepted with 202 and invokes the handler.
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint,
		[]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), sessionHeaders)
	if resp.StatusCode != http.StatusAccepted || len(body) != 0 {
		t.Fatalf("notifications/initialized = %d %s", resp.StatusCode, body)
	}
	waitInitialized(t, env.server)

	// ping succeeds on the initialized streamable session.
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint,
		[]byte(`{"jsonrpc":"2.0","id":2,"method":"ping","params":{}}`), sessionHeaders)
	if resp.StatusCode != http.StatusOK || !json.Valid(body) {
		t.Fatalf("ping = %d %s", resp.StatusCode, body)
	}

	// Unknown method returns a JSON-RPC Method not found error.
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint,
		[]byte(`{"jsonrpc":"2.0","id":3,"method":"unknown/method"}`), sessionHeaders)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown method status = %d body=%s", resp.StatusCode, body)
	}
	if errEnv := decodeRPCError(t, body); errEnv.Error.Code != -32601 {
		t.Fatalf("unknown method error = %+v", errEnv)
	}
	// Unknown notification is silently accepted.
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint,
		[]byte(`{"jsonrpc":"2.0","method":"unknown/notification"}`), sessionHeaders)
	if resp.StatusCode != http.StatusAccepted || len(body) != 0 {
		t.Fatalf("unknown notification = %d %s", resp.StatusCode, body)
	}
	// Malformed JSON returns a parse error envelope.
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint, []byte(`{"jsonrpc":`), sessionHeaders)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed JSON status = %d body=%s", resp.StatusCode, body)
	}
	if errEnv := decodeRPCError(t, body); errEnv.Error.Code != -32700 {
		t.Fatalf("malformed JSON error = %+v", errEnv)
	}
	// Structurally invalid JSON-RPC returns Invalid Request.
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint,
		[]byte(`{"jsonrpc":"2.0","id":4}`), sessionHeaders)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid request status = %d body=%s", resp.StatusCode, body)
	}
	if errEnv := decodeRPCError(t, body); errEnv.Error.Code != -32600 {
		t.Fatalf("invalid request error = %+v", errEnv)
	}

	// Unsupported protocol header returns CodeUnsupportedProtocolVersion with
	// the supported legacy versions listed.
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint, initializeBody("2025-11-25"),
		withHeaders(auth, "Mcp-Protocol-Version", "2026-07-28"))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsupported protocol header status = %d body=%s", resp.StatusCode, body)
	}
	errEnv := decodeRPCError(t, body)
	if errEnv.Error.Code != sdk.CodeUnsupportedProtocolVersion {
		t.Fatalf("unsupported protocol error = %+v", errEnv)
	}
	if supported, _ := errEnv.Error.Data["supported"].([]any); len(supported) == 0 {
		t.Fatalf("unsupported protocol error missing supported versions: %+v", errEnv)
	}

	// Unsupported initialize version is negotiated down per MCP lifecycle.
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint, initializeBody("2099-01-01"), auth)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("version negotiation status = %d body=%s", resp.StatusCode, body)
	}
	if !bytes.Contains(body, []byte(`"protocolVersion":"2025-11-25"`)) {
		t.Fatalf("version negotiation did not select supported version: %s", body)
	}
	if negotiatedSession := resp.Header.Get("Mcp-Session-Id"); negotiatedSession != "" {
		rawHTTP(t, http.MethodDelete, env.endpoint, nil, withHeaders(auth, "Mcp-Session-Id", negotiatedSession))
	}

	// Oversized bodies are rejected with 413.
	huge := bytes.Repeat([]byte("x"), 1<<20+1024)
	resp, body = rawHTTP(t, http.MethodPost, env.endpoint, huge, sessionHeaders)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d body=%s", resp.StatusCode, body)
	}

	// GET without a session is rejected, and DELETE terminates the session.
	resp, _ = rawHTTP(t, http.MethodGet, env.endpoint, nil, auth)
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET without session status = %d", resp.StatusCode)
	}
	resp, _ = rawHTTP(t, http.MethodDelete, env.endpoint, nil, sessionHeaders)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE session status = %d", resp.StatusCode)
	}
	resp, _ = rawHTTP(t, http.MethodPost, env.endpoint,
		[]byte(`{"jsonrpc":"2.0","id":9,"method":"ping"}`), sessionHeaders)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("ping after DELETE status = %d, want 404", resp.StatusCode)
	}
	if env.server.TrackedSessionCount() != 0 {
		t.Fatalf("tracked sessions after DELETE = %d", env.server.TrackedSessionCount())
	}
}

func TestMCPOriginRejectionAndRateLimit(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	port := endpointPort(t, env.endpoint)
	auth := map[string]string{"Authorization": "Bearer " + env.token}
	body := initializeBody("2025-11-25")

	resp, _ := rawHTTP(t, http.MethodPost, env.endpoint, body, withHeaders(auth, "Host", "evil.example"))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad Host status = %d, want 403", resp.StatusCode)
	}
	resp, _ = rawHTTP(t, http.MethodPost, env.endpoint, body,
		withHeaders(auth, "Origin", "http://evil.example"))
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", resp.StatusCode)
	}
	resp, _ = rawHTTP(t, http.MethodPost, env.endpoint, body,
		withHeaders(auth, "Origin", "http://127.0.0.1:"+port))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin status = %d, want 200", resp.StatusCode)
	}

	// Concurrency limit: a blocked tool call holds the only slot.
	concurrent := newMCPTestEnv(t, func(cfg *model.AISettings) {
		cfg.PolicyMode = model.AIPolicyYOLO
	}, mcpapp.WithLimits(1000, 1000, 1, 1<<20))
	concurrent.seedHostAndTunnel()
	started := make(chan struct{})
	release := make(chan struct{})
	concurrent.exec.ExecFunc = func(ctx context.Context, transport application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		close(started)
		select {
		case <-release:
			return application.RemoteExecOutput{Stdout: []byte("ok"), StdoutBytes: 2, Encoding: "utf-8"}, nil
		case <-ctx.Done():
			return application.RemoteExecOutput{}, ctx.Err()
		}
	}
	session := concurrent.connect(concurrent.token)
	callDone := make(chan error, 1)
	go func() {
		res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
			Name: ai.ToolRunRemoteCommand, Arguments: map[string]any{"host_id": "h1", "command": "echo hi"},
		})
		if err == nil && res.IsError {
			err = errors.New("unexpected tool error during concurrency test")
		}
		callDone <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked tool call did not start")
	}
	concurrentAuth := map[string]string{
		"Authorization": "Bearer " + concurrent.token, "Mcp-Session-Id": session.ID(),
	}
	resp, responseBody := rawHTTP(t, http.MethodPost, concurrent.endpoint,
		[]byte(`{"jsonrpc":"2.0","id":77,"method":"ping","params":{}}`), concurrentAuth)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("concurrency limit status = %d body=%s", resp.StatusCode, responseBody)
	}
	close(release)
	if err := <-callDone; err != nil {
		t.Fatalf("blocked tool call failed: %v", err)
	}

	// Rate limit: burst 2 means the third request is rejected with 429.
	limited := newMCPTestEnv(t, nil, mcpapp.WithLimits(0.001, 2, 32, 1<<20))
	limitedAuth := map[string]string{"Authorization": "Bearer " + limited.token}
	for i := 0; i < 2; i++ {
		resp, _ := rawHTTP(t, http.MethodPost, limited.endpoint, body, limitedAuth)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("rate-limit request %d status = %d", i, resp.StatusCode)
		}
	}
	resp, _ = rawHTTP(t, http.MethodPost, limited.endpoint, body, limitedAuth)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("rate limit status = %d retry=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	// Request body size is capped before parsing.
	small := newMCPTestEnv(t, nil, mcpapp.WithLimits(1000, 1000, 32, 128))
	resp, _ = rawHTTP(t, http.MethodPost, small.endpoint, bytes.Repeat([]byte("x"), 1024),
		map[string]string{"Authorization": "Bearer " + small.token})
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("body-limit status = %d, want 413", resp.StatusCode)
	}
}

func TestMCPClientToolsResourcesAndErrors(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	host, profile := env.seedHostAndTunnel()
	session := env.connect(env.token)

	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*sdk.Tool{}
	for _, tool := range tools.Tools {
		byName[tool.Name] = tool
	}
	if list := byName[ai.ToolListHosts]; list == nil || list.Annotations == nil || !list.Annotations.ReadOnlyHint {
		t.Fatalf("list_hosts annotations = %+v", list)
	}
	if run := byName[ai.ToolRunRemoteCommand]; run == nil || run.Annotations == nil || run.Annotations.ReadOnlyHint ||
		run.Annotations.DestructiveHint == nil || !*run.Annotations.DestructiveHint ||
		run.Annotations.OpenWorldHint == nil || !*run.Annotations.OpenWorldHint {
		t.Fatalf("run_remote_command annotations = %+v", run)
	}
	for _, denied := range ai.HardDeniedTools() {
		if byName[denied] != nil {
			t.Fatalf("hard-denied tool %s is exposed over MCP", denied)
		}
	}

	call := func(tool string, args map[string]any) (ai.ToolResult, map[string]any) {
		t.Helper()
		res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("call %s: %v", tool, err)
		}
		return decodeResult(t, res)
	}
	listResult, listData := call(ai.ToolListHosts, map[string]any{})
	if !listResult.OK {
		t.Fatalf("list_hosts result = %+v", listResult)
	}
	hosts, _ := listData["hosts"].([]any)
	if len(hosts) != 1 {
		t.Fatalf("list_hosts data = %#v", listData)
	}
	raw, _ := json.Marshal(listResult)
	if strings.Contains(string(raw), "super-secret-password") || strings.Contains(string(raw), env.token) {
		t.Fatalf("list_hosts leaked secret: %s", raw)
	}
	inspect, inspectData := call(ai.ToolGetHost, map[string]any{"host_id": host.ID})
	if !inspect.OK || inspectData["id"] != host.ID {
		t.Fatalf("get_host = %+v data=%#v", inspect, inspectData)
	}

	// Invalid tool arguments return a structured error result (IsError=true).
	errorRes, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: ai.ToolGetHost, Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("invalid argument call protocol error: %v", err)
	}
	errorDecoded, _ := decodeResult(t, errorRes)
	if !errorRes.IsError || errorDecoded.OK || errorDecoded.Error == nil || errorDecoded.Error.Code != ai.ErrCodeInvalidArgument {
		t.Fatalf("structured invalid argument error = %+v / %+v", errorRes, errorDecoded)
	}

	resources, err := session.ListResources(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	foundHosts := false
	for _, resource := range resources.Resources {
		if resource.URI == "mterm://hosts" {
			foundHosts = true
		}
	}
	if !foundHosts {
		t.Fatalf("mterm://hosts missing from resources: %+v", resources.Resources)
	}
	read, err := session.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: "mterm://hosts?limit=1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Contents) != 1 || read.Contents[0].MIMEType != "application/json" {
		t.Fatalf("resource contents = %+v", read.Contents)
	}
	var resourceResult ai.ToolResult
	if err := json.Unmarshal([]byte(read.Contents[0].Text), &resourceResult); err != nil {
		t.Fatalf("resource JSON = %q: %v", read.Contents[0].Text, err)
	}
	if !resourceResult.OK || resourceResult.Meta.Total < 1 {
		t.Fatalf("resource read result = %+v", resourceResult)
	}
	_ = profile
}

func TestMCPCallCancellation(t *testing.T) {
	env := newMCPTestEnv(t, func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	env.seedHostAndTunnel()
	session := env.connect(env.token)
	started := make(chan struct{})
	observedCancel := make(chan struct{})
	env.exec.ExecFunc = func(ctx context.Context, transport application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		if req.Command == "trigger-timeout" {
			return application.RemoteExecOutput{}, context.DeadlineExceeded
		}
		close(started)
		<-ctx.Done()
		close(observedCancel)
		return application.RemoteExecOutput{}, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	callResult := make(chan error, 1)
	go func() {
		_, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: ai.ToolRunRemoteCommand, Arguments: map[string]any{"host_id": "h1", "command": "sleep 1000"},
		})
		callResult <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("remote command did not start")
	}
	cancel()
	select {
	case err := <-callResult:
		if err == nil {
			t.Fatal("cancelled call returned no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled MCP call did not return")
	}
	select {
	case <-observedCancel:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not propagate to remote execution")
	}
	waitForAudit(t, env, func(record model.AIAuditRecord) bool {
		return record.Tool == ai.ToolRunRemoteCommand &&
			(record.Status == model.AuditStatusCancelled || record.ErrorCode == string(ai.ErrCodeCancelled))
	})

	// An internal command timeout is returned as a structured remote_timeout.
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name: ai.ToolRunRemoteCommand, Arguments: map[string]any{"host_id": "h1", "command": "trigger-timeout"},
	})
	if err != nil {
		t.Fatalf("timeout tool call protocol error: %v", err)
	}
	decoded, _ := decodeResult(t, res)
	if !res.IsError || decoded.OK || decoded.Error == nil || decoded.Error.Code != ai.ErrCodeRemoteTimeout {
		t.Fatalf("structured timeout result = %+v / %+v", res, decoded)
	}
}

func waitForAudit(t *testing.T, env *mcpTestEnv, match func(model.AIAuditRecord) bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		records, err := env.store.AuditRecords(200)
		if err == nil {
			for _, record := range records {
				if match(record) {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("audit record not found before timeout; last=%+v err=%v", records, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMCPApprovalOverProtocol(t *testing.T) {
	env := newMCPTestEnv(t, nil)
	env.seedHostAndTunnel()
	env.services.AI.SetUIAvailable(true)
	session := env.connect(env.token)
	resultCh := make(chan error, 1)
	var result *sdk.CallToolResult
	go func() {
		var err error
		result, err = session.CallTool(context.Background(), &sdk.CallToolParams{
			Name: ai.ToolRunRemoteCommand, Arguments: map[string]any{"host_id": "h1", "command": "uname -a"},
		})
		resultCh <- err
	}()
	var pending []application.PendingApproval
	deadline := time.Now().Add(3 * time.Second)
	for len(pending) == 0 {
		pending = env.services.AI.Approval().Pending()
		if time.Now().After(deadline) {
			t.Fatal("approval request not queued")
		}
		time.Sleep(time.Millisecond)
	}
	if pending[0].Client != "bearer:"+strings.Split(env.token, "")[0] && !strings.HasPrefix(pending[0].Client, "bearer:") {
		t.Fatalf("approval client = %q", pending[0].Client)
	}
	if !strings.Contains(pending[0].Arguments, "uname -a") {
		t.Fatalf("approval missing full command: %q", pending[0].Arguments)
	}
	if !env.services.AI.Approval().Resolve(pending[0].ID, ai.ApprovalAllowOnce) {
		t.Fatal("resolve approval over protocol failed")
	}
	select {
	case err := <-resultCh:
		if err != nil {
			t.Fatalf("approved protocol call failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("approved protocol call did not complete")
	}
	decoded, _ := decodeResult(t, result)
	if !decoded.OK || decoded.Meta.Approval != ai.ApprovalApprovedOnce {
		t.Fatalf("approved protocol result = %+v", decoded)
	}
}

var _ sync.Mutex
