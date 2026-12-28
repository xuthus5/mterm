package v1

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const defaultHostCallTimeout = 60 * time.Second

type HostCallError struct {
	Code    int
	Reason  string
	Message string
}

func (e *HostCallError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("host request failed with code %d", e.Code)
}

type hostCallReply struct {
	result json.RawMessage
	err    error
}

// HostClient multiplexes plugin-to-host JSON-RPC requests over the same
// newline-delimited stream used for host-to-plugin requests. It owns the
// serialized frame writer so responses and host requests never interleave.
type HostClient struct {
	writer  *bufio.Writer
	writeMu sync.Mutex
	nextID  atomic.Uint64

	mu      sync.Mutex
	pending map[string]chan hostCallReply
	closed  error
	done    chan struct{}
	once    sync.Once
}

func NewHostClient(w io.Writer) *HostClient {
	return &HostClient{
		writer:  bufio.NewWriterSize(w, 64<<10),
		pending: map[string]chan hostCallReply{},
		done:    make(chan struct{}),
	}
}

func (c *HostClient) WriteJSON(value any) error {
	if c == nil || c.writer == nil {
		return errors.New("host client writer unavailable")
	}
	select {
	case <-c.done:
		return errors.New("host client closed")
	default:
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := WriteJSON(c.writer, value); err != nil {
		return err
	}
	return c.writer.Flush()
}

func (c *HostClient) WriteResult(id json.RawMessage, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return c.WriteJSON(RPCResponse{JSONRPC: JSONRPCVersion, ID: id, Result: raw})
}

func (c *HostClient) WriteError(id json.RawMessage, code int, message string) error {
	if len(message) > 1024 {
		cut := 1024
		for cut > 0 && !utf8.RuneStart(message[cut]) {
			cut--
		}
		message = message[:cut] + "…"
	}
	return c.WriteJSON(RPCResponse{JSONRPC: JSONRPCVersion, ID: id, Error: &RPCError{Code: code, Message: message}})
}

func (c *HostClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if c == nil {
		return nil, errors.New("host client unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if method == "" || len(method) > 128 || !utf8.ValidString(method) {
		return nil, errors.New("invalid host method")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultHostCallTimeout)
		defer cancel()
	}
	if params == nil {
		params = map[string]any{}
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	if len(rawParams) == 0 || len(rawParams) > MaxFrameBytes {
		return nil, errors.New("host request parameters exceed limit")
	}
	id := c.nextID.Add(1)
	idRaw := json.RawMessage(strconv.FormatUint(id, 10))
	key := string(idRaw)
	replyCh := make(chan hostCallReply, 1)
	c.mu.Lock()
	if c.closed != nil {
		err := c.closed
		c.mu.Unlock()
		return nil, err
	}
	c.pending[key] = replyCh
	c.mu.Unlock()
	if err := c.WriteJSON(RPCRequest{JSONRPC: JSONRPCVersion, ID: idRaw, Method: method, Params: rawParams}); err != nil {
		c.removePending(key)
		return nil, err
	}
	select {
	case reply := <-replyCh:
		return reply.result, reply.err
	case <-ctx.Done():
		c.removePending(key)
		_ = c.WriteJSON(RPCNotification{
			JSONRPC: JSONRPCVersion,
			Method:  MethodCancel,
			Params:  mustJSON(map[string]any{"id": idRaw, "method": method}),
		})
		return nil, ctx.Err()
	case <-c.done:
		c.mu.Lock()
		closeErr := c.closed
		c.mu.Unlock()
		if closeErr == nil {
			closeErr = errors.New("host client closed")
		}
		return nil, closeErr
	}
}

// HandleResponse delivers a host response to the waiting Call. It returns
// true for any response frame, including late responses after cancellation.
func (c *HostClient) HandleResponse(id json.RawMessage, result json.RawMessage, rpcErr *RPCError) bool {
	if c == nil || len(id) == 0 {
		return false
	}
	key := strings.TrimSpace(string(id))
	c.mu.Lock()
	ch := c.pending[key]
	delete(c.pending, key)
	c.mu.Unlock()
	if ch == nil {
		return true
	}
	if rpcErr != nil {
		msg := rpcErr.Message
		if msg == "" {
			msg = "host request failed"
		}
		reason := ""
		if len(rpcErr.Data) > 0 {
			var detail struct {
				Reason string `json:"reason"`
			}
			if json.Unmarshal(rpcErr.Data, &detail) == nil {
				reason = strings.TrimSpace(detail.Reason)
			}
		}
		ch <- hostCallReply{err: &HostCallError{Code: rpcErr.Code, Reason: reason, Message: msg}}
		return true
	}
	ch <- hostCallReply{result: append(json.RawMessage(nil), result...)}
	return true
}

func (c *HostClient) Close(err error) {
	if c == nil {
		return
	}
	if err == nil {
		err = errors.New("host client closed")
	}
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = err
		pending := c.pending
		c.pending = map[string]chan hostCallReply{}
		c.mu.Unlock()
		close(c.done)
		for _, ch := range pending {
			select {
			case ch <- hostCallReply{err: err}:
			default:
			}
		}
	})
}

func (c *HostClient) removePending(key string) {
	c.mu.Lock()
	delete(c.pending, key)
	c.mu.Unlock()
}

func mustJSON(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage(`null`)
	}
	return raw
}
