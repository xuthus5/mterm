package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
)

func readyContainer(name string) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: name, Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
}

func crashContainer(name string, restarts int32) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: name, RestartCount: restarts, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
}

func testPod(name, app, node string, phase corev1.PodPhase, statuses ...corev1.ContainerStatus) *corev1.Pod {
	containers := make([]corev1.Container, 0, max(1, len(statuses)))
	for _, status := range statuses {
		containers = append(containers, corev1.Container{Name: status.Name, Image: "example.invalid/" + status.Name + ":1"})
	}
	if len(containers) == 0 {
		containers = []corev1.Container{{Name: "app", Image: "example.invalid/app:1"}}
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Labels: map[string]string{"app": app}},
		Spec:       corev1.PodSpec{NodeName: node, Containers: containers},
		Status:     corev1.PodStatus{Phase: phase, ContainerStatuses: statuses},
	}
}

func newTestFixture(t *testing.T, extra ...runtime.Object) *pluginFixture {
	t.Helper()
	f := newPluginFixture(t)
	objects := append([]runtime.Object{}, pluginObjects()...)
	objects = append(objects, extra...)
	f.prod = fake.NewSimpleClientset(objects...)
	return f
}

func findListView(view pluginapi.View, id string) pluginapi.View {
	if view.Type == "list" && view.ID == id {
		return view
	}
	for _, child := range view.Children {
		if found := findListView(child, id); found.Type != "" {
			return found
		}
	}
	return pluginapi.View{}
}

func findAnyViewByID(view pluginapi.View, id string) pluginapi.View {
	if view.ID == id {
		return view
	}
	for _, child := range view.Children {
		if found := findAnyViewByID(child, id); found.Type != "" {
			return found
		}
	}
	return pluginapi.View{}
}

func findListViewByTitle(view pluginapi.View, id, title string) (pluginapi.View, pluginapi.Item, bool) {
	list := findListView(view, id)
	for _, item := range list.Items {
		if item.Title == title {
			return list, item, true
		}
	}
	return list, pluginapi.Item{}, false
}

func sendSessionFormAction(t *testing.T, service *Service, session *pluginapi.SessionInfo, action string, values map[string]any) pluginapi.UIResponse {
	t.Helper()
	payload := map[string]any{"actionId": action, "values": values}
	raw, _ := json.Marshal(payload)
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: action, Value: raw})
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Session: session, Value: eventRaw})
	if err != nil {
		t.Fatalf("session form action %s: %v", action, err)
	}
	return response
}

func listTitles(view pluginapi.View, id string) []string {
	list := findListView(view, id)
	out := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		out = append(out, item.Title)
	}
	return out
}

func viewHasText(view pluginapi.View, needle string) bool {
	return strings.Contains(viewText(view), needle)
}

func TestK8sQueryFilterSortReset(t *testing.T) {
	crash := testPod("crash-pod", "web", "node-1", corev1.PodRunning, crashContainer("web", 7))
	db := testPod("db-pod", "db", "node-2", corev1.PodRunning, readyContainer("db"))
	pending := testPod("pending-pod", "db", "node-2", corev1.PodPending)
	f := newTestFixture(t, crash, db, pending)
	inserter := &fakeTerminalInserter{}
	f.service.SetTerminalInserter(inserter)
	f.configure(t, "prod", "default")
	session := localSessionInfo()
	response := sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindPods, nil)

	titles := listTitles(response.View, "resources")
	if len(titles) != 4 || titles[0] != "crash-pod" {
		t.Fatalf("initial pod order = %v", titles)
	}
	response = sendSessionFormAction(t, f.service, session, "apply-query", map[string]any{"query": "", "filter": "danger", "sort": "name"})
	titles = listTitles(response.View, "resources")
	if len(titles) != 1 || titles[0] != "crash-pod" {
		t.Fatalf("danger filter = %v", titles)
	}
	if text := viewText(response.View); !strings.Contains(text, "Showing 1 of 1 Pods") || !strings.Contains(text, "4 total before filters") {
		t.Fatalf("filter summary = %s", text)
	}
	response = sendSessionFormAction(t, f.service, session, "apply-query", map[string]any{"query": "", "filter": "all", "sort": "restarts"})
	titles = listTitles(response.View, "resources")
	if len(titles) != 4 || titles[0] != "crash-pod" || titles[1] != "web-1" {
		t.Fatalf("restarts sort = %v", titles)
	}
	response = sendSessionFormAction(t, f.service, session, "apply-query", map[string]any{"query": "crash", "filter": "all", "sort": "name"})
	titles = listTitles(response.View, "resources")
	if len(titles) != 1 || titles[0] != "crash-pod" {
		t.Fatalf("search filter = %v", titles)
	}
	response = sendSessionFormAction(t, f.service, session, "apply-query", map[string]any{"query": "", "filter": "healthy", "sort": "newest"})
	titles = listTitles(response.View, "resources")
	if strings.Contains(strings.Join(titles, ","), "crash-pod") || strings.Contains(strings.Join(titles, ","), "pending-pod") {
		t.Fatalf("healthy filter kept abnormal pods: %v", titles)
	}
	f.service.mu.Lock()
	epochBefore := f.service.states["local"].formEpoch
	f.service.mu.Unlock()
	sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindNodes, nil)
	response = sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindPods, nil)
	f.service.mu.Lock()
	state := f.service.states["local"]
	if state.query != "" || state.healthFilter != "" || state.sortBy != "name" || state.reveal != defaultReveal || state.formEpoch == epochBefore {
		f.service.mu.Unlock()
		t.Fatalf("browse state not reset after kind switch: query=%q filter=%q sort=%q reveal=%d epoch=%d", state.query, state.healthFilter, state.sortBy, state.reveal, state.formEpoch)
	}
	f.service.mu.Unlock()
	if len(listTitles(response.View, "resources")) != 4 {
		t.Fatalf("kind switch did not restore all pods: %v", listTitles(response.View, "resources"))
	}
	response = sendSessionFormAction(t, f.service, session, "apply-query", map[string]any{"query": "crash", "filter": "all", "sort": "name"})
	_, crashItem, ok := findListViewByTitle(response.View, "resources", "crash-pod")
	if !ok {
		t.Fatal("filtered crash pod missing")
	}
	response = sendRemoteUIAction(t, f.service, session, "detail", map[string]any{"itemId": crashItem.ID})
	// Navigating or refreshing a detail view must keep the list query state.
	response = sendRemoteUIAction(t, f.service, session, "back", nil)
	if titles := listTitles(response.View, "resources"); len(titles) != 1 || titles[0] != "crash-pod" {
		t.Fatalf("query state lost after detail round-trip: %v", titles)
	}
	f.service.mu.Lock()
	queryAfterBack := f.service.states["local"].query
	f.service.mu.Unlock()
	if queryAfterBack != "crash" {
		t.Fatalf("query after back = %q", queryAfterBack)
	}

	sendSessionFormAction(t, f.service, session, "apply-selection", map[string]any{"context": "prod", "namespace": cluster.NamespaceAll})
	response = sendRemoteUIAction(t, f.service, session, "apply-query", map[string]any{"query": "", "filter": "all", "sort": "name"})
	response = sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindPods, nil)
	_, first, ok := findListViewByTitle(response.View, "resources", "crash-pod")
	if !ok || !strings.HasPrefix(first.Subtitle, "default ·") {
		t.Fatalf("all-namespace pod row missing namespace prefix: %+v ok=%t", first, ok)
	}
}

func TestK8sRevealPaginationBounds(t *testing.T) {
	extras := make([]runtime.Object, 0, 130)
	for i := 0; i < 130; i++ {
		extras = append(extras, testPod(fmt.Sprintf("pod-%03d", i), "web", "node-1", corev1.PodRunning, readyContainer("app")))
	}
	f := newTestFixture(t, extras...)
	f.configure(t, "prod", "default")
	session := localSessionInfo()
	response := sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindPods, nil)
	if got := len(listTitles(response.View, "resources")); got != defaultReveal {
		t.Fatalf("initial reveal = %d", got)
	}
	if !viewHasText(response.View, "Showing 20 of 131 Pods") {
		t.Fatalf("initial summary = %s", viewText(response.View))
	}
	for i := 0; i < 4; i++ {
		response = sendRemoteUIAction(t, f.service, session, "show-more", nil)
	}
	if got := len(listTitles(response.View, "resources")); got != maxReveal {
		t.Fatalf("max reveal = %d", got)
	}
	if !viewHasText(response.View, "Showing the first 100 of 131 Pods") {
		t.Fatalf("reveal limit notice missing: %s", viewText(response.View))
	}
	if viewHasText(response.View, "Load more") {
		t.Fatal("load more button remained at hard reveal cap")
	}
}

func TestK8sOverviewAttentionAndRelatedPodsLocal(t *testing.T) {
	replicas := int32(2)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.27"}}}},
		},
		Status: appsv1.DeploymentStatus{ReadyReplicas: 1, AvailableReplicas: 1},
	}
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.0.0.10", Selector: map[string]string{"app": "web"}, Ports: []corev1.ServicePort{{Name: "http", Port: 80, Protocol: corev1.ProtocolTCP}}},
	}
	node2 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-2"},
		Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}},
	}
	crash := testPod("crash-pod", "web", "node-1", corev1.PodRunning, crashContainer("web", 4))
	db := testPod("db-pod", "db", "node-2", corev1.PodRunning, readyContainer("db"))
	f := newTestFixture(t, deployment, service, node2, crash, db)
	inserter := &fakeTerminalInserter{}
	f.service.SetTerminalInserter(inserter)
	f.configure(t, "prod", "default")
	session := localSessionInfo()
	response := sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindOverview, nil)
	text := viewText(response.View)
	for _, want := range []string{"Cluster overview", "1/2", "Needs attention", "crash-pod", "node-2", "Recent events"} {
		if !strings.Contains(text, want) {
			t.Fatalf("overview missing %q: %s", want, text)
		}
	}
	if stat := findAnyViewByID(response.View, "stat-nodes"); stat.Type != "stat" || stat.Tone != "warning" {
		t.Fatalf("nodes stat = %+v", stat)
	}
	if stat := findAnyViewByID(response.View, "stat-pods"); stat.Type != "stat" || stat.Tone != "warning" || stat.Text != "2/3" {
		t.Fatalf("pods stat = %+v", stat)
	}
	if stat := findAnyViewByID(response.View, "stat-events"); stat.Type != "stat" || stat.Tone != "warning" || stat.Text != "1" {
		t.Fatalf("events stat = %+v", stat)
	}
	_, attentionItem, ok := findListViewByTitle(response.View, "attention", "crash-pod")
	if !ok || !itemHasAction(attentionItem, "pod-enter") || !itemHasAction(attentionItem, "detail") {
		t.Fatalf("attention pod row = %+v ok=%t", attentionItem, ok)
	}
	response = sendRemoteUIAction(t, f.service, session, "detail", map[string]any{"itemId": attentionItem.ID})
	if !viewHasText(response.View, "crash-pod") || !viewHasText(response.View, "Back") {
		t.Fatalf("attention pod detail not opened: %s", viewText(response.View))
	}

	response = sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindDeployments, nil)
	_, deploymentItem, ok := findListViewByTitle(response.View, "resources", "web")
	if !ok || !itemHasAction(deploymentItem, "related-pods") {
		t.Fatalf("deployment row missing related pods action: %+v ok=%t", deploymentItem, ok)
	}
	response = sendRemoteUIAction(t, f.service, session, "related-pods", map[string]any{"itemId": deploymentItem.ID})
	if !viewHasText(response.View, "Related Pods") || !viewHasText(response.View, "Pods for Deployments/web") {
		t.Fatalf("deployment relation banner missing: %s", viewText(response.View))
	}
	titles := listTitles(response.View, "resources")
	if len(titles) != 2 || strings.Join(titles, ",") != "crash-pod,web-1" {
		t.Fatalf("deployment related pods = %v", titles)
	}
	f.service.mu.Lock()
	relation := f.service.states["local"].relation
	f.service.mu.Unlock()
	if relation == nil || relation.LabelSelector != "app=web" || relation.FieldSelector != "" {
		t.Fatalf("deployment relation selectors = %+v", relation)
	}
	response = sendRemoteUIAction(t, f.service, session, "clear-relation", nil)
	if len(listTitles(response.View, "resources")) != 3 {
		t.Fatalf("clear relation did not restore all pods: %v", listTitles(response.View, "resources"))
	}

	response = sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindServices, nil)
	_, serviceItem, _ := findListViewByTitle(response.View, "resources", "web")
	response = sendRemoteUIAction(t, f.service, session, "related-pods", map[string]any{"itemId": serviceItem.ID})
	if titles := listTitles(response.View, "resources"); len(titles) != 2 || strings.Join(titles, ",") != "crash-pod,web-1" {
		t.Fatalf("service related pods = %v", titles)
	}
	sendRemoteUIAction(t, f.service, session, "clear-relation", nil)

	response = sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindNodes, nil)
	_, nodeItemValue, _ := findListViewByTitle(response.View, "resources", "node-1")
	response = sendRemoteUIAction(t, f.service, session, "related-pods", map[string]any{"itemId": nodeItemValue.ID})
	if titles := listTitles(response.View, "resources"); len(titles) != 2 || strings.Join(titles, ",") != "crash-pod,web-1" {
		t.Fatalf("node related pods = %v", titles)
	}
	f.service.mu.Lock()
	relation = f.service.states["local"].relation
	f.service.mu.Unlock()
	if relation == nil || relation.FieldSelector != "spec.nodeName=node-1" || relation.Namespace != cluster.NamespaceAll {
		t.Fatalf("node relation selectors = %+v", relation)
	}
}

func TestK8sRemoteRelatedPodsSelectors(t *testing.T) {
	web := *testPod("web-1", "web", "node-1", corev1.PodRunning, readyContainer("app"))
	db := *testPod("db-pod", "db", "node-2", corev1.PodRunning, readyContainer("app"))
	source := &pluginRemoteSource{contexts: []string{"prod"}, current: "prod", pods: []corev1.Pod{web, db}, pod: &web}
	service, _, localCreated := newRemotePluginService(map[string]*pluginRemoteSource{"pane-1": source})
	t.Cleanup(service.Close)
	session := remotePluginSession("pane-1", "h1", "web-1", true)
	response := sendRemoteUIAction(t, service, session, "view:"+cluster.KindNodes, nil)
	_, nodeItemValue, ok := findListViewByTitle(response.View, "resources", "node-1")
	if !ok || !itemHasAction(nodeItemValue, "related-pods") {
		t.Fatalf("remote node row = %+v ok=%t", nodeItemValue, ok)
	}
	response = sendRemoteUIAction(t, service, session, "related-pods", map[string]any{"itemId": nodeItemValue.ID})
	if titles := listTitles(response.View, "resources"); len(titles) != 1 || titles[0] != "web-1" {
		t.Fatalf("remote node related pods = %v", titles)
	}
	if len(source.listPodCalls) != 1 || source.listPodCalls[0].fieldSelector != "spec.nodeName=node-1" || source.listPodCalls[0].namespace != "" {
		t.Fatalf("remote related pod selector calls = %+v", source.listPodCalls)
	}
	if localCreated.Load() != 0 {
		t.Fatal("remote relation fell back to local cluster")
	}
}

func TestK8sEventDetailRelatedJumpAndInvalidContainerPreview(t *testing.T) {
	multi := testPod("multi", "web", "node-1", corev1.PodRunning, readyContainer("web"), readyContainer("sidecar"))
	f := newTestFixture(t, multi)
	f.configure(t, "prod", "default")
	session := localSessionInfo()
	sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindEvents, nil)
	response := sendRemoteUIAction(t, f.service, session, "detail:events:default:evt-1", nil)
	if !viewHasText(response.View, "Open related") || !viewHasText(response.View, "evt-1") {
		t.Fatalf("event detail missing related jump: %s", viewText(response.View))
	}
	response = sendRemoteUIAction(t, f.service, session, "open-related", nil)
	text := viewText(response.View)
	if !strings.Contains(text, "web-1") || !strings.Contains(text, "Containers") || !strings.Contains(text, "Pod logs") {
		t.Fatalf("related object jump did not open pod: %s", text)
	}
	f.service.mu.Lock()
	detail := f.service.states["local"].detail
	f.service.mu.Unlock()
	if detail == nil || detail.Kind != cluster.KindPods || detail.Name != "web-1" {
		t.Fatalf("related detail target = %+v", detail)
	}

	response = sendRemoteUIAction(t, f.service, session, "pod-logs:missing", nil)
	if !viewHasText(response.View, "select a valid container") {
		t.Fatalf("invalid container preview did not report an error: %s", viewText(response.View))
	}
	response = sendRemoteUIAction(t, f.service, session, "pod-logs:web", nil)
	if !viewHasText(response.View, "Container: web") {
		t.Fatalf("valid container preview missing: %s", viewText(response.View))
	}
}

func TestK8sTerminalNoticeSurvivesRefreshAndClearsOnAction(t *testing.T) {
	f := newPluginFixture(t)
	inserter := &fakeTerminalInserter{}
	session := localSessionInfo()
	response := openLocalPodsWithInserter(t, f, inserter, session)
	pod, _ := findListItemByTitle(response.View, "web-1")
	sendRemoteUIAction(t, f.service, session, "pod-enter", map[string]any{"itemId": pod.ID})

	refreshEvent, _ := json.Marshal(pluginapi.UIEvent{Kind: "refresh"})
	response, err := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Session: session, Value: refreshEvent})
	if err != nil {
		t.Fatal(err)
	}
	if !viewHasText(response.View, "Command inserted into the terminal") {
		t.Fatalf("refresh cleared terminal notice: %s", viewText(response.View))
	}
	response = sendRemoteUIAction(t, f.service, session, "refresh", nil)
	if viewHasText(response.View, "Command inserted into the terminal") {
		t.Fatalf("user action did not clear terminal notice: %s", viewText(response.View))
	}
}

func TestK8sChangeKubeconfigFlow(t *testing.T) {
	f := newPluginFixture(t)
	f.configure(t, "prod", "default")
	session := localSessionInfo()
	response := sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindPods, nil)
	if !viewHasText(response.View, "Change kubeconfig") || viewHasText(response.View, "Connect") {
		t.Fatalf("connected local view does not expose compact kubeconfig entry: %s", viewText(response.View))
	}
	response = sendRemoteUIAction(t, f.service, session, "change-kubeconfig", nil)
	text := viewText(response.View)
	if !strings.Contains(text, "Change kubeconfig") || !strings.Contains(text, "Cancel") || !strings.Contains(text, "Connect") {
		t.Fatalf("change kubeconfig setup card missing: %s", text)
	}
	response = sendRemoteUIAction(t, f.service, session, "cancel-kubeconfig-change", nil)
	if viewHasText(response.View, "Cancel") || !viewHasText(response.View, "Cluster overview") && !viewHasText(response.View, "Pods") {
		t.Fatalf("cancel change kubeconfig did not restore view: %s", viewText(response.View))
	}
}
