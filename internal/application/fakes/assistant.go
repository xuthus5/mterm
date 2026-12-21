package fakes

import (
	"context"
	"errors"
	"sync"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
)

type assistantModelResult struct {
	response application.AssistantModelResponse
	err      error
}

// AssistantModel is a deterministic application.AssistantModelPort fake.
type AssistantModel struct {
	mu        sync.Mutex
	requests  []application.AssistantModelRequest
	responses []assistantModelResult
	ChatFunc  func(context.Context, application.AssistantModelRequest, func(string)) (application.AssistantModelResponse, error)
}

func NewAssistantModel() *AssistantModel { return &AssistantModel{} }

func (m *AssistantModel) Enqueue(response application.AssistantModelResponse, err error) {
	m.mu.Lock()
	m.responses = append(m.responses, assistantModelResult{response: response, err: err})
	m.mu.Unlock()
}

func (m *AssistantModel) Requests() []application.AssistantModelRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]application.AssistantModelRequest, 0, len(m.requests))
	for _, request := range m.requests {
		request.Messages = append([]application.AssistantMessage(nil), request.Messages...)
		request.Tools = append([]ai.ToolSpec(nil), request.Tools...)
		out = append(out, request)
	}
	return out
}

func (m *AssistantModel) Chat(ctx context.Context, request application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
	m.mu.Lock()
	m.requests = append(m.requests, request)
	fn := m.ChatFunc
	if fn == nil {
		var result assistantModelResult
		if len(m.responses) > 0 {
			result = m.responses[0]
			m.responses = m.responses[1:]
		} else {
			result.err = errors.New("no scripted assistant model response")
		}
		m.mu.Unlock()
		if result.response.Message.Content != "" && onText != nil {
			onText(result.response.Message.Content)
		}
		return result.response, result.err
	}
	m.mu.Unlock()
	return fn(ctx, request, onText)
}
