// Package modelapi implements the OpenAI-compatible Chat Completions adapter
// used by the built-in session assistant. It only talks to the configured
// model service; SSH, SFTP, policy, approval and audit remain in mterm.
package modelapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

const (
	maxModelResponseBytes = 4 << 20
	maxModelSSELineBytes  = 1 << 20
	maxModelErrorBytes    = 64 << 10
)

// OpenAICompatible implements application.AssistantModelPort over the
// OpenAI-compatible /chat/completions protocol, including streaming and tool
// calls. The configurable base URL covers OpenAI, compatible hosted providers,
// LM Studio and Ollama's /v1 endpoint.
type OpenAICompatible struct {
	HTTPClient *http.Client
}

func NewOpenAICompatible() *OpenAICompatible {
	return &OpenAICompatible{HTTPClient: newModelHTTPClient()}
}

func newModelHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyFromEnvironment
	transport.ForceAttemptHTTP2 = true
	transport.MaxIdleConns = 16
	transport.IdleConnTimeout = 90 * time.Second
	transport.TLSHandshakeTimeout = 10 * time.Second
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (c *OpenAICompatible) client() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type openAIRequest struct {
	Model      string          `json:"model"`
	Messages   []openAIMessage `json:"messages"`
	Tools      []openAITool    `json:"tools,omitempty"`
	ToolChoice string          `json:"tool_choice,omitempty"`
	Stream     bool            `json:"stream"`
	MaxTokens  int             `json:"max_tokens,omitempty"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openAIToolCall struct {
	ID       string         `json:"id,omitempty"`
	Type     string         `json:"type,omitempty"`
	Function openAIFunction `json:"function"`
}

type openAIFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Arguments   string         `json:"arguments,omitempty"`
}

type openAITool struct {
	Type     string         `json:"type"`
	Function openAIFunction `json:"function"`
}

func toOpenAIMessages(messages []application.AssistantMessage) []openAIMessage {
	out := make([]openAIMessage, 0, len(messages))
	for _, message := range messages {
		item := openAIMessage{Role: message.Role}
		if message.Content != "" {
			item.Content = message.Content
		}
		if message.Role == application.AssistantRoleTool {
			item.ToolCallID = message.ToolCallID
		}
		if len(message.ToolCalls) > 0 {
			item.ToolCalls = make([]openAIToolCall, 0, len(message.ToolCalls))
			for _, call := range message.ToolCalls {
				args := call.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				item.ToolCalls = append(item.ToolCalls, openAIToolCall{
					ID: call.ID, Type: "function",
					Function: openAIFunction{Name: call.Name, Parameters: nil},
				})
				item.ToolCalls[len(item.ToolCalls)-1].Function.Arguments = args
			}
		}
		out = append(out, item)
	}
	return out
}

func toOpenAITools(tools []ai.ToolSpec) []openAITool {
	out := make([]openAITool, 0, len(tools))
	for _, spec := range tools {
		out = append(out, openAITool{
			Type: "function",
			Function: openAIFunction{
				Name: spec.Name, Description: spec.Description, Parameters: spec.InputSchema,
			},
		})
	}
	return out
}

// Chat sends one Chat Completions request. Streaming SSE is preferred; a
// JSON response is accepted as a compatibility fallback for servers that
// ignore stream=true.
func (c *OpenAICompatible) Chat(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := model.ValidateAssistantModelBaseURL(req.BaseURL, req.AllowInsecureHTTP); err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: err.Error()}
	}
	if strings.TrimSpace(req.Model) == "" {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: "模型名称不能为空"}
	}
	endpoint, err := chatCompletionsEndpoint(req.BaseURL)
	if err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: err.Error()}
	}
	payload := openAIRequest{
		Model: req.Model, Messages: toOpenAIMessages(req.Messages), Stream: req.Streaming, MaxTokens: req.MaxOutput,
	}
	if len(req.Tools) > 0 {
		payload.Tools = toOpenAITools(req.Tools)
		payload.ToolChoice = "auto"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "编码模型请求失败"}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: "创建模型请求失败"}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream, application/json")
	httpReq.Header.Set("User-Agent", "mterm-ai-assistant")
	if req.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+req.APIKey)
	}
	resp, err := c.client().Do(httpReq)
	if err != nil {
		return application.AssistantModelResponse{}, modelTransportError(ctx, err, req.APIKey)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxModelErrorBytes))
		return application.AssistantModelResponse{}, modelHTTPError(resp.StatusCode, data, req.APIKey)
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return parseModelStream(ctx, resp.Body, onText, req.APIKey)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxModelResponseBytes+1))
	if err != nil {
		return application.AssistantModelResponse{}, modelTransportError(ctx, err, req.APIKey)
	}
	if len(data) > maxModelResponseBytes {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型响应超过上限"}
	}
	return parseModelJSON(ctx, data, onText, req.APIKey)
}

func chatCompletionsEndpoint(base string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return "", errors.New("模型服务地址无效")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/chat/completions") {
		u.Path += "/chat/completions"
	}
	return u.String(), nil
}

func modelTransportError(ctx context.Context, err error, apiKey string) error {
	if ctx != nil && ctx.Err() != nil {
		return fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
	}
	message := redactSecret(ai.SafeErrorMessage(err), apiKey)
	return &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: "连接模型服务失败: " + message, Cause: err}
}

func modelHTTPError(status int, body []byte, apiKey string) error {
	detail := redactSecret(ai.RedactSafe(strings.TrimSpace(string(body))), apiKey)
	if len(detail) > 512 {
		detail = truncateModelText(detail, 512) + "…"
	}
	var message string
	var code ai.ErrorCode
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		code = ai.ErrCodeModelAuthFailed
		message = "模型服务认证失败"
	case status == http.StatusTooManyRequests:
		code = ai.ErrCodeModelRateLimited
		message = "模型服务请求过于频繁"
	case status >= 500:
		code = ai.ErrCodeModelUnavailable
		message = "模型服务暂时不可用"
	default:
		code = ai.ErrCodeModelUnavailable
		message = fmt.Sprintf("模型服务返回 HTTP %d", status)
	}
	if detail != "" {
		message += ": " + detail
	}
	return &application.ToolCallError{Code: code, Message: message}
}

func redactSecret(text, secret string) string {
	if secret != "" {
		text = strings.ReplaceAll(text, secret, "[REDACTED]")
	}
	return ai.RedactSafe(text)
}

type openAIStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content   json.RawMessage `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *openAIError `json:"error"`
}

type openAIError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

func parseModelStream(ctx context.Context, reader io.Reader, onText func(string), apiKey string) (application.AssistantModelResponse, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), maxModelSSELineBytes)
	var content strings.Builder
	calls := map[int]*openAIToolCall{}
	finishReason := ""
	for scanner.Scan() {
		if ctx.Err() != nil {
			return application.AssistantModelResponse{}, fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
		}
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型流式响应格式无效"}
		}
		if chunk.Error != nil {
			return application.AssistantModelResponse{}, modelAPIError(chunk.Error, apiKey)
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
			if text, ok := decodeModelContent(choice.Delta.Content); ok && text != "" {
				content.WriteString(text)
				if onText != nil {
					onText(text)
				}
			}
			for _, part := range choice.Delta.ToolCalls {
				call := calls[part.Index]
				if call == nil {
					call = &openAIToolCall{Type: "function"}
					calls[part.Index] = call
				}
				if part.ID != "" {
					call.ID = part.ID
				}
				if part.Type != "" {
					call.Type = part.Type
				}
				if part.Function.Name != "" {
					call.Function.Name = part.Function.Name
				}
				call.Function.Arguments += part.Function.Arguments
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return application.AssistantModelResponse{}, fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
		}
		if errors.Is(err, bufio.ErrTooLong) {
			return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型流式响应超过上限"}
		}
		return application.AssistantModelResponse{}, modelTransportError(ctx, err, apiKey)
	}
	if ctx.Err() != nil {
		return application.AssistantModelResponse{}, fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
	}
	return application.AssistantModelResponse{
		Message:      assistantMessageFromParts(content.String(), calls),
		FinishReason: finishReason,
	}, nil
}

func parseModelJSON(ctx context.Context, data []byte, onText func(string), apiKey string) (application.AssistantModelResponse, error) {
	if ctx.Err() != nil {
		return application.AssistantModelResponse{}, fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
	}
	var response struct {
		Choices []struct {
			Message struct {
				Content   json.RawMessage `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Error *openAIError `json:"error"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型响应格式无效"}
	}
	if response.Error != nil {
		return application.AssistantModelResponse{}, modelAPIError(response.Error, apiKey)
	}
	if len(response.Choices) == 0 {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型响应缺少 choices"}
	}
	choice := response.Choices[0]
	content, ok := decodeModelContent(choice.Message.Content)
	if !ok {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型响应 content 格式无效"}
	}
	if content != "" && onText != nil {
		onText(content)
	}
	calls := make(map[int]*openAIToolCall, len(choice.Message.ToolCalls))
	for i, item := range choice.Message.ToolCalls {
		args := decodeModelArguments(item.Function.Arguments)
		calls[i] = &openAIToolCall{
			ID: item.ID, Type: item.Type,
			Function: openAIFunction{Name: item.Function.Name, Parameters: nil},
		}
		calls[i].Function.Arguments = args
	}
	return application.AssistantModelResponse{
		Message:      assistantMessageFromParts(content, calls),
		FinishReason: choice.FinishReason,
	}, nil
}

func decodeModelContent(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, true
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, part := range parts {
			if part.Type == "" || part.Type == "text" {
				b.WriteString(part.Text)
			}
		}
		return b.String(), true
	}
	return "", false
}

func decodeModelArguments(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "{}"
	}
	var value string
	if err := json.Unmarshal(raw, &value); err == nil {
		if strings.TrimSpace(value) == "" {
			return "{}"
		}
		return value
	}
	return string(raw)
}

func assistantMessageFromParts(content string, calls map[int]*openAIToolCall) application.AssistantMessage {
	message := application.AssistantMessage{Role: application.AssistantRoleAssistant, Content: content}
	if len(calls) == 0 {
		return message
	}
	maxIndex := -1
	for index := range calls {
		if index > maxIndex {
			maxIndex = index
		}
	}
	message.ToolCalls = make([]application.AssistantToolCall, 0, len(calls))
	for index := 0; index <= maxIndex; index++ {
		call := calls[index]
		if call == nil {
			continue
		}
		args := strings.TrimSpace(call.Function.Arguments)
		if args == "" {
			args = "{}"
		}
		message.ToolCalls = append(message.ToolCalls, application.AssistantToolCall{
			ID: call.ID, Name: call.Function.Name, Arguments: args,
		})
	}
	return message
}

func modelAPIError(apiErr *openAIError, apiKey string) error {
	message := "模型服务返回错误"
	code := ai.ErrCodeModelBadResponse
	if apiErr != nil && strings.TrimSpace(apiErr.Message) != "" {
		message += ": " + redactSecret(ai.SafeErrorMessage(errors.New(apiErr.Message)), apiKey)
		switch strings.ToLower(strings.TrimSpace(apiErr.Type)) {
		case "authentication_error", "permission_error", "invalid_api_key":
			code = ai.ErrCodeModelAuthFailed
		case "rate_limit_error", "overloaded_error":
			code = ai.ErrCodeModelRateLimited
		case "api_error", "server_error":
			code = ai.ErrCodeModelUnavailable
		}
	}
	return &application.ToolCallError{Code: code, Message: message}
}

func truncateModelText(text string, maxBytes int) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

var _ application.AssistantModelPort = (*OpenAICompatible)(nil)
