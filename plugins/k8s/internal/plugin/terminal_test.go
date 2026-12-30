package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
)

type fakeTerminalInserter struct {
	mu    sync.Mutex
	calls []struct {
		sessionKey string
		text       string
	}
	err error
}

func (f *fakeTerminalInserter) Insert(_ context.Context, sessionKey, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, struct {
		sessionKey string
		text       string
	}{sessionKey: sessionKey, text: text})
	return f.err
}

func (f *fakeTerminalInserter) Calls() []struct {
	sessionKey string
	text       string
} {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]struct {
		sessionKey string
		text       string
	}(nil), f.calls...)
}

func localSessionInfo() *pluginapi.SessionInfo {
	return &pluginapi.SessionInfo{Key: "local-1", PaneKey: "local-1", TabKey: "local-1", Connected: true}
}

func openLocalPodsWithInserter(t *testing.T, f *pluginFixture, inserter TerminalInserter, session *pluginapi.SessionInfo) pluginapi.UIResponse {
	t.Helper()
	f.configure(t, "prod", "default")
	f.service.SetTerminalInserter(inserter)
	response := sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindPods, nil)
	return response
}

func findListItemByTitle(view pluginapi.View, title string) (pluginapi.Item, bool) {
	var lists []pluginapi.View
	findLists(view, &lists)
	for _, list := range lists {
		for _, item := range list.Items {
			if item.Title == title {
				return item, true
			}
		}
	}
	return pluginapi.Item{}, false
}

func TestK8sTerminalInsertSingleContainerAndDetailActions(t *testing.T) {
	f := newPluginFixture(t)
	session := localSessionInfo()
	inserter := &fakeTerminalInserter{}
	response := openLocalPodsWithInserter(t, f, inserter, session)
	if !itemHasActionForTest(response.View, "web-1", "pod-enter") {
		t.Fatalf("pod row missing enter action: %s", viewText(response.View))
	}
	pod, ok := findListItemByTitle(response.View, "web-1")
	if !ok {
		t.Fatal("web-1 row missing")
	}
	for _, action := range pod.Actions {
		if (action.ActionID == "pod-enter" || action.ActionID == "pod-logs-terminal") && action.Disabled {
			t.Fatalf("row terminal action disabled with active terminal: %+v", action)
		}
	}

	response = sendRemoteUIAction(t, f.service, session, "pod-enter", map[string]any{"itemId": pod.ID})
	calls := inserter.Calls()
	if len(calls) != 1 || calls[0].sessionKey != "local-1" {
		t.Fatalf("terminal insert calls = %+v", calls)
	}
	want := fmt.Sprintf("kubectl --kubeconfig %s --context prod -n default exec -it web-1 -c web -- sh", f.path)
	if calls[0].text != want {
		t.Fatalf("inserted exec command = %q, want %q", calls[0].text, want)
	}
	if !strings.Contains(viewText(response.View), "Command inserted into the terminal — review and press Enter to run.") {
		t.Fatalf("success notice missing: %s", viewText(response.View))
	}

	response = sendRemoteUIAction(t, f.service, session, "pod-logs-terminal", map[string]any{"itemId": pod.ID})
	calls = inserter.Calls()
	if len(calls) != 2 || calls[1].text != fmt.Sprintf("kubectl --kubeconfig %s --context prod -n default logs -f web-1 -c web --tail=100", f.path) {
		t.Fatalf("inserted logs command = %+v", calls)
	}

	response = sendRemoteUIAction(t, f.service, session, "detail", map[string]any{"itemId": pod.ID})
	response = sendRemoteUIAction(t, f.service, session, "pod-logs:web", nil)
	text := viewText(response.View)
	if !strings.Contains(text, "Container: web") || !strings.Contains(text, "Pod logs") {
		t.Fatalf("pod log preview did not select container: %s", text)
	}
	f.service.mu.Lock()
	podContainer := f.service.states["local"].podContainer
	f.service.mu.Unlock()
	if podContainer != "web" {
		t.Fatalf("pod log container = %q", podContainer)
	}

	response = sendRemoteUIAction(t, f.service, session, "describe-terminal", nil)
	calls = inserter.Calls()
	if len(calls) != 3 || calls[2].text != fmt.Sprintf("kubectl --kubeconfig %s --context prod -n default describe pod web-1", f.path) {
		t.Fatalf("inserted describe command = %+v", calls)
	}
}

func TestK8sTerminalInsertMultiContainerOpensChooser(t *testing.T) {
	f := newPluginFixture(t)
	multi := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "multi-pod", Namespace: "default"},
		Spec: corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{
			{Name: "web", Image: "nginx:1.27"}, {Name: "sidecar", Image: "busybox:1.36"},
		}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "web", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				{Name: "sidecar", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			},
		},
	}
	objects := append([]runtime.Object{}, pluginObjects()...)
	objects = append(objects, multi)
	f.prod = fake.NewSimpleClientset(objects...)
	session := localSessionInfo()
	inserter := &fakeTerminalInserter{}
	response := openLocalPodsWithInserter(t, f, inserter, session)
	pod, ok := findListItemByTitle(response.View, "multi-pod")
	if !ok {
		t.Fatalf("multi-pod row missing: %s", viewText(response.View))
	}
	response = sendRemoteUIAction(t, f.service, session, "pod-enter", map[string]any{"itemId": pod.ID})
	if len(inserter.Calls()) != 0 {
		t.Fatal("multi-container pod inserted a command instead of opening the container chooser")
	}
	text := viewText(response.View)
	if !strings.Contains(text, "Select a container below") || !strings.Contains(text, "pod-enter:sidecar") || !strings.Contains(text, "pod-logs-terminal:web") {
		t.Fatalf("multi-container chooser missing: %s", text)
	}
	response = sendRemoteUIAction(t, f.service, session, "pod-enter:sidecar", nil)
	calls := inserter.Calls()
	if len(calls) != 1 || !strings.Contains(calls[0].text, "exec -it multi-pod -c sidecar -- sh") {
		t.Fatalf("sidecar exec command = %+v", calls)
	}
	response = sendRemoteUIAction(t, f.service, session, "pod-logs:sidecar", nil)
	f.service.mu.Lock()
	container := f.service.states["local"].podContainer
	f.service.mu.Unlock()
	if container != "sidecar" || !strings.Contains(viewText(response.View), "Container: sidecar") {
		t.Fatalf("selected container logs = %q view=%s", container, viewText(response.View))
	}
}

func TestK8sTerminalInsertFailureAndMissingSession(t *testing.T) {
	f := newPluginFixture(t)
	session := localSessionInfo()
	inserter := &fakeTerminalInserter{err: errors.New("the terminal is running a full-screen program")}
	response := openLocalPodsWithInserter(t, f, inserter, session)
	pod, _ := findListItemByTitle(response.View, "web-1")
	response = sendRemoteUIAction(t, f.service, session, "pod-enter", map[string]any{"itemId": pod.ID})
	text := viewText(response.View)
	if !strings.Contains(text, "Unable to insert command") || !strings.Contains(text, "full-screen") {
		t.Fatalf("terminal failure notice missing: %s", text)
	}

	f.service.SetTerminalInserter(nil)
	sendRemoteUIAction(t, f.service, session, "back", nil)
	response = sendRemoteUIAction(t, f.service, session, "refresh", nil)
	pod, _ = findListItemByTitle(response.View, "web-1")
	for _, action := range pod.Actions {
		if action.ActionID == "pod-enter" && !action.Disabled {
			t.Fatalf("enter action enabled without terminal inserter: %+v", action)
		}
	}
	response = sendRemoteUIAction(t, f.service, session, "pod-enter", map[string]any{"itemId": pod.ID})
	if !strings.Contains(viewText(response.View), "Terminal actions are unavailable") {
		t.Fatalf("missing inserter notice = %s", viewText(response.View))
	}
}

func TestK8sTerminalConfigurationChangesCommand(t *testing.T) {
	f := newPluginFixture(t)
	session := localSessionInfo()
	inserter := &fakeTerminalInserter{}
	f.service.SetTerminalInserter(inserter)
	raw, _ := json.Marshal(cluster.Config{
		KubeconfigPath: f.path, Context: "prod", Namespace: "default",
		RefreshIntervalSeconds: 15, ExecShell: "bash", LogTailLines: 250,
	})
	if _, err := f.service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "config", Value: raw}); err != nil {
		t.Fatal(err)
	}
	response := sendRemoteUIAction(t, f.service, session, "view:"+cluster.KindPods, nil)
	pod, _ := findListItemByTitle(response.View, "web-1")
	sendRemoteUIAction(t, f.service, session, "pod-enter", map[string]any{"itemId": pod.ID})
	sendRemoteUIAction(t, f.service, session, "pod-logs-terminal", map[string]any{"itemId": pod.ID})
	calls := inserter.Calls()
	if len(calls) != 2 || !strings.HasSuffix(calls[0].text, "-- bash") || !strings.HasSuffix(calls[1].text, "--tail=250") {
		t.Fatalf("configured terminal commands = %+v", calls)
	}
}

func itemHasActionForTest(view pluginapi.View, title, actionID string) bool {
	item, ok := findListItemByTitle(view, title)
	return ok && itemHasAction(item, actionID)
}
