package cluster

import (
	"context"
	"errors"
	"net"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

var (
	ErrKubeconfig      = errors.New("kubeconfig unavailable")
	ErrContextNotFound = errors.New("kubernetes context not found")
	ErrForbidden       = errors.New("kubernetes forbidden")
	ErrUnauthorized    = errors.New("kubernetes unauthorized")
	ErrRateLimited     = errors.New("kubernetes rate limited")
	ErrUnsupported     = errors.New("kubernetes resource or API unsupported")
	ErrUnreachable     = errors.New("kubernetes cluster unreachable")
	ErrNotFound        = errors.New("kubernetes resource not found")
	ErrSession         = errors.New("ssh session unavailable")
	ErrPermission      = errors.New("plugin permission denied")
)

type Error struct {
	Kind      error
	Op        string
	Namespace string
	Name      string
	Message   string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Kind != nil {
		return e.Kind.Error()
	}
	return "kubernetes request failed"
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Kind
}

type ErrorInfo struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func ErrorInfoFrom(err error) ErrorInfo {
	if err == nil {
		return ErrorInfo{}
	}
	kind := "error"
	switch {
	case errors.Is(err, ErrKubeconfig):
		kind = "kubeconfig"
	case errors.Is(err, ErrContextNotFound):
		kind = "context"
	case errors.Is(err, ErrForbidden):
		kind = "forbidden"
	case errors.Is(err, ErrUnauthorized):
		kind = "unauthorized"
	case errors.Is(err, ErrRateLimited):
		kind = "rate_limited"
	case errors.Is(err, ErrUnsupported):
		kind = "unsupported"
	case errors.Is(err, ErrNotFound):
		kind = "not_found"
	case errors.Is(err, context.DeadlineExceeded):
		kind = "timeout"
	case errors.Is(err, context.Canceled):
		kind = "cancelled"
	case errors.Is(err, ErrUnreachable):
		kind = "unreachable"
	case errors.Is(err, ErrSession):
		kind = "session"
	case errors.Is(err, ErrPermission):
		kind = "permission"
	}
	message := err.Error()
	message = truncateUTF8(message, 240)
	return ErrorInfo{Kind: kind, Message: message}
}

func classifyError(err error, op, namespace, name string) error {
	if err == nil {
		return nil
	}
	var existing *Error
	if errors.As(err, &existing) {
		return err
	}
	resource := strings.TrimSpace(op)
	location := resource
	if namespace != "" {
		location += " in namespace " + namespace
	}
	if name != "" {
		location += " (" + name + ")"
	}
	switch {
	case errors.Is(err, context.Canceled):
		return &Error{Kind: context.Canceled, Op: op, Namespace: namespace, Name: name, Message: "request cancelled"}
	case errors.Is(err, context.DeadlineExceeded):
		return &Error{Kind: context.DeadlineExceeded, Op: op, Namespace: namespace, Name: name, Message: "Kubernetes API request timed out"}
	case apierrors.IsForbidden(err):
		return &Error{Kind: ErrForbidden, Op: op, Namespace: namespace, Name: name, Message: "forbidden: cannot " + location}
	case apierrors.IsUnauthorized(err):
		return &Error{Kind: ErrUnauthorized, Op: op, Namespace: namespace, Name: name, Message: "authentication failed; reload kubeconfig or context"}
	case apierrors.IsTooManyRequests(err):
		return &Error{Kind: ErrRateLimited, Op: op, Namespace: namespace, Name: name, Message: "Kubernetes API rate limit exceeded; retry later"}
	case apierrors.IsTimeout(err), apierrors.IsServerTimeout(err):
		return &Error{Kind: context.DeadlineExceeded, Op: op, Namespace: namespace, Name: name, Message: "Kubernetes API request timed out"}
	case apierrors.IsNotFound(err) && op == "get":
		return &Error{Kind: ErrNotFound, Op: op, Namespace: namespace, Name: name, Message: "resource not found"}
	case apierrors.IsNotFound(err), apierrors.IsGone(err), apierrors.IsMethodNotSupported(err):
		return &Error{Kind: ErrUnsupported, Op: op, Namespace: namespace, Name: name, Message: "resource or API version is not supported by this cluster"}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &Error{Kind: context.DeadlineExceeded, Op: op, Namespace: namespace, Name: name, Message: "Kubernetes API request timed out"}
	}
	return &Error{Kind: ErrUnreachable, Op: op, Namespace: namespace, Name: name, Message: "cluster unavailable for " + location}
}
