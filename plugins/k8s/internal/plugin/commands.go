package plugin

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"mterm/plugins/k8s/internal/cluster"
)

const maxTerminalCommandBytes = 1024

var (
	k8sSubdomainPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
	k8sLabelPattern     = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	safeShellToken      = regexp.MustCompile(`^[A-Za-z0-9._/@:+-]+$`)
)

type commandSpec struct {
	Remote         bool
	KubeconfigPath string
	Context        string
	Namespace      string
	Shell          string
	TailLines      int
}

func commandSpecFor(remote bool, cfg cluster.Config, namespace string) commandSpec {
	shell := cfg.ExecShell
	if shell != "bash" {
		shell = "sh"
	}
	tail := cfg.LogTailLines
	if tail <= 0 {
		tail = 100
	}
	if tail < 10 {
		tail = 10
	}
	if tail > 2000 {
		tail = 2000
	}
	return commandSpec{
		Remote: remote, KubeconfigPath: cfg.KubeconfigPath, Context: strings.TrimSpace(cfg.Context),
		Namespace: strings.TrimSpace(namespace), Shell: shell, TailLines: tail,
	}
}

func validK8sSubdomain(value string) bool {
	return len(value) > 0 && len(value) <= 253 && k8sSubdomainPattern.MatchString(value)
}

func validK8sLabel(value string) bool {
	return len(value) > 0 && len(value) <= 63 && k8sLabelPattern.MatchString(value)
}

func validShellContext(value string) bool {
	if value == "" || len(value) > 256 || strings.HasPrefix(value, "-") || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

func validKubeconfigPath(value string) bool {
	if value == "" || len(value) > 1024 || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	if safeShellToken.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (s commandSpec) baseArgs(includeNamespace bool) ([]string, error) {
	if !validShellContext(s.Context) {
		return nil, fmt.Errorf("a valid Kubernetes context is required for terminal commands")
	}
	args := []string{"kubectl"}
	if !s.Remote && s.KubeconfigPath != "" {
		if !validKubeconfigPath(s.KubeconfigPath) {
			return nil, fmt.Errorf("kubeconfig path is not valid for terminal commands")
		}
		args = append(args, "--kubeconfig", shellQuote(s.KubeconfigPath))
	}
	args = append(args, "--context", shellQuote(s.Context))
	if includeNamespace {
		if !validK8sLabel(s.Namespace) {
			return nil, fmt.Errorf("a valid namespace is required for terminal commands")
		}
		args = append(args, "-n", shellQuote(s.Namespace))
	}
	return args, nil
}

func finishCommand(args []string) (string, error) {
	command := strings.Join(args, " ")
	if len(command) > maxTerminalCommandBytes {
		return "", fmt.Errorf("terminal command exceeds %d bytes", maxTerminalCommandBytes)
	}
	return command, nil
}

func buildExecCommand(spec commandSpec, pod, container string) (string, error) {
	if !validK8sSubdomain(pod) || !validK8sLabel(container) {
		return "", fmt.Errorf("pod or container name is not valid")
	}
	shell := spec.Shell
	if shell != "sh" && shell != "bash" {
		return "", fmt.Errorf("unsupported exec shell")
	}
	args, err := spec.baseArgs(true)
	if err != nil {
		return "", err
	}
	args = append(args, "exec", "-it", shellQuote(pod), "-c", shellQuote(container), "--", shell)
	return finishCommand(args)
}

func buildTerminalLogsCommand(spec commandSpec, pod, container string) (string, error) {
	if !validK8sSubdomain(pod) {
		return "", fmt.Errorf("pod name is not valid")
	}
	if container != "" && !validK8sLabel(container) {
		return "", fmt.Errorf("container name is not valid")
	}
	tail := spec.TailLines
	if tail <= 0 {
		tail = 100
	}
	if tail < 10 {
		tail = 10
	}
	if tail > 2000 {
		tail = 2000
	}
	args, err := spec.baseArgs(true)
	if err != nil {
		return "", err
	}
	args = append(args, "logs", "-f", shellQuote(pod))
	if container != "" {
		args = append(args, "-c", shellQuote(container))
	}
	args = append(args, "--tail="+strconv.Itoa(tail))
	return finishCommand(args)
}

func kubectlDescribeResource(kind string) (string, bool, bool) {
	switch kind {
	case cluster.KindPods:
		return "pod", true, true
	case cluster.KindNodes:
		return "node", false, true
	case cluster.KindDeployments:
		return "deployment", true, true
	case cluster.KindStatefulSets:
		return "statefulset", true, true
	case cluster.KindDaemonSets:
		return "daemonset", true, true
	case cluster.KindJobs:
		return "job", true, true
	case cluster.KindCronJobs:
		return "cronjob", true, true
	case cluster.KindServices:
		return "service", true, true
	case cluster.KindIngresses:
		return "ingress", true, true
	case cluster.KindEvents:
		return "event", true, true
	default:
		return "", false, false
	}
}

func buildDescribeCommand(spec commandSpec, kind, namespace, name string) (string, error) {
	resource, namespaced, ok := kubectlDescribeResource(kind)
	if !ok {
		return "", fmt.Errorf("resource kind is not supported for describe")
	}
	if !validK8sSubdomain(name) {
		return "", fmt.Errorf("resource name is not valid")
	}
	local := spec
	if namespaced {
		local.Namespace = strings.TrimSpace(namespace)
	}
	args, err := local.baseArgs(namespaced)
	if err != nil {
		return "", err
	}
	args = append(args, "describe", resource, shellQuote(name))
	return finishCommand(args)
}
