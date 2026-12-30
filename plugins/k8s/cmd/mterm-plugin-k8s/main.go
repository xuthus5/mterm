// Command mterm-plugin-k8s is the standalone read-only Kubernetes plugin.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
	pluginimpl "mterm/plugins/k8s/internal/plugin"
)

const maxK8sInflight = 8

type k8sUIService interface {
	Configure(context.Context, json.RawMessage) error
	HandleUI(context.Context, pluginapi.UIRequest) (pluginapi.UIResponse, error)
}

type rpcServer struct {
	reader   *bufio.Reader
	host     *pluginapi.HostClient
	service  k8sUIService
	mu       sync.Mutex
	inflight map[string]context.CancelFunc
	closed   bool
	wg       sync.WaitGroup
}

func main() {
	os.Exit(run())
}

func run() int {
	host := pluginapi.NewHostClient(os.Stdout)
	defer host.Close(nil)
	manager := cluster.NewManager(func(ctx context.Context, cfg cluster.Config) (*cluster.Cluster, error) {
		return cluster.Load(ctx, cfg, nil)
	})
	service := pluginimpl.NewServiceWithRemote(manager, func(sessionKey string) cluster.RemoteSource {
		return cluster.NewHostRemoteSource(host, sessionKey)
	})
	service.SetTerminalInserter(cluster.NewHostTerminalInserter(host))
	defer service.Close()
	return serveRPCWithHost(service, os.Stdin, host)
}

func serveRPC(service k8sUIService, reader io.Reader, writer io.Writer) int {
	host := pluginapi.NewHostClient(writer)
	defer host.Close(nil)
	return serveRPCWithHost(service, reader, host)
}

func serveRPCWithHost(service k8sUIService, reader io.Reader, host *pluginapi.HostClient) int {
	server := &rpcServer{
		reader: bufio.NewReaderSize(reader, 64<<10), host: host,
		service: service, inflight: map[string]context.CancelFunc{},
	}
	defer server.cancelAll()
	for {
		frame, err := pluginapi.ReadFrame(server.reader, pluginapi.MaxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				server.cancelAll()
				server.wg.Wait()
				return 0
			}
			server.writeError(nil, -32700, "invalid protocol frame")
			return 1
		}
		if len(frame) == 0 {
			continue
		}
		var envelope struct {
			JSONRPC string              `json:"jsonrpc"`
			ID      json.RawMessage     `json:"id"`
			Method  string              `json:"method"`
			Params  json.RawMessage     `json:"params"`
			Result  json.RawMessage     `json:"result"`
			Error   *pluginapi.RPCError `json:"error"`
		}
		if err := json.Unmarshal(frame, &envelope); err != nil || envelope.JSONRPC != pluginapi.JSONRPCVersion {
			server.writeError(nil, -32700, "invalid JSON-RPC request")
			continue
		}
		if envelope.Method == "" && len(envelope.ID) > 0 {
			if server.host != nil {
				server.host.HandleResponse(envelope.ID, envelope.Result, envelope.Error)
			}
			continue
		}
		request := pluginapi.RPCRequest{JSONRPC: envelope.JSONRPC, ID: envelope.ID, Method: envelope.Method, Params: envelope.Params}
		switch request.Method {
		case pluginapi.MethodInitialize:
			var params pluginapi.InitializeParams
			if err := json.Unmarshal(request.Params, &params); err != nil {
				server.writeError(request.ID, -32602, "invalid initialize parameters")
				continue
			}
			if err := server.service.Configure(context.Background(), params.Config); err != nil {
				server.writeError(request.ID, -32602, "invalid plugin configuration")
				continue
			}
			server.writeResult(request.ID, pluginapi.InitializeResult{
				APIVersion: pluginapi.Version, PluginID: params.PluginID, PluginVersion: params.PluginVersion,
				Capabilities: []string{"ui"}, Entries: params.DeclaredEntries, Healthy: true, Health: "ready",
			})
		case pluginapi.MethodInitialized:
		case pluginapi.MethodHealth:
			server.writeResult(request.ID, map[string]any{"healthy": true, "message": "kubernetes client ready"})
		case pluginapi.MethodCancel:
			var payload struct {
				ID json.RawMessage `json:"id"`
			}
			if json.Unmarshal(request.Params, &payload) == nil && len(payload.ID) > 0 {
				server.cancelRequest(cancelKey(payload.ID))
			}
		case pluginapi.MethodShutdown:
			server.cancelAll()
			server.wg.Wait()
			server.writeResult(request.ID, map[string]any{})
			return 0
		case pluginapi.MethodUICall:
			var uiRequest pluginapi.UIRequest
			if err := json.Unmarshal(request.Params, &uiRequest); err != nil {
				server.writeError(request.ID, -32602, "invalid UI request")
				continue
			}
			server.startUIRequest(request.ID, uiRequest)
		default:
			if len(request.ID) > 0 {
				server.writeError(request.ID, -32601, "method not found")
			}
		}
	}
}

func (s *rpcServer) startUIRequest(id json.RawMessage, request pluginapi.UIRequest) {
	key := cancelKey(id)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	s.mu.Lock()
	if s.closed || len(s.inflight) >= maxK8sInflight {
		s.mu.Unlock()
		cancel()
		s.writeError(id, -32001, "Kubernetes request limit reached or plugin is shutting down")
		return
	}
	s.inflight[key] = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer cancel()
		response, err := s.service.HandleUI(ctx, request)
		s.mu.Lock()
		delete(s.inflight, key)
		closed := s.closed
		s.mu.Unlock()
		if closed || ctx.Err() != nil {
			return
		}
		if err != nil {
			var kubeErr *cluster.Error
			if errors.As(err, &kubeErr) {
				s.writeError(id, -32000, kubeErr.Message)
			} else {
				s.writeError(id, -32000, "Kubernetes request failed")
			}
			return
		}
		s.writeResult(id, response)
	}()
}

func cancelKey(raw json.RawMessage) string {
	return strings.TrimSpace(string(raw))
}

func (s *rpcServer) cancelRequest(key string) {
	s.mu.Lock()
	cancel := s.inflight[key]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *rpcServer) cancelAll() {
	s.mu.Lock()
	s.closed = true
	cancels := make([]context.CancelFunc, 0, len(s.inflight))
	for _, cancel := range s.inflight {
		cancels = append(cancels, cancel)
	}
	s.inflight = map[string]context.CancelFunc{}
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (s *rpcServer) writeResult(id json.RawMessage, result any) {
	if s.host != nil {
		_ = s.host.WriteResult(id, result)
	}
}

func (s *rpcServer) writeError(id json.RawMessage, code int, message string) {
	if s.host != nil {
		_ = s.host.WriteError(id, code, message)
	}
}
