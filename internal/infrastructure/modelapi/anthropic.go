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

const anthropicVersion = "2023-06-01"

type anthropicRequest struct {
	Model     string             `json:"model"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	Tools     []anthropicTool    `json:"tools,omitempty"`
	MaxTokens int                `json:"max_tokens"`
	Stream    bool               `json:"stream"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

func anthropicEndpoint(base string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return "", fmt.Errorf("模型服务地址无效")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(u.Path, "/v1/messages"):
	case strings.HasSuffix(u.Path, "/v1"):
		u.Path += "/messages"
	default:
		u.Path += "/v1/messages"
	}
	return u.String(), nil
}

func anthropicPayload(req application.AssistantModelRequest) anthropicRequest {
	payload := anthropicRequest{
		Model: req.Model, MaxTokens: req.MaxOutput, Stream: req.Streaming,
	}
	if payload.MaxTokens <= 0 {
		payload.MaxTokens = model.DefaultAssistantMaxOutput
	}
	var systemParts []string
	for _, message := range req.Messages {
		if message.Role == application.AssistantRoleSystem {
			if strings.TrimSpace(message.Content) != "" {
				systemParts = append(systemParts, message.Content)
			}
			continue
		}
		var blocks []anthropicBlock
		role := ""
		switch message.Role {
		case application.AssistantRoleUser:
			role = "user"
			if message.Content != "" {
				blocks = append(blocks, anthropicBlock{Type: "text", Text: message.Content})
			}
		case application.AssistantRoleAssistant:
			role = "assistant"
			if message.Content != "" {
				blocks = append(blocks, anthropicBlock{Type: "text", Text: message.Content})
			}
			for _, call := range message.ToolCalls {
				blocks = append(blocks, anthropicBlock{
					Type: "tool_use", ID: call.ID, Name: call.Name,
					Input: modelArgumentsJSON(call.Arguments),
				})
			}
		case application.AssistantRoleTool:
			role = "user"
			blocks = append(blocks, anthropicBlock{
				Type: "tool_result", ToolUseID: message.ToolCallID, Content: message.Content,
				IsError: modelToolResultIsError(message),
			})
		default:
			continue
		}
		if len(blocks) == 0 {
			continue
		}
		if len(payload.Messages) > 0 && payload.Messages[len(payload.Messages)-1].Role == role {
			payload.Messages[len(payload.Messages)-1].Content = append(payload.Messages[len(payload.Messages)-1].Content, blocks...)
		} else {
			payload.Messages = append(payload.Messages, anthropicMessage{Role: role, Content: blocks})
		}
	}
	payload.System = strings.Join(systemParts, "\n\n")
	for _, spec := range req.Tools {
		payload.Tools = append(payload.Tools, anthropicTool{
			Name: spec.Name, Description: spec.Description, InputSchema: spec.InputSchema,
		})
	}
	return payload
}

type anthropicResponse struct {
	Type       string           `json:"type"`
	Content    []anthropicBlock `json:"content"`
	StopReason string           `json:"stop_reason"`
	Error      *openAIError     `json:"error"`
}

func (r *Router) chatAnthropic(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
	if err := model.ValidateAssistantModelBaseURL(req.BaseURL, req.AllowInsecureHTTP); err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: err.Error()}
	}
	if strings.TrimSpace(req.Model) == "" {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: "模型名称不能为空"}
	}
	endpoint, err := anthropicEndpoint(req.BaseURL)
	if err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: err.Error()}
	}
	headers := map[string]string{"anthropic-version": anthropicVersion}
	if req.APIKey != "" {
		headers["x-api-key"] = req.APIKey
	}
	resp, err := postModelRequest(ctx, r.client(), endpoint, anthropicPayload(req), headers, req.APIKey)
	if err != nil {
		return application.AssistantModelResponse{}, err
	}
	return readModelResponseSplit(ctx, resp, req.APIKey,
		func(reader io.Reader) (application.AssistantModelResponse, error) {
			return parseAnthropicStream(ctx, reader, onText, req.APIKey)
		},
		func(reader io.Reader) (application.AssistantModelResponse, error) {
			return parseAnthropicJSON(ctx, reader, onText, req.APIKey)
		},
	)
}

func parseAnthropicJSON(ctx context.Context, reader io.Reader, onText func(string), apiKey string) (application.AssistantModelResponse, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return application.AssistantModelResponse{}, modelTransportError(ctx, err, apiKey)
	}
	var decoded anthropicResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Anthropic 响应格式无效"}
	}
	if decoded.Error != nil {
		return application.AssistantModelResponse{}, modelAPIError(decoded.Error, apiKey)
	}
	message := application.AssistantMessage{Role: application.AssistantRoleAssistant}
	for _, block := range decoded.Content {
		switch block.Type {
		case "text":
			message.Content += block.Text
		case "tool_use":
			message.ToolCalls = append(message.ToolCalls, application.AssistantToolCall{
				ID: block.ID, Name: block.Name, Arguments: decodeModelArguments(block.Input),
			})
		}
	}
	if message.Content == "" && len(message.ToolCalls) == 0 {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Anthropic 返回了空响应"}
	}
	if message.Content != "" && onText != nil {
		onText(message.Content)
	}
	return application.AssistantModelResponse{Message: message, FinishReason: decoded.StopReason}, nil
}

type anthropicStreamEvent struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock *struct {
		Type  string          `json:"type"`
		Text  string          `json:"text"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Error *openAIError `json:"error"`
}

type anthropicPartialBlock struct {
	kind          string
	text          strings.Builder
	args          strings.Builder
	argsFromDelta bool
	id            string
	name          string
}

func parseAnthropicStream(ctx context.Context, reader io.Reader, onText func(string), apiKey string) (application.AssistantModelResponse, error) {
	blocks := map[int]*anthropicPartialBlock{}
	finishReason := ""
	err := scanSSEData(ctx, reader, func(data string) error {
		var event anthropicStreamEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Anthropic 流式事件格式无效"}
		}
		if event.Error != nil {
			return modelAPIError(event.Error, apiKey)
		}
		switch event.Type {
		case "content_block_start":
			if event.ContentBlock != nil {
				block := &anthropicPartialBlock{kind: event.ContentBlock.Type, id: event.ContentBlock.ID, name: event.ContentBlock.Name}
				if event.ContentBlock.Text != "" {
					block.text.WriteString(event.ContentBlock.Text)
					if onText != nil {
						onText(event.ContentBlock.Text)
					}
				}
				if len(event.ContentBlock.Input) > 0 {
					block.args.Write(event.ContentBlock.Input)
				}
				blocks[event.Index] = block
			}
		case "content_block_delta":
			block := blocks[event.Index]
			if block == nil || event.Delta == nil {
				return nil
			}
			if event.Delta.Type == "input_json_delta" || event.Delta.PartialJSON != "" {
				if !block.argsFromDelta {
					block.args.Reset()
					block.argsFromDelta = true
				}
				block.args.WriteString(event.Delta.PartialJSON)
			}
			if event.Delta.Text != "" {
				block.text.WriteString(event.Delta.Text)
				if onText != nil {
					onText(event.Delta.Text)
				}
			}
		case "message_delta":
			if event.Delta != nil && event.Delta.StopReason != "" {
				finishReason = event.Delta.StopReason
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
	message := application.AssistantMessage{Role: application.AssistantRoleAssistant}
	maxIndex := -1
	for index := range blocks {
		if index > maxIndex {
			maxIndex = index
		}
	}
	for index := 0; index <= maxIndex; index++ {
		block := blocks[index]
		if block == nil {
			continue
		}
		switch block.kind {
		case "text":
			message.Content += block.text.String()
		case "tool_use":
			args := strings.TrimSpace(block.args.String())
			if args == "" {
				args = "{}"
			}
			message.ToolCalls = append(message.ToolCalls, application.AssistantToolCall{
				ID: block.id, Name: block.name, Arguments: args,
			})
		}
	}
	if message.Content == "" && len(message.ToolCalls) == 0 {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Anthropic 返回了空响应"}
	}
	return application.AssistantModelResponse{Message: message, FinishReason: finishReason}, nil
}
