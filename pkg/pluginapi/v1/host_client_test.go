package v1

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync"
	"testing"
	"time"
)

func readHostRequest(t *testing.T, reader *bufio.Reader) RPCRequest {
	t.Helper()
	frame, err := ReadFrame(reader, MaxFrameBytes)
	if err != nil {
		t.Fatalf("read request frame: %v", err)
	}
	var req RPCRequest
	if err := json.Unmarshal(frame, &req); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	return req
}

func TestHostClientMultiplexesConcurrentCalls(t *testing.T) {
	toHostR, toHostW := io.Pipe()
	defer toHostR.Close()
	defer toHostW.Close()
	host := NewHostClient(toHostW)
	defer host.Close(nil)
	reader := bufio.NewReader(toHostR)

	type callResult struct {
		value string
		err   error
	}
	results := map[string]chan callResult{}
	var idsMu sync.Mutex
	var ids []string
	requestsSeen := make(chan struct{})
	go func() {
		pending := map[string]bool{}
		for i := 0; i < 2; i++ {
			req := readHostRequest(t, reader)
			var params map[string]string
			if err := json.Unmarshal(req.Params, &params); err != nil {
				t.Errorf("decode params: %v", err)
				return
			}
			idsMu.Lock()
			pending[string(req.ID)] = true
			ids = append(ids, string(req.ID))
			idsMu.Unlock()
			if len(pending) == 2 {
				close(requestsSeen)
				return
			}
		}
	}()

	for _, value := range []string{"first", "second"} {
		value := value
		ch := make(chan callResult, 1)
		results[value] = ch
		go func() {
			raw, err := host.Call(context.Background(), HostMethodSessionGet, map[string]string{"key": value})
			ch <- callResult{value: string(raw), err: err}
		}()
	}
	select {
	case <-requestsSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for concurrent host requests")
	}
	idsMu.Lock()
	firstID, secondID := ids[0], ids[1]
	idsMu.Unlock()
	host.HandleResponse(json.RawMessage(secondID), json.RawMessage(`{"order":2}`), nil)
	host.HandleResponse(json.RawMessage(firstID), json.RawMessage(`{"order":1}`), nil)

	seen := map[string]bool{}
	for _, ch := range results {
		select {
		case result := <-ch:
			if result.err != nil {
				t.Fatalf("concurrent call failed: %v", result.err)
			}
			seen[result.value] = true
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for host call result")
		}
	}
	if !seen[`{"order":1}`] || !seen[`{"order":2}`] {
		t.Fatalf("concurrent call results = %v", seen)
	}
}

func TestHostClientPropagatesErrorReason(t *testing.T) {
	toHostR, toHostW := io.Pipe()
	defer toHostR.Close()
	defer toHostW.Close()
	host := NewHostClient(toHostW)
	defer host.Close(nil)
	reader := bufio.NewReader(toHostR)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := host.Call(ctx, HostMethodSessionSystemSnapshot, map[string]string{"sessionKey": "pane-1"})
		done <- err
	}()
	req := readHostRequest(t, reader)
	data := json.RawMessage(`{"reason":"session_disconnected"}`)
	host.HandleResponse(req.ID, nil, &RPCError{Code: -32008, Message: "remote session is disconnected", Data: data})
	err := <-done
	var callErr *HostCallError
	if !errors.As(err, &callErr) {
		t.Fatalf("error = %v, want *HostCallError", err)
	}
	if callErr.Code != -32008 || callErr.Reason != "session_disconnected" || callErr.Message != "remote session is disconnected" {
		t.Fatalf("host call error = %+v", callErr)
	}
}

func TestHostClientCancellationAndLateResponse(t *testing.T) {
	toHostR, toHostW := io.Pipe()
	defer toHostR.Close()
	defer toHostW.Close()
	host := NewHostClient(toHostW)
	defer host.Close(nil)
	reader := bufio.NewReader(toHostR)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := host.Call(ctx, HostMethodSessionKubectl, map[string]string{"sessionKey": "pane-1"})
		done <- err
	}()
	req := readHostRequest(t, reader)
	cancel()
	notification := readHostRequest(t, reader)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call error = %v", err)
	}
	if notification.Method != MethodCancel || len(notification.ID) != 0 {
		t.Fatalf("cancel notification = %+v", notification)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(notification.Params, &payload); err != nil {
		t.Fatalf("cancel payload: %v", err)
	}
	if string(payload["id"]) != string(req.ID) || string(payload["method"]) != `"host.session.kubectl"` {
		t.Fatalf("cancel payload = %s", notification.Params)
	}
	if !host.HandleResponse(req.ID, json.RawMessage(`{"late":true}`), nil) {
		t.Fatal("late response was not recognized as a response frame")
	}
}

func TestHostClientCloseUnblocksCalls(t *testing.T) {
	host := NewHostClient(&bytes.Buffer{})
	done := make(chan error, 1)
	go func() {
		_, err := host.Call(context.Background(), HostMethodSessionGet, map[string]string{"key": "pane-1"})
		done <- err
	}()
	closed := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		host.mu.Lock()
		pending := len(host.pending)
		host.mu.Unlock()
		if pending == 1 {
			closed = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !closed {
		t.Fatal("call did not register a pending request")
	}
	host.Close(errors.New("pipe closed"))
	select {
	case err := <-done:
		if err == nil || err.Error() != "pipe closed" {
			t.Fatalf("closed client error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending call stayed blocked after Close")
	}
}

func TestHostClientWritesSingleJSONFrame(t *testing.T) {
	var out bytes.Buffer
	host := NewHostClient(&out)
	if err := host.WriteResult(json.RawMessage(strconv.Itoa(7)), map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n"))
	if len(lines) != 1 {
		t.Fatalf("frame line count = %d", len(lines))
	}
	var response RPCResponse
	if err := json.Unmarshal(lines[0], &response); err != nil {
		t.Fatal(err)
	}
	if string(response.ID) != "7" || string(response.Result) != `{"ok":true}` {
		t.Fatalf("response = %+v", response)
	}
}
