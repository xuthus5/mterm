package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/domain/security"
)

const (
	SessionReadReasonSessionUnavailable  = pluginapi.HostErrorReasonSessionUnavailable
	SessionReadReasonSessionDisconnected = pluginapi.HostErrorReasonSessionDisconnected
	SessionReadReasonSessionMismatch     = pluginapi.HostErrorReasonSessionMismatch
	SessionReadReasonRemoteUnsupported   = pluginapi.HostErrorReasonRemoteUnsupported
	SessionReadReasonRemoteReadFailed    = pluginapi.HostErrorReasonRemoteReadFailed
	SessionReadReasonRemoteTimeout       = pluginapi.HostErrorReasonRemoteTimeout
	SessionReadReasonKubectlMissing      = pluginapi.HostErrorReasonKubectlMissing
	SessionReadReasonKubectlForbidden    = pluginapi.HostErrorReasonKubectlForbidden
	SessionReadReasonKubectlUnauthorized = pluginapi.HostErrorReasonKubectlUnauthorized
	SessionReadReasonKubectlContext      = pluginapi.HostErrorReasonKubectlContextNotFound
	SessionReadReasonKubectlNotFound     = pluginapi.HostErrorReasonKubectlNotFound
	SessionReadReasonKubectlUnreachable  = pluginapi.HostErrorReasonKubectlUnreachable
	SessionReadReasonKubectlTimeout      = pluginapi.HostErrorReasonKubectlTimeout
	SessionReadReasonKubectlFailed       = pluginapi.HostErrorReasonKubectlFailed
	SessionReadReasonInvalidRequest      = "invalid_request"
)

const (
	remoteSystemProbeTimeout = 8 * time.Second
	remoteKubectlTimeout     = 20 * time.Second
	remoteStderrLimit        = 64 << 10
	remoteSystemOutputLimit  = 512 << 10
	remoteKubectlOutputLimit = 2 << 20
	remoteKubectlLogLimit    = 32 << 10
)

var (
	kubectlNamespacePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	kubectlNamePattern      = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
	kubectlRelatedKind      = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{0,63}$`)
	kubectlSelectorKey      = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?(/[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?)?$`)
	kubectlSelectorValue    = regexp.MustCompile(`^([A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?)?$`)
)

type SessionReadError struct {
	Reason  string
	Message string
	Cause   error
}

func (e *SessionReadError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "远端会话只读查询失败"
}

func (e *SessionReadError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

type SessionReadPort interface {
	SystemSnapshot(ctx context.Context, hostID, paneKey string) (pluginapi.SessionSystemSnapshot, error)
	Kubectl(ctx context.Context, hostID, paneKey string, req pluginapi.SessionKubectlRequest) (pluginapi.SessionKubectlResult, error)
}

// SessionReadService exposes strictly bounded, read-only remote probes over
// the live SSH transport owned by an interactive session. It never dials a new
// connection and never accepts a plugin-supplied host or command.
type SessionReadService struct {
	connections *ConnectionManager
	exec        RemoteExecPort
}

func NewSessionReadService(connections *ConnectionManager, exec RemoteExecPort) *SessionReadService {
	return &SessionReadService{connections: connections, exec: exec}
}

func (s *SessionReadService) sessionTransport(hostID, paneKey string) (SSHTransport, error) {
	if s == nil || s.connections == nil || s.exec == nil {
		return nil, &SessionReadError{Reason: SessionReadReasonSessionUnavailable, Message: "远端会话只读服务未配置"}
	}
	hostID = strings.TrimSpace(hostID)
	paneKey = strings.TrimSpace(paneKey)
	if hostID == "" || paneKey == "" {
		return nil, &SessionReadError{Reason: SessionReadReasonSessionUnavailable, Message: "只能读取当前已登录的远程 SSH 会话"}
	}
	host, ok := s.connections.HostForKey(paneKey)
	if !ok || host.ID == "" {
		return nil, &SessionReadError{Reason: SessionReadReasonSessionUnavailable, Message: "当前会话不是远程 SSH 会话"}
	}
	if host.ID != hostID {
		return nil, &SessionReadError{Reason: SessionReadReasonSessionMismatch, Message: "当前 SSH 会话与目标主机不匹配"}
	}
	transport := s.connections.Transport(paneKey)
	if transport == nil {
		return nil, &SessionReadError{Reason: SessionReadReasonSessionDisconnected, Message: "当前 SSH 会话未连接或已断开"}
	}
	return transport, nil
}

func (s *SessionReadService) runRemote(ctx context.Context, transport SSHTransport, command string, timeout time.Duration, maxStdout int64, timeoutReason, failureReason string) (RemoteExecOutput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RemoteExecOutput{}, context.Cause(ctx)
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	output, err := s.exec.Exec(execCtx, transport, RemoteExecRequest{
		Command: command, Timeout: timeout, MaxStdoutBytes: maxStdout, MaxStderrBytes: remoteStderrLimit,
	})
	if err == nil {
		return output, nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		return output, &SessionReadError{Reason: timeoutReason, Message: "远端只读查询超时", Cause: err}
	}
	if errors.Is(err, context.Canceled) || errors.Is(execCtx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return output, ctx.Err()
	}
	return output, &SessionReadError{Reason: failureReason, Message: "无法通过当前 SSH 会话读取远端信息: " + sanitizeRemoteText(err.Error(), 200), Cause: err}
}

func (s *SessionReadService) SystemSnapshot(ctx context.Context, hostID, paneKey string) (pluginapi.SessionSystemSnapshot, error) {
	transport, err := s.sessionTransport(hostID, paneKey)
	if err != nil {
		return pluginapi.SessionSystemSnapshot{}, err
	}
	command := "sh -c " + posixQuote(remoteSystemProbeScript)
	output, err := s.runRemote(ctx, transport, command, remoteSystemProbeTimeout, remoteSystemOutputLimit,
		SessionReadReasonRemoteTimeout, SessionReadReasonRemoteReadFailed)
	if err != nil {
		return pluginapi.SessionSystemSnapshot{}, err
	}
	if output.ExitCode == 127 {
		return pluginapi.SessionSystemSnapshot{}, &SessionReadError{Reason: SessionReadReasonRemoteUnsupported, Message: "远端会话缺少 /bin/sh，无法采集系统指标"}
	}
	if output.ExitCode != 0 {
		detail := sanitizeRemoteText(string(output.Stderr), 200)
		if detail == "" {
			detail = fmt.Sprintf("exit status %d", output.ExitCode)
		}
		return pluginapi.SessionSystemSnapshot{}, &SessionReadError{Reason: SessionReadReasonRemoteReadFailed, Message: "远端系统指标采集失败: " + detail}
	}
	if output.StdoutTruncated {
		return pluginapi.SessionSystemSnapshot{}, &SessionReadError{Reason: SessionReadReasonRemoteReadFailed, Message: "远端系统指标响应超过大小上限"}
	}
	return parseRemoteSystemSnapshot(output.Stdout)
}

type kubectlResourceSpec struct {
	CLIName    string
	Namespaced bool
}

var kubectlResources = map[string]kubectlResourceSpec{
	"nodes":        {CLIName: "nodes", Namespaced: false},
	"namespaces":   {CLIName: "namespaces", Namespaced: false},
	"deployments":  {CLIName: "deployments", Namespaced: true},
	"statefulsets": {CLIName: "statefulsets", Namespaced: true},
	"daemonsets":   {CLIName: "daemonsets", Namespaced: true},
	"jobs":         {CLIName: "jobs", Namespaced: true},
	"cronjobs":     {CLIName: "cronjobs", Namespaced: true},
	"pods":         {CLIName: "pods", Namespaced: true},
	"services":     {CLIName: "services", Namespaced: true},
	"ingresses":    {CLIName: "ingresses", Namespaced: true},
	"events":       {CLIName: "events", Namespaced: true},
}

func invalidKubectlRequest(detail string) error {
	return &SessionReadError{Reason: SessionReadReasonInvalidRequest, Message: "无效的 Kubernetes 只读请求: " + detail}
}

func validKubectlNamespace(value string) bool {
	return len(value) <= 63 && kubectlNamespacePattern.MatchString(value)
}

func validKubectlName(value string) bool {
	return len(value) <= 253 && kubectlNamePattern.MatchString(value)
}

func validKubectlContext(value string) bool {
	if !utf8.ValidString(value) || len(value) > 256 || strings.HasPrefix(value, "-") {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validKubectlLabelSelector(value string) bool {
	if value == "" || len(value) > 512 {
		return false
	}
	parts := strings.Split(value, ",")
	if len(parts) > 8 {
		return false
	}
	for _, part := range parts {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 || !kubectlSelectorKey.MatchString(kv[0]) || !kubectlSelectorValue.MatchString(kv[1]) {
			return false
		}
	}
	return true
}

func validKubectlFieldSelector(value string) bool {
	if value == "" || len(value) > 256 {
		return false
	}
	parts := strings.Split(value, ",")
	if len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return false
		}
		switch kv[0] {
		case "metadata.name", "spec.nodeName":
			if !validKubectlName(kv[1]) {
				return false
			}
		case "metadata.namespace":
			if !validKubectlNamespace(kv[1]) {
				return false
			}
		case "status.phase":
			switch kv[1] {
			case "Pending", "Running", "Succeeded", "Failed", "Unknown":
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}

func validateKubectlRequest(req *pluginapi.SessionKubectlRequest) error {
	if req == nil {
		return invalidKubectlRequest("请求为空")
	}
	req.Operation = strings.TrimSpace(req.Operation)
	req.Resource = strings.TrimSpace(req.Resource)
	req.Namespace = strings.TrimSpace(req.Namespace)
	req.Name = strings.TrimSpace(req.Name)
	req.Context = strings.TrimSpace(req.Context)
	req.Container = strings.TrimSpace(req.Container)
	req.RelatedObjectKind = strings.TrimSpace(req.RelatedObjectKind)
	req.RelatedObjectName = strings.TrimSpace(req.RelatedObjectName)
	req.LabelSelector = strings.TrimSpace(req.LabelSelector)
	req.FieldSelector = strings.TrimSpace(req.FieldSelector)
	if req.Context != "" && !validKubectlContext(req.Context) {
		return invalidKubectlRequest("context 名称无效")
	}
	if req.Operation == pluginapi.KubectlOperationContexts {
		if req.Resource != "" || req.Namespace != "" || req.Name != "" || req.Context != "" || req.Container != "" || req.RelatedObjectKind != "" || req.RelatedObjectName != "" || req.LabelSelector != "" || req.FieldSelector != "" {
			return invalidKubectlRequest("contexts 操作不接受资源参数")
		}
		return nil
	}
	spec, ok := kubectlResources[req.Resource]
	if !ok {
		return invalidKubectlRequest("资源类型不在只读白名单中")
	}
	switch req.Operation {
	case pluginapi.KubectlOperationList:
		if req.Name != "" || req.Container != "" {
			return invalidKubectlRequest("list 操作不接受名称或容器")
		}
		if spec.Namespaced {
			if req.Namespace != "" && !validKubectlNamespace(req.Namespace) {
				return invalidKubectlRequest("namespace 无效")
			}
		} else if req.Namespace != "" {
			return invalidKubectlRequest("集群级资源不接受 namespace")
		}
		if req.RelatedObjectKind != "" || req.RelatedObjectName != "" {
			if req.Resource != "events" || !kubectlRelatedKind.MatchString(req.RelatedObjectKind) || !validKubectlName(req.RelatedObjectName) {
				return invalidKubectlRequest("关联事件筛选参数无效")
			}
		}
		if req.LabelSelector != "" || req.FieldSelector != "" {
			if req.Resource != "pods" || req.RelatedObjectKind != "" || req.RelatedObjectName != "" {
				return invalidKubectlRequest("选择器仅支持 Pods 列表查询")
			}
			if req.LabelSelector != "" && !validKubectlLabelSelector(req.LabelSelector) {
				return invalidKubectlRequest("label selector 无效")
			}
			if req.FieldSelector != "" && !validKubectlFieldSelector(req.FieldSelector) {
				return invalidKubectlRequest("field selector 无效")
			}
		}
	case pluginapi.KubectlOperationGet:
		if !validKubectlName(req.Name) || req.Container != "" || req.RelatedObjectKind != "" || req.RelatedObjectName != "" || req.LabelSelector != "" || req.FieldSelector != "" {
			return invalidKubectlRequest("get 参数无效")
		}
		if spec.Namespaced {
			if !validKubectlNamespace(req.Namespace) {
				return invalidKubectlRequest("get 需要明确 namespace")
			}
		} else if req.Namespace != "" {
			return invalidKubectlRequest("集群级资源不接受 namespace")
		}
	case pluginapi.KubectlOperationLogs:
		if req.Resource != "pods" || !validKubectlName(req.Name) || !validKubectlNamespace(req.Namespace) || req.RelatedObjectKind != "" || req.RelatedObjectName != "" || req.LabelSelector != "" || req.FieldSelector != "" {
			return invalidKubectlRequest("logs 参数无效")
		}
		if req.Container != "" && !validKubectlNamespace(req.Container) {
			return invalidKubectlRequest("container 名称无效")
		}
	default:
		return invalidKubectlRequest("不支持的操作")
	}
	return nil
}

func kubectlArgs(req pluginapi.SessionKubectlRequest) []string {
	args := make([]string, 0, 16)
	if req.Context != "" {
		args = append(args, "--context", req.Context)
	}
	args = append(args, "--request-timeout=12s")
	switch req.Operation {
	case pluginapi.KubectlOperationList:
		spec := kubectlResources[req.Resource]
		args = append(args, "get", spec.CLIName)
		if spec.Namespaced {
			if req.Namespace == "" {
				args = append(args, "--all-namespaces")
			} else {
				args = append(args, "--namespace", req.Namespace)
			}
		}
		if req.RelatedObjectKind != "" || req.RelatedObjectName != "" {
			selector := "involvedObject.name=" + req.RelatedObjectName + ",involvedObject.kind=" + req.RelatedObjectKind
			args = append(args, "--field-selector", selector)
		}
		if req.LabelSelector != "" {
			args = append(args, "--label-selector", req.LabelSelector)
		}
		if req.FieldSelector != "" {
			args = append(args, "--field-selector", req.FieldSelector)
		}
		args = append(args, "-o", "json")
	case pluginapi.KubectlOperationGet:
		spec := kubectlResources[req.Resource]
		args = append(args, "get", spec.CLIName, req.Name)
		if spec.Namespaced {
			args = append(args, "--namespace", req.Namespace)
		}
		args = append(args, "-o", "json")
	case pluginapi.KubectlOperationLogs:
		args = append(args, "logs", req.Name, "--namespace", req.Namespace, "--tail=100")
		if req.Container != "" {
			args = append(args, "--container", req.Container)
		}
	}
	return args
}

func buildRemoteKubectlCommand(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = posixQuote(arg)
	}
	invocation := strings.Join(quoted, " ")
	script := "if command -v kubectl >/dev/null 2>&1; then\n" +
		"  exec kubectl " + invocation + "\n" +
		"fi\n" +
		"if [ -x /usr/local/bin/kubectl ]; then\n" +
		"  exec /usr/local/bin/kubectl " + invocation + "\n" +
		"fi\n" +
		"if [ -x \"$HOME/.local/bin/kubectl\" ]; then\n" +
		"  exec \"$HOME/.local/bin/kubectl\" " + invocation + "\n" +
		"fi\n" +
		"printf '%s\\n' 'kubectl is not installed or not in PATH' >&2\n" +
		"exit 127\n"
	return "sh -c " + posixQuote(script)
}

func (s *SessionReadService) Kubectl(ctx context.Context, hostID, paneKey string, req pluginapi.SessionKubectlRequest) (pluginapi.SessionKubectlResult, error) {
	if err := validateKubectlRequest(&req); err != nil {
		return pluginapi.SessionKubectlResult{}, err
	}
	transport, err := s.sessionTransport(hostID, paneKey)
	if err != nil {
		return pluginapi.SessionKubectlResult{}, err
	}
	if req.Operation == pluginapi.KubectlOperationContexts {
		return s.kubectlContexts(ctx, transport)
	}
	command := buildRemoteKubectlCommand(kubectlArgs(req))
	maxOutput := int64(remoteKubectlOutputLimit)
	if req.Operation == pluginapi.KubectlOperationLogs {
		maxOutput = remoteKubectlLogLimit + 1
	}
	output, err := s.runRemote(ctx, transport, command, remoteKubectlTimeout, maxOutput,
		SessionReadReasonKubectlTimeout, SessionReadReasonKubectlFailed)
	if err != nil {
		return pluginapi.SessionKubectlResult{}, err
	}
	if issue := classifyKubectlFailure(output); issue != nil {
		return pluginapi.SessionKubectlResult{}, issue
	}
	if req.Operation == pluginapi.KubectlOperationLogs {
		logs := trimUTF8Bytes(string(output.Stdout), remoteKubectlLogLimit)
		return pluginapi.SessionKubectlResult{Logs: logs}, nil
	}
	if output.StdoutTruncated {
		return pluginapi.SessionKubectlResult{}, &SessionReadError{Reason: SessionReadReasonKubectlFailed, Message: "远端 kubectl 输出超过大小上限，请缩小 namespace 或资源范围"}
	}
	raw := bytesTrimSpace(output.Stdout)
	if !json.Valid(raw) {
		return pluginapi.SessionKubectlResult{}, &SessionReadError{Reason: SessionReadReasonKubectlFailed, Message: "远端 kubectl 返回了无效的 JSON"}
	}
	return pluginapi.SessionKubectlResult{Object: append(json.RawMessage(nil), raw...)}, nil
}

func (s *SessionReadService) kubectlContexts(ctx context.Context, transport SSHTransport) (pluginapi.SessionKubectlResult, error) {
	run := func(args ...string) (RemoteExecOutput, error) {
		return s.runRemote(ctx, transport, buildRemoteKubectlCommand(args), remoteKubectlTimeout, remoteKubectlOutputLimit,
			SessionReadReasonKubectlTimeout, SessionReadReasonKubectlFailed)
	}
	listOutput, err := run("config", "get-contexts", "-o", "name")
	if err != nil {
		return pluginapi.SessionKubectlResult{}, err
	}
	if issue := classifyKubectlFailure(listOutput); issue != nil {
		return pluginapi.SessionKubectlResult{}, issue
	}
	if listOutput.StdoutTruncated {
		return pluginapi.SessionKubectlResult{}, &SessionReadError{Reason: SessionReadReasonKubectlFailed, Message: "kubeconfig context 列表超过大小上限"}
	}
	seen := map[string]bool{}
	contexts := make([]string, 0, 8)
	for _, line := range strings.Split(string(listOutput.Stdout), "\n") {
		name := strings.TrimSpace(strings.ToValidUTF8(line, ""))
		if name == "" || seen[name] || !validKubectlContext(name) {
			continue
		}
		seen[name] = true
		contexts = append(contexts, name)
		if len(contexts) >= 500 {
			break
		}
	}
	sort.Strings(contexts)
	result := pluginapi.SessionKubectlResult{Contexts: contexts}
	currentOutput, currentErr := run("config", "current-context")
	if currentErr == nil && classifyKubectlFailure(currentOutput) == nil && !currentOutput.StdoutTruncated {
		current := strings.TrimSpace(strings.ToValidUTF8(string(currentOutput.Stdout), ""))
		if current != "" && validKubectlContext(current) {
			result.CurrentContext = current
		}
	} else if currentErr != nil {
		var readErr *SessionReadError
		if errors.As(currentErr, &readErr) && (readErr.Reason == SessionReadReasonKubectlMissing || readErr.Reason == SessionReadReasonKubectlTimeout) {
			return pluginapi.SessionKubectlResult{}, currentErr
		}
	}
	return result, nil
}

func classifyKubectlFailure(output RemoteExecOutput) error {
	if output.ExitCode == 127 {
		return &SessionReadError{Reason: SessionReadReasonKubectlMissing, Message: "远端会话未安装 kubectl，或 kubectl 不在 PATH 中"}
	}
	if output.ExitCode == 0 {
		return nil
	}
	raw := string(output.Stderr)
	if strings.TrimSpace(raw) == "" {
		raw = string(output.Stdout)
	}
	detail := sanitizeRemoteText(raw, 240)
	lower := strings.ToLower(detail)
	suffix := ""
	if detail != "" {
		suffix = ": " + detail
	}
	switch {
	case strings.Contains(lower, "kubectl is not installed") || strings.Contains(lower, "kubectl not found") || strings.Contains(lower, "kubectl: not found"):
		return &SessionReadError{Reason: SessionReadReasonKubectlMissing, Message: "远端会话未安装 kubectl，或 kubectl 不在 PATH 中"}
	case strings.Contains(lower, "forbidden") || strings.Contains(lower, "cannot list resource") || strings.Contains(lower, "cannot get resource"):
		return &SessionReadError{Reason: SessionReadReasonKubectlForbidden, Message: "Kubernetes 权限不足（Forbidden）" + suffix}
	case strings.Contains(lower, "unauthorized") || strings.Contains(lower, "must be logged in") || strings.Contains(lower, "x509:") || strings.Contains(lower, "certificate"):
		return &SessionReadError{Reason: SessionReadReasonKubectlUnauthorized, Message: "Kubernetes 认证失败，请检查远端会话中的 kubeconfig" + suffix}
	case strings.Contains(lower, "does not exist") && strings.Contains(lower, "context") || strings.Contains(lower, "no context"):
		return &SessionReadError{Reason: SessionReadReasonKubectlContext, Message: "Kubernetes context 不存在或未配置" + suffix}
	case strings.Contains(lower, "notfound") || strings.Contains(lower, "not found"):
		return &SessionReadError{Reason: SessionReadReasonKubectlNotFound, Message: "Kubernetes 资源不存在" + suffix}
	case strings.Contains(lower, "unable to connect") || strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "was refused") || strings.Contains(lower, "connection to the server") ||
		strings.Contains(lower, "no such host") || strings.Contains(lower, "dial tcp"):
		return &SessionReadError{Reason: SessionReadReasonKubectlUnreachable, Message: "无法连接 Kubernetes API" + suffix}
	case strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded"):
		return &SessionReadError{Reason: SessionReadReasonKubectlTimeout, Message: "Kubernetes API 请求超时" + suffix}
	default:
		if suffix == "" {
			suffix = fmt.Sprintf(": exit status %d", output.ExitCode)
		}
		return &SessionReadError{Reason: SessionReadReasonKubectlFailed, Message: "远端 kubectl 执行失败" + suffix}
	}
}

func posixQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func sanitizeRemoteText(value string, maxBytes int) string {
	value = strings.ToValidUTF8(value, "?")
	value = security.Redact(value)
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	return trimUTF8Bytes(value, maxBytes)
}

func trimUTF8Bytes(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

func bytesTrimSpace(raw []byte) []byte {
	return []byte(strings.TrimSpace(string(raw)))
}
