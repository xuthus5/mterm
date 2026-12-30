package application

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/domain/model"
)

type sessionReadTransport struct{}

func (*sessionReadTransport) Close() error { return nil }

type sessionReadExec struct {
	mu    sync.Mutex
	calls []RemoteExecRequest
	fn    func(context.Context, RemoteExecRequest) (RemoteExecOutput, error)
}

func (e *sessionReadExec) Exec(ctx context.Context, _ SSHTransport, req RemoteExecRequest) (RemoteExecOutput, error) {
	e.mu.Lock()
	e.calls = append(e.calls, req)
	fn := e.fn
	e.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return RemoteExecOutput{Stdout: []byte("ok")}, nil
}

func (e *sessionReadExec) Calls() []RemoteExecRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]RemoteExecRequest(nil), e.calls...)
}

func sessionReadConnection(hostID, paneKey string, transport SSHTransport) (*ConnectionManager, *sessionReadTransport) {
	cm := &ConnectionManager{
		conns: map[string]SSHConn{}, transports: map[string]SSHTransport{}, hostsByKey: map[string]model.Host{},
	}
	if hostID != "" {
		cm.hostsByKey[paneKey] = model.Host{ID: hostID, Name: "web-1"}
	} else {
		cm.hostsByKey[paneKey] = model.Host{}
	}
	var marker *sessionReadTransport
	if transport != nil {
		marker = transport.(*sessionReadTransport)
		cm.transports[paneKey] = transport
	}
	return cm, marker
}

func requireSessionReadReason(t *testing.T, err error, want string) {
	t.Helper()
	var readErr *SessionReadError
	if !errors.As(err, &readErr) {
		t.Fatalf("error = %v, want *SessionReadError", err)
	}
	if readErr.Reason != want {
		t.Fatalf("session read reason = %q, want %q (message %q)", readErr.Reason, want, readErr.Message)
	}
}

const sessionProbeFixture = "meta\tprod-web\tLinux\tDebian 12\t90061\n" +
	"load\t0.50\t0.25\t0.10\n" +
	"cpu\t100\t0\t50\t850\t0\t0\t0\t0\n" +
	"core\t50\t0\t25\t425\t0\t0\t0\t0\n" +
	"core\t50\t0\t25\t425\t0\t0\t0\t0\n" +
	"mem\t8388608\t6291456\t1048576\t1048576\t524288\t2097152\n" +
	"disk\t/\t104857600\t52428800\t52428800\n" +
	"net\teth0\t1000\t0\t0\t500\t0\t0\n" +
	"proc\t2\tworker\tapp\tR\t25.0\t5.0\t2048\n" +
	"proc\t1\tinit\troot\tS\t5.0\t1.0\t1024\n" +
	"end\n"

func TestSessionReadSystemSnapshotUsesLiveTransport(t *testing.T) {
	transport := &sessionReadTransport{}
	connections, _ := sessionReadConnection("h1", "pane-1", transport)
	exec := &sessionReadExec{}
	exec.fn = func(_ context.Context, req RemoteExecRequest) (RemoteExecOutput, error) {
		if req.Command == "" || !strings.Contains(req.Command, "/proc/stat") || !strings.Contains(req.Command, "df -Pk") {
			t.Fatalf("remote probe command = %q", req.Command)
		}
		if req.MaxStdoutBytes != remoteSystemOutputLimit || req.MaxStderrBytes != remoteStderrLimit {
			t.Fatalf("remote probe limits = %d/%d", req.MaxStdoutBytes, req.MaxStderrBytes)
		}
		return RemoteExecOutput{Stdout: []byte(sessionProbeFixture)}, nil
	}
	service := NewSessionReadService(connections, exec)
	snapshot, err := service.SystemSnapshot(context.Background(), "h1", "pane-1")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Hostname != "prod-web" || snapshot.OS != "Linux" || snapshot.Platform != "Debian 12" || snapshot.UptimeSeconds != 90061 {
		t.Fatalf("remote identity = %+v", snapshot)
	}
	if snapshot.CPU.LogicalCores != 2 || len(snapshot.CPU.Cores) != 2 || snapshot.CPU.Total.User != 100 {
		t.Fatalf("remote CPU = %+v", snapshot.CPU)
	}
	if snapshot.Memory.TotalBytes != 8<<30 || snapshot.Memory.AvailableBytes != 6<<30 || snapshot.Memory.SwapTotalBytes != 1<<30 {
		t.Fatalf("remote memory = %+v", snapshot.Memory)
	}
	if len(snapshot.Disks) != 1 || snapshot.Disks[0].Mountpoint != "/" || snapshot.Disks[0].TotalBytes != 104857600 {
		t.Fatalf("remote disks = %+v", snapshot.Disks)
	}
	if len(snapshot.Networks) != 1 || snapshot.Networks[0].Name != "eth0" || snapshot.Networks[0].BytesRecv != 1000 {
		t.Fatalf("remote networks = %+v", snapshot.Networks)
	}
	if len(snapshot.Processes) != 2 || snapshot.Processes[0].Name != "worker" || snapshot.Processes[0].ResidentBytes != 2<<20 {
		t.Fatalf("remote processes = %+v", snapshot.Processes)
	}
	calls := exec.Calls()
	if len(calls) != 1 || calls[0].Timeout != remoteSystemProbeTimeout {
		t.Fatalf("exec calls = %+v", calls)
	}
}

func TestSessionReadRejectsWrongOrDisconnectedTargets(t *testing.T) {
	transport := &sessionReadTransport{}
	cases := []struct {
		name     string
		hostID   string
		key      string
		connHost string
		connKey  string
		want     string
	}{
		{name: "empty", hostID: "", key: "", connHost: "h1", connKey: "pane-1", want: SessionReadReasonSessionUnavailable},
		{name: "local shell", hostID: "h1", key: "local-1", connHost: "", connKey: "local-1", want: SessionReadReasonSessionUnavailable},
		{name: "unknown pane", hostID: "h1", key: "pane-2", connHost: "h1", connKey: "pane-1", want: SessionReadReasonSessionUnavailable},
		{name: "host mismatch", hostID: "h1", key: "pane-1", connHost: "h2", connKey: "pane-1", want: SessionReadReasonSessionMismatch},
		{name: "disconnected", hostID: "h1", key: "pane-1", connHost: "h1", connKey: "pane-1", want: SessionReadReasonSessionDisconnected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, marker := sessionReadConnection(tc.connHost, tc.connKey, nil)
			_ = marker
			if tc.name != "disconnected" && tc.want == SessionReadReasonSessionDisconnected {
				conn.transports[tc.key] = transport
			}
			service := NewSessionReadService(conn, &sessionReadExec{})
			_, err := service.SystemSnapshot(context.Background(), tc.hostID, tc.key)
			if tc.name == "disconnected" {
				requireSessionReadReason(t, err, tc.want)
				return
			}
			if tc.want == SessionReadReasonSessionMismatch || tc.want == SessionReadReasonSessionUnavailable {
				requireSessionReadReason(t, err, tc.want)
				return
			}
		})
	}
	// A connected target with the matching host succeeds.
	conn, _ := sessionReadConnection("h1", "pane-1", transport)
	service := NewSessionReadService(conn, &sessionReadExec{fn: func(context.Context, RemoteExecRequest) (RemoteExecOutput, error) {
		return RemoteExecOutput{Stdout: []byte(sessionProbeFixture)}, nil
	}})
	if _, err := service.SystemSnapshot(context.Background(), "h1", "pane-1"); err != nil {
		t.Fatalf("connected matching session failed: %v", err)
	}
}

func TestParseRemoteSystemSnapshotValidationAndBounds(t *testing.T) {
	snapshot, err := parseRemoteSystemSnapshot([]byte(strings.TrimSuffix(sessionProbeFixture, "end\n")))
	if err == nil {
		t.Fatalf("snapshot without end marker accepted: %+v", snapshot)
	}
	requireSessionReadReason(t, err, SessionReadReasonRemoteReadFailed)

	_, err = parseRemoteSystemSnapshot([]byte("error\tdisk probe unavailable\nend\n"))
	requireSessionReadReason(t, err, SessionReadReasonRemoteUnsupported)

	_, err = parseRemoteSystemSnapshot([]byte("load\t1\t2\t3\nend\n"))
	requireSessionReadReason(t, err, SessionReadReasonRemoteReadFailed)

	var raw strings.Builder
	raw.WriteString("meta\thost\tLinux\tTest\t10\n")
	raw.WriteString("cpu\t1\t0\t0\t1\t0\t0\t0\t0\n")
	for i := 0; i < 150; i++ {
		raw.WriteString("proc\t")
		raw.WriteString(string(rune('1')))
		raw.WriteString("0")
		raw.WriteString("\tworker\tapp\tR\t")
		raw.WriteString("1.0\t1.0\t1024\n")
	}
	raw.WriteString("end\n")
	bounded, err := parseRemoteSystemSnapshot([]byte(raw.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(bounded.Processes) > 100 {
		t.Fatalf("remote process bound = %d", len(bounded.Processes))
	}
}

func TestRemoteSystemProbeScriptOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc probe")
	}
	if _, err := os.Stat("/proc/stat"); err != nil {
		t.Skip("Linux /proc is unavailable")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("POSIX shell is unavailable")
	}
	output, err := exec.Command("sh", "-c", remoteSystemProbeScript).Output()
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := parseRemoteSystemSnapshot(output)
	if err != nil {
		t.Fatalf("parse live Linux probe: %v\n%s", err, output)
	}
	if snapshot.Hostname == "" || snapshot.CPU.LogicalCores == 0 || snapshot.Memory.TotalBytes == 0 {
		t.Fatalf("incomplete live Linux probe: %+v", snapshot)
	}
}

func TestKubectlValidationRejectsUnsafeRequests(t *testing.T) {
	invalid := []pluginapi.SessionKubectlRequest{
		{Operation: "exec", Resource: "pods", Namespace: "default", Name: "web"},
		{Operation: "delete", Resource: "pods", Namespace: "default", Name: "web"},
		{Operation: "apply", Resource: "deployments", Namespace: "default", Name: "web"},
		{Operation: "raw", Resource: "pods"},
		{Operation: pluginapi.KubectlOperationList, Resource: "secrets"},
		{Operation: pluginapi.KubectlOperationGet, Resource: "secrets", Namespace: "default", Name: "token"},
		{Operation: pluginapi.KubectlOperationContexts, Resource: "pods"},
		{Operation: pluginapi.KubectlOperationList, Resource: "nodes", Namespace: "default"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "bad_ns"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", Name: "web"},
		{Operation: pluginapi.KubectlOperationGet, Resource: "pods", Name: "web"},
		{Operation: pluginapi.KubectlOperationGet, Resource: "pods", Namespace: "default", Name: "web;rm"},
		{Operation: pluginapi.KubectlOperationLogs, Resource: "deployments", Namespace: "default", Name: "web"},
		{Operation: pluginapi.KubectlOperationLogs, Resource: "pods", Namespace: "default", Name: "web", Container: "bad/container"},
		{Operation: pluginapi.KubectlOperationList, Resource: "events", Namespace: "default", RelatedObjectKind: "pod", RelatedObjectName: "web"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Context: "prod\nrm -rf /"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Context: "--namespace=default"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", RelatedObjectKind: "Pod", RelatedObjectName: "web"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", LabelSelector: "app=web;rm"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", LabelSelector: "bad key=value"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", LabelSelector: "app=web", FieldSelector: "metadata.labels.app=web"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", FieldSelector: "spec.nodeName=node-1,spec.nodeName=node-2,metadata.name=a,metadata.namespace=default,status.phase=Running"},
		{Operation: pluginapi.KubectlOperationList, Resource: "events", Namespace: "default", LabelSelector: "app=web"},
		{Operation: pluginapi.KubectlOperationGet, Resource: "pods", Namespace: "default", Name: "web", LabelSelector: "app=web"},
	}
	for _, req := range invalid {
		err := validateKubectlRequest(&req)
		if err == nil {
			t.Fatalf("unsafe kubectl request accepted: %+v", req)
		}
		requireSessionReadReason(t, err, SessionReadReasonInvalidRequest)
	}
	transport := &sessionReadTransport{}
	conn, _ := sessionReadConnection("h1", "pane-1", transport)
	exec := &sessionReadExec{}
	service := NewSessionReadService(conn, exec)
	if _, err := service.Kubectl(context.Background(), "h1", "pane-1", pluginapi.SessionKubectlRequest{Operation: "exec", Resource: "pods"}); err == nil {
		t.Fatal("unsafe kubectl call reached SSH exec")
	}
	if len(exec.Calls()) != 0 {
		t.Fatalf("invalid kubectl request executed %d remote commands", len(exec.Calls()))
	}
}

func TestSessionReadKubectlOperationsAndQuoting(t *testing.T) {
	transport := &sessionReadTransport{}
	conn, _ := sessionReadConnection("h1", "pane-1", transport)
	exec := &sessionReadExec{}
	service := NewSessionReadService(conn, exec)
	exec.fn = func(_ context.Context, req RemoteExecRequest) (RemoteExecOutput, error) {
		switch {
		case strings.Contains(req.Command, "get-contexts"):
			return RemoteExecOutput{Stdout: []byte("staging\nprod\nprod\n")}, nil
		case strings.Contains(req.Command, "current-context"):
			return RemoteExecOutput{Stdout: []byte("prod\n")}, nil
		case strings.Contains(req.Command, "logs"):
			return RemoteExecOutput{Stdout: []byte(strings.Repeat("log-line\n", 5000))}, nil
		default:
			return RemoteExecOutput{Stdout: []byte(`{"apiVersion":"v1","kind":"List","items":[]}`)}, nil
		}
	}

	contexts, err := service.Kubectl(context.Background(), "h1", "pane-1", pluginapi.SessionKubectlRequest{Operation: pluginapi.KubectlOperationContexts})
	if err != nil || strings.Join(contexts.Contexts, ",") != "prod,staging" || contexts.CurrentContext != "prod" {
		t.Fatalf("contexts = %+v, %v", contexts, err)
	}

	result, err := service.Kubectl(context.Background(), "h1", "pane-1", pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "team-a", Context: "prod",
	})
	if err != nil || !json.Valid(result.Object) {
		t.Fatalf("list result = %+v, %v", result, err)
	}
	_, err = service.Kubectl(context.Background(), "h1", "pane-1", pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationGet, Resource: "nodes", Name: "node-1", Context: "prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	logsResult, err := service.Kubectl(context.Background(), "h1", "pane-1", pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationLogs, Resource: "pods", Namespace: "default", Name: "web-1", Container: "app", Context: "prod",
	})
	if err != nil || len(logsResult.Logs) > remoteKubectlLogLimit || !strings.Contains(logsResult.Logs, "log-line") {
		t.Fatalf("bounded logs = len %d, %v", len(logsResult.Logs), err)
	}
	_, err = service.Kubectl(context.Background(), "h1", "pane-1", pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationList, Resource: "events", Namespace: "default", Context: "prod",
		RelatedObjectKind: "Pod", RelatedObjectName: "web-1",
	})
	if err != nil {
		t.Fatal(err)
	}

	calls := exec.Calls()
	var listCommand, getCommand, logsCommand, eventsCommand string
	for _, call := range calls {
		switch {
		case strings.Contains(call.Command, "involvedObject.kind"):
			eventsCommand = call.Command
		case strings.Contains(call.Command, "team-a"):
			listCommand = call.Command
		case strings.Contains(call.Command, "node-1"):
			getCommand = call.Command
		case strings.Contains(call.Command, "logs"):
			logsCommand = call.Command
		}
	}
	if !strings.Contains(listCommand, "--namespace") || !strings.Contains(listCommand, "team-a") || !strings.Contains(listCommand, "--context") || !strings.Contains(listCommand, "prod") || !strings.Contains(listCommand, "-o") || !strings.Contains(listCommand, "json") {
		t.Fatalf("list command = %q", listCommand)
	}
	if !strings.Contains(getCommand, "nodes") || !strings.Contains(getCommand, "node-1") || strings.Contains(getCommand, "--namespace") {
		t.Fatalf("get command = %q", getCommand)
	}
	if !strings.Contains(logsCommand, "--tail=100") || !strings.Contains(logsCommand, "--container") || !strings.Contains(logsCommand, "app") {
		t.Fatalf("logs command = %q", logsCommand)
	}
	if !strings.Contains(eventsCommand, "involvedObject.name=web-1,involvedObject.kind=Pod") {
		t.Fatalf("related event selector = %q", eventsCommand)
	}
	listArgs := kubectlArgs(pluginapi.SessionKubectlRequest{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "team-a", Context: "prod"})
	wantList := []string{"--context", "prod", "--request-timeout=12s", "get", "pods", "--namespace", "team-a", "-o", "json"}
	if strings.Join(listArgs, "\x00") != strings.Join(wantList, "\x00") {
		t.Fatalf("kubectl args = %v, want %v", listArgs, wantList)
	}
	selectorArgs := kubectlArgs(pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "team-a", Context: "prod",
		LabelSelector: "app=web,tier=api", FieldSelector: "spec.nodeName=node-1",
	})
	wantSelector := []string{"--context", "prod", "--request-timeout=12s", "get", "pods", "--namespace", "team-a",
		"--label-selector", "app=web,tier=api", "--field-selector", "spec.nodeName=node-1", "-o", "json"}
	if strings.Join(selectorArgs, "\x00") != strings.Join(wantSelector, "\x00") {
		t.Fatalf("selector kubectl args = %v, want %v", selectorArgs, wantSelector)
	}
	for _, req := range []pluginapi.SessionKubectlRequest{
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", LabelSelector: "app=web,tier=api"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", FieldSelector: "spec.nodeName=node-1"},
		{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", FieldSelector: "status.phase=Running,metadata.namespace=default"},
	} {
		if err := validateKubectlRequest(&req); err != nil {
			t.Fatalf("valid selector request rejected: %+v: %v", req, err)
		}
	}
	if got, want := posixQuote("team a'; rm -rf /"), `'team a'\''; rm -rf /'`; got != want {
		t.Fatalf("posixQuote escaping = %q, want %q", got, want)
	}
	for _, contextName := range []string{"gke_prod_us-central1_cluster", "prod cluster", "prod; cluster", "arn:aws:eks:us-east-1:123:cluster/demo"} {
		req := pluginapi.SessionKubectlRequest{Operation: pluginapi.KubectlOperationList, Resource: "pods", Namespace: "default", Context: contextName}
		if err := validateKubectlRequest(&req); err != nil {
			t.Fatalf("valid context %q rejected: %v", contextName, err)
		}
	}
}

func TestKubectlFailureClassificationAndTimeout(t *testing.T) {
	cases := []struct {
		exit   int
		stderr string
		want   string
	}{
		{exit: 127, want: SessionReadReasonKubectlMissing},
		{exit: 1, stderr: "Error from server (Forbidden): pods is forbidden", want: SessionReadReasonKubectlForbidden},
		{exit: 1, stderr: "error: You must be logged in to the server (Unauthorized)", want: SessionReadReasonKubectlUnauthorized},
		{exit: 1, stderr: `error: context "nope" does not exist`, want: SessionReadReasonKubectlContext},
		{exit: 1, stderr: `Error from server (NotFound): pods "x" not found`, want: SessionReadReasonKubectlNotFound},
		{exit: 1, stderr: "The connection to the server localhost:8080 was refused", want: SessionReadReasonKubectlUnreachable},
		{exit: 1, stderr: "context deadline exceeded", want: SessionReadReasonKubectlTimeout},
		{exit: 2, stderr: "unknown failure", want: SessionReadReasonKubectlFailed},
	}
	for _, tc := range cases {
		err := classifyKubectlFailure(RemoteExecOutput{ExitCode: tc.exit, Stderr: []byte(tc.stderr)})
		if err == nil {
			t.Fatalf("exit=%d stderr=%q was not classified", tc.exit, tc.stderr)
		}
		requireSessionReadReason(t, err, tc.want)
	}

	transport := &sessionReadTransport{}
	conn, _ := sessionReadConnection("h1", "pane-1", transport)
	exec := &sessionReadExec{}
	exec.fn = func(ctx context.Context, _ RemoteExecRequest) (RemoteExecOutput, error) {
		<-ctx.Done()
		return RemoteExecOutput{}, ctx.Err()
	}
	service := NewSessionReadService(conn, exec)
	_, err := service.runRemote(context.Background(), transport, "x", 10*time.Millisecond, 1024,
		SessionReadReasonRemoteTimeout, SessionReadReasonRemoteReadFailed)
	requireSessionReadReason(t, err, SessionReadReasonRemoteTimeout)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = service.runRemote(ctx, transport, "x", time.Second, 1024,
		SessionReadReasonRemoteTimeout, SessionReadReasonRemoteReadFailed)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled remote call error = %v", err)
	}
}
