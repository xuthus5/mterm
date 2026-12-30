package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
	pluginimpl "mterm/plugins/k8s/internal/plugin"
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
	server := &rpcServer{host: pluginapi.NewHostClient(&buffer), inflight: map[string]context.CancelFunc{}, service: service}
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

func writeK8sRPCFrame(t *testing.T, w io.Writer, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

func TestK8sDuplexHostRemoteSession(t *testing.T) {
	var localCreated atomic.Int64
	local := cluster.NewManager(func(context.Context, cluster.Config) (*cluster.Cluster, error) {
		localCreated.Add(1)
		return nil, fmt.Errorf("local kubeconfig must not be loaded")
	})
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	host := pluginapi.NewHostClient(outW)
	service := pluginimpl.NewServiceWithRemote(local, func(sessionKey string) cluster.RemoteSource {
		return cluster.NewHostRemoteSource(host, sessionKey)
	})
	done := make(chan int, 1)
	go func() { done <- serveRPCWithHost(service, inR, host) }()
	responses := bufio.NewReader(outR)

	writeK8sRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: pluginapi.MethodInitialize, Params: json.RawMessage(`{"pluginId":"com.example.k8s","pluginVersion":"0.3.0","declaredEntries":[]}`)})
	line, err := responses.ReadBytes('\n')
	if err != nil || !strings.Contains(string(line), `"id":1`) {
		t.Fatalf("initialize response = %q, %v", line, err)
	}
	writeK8sRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`2`), Method: pluginapi.MethodUICall, Params: json.RawMessage(`{"action":"open","session":{"key":"pane-1","paneKey":"pane-1","hostId":"h1","hostName":"web-1","connected":true,"remote":true}}`)})

	namespaces, _ := json.Marshal(corev1.NamespaceList{Items: []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "default"}}}})
	pods, _ := json.Marshal(corev1.PodList{Items: []corev1.Pod{{
		ObjectMeta: metav1.ObjectMeta{Name: "remote-web", Namespace: "default"},
		Spec:       corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{{Name: "app", Image: "nginx:1.27"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
	}}})
	hostCalls := 0
	for {
		line, err := responses.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read plugin frame: %v", err)
		}
		var envelope struct {
			ID     json.RawMessage     `json:"id"`
			Method string              `json:"method"`
			Params json.RawMessage     `json:"params"`
			Result json.RawMessage     `json:"result"`
			Error  *pluginapi.RPCError `json:"error"`
		}
		if err := json.Unmarshal(line, &envelope); err != nil {
			t.Fatalf("decode plugin frame %q: %v", line, err)
		}
		if envelope.Method != "" {
			if envelope.Method != pluginapi.HostMethodSessionKubectl {
				t.Fatalf("unexpected plugin host method = %q", envelope.Method)
			}
			var req pluginapi.SessionKubectlRequest
			if err := json.Unmarshal(envelope.Params, &req); err != nil || req.SessionKey != "pane-1" {
				t.Fatalf("host kubectl params = %s, %v", envelope.Params, err)
			}
			hostCalls++
			result := pluginapi.SessionKubectlResult{Object: json.RawMessage(`{"items":[]}`)}
			switch {
			case req.Operation == pluginapi.KubectlOperationContexts:
				result = pluginapi.SessionKubectlResult{Contexts: []string{"prod"}, CurrentContext: "prod"}
			case req.Operation == pluginapi.KubectlOperationList && req.Resource == "namespaces":
				result = pluginapi.SessionKubectlResult{Object: namespaces}
			case req.Operation == pluginapi.KubectlOperationList && req.Resource == "pods":
				result = pluginapi.SessionKubectlResult{Object: pods}
			}
			rawResult, _ := json.Marshal(result)
			writeK8sRPCFrame(t, inW, pluginapi.RPCResponse{JSONRPC: "2.0", ID: envelope.ID, Result: rawResult})
			continue
		}
		if string(envelope.ID) != "2" {
			t.Fatalf("unexpected plugin response = %s", line)
		}
		if envelope.Error != nil {
			t.Fatalf("UI request failed: %+v", envelope.Error)
		}
		var ui pluginapi.UIResponse
		if err := json.Unmarshal(envelope.Result, &ui); err != nil {
			t.Fatal(err)
		}
		rawView, _ := json.Marshal(ui.View)
		for _, want := range []string{"Remote SSH · web-1", "Cluster overview", "1/1", "prod", "default"} {
			if !strings.Contains(string(rawView), want) {
				t.Fatalf("duplex K8s view missing %q: %s", want, rawView)
			}
		}
		if strings.Contains(string(rawView), "Kubeconfig required") {
			t.Fatalf("duplex K8s remote view exposed local setup: %s", rawView)
		}
		break
	}
	if hostCalls == 0 || localCreated.Load() != 0 {
		t.Fatalf("duplex K8s hostCalls=%d localCreated=%d", hostCalls, localCreated.Load())
	}
	writeK8sRPCFrame(t, inW, pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`3`), Method: pluginapi.MethodShutdown, Params: json.RawMessage(`{}`)})
	line, err = responses.ReadBytes('\n')
	if err != nil || !strings.Contains(string(line), `"id":3`) {
		t.Fatalf("shutdown response = %q, %v", line, err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveRPCWithHost exit code = %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serveRPCWithHost did not exit")
	}
	service.Close()
}
