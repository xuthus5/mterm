package cluster

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"

	pluginapi "mterm/pkg/pluginapi/v1"
)

func TestHostRemoteSourceListPodsAndTerminalInsert(t *testing.T) {
	reqR, reqW := io.Pipe()
	client := pluginapi.NewHostClient(reqW)
	defer client.Close(nil)
	defer reqR.Close()

	seen := make(chan pluginapi.RPCRequest, 2)
	go func() {
		reader := bufio.NewReader(reqR)
		for i := 0; i < 2; i++ {
			frame, err := pluginapi.ReadFrame(reader, pluginapi.MaxFrameBytes)
			if err != nil {
				return
			}
			var req pluginapi.RPCRequest
			if json.Unmarshal(frame, &req) != nil {
				return
			}
			seen <- req
			var result any
			switch req.Method {
			case pluginapi.HostMethodSessionKubectl:
				result = pluginapi.SessionKubectlResult{Object: json.RawMessage(`{"items":[]}`)}
			case pluginapi.HostMethodSessionTerminalInsert:
				var payload pluginapi.SessionTerminalInsertRequest
				_ = json.Unmarshal(req.Params, &payload)
				result = pluginapi.SessionTerminalInsertResult{Inserted: true, Length: len(payload.Text)}
			default:
				return
			}
			raw, _ := json.Marshal(result)
			client.HandleResponse(req.ID, raw, nil)
		}
	}()

	source := NewHostRemoteSource(client, "pane-1")
	if _, err := source.ListPods(context.Background(), "prod", "default", "app=web", "spec.nodeName=node-1"); err != nil {
		t.Fatalf("ListPods: %v", err)
	}
	kubectlReq := <-seen
	if kubectlReq.Method != pluginapi.HostMethodSessionKubectl {
		t.Fatalf("kubectl method = %q", kubectlReq.Method)
	}
	var payload pluginapi.SessionKubectlRequest
	if err := json.Unmarshal(kubectlReq.Params, &payload); err != nil ||
		payload.SessionKey != "pane-1" || payload.Operation != pluginapi.KubectlOperationList ||
		payload.Resource != KindPods || payload.Namespace != "default" ||
		payload.LabelSelector != "app=web" || payload.FieldSelector != "spec.nodeName=node-1" {
		t.Fatalf("kubectl payload = %+v err=%v", payload, err)
	}

	inserter := NewHostTerminalInserter(client)
	const command = "kubectl --context prod -n default exec -it web-1 -c app -- sh"
	if err := inserter.Insert(context.Background(), "pane-1", command); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	insertReq := <-seen
	if insertReq.Method != pluginapi.HostMethodSessionTerminalInsert {
		t.Fatalf("insert method = %q", insertReq.Method)
	}
	var insertPayload pluginapi.SessionTerminalInsertRequest
	if err := json.Unmarshal(insertReq.Params, &insertPayload); err != nil ||
		insertPayload.SessionKey != "pane-1" || insertPayload.Text != command {
		t.Fatalf("insert payload = %+v err=%v", insertPayload, err)
	}
}
