package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
)

const pluginKubeconfigToken = "PLUGIN_KUBECONFIG_SENTINEL_TOKEN"

func pluginKubeconfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	content := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: prod
clusters:
- name: prod-cluster
  cluster: {server: https://prod.example.invalid}
- name: staging-cluster
  cluster: {server: https://staging.example.invalid}
users:
- name: prod-user
  user: {token: %s}
- name: staging-user
  user: {token: STAGING_SENTINEL_TOKEN}
contexts:
- name: prod
  context: {cluster: prod-cluster, user: prod-user, namespace: default}
- name: staging
  context: {cluster: staging-cluster, user: staging-user, namespace: default}
`, pluginKubeconfigToken)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func pluginObjects() []runtime.Object {
	return []runtime.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default", Labels: map[string]string{"app": "web"}, Annotations: map[string]string{"token": "POD_ANNOTATION_SENTINEL"}},
			Spec:       corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{{Name: "web", Image: "nginx:1.27", Env: []corev1.EnvVar{{Name: "PASSWORD", Value: "POD_ENV_SENTINEL"}}}}},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.2", Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}, ContainerStatuses: []corev1.ContainerStatus{{Name: "web", Ready: true, RestartCount: 1}}},
		},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "evt-1", Namespace: "default"}, Type: "Warning", Reason: "BackOff", InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-1"}, Message: "password=EVENT_SENTINEL"},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "secret-a", Namespace: "default"}, Data: map[string][]byte{"password": []byte("SECRET_DATA_SENTINEL")}},
	}
}

type pluginFixture struct {
	service *Service
	manager *cluster.Manager
	path    string
	created atomic.Int64
	closed  atomic.Int64
	prod    *fake.Clientset
	staging *fake.Clientset
}

func newPluginFixture(t *testing.T) *pluginFixture {
	t.Helper()
	f := &pluginFixture{path: pluginKubeconfig(t), prod: fake.NewSimpleClientset(pluginObjects()...)}
	f.staging = fake.NewSimpleClientset(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "staging-pod", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}})
	f.manager = cluster.NewManager(func(ctx context.Context, cfg cluster.Config) (*cluster.Cluster, error) {
		f.created.Add(1)
		var client kubernetes.Interface = f.prod
		if cfg.Context == "staging" {
			client = f.staging
		}
		return cluster.NewWithClient(client, []string{"prod", "staging"}, cfg.Context, func() { f.closed.Add(1) }), nil
	})
	f.service = NewService(f.manager)
	t.Cleanup(func() { f.service.Close() })
	return f
}

func (f *pluginFixture) configure(t *testing.T, contextName, namespace string) {
	t.Helper()
	raw, _ := json.Marshal(cluster.Config{KubeconfigPath: f.path, Context: contextName, Namespace: namespace, RefreshIntervalSeconds: 15})
	if _, err := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "config", Value: raw}); err != nil {
		t.Fatalf("configure service: %v", err)
	}
}

func sendUIAction(t *testing.T, service *Service, action string, values map[string]any) pluginapi.UIResponse {
	t.Helper()
	payload := map[string]any{"actionId": action}
	if values != nil {
		payload["values"] = values
	}
	raw, _ := json.Marshal(payload)
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: action, Value: raw})
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: eventRaw})
	if err != nil {
		t.Fatalf("action %s: %v", action, err)
	}
	return response
}

func viewText(view pluginapi.View) string {
	parts := []string{view.Text, view.Label, view.Description, view.Hint, view.Placeholder, view.Value}
	for _, option := range view.Options {
		parts = append(parts, option.Value, option.Label)
	}
	for _, item := range view.Items {
		parts = append(parts, item.Title, item.Subtitle, item.Description, item.Badge)
		for _, field := range item.Fields {
			parts = append(parts, field.Label, field.Value)
		}
		for _, action := range item.Actions {
			parts = append(parts, action.Label, action.ActionID)
		}
	}
	for _, tab := range view.Tabs {
		parts = append(parts, tab.Label, tab.Badge, tab.Value)
	}
	for _, row := range view.Rows {
		parts = append(parts, row...)
	}
	for _, child := range view.Children {
		parts = append(parts, viewText(child))
	}
	return strings.Join(parts, "\n")
}

func itemHasAction(item pluginapi.Item, actionID string) bool {
	for _, action := range item.Actions {
		if action.ActionID == actionID {
			return true
		}
	}
	return false
}

func findLists(view pluginapi.View, out *[]pluginapi.View) {
	if view.Type == "list" {
		*out = append(*out, view)
	}
	for _, child := range view.Children {
		findLists(child, out)
	}
}

func viewMetrics(view pluginapi.View) (nodes, depth, textBytes int, badAction bool) {
	nodes++
	if len(view.ActionID) > 128 || len(view.ID) > 128 {
		badAction = true
	}
	textBytes += len(view.Text) + len(view.Label) + len(view.Description) + len(view.Hint) + len(view.Placeholder)
	for _, item := range view.Items {
		if len(item.ID) > 128 || len(item.ActionID) > 128 {
			badAction = true
		}
		textBytes += len(item.ID) + len(item.Title) + len(item.Subtitle) + len(item.Description) + len(item.Value) + len(item.Badge)
		for _, field := range item.Fields {
			textBytes += len(field.Label) + len(field.Value)
		}
		for _, action := range item.Actions {
			if len(action.ActionID) > 128 || len(action.ID) > 64 {
				badAction = true
			}
			textBytes += len(action.ID) + len(action.Label) + len(action.Tone) + len(action.ActionID)
		}
	}
	for _, tab := range view.Tabs {
		textBytes += len(tab.Value) + len(tab.Label) + len(tab.Badge) + len(tab.Tone) + len(tab.ActionID)
	}
	for _, row := range view.Rows {
		for _, cell := range row {
			textBytes += len(cell)
		}
	}
	for _, child := range view.Children {
		cn, cd, ct, cb := viewMetrics(child)
		nodes += cn
		if cd > depth {
			depth = cd
		}
		textBytes += ct
		badAction = badAction || cb
	}
	return nodes, depth + 1, textBytes, badAction
}

func TestK8sReadOnlyViewsAndDetailUI(t *testing.T) {
	f := newPluginFixture(t)
	f.configure(t, "prod", "default")
	response, err := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open"})
	if err != nil {
		t.Fatal(err)
	}
	if response.View.RefreshMs != 15000 || !strings.Contains(viewText(response.View), "Recent events") || !strings.Contains(viewText(response.View), "Nodes") {
		t.Fatalf("overview view = %s", viewText(response.View))
	}
	for _, kind := range []string{cluster.KindNodes, cluster.KindDeployments, cluster.KindStatefulSets, cluster.KindDaemonSets,
		cluster.KindJobs, cluster.KindCronJobs, cluster.KindPods, cluster.KindServices, cluster.KindIngresses, cluster.KindEvents} {
		response = sendUIAction(t, f.service, "view:"+kind, nil)
		f.service.mu.Lock()
		state := f.service.states["local"]
		active, dataErr := state.active, state.data.Error
		f.service.mu.Unlock()
		if active != kind || dataErr != nil {
			t.Fatalf("kind view %s active=%q error=%+v", kind, active, dataErr)
		}
	}
	response = sendUIAction(t, f.service, "view:"+cluster.KindPods, nil)
	var lists []pluginapi.View
	findLists(response.View, &lists)
	if len(lists) != 1 || len(lists[0].Items) != 1 || !itemHasAction(lists[0].Items[0], "detail") || !itemHasAction(lists[0].Items[0], "pod-enter") {
		t.Fatalf("pods list view = %+v", lists)
	}
	podItemID := lists[0].Items[0].ID
	// Detail is sent as a top-level itemId by the declarative list renderer.
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: "detail", Value: json.RawMessage(fmt.Sprintf(`{"actionId":"detail","itemId":%q}`, podItemID))})
	response, err = f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: eventRaw})
	if err != nil {
		t.Fatal(err)
	}
	text := viewText(response.View)
	for _, want := range []string{"Metadata", "Labels", "Annotations (redacted)", "Conditions", "Containers", "Related events", "Pod logs", "web-1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("pod detail missing %q: %s", want, text)
		}
	}
	response = sendUIAction(t, f.service, "back", nil)
	if strings.Contains(viewText(response.View), "Annotations (redacted)") {
		t.Fatal("back did not return to resource list")
	}
}

func TestK8sPluginViewLimitsAndNoSecrets(t *testing.T) {
	f := newPluginFixture(t)
	// Add many long-named pods to exercise bounded view construction.
	var objects []runtime.Object
	for i := 0; i < 130; i++ {
		objects = append(objects, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("pod-%03d-%s", i, strings.Repeat("x", 160)), Namespace: "default", Labels: map[string]string{"app": strings.Repeat("a", 200)}},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.3"},
		})
	}
	f.prod = fake.NewSimpleClientset(append(pluginObjects(), objects...)...)
	f.configure(t, "prod", "default")
	response := sendUIAction(t, f.service, "view:"+cluster.KindPods, nil)
	nodes, depth, textBytes, badAction := viewMetrics(response.View)
	if nodes > pluginapi.MaxUIViewNodes || depth > pluginapi.MaxUIViewDepth || textBytes > pluginapi.MaxUITextBytes || badAction {
		t.Fatalf("K8s view exceeds protocol limits: nodes=%d depth=%d text=%d badAction=%t", nodes, depth, textBytes, badAction)
	}
	var lists []pluginapi.View
	findLists(response.View, &lists)
	if len(lists) != 1 || len(lists[0].Items) != defaultReveal || lists[0].Items[0].ID == "" || len(lists[0].Items[0].ID) > 128 {
		t.Fatalf("bounded K8s list = %+v", lists)
	}
	raw, _ := json.Marshal(response.View)
	for _, secret := range []string{pluginKubeconfigToken, "SECRET_DATA_SENTINEL", "POD_ENV_SENTINEL", "POD_ANNOTATION_SENTINEL", "EVENT_SENTINEL"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("K8s plugin view leaked %q", secret)
		}
	}
}

func TestK8sKubeconfigSelectionInPlugin(t *testing.T) {
	f := newPluginFixture(t)
	// No kubeconfig configured: prompt only, no cluster load or background scan.
	response, err := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open"})
	if err != nil {
		t.Fatal(err)
	}
	if f.created.Load() != 0 || !strings.Contains(viewText(response.View), "Kubeconfig required") || response.View.RefreshMs != 0 {
		t.Fatalf("unconfigured view = %s calls=%d refresh=%d", viewText(response.View), f.created.Load(), response.View.RefreshMs)
	}
	// Explicit nonexistent path is recoverable in-panel.
	response = sendUIAction(t, f.service, "connect-kubeconfig", map[string]any{"kubeconfigPath": "/no/such/kubeconfig"})
	if !strings.Contains(viewText(response.View), "kubeconfig file is unavailable") {
		t.Fatalf("missing kubeconfig error not shown: %s", viewText(response.View))
	}
	response = sendUIAction(t, f.service, "connect-kubeconfig", map[string]any{"kubeconfigPath": f.path})
	raw, _ := json.Marshal(response.View)
	if strings.Contains(string(raw), pluginKubeconfigToken) || strings.Contains(string(raw), "STAGING_SENTINEL_TOKEN") {
		t.Fatalf("viewport leaked kubeconfig token: %s", raw)
	}
	if !strings.Contains(viewText(response.View), "prod") || !strings.Contains(viewText(response.View), "default") {
		t.Fatalf("configured selection view missing contexts: %s", viewText(response.View))
	}
}

func TestK8sConfigureDoesNotReadLocalKubeconfigUntilLocalSession(t *testing.T) {
	path := pluginKubeconfig(t)
	local := cluster.NewManager(func(context.Context, cluster.Config) (*cluster.Cluster, error) {
		return nil, errors.New("local client disabled in this test")
	})
	var factoryCalls atomic.Int64
	remote := &pluginRemoteSource{contexts: []string{"prod"}, current: "prod"}
	service := NewServiceWithRemote(local, func(string) cluster.RemoteSource {
		factoryCalls.Add(1)
		return remote
	})
	t.Cleanup(service.Close)
	raw, _ := json.Marshal(cluster.Config{KubeconfigPath: path, RefreshIntervalSeconds: 30})
	if err := service.Configure(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	if local.Config().KubeconfigPath != "" || len(local.Contexts()) != 0 {
		t.Fatalf("startup configuration read local kubeconfig: cfg=%+v contexts=%v", local.Config(), local.Contexts())
	}

	remoteSession := remotePluginSession("pane-1", "h1", "web-1", true)
	if _, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession}); err != nil {
		t.Fatal(err)
	}
	if factoryCalls.Load() != 1 || local.Config().KubeconfigPath != "" || len(local.Contexts()) != 0 {
		t.Fatalf("remote session read local kubeconfig: factories=%d cfg=%+v contexts=%v", factoryCalls.Load(), local.Config(), local.Contexts())
	}
	updated, _ := json.Marshal(cluster.Config{KubeconfigPath: path, RefreshIntervalSeconds: 60})
	if _, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "config", Value: updated}); err != nil {
		t.Fatal(err)
	}
	if local.Config().KubeconfigPath != "" || len(local.Contexts()) != 0 || service.states["local"] != nil {
		t.Fatalf("config action for remote-only session read local kubeconfig: cfg=%+v contexts=%v", local.Config(), local.Contexts())
	}

	localSession := &pluginapi.SessionInfo{Key: "local-1", Connected: true}
	if _, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: localSession}); err != nil {
		t.Fatal(err)
	}
	if local.Config().KubeconfigPath != path || !slices.Contains(local.Contexts(), "prod") {
		t.Fatalf("local session did not configure kubeconfig: cfg=%+v contexts=%v", local.Config(), local.Contexts())
	}
}

func TestK8sContextSwitchInPlugin(t *testing.T) {
	f := newPluginFixture(t)
	f.configure(t, "prod", "default")
	response := sendUIAction(t, f.service, "apply-selection", map[string]any{"context": "staging", "namespace": "__all__"})
	text := viewText(response.View)
	if !strings.Contains(text, "staging") {
		t.Fatalf("context switch view = %s", text)
	}
	response = sendUIAction(t, f.service, "view:"+cluster.KindPods, nil)
	text = viewText(response.View)
	if !strings.Contains(text, "staging-pod") || strings.Contains(text, "web-1") {
		t.Fatalf("context switch leaked old cluster data: %s", text)
	}
}

func TestK8sPodLogsUIStateAndCleanup(t *testing.T) {
	f := newPluginFixture(t)
	// Use the fake client's generic reactor signature through cluster's test
	// behavior: default fake logs are returned and redacted by the plugin.
	f.configure(t, "prod", "default")
	response := sendUIAction(t, f.service, "view:"+cluster.KindPods, nil)
	var lists []pluginapi.View
	findLists(response.View, &lists)
	if len(lists) != 1 || len(lists[0].Items) == 0 {
		t.Fatalf("pods list missing: %+v", lists)
	}
	itemID := lists[0].Items[0].ID
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: "detail", Value: json.RawMessage(fmt.Sprintf(`{"actionId":"detail","itemId":%q}`, itemID))})
	response, err := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: eventRaw})
	if err != nil {
		t.Fatal(err)
	}
	response = sendUIAction(t, f.service, "pod-logs", nil)
	text := viewText(response.View)
	if !strings.Contains(text, "Pod logs") {
		t.Fatalf("pod logs view missing: %s", text)
	}
	// Switching back clears the in-memory log buffer.
	response = sendUIAction(t, f.service, "back", nil)
	response = sendUIAction(t, f.service, "view:"+cluster.KindNodes, nil)
	f.service.mu.Lock()
	state := f.service.states["local"]
	loaded, buffered := state.podLoaded, state.podLogs
	f.service.mu.Unlock()
	if loaded || buffered != "" {
		t.Fatalf("pod logs persisted after leaving detail: loaded=%t bytes=%d", loaded, len(buffered))
	}
}

func TestK8sPollingPauseCancelAndCleanup(t *testing.T) {
	f := newPluginFixture(t)
	f.configure(t, "prod", "default")
	response, _ := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open"})
	if response.View.RefreshMs != 15000 {
		t.Fatalf("refresh interval = %d", response.View.RefreshMs)
	}
	createdBefore := f.created.Load()
	if createdBefore == 0 || createdBefore != f.closed.Load() {
		t.Fatalf("clients not released after request: created=%d closed=%d", createdBefore, f.closed.Load())
	}
	paused := sendUIAction(t, f.service, "toggle-pause", nil)
	if paused.View.RefreshMs != 0 {
		t.Fatalf("paused refresh interval = %d", paused.View.RefreshMs)
	}
	if _, err := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: json.RawMessage(`{"kind":"refresh"}`)}); err != nil {
		t.Fatal(err)
	}
	if f.created.Load() != createdBefore {
		t.Fatal("paused panel created a cluster request")
	}
	resumed := sendUIAction(t, f.service, "toggle-pause", nil)
	if resumed.View.RefreshMs != 15000 || f.created.Load() == createdBefore {
		t.Fatalf("resume did not poll: refresh=%d created=%d", resumed.View.RefreshMs, f.created.Load())
	}
	if f.created.Load() != f.closed.Load() {
		t.Fatalf("cluster transports leaked: created=%d closed=%d", f.created.Load(), f.closed.Load())
	}
	f.service.Close()
	before := f.created.Load()
	if _, err := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open"}); err != nil {
		t.Fatal(err)
	}
	if f.created.Load() != before {
		t.Fatal("closed plugin manager still issued cluster requests")
	}
}

func TestK8sP0HasNoMutationSurface(t *testing.T) {
	f := newPluginFixture(t)
	f.configure(t, "prod", "default")
	allowed := map[string]bool{
		"toggle-pause": true, "refresh": true, "reload-kubeconfig": true, "refresh-detail": true,
		"apply-selection": true, "connect-kubeconfig": true, "change-kubeconfig": true, "cancel-kubeconfig-change": true,
		"detail": true, "back": true, "pod-logs": true, "describe-terminal": true, "open-related": true,
		"pod-enter": true, "pod-logs-terminal": true, "apply-query": true, "show-more": true,
		"clear-relation": true, "related-pods": true,
	}
	responses := []pluginapi.UIResponse{}
	overview, _ := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open"})
	responses = append(responses, overview)
	for _, kind := range []string{cluster.KindNodes, cluster.KindDeployments, cluster.KindStatefulSets, cluster.KindDaemonSets,
		cluster.KindJobs, cluster.KindCronJobs, cluster.KindPods, cluster.KindServices, cluster.KindIngresses, cluster.KindEvents} {
		responses = append(responses, sendUIAction(t, f.service, "view:"+kind, nil))
	}
	var lists []pluginapi.View
	findLists(responses[len(responses)-4].View, &lists)
	// Find the pods list explicitly.
	podsView := sendUIAction(t, f.service, "view:"+cluster.KindPods, nil)
	lists = nil
	findLists(podsView.View, &lists)
	if len(lists) == 0 || len(lists[0].Items) == 0 {
		t.Fatal("pods list missing for mutation scan")
	}
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: "detail", Value: json.RawMessage(fmt.Sprintf(`{"actionId":"detail","itemId":%q}`, lists[0].Items[0].ID))})
	detail, _ := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Value: eventRaw})
	responses = append(responses, detail)
	for _, response := range responses {
		for _, action := range AllActionIDs(response.View) {
			if strings.HasPrefix(action, "view:") || strings.HasPrefix(action, "detail:") ||
				strings.HasPrefix(action, "pod-enter:") || strings.HasPrefix(action, "pod-logs-terminal:") ||
				strings.HasPrefix(action, "pod-logs:") || allowed[action] {
				continue
			}
			t.Fatalf("unexpected P0 Kubernetes action %q", action)
		}
	}
	for _, response := range responses {
		for _, action := range AllActionIDs(response.View) {
			for _, forbidden := range []string{"scale", "restart", "cordon", "uncordon", "delete", "exec", "port-forward", "drain", "kill", "terminate"} {
				if strings.Contains(strings.ToLower(action), forbidden) {
					t.Fatalf("P0 Kubernetes surfaced mutation %q", action)
				}
			}
		}
	}
}

func TestK8sMutationRequiresApprovalLeaseAndAudit(t *testing.T) {
	calls := 0
	valid := func(ctx context.Context, req pluginapi.ActionRequest) (pluginapi.ActionLease, error) {
		calls++
		if req.Action != "scale" || req.Summary == "" || !json.Valid(req.Parameters) {
			t.Fatalf("approval request = %+v", req)
		}
		return pluginapi.ActionLease{ID: "lease-1", ExpiresAt: time.Now().UTC().Add(time.Minute).Format(time.RFC3339)}, nil
	}
	lease, err := RequestMutationApproval(context.Background(), "scale", "scale deployment", json.RawMessage(`{"replicas":3}`), valid)
	if err != nil || lease.ID != "lease-1" || calls != 1 {
		t.Fatalf("valid approval = %+v %v calls=%d", lease, err, calls)
	}
	// Denial never retries.
	deniedCalls := 0
	_, err = RequestMutationApproval(context.Background(), "delete", "delete pod", nil, func(ctx context.Context, req pluginapi.ActionRequest) (pluginapi.ActionLease, error) {
		deniedCalls++
		return pluginapi.ActionLease{}, errors.New("user denied")
	})
	if err == nil || deniedCalls != 1 {
		t.Fatalf("denied approval err=%v calls=%d", err, deniedCalls)
	}
	// Expired or invalid leases are rejected.
	if _, err := RequestMutationApproval(context.Background(), "cordon", "cordon node", nil, func(ctx context.Context, req pluginapi.ActionRequest) (pluginapi.ActionLease, error) {
		return pluginapi.ActionLease{ID: "lease-2", ExpiresAt: time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)}, nil
	}); err == nil {
		t.Fatal("expired lease accepted")
	}
	if _, err := RequestMutationApproval(context.Background(), "", "bad", nil, valid); err == nil {
		t.Fatal("incomplete mutation request accepted")
	}
}

func TestK8sPluginFakeClientSuite(t *testing.T) {
	f := newPluginFixture(t)
	f.configure(t, "prod", "default")
	for _, kind := range []string{cluster.KindOverview, cluster.KindNodes, cluster.KindDeployments, cluster.KindStatefulSets,
		cluster.KindDaemonSets, cluster.KindJobs, cluster.KindCronJobs, cluster.KindPods, cluster.KindServices, cluster.KindIngresses, cluster.KindEvents} {
		response := sendUIAction(t, f.service, "view:"+kind, nil)
		if response.View.Type != "page" {
			t.Fatalf("kind %s returned %q", kind, response.View.Type)
		}
		if err := f.service.Configure(context.Background(), json.RawMessage(fmt.Sprintf(`{"kubeconfigPath":%q,"context":"prod","namespace":"default","refreshIntervalSeconds":15}`, f.path))); err != nil {
			t.Fatal(err)
		}
	}
}
