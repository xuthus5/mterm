package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

// RemoteSource is the narrow read-only transport used to query Kubernetes
// resources through the live SSH session instead of the local machine.
type RemoteSource interface {
	Contexts(ctx context.Context) (contexts []string, current string, err error)
	List(ctx context.Context, contextName, namespace, kind string) (json.RawMessage, error)
	ListPods(ctx context.Context, contextName, namespace, labelSelector, fieldSelector string) (json.RawMessage, error)
	Get(ctx context.Context, contextName, namespace, kind, name string) (json.RawMessage, error)
	PodLogs(ctx context.Context, contextName, namespace, name, container string) (string, error)
	RelatedEvents(ctx context.Context, contextName, namespace, objectKind, objectName string) (json.RawMessage, error)
}

const kindNamespaces = "namespaces"

// RemoteManager mirrors Manager's selection and view semantics while sourcing
// all data from the SSH session that owns the plugin dock.
type RemoteManager struct {
	mu             sync.Mutex
	source         RemoteSource
	cfg            Config
	contexts       []string
	namespaces     []string
	contextsLoaded bool
	gen            uint64
	cancel         context.CancelFunc
	closed         bool
}

func NewRemoteManager(source RemoteSource) *RemoteManager {
	return &RemoteManager{source: source, cfg: DefaultConfig()}
}

func (m *RemoteManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		m.cancelActiveLocked()
	}
	m.mu.Unlock()
}

func (m *RemoteManager) Config() Config {
	if m == nil {
		return Config{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func (m *RemoteManager) Contexts() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.contexts...)
}

func (m *RemoteManager) Namespaces() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.namespaces...)
}

func (m *RemoteManager) SetRefreshInterval(seconds int) {
	if m == nil {
		return
	}
	if seconds < 5 {
		seconds = 5
	}
	if seconds > 120 {
		seconds = 120
	}
	m.mu.Lock()
	m.cfg.RefreshIntervalSeconds = seconds
	m.mu.Unlock()
}

func (m *RemoteManager) ensureContexts(ctx context.Context, reload bool) error {
	m.mu.Lock()
	if !reload && m.contextsLoaded && m.cfg.Context != "" {
		m.mu.Unlock()
		return nil
	}
	source := m.source
	m.mu.Unlock()
	if source == nil {
		return &Error{Kind: ErrSession, Op: "load contexts", Message: "remote Kubernetes source is unavailable"}
	}
	contexts, current, err := source.Contexts(ctx)
	if err != nil {
		return err
	}
	clean := make([]string, 0, len(contexts))
	seen := map[string]bool{}
	for _, name := range contexts {
		name = cleanSingleLine(name, 256)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		clean = append(clean, name)
	}
	sort.Strings(clean)
	if len(clean) == 0 {
		return &Error{Kind: ErrKubeconfig, Op: "load contexts", Message: "no Kubernetes context is configured in the remote session"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return context.Canceled
	}
	previous := m.cfg.Context
	selected := previous
	if selected == "" || !containsString(clean, selected) {
		if containsString(clean, current) {
			selected = current
		} else {
			selected = clean[0]
		}
	}
	m.contexts = clean
	m.contextsLoaded = true
	if selected != previous {
		m.namespaces = nil
		m.cfg.Namespace = ""
		m.cfg.ShowAllNamespaces = false
	}
	m.cfg.Context = selected
	return nil
}

func (m *RemoteManager) Reload(ctx context.Context) error {
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return context.Canceled
	}
	defer m.finishRequest(gen)
	if err := m.ensureContexts(reqCtx, true); err != nil {
		return err
	}
	if !m.isCurrent(gen) {
		return context.Canceled
	}
	return nil
}

func (m *RemoteManager) SwitchContext(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if err := m.ensureContexts(ctx, false); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !containsString(m.contexts, name) {
		return &Error{Kind: ErrContextNotFound, Op: "select context", Name: cleanSingleLine(name, 128), Message: "selected Kubernetes context does not exist in the remote session"}
	}
	if m.cfg.Context != name {
		m.cfg.Context = name
		m.namespaces = nil
		m.cfg.Namespace = ""
		m.cfg.ShowAllNamespaces = false
		m.cancelActiveLocked()
	}
	return nil
}

func (m *RemoteManager) SelectNamespace(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		name = NamespaceAll
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if name == NamespaceAll {
		m.cfg.ShowAllNamespaces = true
		m.cfg.Namespace = ""
		return nil
	}
	if len(m.namespaces) > 0 {
		if !containsString(m.namespaces, name) {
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

func (m *RemoteManager) beginRequest(ctx context.Context) (context.Context, uint64, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.source == nil {
		return nil, 0, false
	}
	if m.cancel != nil {
		m.cancel()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	m.cancel = cancel
	m.gen++
	return reqCtx, m.gen, true
}

func (m *RemoteManager) finishRequest(gen uint64) {
	m.mu.Lock()
	if m.gen == gen && m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.mu.Unlock()
}

func (m *RemoteManager) cancelActiveLocked() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.gen++
}

func (m *RemoteManager) isCurrent(gen uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && m.gen == gen
}

func (m *RemoteManager) refreshNamespaces(ctx context.Context, contextName string) ([]string, *ErrorInfo) {
	m.mu.Lock()
	source := m.source
	m.mu.Unlock()
	if source == nil {
		info := ErrorInfoFrom(&Error{Kind: ErrSession, Op: "list namespaces", Message: "remote Kubernetes source is unavailable"})
		return nil, &info
	}
	raw, err := source.List(ctx, contextName, "", kindNamespaces)
	if err != nil {
		m.mu.Lock()
		cached := append([]string(nil), m.namespaces...)
		m.mu.Unlock()
		info := ErrorInfoFrom(err)
		return cached, &info
	}
	items, err := decodeList[corev1.Namespace](raw)
	if err != nil {
		info := ErrorInfoFrom(&Error{Kind: ErrUnreachable, Op: "list namespaces", Message: "invalid namespace list from remote kubectl"})
		return nil, &info
	}
	namespaces := make([]string, 0, len(items))
	for i := range items {
		if name := cleanSingleLine(items[i].Name, 253); name != "" {
			namespaces = append(namespaces, name)
		}
	}
	sort.Strings(namespaces)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.Context != contextName {
		return namespaces, nil
	}
	m.namespaces = append([]string(nil), namespaces...)
	if m.cfg.ShowAllNamespaces || m.cfg.Namespace == NamespaceAll {
		return namespaces, nil
	}
	if m.cfg.Namespace == "" {
		selected := ""
		if containsString(namespaces, "default") {
			selected = "default"
		} else if len(namespaces) > 0 {
			selected = namespaces[0]
		}
		m.cfg.Namespace = selected
	} else if len(namespaces) > 0 && !containsString(namespaces, m.cfg.Namespace) {
		m.cfg.Namespace = ""
	}
	return namespaces, nil
}

func (m *RemoteManager) queryNamespaceLocked() string {
	if m.cfg.ShowAllNamespaces || m.cfg.Namespace == NamespaceAll {
		return ""
	}
	return m.cfg.Namespace
}

func (m *RemoteManager) ViewData(ctx context.Context, kind string) (ViewData, error) {
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return ViewData{}, context.Canceled
	}
	defer m.finishRequest(gen)
	if !ValidKind(kind) {
		kind = KindOverview
	}
	if err := m.ensureContexts(reqCtx, false); err != nil {
		if reqCtx.Err() != nil && !m.isCurrent(gen) {
			return ViewData{}, context.Canceled
		}
		return ViewData{}, err
	}
	m.mu.Lock()
	contextName := m.cfg.Context
	m.mu.Unlock()
	namespaces, nsErr := m.refreshNamespaces(reqCtx, contextName)
	if !m.isCurrent(gen) {
		return ViewData{}, context.Canceled
	}
	m.mu.Lock()
	if m.cfg.Context != contextName {
		m.mu.Unlock()
		return ViewData{}, context.Canceled
	}
	namespace := m.queryNamespaceLocked()
	data := ViewData{
		Contexts: append([]string(nil), m.contexts...), Context: contextName, Namespaces: namespaces,
		Namespace: namespace, ActiveKind: kind,
	}
	m.mu.Unlock()
	if data.Namespace == "" {
		data.Namespace = NamespaceAll
	}
	if nsErr != nil {
		data.NamespaceError = nsErr
	}
	if kind == KindOverview {
		overview := m.overview(reqCtx, contextName, namespace, namespaces, nsErr)
		if !m.isCurrent(gen) {
			return ViewData{}, context.Canceled
		}
		data.Overview = &overview
		return data, nil
	}
	source := m.source
	if source == nil {
		info := ErrorInfoFrom(&Error{Kind: ErrSession, Op: "list resources", Message: "remote Kubernetes source is unavailable"})
		data.Error = &info
		return data, nil
	}
	raw, err := source.List(reqCtx, contextName, namespace, kind)
	if err != nil {
		if !m.isCurrent(gen) {
			return ViewData{}, context.Canceled
		}
		info := ErrorInfoFrom(err)
		data.Error = &info
		return data, nil
	}
	if !m.isCurrent(gen) {
		return ViewData{}, context.Canceled
	}
	items, truncated, err := summarizeRemoteItems(kind, raw, time.Now())
	if err != nil {
		info := ErrorInfoFrom(err)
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

// LoadRelatedPods lists Pods matching a validated relation selector through
// the remote kubectl whitelist.
func (m *RemoteManager) LoadRelatedPods(ctx context.Context, namespace, labelSelector, fieldSelector string) ([]ResourceItem, bool, error) {
	if err := ValidatePodSelectors(labelSelector, fieldSelector); err != nil {
		return nil, false, &Error{Kind: ErrUnsupported, Op: "list related pods", Message: err.Error()}
	}
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return nil, false, context.Canceled
	}
	defer m.finishRequest(gen)
	if err := m.ensureContexts(reqCtx, false); err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	contextName := m.cfg.Context
	queryNamespace := m.queryNamespaceLocked()
	m.mu.Unlock()
	allNamespacesNodeQuery := namespace == NamespaceAll && strings.Contains(fieldSelector, "spec.nodeName=")
	if (namespace == "" || namespace == NamespaceAll) && !allNamespacesNodeQuery {
		namespace = queryNamespace
		if namespace == "" {
			return nil, false, &Error{Kind: ErrUnsupported, Op: "list related pods", Message: "select a namespace before listing related pods"}
		}
	}
	if namespace == NamespaceAll {
		namespace = ""
	}
	source := m.source
	if source == nil {
		return nil, false, &Error{Kind: ErrSession, Op: "list related pods", Message: "remote Kubernetes source is unavailable"}
	}
	raw, err := source.ListPods(reqCtx, contextName, namespace, labelSelector, fieldSelector)
	if err != nil {
		if !m.isCurrent(gen) {
			return nil, false, context.Canceled
		}
		return nil, false, err
	}
	if !m.isCurrent(gen) {
		return nil, false, context.Canceled
	}
	items, truncated, err := summarizeRemoteItems(KindPods, raw, time.Now())
	if err != nil {
		return nil, false, err
	}
	if len(items) > 200 {
		items = items[:200]
		truncated = true
	}
	return items, truncated, nil
}

func (m *RemoteManager) Detail(ctx context.Context, kind, namespace, name string) (ResourceDetail, error) {
	if !ValidResourceKind(kind) {
		return ResourceDetail{}, &Error{Kind: ErrUnsupported, Op: "get resource", Message: "resource type is not supported"}
	}
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return ResourceDetail{}, context.Canceled
	}
	defer m.finishRequest(gen)
	if err := m.ensureContexts(reqCtx, false); err != nil {
		return ResourceDetail{}, err
	}
	m.mu.Lock()
	contextName := m.cfg.Context
	queryNamespace := m.queryNamespaceLocked()
	m.mu.Unlock()
	if kind != KindNodes && (namespace == "" || namespace == NamespaceAll) {
		namespace = queryNamespace
		if namespace == "" {
			return ResourceDetail{}, &Error{Kind: ErrUnsupported, Op: "get resource", Name: name, Message: "select a namespace before opening resource details"}
		}
	}
	if kind == KindNodes {
		namespace = ""
	}
	raw, err := m.source.Get(reqCtx, contextName, namespace, kind, name)
	if err != nil {
		return ResourceDetail{}, err
	}
	if !m.isCurrent(gen) {
		return ResourceDetail{}, context.Canceled
	}
	detail, err := detailFromRaw(reqCtx, remoteEventSource{manager: m, contextName: contextName}, kind, namespace, name, raw)
	if err != nil {
		return ResourceDetail{}, err
	}
	if !m.isCurrent(gen) {
		return ResourceDetail{}, context.Canceled
	}
	return detail, nil
}

func (m *RemoteManager) PodLogs(ctx context.Context, namespace, name, container string) (string, error) {
	reqCtx, gen, ok := m.beginRequest(ctx)
	if !ok {
		return "", context.Canceled
	}
	defer m.finishRequest(gen)
	if err := m.ensureContexts(reqCtx, false); err != nil {
		return "", err
	}
	m.mu.Lock()
	contextName := m.cfg.Context
	queryNamespace := m.queryNamespaceLocked()
	m.mu.Unlock()
	if namespace == "" || namespace == NamespaceAll {
		namespace = queryNamespace
		if namespace == "" {
			return "", &Error{Kind: ErrUnsupported, Op: "read pod logs", Name: name, Message: "select a namespace before reading pod logs"}
		}
	}
	raw, err := m.source.Get(reqCtx, contextName, namespace, KindPods, name)
	if err != nil {
		return "", err
	}
	var pod corev1.Pod
	if err := json.Unmarshal(raw, &pod); err != nil {
		return "", &Error{Kind: ErrUnreachable, Op: "read pod logs", Namespace: namespace, Name: name, Message: "invalid pod response from remote kubectl"}
	}
	selected, ok := selectPodContainer(&pod, cleanSingleLine(container, 128))
	if !ok {
		return "", &Error{Kind: ErrNotFound, Op: "read pod logs", Namespace: namespace, Name: name, Message: "container not found in pod"}
	}
	logs, err := m.source.PodLogs(reqCtx, contextName, namespace, name, selected)
	if err != nil {
		return "", err
	}
	if !m.isCurrent(gen) {
		return "", context.Canceled
	}
	return BoundedLogs(logs), nil
}

type remoteEventSource struct {
	manager     *RemoteManager
	contextName string
}

func (s remoteEventSource) eventsForObject(ctx context.Context, kind, namespace, name string) ([]ResourceItem, bool) {
	if s.manager == nil || s.manager.source == nil || name == "" {
		return nil, false
	}
	raw, err := s.manager.source.RelatedEvents(ctx, s.contextName, namespace, kind, name)
	if err != nil {
		return nil, false
	}
	events, err := decodeList[corev1.Event](raw)
	if err != nil {
		return nil, false
	}
	sort.SliceStable(events, func(i, j int) bool { return eventTime(&events[i]).After(eventTime(&events[j])) })
	truncated := len(events) > MaxDetailEvents
	if truncated {
		events = events[:MaxDetailEvents]
	}
	items := make([]ResourceItem, 0, len(events))
	now := time.Now()
	for i := range events {
		items = append(items, eventItem(&events[i], now))
	}
	return items, truncated
}

func (m *RemoteManager) overview(ctx context.Context, contextName, namespace string, namespaces []string, nsErr *ErrorInfo) OverviewData {
	out := OverviewData{}
	now := time.Now()
	warn := func(err error) {
		if err != nil {
			out.Warnings = append(out.Warnings, ErrorInfoFrom(err))
		}
	}
	if nsErr != nil {
		out.Warnings = append(out.Warnings, *nsErr)
		out.Counts = append(out.Counts, OverviewCount{Label: "Namespaces", Value: "N/A"})
	} else {
		out.Counts = append(out.Counts, OverviewCount{Label: "Namespaces", Value: fmt.Sprintf("%d", len(namespaces))})
		out.Stats.NamespacesKnown = true
		out.Stats.Namespaces = len(namespaces)
	}
	source := m.source
	if source == nil {
		warn(&Error{Kind: ErrSession, Op: "open panel", Message: "remote Kubernetes source is unavailable"})
		out.Counts = append(out.Counts,
			OverviewCount{Label: "Nodes", Value: "N/A"},
			OverviewCount{Label: "Pods", Value: "N/A"},
			OverviewCount{Label: "Workloads", Value: "N/A"},
		)
		return out
	}

	nodesRaw, err := source.List(ctx, contextName, "", KindNodes)
	if err != nil {
		warn(err)
		out.Counts = append(out.Counts, OverviewCount{Label: "Nodes", Value: "N/A"})
	} else if nodes, decodeErr := decodeList[corev1.Node](nodesRaw); decodeErr != nil {
		warn(&Error{Kind: ErrUnreachable, Op: "list nodes", Message: "invalid node list from remote kubectl"})
		out.Counts = append(out.Counts, OverviewCount{Label: "Nodes", Value: "N/A"})
	} else {
		ready := 0
		for i := range nodes {
			if nodeReady(&nodes[i]) {
				ready++
			} else {
				out.Attention = append(out.Attention, nodeItem(&nodes[i], now))
			}
		}
		out.Counts = append(out.Counts, OverviewCount{Label: "Nodes", Value: fmt.Sprintf("%d ready / %d", ready, len(nodes))})
		out.Stats.NodesKnown = true
		out.Stats.NodesReady = ready
		out.Stats.NodesTotal = len(nodes)
	}

	podsRaw, err := source.List(ctx, contextName, namespace, KindPods)
	if err != nil {
		warn(err)
		out.Counts = append(out.Counts, OverviewCount{Label: "Pods", Value: "N/A"})
	} else if pods, decodeErr := decodeList[corev1.Pod](podsRaw); decodeErr != nil {
		warn(&Error{Kind: ErrUnreachable, Op: "list pods", Message: "invalid pod list from remote kubectl"})
		out.Counts = append(out.Counts, OverviewCount{Label: "Pods", Value: "N/A"})
	} else {
		running, abnormal := 0, 0
		healthyRunning, unhealthy := 0, 0
		for i := range pods {
			health, _, _, _ := podHealth(&pods[i])
			if pods[i].Status.Phase == corev1.PodRunning {
				running++
			} else if pods[i].Status.Phase != corev1.PodSucceeded {
				abnormal++
			}
			if pods[i].Status.Phase == corev1.PodSucceeded && health.Health == HealthHealthy {
				continue
			}
			if pods[i].Status.Phase == corev1.PodRunning && health.Health == HealthHealthy {
				healthyRunning++
			} else if health.Health != HealthHealthy {
				unhealthy++
			}
			if health.Severity > 0 {
				out.Attention = append(out.Attention, podItem(&pods[i], now))
			}
		}
		out.Counts = append(out.Counts, OverviewCount{Label: "Pods", Value: fmt.Sprintf("%d running / %d total", running, len(pods))})
		if abnormal > 0 {
			out.Counts = append(out.Counts, OverviewCount{Label: "Pods abnormal", Value: fmt.Sprintf("%d", abnormal)})
		}
		out.Stats.PodsKnown = true
		out.Stats.PodsRunning = healthyRunning
		out.Stats.PodsAbnormal = unhealthy
		out.Stats.PodsTotal = len(pods)
	}

	workloads := 0
	workloadOK := false
	for _, kind := range []string{KindDeployments, KindStatefulSets, KindDaemonSets, KindJobs, KindCronJobs} {
		if ctx.Err() != nil {
			break
		}
		raw, listErr := source.List(ctx, contextName, namespace, kind)
		if listErr != nil {
			warn(listErr)
			continue
		}
		items, decodeErr := decodeList[json.RawMessage](raw)
		if decodeErr != nil {
			warn(&Error{Kind: ErrUnreachable, Op: "list " + kind, Message: "invalid resource list from remote kubectl"})
			continue
		}
		workloads += len(items)
		workloadOK = true
	}
	if workloadOK {
		out.Counts = append(out.Counts, OverviewCount{Label: "Workloads", Value: fmt.Sprintf("%d", workloads)})
	} else {
		out.Counts = append(out.Counts, OverviewCount{Label: "Workloads", Value: "N/A"})
	}
	out.Stats.WorkloadsKnown = workloadOK
	out.Stats.Workloads = workloads

	if ctx.Err() != nil {
		return out
	}
	eventsRaw, err := source.List(ctx, contextName, namespace, KindEvents)
	if err != nil {
		warn(err)
	} else if events, decodeErr := decodeList[corev1.Event](eventsRaw); decodeErr != nil {
		warn(&Error{Kind: ErrUnreachable, Op: "list events", Message: "invalid event list from remote kubectl"})
	} else {
		out.Stats.EventsKnown = true
		for i := range events {
			if strings.EqualFold(events[i].Type, "Warning") {
				out.Stats.WarningEvents++
			}
		}
		sort.SliceStable(events, func(i, j int) bool {
			warningI := strings.EqualFold(events[i].Type, "Warning")
			warningJ := strings.EqualFold(events[j].Type, "Warning")
			if warningI != warningJ {
				return warningI
			}
			return eventTime(&events[i]).After(eventTime(&events[j]))
		})
		if len(events) > 20 {
			events = events[:20]
		}
		for i := range events {
			out.RecentEvents = append(out.RecentEvents, eventItem(&events[i], now))
		}
	}
	out.Attention = limitAttention(out.Attention)
	return out
}

func decodeList[T any](raw json.RawMessage) ([]T, error) {
	var envelope struct {
		Items json.RawMessage `json:"items"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &envelope) != nil {
		return nil, fmt.Errorf("invalid Kubernetes list response")
	}
	if envelope.Items == nil {
		return nil, fmt.Errorf("Kubernetes list response has no items")
	}
	var items []T
	if err := json.Unmarshal(envelope.Items, &items); err != nil {
		return nil, fmt.Errorf("invalid Kubernetes list items")
	}
	return items, nil
}

func summarizeRemoteItems(kind string, raw json.RawMessage, now time.Time) ([]ResourceItem, bool, error) {
	var out []ResourceItem
	truncated := false
	switch kind {
	case KindNodes:
		items, err := decodeList[corev1.Node](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list nodes", Message: err.Error()}
		}
		for i := range items {
			out = append(out, nodeItem(&items[i], now))
		}
	case KindDeployments:
		items, err := decodeList[appsv1.Deployment](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list deployments", Message: err.Error()}
		}
		for i := range items {
			out = append(out, deploymentItem(&items[i], now))
		}
	case KindStatefulSets:
		items, err := decodeList[appsv1.StatefulSet](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list statefulsets", Message: err.Error()}
		}
		for i := range items {
			out = append(out, statefulSetItem(&items[i], now))
		}
	case KindDaemonSets:
		items, err := decodeList[appsv1.DaemonSet](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list daemonsets", Message: err.Error()}
		}
		for i := range items {
			out = append(out, daemonSetItem(&items[i], now))
		}
	case KindJobs:
		items, err := decodeList[batchv1.Job](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list jobs", Message: err.Error()}
		}
		for i := range items {
			out = append(out, jobItem(&items[i], now))
		}
	case KindCronJobs:
		items, err := decodeList[batchv1.CronJob](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list cronjobs", Message: err.Error()}
		}
		for i := range items {
			out = append(out, cronJobItem(&items[i], now))
		}
	case KindPods:
		items, err := decodeList[corev1.Pod](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list pods", Message: err.Error()}
		}
		for i := range items {
			out = append(out, podItem(&items[i], now))
		}
	case KindServices:
		items, err := decodeList[corev1.Service](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list services", Message: err.Error()}
		}
		for i := range items {
			out = append(out, serviceItem(&items[i], now))
		}
	case KindIngresses:
		items, err := decodeList[networkingv1.Ingress](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list ingresses", Message: err.Error()}
		}
		for i := range items {
			out = append(out, ingressItem(&items[i], now))
		}
	case KindEvents:
		items, err := decodeList[corev1.Event](raw)
		if err != nil {
			return nil, false, &Error{Kind: ErrUnreachable, Op: "list events", Message: err.Error()}
		}
		sort.SliceStable(items, func(i, j int) bool { return eventTime(&items[i]).After(eventTime(&items[j])) })
		for i := range items {
			out = append(out, eventItem(&items[i], now))
		}
		if len(out) > maxItems {
			return out[:maxItems], true, nil
		}
		return out, false, nil
	default:
		return nil, false, &Error{Kind: ErrUnsupported, Op: "list resources", Message: "resource type is not supported"}
	}
	if len(out) > maxItems {
		out = out[:maxItems]
		truncated = true
	}
	return sortItems(out), truncated, nil
}

func detailFromRaw(ctx context.Context, es eventSource, kind, namespace, name string, raw json.RawMessage) (ResourceDetail, error) {
	switch kind {
	case KindNodes:
		var obj corev1.Node
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Name: name, Message: "invalid node response from remote kubectl"}
		}
		return nodeDetail(ctx, es, &obj)
	case KindDeployments:
		var obj appsv1.Deployment
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid deployment response from remote kubectl"}
		}
		return deploymentDetail(ctx, es, &obj)
	case KindStatefulSets:
		var obj appsv1.StatefulSet
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid statefulset response from remote kubectl"}
		}
		return statefulSetDetail(ctx, es, &obj)
	case KindDaemonSets:
		var obj appsv1.DaemonSet
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid daemonset response from remote kubectl"}
		}
		return daemonSetDetail(ctx, es, &obj)
	case KindJobs:
		var obj batchv1.Job
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid job response from remote kubectl"}
		}
		return jobDetail(ctx, es, &obj)
	case KindCronJobs:
		var obj batchv1.CronJob
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid cronjob response from remote kubectl"}
		}
		return cronJobDetail(ctx, es, &obj)
	case KindPods:
		var obj corev1.Pod
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid pod response from remote kubectl"}
		}
		return podDetail(ctx, es, &obj)
	case KindServices:
		var obj corev1.Service
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid service response from remote kubectl"}
		}
		return serviceDetail(ctx, es, &obj)
	case KindIngresses:
		var obj networkingv1.Ingress
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid ingress response from remote kubectl"}
		}
		return ingressDetail(ctx, es, &obj)
	case KindEvents:
		var obj corev1.Event
		if err := json.Unmarshal(raw, &obj); err != nil {
			return ResourceDetail{}, &Error{Kind: ErrUnreachable, Op: "get", Namespace: namespace, Name: name, Message: "invalid event response from remote kubectl"}
		}
		return eventDetail(&obj), nil
	default:
		return ResourceDetail{}, &Error{Kind: ErrUnsupported, Op: "get", Message: "resource type is not supported"}
	}
}
