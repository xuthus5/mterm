package modelapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

const testAPIKey = "sk-model-secret-0123456789"

type modelRoundTripFunc func(*http.Request) (*http.Response, error)

func (f modelRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testTools() []ai.ToolSpec {
	return []ai.ToolSpec{{
		Name: "list_hosts", Description: "List hosts", Risk: ai.RiskL0,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"limit": map[string]any{"type": "integer", "description": "max rows", "minimum": 1, "maximum": 100},
			},
		},
	}}
}

func decodeRequestBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode request body %s: %v", raw, err)
	}
	return payload
}

func assertToolCallError(t *testing.T, err error, want ai.ErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %s, got nil", want)
	}
	var callErr *application.ToolCallError
	if !errors.As(err, &callErr) {
		t.Fatalf("error %T %v is not ToolCallError", err, err)
	}
	if callErr.Code != want {
		t.Fatalf("error code = %s, want %s (%v)", callErr.Code, want, err)
	}
}

func TestOpenAIChatStreamingAndNonStreaming(t *testing.T) {
	t.Run("streaming", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/chat/completions" {
				t.Errorf("path = %q", r.URL.Path)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer "+testAPIKey {
				t.Errorf("authorization header = %q", got)
			}
			payload := decodeRequestBody(t, r)
			if payload["stream"] != true || payload["model"] != "gpt-test" {
				t.Errorf("streaming payload = %#v", payload)
			}
			tools, _ := payload["tools"].([]any)
			if len(tools) != 1 || payload["tool_choice"] != "auto" {
				t.Errorf("tools payload = %#v", payload["tools"])
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"list_hosts\",\"arguments\":\"{\\\"limit\\\":\"}}]}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"5}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		}))
		defer server.Close()

		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIChat, BaseURL: server.URL + "/v1", Model: "gpt-test",
			APIKey: testAPIKey, Streaming: true,
			Messages: []application.AssistantMessage{
				{Role: application.AssistantRoleSystem, Content: "sys"},
				{Role: application.AssistantRoleUser, Content: "hello"},
			},
			Tools: testTools(), MaxOutput: 512,
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil {
			t.Fatalf("chat: %v", err)
		}
		if strings.Join(deltas, "") != "hello" {
			t.Fatalf("deltas = %v", deltas)
		}
		if resp.Message.Content != "hello" || resp.FinishReason != "tool_calls" {
			t.Fatalf("response = %+v", resp)
		}
		if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "call_1" ||
			resp.Message.ToolCalls[0].Name != "list_hosts" || resp.Message.ToolCalls[0].Arguments != `{"limit":5}` {
			t.Fatalf("tool calls = %+v", resp.Message.ToolCalls)
		}
	})

	t.Run("non-streaming", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			payload := decodeRequestBody(t, r)
			if payload["stream"] != false {
				t.Errorf("stream = %#v, want false", payload["stream"])
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"done","tool_calls":[{"id":"call_2","type":"function","function":{"name":"list_hosts","arguments":"{\"limit\":2}"}}]},"finish_reason":"stop"}]}`)
		}))
		defer server.Close()

		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIChat, BaseURL: server.URL, Model: "gpt-test",
			APIKey: testAPIKey, Streaming: false,
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil {
			t.Fatalf("chat: %v", err)
		}
		if resp.Message.Content != "done" || len(deltas) != 1 || deltas[0] != "done" {
			t.Fatalf("response=%+v deltas=%v", resp, deltas)
		}
		if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Arguments != `{"limit":2}` {
			t.Fatalf("tool calls = %+v", resp.Message.ToolCalls)
		}
	})
}

func TestOpenAIResponsesProtocol(t *testing.T) {
	t.Run("non-streaming", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer "+testAPIKey {
				t.Errorf("path=%q auth=%q", r.URL.Path, r.Header.Get("Authorization"))
			}
			payload := decodeRequestBody(t, r)
			if payload["instructions"] != "system prompt" || payload["stream"] != false || payload["store"] != false {
				t.Errorf("payload = %#v", payload)
			}
			input, _ := payload["input"].([]any)
			if len(input) != 3 {
				t.Errorf("input = %#v", payload["input"])
			}
			if len(input) == 3 {
				if input[1].(map[string]any)["type"] != "function_call" || input[2].(map[string]any)["type"] != "function_call_output" {
					t.Errorf("tool input mapping = %#v", input)
				}
			}
			tools, _ := payload["tools"].([]any)
			if len(tools) != 1 || tools[0].(map[string]any)["type"] != "function" || tools[0].(map[string]any)["name"] != "list_hosts" {
				t.Errorf("tools = %#v", payload["tools"])
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"output":[{"type":"message","content":[{"type":"output_text","text":"hosts ready"}]},{"type":"function_call","id":"fc_1","call_id":"call_r1","name":"list_hosts","arguments":"{\"limit\":3}"}]}`)
		}))
		defer server.Close()

		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIResponses, BaseURL: server.URL + "/v1", Model: "gpt-resp",
			APIKey: testAPIKey, Streaming: false,
			Messages: []application.AssistantMessage{
				{Role: application.AssistantRoleSystem, Content: "system prompt"},
				{Role: application.AssistantRoleUser, Content: "list"},
				{Role: application.AssistantRoleAssistant, ToolCalls: []application.AssistantToolCall{{ID: "call_prev", Name: "list_hosts", Arguments: "{}"}}},
				{Role: application.AssistantRoleTool, ToolCallID: "call_prev", Name: "list_hosts", Content: `{"ok":true}`},
			},
			Tools: testTools(),
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil {
			t.Fatalf("chat: %v", err)
		}
		if resp.Message.Content != "hosts ready" || strings.Join(deltas, "") != "hosts ready" {
			t.Fatalf("response=%+v deltas=%v", resp, deltas)
		}
		if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "call_r1" ||
			resp.Message.ToolCalls[0].Arguments != `{"limit":3}` {
			t.Fatalf("tool calls = %+v", resp.Message.ToolCalls)
		}
	})

	t.Run("streaming", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			payload := decodeRequestBody(t, r)
			if payload["stream"] != true {
				t.Errorf("stream = %#v", payload["stream"])
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"part1 \"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"part2\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"call_id\":\"call_s1\",\"name\":\"list_hosts\",\"arguments\":\"{\\\"limit\\\":1}\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"part1 part2\"}]},{\"type\":\"function_call\",\"call_id\":\"call_s1\",\"name\":\"list_hosts\",\"arguments\":\"{\\\"limit\\\":1}\"}]}}\n\n")
		}))
		defer server.Close()

		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIResponses, BaseURL: server.URL + "/v1", Model: "gpt-resp",
			APIKey: testAPIKey, Streaming: true,
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
			Tools:    testTools(),
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil {
			t.Fatalf("chat: %v", err)
		}
		if resp.Message.Content != "part1 part2" || strings.Join(deltas, "") != "part1 part2" {
			t.Fatalf("response=%+v deltas=%v", resp, deltas)
		}
		if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "call_s1" {
			t.Fatalf("tool calls = %+v", resp.Message.ToolCalls)
		}
	})

	t.Run("output_text_done_fallback", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.done\",\"text\":\"final text\"}\n\n")
		}))
		defer server.Close()
		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIResponses, BaseURL: server.URL, Model: "gpt-resp",
			Streaming: true, Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil || resp.Message.Content != "final text" || len(deltas) != 1 {
			t.Fatalf("response=%+v deltas=%v err=%v", resp, deltas, err)
		}
	})
}

func TestAnthropicProtocol(t *testing.T) {
	t.Run("non-streaming", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != testAPIKey ||
				r.Header.Get("anthropic-version") != anthropicVersion {
				t.Errorf("path=%q key=%q version=%q", r.URL.Path, r.Header.Get("x-api-key"), r.Header.Get("anthropic-version"))
			}
			payload := decodeRequestBody(t, r)
			if payload["system"] != "system prompt" || payload["stream"] != false || payload["max_tokens"] != float64(256) {
				t.Errorf("payload = %#v", payload)
			}
			messages, _ := payload["messages"].([]any)
			if len(messages) != 3 {
				t.Fatalf("messages = %#v", payload["messages"])
			}
			last := messages[2].(map[string]any)["content"].([]any)[0].(map[string]any)
			if last["type"] != "tool_result" || last["tool_use_id"] != "call_a1" {
				t.Errorf("tool result block = %#v", last)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"type":"message","content":[{"type":"text","text":"anthropic ok"},{"type":"tool_use","id":"call_a2","name":"list_hosts","input":{"limit":4}}],"stop_reason":"tool_use"}`)
		}))
		defer server.Close()

		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolAnthropic, BaseURL: server.URL, Model: "claude-test",
			APIKey: testAPIKey, Streaming: false, MaxOutput: 256,
			Messages: []application.AssistantMessage{
				{Role: application.AssistantRoleSystem, Content: "system prompt"},
				{Role: application.AssistantRoleUser, Content: "hi"},
				{Role: application.AssistantRoleAssistant, ToolCalls: []application.AssistantToolCall{{ID: "call_a1", Name: "list_hosts", Arguments: "{}"}}},
				{Role: application.AssistantRoleTool, ToolCallID: "call_a1", Name: "list_hosts", Content: `{"ok":true}`},
			},
			Tools: testTools(),
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil {
			t.Fatalf("chat: %v", err)
		}
		if resp.Message.Content != "anthropic ok" || strings.Join(deltas, "") != "anthropic ok" {
			t.Fatalf("response=%+v deltas=%v", resp, deltas)
		}
		if resp.FinishReason != "tool_use" || len(resp.Message.ToolCalls) != 1 ||
			resp.Message.ToolCalls[0].ID != "call_a2" || resp.Message.ToolCalls[0].Arguments != `{"limit":4}` {
			t.Fatalf("tool calls = %+v finish=%q", resp.Message.ToolCalls, resp.FinishReason)
		}
	})

	t.Run("streaming", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			payload := decodeRequestBody(t, r)
			if payload["stream"] != true {
				t.Errorf("stream = %#v", payload["stream"])
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"message_start\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"call_a3\",\"name\":\"list_hosts\",\"input\":{}}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"limit\\\":\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"7}\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
		}))
		defer server.Close()

		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolAnthropic, BaseURL: server.URL + "/v1", Model: "claude-test",
			APIKey: testAPIKey, Streaming: true,
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
			Tools:    testTools(),
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil {
			t.Fatalf("chat: %v", err)
		}
		if resp.Message.Content != "hello" || strings.Join(deltas, "") != "hello" {
			t.Fatalf("response=%+v deltas=%v", resp, deltas)
		}
		if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "call_a3" ||
			resp.Message.ToolCalls[0].Arguments != `{"limit":7}` {
			t.Fatalf("tool calls = %#v", resp.Message.ToolCalls)
		}
	})
}

func TestGeminiProtocol(t *testing.T) {
	t.Run("non-streaming", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1beta/models/gemini-test:generateContent" || r.Header.Get("x-goog-api-key") != testAPIKey {
				t.Errorf("path=%q key=%q", r.URL.Path, r.Header.Get("x-goog-api-key"))
			}
			payload := decodeRequestBody(t, r)
			if payload["systemInstruction"] == nil {
				t.Errorf("system instruction missing: %#v", payload)
			}
			tools, _ := payload["tools"].([]any)
			if len(tools) != 1 {
				t.Fatalf("tools = %#v", payload["tools"])
			}
			decl := tools[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)
			params := decl["parameters"].(map[string]any)
			if params["type"] != "OBJECT" {
				t.Errorf("schema type = %#v, want OBJECT", params["type"])
			}
			limit := params["properties"].(map[string]any)["limit"].(map[string]any)
			if limit["minimum"] != float64(1) || limit["maximum"] != float64(100) {
				t.Errorf("schema constraints lost: %#v", limit)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"gemini ok"},{"functionCall":{"name":"list_hosts","args":{"limit":6}}}]},"finishReason":"STOP"}]}`)
		}))
		defer server.Close()

		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolGemini, BaseURL: server.URL + "/v1beta", Model: "gemini-test",
			APIKey: testAPIKey, Streaming: false,
			Messages: []application.AssistantMessage{
				{Role: application.AssistantRoleSystem, Content: "system prompt"},
				{Role: application.AssistantRoleUser, Content: "hi"},
				{Role: application.AssistantRoleAssistant, ToolCalls: []application.AssistantToolCall{{ID: "x", Name: "list_hosts", Arguments: "{}"}}},
				{Role: application.AssistantRoleTool, Name: "list_hosts", Content: `{"ok":true,"data":{}}`},
			},
			Tools: testTools(),
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil {
			t.Fatalf("chat: %v", err)
		}
		if resp.Message.Content != "gemini ok" || strings.Join(deltas, "") != "gemini ok" {
			t.Fatalf("response=%+v deltas=%v", resp, deltas)
		}
		if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "gemini_call_1" ||
			resp.Message.ToolCalls[0].Arguments != `{"limit":6}` {
			t.Fatalf("tool calls = %+v", resp.Message.ToolCalls)
		}
	})

	t.Run("streaming", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1beta/models/gemini-test:streamGenerateContent" || r.URL.Query().Get("alt") != "sse" {
				t.Errorf("stream endpoint = %q?%s", r.URL.Path, r.URL.RawQuery)
			}
			payload := decodeRequestBody(t, r)
			if _, hasStream := payload["stream"]; hasStream {
				t.Errorf("gemini payload must not include stream: %#v", payload)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"a\"}]}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"b\"},{\"functionCall\":{\"name\":\"list_hosts\",\"args\":{\"limit\":8}}}]},\"finishReason\":\"STOP\"}]}\n\n")
		}))
		defer server.Close()

		var deltas []string
		resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolGemini, BaseURL: server.URL + "/v1beta", Model: "gemini-test",
			APIKey: testAPIKey, Streaming: true,
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
			Tools:    testTools(),
		}, func(delta string) { deltas = append(deltas, delta) })
		if err != nil {
			t.Fatalf("chat: %v", err)
		}
		if resp.Message.Content != "ab" || strings.Join(deltas, "") != "ab" {
			t.Fatalf("response=%+v deltas=%v", resp, deltas)
		}
		if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "gemini_call_1" ||
			resp.Message.ToolCalls[0].Arguments != `{"limit":8}` || resp.FinishReason != "STOP" {
			t.Fatalf("tool calls = %+v finish=%q", resp.Message.ToolCalls, resp.FinishReason)
		}
	})
}

func TestModelAPIHTTPErrorMappingAndRedaction(t *testing.T) {
	cases := []struct {
		status int
		code   ai.ErrorCode
	}{
		{http.StatusUnauthorized, ai.ErrCodeModelAuthFailed},
		{http.StatusForbidden, ai.ErrCodeModelAuthFailed},
		{http.StatusTooManyRequests, ai.ErrCodeModelRateLimited},
		{http.StatusInternalServerError, ai.ErrCodeModelUnavailable},
		{http.StatusBadRequest, ai.ErrCodeModelUnavailable},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("openai-%d", tc.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid key %s"}}`, testAPIKey)
			}))
			defer server.Close()
			_, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
				Protocol: model.AssistantProtocolOpenAIChat, BaseURL: server.URL, Model: "m", APIKey: testAPIKey,
				Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
			}, nil)
			assertToolCallError(t, err, tc.code)
			if strings.Contains(err.Error(), testAPIKey) {
				t.Fatalf("error leaked API key: %v", err)
			}
		})
	}

	t.Run("anthropic-stream-error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"busy %s\"}}\n\n", testAPIKey)
		}))
		defer server.Close()
		_, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolAnthropic, BaseURL: server.URL, Model: "claude", APIKey: testAPIKey,
			Streaming: true, Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, nil)
		assertToolCallError(t, err, ai.ErrCodeModelRateLimited)
		if strings.Contains(err.Error(), testAPIKey) {
			t.Fatalf("error leaked API key: %v", err)
		}
	})

	t.Run("responses-failed-event", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"failed with %s\"}}}\n\n", testAPIKey)
		}))
		defer server.Close()
		_, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIResponses, BaseURL: server.URL, Model: "gpt", APIKey: testAPIKey,
			Streaming: true, Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, nil)
		assertToolCallError(t, err, ai.ErrCodeModelBadResponse)
		if strings.Contains(err.Error(), testAPIKey) {
			t.Fatalf("error leaked API key: %v", err)
		}
	})

	t.Run("gemini-error-body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = fmt.Fprintf(w, `{"error":{"code":429,"message":"quota %s"}}`, testAPIKey)
		}))
		defer server.Close()
		_, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolGemini, BaseURL: server.URL, Model: "gemini", APIKey: testAPIKey,
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, nil)
		assertToolCallError(t, err, ai.ErrCodeModelRateLimited)
		if strings.Contains(err.Error(), testAPIKey) {
			t.Fatalf("error leaked API key: %v", err)
		}
	})
}

func TestModelAPIRedirectCancellationAndValidation(t *testing.T) {
	t.Run("redirect not followed", func(t *testing.T) {
		var followed atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			followed.Add(1)
			_, _ = io.WriteString(w, `{}`)
		}))
		defer target.Close()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		defer server.Close()

		_, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIChat, BaseURL: server.URL, Model: "m",
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, nil)
		assertToolCallError(t, err, ai.ErrCodeModelUnavailable)
		if followed.Load() != 0 {
			t.Fatalf("redirect target was followed %d times", followed.Load())
		}
	})

	t.Run("context deadline", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			server.Close()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()
		_, err := NewRouter().Chat(ctx, application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIChat, BaseURL: server.URL, Model: "m",
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "模型请求已中断") {
			t.Fatalf("deadline error = %v", err)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		defer func() {
			close(release)
			server.Close()
		}()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := NewRouter().Chat(ctx, application.AssistantModelRequest{
			Protocol: model.AssistantProtocolOpenAIChat, BaseURL: server.URL, Model: "m",
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "模型请求已中断") {
			t.Fatalf("cancel error = %v", err)
		}
	})

	t.Run("base url rules", func(t *testing.T) {
		for _, raw := range []string{
			"http://example.com/v1", "ftp://127.0.0.1/v1", "https://user:pass@example.com/v1",
			"https://example.com/v1?x=1", "https://example.com/v1#frag", "not-a-url", " https://bad\x00.example ",
		} {
			if err := model.ValidateAssistantModelBaseURL(raw, false); err == nil {
				t.Errorf("base URL %q was accepted", raw)
			}
		}
		for _, raw := range []string{"https://api.openai.com/v1", "http://127.0.0.1:11434/v1", "http://localhost:8080/v1", "http://[::1]:8080/v1"} {
			if err := model.ValidateAssistantModelBaseURL(raw, false); err != nil {
				t.Errorf("base URL %q was rejected: %v", raw, err)
			}
		}
		if err := model.ValidateAssistantModelBaseURL("http://example.com/v1", true); err != nil {
			t.Errorf("explicitly allowed insecure HTTP base URL was rejected: %v", err)
		}
		_, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
			Protocol: "unsupported", BaseURL: "https://example.com", Model: "m",
			Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
		}, nil)
		assertToolCallError(t, err, ai.ErrCodeModelUnavailable)
	})
}

func TestModelAPIHTTPValidationHonorsProviderOptIn(t *testing.T) {
	protocols := []string{
		model.AssistantProtocolOpenAIChat,
		model.AssistantProtocolOpenAIResponses,
		model.AssistantProtocolAnthropic,
		model.AssistantProtocolGemini,
	}
	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			requests := 0
			var requestedURL string
			client := &http.Client{Transport: modelRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				requestedURL = req.URL.String()
				return &http.Response{
					StatusCode: http.StatusBadGateway,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("upstream unavailable")),
					Request:    req,
				}, nil
			})}
			router := &Router{HTTPClient: client}
			req := application.AssistantModelRequest{
				Protocol: protocol, BaseURL: "http://models.example:8080/v1", Model: "m",
				AllowInsecureHTTP: true,
				Messages: []application.AssistantMessage{{
					Role: application.AssistantRoleUser, Content: "hi",
				}},
			}
			if _, err := router.Chat(context.Background(), req, nil); err == nil {
				t.Fatal("502 response unexpectedly succeeded")
			}
			if requests != 1 || !strings.HasPrefix(requestedURL, "http://models.example:8080/") {
				t.Fatalf("opted-in request was not sent: requests=%d url=%q", requests, requestedURL)
			}

			requests = 0
			req.AllowInsecureHTTP = false
			_, err := router.Chat(context.Background(), req, nil)
			assertToolCallError(t, err, ai.ErrCodeModelUnavailable)
			if requests != 0 {
				t.Fatalf("remote HTTP request was sent without opt-in: requests=%d", requests)
			}
		})
	}
}

func TestModelAPINonStreamingFallsBackWhenServerReturnsSSE(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload := decodeRequestBody(t, r)
		if payload["stream"] != false {
			t.Errorf("stream = %#v", payload["stream"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"fallback\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	resp, err := NewRouter().Chat(context.Background(), application.AssistantModelRequest{
		Protocol: model.AssistantProtocolOpenAIChat, BaseURL: server.URL, Model: "m", Streaming: false,
		Messages: []application.AssistantMessage{{Role: application.AssistantRoleUser, Content: "hi"}},
	}, nil)
	if err != nil || resp.Message.Content != "fallback" {
		t.Fatalf("response=%+v err=%v", resp, err)
	}
}
