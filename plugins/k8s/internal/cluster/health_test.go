package cluster

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func podWithState(name string, phase corev1.PodPhase, statuses ...corev1.ContainerStatus) *corev1.Pod {
	containers := make([]corev1.Container, 0, max(1, len(statuses)))
	for _, status := range statuses {
		containers = append(containers, corev1.Container{Name: status.Name, Image: "example.invalid/" + status.Name + ":1"})
	}
	if len(containers) == 0 {
		containers = append(containers, corev1.Container{Name: "app", Image: "example.invalid/app:1"})
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour))},
		Spec:       corev1.PodSpec{NodeName: "node-1", Containers: containers},
		Status:     corev1.PodStatus{Phase: phase, ContainerStatuses: statuses},
	}
}

func TestPodHealthMatrix(t *testing.T) {
	running := corev1.ContainerStatus{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	waiting := corev1.ContainerStatus{Name: "app", Ready: false, RestartCount: 5, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
	imagePull := corev1.ContainerStatus{Name: "app", Ready: false, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}
	notReady := corev1.ContainerStatus{Name: "app", Ready: false, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	terminated := corev1.ContainerStatus{Name: "app", Ready: false, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}}
	terminating := podWithState("terminating", corev1.PodRunning, running)
	now := metav1.Now()
	terminating.DeletionTimestamp = &now

	cases := []struct {
		name     string
		pod      *corev1.Pod
		status   string
		tone     string
		health   string
		severity int
	}{
		{"running", podWithState("running", corev1.PodRunning, running), "Running", ToneSuccess, HealthHealthy, 0},
		{"crash", podWithState("crash", corev1.PodRunning, waiting), "CrashLoopBackOff", ToneDanger, HealthDanger, 3},
		{"image-pull", podWithState("image-pull", corev1.PodPending, imagePull), "ImagePullBackOff", ToneDanger, HealthDanger, 3},
		{"pending", podWithState("pending", corev1.PodPending, notReady), "Pending", ToneWarning, HealthWarning, 2},
		{"not-ready", podWithState("not-ready", corev1.PodRunning, notReady), "NotReady", ToneWarning, HealthWarning, 2},
		{"oom", podWithState("oom", corev1.PodRunning, terminated), "OOMKilled", ToneDanger, HealthDanger, 3},
		{"succeeded", podWithState("succeeded", corev1.PodSucceeded, running), "Completed", ToneSuccess, HealthHealthy, 0},
		{"failed", podWithState("failed", corev1.PodFailed, terminated), "Failed", ToneDanger, HealthDanger, 3},
		{"terminating", terminating, "Terminating", ToneWarning, HealthWarning, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, _, _ := podHealth(tc.pod)
			if got.Status != tc.status || got.Tone != tc.tone || got.Health != tc.health || got.Severity != tc.severity {
				t.Fatalf("pod health = %+v, want status=%s tone=%s health=%s severity=%d", got, tc.status, tc.tone, tc.health, tc.severity)
			}
		})
	}
	webStatus := running
	webStatus.Name = "web"
	sidecarStatus := waiting
	sidecarStatus.Name = "sidecar"
	containers := podContainerSummaries(podWithState("multi", corev1.PodRunning, webStatus, sidecarStatus))
	if len(containers) != 2 || containers[0].State != "Running" || containers[0].Tone != ToneSuccess ||
		containers[1].State != "CrashLoopBackOff" || containers[1].Tone != ToneDanger || containers[1].Restarts != 5 {
		t.Fatalf("container summaries = %+v", containers)
	}
}

func TestWorkloadNodeAndEventHealth(t *testing.T) {
	replicas := int32(3)
	ready := int32(2)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", CreationTimestamp: metav1.NewTime(time.Now().Add(-2 * time.Hour))},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.27"}}}},
		},
		Status: appsv1.DeploymentStatus{ReadyReplicas: ready, AvailableReplicas: ready},
	}
	item := deploymentItem(deployment, time.Now())
	if item.Status != "Progressing" || item.Tone != ToneWarning || item.Health != HealthWarning || item.Severity != 2 {
		t.Fatalf("deployment health = %+v", item)
	}
	if item.Selector["app"] != "web" || len(item.Summary) != 3 || item.Summary[0].Value != "2/3" {
		t.Fatalf("deployment summary/selector = %+v / %+v", item.Summary, item.Selector)
	}

	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node-1", CreationTimestamp: metav1.NewTime(time.Now().Add(-3 * time.Hour))},
		Spec:       corev1.NodeSpec{Unschedulable: true},
		Status: corev1.NodeStatus{
			Capacity:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("8Gi")},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
	nodeItemValue := nodeItem(node, time.Now())
	if nodeItemValue.Status != "SchedulingDisabled" || nodeItemValue.Tone != ToneWarning || nodeItemValue.Health != HealthWarning {
		t.Fatalf("node health = %+v", nodeItemValue)
	}

	warning := &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "evt", Namespace: "default"}, Type: "Warning", Reason: "BackOff", Message: "retrying"}
	eventItemValue := eventItem(warning, time.Now())
	if eventItemValue.Status != "Warning" || eventItemValue.Tone != ToneWarning || eventItemValue.Health != HealthWarning {
		t.Fatalf("warning event = %+v", eventItemValue)
	}
	normal := &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "evt2", Namespace: "default"}, Type: "Normal", Reason: "Started", Message: "ok"}
	if v := eventItem(normal, time.Now()); v.Tone != ToneAccent || v.Health != HealthHealthy {
		t.Fatalf("normal event = %+v", v)
	}
}

func TestBuildAndValidatePodSelectors(t *testing.T) {
	labels := map[string]string{"app": "web", "tier": "api"}
	label, field, err := BuildPodSelectors(labels, "node-1")
	if err != nil || label != "app=web,tier=api" || field != "spec.nodeName=node-1" {
		t.Fatalf("build selectors = %q %q %v", label, field, err)
	}
	if _, _, err := BuildPodSelectors(nil, ""); err == nil {
		t.Fatal("empty selectors accepted")
	}
	if _, _, err := BuildPodSelectors(map[string]string{"bad key": "v"}, ""); err == nil {
		t.Fatal("invalid label key accepted")
	}
	if _, _, err := BuildPodSelectors(nil, "node 1"); err == nil {
		t.Fatal("invalid node name accepted")
	}
	if err := ValidatePodSelectors("app=web;rm", ""); err == nil {
		t.Fatal("injecting label selector accepted")
	}
	if err := ValidatePodSelectors("", "metadata.labels.app=web"); err == nil {
		t.Fatal("unsupported field selector accepted")
	}
	if err := ValidatePodSelectors("", "spec.nodeName=node-1"); err != nil {
		t.Fatalf("valid field selector rejected: %v", err)
	}
}

func TestConfigNormalizeTerminalPreferences(t *testing.T) {
	cfg := Config{}.Normalize()
	if cfg.ExecShell != "sh" || cfg.LogTailLines != 100 || cfg.RefreshIntervalSeconds != 5 {
		t.Fatalf("default normalized config = %+v", cfg)
	}
	cfg = Config{ExecShell: "zsh", LogTailLines: 3, RefreshIntervalSeconds: 15}.Normalize()
	if cfg.ExecShell != "sh" || cfg.LogTailLines != 10 {
		t.Fatalf("invalid prefs normalized config = %+v", cfg)
	}
	cfg = Config{ExecShell: "BASH", LogTailLines: 5000, RefreshIntervalSeconds: 15}.Normalize()
	if cfg.ExecShell != "bash" || cfg.LogTailLines != 2000 {
		t.Fatalf("clamped prefs normalized config = %+v", cfg)
	}
}

func TestOverviewStatsAndAttention(t *testing.T) {
	running := corev1.ContainerStatus{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	waiting := corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
	objects := []runtime.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-2"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}}},
		podWithState("good", corev1.PodRunning, running),
		podWithState("crash", corev1.PodRunning, waiting),
		podWithState("pending", corev1.PodPending),
		podWithState("done", corev1.PodSucceeded, running),
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "warn", Namespace: "default"}, Type: "Warning", Reason: "BackOff", InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "crash"}},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "info", Namespace: "default"}, Type: "Normal", Reason: "Pulled", InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "good"}},
	}
	cluster := NewWithClient(fake.NewSimpleClientset(objects...), []string{"prod"}, "prod", nil)
	overview, err := cluster.Overview(context.Background(), "default")
	if err != nil {
		t.Fatal(err)
	}
	stats := overview.Stats
	if !stats.NamespacesKnown || stats.Namespaces != 1 || !stats.NodesKnown || stats.NodesReady != 1 || stats.NodesTotal != 2 ||
		!stats.PodsKnown || stats.PodsRunning != 1 || stats.PodsTotal != 4 || stats.PodsAbnormal != 2 ||
		!stats.WorkloadsKnown || stats.Workloads != 1 || !stats.EventsKnown || stats.WarningEvents != 1 {
		t.Fatalf("overview stats = %+v", stats)
	}
	attention := overview.Attention
	if len(attention) != 3 {
		t.Fatalf("attention = %+v", attention)
	}
	foundCrash, foundNode, foundPending := false, false, false
	for _, item := range attention {
		switch item.Name {
		case "crash":
			foundCrash = item.Tone == ToneDanger && item.Severity == 3
		case "node-2":
			foundNode = item.Tone == ToneDanger && item.Severity == 3
		case "pending":
			foundPending = item.Tone == ToneWarning && item.Severity == 2
		}
	}
	if !foundCrash || !foundNode || !foundPending {
		t.Fatalf("attention missing expected resources: %+v", attention)
	}
	if attention[0].Severity < attention[len(attention)-1].Severity {
		t.Fatalf("attention not sorted by severity: %+v", attention)
	}
	if len(overview.RecentEvents) != 2 {
		t.Fatalf("recent events = %+v", overview.RecentEvents)
	}
}

func TestPodLogsContainerSelectionLocalAndRemote(t *testing.T) {
	multi := podWithState("multi", corev1.PodRunning,
		corev1.ContainerStatus{Name: "web", Ready: true}, corev1.ContainerStatus{Name: "sidecar", Ready: true})
	cluster := NewWithClient(fake.NewSimpleClientset(multi), []string{"prod"}, "prod", nil)
	if _, err := cluster.PodLogs(context.Background(), "default", "multi", "missing"); err == nil {
		t.Fatal("missing container logs request succeeded")
	}
	if _, err := cluster.PodLogs(context.Background(), "default", "multi", "sidecar"); err != nil {
		t.Fatalf("selected container logs failed: %v", err)
	}
	if _, err := cluster.PodLogs(context.Background(), "default", "multi", ""); err != nil {
		t.Fatalf("default container logs failed: %v", err)
	}
	detail, err := cluster.Detail(context.Background(), KindPods, "default", "multi")
	if err != nil || len(detail.ContainerItems) != 2 || detail.ContainerItems[0].Name != "web" || detail.ContainerItems[1].Name != "sidecar" || detail.Status != "Running" {
		t.Fatalf("pod detail containers = %+v err=%v", detail.ContainerItems, err)
	}

	manager := &Manager{
		loader: func(context.Context, Config) (*Cluster, error) { return cluster, nil },
		cfg:    Config{KubeconfigPath: "/tmp/config", Context: "prod", Namespace: "default"},
	}
	if _, err := manager.PodLogs(context.Background(), "default", "multi", "sidecar"); err != nil {
		t.Fatalf("manager selected container logs failed: %v", err)
	}

	rawPod := mustRemoteJSON(t, multi)
	source := &fakeRemoteSource{getFn: func(context.Context, string, string, string, string) (json.RawMessage, error) {
		return rawPod, nil
	}}
	remote := NewRemoteManager(source)
	remote.contexts = []string{"prod"}
	remote.contextsLoaded = true
	remote.cfg.Context = "prod"
	if _, err := remote.PodLogs(context.Background(), "default", "multi", "missing"); err == nil {
		t.Fatal("remote missing container logs succeeded")
	}
	if len(source.logCalls) != 0 {
		t.Fatalf("remote invalid container reached kubectl logs: %+v", source.logCalls)
	}
	if _, err := remote.PodLogs(context.Background(), "default", "multi", "sidecar"); err != nil {
		t.Fatal(err)
	}
	if len(source.logCalls) != 1 || source.logCalls[0].container != "sidecar" {
		t.Fatalf("remote log container = %+v", source.logCalls)
	}
	remoteDetail, err := remote.Detail(context.Background(), KindPods, "default", "multi")
	if err != nil || len(remoteDetail.ContainerItems) != 2 || remoteDetail.ContainerItems[1].Name != "sidecar" {
		t.Fatalf("remote pod detail containers = %+v err=%v", remoteDetail.ContainerItems, err)
	}
}

func TestRemoteOverviewStatsAndAttention(t *testing.T) {
	running := corev1.ContainerStatus{Name: "app", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	waiting := corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
	good := podWithState("good", corev1.PodRunning, running)
	crash := podWithState("crash", corev1.PodRunning, waiting)
	nodes := []corev1.Node{
		{ObjectMeta: metav1.ObjectMeta{Name: "node-1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "node-2"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}}},
	}
	events := []corev1.Event{{ObjectMeta: metav1.ObjectMeta{Name: "warn", Namespace: "default"}, Type: "Warning", Reason: "BackOff"}}
	source := &fakeRemoteSource{}
	source.listFn = func(_ context.Context, _, _, kind string) (json.RawMessage, error) {
		switch kind {
		case KindNodes:
			return mustRemoteJSON(t, corev1.NodeList{Items: nodes}), nil
		case KindPods:
			return mustRemoteJSON(t, corev1.PodList{Items: []corev1.Pod{*good, *crash}}), nil
		case KindDeployments:
			return mustRemoteJSON(t, appsv1.DeploymentList{Items: []appsv1.Deployment{{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}}}}), nil
		case KindEvents:
			return mustRemoteJSON(t, corev1.EventList{Items: events}), nil
		default:
			return json.RawMessage(`{"items":[]}`), nil
		}
	}
	manager := NewRemoteManager(source)
	manager.contexts = []string{"prod"}
	manager.contextsLoaded = true
	manager.cfg.Context = "prod"
	manager.cfg.Namespace = "default"
	overview := manager.overview(context.Background(), "prod", "default", []string{"default"}, nil)
	stats := overview.Stats
	if !stats.NodesKnown || stats.NodesReady != 1 || stats.NodesTotal != 2 ||
		!stats.PodsKnown || stats.PodsRunning != 1 || stats.PodsTotal != 2 || stats.PodsAbnormal != 1 ||
		!stats.WorkloadsKnown || stats.Workloads != 1 || !stats.EventsKnown || stats.WarningEvents != 1 {
		t.Fatalf("remote overview stats = %+v", stats)
	}
	if len(overview.Attention) != 2 || len(overview.RecentEvents) != 1 {
		t.Fatalf("remote overview attention/events = %+v / %+v", overview.Attention, overview.RecentEvents)
	}
	for _, item := range overview.Attention {
		if item.Name != "node-2" && item.Name != "crash" {
			t.Fatalf("unexpected remote attention item: %+v", item)
		}
	}
}

func TestLoadRelatedPodsLocalAndRemote(t *testing.T) {
	pods := []runtime.Object{
		podWithState("web-a", corev1.PodRunning),
		podWithState("web-b", corev1.PodRunning),
		podWithState("db-a", corev1.PodRunning),
	}
	pods[0].(*corev1.Pod).Labels = map[string]string{"app": "web"}
	pods[1].(*corev1.Pod).Labels = map[string]string{"app": "web"}
	pods[2].(*corev1.Pod).Labels = map[string]string{"app": "db"}
	cluster := NewWithClient(fake.NewSimpleClientset(pods...), []string{"prod"}, "prod", nil)
	items, truncated, err := cluster.LoadPodsWithSelectors(context.Background(), "default", "app=web", "")
	if err != nil || truncated || len(items) != 2 {
		t.Fatalf("local label relation = %d %v %v", len(items), truncated, err)
	}
	for _, item := range items {
		if item.Name == "db-a" {
			t.Fatal("label selector returned unrelated pod")
		}
	}
	items, _, err = cluster.LoadPodsWithSelectors(context.Background(), NamespaceAll, "", "spec.nodeName=node-1")
	if err != nil || len(items) != 3 {
		t.Fatalf("local field relation = %d %v", len(items), err)
	}
	if _, _, err := cluster.LoadPodsWithSelectors(context.Background(), "default", "app=web;rm", ""); err == nil {
		t.Fatal("unsafe local selector accepted")
	}

	source := &fakeRemoteSource{}
	manager := NewRemoteManager(source)
	manager.contexts = []string{"prod"}
	manager.contextsLoaded = true
	manager.cfg.Context = "prod"
	manager.cfg.Namespace = "default"
	if _, _, err := manager.LoadRelatedPods(context.Background(), "default", "app=web", ""); err != nil {
		t.Fatal(err)
	}
	if len(source.listPodCalls) != 1 || source.listPodCalls[0].namespace != "default" || source.listPodCalls[0].labelSelector != "app=web" {
		t.Fatalf("remote label relation calls = %+v", source.listPodCalls)
	}
	if _, _, err := manager.LoadRelatedPods(context.Background(), NamespaceAll, "", "spec.nodeName=node-1"); err != nil {
		t.Fatal(err)
	}
	if len(source.listPodCalls) != 2 || source.listPodCalls[1].namespace != "" || source.listPodCalls[1].fieldSelector != "spec.nodeName=node-1" {
		t.Fatalf("remote node relation calls = %+v", source.listPodCalls)
	}
	manager.cfg.ShowAllNamespaces = true
	manager.cfg.Namespace = ""
	if _, _, err := manager.LoadRelatedPods(context.Background(), NamespaceAll, "app=web", ""); err == nil {
		t.Fatal("all-namespace label relation without namespace accepted")
	}
}
