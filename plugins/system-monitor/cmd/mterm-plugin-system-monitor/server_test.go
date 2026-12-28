package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/system-monitor/internal/collector"
	pluginimpl "mterm/plugins/system-monitor/internal/plugin"
)

type cancelAwareCollector struct {
	once      sync.Once
	started   chan struct{}
	cancelled chan struct{}
	closed    chan struct{}
}

func newCancelAwareCollector() *cancelAwareCollector {
	return &cancelAwareCollector{started: make(chan struct{}), cancelled: make(chan struct{}), closed: make(chan struct{})}
}

func (c *cancelAwareCollector) Snapshot(ctx context.Context) (collector.Snapshot, error) {
	c.once.Do(func() { close(c.started) })
	<-ctx.Done()
	close(c.cancelled)
	return collector.Snapshot{}, ctx.Err()
}

func (c *cancelAwareCollector) Close() error {
	close(c.closed)
	return nil
}

func sendRPCFrame(t *testing.T, w io.Writer, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

func readRPCResponse(t *testing.T, reader *bufio.Reader) pluginapi.RPCResponse {
	t.Helper()
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read RPC response: %v", err)
	}
	var response pluginapi.RPCResponse
	if err := json.Unmarshal(line, &response); err != nil {
		t.Fatalf("decode RPC response %q: %v", line, err)
	}
	return response
}

func TestSystemMonitorRPCCancelLifecycle(t *testing.T) {
	col := newCancelAwareCollector()
	service := pluginimpl.NewService(col)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	done := make(chan int, 1)
	go func() { done <- serveRPC(service, inR, outW) }()
	responses := bufio.NewReader(outR)

	sendRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: pluginapi.MethodInitialize, Params: json.RawMessage(`{"pluginId":"com.example.sys","pluginVersion":"1.0.0","declaredEntries":[]}`)})
	init := readRPCResponse(t, responses)
	if init.Error != nil || len(init.Result) == 0 {
		t.Fatalf("initialize response = %+v", init)
	}
	sendRPCFrame(t, inW, pluginapi.RPCNotification{JSONRPC: "2.0", Method: pluginapi.MethodInitialized})
	sendRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`2`), Method: pluginapi.MethodUICall, Params: json.RawMessage(`{"action":"open"}`)})
	select {
	case <-col.started:
	case <-time.After(time.Second):
		t.Fatal("collector did not start")
	}
	sendRPCFrame(t, inW, pluginapi.RPCNotification{JSONRPC: "2.0", Method: pluginapi.MethodCancel, Params: json.RawMessage(`{"id":2}`)})
	select {
	case <-col.cancelled:
	case <-time.After(time.Second):
		t.Fatal("cancel notification did not cancel in-flight sample")
	}
	sendRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`3`), Method: pluginapi.MethodShutdown, Params: json.RawMessage(`{}`)})
	shutdown := readRPCResponse(t, responses)
	if string(shutdown.ID) != `3` || shutdown.Error != nil {
		t.Fatalf("shutdown response = %+v", shutdown)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveRPC exit code = %d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("serveRPC did not exit after shutdown")
	}
	_ = service.Close()
	select {
	case <-col.closed:
	default:
		t.Fatal("service.Close did not close collector")
	}
}

func TestSystemMonitorRPCConcurrencyLimit(t *testing.T) {
	var buffer bytes.Buffer
	release := make(chan struct{})
	server := &rpcServer{
		host: pluginapi.NewHostClient(&buffer), inflight: map[string]context.CancelFunc{},
		service: blockingUIService{release: release},
	}
	for i := 0; i < maxSystemMonitorInflight+1; i++ {
		server.startUIRequest(json.RawMessage(fmt.Sprintf(`%d`, i+100)), pluginapi.UIRequest{Action: "open"})
	}
	line := strings.TrimSpace(buffer.String())
	var response pluginapi.RPCResponse
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		t.Fatalf("limit response %q: %v", line, err)
	}
	if response.Error == nil || response.Error.Code != -32001 {
		t.Fatalf("concurrent request limit response = %+v", response)
	}
	close(release)
	server.cancelAll()
	server.wg.Wait()
}

type blockingUIService struct{ release chan struct{} }

func (blockingUIService) Configure(json.RawMessage) error { return nil }
func (s blockingUIService) HandleUI(ctx context.Context, _ pluginapi.UIRequest) (pluginapi.UIResponse, error) {
	select {
	case <-s.release:
	case <-ctx.Done():
	}
	return pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "page"}}, nil
}

type countingSystemCollector struct{ calls atomic.Int64 }

func (c *countingSystemCollector) Snapshot(context.Context) (collector.Snapshot, error) {
	c.calls.Add(1)
	return collector.Snapshot{Hostname: "local-host"}, nil
}
func (*countingSystemCollector) Close() error { return nil }

func writeRPCFrame(t *testing.T, w io.Writer, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

func readEnvelope(t *testing.T, reader *bufio.Reader) struct {
	JSONRPC string              `json:"jsonrpc"`
	ID      json.RawMessage     `json:"id"`
	Method  string              `json:"method"`
	Params  json.RawMessage     `json:"params"`
	Result  json.RawMessage     `json:"result"`
	Error   *pluginapi.RPCError `json:"error"`
} {
	t.Helper()
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read RPC frame: %v", err)
	}
	var envelope struct {
		JSONRPC string              `json:"jsonrpc"`
		ID      json.RawMessage     `json:"id"`
		Method  string              `json:"method"`
		Params  json.RawMessage     `json:"params"`
		Result  json.RawMessage     `json:"result"`
		Error   *pluginapi.RPCError `json:"error"`
	}
	if err := json.Unmarshal(line, &envelope); err != nil {
		t.Fatalf("decode RPC frame %q: %v", line, err)
	}
	return envelope
}

func TestSystemMonitorDuplexHostRemoteSnapshot(t *testing.T) {
	local := &countingSystemCollector{}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	host := pluginapi.NewHostClient(outW)
	service := pluginimpl.NewServiceWithRemote(local, pluginimpl.NewHostRemoteSampler(host))
	done := make(chan int, 1)
	go func() { done <- serveRPCWithHost(service, inR, host) }()
	responses := bufio.NewReader(outR)

	writeRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: pluginapi.MethodInitialize, Params: json.RawMessage(`{"pluginId":"com.example.sys","pluginVersion":"0.2.0","declaredEntries":[]}`)})
	if init := readEnvelope(t, responses); init.Error != nil || string(init.ID) != "1" {
		t.Fatalf("initialize response = %+v", init)
	}
	writeRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`2`), Method: pluginapi.MethodUICall, Params: json.RawMessage(`{"action":"open","session":{"key":"pane-1","paneKey":"pane-1","hostId":"h1","hostName":"web-1","connected":true,"remote":true}}`)})

	remoteSnapshot := pluginapi.SessionSystemSnapshot{
		Hostname: "remote-host", OS: "Linux", Platform: "Remote Linux", UptimeSeconds: 120,
		CPU:       pluginapi.SessionSystemCPU{LogicalCores: 1, Cores: []pluginapi.SessionCPUTime{{User: 1, Idle: 9}}},
		Memory:    pluginapi.SessionSystemMemory{TotalBytes: 1 << 30, AvailableBytes: 512 << 20},
		Processes: []pluginapi.SessionProcessStats{{PID: 7, Name: "remote-worker", CPUPercent: 1, MemoryPercent: 1}},
	}
	remoteRaw, _ := json.Marshal(remoteSnapshot)
	hostRequests := 0
	for {
		envelope := readEnvelope(t, responses)
		if envelope.Method != "" {
			if envelope.Method != pluginapi.HostMethodSessionSystemSnapshot {
				t.Fatalf("plugin host method = %q", envelope.Method)
			}
			var params pluginapi.SessionSystemSnapshotRequest
			if err := json.Unmarshal(envelope.Params, &params); err != nil || params.SessionKey != "pane-1" {
				t.Fatalf("host request params = %s, %v", envelope.Params, err)
			}
			hostRequests++
			writeRPCFrame(t, inW, pluginapi.RPCResponse{JSONRPC: "2.0", ID: envelope.ID, Result: remoteRaw})
			continue
		}
		if string(envelope.ID) != "2" {
			t.Fatalf("unexpected response = %+v", envelope)
		}
		if envelope.Error != nil {
			t.Fatalf("UI request error = %+v", envelope.Error)
		}
		var ui pluginapi.UIResponse
		if err := json.Unmarshal(envelope.Result, &ui); err != nil {
			t.Fatal(err)
		}
		rawView, _ := json.Marshal(ui.View)
		if !strings.Contains(string(rawView), "remote-host") || strings.Contains(string(rawView), "local-host") {
			t.Fatalf("duplex remote view = %s", rawView)
		}
		break
	}
	if hostRequests != 1 || local.calls.Load() != 0 {
		t.Fatalf("duplex calls host=%d local=%d", hostRequests, local.calls.Load())
	}
	writeRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`3`), Method: pluginapi.MethodShutdown, Params: json.RawMessage(`{}`)})
	if shutdown := readEnvelope(t, responses); shutdown.Error != nil || string(shutdown.ID) != "3" {
		t.Fatalf("shutdown response = %+v", shutdown)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveRPCWithHost exit code = %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serveRPCWithHost did not exit")
	}
	_ = service.Close()
}
