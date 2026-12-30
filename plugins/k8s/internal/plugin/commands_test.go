package plugin

import (
	"strings"
	"testing"

	"mterm/plugins/k8s/internal/cluster"
)

func TestBuildExecCommandLocalAndRemote(t *testing.T) {
	local := commandSpec{
		Remote: false, KubeconfigPath: "/home/me/.kube/prod.yaml", Context: "prod",
		Namespace: "payments", Shell: "sh", TailLines: 100,
	}
	got, err := buildExecCommand(local, "api-7f9c5d", "api")
	if err != nil {
		t.Fatal(err)
	}
	want := "kubectl --kubeconfig /home/me/.kube/prod.yaml --context prod -n payments exec -it api-7f9c5d -c api -- sh"
	if got != want {
		t.Fatalf("local exec command = %q, want %q", got, want)
	}

	remote := commandSpec{
		Remote: true, KubeconfigPath: "/should/not/appear", Context: "arn:aws:eks:us-east-1:123:cluster/prod",
		Namespace: "default", Shell: "bash", TailLines: 100,
	}
	got, err = buildExecCommand(remote, "web-1", "web")
	if err != nil {
		t.Fatal(err)
	}
	want = "kubectl --context arn:aws:eks:us-east-1:123:cluster/prod -n default exec -it web-1 -c web -- bash"
	if got != want {
		t.Fatalf("remote exec command = %q, want %q", got, want)
	}
	if strings.Contains(got, "should/not/appear") {
		t.Fatal("remote exec command included a local kubeconfig path")
	}
}

func TestBuildCommandsQuoteSpecialContextAndPath(t *testing.T) {
	spec := commandSpec{
		Remote: false, KubeconfigPath: "/tmp/my config's.yaml", Context: "team cluster",
		Namespace: "team-a", Shell: "sh", TailLines: 100,
	}
	got, err := buildExecCommand(spec, "web-1", "app")
	if err != nil {
		t.Fatal(err)
	}
	want := `kubectl --kubeconfig '/tmp/my config'\''s.yaml' --context 'team cluster' -n team-a exec -it web-1 -c app -- sh`
	if got != want {
		t.Fatalf("quoted exec command = %q, want %q", got, want)
	}
}

func TestBuildTerminalLogsAndDescribeCommands(t *testing.T) {
	spec := commandSpec{Remote: true, Context: "prod", Namespace: "payments", Shell: "sh", TailLines: 250}
	got, err := buildTerminalLogsCommand(spec, "api-7f9c5d", "api")
	if err != nil {
		t.Fatal(err)
	}
	want := "kubectl --context prod -n payments logs -f api-7f9c5d -c api --tail=250"
	if got != want {
		t.Fatalf("logs command = %q, want %q", got, want)
	}
	got, err = buildTerminalLogsCommand(spec, "api-7f9c5d", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, " -c ") || !strings.HasSuffix(got, "--tail=250") {
		t.Fatalf("logs command without container = %q", got)
	}

	got, err = buildDescribeCommand(spec, cluster.KindPods, "payments", "api-7f9c5d")
	if err != nil || got != "kubectl --context prod -n payments describe pod api-7f9c5d" {
		t.Fatalf("describe pod = %q, %v", got, err)
	}
	nodeSpec := commandSpec{Remote: true, Context: "prod", Shell: "sh"}
	got, err = buildDescribeCommand(nodeSpec, cluster.KindNodes, "ignored", "node-1")
	if err != nil || got != "kubectl --context prod describe node node-1" {
		t.Fatalf("describe node = %q, %v", got, err)
	}
	if _, err := buildDescribeCommand(spec, "secrets", "default", "secret-a"); err == nil {
		t.Fatal("unsupported describe kind accepted")
	}
}

func TestBuildCommandsRejectUnsafeInputs(t *testing.T) {
	valid := commandSpec{Remote: true, Context: "prod", Namespace: "default", Shell: "sh", TailLines: 100}
	for _, tc := range []struct {
		name string
		spec commandSpec
		pod  string
		ctr  string
	}{
		{name: "empty pod", spec: valid, pod: "", ctr: "app"},
		{name: "pod injection", spec: valid, pod: "web-1;rm -rf /", ctr: "app"},
		{name: "uppercase container", spec: valid, pod: "web-1", ctr: "App"},
		{name: "empty context", spec: commandSpec{Remote: true, Namespace: "default", Shell: "sh"}, pod: "web-1", ctr: "app"},
		{name: "context flag", spec: commandSpec{Remote: true, Context: "--namespace=x", Namespace: "default", Shell: "sh"}, pod: "web-1", ctr: "app"},
		{name: "context newline", spec: commandSpec{Remote: true, Context: "prod\nsh", Namespace: "default", Shell: "sh"}, pod: "web-1", ctr: "app"},
		{name: "invalid namespace", spec: commandSpec{Remote: true, Context: "prod", Namespace: "Bad_NS", Shell: "sh"}, pod: "web-1", ctr: "app"},
		{name: "bad shell", spec: commandSpec{Remote: true, Context: "prod", Namespace: "default", Shell: "zsh"}, pod: "web-1", ctr: "app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := buildExecCommand(tc.spec, tc.pod, tc.ctr); err == nil {
				t.Fatalf("unsafe exec accepted: %q", got)
			}
		})
	}
	if _, err := buildExecCommand(commandSpec{Remote: true, Context: "prod", Namespace: "default", Shell: "sh"}, strings.Repeat("a", 260), "app"); err == nil {
		t.Fatal("oversized pod name accepted")
	}
	longPath := "/tmp/" + strings.Repeat("x", 1020)
	if _, err := buildExecCommand(commandSpec{KubeconfigPath: longPath, Context: "prod", Namespace: "default", Shell: "sh"}, "web-1", "app"); err == nil {
		t.Fatal("oversized kubeconfig path accepted")
	}
}

func TestCommandSpecForConfigDefaults(t *testing.T) {
	spec := commandSpecFor(true, cluster.Config{KubeconfigPath: "/local", Context: "prod", ExecShell: "", LogTailLines: 1}, "default")
	if spec.Shell != "sh" || spec.TailLines != 10 || !spec.Remote {
		t.Fatalf("normalized command spec = %+v", spec)
	}
	spec = commandSpecFor(false, cluster.Config{KubeconfigPath: "/local", Context: "prod", ExecShell: "bash", LogTailLines: 5000}, "default")
	if spec.Shell != "bash" || spec.TailLines != 2000 || spec.KubeconfigPath != "/local" {
		t.Fatalf("clamped command spec = %+v", spec)
	}
}
