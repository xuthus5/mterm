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

type geminiRequest struct {
	SystemInstruction *geminiContent          `json:"systemInstruction,omitempty"`
	Contents          []geminiContent         `json:"contents"`
	Tools             []geminiTool            `json:"tools,omitempty"`
	GenerationConfig  *geminiGenerationConfig `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}

type geminiFunctionCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type geminiFunctionResponse struct {
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type geminiTool struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

type geminiFunctionDeclaration struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type geminiGenerationConfig struct {
	MaxOutputTokens int `json:"maxOutputTokens,omitempty"`
}

func geminiEndpoint(base, modelName string, stream bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return "", fmt.Errorf("模型服务地址无效")
	}
	modelName = strings.TrimPrefix(strings.TrimSpace(modelName), "models/")
	if modelName == "" {
		return "", fmt.Errorf("模型名称不能为空")
	}
	suffix := ":generateContent"
	if stream {
		suffix = ":streamGenerateContent"
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if index := strings.Index(u.Path, "/models/"); index >= 0 {
		u.Path = strings.TrimSuffix(u.Path, ":generateContent")
		u.Path = strings.TrimSuffix(u.Path, ":streamGenerateContent")
		u.Path += suffix
	} else if strings.HasSuffix(u.Path, "/models") {
		u.Path += "/" + url.PathEscape(modelName) + suffix
	} else {
		u.Path += "/models/" + url.PathEscape(modelName) + suffix
	}
	if stream {
		u.RawQuery = "alt=sse"
	} else {
		u.RawQuery = ""
	}
	return u.String(), nil
}

func geminiPayload(req application.AssistantModelRequest) geminiRequest {
	payload := geminiRequest{}
	var systemParts []string
	for _, message := range req.Messages {
		switch message.Role {
		case application.AssistantRoleSystem:
			if strings.TrimSpace(message.Content) != "" {
				systemParts = append(systemParts, message.Content)
			}
		case application.AssistantRoleUser:
			payload.Contents = appendGeminiContent(payload.Contents, geminiContent{
				Role: "user", Parts: []geminiPart{{Text: message.Content}},
			})
		case application.AssistantRoleAssistant:
			parts := make([]geminiPart, 0, 1+len(message.ToolCalls))
			if message.Content != "" {
				parts = append(parts, geminiPart{Text: message.Content})
			}
			for _, call := range message.ToolCalls {
				parts = append(parts, geminiPart{FunctionCall: &geminiFunctionCall{
					Name: call.Name, Args: jsonObject(call.Arguments),
				}})
			}
			if len(parts) > 0 {
				payload.Contents = appendGeminiContent(payload.Contents, geminiContent{Role: "model", Parts: parts})
			}
		case application.AssistantRoleTool:
			payload.Contents = appendGeminiContent(payload.Contents, geminiContent{
				Role: "user", Parts: []geminiPart{{FunctionResponse: &geminiFunctionResponse{
					Name: message.Name, Response: geminiToolResponseObject(message.Content),
				}}},
			})
		}
	}
	if len(systemParts) > 0 {
		payload.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: strings.Join(systemParts, "\n\n")}}}
	}
	if len(req.Tools) > 0 {
		declarations := make([]geminiFunctionDeclaration, 0, len(req.Tools))
		for _, spec := range req.Tools {
			declarations = append(declarations, geminiFunctionDeclaration{
				Name: spec.Name, Description: spec.Description, Parameters: geminiSchema(spec.InputSchema),
			})
		}
		payload.Tools = []geminiTool{{FunctionDeclarations: declarations}}
	}
	if req.MaxOutput > 0 {
		payload.GenerationConfig = &geminiGenerationConfig{MaxOutputTokens: req.MaxOutput}
	}
	return payload
}

func appendGeminiContent(contents []geminiContent, content geminiContent) []geminiContent {
	if len(contents) > 0 && contents[len(contents)-1].Role == content.Role {
		contents[len(contents)-1].Parts = append(contents[len(contents)-1].Parts, content.Parts...)
		return contents
	}
	return append(contents, content)
}

func geminiToolResponseObject(content string) map[string]any {
	var value map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(content)), &value); err == nil && value != nil {
		return value
	}
	return map[string]any{"result": content}
}

func geminiSchema(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{"type": "OBJECT"}
	}
	out := map[string]any{}
	for key, value := range in {
		switch key {
		case "type":
			if s, ok := value.(string); ok {
				out[key] = strings.ToUpper(s)
			} else {
				out[key] = value
			}
		case "properties":
			if properties, ok := value.(map[string]any); ok {
				converted := make(map[string]any, len(properties))
				for name, raw := range properties {
					if schema, ok := raw.(map[string]any); ok {
						converted[name] = geminiSchema(schema)
					} else {
						converted[name] = raw
					}
				}
				out[key] = converted
			} else {
				out[key] = value
			}
		case "items":
			if schema, ok := value.(map[string]any); ok {
				out[key] = geminiSchema(schema)
			} else {
				out[key] = value
			}
		case "anyOf", "oneOf":
			if list, ok := value.([]any); ok {
				converted := make([]any, 0, len(list))
				for _, raw := range list {
					if schema, ok := raw.(map[string]any); ok {
						converted = append(converted, geminiSchema(schema))
					} else {
						converted = append(converted, raw)
					}
				}
				out[key] = converted
			} else {
				out[key] = value
			}
		case "additionalProperties", "$schema", "$defs", "definitions", "title":
			// Gemini's OpenAPI subset rejects these JSON Schema keywords.
		default:
			out[key] = value
		}
	}
	return out
}

type geminiResponse struct {
	Candidates []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	Error *openAIError `json:"error"`
}

func (r *Router) chatGemini(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
	if err := model.ValidateAssistantModelBaseURL(req.BaseURL, req.AllowInsecureHTTP); err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: err.Error()}
	}
	endpoint, err := geminiEndpoint(req.BaseURL, req.Model, req.Streaming)
	if err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelUnavailable, Message: err.Error()}
	}
	headers := map[string]string{}
	if req.APIKey != "" {
		headers["x-goog-api-key"] = req.APIKey
	}
	resp, err := postModelRequest(ctx, r.client(), endpoint, geminiPayload(req), headers, req.APIKey)
	if err != nil {
		return application.AssistantModelResponse{}, err
	}
	return readModelResponseSplit(ctx, resp, req.APIKey,
		func(reader io.Reader) (application.AssistantModelResponse, error) {
			return parseGeminiStream(ctx, reader, onText, req.APIKey)
		},
		func(reader io.Reader) (application.AssistantModelResponse, error) {
			return parseGeminiJSON(ctx, reader, onText, req.APIKey)
		},
	)
}

func parseGeminiJSON(ctx context.Context, reader io.Reader, onText func(string), apiKey string) (application.AssistantModelResponse, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return application.AssistantModelResponse{}, modelTransportError(ctx, err, apiKey)
	}
	var decoded geminiResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Gemini 响应格式无效"}
	}
	if decoded.Error != nil {
		return application.AssistantModelResponse{}, modelAPIError(decoded.Error, apiKey)
	}
	response := geminiCandidatesToAssistant(decoded, 1)
	if response.Message.Content == "" && len(response.Message.ToolCalls) == 0 {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Gemini 返回了空响应"}
	}
	if response.Message.Content != "" && onText != nil {
		onText(response.Message.Content)
	}
	return response, nil
}

func geminiCandidatesToAssistant(decoded geminiResponse, callOffset int) application.AssistantModelResponse {
	message := application.AssistantMessage{Role: application.AssistantRoleAssistant}
	if len(decoded.Candidates) == 0 {
		return application.AssistantModelResponse{Message: message}
	}
	candidate := decoded.Candidates[0]
	callNumber := callOffset
	for _, part := range candidate.Content.Parts {
		if part.Text != "" {
			message.Content += part.Text
		}
		if part.FunctionCall != nil {
			args := part.FunctionCall.Args
			if args == nil {
				args = map[string]any{}
			}
			raw, _ := json.Marshal(args)
			message.ToolCalls = append(message.ToolCalls, application.AssistantToolCall{
				ID: fmt.Sprintf("gemini_call_%d", callNumber), Name: part.FunctionCall.Name, Arguments: string(raw),
			})
			callNumber++
		}
	}
	return application.AssistantModelResponse{Message: message, FinishReason: candidate.FinishReason}
}

func parseGeminiStream(ctx context.Context, reader io.Reader, onText func(string), apiKey string) (application.AssistantModelResponse, error) {
	var content strings.Builder
	var calls []application.AssistantToolCall
	finishReason := ""
	callNumber := 1
	err := scanSSEData(ctx, reader, func(data string) error {
		var decoded geminiResponse
		if err := json.Unmarshal([]byte(data), &decoded); err != nil {
			return &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Gemini 流式事件格式无效"}
		}
		if decoded.Error != nil {
			return modelAPIError(decoded.Error, apiKey)
		}
		response := geminiCandidatesToAssistant(decoded, callNumber)
		if response.FinishReason != "" {
			finishReason = response.FinishReason
		}
		if response.Message.Content != "" {
			content.WriteString(response.Message.Content)
			if onText != nil {
				onText(response.Message.Content)
			}
		}
		for _, call := range response.Message.ToolCalls {
			call.ID = fmt.Sprintf("gemini_call_%d", callNumber)
			callNumber++
			calls = append(calls, call)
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
	message := application.AssistantMessage{Role: application.AssistantRoleAssistant, Content: content.String(), ToolCalls: calls}
	if message.Content == "" && len(message.ToolCalls) == 0 {
		return application.AssistantModelResponse{}, &application.ToolCallError{Code: ai.ErrCodeModelBadResponse, Message: "Gemini 返回了空响应"}
	}
	return application.AssistantModelResponse{Message: message, FinishReason: finishReason}, nil
}
