package cluster

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	NamespaceAll = "__all__"
	pageLimit    = 100
	maxPages     = 5
	maxItems     = pageLimit * maxPages
)

type Config struct {
	KubeconfigPath         string `json:"kubeconfigPath"`
	Context                string `json:"context"`
	Namespace              string `json:"namespace"`
	ShowAllNamespaces      bool   `json:"showAllNamespaces"`
	RefreshIntervalSeconds int    `json:"refreshIntervalSeconds"`
	ExecShell              string `json:"execShell,omitempty"`
	LogTailLines           int    `json:"logTailLines,omitempty"`
}

func DefaultConfig() Config {
	return Config{RefreshIntervalSeconds: 15, ExecShell: "sh", LogTailLines: 100}
}

func (c Config) Normalize() Config {
	c.KubeconfigPath = strings.TrimSpace(c.KubeconfigPath)
	c.Context = strings.TrimSpace(c.Context)
	c.Namespace = strings.TrimSpace(c.Namespace)
	c.ExecShell = strings.ToLower(strings.TrimSpace(c.ExecShell))
	if c.ExecShell != "sh" && c.ExecShell != "bash" {
		c.ExecShell = "sh"
	}
	if c.LogTailLines <= 0 {
		c.LogTailLines = 100
	}
	if c.LogTailLines < 10 {
		c.LogTailLines = 10
	}
	if c.LogTailLines > 2000 {
		c.LogTailLines = 2000
	}
	if c.KubeconfigPath == "" {
		c.Namespace = ""
		c.Context = ""
	}
	if c.RefreshIntervalSeconds < 5 {
		c.RefreshIntervalSeconds = 5
	}
	if c.RefreshIntervalSeconds > 120 {
		c.RefreshIntervalSeconds = 120
	}
	return c
}

type ClientFactory func(*rest.Config, *http.Client) (kubernetes.Interface, error)

type Cluster struct {
	client   kubernetes.Interface
	contexts []string
	context  string
	closer   func()
}

func NewWithClient(client kubernetes.Interface, contexts []string, currentContext string, closer func()) *Cluster {
	return &Cluster{client: client, contexts: append([]string(nil), contexts...), context: currentContext, closer: closer}
}

// LoadContexts reads only context names and the current context from an
// explicitly selected kubeconfig file. Credentials and kubeconfig content are
// discarded immediately and never copied into result structures or logs.
func LoadContexts(path string) (contexts []string, current string, err error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, "", &Error{Kind: ErrKubeconfig, Op: "load kubeconfig", Message: "select an explicit kubeconfig path"}
	}
	info, statErr := os.Stat(path)
	if statErr != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return nil, "", &Error{Kind: ErrKubeconfig, Op: "load kubeconfig", Message: "kubeconfig file is unavailable"}
	}
	raw, loadErr := clientcmd.LoadFromFile(path)
	if loadErr != nil || raw == nil {
		return nil, "", &Error{Kind: ErrKubeconfig, Op: "load kubeconfig", Message: "unable to parse kubeconfig"}
	}
	contexts = make([]string, 0, len(raw.Contexts))
	for name := range raw.Contexts {
		if name = cleanSingleLine(name, 256); name != "" {
			contexts = append(contexts, name)
		}
	}
	sort.Strings(contexts)
	current = cleanSingleLine(raw.CurrentContext, 256)
	return contexts, current, nil
}

func Load(ctx context.Context, cfg Config, factory ClientFactory) (*Cluster, error) {
	cfg = cfg.Normalize()
	contexts, current, err := LoadContexts(cfg.KubeconfigPath)
	if err != nil {
		return nil, err
	}
	selected := cfg.Context
	if selected == "" {
		selected = current
	}
	if selected == "" {
		if len(contexts) == 0 {
			return nil, &Error{Kind: ErrKubeconfig, Op: "load kubeconfig", Message: "kubeconfig contains no contexts"}
		}
		selected = contexts[0]
	}
	if !containsString(contexts, selected) {
		return nil, &Error{Kind: ErrContextNotFound, Op: "select context", Name: selected, Message: "selected Kubernetes context does not exist"}
	}
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: cfg.KubeconfigPath},
		&clientcmd.ConfigOverrides{CurrentContext: selected},
	)
	restConfig, restErr := loader.ClientConfig()
	if restErr != nil || restConfig == nil {
		return nil, &Error{Kind: ErrKubeconfig, Op: "build client", Name: selected, Message: "unable to build Kubernetes client for the selected context"}
	}
	restConfig.Timeout = 20 * time.Second
	httpClient, clientErr := rest.HTTPClientFor(restConfig)
	if clientErr != nil || httpClient == nil {
		return nil, &Error{Kind: ErrUnreachable, Op: "build client", Name: selected, Message: "unable to create Kubernetes HTTP client"}
	}
	if factory == nil {
		factory = func(cfg *rest.Config, client *http.Client) (kubernetes.Interface, error) {
			return kubernetes.NewForConfigAndClient(cfg, client)
		}
	}
	if err := ctx.Err(); err != nil {
		httpClient.CloseIdleConnections()
		return nil, classifyError(err, "connect", "", selected)
	}
	client, buildErr := factory(restConfig, httpClient)
	if buildErr != nil || client == nil {
		httpClient.CloseIdleConnections()
		return nil, &Error{Kind: ErrKubeconfig, Op: "build client", Name: selected, Message: "unable to create Kubernetes API client"}
	}
	return &Cluster{client: client, contexts: contexts, context: selected, closer: httpClient.CloseIdleConnections}, nil
}

func (c *Cluster) Close() {
	if c != nil && c.closer != nil {
		c.closer()
		c.closer = nil
	}
}

func (c *Cluster) Contexts() []string { return append([]string(nil), c.contexts...) }
func (c *Cluster) Context() string    { return c.context }

func (c *Cluster) Namespaces(ctx context.Context) ([]string, error) {
	if c == nil || c.client == nil {
		return nil, &Error{Kind: ErrKubeconfig, Op: "list namespaces", Message: "Kubernetes client is not configured"}
	}
	items, _, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Namespace, string, error) {
		list, listErr := c.client.CoreV1().Namespaces().List(ctx, opts)
		if listErr != nil {
			return nil, "", listErr
		}
		return list.Items, list.Continue, nil
	})
	if err != nil {
		return nil, classifyError(err, "list namespaces", "", "")
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if name := cleanSingleLine(item.Name, 253); name != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Manager owns explicit kubeconfig/context/namespace selection and serializes
// all requests behind a cancellable generation. It builds a fresh API client
// for each request and closes its transport afterwards, so a hidden panel
// retains no watches, request contexts or idle clients.
type Manager struct {
	mu         sync.Mutex
	cfg        Config
	contexts   []string
	namespaces []string
	loadedPath string
	gen        uint64
	cancel     context.CancelFunc
	closed     bool
	loader     func(context.Context, Config) (*Cluster, error)
}

func NewManager(loader func(context.Context, Config) (*Cluster, error)) *Manager {
	return &Manager{cfg: DefaultConfig(), loader: loader}
}

func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.gen++
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.mu.Unlock()
}

func (m *Manager) Config() Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func (m *Manager) Contexts() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.contexts...)
}

func (m *Manager) Namespaces() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.namespaces...)
}

func (m *Manager) Configure(ctx context.Context, cfg Config) error {
	cfg = cfg.Normalize()
	m.mu.Lock()
	pathChanged := cfg.KubeconfigPath != m.loadedPath
	contextChanged := cfg.Context != "" && m.cfg.Context != "" && cfg.Context != m.cfg.Context
	m.cfg = cfg
	if cfg.KubeconfigPath == "" {
		m.contexts = nil
		m.namespaces = nil
		m.loadedPath = ""
		m.cancelActiveLocked()
		m.mu.Unlock()
		return nil
	}
	if !pathChanged && cfg.Context != "" && !containsString(m.contexts, cfg.Context) {
		m.mu.Unlock()
		return &Error{Kind: ErrContextNotFound, Op: "select context", Name: cfg.Context, Message: "selected Kubernetes context does not exist"}
	}
	if pathChanged {
		m.loadedPath = cfg.KubeconfigPath
		m.contexts = nil
		m.namespaces = nil
		m.cancelActiveLocked()
	} else if contextChanged {
		m.namespaces = nil
		m.cancelActiveLocked()
	}
	m.mu.Unlock()
	contexts, current, err := LoadContexts(cfg.KubeconfigPath)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.KubeconfigPath != cfg.KubeconfigPath {
		return nil
	}
	m.contexts = contexts
	if m.cfg.Context == "" {
		if current == "" && len(contexts) > 0 {
			current = contexts[0]
		}
		m.cfg.Context = current
	}
	if m.cfg.Context != "" && !containsString(contexts, m.cfg.Context) {
		return &Error{Kind: ErrContextNotFound, Op: "select context", Name: m.cfg.Context, Message: "selected Kubernetes context does not exist"}
	}
	return nil
}

func (m *Manager) SwitchContext(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	m.mu.Lock()
	if !containsString(m.contexts, name) {
		m.mu.Unlock()
		return &Error{Kind: ErrContextNotFound, Op: "select context", Name: cleanSingleLine(name, 128), Message: "selected Kubernetes context does not exist"}
	}
	changed := m.cfg.Context != name
	m.cfg.Context = name
	if changed {
		m.namespaces = nil
		m.cancelActiveLocked()
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) SelectNamespace(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		name = NamespaceAll
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	allKnown := append([]string(nil), m.namespaces...)
	if name == NamespaceAll {
		m.cfg.ShowAllNamespaces = true
		m.cfg.Namespace = ""
		return nil
	}
	if len(allKnown) > 0 {
		if !containsString(allKnown, name) {
			return &Error{Kind: ErrForbidden, Op: "select namespace", Namespace: cleanSingleLine(name, 253), Message: "namespace is not available to the current context"}
		}
	} else if m.cfg.Namespace != "" && m.cfg.Namespace != name {
		return &Error{Kind: ErrForbidden, Op: "select namespace", Namespace: cleanSingleLine(name, 253), Message: "namespace list is unavailable; only the configured namespace can be selected"}
	} else if name != "default" && name != m.cfg.Namespace {
		return &Error{Kind: ErrForbidden, Op: "select namespace", Namespace: cleanSingleLine(name, 253), Message: "namespace is not available to the current context"}
	}
	m.cfg.ShowAllNamespaces = false
	m.cfg.Namespace = name
	return nil
}

func (m *Manager) beginRequest(ctx context.Context) (context.Context, uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, 0, false
	}
	if m.cancel != nil {
		m.cancel()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	m.cancel = cancel
	m.gen++
	return reqCtx, m.gen, true
}

// finishRequest releases the request timer only while that generation is
// still active. A newer request or context switch may already own m.cancel;
// clearing that newer cancellation handle here would leave it uncancellable.
func (m *Manager) finishRequest(gen uint64) {
	m.mu.Lock()
	if m.gen == gen && m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.mu.Unlock()
}

func (m *Manager) cancelActiveLocked() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.gen++
}

func (m *Manager) isCurrent(gen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && m.gen == gen
}

func (m *Manager) loadCluster(ctx context.Context) (*Cluster, error) {
	m.mu.Lock()
	cfg := m.cfg
	loader := m.loader
	m.mu.Unlock()
	if cfg.KubeconfigPath == "" {
		return nil, &Error{Kind: ErrKubeconfig, Op: "open panel", Message: "select an explicit kubeconfig path"}
	}
	cluster, err := loader(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return cluster, nil
}

// NamespaceForQuery returns the API namespace ("", meaning all) after
// validating the selected namespace against those returned by the server.
func (m *Manager) refreshNamespaces(ctx context.Context, cluster *Cluster) ([]string, *ErrorInfo) {
	namespaces, err := cluster.Namespaces(ctx)
	m.mu.Lock()
	if err == nil {
		m.namespaces = append([]string(nil), namespaces...)
	}
	cfg := m.cfg
	m.mu.Unlock()
	if err != nil {
		info := ErrorInfoFrom(err)
		return nil, &info
	}
	if cfg.ShowAllNamespaces || cfg.Namespace == NamespaceAll {
		return namespaces, nil
	}
	if cfg.Namespace == "" {
		selected := ""
		if containsString(namespaces, "default") {
			selected = "default"
		} else if len(namespaces) > 0 {
			selected = namespaces[0]
		}
		m.mu.Lock()
		if m.cfg.Namespace == "" && m.cfg.Context == cfg.Context {
			m.cfg.Namespace = selected
		}
		m.mu.Unlock()
	} else if len(namespaces) > 0 && !containsString(namespaces, cfg.Namespace) {
		m.mu.Lock()
		if m.cfg.Context == cfg.Context {
			m.cfg.Namespace = ""
		}
		m.mu.Unlock()
	}
	return namespaces, nil
}

func (m *Manager) queryNamespace() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.ShowAllNamespaces || m.cfg.Namespace == NamespaceAll {
		return ""
	}
	return m.cfg.Namespace
}

func (m *Manager) ViewData(ctx context.Context, kind string) (ViewData, error) {
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return ViewData{}, context.Canceled
	}
	defer m.finishRequest(gen)
	cluster, err := m.loadCluster(reqCtx)
	if err != nil {
		return ViewData{}, err
	}
	defer cluster.Close()
	namespaces, nsErr := m.refreshNamespaces(reqCtx, cluster)
	m.mu.Lock()
	selectedContext := m.cfg.Context
	namespace := ""
	if !m.cfg.ShowAllNamespaces && m.cfg.Namespace != NamespaceAll {
		namespace = m.cfg.Namespace
	}
	m.mu.Unlock()
	data := ViewData{
		Contexts: cluster.Contexts(), Context: selectedContext, Namespaces: namespaces,
		Namespace: namespace, ActiveKind: kind,
	}
	if namespace == "" {
		data.Namespace = NamespaceAll
	}
	if nsErr != nil {
		data.NamespaceError = nsErr
	}
	if !ValidKind(kind) {
		kind = KindOverview
		data.ActiveKind = kind
	}
	if kind == KindOverview {
		overview, overviewErr := cluster.Overview(reqCtx, namespace)
		if !m.isCurrent(gen) {
			return ViewData{}, context.Canceled
		}
		data.Overview = &overview
		if overviewErr != nil {
			info := ErrorInfoFrom(overviewErr)
			data.Error = &info
		}
		return data, nil
	}
	items, truncated, listErr := cluster.LoadKind(reqCtx, kind, namespace)
	if !m.isCurrent(gen) {
		return ViewData{}, context.Canceled
	}
	if listErr != nil {
		info := ErrorInfoFrom(listErr)
		data.Error = &info
		return data, nil
	}
	if len(items) > 200 {
		items = items[:200]
		truncated = true
	}
	data.Items = items
	data.Truncated = truncated
	return data, nil
}

// LoadRelatedPods returns Pods matching the selector for the selected
// namespace. It shares the bounded list and cancellation rules of ViewData.
func (m *Manager) LoadRelatedPods(ctx context.Context, namespace, labelSelector, fieldSelector string) ([]ResourceItem, bool, error) {
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return nil, false, context.Canceled
	}
	defer m.finishRequest(gen)
	cluster, err := m.loadCluster(reqCtx)
	if err != nil {
		return nil, false, err
	}
	defer cluster.Close()
	allNamespacesNodeQuery := namespace == NamespaceAll && strings.Contains(fieldSelector, "spec.nodeName=")
	if (namespace == "" || namespace == NamespaceAll) && !allNamespacesNodeQuery {
		namespace = m.queryNamespace()
		if namespace == "" {
			return nil, false, &Error{Kind: ErrUnsupported, Op: "list related pods", Message: "select a namespace before listing related pods"}
		}
	}
	items, truncated, listErr := cluster.LoadPodsWithSelectors(reqCtx, namespace, labelSelector, fieldSelector)
	if !m.isCurrent(gen) {
		return nil, false, context.Canceled
	}
	if listErr != nil {
		return nil, false, listErr
	}
	if len(items) > 200 {
		items = items[:200]
		truncated = true
	}
	return items, truncated, nil
}

func (m *Manager) Detail(ctx context.Context, kind, namespace, name string) (ResourceDetail, error) {
	if !ValidResourceKind(kind) {
		return ResourceDetail{}, &Error{Kind: ErrUnsupported, Op: "get resource", Message: "resource type is not supported"}
	}
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return ResourceDetail{}, context.Canceled
	}
	defer m.finishRequest(gen)
	cluster, err := m.loadCluster(reqCtx)
	if err != nil {
		return ResourceDetail{}, err
	}
	defer cluster.Close()
	if kind != KindNodes && namespace == NamespaceAll {
		namespace = m.queryNamespace()
		if namespace == "" {
			return ResourceDetail{}, &Error{Kind: ErrUnsupported, Op: "get resource", Name: name, Message: "select a namespace before opening resource details"}
		}
	}
	detail, err := cluster.Detail(reqCtx, kind, namespace, name)
	if err != nil {
		return ResourceDetail{}, err
	}
	if !m.isCurrent(gen) {
		return ResourceDetail{}, context.Canceled
	}
	return detail, nil
}

func (m *Manager) PodLogs(ctx context.Context, namespace, name, container string) (string, error) {
	if namespace == "" || namespace == NamespaceAll {
		namespace = m.queryNamespace()
		if namespace == "" {
			return "", &Error{Kind: ErrUnsupported, Op: "read pod logs", Name: name, Message: "select a namespace before reading pod logs"}
		}
	}
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return "", context.Canceled
	}
	defer m.finishRequest(gen)
	cluster, err := m.loadCluster(reqCtx)
	if err != nil {
		return "", err
	}
	defer cluster.Close()
	logs, err := cluster.PodLogs(reqCtx, namespace, name, container)
	if err != nil {
		return "", err
	}
	if !m.isCurrent(gen) {
		return "", context.Canceled
	}
	return logs, nil
}

func listPages[T any](ctx context.Context, fetch func(context.Context, metav1.ListOptions) ([]T, string, error)) ([]T, bool, error) {
	var out []T
	token := ""
	for page := 0; page < maxPages; page++ {
		if err := ctx.Err(); err != nil {
			return out, false, err
		}
		items, next, err := fetch(ctx, metav1.ListOptions{Limit: pageLimit, Continue: token})
		if err != nil {
			return out, false, err
		}
		out = append(out, items...)
		if len(out) > maxItems {
			out = out[:maxItems]
			return out, true, nil
		}
		if next == "" {
			return out, false, nil
		}
		token = next
	}
	return out, token != "", nil
}

func cleanSingleLine(value string, maxBytes int) string {
	value = strings.TrimSpace(value)
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "?")
	}
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	return truncateUTF8(value, maxBytes)
}

func cleanMultiline(value string, maxBytes int) string {
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "?")
	}
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	return truncateUTF8(strings.TrimSpace(value), maxBytes)
}

func truncateUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	if maxBytes <= len("…") {
		return value[:maxBytes]
	}
	cut := maxBytes - len("…")
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "…"
}

func containsString(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

var _ = errors.New
var _ = fmt.Sprintf
