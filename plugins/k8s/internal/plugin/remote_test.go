package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
)

type pluginRemoteSource struct {
	mu           sync.Mutex
	contexts     []string
	current      string
	pods         []corev1.Pod
	pod          *corev1.Pod
	logs         string
	contextCalls int
	listCalls    int
	listPodCalls []struct {
		namespace, labelSelector, fieldSelector string
	}
	getCalls int
	logCalls int
	listErr  error
}

func (s *pluginRemoteSource) Contexts(context.Context) ([]string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.contextCalls++
	if s.listErr != nil {
		return nil, "", s.listErr
	}
	return append([]string(nil), s.contexts...), s.current, nil
}

func (s *pluginRemoteSource) List(_ context.Context, _, namespace, kind string) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listCalls++
	if s.listErr != nil {
		return nil, s.listErr
	}
	switch kind {
	case "namespaces":
		items := []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, {ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}}
		raw, _ := json.Marshal(corev1.NamespaceList{Items: items})
		return raw, nil
	case cluster.KindNodes:
		raw, _ := json.Marshal(corev1.NodeList{Items: []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}}}})
		return raw, nil
	case cluster.KindPods:
		items := make([]corev1.Pod, 0, len(s.pods))
		for _, item := range s.pods {
			if namespace == "" || namespace == cluster.NamespaceAll || item.Namespace == namespace {
				items = append(items, item)
			}
		}
		raw, _ := json.Marshal(corev1.PodList{Items: items})
		return raw, nil
	case cluster.KindEvents:
		return json.RawMessage(`{"items":[]}`), nil
	default:
		return json.RawMessage(`{"items":[]}`), nil
	}
}

func (s *pluginRemoteSource) ListPods(_ context.Context, _, namespace, labelSelector, fieldSelector string) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listCalls++
	s.listPodCalls = append(s.listPodCalls, struct {
		namespace, labelSelector, fieldSelector string
	}{namespace: namespace, labelSelector: labelSelector, fieldSelector: fieldSelector})
	if s.listErr != nil {
		return nil, s.listErr
	}
	items := make([]corev1.Pod, 0, len(s.pods))
	for _, item := range s.pods {
		if namespace != "" && namespace != cluster.NamespaceAll && item.Namespace != namespace {
			continue
		}
		if labelSelector != "" && !podMatchesLabelSelector(item, labelSelector) {
			continue
		}
		if fieldSelector != "" && !podMatchesFieldSelector(item, fieldSelector) {
			continue
		}
		items = append(items, item)
	}
	raw, _ := json.Marshal(corev1.PodList{Items: items})
	return raw, nil
}

func podMatchesLabelSelector(pod corev1.Pod, selector string) bool {
	for _, term := range strings.Split(selector, ",") {
		kv := strings.SplitN(term, "=", 2)
		if len(kv) != 2 || pod.Labels[kv[0]] != kv[1] {
			return false
		}
	}
	return true
}

func podMatchesFieldSelector(pod corev1.Pod, selector string) bool {
	for _, term := range strings.Split(selector, ",") {
		kv := strings.SplitN(term, "=", 2)
		if len(kv) != 2 {
			return false
		}
		switch kv[0] {
		case "spec.nodeName":
			if pod.Spec.NodeName != kv[1] {
				return false
			}
		case "metadata.name":
			if pod.Name != kv[1] {
				return false
			}
		case "metadata.namespace":
			if pod.Namespace != kv[1] {
				return false
			}
		case "status.phase":
			if string(pod.Status.Phase) != kv[1] {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (s *pluginRemoteSource) Get(_ context.Context, _, _, kind, name string) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getCalls++
	if kind != cluster.KindPods || s.pod == nil || s.pod.Name != name {
		return nil, &cluster.Error{Kind: cluster.ErrNotFound, Op: "get", Name: name, Message: "resource not found"}
	}
	raw, _ := json.Marshal(s.pod)
	return raw, nil
}

func (s *pluginRemoteSource) PodLogs(_ context.Context, _, _, name, container string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logCalls++
	if name == "" || container == "" {
		return "", &cluster.Error{Kind: cluster.ErrUnsupported, Op: "logs", Message: "missing pod or container"}
	}
	return s.logs, nil
}

func (s *pluginRemoteSource) RelatedEvents(context.Context, string, string, string, string) (json.RawMessage, error) {
	return json.RawMessage(`{"items":[]}`), nil
}

func remotePluginSession(key, hostID, hostName string, connected bool) *pluginapi.SessionInfo {
	return &pluginapi.SessionInfo{Key: key, TabKey: "tab-" + key, PaneKey: key, HostID: hostID, HostName: hostName, Connected: connected, Remote: true}
}

func remotePod(name, namespace string) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{{Name: "app", Image: "nginx:1.27"}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, PodIP: "10.0.0.9",
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	}
}

func sendRemoteUIAction(t *testing.T, service *Service, session *pluginapi.SessionInfo, action string, extra map[string]any) pluginapi.UIResponse {
	t.Helper()
	payload := map[string]any{"actionId": action}
	for key, value := range extra {
		payload[key] = value
	}
	raw, _ := json.Marshal(payload)
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: action, Value: raw})
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Session: session, Value: eventRaw})
	if err != nil {
		t.Fatalf("remote action %s: %v", action, err)
	}
	return response
}

func newRemotePluginService(sources map[string]*pluginRemoteSource) (*Service, *[]string, *atomic.Int64) {
	var localCreated atomic.Int64
	local := cluster.NewManager(func(context.Context, cluster.Config) (*cluster.Cluster, error) {
		localCreated.Add(1)
		return nil, errors.New("local kubeconfig must not be used for an SSH session")
	})
	var mu sync.Mutex
	var factoryCalls []string
	service := NewServiceWithRemote(local, func(sessionKey string) cluster.RemoteSource {
		mu.Lock()
		factoryCalls = append(factoryCalls, sessionKey)
		mu.Unlock()
		if source := sources[sessionKey]; source != nil {
			return source
		}
		return &pluginRemoteSource{contexts: []string{"prod"}, current: "prod"}
	})
	return service, &factoryCalls, &localCreated
}

func TestK8sRemoteSessionUsesOnlyRemoteSource(t *testing.T) {
	pod := remotePod("remote-web", "default")
	source := &pluginRemoteSource{contexts: []string{"prod"}, current: "prod", pods: []corev1.Pod{pod}, pod: &pod}
	service, factoryCalls, localCreated := newRemotePluginService(map[string]*pluginRemoteSource{"pane-1": source})
	t.Cleanup(service.Close)
	session := remotePluginSession("pane-1", "h1", "web-1", true)

	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: session})
	if err != nil {
		t.Fatal(err)
	}
	text := viewText(response.View)
	for _, want := range []string{"Remote SSH · web-1", "prod", "default", "Nodes", "Pods"} {
		if !strings.Contains(text, want) {
			t.Fatalf("remote overview missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "Kubeconfig required") || strings.Contains(text, "Kubeconfig path") {
		t.Fatalf("remote session exposed local kubeconfig form: %s", text)
	}
	if localCreated.Load() != 0 || source.contextCalls == 0 {
		t.Fatalf("remote overview used local=%d remoteContexts=%d", localCreated.Load(), source.contextCalls)
	}

	response = sendRemoteUIAction(t, service, session, "view:"+cluster.KindPods, nil)
	text = viewText(response.View)
	if !strings.Contains(text, "remote-web") || strings.Contains(text, "Kubeconfig required") {
		t.Fatalf("remote pods view = %s", text)
	}
	if localCreated.Load() != 0 {
		t.Fatal("remote resource view fell back to local kubeconfig")
	}
	if len(*factoryCalls) != 1 || (*factoryCalls)[0] != "pane-1" {
		t.Fatalf("remote factories = %v", *factoryCalls)
	}
	if response.View.RefreshMs != 15000 {
		t.Fatalf("remote polling interval = %d", response.View.RefreshMs)
	}
}

func TestK8sRemoteDetailAndPodLogsFlow(t *testing.T) {
	pod := remotePod("remote-web", "default")
	source := &pluginRemoteSource{contexts: []string{"prod"}, current: "prod", pods: []corev1.Pod{pod}, pod: &pod, logs: "remote-log-line\n"}
	service, _, localCreated := newRemotePluginService(map[string]*pluginRemoteSource{"pane-1": source})
	t.Cleanup(service.Close)
	session := remotePluginSession("pane-1", "h1", "web-1", true)

	response := sendRemoteUIAction(t, service, session, "view:"+cluster.KindPods, nil)
	var lists []pluginapi.View
	findLists(response.View, &lists)
	if len(lists) != 1 || len(lists[0].Items) != 1 {
		t.Fatalf("remote pod list = %+v", lists)
	}
	itemID := lists[0].Items[0].ID
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: "detail", Value: json.RawMessage(fmt.Sprintf(`{"actionId":"detail","itemId":%q}`, itemID))})
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Session: session, Value: eventRaw})
	if err != nil {
		t.Fatal(err)
	}
	if text := viewText(response.View); !strings.Contains(text, "remote-web") || !strings.Contains(text, "Pod logs") {
		t.Fatalf("remote pod detail = %s", text)
	}
	response = sendRemoteUIAction(t, service, session, "pod-logs", nil)
	if text := viewText(response.View); !strings.Contains(text, "remote-log-line") {
		t.Fatalf("remote pod logs = %s", text)
	}
	if localCreated.Load() != 0 || source.logCalls != 1 {
		t.Fatalf("remote logs local=%d logCalls=%d", localCreated.Load(), source.logCalls)
	}
}

func TestK8sRemoteDisconnectAndMissingPermissionNeverFallBack(t *testing.T) {
	pod := remotePod("remote-web", "default")
	source := &pluginRemoteSource{contexts: []string{"prod"}, current: "prod", pods: []corev1.Pod{pod}, pod: &pod}
	service, _, localCreated := newRemotePluginService(map[string]*pluginRemoteSource{"pane-1": source})
	t.Cleanup(service.Close)
	session := remotePluginSession("pane-1", "h1", "web-1", true)

	if _, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: session}); err != nil {
		t.Fatal(err)
	}
	beforeLists := source.listCalls
	disconnected := remotePluginSession("pane-1", "h1", "web-1", false)
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: disconnected})
	if err != nil {
		t.Fatal(err)
	}
	text := viewText(response.View)
	if !strings.Contains(text, "Disconnected") || !strings.Contains(text, "local kubeconfig is not used") {
		t.Fatalf("disconnected view = %s", text)
	}
	if strings.Contains(text, "Kubeconfig required") || response.View.RefreshMs != 0 || source.listCalls != beforeLists || localCreated.Load() != 0 {
		t.Fatalf("disconnected fallback refresh=%d remoteLists=%d local=%d view=%s", response.View.RefreshMs, source.listCalls, localCreated.Load(), text)
	}

	response, err = service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: session})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(viewText(response.View), "Disconnected") || response.View.RefreshMs != 15000 || source.listCalls <= beforeLists {
		t.Fatalf("reconnect did not restore remote polling: %s", viewText(response.View))
	}

	missing := &pluginapi.SessionInfo{Key: "pane-permission", Remote: true}
	response, err = service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: missing})
	if err != nil {
		t.Fatal(err)
	}
	text = viewText(response.View)
	if !strings.Contains(text, "Permission required") || !strings.Contains(text, "local kubeconfig is not substituted") {
		t.Fatalf("missing permission view = %s", text)
	}
	if strings.Contains(text, "Kubeconfig required") || response.View.RefreshMs != 0 {
		t.Fatalf("missing permission fell back to local setup: %s", text)
	}
	_ = sendRemoteUIAction(t, service, missing, "connect-kubeconfig", map[string]any{"kubeconfigPath": "/tmp/config"})
	if localCreated.Load() != 0 {
		t.Fatalf("remote missing-permission session loaded local kubeconfig %d times", localCreated.Load())
	}
}

func TestK8sRemoteReadPermissionDeniedShowsPermissionRequired(t *testing.T) {
	source := &pluginRemoteSource{
		contexts: []string{"prod"}, current: "prod",
		listErr: &cluster.Error{Kind: cluster.ErrPermission, Op: "remote", Message: "permission_denied: missing session:k8s-read"},
	}
	service, _, localCreated := newRemotePluginService(map[string]*pluginRemoteSource{"pane-1": source})
	t.Cleanup(service.Close)
	session := remotePluginSession("pane-1", "h1", "web-1", true)

	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: session})
	if err != nil {
		t.Fatal(err)
	}
	text := viewText(response.View)
	if !strings.Contains(text, "Permission required") || !strings.Contains(text, "local kubeconfig is not substituted") {
		t.Fatalf("host permission-denied view = %s", text)
	}
	if strings.Contains(text, "Kubeconfig required") || response.View.RefreshMs != 0 || localCreated.Load() != 0 {
		t.Fatalf("permission-denied remote view fell back: refresh=%d local=%d view=%s", response.View.RefreshMs, localCreated.Load(), text)
	}

	source.listErr = nil
	response = sendRemoteUIAction(t, service, session, "refresh", nil)
	text = viewText(response.View)
	if strings.Contains(text, "Permission required") || !strings.Contains(text, "Remote SSH · web-1") || response.View.RefreshMs != 15000 {
		t.Fatalf("permission recovery view refresh=%d: %s", response.View.RefreshMs, text)
	}
	if localCreated.Load() != 0 {
		t.Fatal("remote permission recovery loaded local kubeconfig")
	}
}

func TestK8sMultipleRemoteSessionsStayIsolated(t *testing.T) {
	podA := remotePod("pod-a", "default")
	podB := remotePod("pod-b", "default")
	sourceA := &pluginRemoteSource{contexts: []string{"prod"}, current: "prod", pods: []corev1.Pod{podA}, pod: &podA}
	sourceB := &pluginRemoteSource{contexts: []string{"prod"}, current: "prod", pods: []corev1.Pod{podB}, pod: &podB}
	service, _, localCreated := newRemotePluginService(map[string]*pluginRemoteSource{"pane-a": sourceA, "pane-b": sourceB})
	t.Cleanup(service.Close)
	sessionA := remotePluginSession("pane-a", "h1", "web-1", true)
	sessionB := remotePluginSession("pane-b", "h2", "db-1", true)

	viewA := viewText(sendRemoteUIAction(t, service, sessionA, "view:"+cluster.KindPods, nil).View)
	viewB := viewText(sendRemoteUIAction(t, service, sessionB, "view:"+cluster.KindPods, nil).View)
	if !strings.Contains(viewA, "pod-a") || strings.Contains(viewA, "pod-b") || !strings.Contains(viewB, "pod-b") || strings.Contains(viewB, "pod-a") {
		t.Fatalf("remote session data leaked: a=%s b=%s", viewA, viewB)
	}
	pausedA := sendRemoteUIAction(t, service, sessionA, "toggle-pause", nil)
	openedB := sendRemoteUIAction(t, service, sessionB, "refresh", nil)
	if pausedA.View.RefreshMs != 0 || openedB.View.RefreshMs != 15000 {
		t.Fatalf("remote pause state leaked: a=%d b=%d", pausedA.View.RefreshMs, openedB.View.RefreshMs)
	}
	viewA = viewText(sendRemoteUIAction(t, service, sessionA, "refresh", nil).View)
	if !strings.Contains(viewA, "pod-a") || strings.Contains(viewA, "pod-b") {
		t.Fatalf("session A data changed after B refresh: %s", viewA)
	}
	if localCreated.Load() != 0 {
		t.Fatal("multi-session remote views used local cluster")
	}
	if local := targetForSession(&pluginapi.SessionInfo{Key: "local-1", Connected: true}); local.remote {
		t.Fatalf("local shell target marked remote: %+v", local)
	}
	if missing := targetForSession(&pluginapi.SessionInfo{Key: "pane-x", Remote: true}); !missing.remote || !missing.permissionMissing {
		t.Fatalf("remote without HostID was not marked permission-missing: %+v", missing)
	}
}
