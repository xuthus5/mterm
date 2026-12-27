package application_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

func testAssistantProvider(id, name, protocol, baseURL, modelName string, streaming bool) model.AssistantProviderProfile {
	return model.AssistantProviderProfile{
		ID: id, Name: name, Protocol: protocol, BaseURL: baseURL, Model: modelName,
		Streaming: model.AssistantBoolPtr(streaming), TimeoutSecs: 10,
		MaxOutput: 512, MaxToolRounds: 3,
	}
}

func enableAssistantForTest(t *testing.T, f *aiTestFixture, mutate func(*model.AISettings)) {
	t.Helper()
	cfg := model.DefaultSettings()
	cfg.AI = model.DefaultAISettings()
	cfg.AI.Enabled = true
	cfg.AI.Port = 8765
	if mutate != nil {
		mutate(&cfg.AI)
	}
	cfg.Assistant = model.AssistantSettings{
		BuiltinAssistantEnabled: true,
		ActiveProviderID:        "p1",
		Providers: []model.AssistantProviderProfile{
			testAssistantProvider("p1", "Primary", model.AssistantProtocolOpenAIChat,
				"https://model.example/v1", "test-model", true),
		},
	}
	if err := f.services.Settings.Save(cfg); err != nil {
		t.Fatalf("save assistant settings: %v", err)
	}
}

func assistantToolResponse(name, arguments string) application.AssistantModelResponse {
	return application.AssistantModelResponse{Message: application.AssistantMessage{
		Role: application.AssistantRoleAssistant,
		ToolCalls: []application.AssistantToolCall{{
			ID: "call_1", Name: name, Arguments: arguments,
		}},
	}}
}

func assistantTextResponse(text string) application.AssistantModelResponse {
	return application.AssistantModelResponse{Message: application.AssistantMessage{
		Role: application.AssistantRoleAssistant, Content: text,
	}}
}

func TestAssistantChatExecutesToolAndStreams(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, nil)
	f.seedHost()
	const apiKey = "sk-assistant-turn-secret-0123456789"
	if err := f.services.Assistant.SetProviderAPIKey("p1", apiKey); err != nil {
		t.Fatal(err)
	}
	f.assistantModel.Enqueue(assistantToolResponse(ai.ToolListHosts, `{"limit":10}`), nil)
	f.assistantModel.Enqueue(assistantTextResponse("已读取主机列表"), nil)

	var events []application.AssistantChatEvent
	err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-tool", SessionKey: "pane-1", Prompt: "请列出主机",
		Context: application.AssistantChatContext{
			TabTitle: "vmiss", TabKey: "h1", PaneTitle: "终端", PaneKey: "h1",
			TargetHostID: "h1", TargetHostLabel: "vmiss", Selection: "explicit selection",
			RecentCommands: []string{"uname -a"},
		},
	}, func(event application.AssistantChatEvent) { events = append(events, event) })
	if err != nil {
		t.Fatalf("Assistant.Chat: %v", err)
	}
	requests := f.assistantModel.Requests()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d, want 2", len(requests))
	}
	first := requests[0]
	if first.ProviderID != "p1" || first.ProviderName != "Primary" || first.Protocol != model.AssistantProtocolOpenAIChat ||
		first.Model != "test-model" || first.APIKey != apiKey || !first.Streaming || first.MaxOutput != 512 {
		t.Fatalf("first model request metadata = %+v", first)
	}
	if len(first.Messages) != 2 || first.Messages[0].Role != application.AssistantRoleSystem {
		t.Fatalf("first model messages = %+v", first.Messages)
	}
	userContent := first.Messages[1].Content
	for _, want := range []string{"explicit selection", "uname -a", "vmiss", "请列出主机"} {
		if !strings.Contains(userContent, want) {
			t.Fatalf("model user content missing %q: %s", want, userContent)
		}
	}
	if len(first.Tools) == 0 || len(requests[1].Messages) < 4 {
		t.Fatalf("model tool request/result not sent: first=%+v second=%+v", first, requests[1].Messages)
	}
	toolMessage := requests[1].Messages[len(requests[1].Messages)-1]
	if toolMessage.Role != application.AssistantRoleTool || toolMessage.ToolCallID != "call_1" ||
		!strings.Contains(toolMessage.Content, `"ok":true`) || !strings.Contains(toolMessage.Content, `"hosts"`) {
		t.Fatalf("model tool result = %+v", toolMessage)
	}
	hasDelta := false
	for _, event := range events {
		if event.Type == application.AssistantEventDelta && event.Delta == "已读取主机列表" {
			hasDelta = true
		}
	}
	if !hasDelta {
		t.Fatalf("streaming delta event missing: %+v", events)
	}
	conv := f.services.Assistant.Conversation("conv-tool")
	if conv.Running || len(conv.Messages) != 4 {
		t.Fatalf("conversation snapshot = %+v", conv)
	}
	if conv.Messages[1].Role != application.AssistantRoleAssistant || len(conv.Messages[1].ToolCalls) != 1 ||
		conv.Messages[2].Role != application.AssistantRoleTool || conv.Messages[3].Content != "已读取主机列表" {
		t.Fatalf("conversation messages = %+v", conv.Messages)
	}
	if conv.Messages[3].ProviderID != "p1" || conv.Messages[3].ProviderName != "Primary" || conv.Messages[3].Model != "test-model" {
		t.Fatalf("assistant message metadata = %+v", conv.Messages[3])
	}
	records := f.records()
	foundModel := false
	foundTool := false
	for _, record := range records {
		raw, _ := json.Marshal(record)
		if strings.Contains(string(raw), apiKey) {
			t.Fatalf("audit record leaked model API key: %s", raw)
		}
		if record.Tool == "assistant.model" && record.Status == model.AuditStatusSuccess &&
			record.Client == "assistant:conv-tool" && record.AuthMode == "assistant" {
			if !strings.Contains(record.ArgumentsSummary, "provider=p1") || !strings.Contains(record.ArgumentsSummary, "protocol=openai-chat") ||
				!strings.Contains(record.ArgumentsSummary, "model=test-model") {
				t.Fatalf("assistant model audit summary = %q", record.ArgumentsSummary)
			}
			foundModel = true
		}
		if record.Tool == ai.ToolListHosts && record.Status == model.AuditStatusSuccess &&
			record.Client == "assistant:conv-tool" && record.AuthMode == "assistant" {
			foundTool = true
		}
	}
	if !foundModel || !foundTool {
		t.Fatalf("assistant audit missing model=%t tool=%t: %+v", foundModel, foundTool, records)
	}
}

func TestAssistantUsesGlobalApprovalAndPolicy(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyApproval })
	f.seedHost()
	f.ai.SetUIAvailable(true)
	f.assistantModel.Enqueue(assistantToolResponse(ai.ToolRunRemoteCommand,
		`{"host_id":"h1","command":"uname -a"}`), nil)
	f.assistantModel.Enqueue(assistantTextResponse("命令已完成"), nil)

	done := make(chan error, 1)
	go func() {
		done <- f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
			ConversationID: "conv-approval", SessionKey: "pane-approval", Prompt: "查看系统信息",
			Context: application.AssistantChatContext{TargetHostID: "h1", TargetHostLabel: "vmiss"},
		}, nil)
	}()
	pending := f.waitPending(1)
	if pending[0].Client != "assistant:conv-approval" || pending[0].AuthMode != "assistant" ||
		pending[0].Tool != ai.ToolRunRemoteCommand {
		t.Fatalf("assistant approval request = %+v", pending[0])
	}
	if !f.ai.Approval().Resolve(pending[0].ID, ai.ApprovalAllowOnce) {
		t.Fatal("resolve assistant approval failed")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("approved assistant chat: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("assistant chat did not finish after approval")
	}
	if len(f.exec.Calls) != 1 || f.exec.Calls[0].Command != "uname -a" {
		t.Fatalf("approved tool execution = %+v", f.exec.Calls)
	}
	records := f.records()
	found := false
	for _, record := range records {
		if record.Tool == ai.ToolRunRemoteCommand && record.Client == "assistant:conv-approval" &&
			record.ApprovalMode == ai.ApprovalApprovedOnce {
			found = true
		}
	}
	if !found {
		t.Fatalf("assistant tool approval audit missing: %+v", records)
	}

	// A denied approval must return a structured tool error to the model and
	// never execute the command.
	f2 := newAITestFixture(t)
	enableAssistantForTest(t, f2, func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyApproval })
	f2.seedHost()
	f2.ai.SetUIAvailable(true)
	f2.assistantModel.Enqueue(assistantToolResponse(ai.ToolRunRemoteCommand,
		`{"host_id":"h1","command":"rm -rf /tmp/nope"}`), nil)
	f2.assistantModel.Enqueue(assistantTextResponse("请求被拒绝"), nil)
	done2 := make(chan error, 1)
	go func() {
		done2 <- f2.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
			ConversationID: "conv-deny", Prompt: "执行命令",
		}, nil)
	}()
	denied := f2.waitPending(1)
	if !f2.ai.Approval().Resolve(denied[0].ID, ai.ApprovalDeny) {
		t.Fatal("deny assistant approval failed")
	}
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("denied assistant chat: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("assistant chat did not finish after denial")
	}
	if len(f2.exec.Calls) != 0 {
		t.Fatalf("denied command executed: %+v", f2.exec.Calls)
	}
	requests := f2.assistantModel.Requests()
	if len(requests) != 2 || !strings.Contains(requests[1].Messages[len(requests[1].Messages)-1].Content, string(ai.ErrCodeApprovalDenied)) {
		t.Fatalf("denied tool result not sent to model: %+v", requests)
	}

	// Read-only policy must remove mutating tools from the model tool catalog.
	f3 := newAITestFixture(t)
	enableAssistantForTest(t, f3, func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyReadOnly })
	f3.assistantModel.Enqueue(assistantTextResponse("only read tools"), nil)
	if err := f3.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-readonly", Prompt: "能做什么",
	}, nil); err != nil {
		t.Fatalf("read-only assistant chat: %v", err)
	}
	for _, spec := range f3.assistantModel.Requests()[0].Tools {
		if ai.IsMutating(spec.Risk) {
			t.Fatalf("read-only assistant exposed mutating tool %s", spec.Name)
		}
	}
}

func TestAssistantMultiProviderStorageAndSwitching(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, nil)
	const key1 = "sk-provider-one-secret-0123456789"
	const key2 = "sk-provider-two-secret-9876543210"
	if err := f.services.Assistant.SetProviderAPIKey("p1", key1); err != nil {
		t.Fatal(err)
	}
	second, err := f.services.Assistant.SaveProvider(testAssistantProvider(
		"", "Anthropic", model.AssistantProtocolAnthropic,
		model.DefaultAssistantBaseURLAnthropic, "claude-test", false))
	if err != nil {
		t.Fatalf("save second provider: %v", err)
	}
	if second.ID == "" || second.ID == "p1" {
		t.Fatalf("generated provider id = %q", second.ID)
	}
	if err := f.services.Assistant.SetProviderAPIKey(second.ID, key2); err != nil {
		t.Fatal(err)
	}

	status := f.services.Assistant.Status()
	if status.ActiveProviderID != "p1" || status.ProviderCount != 2 || len(status.Providers) != 2 ||
		status.KeyStorage != application.AssistantKeyStorageBolt || !status.ActiveKeyConfigured {
		t.Fatalf("multi-provider status = %+v", status)
	}
	if remaining, err := f.services.Credentials.Get("assistant#provider#p1#api_key"); err != nil || remaining != key1 {
		t.Fatalf("bbolt provider key = %q, %v", remaining, err)
	}
	if len(f.keyring.Values) != 0 {
		t.Fatalf("assistant API keys were written to the OS keyring: %v", f.keyring.Values)
	}
	settings, err := f.services.Settings.Get()
	if err != nil {
		t.Fatal(err)
	}
	settingsJSON, _ := json.Marshal(settings)
	if strings.Contains(string(settingsJSON), key1) || strings.Contains(string(settingsJSON), key2) ||
		strings.Contains(strings.ToLower(string(settingsJSON)), "apikey") {
		t.Fatalf("provider API key leaked into settings JSON: %s", settingsJSON)
	}

	if err := f.services.Assistant.SetActiveProvider(second.ID); err != nil {
		t.Fatal(err)
	}
	status = f.services.Assistant.Status()
	if status.ActiveProviderID != second.ID || status.ActiveProviderName != "Anthropic" || !status.ActiveKeyConfigured {
		t.Fatalf("switched provider status = %+v", status)
	}
	f.assistantModel.Enqueue(assistantTextResponse("ok"), nil)
	if err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-switch", Prompt: "hello",
	}, nil); err != nil {
		t.Fatal(err)
	}
	request := f.assistantModel.Requests()[0]
	if request.ProviderID != second.ID || request.Protocol != model.AssistantProtocolAnthropic ||
		request.APIKey != key2 || request.Streaming {
		t.Fatalf("switched provider request = %+v", request)
	}

	// Changing the active provider while a turn is running must not mutate the
	// provider captured for that turn; the next turn uses the new provider.
	f2 := newAITestFixture(t)
	enableAssistantForTest(t, f2, nil)
	second2, err := f2.services.Assistant.SaveProvider(testAssistantProvider(
		"p2", "Secondary", model.AssistantProtocolGemini,
		model.DefaultAssistantBaseURLGemini, "gemini-test", true))
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	f2.assistantModel.ChatFunc = func(ctx context.Context, req application.AssistantModelRequest, _ func(string)) (application.AssistantModelResponse, error) {
		once.Do(func() { close(started) })
		if req.ProviderID == "p1" {
			<-release
		}
		return assistantTextResponse("provider=" + req.ProviderID), nil
	}
	done := make(chan error, 1)
	go func() {
		done <- f2.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
			ConversationID: "conv-inflight", Prompt: "hello",
		}, nil)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("assistant turn did not start")
	}
	if err := f2.services.Assistant.SetActiveProvider(second2.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("in-flight turn failed: %v", err)
	}
	if err := f2.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-after-switch", Prompt: "next",
	}, nil); err != nil {
		t.Fatalf("next turn failed: %v", err)
	}
	requests := f2.assistantModel.Requests()
	if len(requests) != 2 || requests[0].ProviderID != "p1" || requests[1].ProviderID != second2.ID {
		t.Fatalf("provider switching requests = %+v", requests)
	}

	// Deleting the active provider falls back to the remaining provider and
	// removes its API key from bbolt.
	if err := f.services.Assistant.DeleteProvider(second.ID); err != nil {
		t.Fatal(err)
	}
	status = f.services.Assistant.Status()
	if status.ProviderCount != 1 || status.ActiveProviderID != "p1" {
		t.Fatalf("status after delete = %+v", status)
	}
	if key, _ := f.services.Credentials.Get("assistant#provider#" + second.ID + "#api_key"); key != "" {
		t.Fatalf("deleted provider key remained in bbolt: %q", key)
	}
}

func TestAssistantProviderValidationAndCorruptionStatus(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, nil)

	invalid := []model.AssistantProviderProfile{
		{ID: "bad id", Name: "x", Protocol: model.AssistantProtocolOpenAIChat, BaseURL: "https://model.example/v1", Model: "m", TimeoutSecs: 10, MaxOutput: 128, MaxToolRounds: 2},
		{ID: "p2", Name: "x", Protocol: "bogus", BaseURL: "https://model.example/v1", Model: "m", TimeoutSecs: 10, MaxOutput: 128, MaxToolRounds: 2},
		{ID: "p2", Name: "x", Protocol: model.AssistantProtocolOpenAIChat, BaseURL: "http://model.example/v1", Model: "m", TimeoutSecs: 10, MaxOutput: 128, MaxToolRounds: 2},
		{ID: "p2", Name: "x", Protocol: model.AssistantProtocolOpenAIChat, BaseURL: "https://model.example/v1", Model: "", TimeoutSecs: 10, MaxOutput: 128, MaxToolRounds: 2},
		{ID: "p2", Name: "x", Protocol: model.AssistantProtocolOpenAIChat, BaseURL: "https://model.example/v1", Model: "m", TimeoutSecs: 1, MaxOutput: 128, MaxToolRounds: 2},
	}
	for i, profile := range invalid {
		if _, err := f.services.Assistant.SaveProvider(profile); err == nil {
			t.Errorf("invalid profile %d was accepted: %+v", i, profile)
		}
	}
	if err := f.services.Assistant.SetProviderAPIKey("missing", "sk-x"); err == nil {
		t.Fatal("API key accepted for unknown provider")
	}
	if err := f.services.Assistant.SetProviderAPIKey("p1", "bad\nkey"); err == nil {
		t.Fatal("control character accepted in API key")
	}
	if err := f.services.Assistant.SetActiveProvider("missing"); err == nil {
		t.Fatal("unknown provider was activated")
	}
	if err := f.services.Assistant.DeleteProvider("missing"); err == nil {
		t.Fatal("unknown provider deletion succeeded")
	}

	// A persisted provider with an empty model is kept by normalization but
	// must surface a configuration error instead of calling the model service.
	f.saveAssistant(func(cfg *model.AssistantSettings) {
		cfg.Providers[0].Model = ""
	})
	status := f.services.Assistant.Status()
	if status.ActiveConfigError == "" || len(status.Providers) != 1 || status.Providers[0].ModelConfigured {
		t.Fatalf("corrupted provider status = %+v", status)
	}
	var events []application.AssistantChatEvent
	err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-corrupt", Prompt: "hi",
	}, func(event application.AssistantChatEvent) { events = append(events, event) })
	if err == nil {
		t.Fatal("corrupted provider chat succeeded")
	}
	if callErr, ok := err.(*application.ToolCallError); !ok || callErr.Code != ai.ErrCodeModelUnavailable {
		t.Fatalf("corrupted provider chat error = %#v", err)
	}
	if len(f.assistantModel.Requests()) != 0 {
		t.Fatal("corrupted provider called the model service")
	}
}

func TestAssistantProviderAllowsExplicitInsecureHTTP(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, nil)
	profile := testAssistantProvider("p2", "Remote HTTP", model.AssistantProtocolOpenAIResponses,
		"http://models.example:11434/v1", "remote-model", true)
	profile.AllowInsecureHTTP = true
	saved, err := f.services.Assistant.SaveProvider(profile)
	if err != nil {
		t.Fatalf("save explicitly allowed HTTP provider: %v", err)
	}
	if !saved.AllowInsecureHTTP || saved.BaseURL != profile.BaseURL {
		t.Fatalf("saved insecure provider = %+v", saved)
	}
	cfg, err := f.services.Settings.Get()
	if err != nil {
		t.Fatal(err)
	}
	var stored model.AssistantProviderProfile
	for _, provider := range cfg.Assistant.Providers {
		if provider.ID == saved.ID {
			stored = provider
		}
	}
	if !stored.AllowInsecureHTTP || stored.BaseURL != profile.BaseURL {
		t.Fatalf("persisted insecure provider = %+v", stored)
	}
	if err := f.services.Assistant.SetActiveProvider(saved.ID); err != nil {
		t.Fatal(err)
	}
	status := f.services.Assistant.Status()
	found := false
	for _, provider := range status.Providers {
		if provider.ID == saved.ID {
			found = true
			if !provider.AllowInsecureHTTP || !provider.ModelConfigured || provider.ConfigError != "" {
				t.Fatalf("insecure provider status = %+v", provider)
			}
		}
	}
	if !found {
		t.Fatalf("insecure provider missing from status: %+v", status)
	}

	f.assistantModel.Enqueue(assistantTextResponse("ok"), nil)
	if err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-insecure-http", Prompt: "hi",
	}, nil); err != nil {
		t.Fatalf("chat with explicitly allowed HTTP provider: %v", err)
	}
	requests := f.assistantModel.Requests()
	if len(requests) != 1 || requests[0].BaseURL != profile.BaseURL || !requests[0].AllowInsecureHTTP {
		t.Fatalf("model request did not carry insecure HTTP opt-in: %+v", requests)
	}
}

func TestAssistantStreamingToggleAndToolRoundLimit(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, nil)
	if _, err := f.services.Assistant.SaveProvider(testAssistantProvider(
		"p1", "Primary", model.AssistantProtocolOpenAIChat,
		"https://model.example/v1", "test-model", false)); err != nil {
		t.Fatal(err)
	}
	f.assistantModel.Enqueue(assistantTextResponse("non-streaming"), nil)
	if err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-non-stream", Prompt: "hi",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if request := f.assistantModel.Requests()[0]; request.Streaming {
		t.Fatalf("explicit streaming=false was not forwarded: %+v", request)
	}

	if _, err := f.services.Assistant.SaveProvider(testAssistantProvider(
		"p1", "Primary", model.AssistantProtocolOpenAIChat,
		"https://model.example/v1", "test-model", true)); err != nil {
		t.Fatal(err)
	}
	f.assistantModel.Enqueue(assistantTextResponse("streaming"), nil)
	if err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-stream", Prompt: "hi",
	}, nil); err != nil {
		t.Fatal(err)
	}
	requests := f.assistantModel.Requests()
	if !requests[len(requests)-1].Streaming {
		t.Fatalf("streaming=true was not forwarded: %+v", requests[len(requests)-1])
	}

	// The provider allows one tool round plus a final no-tool answer round.
	enableAssistantForTest(t, f, nil)
	if _, err := f.services.Assistant.SaveProvider(testAssistantProvider(
		"p1", "Primary", model.AssistantProtocolOpenAIChat,
		"https://model.example/v1", "test-model", true)); err != nil {
		t.Fatal(err)
	}
	f.saveAssistant(func(cfg *model.AssistantSettings) { cfg.Providers[0].MaxToolRounds = 1 })
	f.assistantModel.Enqueue(assistantToolResponse(ai.ToolListHosts, `{"limit":1}`), nil)
	f.assistantModel.Enqueue(assistantToolResponse(ai.ToolListHosts, `{"limit":1}`), nil)
	err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-rounds", Prompt: "loop",
	}, nil)
	if err == nil {
		t.Fatal("tool round limit was not enforced")
	}
	if callErr, ok := err.(*application.ToolCallError); !ok || callErr.Code != ai.ErrCodeModelBadResponse {
		t.Fatalf("tool round error = %#v", err)
	}
}

func TestAssistantCancelResetDisableAndErrors(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, nil)
	started := make(chan struct{})
	f.assistantModel.ChatFunc = func(ctx context.Context, _ application.AssistantModelRequest, _ func(string)) (application.AssistantModelResponse, error) {
		close(started)
		<-ctx.Done()
		return application.AssistantModelResponse{}, ctx.Err()
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
			ConversationID: "conv-cancel", Prompt: "等待取消",
		}, nil)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("assistant model request did not start")
	}
	if err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-cancel", Prompt: "并发请求",
	}, nil); err == nil {
		t.Fatal("concurrent assistant turn was not rejected")
	} else if callErr, ok := err.(*application.ToolCallError); !ok || callErr.Code != ai.ErrCodeAssistantBusy {
		t.Fatalf("busy error = %#v", err)
	}
	f.services.Assistant.CancelConversation("conv-cancel")
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("cancelled assistant turn returned nil")
		}
		if callErr, ok := err.(*application.ToolCallError); !ok || callErr.Code != ai.ErrCodeCancelled {
			t.Fatalf("cancelled assistant error = %#v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("assistant cancellation did not return")
	}
	if conv := f.services.Assistant.Conversation("conv-cancel"); conv.Running {
		t.Fatalf("cancelled conversation still running: %+v", conv)
	}
	f.ai.Policy().AllowSession("assistant:conv-cancel", "assistant:conv-cancel", ai.ToolListHosts, "host:*", `{}`)
	if f.ai.Policy().GrantCount() != 1 {
		t.Fatal("assistant session grant was not stored")
	}
	f.services.Assistant.ResetConversation("conv-cancel")
	if f.ai.Policy().GrantCount() != 0 || len(f.services.Assistant.Conversation("conv-cancel").Messages) != 0 {
		t.Fatalf("reset left grant=%d messages=%+v", f.ai.Policy().GrantCount(), f.services.Assistant.Conversation("conv-cancel").Messages)
	}

	// Disabling the assistant persists the switch and cancels running turns.
	started2 := make(chan struct{})
	f.assistantModel.ChatFunc = func(ctx context.Context, _ application.AssistantModelRequest, _ func(string)) (application.AssistantModelResponse, error) {
		close(started2)
		<-ctx.Done()
		return application.AssistantModelResponse{}, ctx.Err()
	}
	errCh2 := make(chan error, 1)
	go func() {
		errCh2 <- f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
			ConversationID: "conv-disable", Prompt: "run",
		}, nil)
	}()
	select {
	case <-started2:
	case <-time.After(3 * time.Second):
		t.Fatal("assistant request did not start before disable")
	}
	if err := f.services.Assistant.SetBuiltinAssistantEnabled(false); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errCh2:
		if err == nil {
			t.Fatal("disabled assistant turn returned nil")
		}
		if callErr, ok := err.(*application.ToolCallError); !ok || callErr.Code != ai.ErrCodeCancelled {
			t.Fatalf("disabled running turn error = %#v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("disable did not cancel the running turn")
	}
	settings, err := f.services.Settings.Get()
	if err != nil || settings.Assistant.BuiltinAssistantEnabled {
		t.Fatalf("assistant disable was not persisted: %+v, %v", settings.Assistant, err)
	}
	if err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-off", Prompt: "hi",
	}, nil); err == nil {
		t.Fatal("disabled assistant accepted a chat")
	} else if callErr, ok := err.(*application.ToolCallError); !ok || callErr.Code != ai.ErrCodeAssistantDisabled {
		t.Fatalf("disabled assistant error = %#v", err)
	}

	f2 := newAITestFixture(t)
	enableAssistantForTest(t, f2, nil)
	if err := f2.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-empty", Prompt: "   ",
	}, nil); err == nil {
		t.Fatal("empty prompt without context was accepted")
	} else if callErr, ok := err.(*application.ToolCallError); !ok || callErr.Code != ai.ErrCodeInvalidArgument {
		t.Fatalf("empty prompt error = %#v", err)
	}
}

func TestAssistantPartialStreamPreservedOnStopButNotAfterReset(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, nil)
	streamed := make(chan struct{})
	f.assistantModel.ChatFunc = func(ctx context.Context, _ application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
		onText("partial answer")
		close(streamed)
		<-ctx.Done()
		return application.AssistantModelResponse{}, ctx.Err()
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
			ConversationID: "conv-partial", Prompt: "stream",
		}, nil)
	}()
	select {
	case <-streamed:
	case <-time.After(3 * time.Second):
		t.Fatal("model did not stream")
	}
	// Give the cancellation path a moment to observe the registered call.
	deadline := time.Now().Add(3 * time.Second)
	for !f.services.Assistant.Conversation("conv-partial").Running {
		if time.Now().After(deadline) {
			t.Fatal("conversation never reported running")
		}
		time.Sleep(time.Millisecond)
	}
	f.services.Assistant.CancelConversation("conv-partial")
	if err := <-errCh; err == nil {
		t.Fatal("cancelled turn returned nil")
	}
	conv := f.services.Assistant.Conversation("conv-partial")
	if len(conv.Messages) != 2 || conv.Messages[1].Role != application.AssistantRoleAssistant ||
		conv.Messages[1].Content != "partial answer" || !conv.Messages[1].IsError {
		t.Fatalf("partial messages after stop = %+v", conv.Messages)
	}

	// Reset while a turn is in flight must not resurrect the cleared session.
	streamed2 := make(chan struct{})
	f.assistantModel.ChatFunc = func(ctx context.Context, _ application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
		onText("will be reset")
		close(streamed2)
		<-ctx.Done()
		return application.AssistantModelResponse{}, ctx.Err()
	}
	errCh2 := make(chan error, 1)
	go func() {
		errCh2 <- f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
			ConversationID: "conv-reset-race", Prompt: "stream",
		}, nil)
	}()
	select {
	case <-streamed2:
	case <-time.After(3 * time.Second):
		t.Fatal("reset-race model did not stream")
	}
	deadline = time.Now().Add(3 * time.Second)
	for !f.services.Assistant.Conversation("conv-reset-race").Running {
		if time.Now().After(deadline) {
			t.Fatal("reset-race conversation never reported running")
		}
		time.Sleep(time.Millisecond)
	}
	f.services.Assistant.ResetConversation("conv-reset-race")
	select {
	case err := <-errCh2:
		if err == nil {
			t.Fatal("reset turn returned nil")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reset turn did not return")
	}
	if conv := f.services.Assistant.Conversation("conv-reset-race"); len(conv.Messages) != 0 {
		t.Fatalf("reset turn resurrected messages: %+v", conv.Messages)
	}
}

func TestAssistantBoundsReplyAndConversationSize(t *testing.T) {
	f := newAITestFixture(t)
	enableAssistantForTest(t, f, nil)
	huge := strings.Repeat("x", 70<<10)
	f.assistantModel.Enqueue(assistantTextResponse(huge), nil)
	if err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
		ConversationID: "conv-large-reply", Prompt: "big",
	}, nil); err != nil {
		t.Fatal(err)
	}
	conv := f.services.Assistant.Conversation("conv-large-reply")
	if len(conv.Messages) != 2 || len(conv.Messages[1].Content) > (64<<10)+len("…") ||
		!strings.HasSuffix(conv.Messages[1].Content, "…") {
		t.Fatalf("large reply not bounded: messages=%d bytes=%d", len(conv.Messages), len(conv.Messages[1].Content))
	}

	for i := 0; i < 101; i++ {
		f.assistantModel.Enqueue(assistantTextResponse("ok"), nil)
		if err := f.services.Assistant.Chat(context.Background(), application.AssistantChatRequest{
			ConversationID: "conv-bounded", Prompt: "turn",
		}, nil); err != nil {
			t.Fatalf("turn %d: %v", i, err)
		}
	}
	if got := len(f.services.Assistant.Conversation("conv-bounded").Messages); got != 200 {
		t.Fatalf("bounded conversation messages = %d, want 200", got)
	}
}
