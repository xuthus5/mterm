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
	"strings"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

// Router dispatches the protocol-neutral assistant request to the selected
// model service protocol.
type Router struct {
	HTTPClient *http.Client
}

func NewRouter() *Router {
	return &Router{HTTPClient: newModelHTTPClient()}
}

func (r *Router) client() *http.Client {
	if r != nil && r.HTTPClient != nil {
		return r.HTTPClient
	}
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (r *Router) Chat(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	if protocol == "" {
		protocol = model.AssistantProtocolOpenAIChat
	}
	switch protocol {
	case model.AssistantProtocolOpenAIChat:
		return (&OpenAICompatible{HTTPClient: r.client()}).Chat(ctx, req, onText)
	case model.AssistantProtocolOpenAIResponses:
		return r.chatResponses(ctx, req, onText)
	case model.AssistantProtocolAnthropic:
		return r.chatAnthropic(ctx, req, onText)
	case model.AssistantProtocolGemini:
		return r.chatGemini(ctx, req, onText)
	default:
		return application.AssistantModelResponse{}, &application.ToolCallError{
			Code: ai.ErrCodeModelUnavailable, Message: "不支持的模型服务协议: " + protocol,
		}
	}
}

func postModelRequest(ctx context.Context, client *http.Client, endpoint string, payload any, headers map[string]string, apiKey string) (*http.Response, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "编码模型请求失败"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: "创建模型请求失败"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("User-Agent", "mterm-ai-assistant")
	for key, value := range headers {
		if strings.TrimSpace(value) != "" {
			req.Header.Set(key, value)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, modelTransportError(ctx, err, apiKey)
	}
	return resp, nil
}

func readModelResponseSplit(
	ctx context.Context, resp *http.Response, apiKey string,
	onStream, onJSON func(io.Reader) (application.AssistantModelResponse, error),
) (application.AssistantModelResponse, error) {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxModelErrorBytes))
		return application.AssistantModelResponse{}, modelHTTPError(resp.StatusCode, data, apiKey)
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return onStream(resp.Body)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxModelResponseBytes+1))
	if err != nil {
		return application.AssistantModelResponse{}, modelTransportError(ctx, err, apiKey)
	}
	if len(data) > maxModelResponseBytes {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型响应超过上限"}
	}
	return onJSON(bytes.NewReader(data))
}

func scanSSEData(ctx context.Context, reader io.Reader, onData func(string) error) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), maxModelSSELineBytes)
	for scanner.Scan() {
		if ctx != nil && ctx.Err() != nil {
			return fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
		}
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			return nil
		}
		if data == "" {
			continue
		}
		if err := onData(data); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
		}
		if errors.Is(err, bufio.ErrTooLong) {
			return &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型流式响应超过上限"}
		}
		return err
	}
	return nil
}

func jsonObject(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(raw), &value); err == nil && value != nil {
		return value
	}
	return map[string]any{"raw": raw}
}

// modelArgumentsJSON normalizes model-supplied tool arguments into a JSON
// object accepted by protocols such as Anthropic that require structured
// tool input. Invalid or non-object arguments become an empty object so the
// tool executor reports a normal argument validation error instead of
// breaking request serialization.
func modelArgumentsJSON(raw string) json.RawMessage {
	value := jsonObject(raw)
	if _, isRaw := value["raw"]; isRaw && strings.TrimSpace(raw) != "" {
		var object map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &object); err != nil || object == nil {
			return json.RawMessage("{}")
		}
		value = object
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("{}")
	}
	return encoded
}

func modelToolResultIsError(message application.AssistantMessage) bool {
	return message.IsError
}

var _ application.AssistantModelPort = (*Router)(nil)
