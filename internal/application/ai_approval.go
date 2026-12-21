package application

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

type approvalResponse struct {
	decision ai.ApprovalDecision
	code     ai.ErrorCode
	err      error
}

type approvalWaiter struct {
	req    PendingApproval
	result chan approvalResponse
}

// ApprovalService owns the application-level pending approval queue. It is
// safe for concurrent MCP calls and resolves each request by its unique ID.
type ApprovalService struct {
	mu        sync.Mutex
	available bool
	pending   map[string]*approvalWaiter
	listeners map[uint64]func([]PendingApproval)
	nextSub   uint64
}

func NewApprovalService() *ApprovalService {
	return &ApprovalService{
		pending:   map[string]*approvalWaiter{},
		listeners: map[uint64]func([]PendingApproval){},
	}
}

// SetAvailable controls whether an application-level approval UI can answer
// requests. Turning availability off fails every waiting request closed.
func (s *ApprovalService) SetAvailable(available bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	changed := s.available != available
	s.available = available
	s.mu.Unlock()
	if changed && !available {
		s.DenyAll(ErrAIApprovalUnavailable)
	}
}

// Available reports whether the UI can show approval requests.
func (s *ApprovalService) Available() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.available
}

// Subscribe registers a queue-change observer and returns an unsubscribe
// function. Observers must not block; the presentation layer marshals to its
// UI thread.
func (s *ApprovalService) Subscribe(fn func([]PendingApproval)) func() {
	if s == nil || fn == nil {
		return func() {}
	}
	s.mu.Lock()
	s.nextSub++
	id := s.nextSub
	if s.listeners == nil {
		s.listeners = map[uint64]func([]PendingApproval){}
	}
	s.listeners[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

// Pending returns a stable snapshot ordered by creation time then ID.
func (s *ApprovalService) Pending() []PendingApproval {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	out := make([]PendingApproval, 0, len(s.pending))
	for _, waiter := range s.pending {
		out = append(out, waiter.req)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// Request queues one approval and blocks until resolved, timed out, cancelled
// or failed closed. The returned decision is allow_once or allow_session.
func (s *ApprovalService) Request(ctx context.Context, req PendingApproval, timeout time.Duration) (ai.ApprovalDecision, error) {
	if s == nil {
		return "", ErrAIApprovalUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ID == "" {
		req.ID = "apr_" + strings.TrimPrefix(model.NewID("x"), "x-")
	}
	if req.RequestID == "" {
		req.RequestID = model.NewID("req")
	}
	now := time.Now()
	if req.CreatedAt.IsZero() {
		req.CreatedAt = now
	}
	if timeout <= 0 {
		timeout = time.Duration(model.DefaultAIApprovalTimeoutSecs) * time.Second
	}
	if req.Deadline.IsZero() {
		req.Deadline = req.CreatedAt.Add(timeout)
	}
	waiter := &approvalWaiter{req: req, result: make(chan approvalResponse, 1)}

	s.mu.Lock()
	if !s.available {
		s.mu.Unlock()
		return "", ErrAIApprovalUnavailable
	}
	s.pending[req.ID] = waiter
	s.mu.Unlock()
	s.notify()

	timer := time.NewTimer(time.Until(req.Deadline))
	defer timer.Stop()
	select {
	case resp := <-waiter.result:
		if resp.err != nil {
			return "", resp.err
		}
		return resp.decision, nil
	case <-ctx.Done():
		resp := s.finishIfPending(req.ID, waiter, approvalResponse{
			code: ai.ErrCodeCancelled, err: context.Cause(ctx),
		})
		if resp.err != nil {
			return "", resp.err
		}
		return resp.decision, nil
	case <-timer.C:
		resp := s.finishIfPending(req.ID, waiter, approvalResponse{
			code: ai.ErrCodeApprovalTimeout, err: ErrAIApprovalTimeout,
		})
		if resp.err != nil {
			return "", resp.err
		}
		return resp.decision, nil
	}
}

func (s *ApprovalService) finishIfPending(id string, waiter *approvalWaiter, response approvalResponse) approvalResponse {
	s.mu.Lock()
	if current, ok := s.pending[id]; ok && current == waiter {
		delete(s.pending, id)
		s.mu.Unlock()
		waiter.result <- response
		s.notify()
		return response
	}
	s.mu.Unlock()
	// Another resolver removed the waiter and sent its response. The channel
	// is buffered, so this receive never blocks for long.
	return <-waiter.result
}

// Resolve answers one pending request. Unknown IDs and invalid decisions are
// rejected without affecting any other request.
func (s *ApprovalService) Resolve(id string, decision ai.ApprovalDecision) bool {
	if s == nil {
		return false
	}
	switch decision {
	case ai.ApprovalDeny, ai.ApprovalAllowOnce, ai.ApprovalAllowSession:
	default:
		return false
	}
	s.mu.Lock()
	waiter := s.pending[id]
	if waiter == nil {
		s.mu.Unlock()
		return false
	}
	delete(s.pending, id)
	expired := !waiter.req.Deadline.IsZero() && !time.Now().Before(waiter.req.Deadline)
	s.mu.Unlock()
	response := approvalResponse{decision: decision}
	if expired {
		response = approvalResponse{code: ai.ErrCodeApprovalTimeout, err: ErrAIApprovalTimeout}
		waiter.result <- response
		s.notify()
		return false
	}
	if decision == ai.ApprovalDeny {
		response.code = ai.ErrCodeApprovalDenied
		response.err = ErrAIApprovalDenied
	}
	waiter.result <- response
	s.notify()
	return true
}

// DenyAll fails every waiting request closed with reason.
func (s *ApprovalService) DenyAll(reason error) {
	if s == nil {
		return
	}
	if reason == nil {
		reason = ErrAIApprovalStopped
	}
	s.mu.Lock()
	waiters := make([]*approvalWaiter, 0, len(s.pending))
	for id, waiter := range s.pending {
		waiters = append(waiters, waiter)
		delete(s.pending, id)
	}
	s.mu.Unlock()
	if len(waiters) == 0 {
		return
	}
	for _, waiter := range waiters {
		waiter.result <- approvalResponse{code: ai.ErrCodeApprovalDenied, err: reason}
	}
	s.notify()
}

func (s *ApprovalService) notify() {
	s.mu.Lock()
	listeners := make([]func([]PendingApproval), 0, len(s.listeners))
	for _, fn := range s.listeners {
		listeners = append(listeners, fn)
	}
	s.mu.Unlock()
	if len(listeners) == 0 {
		return
	}
	pending := s.Pending()
	for _, fn := range listeners {
		fn(pending)
	}
}
