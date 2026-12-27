package modelapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

type responsesRequest struct {
	Model          string          `json:"model"`
	Input          []responsesItem `json:"input"`
	Instructions   string          `json:"instructions,omitempty"`
	Tools          []responsesTool `json:"tools,omitempty"`
	ToolChoice     string          `json:"tool_choice,omitempty"`
	MaxOutputToken int             `json:"max_output_tokens,omitempty"`
	Stream         bool            `json:"stream"`
	Store          bool            `json:"store"`
}

type responsesItem struct {
	Role      string `json:"role,omitempty"`
	Content   string `json:"content,omitempty"`
	Type      string `json:"type,omitempty"`
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
}

type responsesTool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type responsesOutputItem struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type responsesResponse struct {
	Output     []responsesOutputItem `json:"output"`
	OutputText string                `json:"output_text"`
	Error      *openAIError          `json:"error"`
}

func responsesEndpoint(base string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return "", fmt.Errorf("模型服务地址无效")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/responses") {
		u.Path += "/responses"
	}
	return u.String(), nil
}

func responsesPayload(req application.AssistantModelRequest) responsesRequest {
	payload := responsesRequest{
		Model: req.Model, MaxOutputToken: req.MaxOutput, Stream: req.Streaming, Store: false,
	}
	for _, message := range req.Messages {
		switch message.Role {
		case application.AssistantRoleSystem:
			if payload.Instructions != "" {
				payload.Instructions += "\n\n"
			}
			payload.Instructions += message.Content
		case application.AssistantRoleUser:
			payload.Input = append(payload.Input, responsesItem{Role: "user", Content: message.Content})
		case application.AssistantRoleAssistant:
			if message.Content != "" {
				payload.Input = append(payload.Input, responsesItem{Role: "assistant", Content: message.Content})
			}
			for _, call := range message.ToolCalls {
				payload.Input = append(payload.Input, responsesItem{
					Type: "function_call", CallID: call.ID, Name: call.Name,
					Arguments: defaultJSONObject(call.Arguments),
				})
			}
		case application.AssistantRoleTool:
			payload.Input = append(payload.Input, responsesItem{
				Type: "function_call_output", CallID: message.ToolCallID, Output: message.Content,
			})
		}
	}
	for _, spec := range req.Tools {
		payload.Tools = append(payload.Tools, responsesTool{
			Type: "function", Name: spec.Name, Description: spec.Description, Parameters: spec.InputSchema,
		})
	}
	if len(payload.Tools) > 0 {
		payload.ToolChoice = "auto"
	}
	return payload
}

func defaultJSONObject(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "{}"
	}
	return raw
}

func (r *Router) chatResponses(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
	if err := model.ValidateAssistantModelBaseURL(req.BaseURL, req.AllowInsecureHTTP); err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: err.Error()}
	}
	if strings.TrimSpace(req.Model) == "" {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: "模型名称不能为空"}
	}
	endpoint, err := responsesEndpoint(req.BaseURL)
	if err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: err.Error()}
	}
	headers := map[string]string{}
	if req.APIKey != "" {
		headers["Authorization"] = "Bearer " + req.APIKey
	}
	resp, err := postModelRequest(ctx, r.client(), endpoint, responsesPayload(req), headers, req.APIKey)
	if err != nil {
		return application.AssistantModelResponse{}, err
	}
	return readModelResponseSplit(ctx, resp, req.APIKey,
		func(reader io.Reader) (application.AssistantModelResponse, error) {
			return parseResponsesStream(ctx, reader, onText, req.APIKey)
		},
		func(reader io.Reader) (application.AssistantModelResponse, error) {
			return parseResponsesJSON(ctx, reader, onText, req.APIKey)
		},
	)
}

func parseResponsesJSON(ctx context.Context, reader io.Reader, onText func(string), apiKey string) (application.AssistantModelResponse, error) {
	if ctx != nil && ctx.Err() != nil {
		return application.AssistantModelResponse{}, fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxModelResponseBytes+1))
	if err != nil {
		return application.AssistantModelResponse{}, modelTransportError(ctx, err, apiKey)
	}
	var decoded responsesResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Responses API 响应格式无效"}
	}
	if decoded.Error != nil {
		return application.AssistantModelResponse{}, modelAPIError(decoded.Error, apiKey)
	}
	response := responsesToAssistant(decoded)
	if response.Message.Content == "" && len(response.Message.ToolCalls) == 0 {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Responses API 返回了空响应"}
	}
	if response.Message.Content != "" && onText != nil {
		onText(response.Message.Content)
	}
	return response, nil
}

func responsesToAssistant(decoded responsesResponse) application.AssistantModelResponse {
	var content strings.Builder
	var calls []application.AssistantToolCall
	for _, item := range decoded.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				if part.Type == "" || part.Type == "output_text" || part.Type == "text" {
					content.WriteString(part.Text)
				}
			}
		case "function_call":
			id := item.CallID
			if id == "" {
				id = item.ID
			}
			calls = append(calls, application.AssistantToolCall{
				ID: id, Name: item.Name, Arguments: decodeModelArguments(item.Arguments),
			})
		}
	}
	if content.Len() == 0 && decoded.OutputText != "" {
		content.WriteString(decoded.OutputText)
	}
	return application.AssistantModelResponse{Message: application.AssistantMessage{
		Role: application.AssistantRoleAssistant, Content: content.String(), ToolCalls: calls,
	}}
}

type responsesStreamEvent struct {
	Type     string               `json:"type"`
	Delta    string               `json:"delta"`
	Text     string               `json:"text"`
	Item     *responsesOutputItem `json:"item"`
	Response json.RawMessage      `json:"response"`
	Error    *openAIError         `json:"error"`
}

func parseResponsesStream(ctx context.Context, reader io.Reader, onText func(string), apiKey string) (application.AssistantModelResponse, error) {
	var content strings.Builder
	var final *application.AssistantModelResponse
	items := map[string]application.AssistantToolCall{}
	order := []string{}
	err := scanSSEData(ctx, reader, func(data string) error {
		var event responsesStreamEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Responses 流式事件格式无效"}
		}
		if event.Error != nil {
			return modelAPIError(event.Error, apiKey)
		}
		switch event.Type {
		case "response.output_text.delta":
			content.WriteString(event.Delta)
			if onText != nil && event.Delta != "" {
				onText(event.Delta)
			}
		case "response.output_text.done":
			if content.Len() == 0 && event.Text != "" {
				content.WriteString(event.Text)
				if onText != nil {
					onText(event.Text)
				}
			}
		case "response.output_item.done":
			if event.Item != nil && event.Item.Type == "function_call" {
				call := application.AssistantToolCall{
					ID: event.Item.CallID, Name: event.Item.Name, Arguments: decodeModelArguments(event.Item.Arguments),
				}
				if call.ID == "" {
					call.ID = event.Item.ID
				}
				key := call.ID
				if key == "" {
					key = fmt.Sprintf("item-%d", len(order))
				}
				if _, seen := items[key]; !seen {
					order = append(order, key)
				}
				items[key] = call
			}
		case "response.failed":
			if len(event.Response) > 0 {
				var failed responsesResponse
				if err := json.Unmarshal(event.Response, &failed); err == nil && failed.Error != nil {
					return modelAPIError(failed.Error, apiKey)
				}
			}
			return &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型 Responses 流失败"}
		case "error":
			return &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "模型 Responses 流失败"}
		case "response.completed":
			if len(event.Response) > 0 {
				var completed responsesResponse
				if err := json.Unmarshal(event.Response, &completed); err == nil {
					if completed.Error != nil {
						return modelAPIError(completed.Error, apiKey)
					}
					response := responsesToAssistant(completed)
					final = &response
				}
			}
		}
		return nil
	})
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return application.AssistantModelResponse{}, fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
		}
		if _, ok := err.(*application.ToolCallError); ok {
			return application.AssistantModelResponse{}, err
		}
		return application.AssistantModelResponse{}, modelTransportError(ctx, err, apiKey)
	}
	if ctx != nil && ctx.Err() != nil {
		return application.AssistantModelResponse{}, fmt.Errorf("模型请求已中断: %w", context.Cause(ctx))
	}
	if final != nil {
		if final.Message.Content != "" || len(final.Message.ToolCalls) > 0 {
			if len(final.Message.ToolCalls) == 0 && len(order) > 0 {
				for _, key := range order {
					final.Message.ToolCalls = append(final.Message.ToolCalls, items[key])
				}
			}
			return *final, nil
		}
	}
	message := application.AssistantMessage{Role: application.AssistantRoleAssistant, Content: content.String()}
	for _, key := range order {
		message.ToolCalls = append(message.ToolCalls, items[key])
	}
	return application.AssistantModelResponse{Message: message}, nil
}
