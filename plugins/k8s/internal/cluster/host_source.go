package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	pluginapi "mterm/pkg/pluginapi/v1"
)

type HostRemoteSource struct {
	host       *pluginapi.HostClient
	sessionKey string
}

type HostTerminalInserter struct {
	host *pluginapi.HostClient
}

func NewHostTerminalInserter(host *pluginapi.HostClient) *HostTerminalInserter {
	return &HostTerminalInserter{host: host}
}

// Insert asks the host to paste command text into the terminal bound to
// sessionKey. It never submits Enter; the user reviews and executes.
func (i *HostTerminalInserter) Insert(ctx context.Context, sessionKey, text string) error {
	if i == nil || i.host == nil {
		return &Error{Kind: ErrSession, Op: "insert terminal command", Message: "host terminal bridge is unavailable"}
	}
	raw, err := i.host.Call(ctx, pluginapi.HostMethodSessionTerminalInsert, pluginapi.SessionTerminalInsertRequest{
		SessionKey: strings.TrimSpace(sessionKey), Text: text,
	})
	if err != nil {
		return classifyHostCallError(err, "insert terminal command")
	}
	var result pluginapi.SessionTerminalInsertResult
	if err := json.Unmarshal(raw, &result); err != nil || !result.Inserted {
		return &Error{Kind: ErrUnreachable, Op: "insert terminal command", Message: "invalid terminal response from mterm host"}
	}
	return nil
}

func NewHostRemoteSource(host *pluginapi.HostClient, sessionKey string) *HostRemoteSource {
	return &HostRemoteSource{host: host, sessionKey: sessionKey}
}

func (s *HostRemoteSource) call(ctx context.Context, req pluginapi.SessionKubectlRequest) (pluginapi.SessionKubectlResult, error) {
	if s == nil || s.host == nil {
		return pluginapi.SessionKubectlResult{}, &Error{Kind: ErrSession, Op: "remote kubernetes", Message: "host client is unavailable"}
	}
	req.SessionKey = s.sessionKey
	raw, err := s.host.Call(ctx, pluginapi.HostMethodSessionKubectl, req)
	if err != nil {
		return pluginapi.SessionKubectlResult{}, classifyHostCallError(err, req.Operation)
	}
	var result pluginapi.SessionKubectlResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return pluginapi.SessionKubectlResult{}, &Error{Kind: ErrUnreachable, Op: "remote kubernetes", Message: "invalid response from mterm host"}
	}
	return result, nil
}

func (s *HostRemoteSource) Contexts(ctx context.Context) ([]string, string, error) {
	result, err := s.call(ctx, pluginapi.SessionKubectlRequest{Operation: pluginapi.KubectlOperationContexts})
	if err != nil {
		return nil, "", err
	}
	return append([]string(nil), result.Contexts...), result.CurrentContext, nil
}

func (s *HostRemoteSource) List(ctx context.Context, contextName, namespace, kind string) (json.RawMessage, error) {
	req := pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationList, Resource: kind, Context: contextName,
		Namespace: normalizeRemoteNamespace(kind, namespace),
	}
	result, err := s.call(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(result.Object) == 0 {
		return nil, &Error{Kind: ErrUnreachable, Op: "list resources", Message: "remote kubectl returned no resource data"}
	}
	return append(json.RawMessage(nil), result.Object...), nil
}

func (s *HostRemoteSource) ListPods(ctx context.Context, contextName, namespace, labelSelector, fieldSelector string) (json.RawMessage, error) {
	req := pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationList, Resource: KindPods, Context: contextName,
		Namespace:     normalizeRemoteNamespace(KindPods, namespace),
		LabelSelector: labelSelector, FieldSelector: fieldSelector,
	}
	result, err := s.call(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(result.Object) == 0 {
		return nil, &Error{Kind: ErrUnreachable, Op: "list related pods", Message: "remote kubectl returned no pod data"}
	}
	return append(json.RawMessage(nil), result.Object...), nil
}

func (s *HostRemoteSource) Get(ctx context.Context, contextName, namespace, kind, name string) (json.RawMessage, error) {
	req := pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationGet, Resource: kind, Context: contextName,
		Namespace: normalizeRemoteNamespace(kind, namespace), Name: name,
	}
	result, err := s.call(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(result.Object) == 0 {
		return nil, &Error{Kind: ErrNotFound, Op: "get", Namespace: namespace, Name: name, Message: "resource not found in remote cluster"}
	}
	return append(json.RawMessage(nil), result.Object...), nil
}

func (s *HostRemoteSource) PodLogs(ctx context.Context, contextName, namespace, name, container string) (string, error) {
	result, err := s.call(ctx, pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationLogs, Resource: KindPods, Context: contextName,
		Namespace: namespace, Name: name, Container: container,
	})
	if err != nil {
		return "", err
	}
	return result.Logs, nil
}

func (s *HostRemoteSource) RelatedEvents(ctx context.Context, contextName, namespace, objectKind, objectName string) (json.RawMessage, error) {
	result, err := s.call(ctx, pluginapi.SessionKubectlRequest{
		Operation: pluginapi.KubectlOperationList, Resource: KindEvents, Context: contextName,
		Namespace:         normalizeRemoteNamespace(KindEvents, namespace),
		RelatedObjectKind: objectKind, RelatedObjectName: objectName,
	})
	if err != nil {
		return nil, err
	}
	if len(result.Object) == 0 {
		return json.RawMessage(`{"items":[]}`), nil
	}
	return append(json.RawMessage(nil), result.Object...), nil
}

func normalizeRemoteNamespace(kind, namespace string) string {
	if kind == KindNodes || kind == kindNamespaces || namespace == NamespaceAll {
		return ""
	}
	return namespace
}

func classifyHostCallError(err error, operation string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var hostErr *pluginapi.HostCallError
	if errors.As(err, &hostErr) {
		message := strings.TrimSpace(hostErr.Message)
		if message == "" {
			message = "remote Kubernetes request failed"
		}
		if hostErr.Reason == pluginapi.HostErrorReasonPermissionDenied || hostErr.Code == pluginapi.HostErrorCodePermissionDenied {
			return &Error{Kind: ErrPermission, Op: operation, Message: message}
		}
		switch hostErr.Reason {
		case pluginapi.HostErrorReasonSessionUnavailable, pluginapi.HostErrorReasonSessionDisconnected, pluginapi.HostErrorReasonSessionMismatch:
			return &Error{Kind: ErrSession, Op: operation, Message: message}
		case pluginapi.HostErrorReasonKubectlMissing:
			return &Error{Kind: ErrUnreachable, Op: operation, Message: message}
		case pluginapi.HostErrorReasonKubectlForbidden:
			return &Error{Kind: ErrForbidden, Op: operation, Message: message}
		case pluginapi.HostErrorReasonKubectlUnauthorized:
			return &Error{Kind: ErrUnauthorized, Op: operation, Message: message}
		case pluginapi.HostErrorReasonKubectlContextNotFound:
			return &Error{Kind: ErrContextNotFound, Op: operation, Message: message}
		case pluginapi.HostErrorReasonKubectlNotFound:
			return &Error{Kind: ErrNotFound, Op: operation, Message: message}
		case pluginapi.HostErrorReasonKubectlUnreachable:
			return &Error{Kind: ErrUnreachable, Op: operation, Message: message}
		case pluginapi.HostErrorReasonKubectlTimeout:
			return &Error{Kind: context.DeadlineExceeded, Op: operation, Message: message}
		case pluginapi.HostErrorReasonKubectlFailed:
			return &Error{Kind: nil, Op: operation, Message: message}
		case pluginapi.HostErrorReasonTerminalUnavailable, pluginapi.HostErrorReasonTerminalBusy:
			return &Error{Kind: ErrUnreachable, Op: operation, Message: message}
		case pluginapi.HostErrorReasonInvalidText:
			return &Error{Kind: ErrUnsupported, Op: operation, Message: message}
		}
		if hostErr.Code == -32800 {
			return context.Canceled
		}
		kind := error(nil)
		if hostErr.Reason == pluginapi.HostErrorReasonRemoteTimeout {
			kind = context.DeadlineExceeded
		}
		return &Error{Kind: kind, Op: operation, Message: message}
	}
	return &Error{Kind: ErrUnreachable, Op: operation, Message: "remote Kubernetes query failed"}
}
