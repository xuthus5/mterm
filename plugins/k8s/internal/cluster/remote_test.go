package cluster

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	pluginapi "mterm/pkg/pluginapi/v1"
)

func mustRemoteJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type fakeRemoteSource struct {
	mu                sync.Mutex
	contexts          []string
	current           string
	contextsErr       error
	listFn            func(context.Context, string, string, string) (json.RawMessage, error)
	getFn             func(context.Context, string, string, string, string) (json.RawMessage, error)
	logsFn            func(context.Context, string, string, string, string) (string, error)
	relatedEventsFn   func(context.Context, string, string, string, string) (json.RawMessage, error)
	listPodsFn        func(context.Context, string, string, string, string) (json.RawMessage, error)
	listCalls         []remoteListCall
	listPodCalls      []remoteListPodCall
	getCalls          []remoteGetCall
	logCalls          []remoteLogCall
	relatedEventsCall []remoteEventCall
}

type remoteListCall struct {
	contextName, namespace, kind string
}

type remoteListPodCall struct {
	contextName, namespace, labelSelector, fieldSelector string
}

type remoteGetCall struct {
	contextName, namespace, kind, name string
}

type remoteLogCall struct {
	contextName, namespace, name, container string
}

type remoteEventCall struct {
	contextName, namespace, kind, name string
}

func (s *fakeRemoteSource) Contexts(context.Context) ([]string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.contextsErr != nil {
		return nil, "", s.contextsErr
	}
	return append([]string(nil), s.contexts...), s.current, nil
}

func (s *fakeRemoteSource) List(ctx context.Context, contextName, namespace, kind string) (json.RawMessage, error) {
	s.mu.Lock()
	s.listCalls = append(s.listCalls, remoteListCall{contextName: contextName, namespace: namespace, kind: kind})
	fn := s.listFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, contextName, namespace, kind)
	}
	return json.RawMessage(`{"items":[]}`), nil
}

func (s *fakeRemoteSource) ListPods(ctx context.Context, contextName, namespace, labelSelector, fieldSelector string) (json.RawMessage, error) {
	s.mu.Lock()
	s.listPodCalls = append(s.listPodCalls, remoteListPodCall{contextName: contextName, namespace: namespace, labelSelector: labelSelector, fieldSelector: fieldSelector})
	fn := s.listPodsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, contextName, namespace, labelSelector, fieldSelector)
	}
	return json.RawMessage(`{"items":[]}`), nil
}

func (s *fakeRemoteSource) Get(ctx context.Context, contextName, namespace, kind, name string) (json.RawMessage, error) {
	s.mu.Lock()
	s.getCalls = append(s.getCalls, remoteGetCall{contextName: contextName, namespace: namespace, kind: kind, name: name})
	fn := s.getFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, contextName, namespace, kind, name)
	}
	return nil, &Error{Kind: ErrNotFound, Op: "get", Namespace: namespace, Name: name, Message: "not found"}
}

func (s *fakeRemoteSource) PodLogs(ctx context.Context, contextName, namespace, name, container string) (string, error) {
	s.mu.Lock()
	s.logCalls = append(s.logCalls, remoteLogCall{contextName: contextName, namespace: namespace, name: name, container: container})
	fn := s.logsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, contextName, namespace, name, container)
	}
	return "", nil
}

func (s *fakeRemoteSource) RelatedEvents(ctx context.Context, contextName, namespace, kind, name string) (json.RawMessage, error) {
	s.mu.Lock()
	s.relatedEventsCall = append(s.relatedEventsCall, remoteEventCall{contextName: contextName, namespace: namespace, kind: kind, name: name})
	fn := s.relatedEventsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, contextName, namespace, kind, name)
	}
	return json.RawMessage(`{"items":[]}`), nil
}

func newRemoteFixtureSource(t *testing.T) *fakeRemoteSource {
	t.Helper()
	namespaces := mustRemoteJSON(t, corev1.NamespaceList{Items: []corev1.Namespace{
		{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}},
	}})
	nodes := mustRemoteJSON(t, corev1.NodeList{Items: []corev1.Node{{
		ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
		Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
	}}})
	pods := mustRemoteJSON(t, corev1.PodList{Items: []corev1.Pod{{
		ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default", Labels: map[string]string{"app": "web"}},
		Spec:       corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{{Name: "web", Image: "nginx:1.27"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.2"},
	}}})
	events := mustRemoteJSON(t, corev1.EventList{Items: []corev1.Event{{
		ObjectMeta: metav1.ObjectMeta{Name: "evt-1", Namespace: "default"},
		Type:       "Warning", Reason: "BackOff", Message: "restart backoff",
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-1"},
		LastTimestamp:  metav1.Now(),
	}}})
	empty := json.RawMessage(`{"items":[]}`)
	deployments := json.RawMessage(`{"items":[{"metadata":{"name":"web","namespace":"default"}}]}`)
	podObject := mustRemoteJSON(t, corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.27"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	})
	return &fakeRemoteSource{
		contexts: []string{"staging", "prod"}, current: "prod",
		listFn: func(_ context.Context, contextName, namespace, kind string) (json.RawMessage, error) {
			if contextName == "staging" {
				if kind == kindNamespaces {
					return mustRemoteJSON(t, corev1.NamespaceList{Items: []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "staging-ns"}}}}), nil
				}
				if kind == KindPods {
					return mustRemoteJSON(t, corev1.PodList{Items: []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "staging-pod", Namespace: "staging-ns"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}}}), nil
				}
				return empty, nil
			}
			switch kind {
			case kindNamespaces:
				return namespaces, nil
			case KindNodes:
				return nodes, nil
			case KindPods:
				return pods, nil
			case KindEvents:
				return events, nil
			case KindDeployments:
				if namespace == "team-a" {
					return json.RawMessage(`{"items":[]}`), nil
				}
				return deployments, nil
			default:
				return empty, nil
			}
		},
		getFn: func(_ context.Context, _, _, kind, name string) (json.RawMessage, error) {
			if kind == KindPods && name == "web-1" {
				return podObject, nil
			}
			return nil, &Error{Kind: ErrNotFound, Op: "get", Name: name, Message: "resource not found"}
		},
		logsFn: func(_ context.Context, _, _, _, container string) (string, error) {
			if container != "web" {
				return "", &Error{Kind: ErrUnsupported, Op: "read pod logs", Message: "container was not resolved"}
			}
			return "line-1\nline-2\n", nil
		},
		relatedEventsFn: func(context.Context, string, string, string, string) (json.RawMessage, error) {
			return events, nil
		},
	}
}

func TestRemoteManagerOverviewSelectionDetailAndLogs(t *testing.T) {
	source := newRemoteFixtureSource(t)
	manager := NewRemoteManager(source)
	ctx := context.Background()
	data, err := manager.ViewData(ctx, KindOverview)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(data.Contexts, ",") != "prod,staging" || data.Context != "prod" || strings.Join(data.Namespaces, ",") != "default,team-a" || data.Namespace != "default" {
		t.Fatalf("overview selection = %+v", data)
	}
	if data.Overview == nil {
		t.Fatal("overview missing")
	}
	counts := map[string]string{}
	for _, count := range data.Overview.Counts {
		counts[count.Label] = count.Value
	}
	if counts["Namespaces"] != "2" || counts["Nodes"] != "1 ready / 1" || !strings.HasPrefix(counts["Pods"], "1 running / 1") || counts["Workloads"] != "1" {
		t.Fatalf("overview counts = %+v", counts)
	}
	if len(data.Overview.RecentEvents) != 1 {
		t.Fatalf("recent events = %+v", data.Overview.RecentEvents)
	}

	pods, err := manager.ViewData(ctx, KindPods)
	if err != nil {
		t.Fatal(err)
	}
	if len(pods.Items) != 1 || pods.Items[0].Name != "web-1" || pods.Items[0].Namespace != "default" {
		t.Fatalf("remote pods = %+v", pods.Items)
	}
	detail, err := manager.Detail(ctx, KindPods, "default", "web-1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Name != "web-1" || len(detail.Fields) == 0 || len(detail.Events) == 0 {
		t.Fatalf("remote detail = %+v", detail)
	}
	logs, err := manager.PodLogs(ctx, "default", "web-1", "")
	if err != nil || !strings.Contains(logs, "line-1") {
		t.Fatalf("remote logs = %q, %v", logs, err)
	}
	if len(source.logCalls) != 1 || source.logCalls[0].container != "web" {
		t.Fatalf("remote pod container resolution = %+v", source.logCalls)
	}

	if err := manager.SwitchContext(ctx, "staging"); err != nil {
		t.Fatal(err)
	}
	data, err = manager.ViewData(ctx, KindPods)
	if err != nil {
		t.Fatal(err)
	}
	if data.Context != "staging" || len(data.Items) != 1 || data.Items[0].Name != "staging-pod" || data.Items[0].Namespace != "staging-ns" {
		t.Fatalf("staging remote view = %+v", data)
	}
	if err := manager.SelectNamespace("team-a"); err == nil {
		t.Fatal("namespace from previous context remained selectable")
	}
	if err := manager.SelectNamespace("staging-ns"); err != nil {
		t.Fatal(err)
	}
	data, err = manager.ViewData(ctx, KindPods)
	if err != nil || data.Namespace != "staging-ns" || len(data.Items) != 1 {
		t.Fatalf("selected remote namespace = %+v, %v", data, err)
	}
	manager.Close()
}

func TestRemoteManagerErrorsAndCloseCancellation(t *testing.T) {
	source := &fakeRemoteSource{contextsErr: &Error{Kind: ErrSession, Op: "load contexts", Message: "ssh disconnected"}}
	manager := NewRemoteManager(source)
	_, err := manager.ViewData(context.Background(), KindOverview)
	if err == nil || ErrorInfoFrom(err).Kind != "session" {
		t.Fatalf("contexts failure = %v", err)
	}

	empty := &fakeRemoteSource{}
	manager = NewRemoteManager(empty)
	if _, err := manager.ViewData(context.Background(), KindOverview); err == nil || ErrorInfoFrom(err).Kind != "kubeconfig" {
		t.Fatalf("empty contexts error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	blocked := &fakeRemoteSource{contexts: []string{"prod"}, current: "prod"}
	blocked.listFn = func(ctx context.Context, _, _, kind string) (json.RawMessage, error) {
		if kind == KindPods {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return json.RawMessage(`{"items":[]}`), nil
	}
	manager = NewRemoteManager(blocked)
	go func() {
		time.Sleep(20 * time.Millisecond)
		manager.Close()
		cancel()
	}()
	if _, err := manager.ViewData(ctx, KindPods); !errors.Is(err, context.Canceled) {
		t.Fatalf("closed remote manager error = %v", err)
	}
}

func TestHostRemoteSourceMethodsAndErrorMapping(t *testing.T) {
	toHostR, toHostW := io.Pipe()
	defer toHostR.Close()
	defer toHostW.Close()
	host := pluginapi.NewHostClient(toHostW)
	defer host.Close(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var methods []string
	var requests []pluginapi.SessionKubectlRequest
	errCh := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(toHostR)
		for i := 0; i < 5; i++ {
			frame, err := pluginapi.ReadFrame(reader, pluginapi.MaxFrameBytes)
			if err != nil {
				errCh <- err
				return
			}
			var request pluginapi.RPCRequest
			if err := json.Unmarshal(frame, &request); err != nil {
				errCh <- err
				return
			}
			methods = append(methods, request.Method)
			var req pluginapi.SessionKubectlRequest
			if err := json.Unmarshal(request.Params, &req); err != nil {
				errCh <- err
				return
			}
			requests = append(requests, req)
			result := pluginapi.SessionKubectlResult{Object: json.RawMessage(`{"items":[]}`)}
			switch req.Operation {
			case pluginapi.KubectlOperationContexts:
				result = pluginapi.SessionKubectlResult{Contexts: []string{"prod"}, CurrentContext: "prod"}
			case pluginapi.KubectlOperationLogs:
				result = pluginapi.SessionKubectlResult{Logs: "pod log"}
			}
			raw, _ := json.Marshal(result)
			host.HandleResponse(request.ID, raw, nil)
		}
		errCh <- nil
	}()

	source := NewHostRemoteSource(host, "pane-1")
	if contexts, current, err := source.Contexts(ctx); err != nil || current != "prod" || len(contexts) != 1 {
		t.Fatalf("contexts = %v %q %v", contexts, current, err)
	}
	if _, err := source.List(ctx, "prod", "default", KindPods); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Get(ctx, "prod", "default", KindPods, "web-1"); err != nil {
		t.Fatal(err)
	}
	if logs, err := source.PodLogs(ctx, "prod", "default", "web-1", "app"); err != nil || logs != "pod log" {
		t.Fatalf("pod logs = %q, %v", logs, err)
	}
	if _, err := source.RelatedEvents(ctx, "prod", "default", "Pod", "web-1"); err != nil {
		t.Fatal(err)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	if len(methods) != 5 || len(requests) != 5 {
		t.Fatalf("host calls = %v %+v", methods, requests)
	}
	for i, method := range methods {
		if method != pluginapi.HostMethodSessionKubectl || requests[i].SessionKey != "pane-1" {
			t.Fatalf("host kubectl request %d = %s %+v", i, method, requests[i])
		}
	}
	if requests[1].Operation != pluginapi.KubectlOperationList || requests[1].Namespace != "default" || requests[1].Resource != KindPods {
		t.Fatalf("remote list request = %+v", requests[1])
	}
	if requests[4].RelatedObjectKind != "Pod" || requests[4].RelatedObjectName != "web-1" {
		t.Fatalf("remote related events request = %+v", requests[4])
	}

	mappings := map[string]string{
		pluginapi.HostErrorReasonSessionUnavailable:     "session",
		pluginapi.HostErrorReasonSessionDisconnected:    "session",
		pluginapi.HostErrorReasonSessionMismatch:        "session",
		pluginapi.HostErrorReasonKubectlMissing:         "unreachable",
		pluginapi.HostErrorReasonKubectlForbidden:       "forbidden",
		pluginapi.HostErrorReasonKubectlUnauthorized:    "unauthorized",
		pluginapi.HostErrorReasonKubectlContextNotFound: "context",
		pluginapi.HostErrorReasonKubectlNotFound:        "not_found",
		pluginapi.HostErrorReasonKubectlUnreachable:     "unreachable",
		pluginapi.HostErrorReasonKubectlTimeout:         "timeout",
		pluginapi.HostErrorReasonKubectlFailed:          "error",
	}
	for reason, wantKind := range mappings {
		err := classifyHostCallError(&pluginapi.HostCallError{Code: -32008, Reason: reason, Message: "mapped"}, "list")
		if got := ErrorInfoFrom(err).Kind; got != wantKind {
			t.Fatalf("reason %q maps to %q, want %q", reason, got, wantKind)
		}
	}
	permissionErr := classifyHostCallError(&pluginapi.HostCallError{
		Code: pluginapi.HostErrorCodePermissionDenied, Reason: pluginapi.HostErrorReasonPermissionDenied,
		Message: "permission_denied: missing session:k8s-read",
	}, "list")
	if !errors.Is(permissionErr, ErrPermission) || ErrorInfoFrom(permissionErr).Kind != "permission" {
		t.Fatalf("permission error mapping = %v (%+v)", permissionErr, ErrorInfoFrom(permissionErr))
	}
	if got := ErrorInfoFrom(classifyHostCallError(&pluginapi.HostCallError{Code: pluginapi.HostErrorCodePermissionDenied}, "list")).Kind; got != "permission" {
		t.Fatalf("permission code-only mapping = %q", got)
	}
}
