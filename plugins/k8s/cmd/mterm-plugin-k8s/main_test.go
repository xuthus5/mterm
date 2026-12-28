package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"
)

type blockingK8sService struct {
	release chan struct{}
	started chan struct{}
}

func (s *blockingK8sService) Configure(context.Context, json.RawMessage) error { return nil }
func (s *blockingK8sService) HandleUI(ctx context.Context, _ pluginapi.UIRequest) (pluginapi.UIResponse, error) {
	if s.started != nil {
		select {
		case s.started <- struct{}{}:
		default:
		}
	}
	select {
	case <-s.release:
	case <-ctx.Done():
	}
	return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page"}}, nil
}

func TestK8sRPCConcurrencyLimit(t *testing.T) {
	var buffer bytes.Buffer
	service := &blockingK8sService{release: make(chan struct{})}
	server := &rpcServer{writer: bufio.NewWriter(&buffer), inflight: map[string]context.CancelFunc{}, service: service}
	for i := 0; i < maxK8sInflight+1; i++ {
		server.startUIRequest(json.RawMessage(fmt.Sprintf(`%d`, i+1)), pluginapi.UIRequest{Action: "open"})
	}
	line := strings.TrimSpace(buffer.String())
	var response pluginapi.RPCResponse
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		t.Fatalf("limit response %q: %v", line, err)
	}
	if response.Error == nil || response.Error.Code != -32001 {
		t.Fatalf("concurrency limit response = %+v", response)
	}
	close(service.release)
	server.cancelAll()
	server.wg.Wait()
}

func TestK8sRPCCancelAndShutdown(t *testing.T) {
	service := &blockingK8sService{release: make(chan struct{}), started: make(chan struct{}, 1)}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	done := make(chan int, 1)
	go func() { done <- serveRPC(service, inR, outW) }()
	responses := bufio.NewReader(outR)
	write := func(value any) {
		raw, _ := json.Marshal(value)
		if _, err := inW.Write(append(raw, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	write(pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: pluginapi.MethodInitialize, Params: json.RawMessage(`{"pluginId":"com.example.k8s","pluginVersion":"1.0.0"}`)})
	if line, err := responses.ReadBytes('\n'); err != nil || !strings.Contains(string(line), `"id":1`) {
		t.Fatalf("initialize response = %q, %v", line, err)
	}
	write(pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`2`), Method: pluginapi.MethodUICall, Params: json.RawMessage(`{"action":"open"}`)})
	select {
	case <-service.started:
	case <-time.After(time.Second):
		t.Fatal("UI request did not start")
	}
	write(pluginapi.RPCNotification{JSONRPC: "2.0", Method: pluginapi.MethodCancel, Params: json.RawMessage(`{"id":2}`)})
	write(pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`3`), Method: pluginapi.MethodShutdown, Params: json.RawMessage(`{}`)})
	line, err := responses.ReadBytes('\n')
	if err != nil || !strings.Contains(string(line), `"id":3`) {
		t.Fatalf("shutdown response = %q, %v", line, err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveRPC exit code = %d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("serveRPC did not exit")
	}
}
