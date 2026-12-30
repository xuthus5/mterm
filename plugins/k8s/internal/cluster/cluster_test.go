package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	k8stesting "k8s.io/client-go/testing"
)

const (
	sentinelKubeToken  = "SENTINEL_KUBECONFIG_TOKEN_123"
	sentinelSecretData = "SENTINEL_K8S_SECRET_CONTENT"
)

func writeKubeconfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	content := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: prod
clusters:
- name: prod-cluster
  cluster:
    server: https://prod.example.invalid
- name: staging-cluster
  cluster:
    server: https://staging.example.invalid
users:
- name: prod-user
  user:
    token: %s
- name: staging-user
  user:
    token: %s
contexts:
- name: prod
  context:
    cluster: prod-cluster
    user: prod-user
    namespace: default
- name: staging
  context:
    cluster: staging-cluster
    user: staging-user
    namespace: default
`, sentinelKubeToken, "SENTINEL_STAGING_TOKEN_456")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func testObjects() []runtime.Object {
	replicas := int32(2)
	className := "nginx"
	return []runtime.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}},
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: "node-1", CreationTimestamp: metav1.NewTime(time.Now().Add(-72 * time.Hour)),
				Labels:      map[string]string{"node-role.kubernetes.io/control-plane": ""},
				Annotations: map[string]string{"kubernetes.io/service-account-token": "SENTINEL_ANNOTATION_SECRET", "note": "token=sentinel-annotation-token"},
			},
			Status: corev1.NodeStatus{
				Capacity:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("8Gi")},
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue, Reason: "KubeletReady", LastTransitionTime: metav1.Now()}},
				NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.37.0", OperatingSystem: "linux", Architecture: "amd64", ContainerRuntimeVersion: "containerd://2.0", OSImage: "Test Linux"},
			},
		},
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", Labels: map[string]string{"app": "web"}, CreationTimestamp: metav1.Now()},
			Spec:       appsv1.DeploymentSpec{Replicas: &replicas, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.27"}}}}},
			Status:     appsv1.DeploymentStatus{ReadyReplicas: 2, AvailableReplicas: 2, Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue, Reason: "MinimumReplicasAvailable"}}},
		},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default"}, Spec: appsv1.StatefulSetSpec{Replicas: &replicas, ServiceName: "db", Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "db", Image: "postgres:17"}}}}}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 2}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default"}, Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agent", Image: "agent:1"}}}}}, Status: appsv1.DaemonSetStatus{NumberReady: 1, DesiredNumberScheduled: 1, NumberAvailable: 1}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "migrate", Namespace: "default"}, Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "migrate", Image: "migrate:1"}}}}}, Status: batchv1.JobStatus{Succeeded: 1}},
		&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "default"}, Spec: batchv1.CronJobSpec{Schedule: "0 * * * *", JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "backup", Image: "backup:1"}}}}}}}},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-1", Namespace: "default", CreationTimestamp: metav1.Now(),
				Labels:          map[string]string{"app": "web"},
				Annotations:     map[string]string{"client-key": "SENTINEL_POD_KEY", "description": "password=pod-annotation-secret"},
				OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "web-rs"}},
			},
			Spec: corev1.PodSpec{
				NodeName:   "node-1",
				Containers: []corev1.Container{{Name: "web", Image: "nginx:1.27", Env: []corev1.EnvVar{{Name: "SECRET_PASSWORD", Value: "SENTINEL_POD_ENV_SECRET"}}}},
				Volumes:    []corev1.Volume{{Name: "token", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "sentinel-secret-volume"}}}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning, PodIP: "10.1.2.3",
				Conditions:        []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
				ContainerStatuses: []corev1.ContainerStatus{{Name: "web", Ready: true, RestartCount: 2}},
			},
		},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "team-pod", Namespace: "team-a"}, Status: corev1.PodStatus{Phase: corev1.PodPending}},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
			Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.96.0.10", Ports: []corev1.ServicePort{{Name: "http", Protocol: corev1.ProtocolTCP, Port: 80}}, Selector: map[string]string{"app": "web"}},
		},
		&networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
			Spec:       networkingv1.IngressSpec{IngressClassName: &className, Rules: []networkingv1.IngressRule{{Host: "example.com"}}},
		},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "event-a", Namespace: "default"}, Type: "Normal", Reason: "Scheduled", Message: "pod scheduled", InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-1"}, LastTimestamp: metav1.Now()},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "event-b", Namespace: "default"}, Type: "Warning", Reason: "BackOff", Message: "password=sentinel-event-password token=sentinel-event-token", InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-1"}, LastTimestamp: metav1.Now()},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "secret-a", Namespace: "default"}, Data: map[string][]byte{"password": []byte(sentinelSecretData)}},
	}
}

func newTestManager(t *testing.T, clients map[string]kubernetes.Interface) (*Manager, string) {
	t.Helper()
	path := writeKubeconfig(t)
	var closed atomic.Int64
	manager := NewManager(func(ctx context.Context, cfg Config) (*Cluster, error) {
		client := clients[cfg.Context]
		if client == nil {
			return nil, &Error{Kind: ErrUnreachable, Op: "load cluster", Message: "cluster unavailable"}
		}
		return NewWithClient(client, []string{"prod", "staging"}, cfg.Context, func() { closed.Add(1) }), nil
	})
	return manager, path
}

func TestK8sReadOnlyResourceViews(t *testing.T) {
	client := fake.NewSimpleClientset(testObjects()...)
	cluster := NewWithClient(client, []string{"prod"}, "prod", nil)
	ctx := context.Background()
	for kind, want := range map[string]string{
		KindNodes: "node-1", KindDeployments: "web", KindStatefulSets: "db", KindDaemonSets: "agent",
		KindJobs: "migrate", KindCronJobs: "backup", KindPods: "web-1", KindServices: "web",
		KindIngresses: "web", KindEvents: "event-a",
	} {
		items, _, err := cluster.LoadKind(ctx, kind, "default")
		if err != nil {
			t.Fatalf("load %s: %v", kind, err)
		}
		found := false
		for _, item := range items {
			if item.Name == want {
				found = true
			}
			if kind == KindPods && item.Namespace != "default" {
				t.Fatalf("default namespace list leaked pod %s from %s", item.Name, item.Namespace)
			}
		}
		if !found {
			t.Fatalf("kind %s missing expected object %q: %+v", kind, want, items)
		}
	}
	overview, err := cluster.Overview(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]string{}
	for _, count := range overview.Counts {
		counts[count.Label] = count.Value
	}
	if counts["Nodes"] != "1 ready / 1" || counts["Namespaces"] != "2" || !strings.HasPrefix(counts["Pods"], "1 running / 1") || counts["Workloads"] != "5" {
		t.Fatalf("overview counts = %+v", counts)
	}
	if len(overview.RecentEvents) != 2 || len(overview.Warnings) != 0 {
		t.Fatalf("overview events/warnings = %+v / %+v", overview.RecentEvents, overview.Warnings)
	}
	for _, detailCase := range []struct{ kind, ns, name string }{
		{KindNodes, "", "node-1"}, {KindDeployments, "default", "web"}, {KindStatefulSets, "default", "db"},
		{KindDaemonSets, "default", "agent"}, {KindJobs, "default", "migrate"}, {KindCronJobs, "default", "backup"},
		{KindPods, "default", "web-1"}, {KindServices, "default", "web"}, {KindIngresses, "default", "web"}, {KindEvents, "default", "event-a"},
	} {
		detail, err := cluster.Detail(ctx, detailCase.kind, detailCase.ns, detailCase.name)
		if err != nil {
			t.Fatalf("detail %s/%s: %v", detailCase.kind, detailCase.name, err)
		}
		if detail.Name != detailCase.name || len(detail.Fields) == 0 {
			t.Fatalf("detail %s = %+v", detailCase.kind, detail)
		}
	}
	// Secret resources are never requested, even though a Secret exists in the
	// fake cluster.
	for _, action := range client.Actions() {
		if action.GetResource().Resource == "secrets" {
			t.Fatalf("plugin requested Kubernetes Secrets: %+v", action)
		}
	}
}

func TestK8sNoSecretsOrCredentialLeakage(t *testing.T) {
	client := fake.NewSimpleClientset(testObjects()...)
	cluster := NewWithClient(client, []string{"prod"}, "prod", nil)
	ctx := context.Background()
	payloads := []any{}
	for kind := range map[string]bool{KindNodes: true, KindDeployments: true, KindPods: true, KindEvents: true, KindServices: true, KindIngresses: true} {
		items, _, err := cluster.LoadKind(ctx, kind, "default")
		if err != nil {
			t.Fatal(err)
		}
		payloads = append(payloads, items)
	}
	for _, dc := range []struct{ kind, ns, name string }{{KindPods, "default", "web-1"}, {KindNodes, "", "node-1"}, {KindDeployments, "default", "web"}} {
		detail, err := cluster.Detail(ctx, dc.kind, dc.ns, dc.name)
		if err != nil {
			t.Fatal(err)
		}
		payloads = append(payloads, detail)
	}
	raw, _ := json.Marshal(payloads)
	text := string(raw)
	for _, secret := range []string{sentinelSecretData, "SENTINEL_ANNOTATION_SECRET", "sentinel-annotation-token", "sentinel-event-password", "sentinel-event-token", "SENTINEL_POD_ENV_SECRET", "SENTINEL_POD_KEY", "pod-annotation-secret", "sentinel-secret-volume", "SECRET_PASSWORD"} {
		if strings.Contains(text, secret) {
			t.Fatalf("Kubernetes view/detail leaked %q: %s", secret, text)
		}
	}
}

func TestK8sResourceDetailLayoutAndLimits(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "big", Namespace: "default"}}
	for i := 0; i < 40; i++ {
		if pod.Labels == nil {
			pod.Labels = map[string]string{}
			pod.Annotations = map[string]string{}
		}
		pod.Labels[fmt.Sprintf("label-%02d", i)] = strings.Repeat("L", 300)
		pod.Annotations[fmt.Sprintf("annotation-%02d", i)] = strings.Repeat("A", 500)
	}
	for i := 0; i < 20; i++ {
		pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{Type: corev1.PodConditionType(fmt.Sprintf("Condition%d", i)), Status: corev1.ConditionTrue})
	}
	for i := 0; i < 40; i++ {
		name := fmt.Sprintf("container-%02d", i)
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: name, Image: "registry.example/" + strings.Repeat("i", 300)})
		pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, corev1.ContainerStatus{Name: name, RestartCount: 1})
	}
	for i := 0; i < 60; i++ {
		pod.OwnerReferences = append(pod.OwnerReferences, metav1.OwnerReference{Kind: "Controller", Name: fmt.Sprintf("owner-%02d", i)})
	}
	objects := []runtime.Object{pod}
	for i := 0; i < 60; i++ {
		objects = append(objects, &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("event-%02d", i), Namespace: "default"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "big"}, Message: strings.Repeat("M", 500)})
	}
	client := fake.NewSimpleClientset(objects...)
	cluster := NewWithClient(client, []string{"prod"}, "prod", nil)
	detail, err := cluster.Detail(context.Background(), KindPods, "default", "big")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Labels) > MaxDetailLabels || len(detail.Annotations) > MaxDetailLabels || len(detail.Conditions) > MaxDetailConditions || len(detail.Containers) > MaxDetailContainers || len(detail.Events) > MaxDetailEvents {
		t.Fatalf("detail exceeded bounds: labels=%d annotations=%d conditions=%d containers=%d events=%d", len(detail.Labels), len(detail.Annotations), len(detail.Conditions), len(detail.Containers), len(detail.Events))
	}
	if !detail.Truncated {
		t.Fatal("oversized detail did not set Truncated")
	}
	raw, _ := json.Marshal(detail)
	if len(raw) > 128<<10 {
		t.Fatalf("detail payload unbounded: %d bytes", len(raw))
	}
}

func TestK8sPodLogExplicitBoundsAndRedaction(t *testing.T) {
	objects := testObjects()
	client := fake.NewSimpleClientset(objects...)
	var gotOptions *corev1.PodLogOptions
	var calls atomic.Int32
	client.PrependReactor("get", "pods/log", func(action k8stesting.Action) (bool, runtime.Object, error) {
		calls.Add(1)
		generic, ok := action.(k8stesting.GenericAction)
		if !ok {
			t.Fatalf("log action type = %T", action)
		}
		gotOptions, _ = generic.GetValue().(*corev1.PodLogOptions)
		lines := make([]string, 0, 160)
		for i := 0; i < 160; i++ {
			lines = append(lines, fmt.Sprintf("2026-01-01T00:00:%02dZ line %d password=super-secret token=abc access_token=access-secret Authorization: Basic YWxpY2U6c2VjcmV0 Authorization: Bearer log-secret %s", i%60, i, strings.Repeat("x", 300)))
		}
		return true, &runtime.Unknown{Raw: []byte(strings.Join(lines, "\n"))}, nil
	})
	cluster := NewWithClient(client, []string{"prod"}, "prod", nil)
	logs, err := cluster.PodLogs(context.Background(), "default", "web-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || gotOptions == nil || gotOptions.Container != "web" || gotOptions.TailLines == nil || *gotOptions.TailLines != MaxLogLines || gotOptions.LimitBytes == nil || *gotOptions.LimitBytes != MaxLogBytes {
		t.Fatalf("log request options = %+v calls=%d", gotOptions, calls.Load())
	}
	if len(logs) > MaxLogBytes {
		t.Fatalf("bounded logs = %d bytes, max %d", len(logs), MaxLogBytes)
	}
	if strings.Count(logs, "\n")+1 > MaxLogLines {
		t.Fatalf("bounded log lines = %d", strings.Count(logs, "\n")+1)
	}
	for _, secret := range []string{"super-secret", "token=abc", "access-secret", "YWxpY2U6c2VjcmV0", "log-secret", "Bearer log-secret"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("bounded logs leaked %q", secret)
		}
	}
	if !strings.Contains(logs, "[REDACTED]") {
		t.Fatalf("log output did not show redaction markers: %.200s", logs)
	}
}

func TestK8sNamespaceSelectionAndRBAC(t *testing.T) {
	client := fake.NewSimpleClientset(testObjects()...)
	manager, path := newTestManager(t, map[string]kubernetes.Interface{"prod": client})
	ctx := context.Background()
	if err := manager.Configure(ctx, Config{KubeconfigPath: path, Context: "prod", Namespace: "team-a", RefreshIntervalSeconds: 15}); err != nil {
		t.Fatal(err)
	}
	data, err := manager.ViewData(ctx, KindPods)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Namespaces) != 2 || data.Namespace != "team-a" || len(data.Items) != 1 || data.Items[0].Name != "team-pod" {
		t.Fatalf("namespace-scoped view = %+v", data)
	}
	if err := manager.SelectNamespace("secret-ns"); err == nil {
		t.Fatal("unauthorized namespace selection accepted")
	} else if !errors.Is(err, ErrForbidden) {
		t.Fatalf("unauthorized namespace error = %v", err)
	}
	if err := manager.SelectNamespace(NamespaceAll); err != nil {
		t.Fatal(err)
	}
	data, err = manager.ViewData(ctx, KindPods)
	if err != nil {
		t.Fatal(err)
	}
	if data.Namespace != NamespaceAll || len(data.Items) != 2 {
		t.Fatalf("all-namespace view = %+v", data)
	}
	// When namespace listing is forbidden, no other namespace names are shown
	// and the configured namespace remains usable.
	client.PrependReactor("list", "namespaces", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, "", errors.New("denied"))
	})
	manager2, path2 := newTestManager(t, map[string]kubernetes.Interface{"prod": client})
	if err := manager2.Configure(ctx, Config{KubeconfigPath: path2, Context: "prod", Namespace: "team-a", RefreshIntervalSeconds: 15}); err != nil {
		t.Fatal(err)
	}
	data, err = manager2.ViewData(ctx, KindPods)
	if err != nil {
		t.Fatal(err)
	}
	if data.NamespaceError == nil || data.NamespaceError.Kind != "forbidden" || len(data.Namespaces) != 0 || data.Namespace != "team-a" {
		t.Fatalf("forbidden namespace list = %+v", data)
	}
	if err := manager2.SelectNamespace("other-ns"); err == nil {
		t.Fatal("namespace selection accepted while namespace list is unavailable")
	}
}

func TestK8sErrorAndRBACMatrix(t *testing.T) {
	ctx := context.Background()
	if _, _, err := LoadContexts(""); !errors.Is(err, ErrKubeconfig) {
		t.Fatalf("empty kubeconfig error = %v", err)
	}
	if _, _, err := LoadContexts(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, ErrKubeconfig) {
		t.Fatalf("missing kubeconfig error = %v", err)
	}
	path := writeKubeconfig(t)
	manager := NewManager(func(ctx context.Context, cfg Config) (*Cluster, error) { return nil, ErrUnreachable })
	if err := manager.Configure(ctx, Config{KubeconfigPath: path, Context: "missing", RefreshIntervalSeconds: 15}); !errors.Is(err, ErrContextNotFound) {
		t.Fatalf("missing context error = %v", err)
	}
	cases := []struct {
		name string
		verb string
		res  string
		err  error
		want error
	}{
		{"forbidden", "list", "pods", apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "web", errors.New("denied")), ErrForbidden},
		{"unauthorized", "list", "pods", apierrors.NewUnauthorized("expired"), ErrUnauthorized},
		{"rate-limited", "list", "pods", apierrors.NewTooManyRequests("slow", 1), ErrRateLimited},
		{"unsupported", "list", "ingresses", apierrors.NewNotFound(schema.GroupResource{Resource: "ingresses"}, "v1"), ErrUnsupported},
		{"unreachable", "list", "pods", errors.New("dial tcp token=sentinel-unreachable-secret"), ErrUnreachable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(testObjects()...)
			client.PrependReactor(tc.verb, tc.res, func(action k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, tc.err
			})
			cluster := NewWithClient(client, []string{"prod"}, "prod", nil)
			kind := KindPods
			if tc.res == "ingresses" {
				kind = KindIngresses
			}
			_, _, err := cluster.LoadKind(ctx, kind, "default")
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if strings.Contains(strings.ToLower(err.Error()), "sentinel") || strings.Contains(err.Error(), "token=") {
				t.Fatalf("error leaked raw sensitive detail: %v", err)
			}
		})
	}
	// Context deadline and expiration map to a recoverable timeout.
	client := fake.NewSimpleClientset(testObjects()...)
	cluster := NewWithClient(client, []string{"prod"}, "prod", nil)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := cluster.LoadKind(canceled, KindPods, "default"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled list error = %v", err)
	}
	// Overview keeps accessible resources when one resource kind is forbidden.
	client2 := fake.NewSimpleClientset(testObjects()...)
	client2.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("denied"))
	})
	cluster2 := NewWithClient(client2, []string{"prod"}, "prod", nil)
	overview, err := cluster2.Overview(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]string{}
	for _, count := range overview.Counts {
		counts[count.Label] = count.Value
	}
	if counts["Nodes"] != "1 ready / 1" || counts["Pods"] != "N/A" || len(overview.Warnings) == 0 {
		t.Fatalf("partial overview = %+v", overview)
	}
}

func TestK8sPaginationLimits(t *testing.T) {
	var limits []int64
	var continues []string
	page := 0
	items, truncated, err := listPages(context.Background(), func(ctx context.Context, opts metav1.ListOptions) ([]string, string, error) {
		limits = append(limits, opts.Limit)
		continues = append(continues, opts.Continue)
		page++
		if page <= maxPages+2 {
			return []string{fmt.Sprintf("item-%d", page)}, fmt.Sprintf("token-%d", page), nil
		}
		return nil, "", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != maxPages || !truncated || len(limits) != maxPages {
		t.Fatalf("pagination items=%d pages=%d truncated=%t limits=%v", len(items), len(limits), truncated, limits)
	}
	for i := range limits {
		if limits[i] != pageLimit {
			t.Fatalf("page %d limit = %d", i, limits[i])
		}
		if i > 0 && continues[i] != fmt.Sprintf("token-%d", i) {
			t.Fatalf("page %d continue = %q", i, continues[i])
		}
	}
	// Cancellation stops pagination immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]string, string, error) {
		t.Fatal("fetch ran after cancellation")
		return nil, "", nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled pagination error = %v", err)
	}
}

func TestK8sContextSwitchCancellation(t *testing.T) {
	path := writeKubeconfig(t)
	prodStarted := make(chan struct{})
	prodCanceled := make(chan struct{})
	prodClient := &blockingClusterClient{
		Interface: fake.NewSimpleClientset(testObjects()...), started: prodStarted, canceled: prodCanceled,
	}
	stagingClient := fake.NewSimpleClientset(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "staging-pod", Namespace: "default"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}})
	manager := NewManager(func(ctx context.Context, cfg Config) (*Cluster, error) {
		if cfg.Context == "staging" {
			return NewWithClient(stagingClient, []string{"prod", "staging"}, "staging", nil), nil
		}
		return NewWithClient(prodClient, []string{"prod", "staging"}, "prod", nil), nil
	})
	if err := manager.Configure(context.Background(), Config{KubeconfigPath: path, Context: "prod", Namespace: "default", RefreshIntervalSeconds: 15}); err != nil {
		t.Fatal(err)
	}
	oldResult := make(chan error, 1)
	go func() {
		_, err := manager.ViewData(context.Background(), KindPods)
		oldResult <- err
	}()
	select {
	case <-prodStarted:
	case <-time.After(time.Second):
		t.Fatal("prod request did not start")
	}
	if err := manager.SwitchContext(context.Background(), "staging"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-oldResult:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("old context result error = %v, want canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old context request was not canceled")
	}
	data, err := manager.ViewData(context.Background(), KindPods)
	if err != nil {
		t.Fatal(err)
	}
	if data.Context != "staging" || len(data.Items) != 1 || data.Items[0].Name != "staging-pod" {
		t.Fatalf("new context view = %+v", data)
	}
}

func TestK8sRequestCancelHandleRetainedAcrossGenerations(t *testing.T) {
	path := writeKubeconfig(t)
	started := make(chan struct{}, 4)
	manager := NewManager(func(ctx context.Context, cfg Config) (*Cluster, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err := manager.Configure(context.Background(), Config{KubeconfigPath: path, Context: "prod", Namespace: "default", RefreshIntervalSeconds: 15}); err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() {
		_, err := manager.ViewData(context.Background(), KindPods)
		first <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first request did not start")
	}
	second := make(chan error, 1)
	go func() {
		_, err := manager.ViewData(context.Background(), KindPods)
		second <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("second request did not start")
	}
	select {
	case err := <-first:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first request error = %v, want canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("first request was not canceled by the newer request")
	}
	// The first request must not clear the second request's cancel handle.
	manager.Close()
	select {
	case err := <-second:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("second request error = %v, want canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not cancel the active request after an older request finished")
	}
}

func TestK8sRelatedEventsFieldSelectorAndOrdering(t *testing.T) {
	now := time.Now()
	objects := []runtime.Object{
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default"}},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "evt-old", Namespace: "default"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-1"}, LastTimestamp: metav1.NewTime(now.Add(-2 * time.Hour))},
		&corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "evt-new", Namespace: "default"}, InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-1"}, LastTimestamp: metav1.NewTime(now.Add(-time.Minute))},
	}
	for i := 0; i < 60; i++ {
		objects = append(objects, &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("other-%02d", i), Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: fmt.Sprintf("other-pod-%02d", i)},
			LastTimestamp:  metav1.NewTime(now.Add(-time.Duration(i+3) * time.Minute)),
		})
	}
	client := fake.NewSimpleClientset(objects...)
	var selector string
	client.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if listAction, ok := action.(k8stesting.ListAction); ok {
			selector = listAction.GetListRestrictions().Fields.String()
		}
		return false, nil, nil
	})
	cluster := NewWithClient(client, []string{"prod"}, "prod", nil)
	detail, err := cluster.Detail(context.Background(), KindPods, "default", "web-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(selector, "involvedObject.name=web-1") || !strings.Contains(selector, "involvedObject.kind=Pod") {
		t.Fatalf("related event field selector = %q", selector)
	}
	if len(detail.Events) != 2 || detail.Events[0].Name != "evt-new" || detail.Events[1].Name != "evt-old" {
		t.Fatalf("related events = %+v", detail.Events)
	}
	items, _, err := cluster.LoadKind(context.Background(), KindEvents, "default")
	if err != nil {
		t.Fatal(err)
	}
	order := map[string]int{}
	for i, item := range items {
		order[item.Name] = i
	}
	if order["evt-new"] >= order["evt-old"] {
		t.Fatalf("event list not sorted newest first: new=%d old=%d", order["evt-new"], order["evt-old"])
	}
}

type blockingClusterClient struct {
	kubernetes.Interface
	started  chan struct{}
	canceled chan struct{}
}

func (b *blockingClusterClient) CoreV1() corev1client.CoreV1Interface {
	return &blockingCoreV1{CoreV1Interface: b.Interface.CoreV1(), client: b}
}

type blockingCoreV1 struct {
	corev1client.CoreV1Interface
	client *blockingClusterClient
}

func (b *blockingCoreV1) Pods(namespace string) corev1client.PodInterface {
	return &blockingPods{PodInterface: b.CoreV1Interface.Pods(namespace), client: b.client}
}

type blockingPods struct {
	corev1client.PodInterface
	client *blockingClusterClient
}

func (b *blockingPods) List(ctx context.Context, opts metav1.ListOptions) (*corev1.PodList, error) {
	select {
	case <-b.client.started:
	default:
		close(b.client.started)
	}
	<-ctx.Done()
	close(b.client.canceled)
	return nil, ctx.Err()
}

func TestK8sKubeconfigSelectionAndSecretProtection(t *testing.T) {
	home := t.TempDir()
	homeConfig := filepath.Join(home, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(homeConfig), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(homeConfig, []byte("home-secret-context"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	if _, _, err := LoadContexts(""); !errors.Is(err, ErrKubeconfig) {
		t.Fatalf("empty path read default kubeconfig: %v", err)
	}
	path := writeKubeconfig(t)
	contexts, current, err := LoadContexts(path)
	if err != nil || current != "prod" || len(contexts) != 2 || contexts[0] != "prod" || contexts[1] != "staging" {
		t.Fatalf("contexts = %v current=%q err=%v", contexts, current, err)
	}
	raw, _ := json.Marshal(contexts)
	if strings.Contains(string(raw), sentinelKubeToken) || strings.Contains(string(raw), "home-secret-context") {
		t.Fatalf("context list leaked credential content: %s", raw)
	}
}
