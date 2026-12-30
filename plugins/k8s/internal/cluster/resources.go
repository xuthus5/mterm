package cluster

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
)

const (
	KindOverview        = "overview"
	KindNodes           = "nodes"
	KindDeployments     = "deployments"
	KindStatefulSets    = "statefulsets"
	KindDaemonSets      = "daemonsets"
	KindJobs            = "jobs"
	KindCronJobs        = "cronjobs"
	KindPods            = "pods"
	KindServices        = "services"
	KindIngresses       = "ingresses"
	KindEvents          = "events"
	MaxDetailLabels     = 32
	MaxDetailConditions = 16
	MaxDetailContainers = 32
	MaxDetailEvents     = 50
	MaxLogBytes         = 32 << 10
	MaxLogLines         = 100
)

type ResourceField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type ResourceItem struct {
	Kind       string             `json:"kind"`
	Namespace  string             `json:"namespace,omitempty"`
	Name       string             `json:"name"`
	Status     string             `json:"status,omitempty"`
	Subtitle   string             `json:"subtitle,omitempty"`
	Fields     []ResourceField    `json:"fields,omitempty"`
	Summary    []ResourceField    `json:"summary,omitempty"`
	Tone       string             `json:"tone,omitempty"`
	Health     string             `json:"health,omitempty"`
	Severity   int                `json:"severity,omitempty"`
	Age        string             `json:"age,omitempty"`
	AgeSeconds int64              `json:"ageSeconds,omitempty"`
	Restarts   int                `json:"restarts,omitempty"`
	Containers []ContainerSummary `json:"containers,omitempty"`
	Selector   map[string]string  `json:"selector,omitempty"`
	NodeName   string             `json:"nodeName,omitempty"`
	OwnerKind  string             `json:"ownerKind,omitempty"`
	OwnerName  string             `json:"ownerName,omitempty"`
}

type ContainerSummary struct {
	Name     string `json:"name"`
	Image    string `json:"image,omitempty"`
	Ready    bool   `json:"ready,omitempty"`
	Restarts int    `json:"restarts,omitempty"`
	State    string `json:"state,omitempty"`
	Tone     string `json:"tone,omitempty"`
}

type OverviewCount struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type OverviewData struct {
	Counts       []OverviewCount `json:"counts"`
	Stats        OverviewStats   `json:"stats"`
	Attention    []ResourceItem  `json:"attention,omitempty"`
	RecentEvents []ResourceItem  `json:"recentEvents,omitempty"`
	Warnings     []ErrorInfo     `json:"warnings,omitempty"`
}

type OverviewStats struct {
	NamespacesKnown bool `json:"namespacesKnown,omitempty"`
	Namespaces      int  `json:"namespaces,omitempty"`
	NodesKnown      bool `json:"nodesKnown,omitempty"`
	NodesReady      int  `json:"nodesReady,omitempty"`
	NodesTotal      int  `json:"nodesTotal,omitempty"`
	PodsKnown       bool `json:"podsKnown,omitempty"`
	PodsRunning     int  `json:"podsRunning,omitempty"`
	PodsTotal       int  `json:"podsTotal,omitempty"`
	PodsAbnormal    int  `json:"podsAbnormal,omitempty"`
	WorkloadsKnown  bool `json:"workloadsKnown,omitempty"`
	Workloads       int  `json:"workloads,omitempty"`
	EventsKnown     bool `json:"eventsKnown,omitempty"`
	WarningEvents   int  `json:"warningEvents,omitempty"`
}

type ResourceDetail struct {
	Kind             string             `json:"kind"`
	Namespace        string             `json:"namespace,omitempty"`
	Name             string             `json:"name"`
	Status           string             `json:"status,omitempty"`
	Tone             string             `json:"tone,omitempty"`
	Health           string             `json:"health,omitempty"`
	Severity         int                `json:"severity,omitempty"`
	Fields           []ResourceField    `json:"fields,omitempty"`
	Labels           []ResourceField    `json:"labels,omitempty"`
	Annotations      []ResourceField    `json:"annotations,omitempty"`
	Conditions       []ResourceField    `json:"conditions,omitempty"`
	Containers       []ResourceField    `json:"containers,omitempty"`
	ContainerItems   []ContainerSummary `json:"containerItems,omitempty"`
	Owners           []ResourceField    `json:"owners,omitempty"`
	Events           []ResourceItem     `json:"events,omitempty"`
	Truncated        bool               `json:"truncated,omitempty"`
	RelatedKind      string             `json:"relatedKind,omitempty"`
	RelatedName      string             `json:"relatedName,omitempty"`
	RelatedNamespace string             `json:"relatedNamespace,omitempty"`
}

type ViewData struct {
	Contexts       []string       `json:"contexts,omitempty"`
	Context        string         `json:"context,omitempty"`
	Namespaces     []string       `json:"namespaces,omitempty"`
	Namespace      string         `json:"namespace,omitempty"`
	ActiveKind     string         `json:"activeKind"`
	Items          []ResourceItem `json:"items,omitempty"`
	Truncated      bool           `json:"truncated,omitempty"`
	Overview       *OverviewData  `json:"overview,omitempty"`
	NamespaceError *ErrorInfo     `json:"namespaceError,omitempty"`
	Error          *ErrorInfo     `json:"error,omitempty"`
}

func ValidResourceKind(kind string) bool {
	switch kind {
	case KindNodes, KindDeployments, KindStatefulSets, KindDaemonSets, KindJobs, KindCronJobs,
		KindPods, KindServices, KindIngresses, KindEvents:
		return true
	default:
		return false
	}
}

func ValidKind(kind string) bool { return kind == KindOverview || ValidResourceKind(kind) }

func (c *Cluster) namespaceForList(namespace string) string {
	if namespace == NamespaceAll {
		return metav1.NamespaceAll
	}
	return namespace
}

func (c *Cluster) LoadKind(ctx context.Context, kind, namespace string) ([]ResourceItem, bool, error) {
	if c == nil || c.client == nil {
		return nil, false, &Error{Kind: ErrKubeconfig, Op: "list resources", Message: "Kubernetes client is not configured"}
	}
	ns := c.namespaceForList(namespace)
	switch kind {
	case KindNodes:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Node, string, error) {
			list, err := c.client.CoreV1().Nodes().List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list nodes", "", "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, nodeItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindDeployments:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			list, err := c.client.AppsV1().Deployments(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list deployments", displayNamespace(ns), "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, deploymentItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindStatefulSets:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
			list, err := c.client.AppsV1().StatefulSets(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list statefulsets", displayNamespace(ns), "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, statefulSetItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindDaemonSets:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
			list, err := c.client.AppsV1().DaemonSets(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list daemonsets", displayNamespace(ns), "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, daemonSetItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindJobs:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.Job, string, error) {
			list, err := c.client.BatchV1().Jobs(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list jobs", displayNamespace(ns), "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, jobItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindCronJobs:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.CronJob, string, error) {
			list, err := c.client.BatchV1().CronJobs(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list cronjobs", displayNamespace(ns), "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, cronJobItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindPods:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
			list, err := c.client.CoreV1().Pods(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list pods", displayNamespace(ns), "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, podItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindServices:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Service, string, error) {
			list, err := c.client.CoreV1().Services(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list services", displayNamespace(ns), "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, serviceItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindIngresses:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]networkingv1.Ingress, string, error) {
			list, err := c.client.NetworkingV1().Ingresses(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list ingresses", displayNamespace(ns), "")
		}
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, ingressItem(&items[i], time.Now()))
		}
		return sortItems(out), truncated, nil
	case KindEvents:
		items, truncated, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Event, string, error) {
			list, err := c.client.CoreV1().Events(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return list.Items, list.Continue, nil
		})
		if err != nil {
			return nil, false, classifyError(err, "list events", displayNamespace(ns), "")
		}
		sort.SliceStable(items, func(i, j int) bool { return eventTime(&items[i]).After(eventTime(&items[j])) })
		out := make([]ResourceItem, 0, len(items))
		for i := range items {
			out = append(out, eventItem(&items[i], time.Now()))
		}
		return out, truncated, nil
	default:
		return nil, false, &Error{Kind: ErrUnsupported, Op: "list resources", Message: "resource type is not supported"}
	}
}

// LoadPodsWithSelectors lists Pods matching a validated label/field selector.
// It is used by Pods drilldown from workloads, Services, and Nodes.
func (c *Cluster) LoadPodsWithSelectors(ctx context.Context, namespace, labelSelector, fieldSelector string) ([]ResourceItem, bool, error) {
	if c == nil || c.client == nil {
		return nil, false, &Error{Kind: ErrKubeconfig, Op: "list related pods", Message: "Kubernetes client is not configured"}
	}
	if err := ValidatePodSelectors(labelSelector, fieldSelector); err != nil {
		return nil, false, &Error{Kind: ErrUnsupported, Op: "list related pods", Message: err.Error()}
	}
	ns := c.namespaceForList(namespace)
	var pods []corev1.Pod
	token := ""
	truncated := false
	for page := 0; page < maxPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		list, err := c.client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
			Limit: pageLimit, Continue: token, LabelSelector: labelSelector, FieldSelector: fieldSelector,
		})
		if err != nil {
			return nil, false, classifyError(err, "list related pods", displayNamespace(ns), "")
		}
		pods = append(pods, list.Items...)
		if len(pods) > maxItems {
			pods = pods[:maxItems]
			truncated = true
			break
		}
		if list.Continue == "" {
			break
		}
		token = list.Continue
		if page == maxPages-1 {
			truncated = true
		}
	}
	now := time.Now()
	out := make([]ResourceItem, 0, len(pods))
	for i := range pods {
		if !podMatchesSelectors(&pods[i], labelSelector, fieldSelector) {
			continue
		}
		out = append(out, podItem(&pods[i], now))
	}
	return sortItems(out), truncated, nil
}

func (c *Cluster) Overview(ctx context.Context, namespace string) (OverviewData, error) {
	out := OverviewData{}
	ns := c.namespaceForList(namespace)
	now := time.Now()
	warn := func(err error) {
		if err != nil {
			out.Warnings = append(out.Warnings, ErrorInfoFrom(err))
		}
	}
	namespaces, err := c.Namespaces(ctx)
	if err != nil {
		warn(err)
		out.Counts = append(out.Counts, OverviewCount{Label: "Namespaces", Value: "N/A"})
	} else {
		out.Counts = append(out.Counts, OverviewCount{Label: "Namespaces", Value: strconv.Itoa(len(namespaces))})
		out.Stats.NamespacesKnown = true
		out.Stats.Namespaces = len(namespaces)
	}
	nodes, _, nodeErr := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Node, string, error) {
		list, err := c.client.CoreV1().Nodes().List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	})
	if nodeErr != nil {
		warn(classifyError(nodeErr, "list nodes", "", ""))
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
	pods, _, podErr := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Pod, string, error) {
		list, err := c.client.CoreV1().Pods(ns).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	})
	if podErr != nil {
		warn(classifyError(podErr, "list pods", displayNamespace(ns), ""))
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
			out.Counts = append(out.Counts, OverviewCount{Label: "Pods abnormal", Value: strconv.Itoa(abnormal)})
		}
		out.Stats.PodsKnown = true
		out.Stats.PodsRunning = healthyRunning
		out.Stats.PodsAbnormal = unhealthy
		out.Stats.PodsTotal = len(pods)
	}
	workloads := 0
	workloadOK := false
	if count, err := c.countDeployments(ctx, ns); err != nil {
		warn(classifyError(err, "list deployments", displayNamespace(ns), ""))
	} else {
		workloads += count
		workloadOK = true
	}
	if count, err := c.countStatefulSets(ctx, ns); err != nil {
		warn(classifyError(err, "list statefulsets", displayNamespace(ns), ""))
	} else {
		workloads += count
		workloadOK = true
	}
	if count, err := c.countDaemonSets(ctx, ns); err != nil {
		warn(classifyError(err, "list daemonsets", displayNamespace(ns), ""))
	} else {
		workloads += count
		workloadOK = true
	}
	if count, err := c.countJobs(ctx, ns); err != nil {
		warn(classifyError(err, "list jobs", displayNamespace(ns), ""))
	} else {
		workloads += count
		workloadOK = true
	}
	if count, err := c.countCronJobs(ctx, ns); err != nil {
		warn(classifyError(err, "list cronjobs", displayNamespace(ns), ""))
	} else {
		workloads += count
		workloadOK = true
	}
	if workloadOK {
		out.Counts = append(out.Counts, OverviewCount{Label: "Workloads", Value: strconv.Itoa(workloads)})
	} else {
		out.Counts = append(out.Counts, OverviewCount{Label: "Workloads", Value: "N/A"})
	}
	out.Stats.WorkloadsKnown = workloadOK
	out.Stats.Workloads = workloads
	events, _, eventErr := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]corev1.Event, string, error) {
		list, err := c.client.CoreV1().Events(ns).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	})
	if eventErr != nil {
		warn(classifyError(eventErr, "list events", displayNamespace(ns), ""))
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
	return out, nil
}

func (c *Cluster) countDeployments(ctx context.Context, ns string) (int, error) {
	items, _, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
		list, err := c.client.AppsV1().Deployments(ns).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	})
	return len(items), err
}

func (c *Cluster) countStatefulSets(ctx context.Context, ns string) (int, error) {
	items, _, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
		list, err := c.client.AppsV1().StatefulSets(ns).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	})
	return len(items), err
}

func (c *Cluster) countDaemonSets(ctx context.Context, ns string) (int, error) {
	items, _, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
		list, err := c.client.AppsV1().DaemonSets(ns).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	})
	return len(items), err
}

func (c *Cluster) countJobs(ctx context.Context, ns string) (int, error) {
	items, _, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.Job, string, error) {
		list, err := c.client.BatchV1().Jobs(ns).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	})
	return len(items), err
}

func (c *Cluster) countCronJobs(ctx context.Context, ns string) (int, error) {
	items, _, err := listPages(ctx, func(ctx context.Context, opts metav1.ListOptions) ([]batchv1.CronJob, string, error) {
		list, err := c.client.BatchV1().CronJobs(ns).List(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		return list.Items, list.Continue, nil
	})
	return len(items), err
}

func (c *Cluster) Detail(ctx context.Context, kind, namespace, name string) (ResourceDetail, error) {
	if c == nil || c.client == nil {
		return ResourceDetail{}, &Error{Kind: ErrKubeconfig, Op: "get", Message: "Kubernetes client is not configured"}
	}
	name = cleanSingleLine(name, 253)
	namespace = cleanSingleLine(namespace, 253)
	switch kind {
	case KindNodes:
		obj, err := c.client.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", "", name)
		}
		return nodeDetail(ctx, c, obj)
	case KindDeployments:
		obj, err := c.client.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return deploymentDetail(ctx, c, obj)
	case KindStatefulSets:
		obj, err := c.client.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return statefulSetDetail(ctx, c, obj)
	case KindDaemonSets:
		obj, err := c.client.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return daemonSetDetail(ctx, c, obj)
	case KindJobs:
		obj, err := c.client.BatchV1().Jobs(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return jobDetail(ctx, c, obj)
	case KindCronJobs:
		obj, err := c.client.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return cronJobDetail(ctx, c, obj)
	case KindPods:
		obj, err := c.client.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return podDetail(ctx, c, obj)
	case KindServices:
		obj, err := c.client.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return serviceDetail(ctx, c, obj)
	case KindIngresses:
		obj, err := c.client.NetworkingV1().Ingresses(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return ingressDetail(ctx, c, obj)
	case KindEvents:
		obj, err := c.client.CoreV1().Events(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return ResourceDetail{}, classifyError(err, "get", namespace, name)
		}
		return eventDetail(obj), nil
	default:
		return ResourceDetail{}, &Error{Kind: ErrUnsupported, Op: "get", Message: "resource type is not supported"}
	}
}

func (c *Cluster) PodLogs(ctx context.Context, namespace, name, container string) (string, error) {
	if c == nil || c.client == nil {
		return "", &Error{Kind: ErrKubeconfig, Op: "read pod logs", Message: "Kubernetes client is not configured"}
	}
	namespace = cleanSingleLine(namespace, 253)
	name = cleanSingleLine(name, 253)
	container = cleanSingleLine(container, 128)
	pod, err := c.client.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", classifyError(err, "read pod logs", namespace, name)
	}
	selected, ok := selectPodContainer(pod, container)
	if !ok {
		return "", &Error{Kind: ErrNotFound, Op: "read pod logs", Namespace: namespace, Name: name, Message: "container not found in pod"}
	}
	tail := int64(MaxLogLines)
	limit := int64(MaxLogBytes)
	options := &corev1.PodLogOptions{Container: selected, TailLines: &tail, LimitBytes: &limit}
	stream, err := c.client.CoreV1().Pods(namespace).GetLogs(name, options).Stream(ctx)
	if err != nil {
		return "", classifyError(err, "read pod logs", namespace, name)
	}
	defer stream.Close()
	raw, readErr := io.ReadAll(io.LimitReader(stream, MaxLogBytes+1))
	if readErr != nil {
		return "", classifyError(readErr, "read pod logs", namespace, name)
	}
	if len(raw) > MaxLogBytes {
		raw = raw[:MaxLogBytes]
	}
	return BoundedLogs(string(raw)), nil
}

// BoundedLogs redacts common secret patterns, removes control characters and
// keeps at most MaxLogLines lines / MaxLogBytes. Full logs are never persisted.
func BoundedLogs(text string) string {
	text = redactSensitive(text)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > MaxLogLines {
		lines = lines[len(lines)-MaxLogLines:]
	}
	out := strings.Join(lines, "\n")
	out = cleanMultiline(out, MaxLogBytes)
	return out
}

var (
	secretAssignment = regexp.MustCompile(`(?i)\b(password|passwd|passphrase|(?:access|refresh|id)[_-]?token|token|client[_-]?secret|secret|api[_-]?key|apikey|private[_-]?key|authorization|credentials?|cookie|session[_-]?id)\b\s*[:=]\s*("[^"]*"|'[^']*'|[^\s,;]+)`)
	authScheme       = regexp.MustCompile(`(?i)\b(authorization)\b\s*[:=]\s*(?:basic|bearer|digest|token)\s+[A-Za-z0-9._~+/=-]+`)
	bearerPattern    = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	privateKeyBlock  = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----`)
)

func redactSensitive(text string) string {
	text = privateKeyBlock.ReplaceAllString(text, "[REDACTED PRIVATE KEY]")
	text = authScheme.ReplaceAllString(text, "Authorization=[REDACTED]")
	text = bearerPattern.ReplaceAllString(text, "Bearer [REDACTED]")
	text = secretAssignment.ReplaceAllString(text, "$1=[REDACTED]")
	return text
}

func safeFields(values map[string]string, max int, maxValueBytes int) ([]ResourceField, bool) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	truncated := false
	if len(keys) > max {
		keys = keys[:max]
		truncated = true
	}
	out := make([]ResourceField, 0, len(keys))
	for _, key := range keys {
		cleanKey := cleanSingleLine(key, 160)
		value := values[key]
		if sensitiveKey(cleanKey) {
			value = "[REDACTED]"
		} else {
			value = cleanSingleLine(redactSensitive(value), maxValueBytes)
		}
		out = append(out, ResourceField{Label: cleanKey, Value: value})
	}
	return out, truncated
}

func sensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	for _, token := range []string{"password", "passwd", "secret", "token", "credential", "private", "client-key", "client_key", "certificate", "authorization", "auth"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func labelsSummary(labels map[string]string) string {
	fields, _ := safeFields(labels, 3, 80)
	parts := make([]string, 0, len(fields))
	for _, field := range fields {
		parts = append(parts, field.Label+"="+field.Value)
	}
	return strings.Join(parts, ", ")
}

func sortItems(items []ResourceItem) []ResourceItem {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		return items[i].Name < items[j].Name
	})
	return items
}

func displayNamespace(ns string) string {
	if ns == "" {
		return NamespaceAll
	}
	return ns
}

func formatAge(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	delta := now.Sub(t)
	if delta < 0 {
		delta = 0
	}
	switch {
	case delta >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(delta/(24*time.Hour)))
	case delta >= time.Hour:
		return fmt.Sprintf("%dh", int(delta/time.Hour))
	case delta >= time.Minute:
		return fmt.Sprintf("%dm", int(delta/time.Minute))
	default:
		return fmt.Sprintf("%ds", int(delta/time.Second))
	}
}

func formatQuantityBytes(q interface{ Value() int64 }) string {
	value := q.Value()
	if value <= 0 {
		return "0.0 KiB"
	}
	const kib, mib, gib = 1024, 1024 * 1024, 1024 * 1024 * 1024
	switch {
	case value < mib:
		return fmt.Sprintf("%.1f KiB", float64(value)/kib)
	case value < gib:
		return fmt.Sprintf("%.1f MiB", float64(value)/mib)
	default:
		return fmt.Sprintf("%.1f GiB", float64(value)/gib)
	}
}

func imageSummary(containers []corev1.Container) string {
	if len(containers) == 0 {
		return "-"
	}
	limit := min(len(containers), 4)
	parts := make([]string, 0, limit)
	for _, container := range containers[:limit] {
		parts = append(parts, cleanSingleLine(container.Name+":"+container.Image, 120))
	}
	if len(containers) > limit {
		parts = append(parts, fmt.Sprintf("+%d", len(containers)-limit))
	}
	return strings.Join(parts, ", ")
}

func containerFields(containers []corev1.Container, statuses []corev1.ContainerStatus) ([]ResourceField, bool) {
	truncated := false
	if len(containers) > MaxDetailContainers {
		containers = containers[:MaxDetailContainers]
		truncated = true
	}
	out := make([]ResourceField, 0, len(containers))
	statusByName := map[string]corev1.ContainerStatus{}
	for _, status := range statuses {
		statusByName[status.Name] = status
	}
	for _, container := range containers {
		status := statusByName[container.Name]
		value := "image=" + cleanSingleLine(container.Image, 180)
		if status.Name != "" {
			value += fmt.Sprintf(" ready=%t restarts=%d", status.Ready, status.RestartCount)
		}
		out = append(out, ResourceField{Label: cleanSingleLine(container.Name, 80), Value: value})
	}
	return out, truncated
}

func objectMetaFields(meta metav1.ObjectMeta, now time.Time) []ResourceField {
	return []ResourceField{
		{Label: "Namespace", Value: displayNamespace(meta.Namespace)},
		{Label: "Created", Value: formatAge(meta.CreationTimestamp.Time, now)},
		{Label: "UID", Value: cleanSingleLine(string(meta.UID), 64)},
		{Label: "Resource version", Value: cleanSingleLine(meta.ResourceVersion, 64)},
	}
}

func ownerFields(owners []metav1.OwnerReference) ([]ResourceField, bool) {
	truncated := len(owners) > 16
	if truncated {
		owners = owners[:16]
	}
	out := make([]ResourceField, 0, len(owners))
	for _, owner := range owners {
		out = append(out, ResourceField{Label: cleanSingleLine(owner.Kind, 64), Value: cleanSingleLine(owner.Name, 160)})
	}
	return out, truncated
}

func eventTime(event *corev1.Event) time.Time {
	if !event.LastTimestamp.IsZero() {
		return event.LastTimestamp.Time
	}
	if !event.EventTime.IsZero() {
		return event.EventTime.Time
	}
	if !event.CreationTimestamp.IsZero() {
		return event.CreationTimestamp.Time
	}
	return time.Time{}
}

func eventItem(event *corev1.Event, now time.Time) ResourceItem {
	object := cleanSingleLine(event.InvolvedObject.Kind, 48)
	if event.InvolvedObject.Name != "" {
		object += "/" + cleanSingleLine(event.InvolvedObject.Name, 120)
	}
	when := eventTime(event)
	age, ageSeconds := ageInfo(when, now)
	message := cleanSingleLine(redactSensitive(event.Message), 240)
	subtitle := object
	if age != "" && age != "-" {
		if subtitle != "" {
			subtitle += " · " + age
		} else {
			subtitle = age
		}
	}
	eventType := cleanSingleLine(event.Type, 24)
	if eventType == "" {
		eventType = "Normal"
	}
	health := infoState(eventType, ToneAccent)
	if strings.EqualFold(eventType, "Warning") {
		health = warningState(eventType)
	}
	return ResourceItem{
		Kind: KindEvents, Namespace: cleanSingleLine(event.Namespace, 253), Name: cleanSingleLine(event.Name, 253),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Subtitle: subtitle,
		Summary: []ResourceField{
			{Label: "Object", Value: object},
			{Label: "Reason", Value: cleanSingleLine(event.Reason, 80)},
			{Label: "Age", Value: age},
		},
		Fields: []ResourceField{{Label: "Reason", Value: cleanSingleLine(event.Reason, 80)}, {Label: "Time", Value: formatAge(when, now)}, {Label: "Message", Value: message}},
	}
}

func nodeReady(node *corev1.Node) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func nodeRoles(node *corev1.Node) string {
	roles := make([]string, 0, 2)
	for key := range node.Labels {
		const prefix = "node-role.kubernetes.io/"
		if strings.HasPrefix(key, prefix) && len(key) > len(prefix) {
			roles = append(roles, key[len(prefix):])
		}
	}
	sort.Strings(roles)
	if len(roles) == 0 {
		return "worker"
	}
	return strings.Join(roles, ",")
}

func nodeItem(node *corev1.Node, now time.Time) ResourceItem {
	health := nodeHealth(node)
	age, ageSeconds := ageInfo(node.CreationTimestamp.Time, now)
	memory := cleanSingleLine(node.Status.Capacity.Memory().String(), 32)
	cpu := cleanSingleLine(node.Status.Capacity.Cpu().String(), 32)
	roles := nodeRoles(node)
	kubelet := cleanSingleLine(node.Status.NodeInfo.KubeletVersion, 64)
	subtitle := kubelet
	if subtitle == "" {
		subtitle = "-"
	}
	return ResourceItem{
		Kind: KindNodes, Name: cleanSingleLine(node.Name, 253), Status: health.Status,
		Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds,
		Subtitle: subtitle,
		Summary: []ResourceField{
			{Label: "Roles", Value: roles},
			{Label: "Capacity", Value: cpu + " CPU · " + memory},
			{Label: "Kubelet", Value: kubelet},
		},
		Fields: []ResourceField{
			{Label: "Roles", Value: roles}, {Label: "CPU", Value: cpu}, {Label: "Memory", Value: memory},
			{Label: "OS", Value: cleanSingleLine(node.Status.NodeInfo.OperatingSystem, 32) + "/" + cleanSingleLine(node.Status.NodeInfo.Architecture, 32)},
			{Label: "Labels", Value: labelsSummary(node.Labels)},
		},
	}
}

func deploymentItem(obj *appsv1.Deployment, now time.Time) ResourceItem {
	health, ready, desired := deploymentHealth(obj)
	age, ageSeconds := ageInfo(obj.CreationTimestamp.Time, now)
	ownerKind, ownerName := primaryOwner(obj.OwnerReferences)
	return ResourceItem{Kind: KindDeployments, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Subtitle: age,
		Summary: []ResourceField{
			{Label: "Ready", Value: fmt.Sprintf("%d/%d", ready, desired)},
			{Label: "Available", Value: strconv.Itoa(int(obj.Status.AvailableReplicas))},
			{Label: "Age", Value: age},
		},
		Selector:  matchLabels(obj.Spec.Selector),
		OwnerKind: ownerKind, OwnerName: ownerName,
		Fields: []ResourceField{{Label: "Images", Value: imageSummary(obj.Spec.Template.Spec.Containers)}, {Label: "Available", Value: strconv.Itoa(int(obj.Status.AvailableReplicas))}, {Label: "Labels", Value: labelsSummary(obj.Labels)}}}
}

func statefulSetItem(obj *appsv1.StatefulSet, now time.Time) ResourceItem {
	health, ready, desired := statefulSetHealth(obj)
	age, ageSeconds := ageInfo(obj.CreationTimestamp.Time, now)
	ownerKind, ownerName := primaryOwner(obj.OwnerReferences)
	return ResourceItem{Kind: KindStatefulSets, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Subtitle: age,
		Summary: []ResourceField{
			{Label: "Ready", Value: fmt.Sprintf("%d/%d", ready, desired)},
			{Label: "Service", Value: cleanSingleLine(obj.Spec.ServiceName, 120)},
			{Label: "Age", Value: age},
		},
		Selector:  matchLabels(obj.Spec.Selector),
		OwnerKind: ownerKind, OwnerName: ownerName,
		Fields: []ResourceField{{Label: "Images", Value: imageSummary(obj.Spec.Template.Spec.Containers)}, {Label: "Service", Value: cleanSingleLine(obj.Spec.ServiceName, 120)}}}
}

func daemonSetItem(obj *appsv1.DaemonSet, now time.Time) ResourceItem {
	health, ready, desired := daemonSetHealth(obj)
	age, ageSeconds := ageInfo(obj.CreationTimestamp.Time, now)
	ownerKind, ownerName := primaryOwner(obj.OwnerReferences)
	return ResourceItem{Kind: KindDaemonSets, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Subtitle: age,
		Summary: []ResourceField{
			{Label: "Ready", Value: fmt.Sprintf("%d/%d", ready, desired)},
			{Label: "Available", Value: strconv.Itoa(int(obj.Status.NumberAvailable))},
			{Label: "Age", Value: age},
		},
		Selector:  matchLabels(obj.Spec.Selector),
		OwnerKind: ownerKind, OwnerName: ownerName,
		Fields: []ResourceField{{Label: "Images", Value: imageSummary(obj.Spec.Template.Spec.Containers)}, {Label: "Available", Value: strconv.Itoa(int(obj.Status.NumberAvailable))}}}
}

func jobItem(obj *batchv1.Job, now time.Time) ResourceItem {
	health, succeeded, desired := jobHealth(obj)
	age, ageSeconds := ageInfo(obj.CreationTimestamp.Time, now)
	ownerKind, ownerName := primaryOwner(obj.OwnerReferences)
	return ResourceItem{Kind: KindJobs, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Subtitle: age,
		Summary: []ResourceField{
			{Label: "Succeeded", Value: fmt.Sprintf("%d/%d", succeeded, desired)},
			{Label: "Failed", Value: strconv.Itoa(int(obj.Status.Failed))},
			{Label: "Age", Value: age},
		},
		Selector:  matchLabels(obj.Spec.Selector),
		OwnerKind: ownerKind, OwnerName: ownerName,
		Fields: []ResourceField{{Label: "Failed", Value: strconv.Itoa(int(obj.Status.Failed))}, {Label: "Images", Value: imageSummary(obj.Spec.Template.Spec.Containers)}}}
}

func cronJobItem(obj *batchv1.CronJob, now time.Time) ResourceItem {
	health := cronJobHealth(obj)
	age, ageSeconds := ageInfo(obj.CreationTimestamp.Time, now)
	ownerKind, ownerName := primaryOwner(obj.OwnerReferences)
	last := "-"
	if obj.Status.LastScheduleTime != nil {
		last = formatAge(obj.Status.LastScheduleTime.Time, now)
	}
	schedule := cleanSingleLine(obj.Spec.Schedule, 80)
	return ResourceItem{Kind: KindCronJobs, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Subtitle: schedule + " · last " + last,
		Summary: []ResourceField{
			{Label: "Schedule", Value: schedule},
			{Label: "Active", Value: strconv.Itoa(len(obj.Status.Active))},
			{Label: "Last", Value: last},
		},
		OwnerKind: ownerKind, OwnerName: ownerName,
		Fields: []ResourceField{{Label: "Schedule", Value: cleanSingleLine(obj.Spec.Schedule, 80)}, {Label: "Active", Value: strconv.Itoa(len(obj.Status.Active))}, {Label: "Images", Value: imageSummary(obj.Spec.JobTemplate.Spec.Template.Spec.Containers)}}}
}

func podItem(obj *corev1.Pod, now time.Time) ResourceItem {
	health, ready, total, restarts := podHealth(obj)
	age, ageSeconds := ageInfo(obj.CreationTimestamp.Time, now)
	ownerKind, ownerName := primaryOwner(obj.OwnerReferences)
	nodeName := cleanSingleLine(obj.Spec.NodeName, 120)
	subtitleParts := make([]string, 0, 2)
	if nodeName != "" {
		subtitleParts = append(subtitleParts, nodeName)
	}
	if age != "" && age != "-" {
		subtitleParts = append(subtitleParts, age)
	}
	subtitle := strings.Join(subtitleParts, " · ")
	if subtitle == "" {
		subtitle = "-"
	}
	return ResourceItem{Kind: KindPods, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Restarts: restarts, Containers: podContainerSummaries(obj), NodeName: nodeName,
		OwnerKind: ownerKind, OwnerName: ownerName,
		Subtitle: subtitle,
		Summary: []ResourceField{
			{Label: "Ready", Value: fmt.Sprintf("%d/%d", ready, total)},
			{Label: "Restarts", Value: strconv.Itoa(restarts)},
			{Label: "Node", Value: nodeName},
		},
		Fields: []ResourceField{{Label: "Restarts", Value: strconv.Itoa(restarts)}, {Label: "Node", Value: nodeName}, {Label: "Labels", Value: labelsSummary(obj.Labels)}}}
}

func podReadyCounts(obj *corev1.Pod) (ready, total, restarts int) {
	total = len(obj.Spec.Containers)
	for _, status := range obj.Status.ContainerStatuses {
		if status.Ready {
			ready++
		}
		restarts += int(status.RestartCount)
	}
	return
}

func serviceItem(obj *corev1.Service, now time.Time) ResourceItem {
	ips := []string{}
	if obj.Spec.ClusterIP != "" && obj.Spec.ClusterIP != "None" {
		ips = append(ips, obj.Spec.ClusterIP)
	}
	ips = append(ips, obj.Spec.ExternalIPs...)
	ports := make([]string, 0, len(obj.Spec.Ports))
	for _, port := range obj.Spec.Ports {
		ports = append(ports, fmt.Sprintf("%s:%d/%s", cleanSingleLine(string(port.Protocol), 8), port.Port, cleanSingleLine(port.Name, 32)))
	}
	status := string(obj.Spec.Type)
	if status == "" {
		status = "ClusterIP"
	}
	health := infoState(status, ToneAccent)
	age, ageSeconds := ageInfo(obj.CreationTimestamp.Time, now)
	ipSummary := strings.Join(ips, ",")
	if ipSummary == "" {
		ipSummary = "-"
	}
	return ResourceItem{Kind: KindServices, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Subtitle: strings.Join(ips, ","),
		Summary: []ResourceField{
			{Label: "Cluster IP", Value: ipSummary},
			{Label: "Ports", Value: strings.Join(ports, ", ")},
			{Label: "Age", Value: age},
		},
		Selector: selectorMap(obj.Spec.Selector),
		Fields:   []ResourceField{{Label: "Ports", Value: strings.Join(ports, ", ")}, {Label: "Selector", Value: labelsSummary(obj.Spec.Selector)}}}
}

func ingressItem(obj *networkingv1.Ingress, now time.Time) ResourceItem {
	hosts := make([]string, 0, len(obj.Spec.Rules))
	for _, rule := range obj.Spec.Rules {
		hosts = append(hosts, cleanSingleLine(rule.Host, 160))
	}
	if len(hosts) == 0 {
		for _, tls := range obj.Spec.TLS {
			if len(tls.Hosts) > 0 {
				hosts = append(hosts, cleanSingleLine(tls.Hosts[0], 160))
			}
		}
	}
	health := infoState("Ingress", ToneAccent)
	age, ageSeconds := ageInfo(obj.CreationTimestamp.Time, now)
	hostsSummary := strings.Join(hosts, ", ")
	if hostsSummary == "" {
		hostsSummary = "-"
	}
	return ResourceItem{Kind: KindIngresses, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Age: age, AgeSeconds: ageSeconds, Subtitle: strings.Join(hosts, ", "),
		Summary: []ResourceField{
			{Label: "Hosts", Value: hostsSummary},
			{Label: "Class", Value: ingressClassName(obj)},
			{Label: "Age", Value: age},
		},
		Fields: []ResourceField{{Label: "Hosts", Value: strings.Join(hosts, ", ")}, {Label: "Class", Value: ingressClassName(obj)}}}
}

func ingressClassName(obj *networkingv1.Ingress) string {
	if obj.Spec.IngressClassName != nil {
		return cleanSingleLine(*obj.Spec.IngressClassName, 80)
	}
	return "-"
}

func sanitizeName(value string) string  { return cleanSingleLine(value, 253) }
func sanitizeNamespace(v string) string { return cleanSingleLine(v, 253) }

type conditionValue struct {
	Type, Status, Reason, Message string
	LastTransition                time.Time
}

func conditionRows(conditions []conditionValue) ([]ResourceField, bool) {
	truncated := len(conditions) > MaxDetailConditions
	if truncated {
		conditions = conditions[:MaxDetailConditions]
	}
	out := make([]ResourceField, 0, len(conditions))
	for _, condition := range conditions {
		value := cleanSingleLine(condition.Status+" "+condition.Reason+" "+condition.Message, 240)
		out = append(out, ResourceField{Label: cleanSingleLine(condition.Type, 80), Value: value})
	}
	return out, truncated
}

func deploymentConditions(in []appsv1.DeploymentCondition) []conditionValue {
	out := make([]conditionValue, 0, len(in))
	for _, c := range in {
		out = append(out, conditionValue{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason, Message: c.Message, LastTransition: c.LastTransitionTime.Time})
	}
	return out
}

func statefulSetConditions(in []appsv1.StatefulSetCondition) []conditionValue {
	out := make([]conditionValue, 0, len(in))
	for _, c := range in {
		out = append(out, conditionValue{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason, Message: c.Message, LastTransition: c.LastTransitionTime.Time})
	}
	return out
}

func daemonSetConditions(in []appsv1.DaemonSetCondition) []conditionValue {
	out := make([]conditionValue, 0, len(in))
	for _, c := range in {
		out = append(out, conditionValue{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason, Message: c.Message, LastTransition: c.LastTransitionTime.Time})
	}
	return out
}

func jobConditions(in []batchv1.JobCondition) []conditionValue {
	out := make([]conditionValue, 0, len(in))
	for _, c := range in {
		out = append(out, conditionValue{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason, Message: c.Message, LastTransition: c.LastTransitionTime.Time})
	}
	return out
}

func nodeConditionFields(conditions []corev1.NodeCondition, now time.Time) ([]ResourceField, bool) {
	truncated := len(conditions) > MaxDetailConditions
	if truncated {
		conditions = conditions[:MaxDetailConditions]
	}
	out := make([]ResourceField, 0, len(conditions))
	for _, condition := range conditions {
		value := fmt.Sprintf("%s %s (%s)", condition.Status, cleanSingleLine(condition.Reason, 80), formatAge(condition.LastTransitionTime.Time, now))
		out = append(out, ResourceField{Label: cleanSingleLine(string(condition.Type), 80), Value: value})
	}
	return out, truncated
}

func podConditionFields(conditions []corev1.PodCondition) ([]ResourceField, bool) {
	truncated := len(conditions) > MaxDetailConditions
	if truncated {
		conditions = conditions[:MaxDetailConditions]
	}
	out := make([]ResourceField, 0, len(conditions))
	for _, condition := range conditions {
		out = append(out, ResourceField{Label: cleanSingleLine(string(condition.Type), 80), Value: cleanSingleLine(string(condition.Status)+" "+condition.Reason, 200)})
	}
	return out, truncated
}

func (c *Cluster) eventsForObject(ctx context.Context, kind, namespace, name string) ([]ResourceItem, bool) {
	if name == "" {
		return nil, false
	}
	selector := fields.OneTermEqualSelector("involvedObject.name", name)
	if kind != "" {
		selector = fields.AndSelectors(selector, fields.OneTermEqualSelector("involvedObject.kind", kind))
	}
	list, err := c.client.CoreV1().Events(c.namespaceForList(namespace)).List(ctx, metav1.ListOptions{
		Limit: MaxDetailEvents, FieldSelector: selector.String(),
	})
	if err != nil {
		return nil, false
	}
	events := make([]corev1.Event, 0, len(list.Items))
	for i := range list.Items {
		event := &list.Items[i]
		if event.InvolvedObject.Name != name || (kind != "" && event.InvolvedObject.Kind != kind) {
			continue
		}
		events = append(events, *event)
	}
	sort.SliceStable(events, func(i, j int) bool { return eventTime(&events[i]).After(eventTime(&events[j])) })
	truncated := list.Continue != "" || len(events) > MaxDetailEvents
	if len(events) > MaxDetailEvents {
		events = events[:MaxDetailEvents]
	}
	items := make([]ResourceItem, 0, len(events))
	for i := range events {
		items = append(items, eventItem(&events[i], time.Now()))
	}
	return items, truncated
}

type eventSource interface {
	eventsForObject(ctx context.Context, kind, namespace, name string) ([]ResourceItem, bool)
}

func nodeDetail(ctx context.Context, c eventSource, obj *corev1.Node) (ResourceDetail, error) {
	health := nodeHealth(obj)
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	conditions, t3 := nodeConditionFields(obj.Status.Conditions, time.Now())
	events, t4 := c.eventsForObject(ctx, "Node", "", obj.Name)
	return ResourceDetail{
		Kind: KindNodes, Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()),
			ResourceField{Label: "Roles", Value: nodeRoles(obj)},
			ResourceField{Label: "Version", Value: cleanSingleLine(obj.Status.NodeInfo.KubeletVersion, 64)},
			ResourceField{Label: "OS image", Value: cleanSingleLine(obj.Status.NodeInfo.OSImage, 160)},
			ResourceField{Label: "Container runtime", Value: cleanSingleLine(obj.Status.NodeInfo.ContainerRuntimeVersion, 120)},
			ResourceField{Label: "CPU capacity", Value: cleanSingleLine(obj.Status.Capacity.Cpu().String(), 32)},
			ResourceField{Label: "Memory capacity", Value: formatQuantityBytes(obj.Status.Capacity.Memory())},
		),
		Labels: labels, Annotations: annotations, Conditions: conditions, Events: events, Truncated: t1 || t2 || t3 || t4,
	}, nil
}

func deploymentDetail(ctx context.Context, c eventSource, obj *appsv1.Deployment) (ResourceDetail, error) {
	health, _, _ := deploymentHealth(obj)
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	conditions, t3 := conditionRows(deploymentConditions(obj.Status.Conditions))
	containers, t4 := containerFields(obj.Spec.Template.Spec.Containers, nil)
	owners, t5 := ownerFields(obj.OwnerReferences)
	events, t6 := c.eventsForObject(ctx, "Deployment", obj.Namespace, obj.Name)
	desired := int32(1)
	if obj.Spec.Replicas != nil {
		desired = *obj.Spec.Replicas
	}
	return ResourceDetail{Kind: KindDeployments, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()), ResourceField{Label: "Replicas", Value: fmt.Sprintf("%d ready / %d desired", obj.Status.ReadyReplicas, desired)}),
		Labels: labels, Annotations: annotations, Conditions: conditions, Containers: containers, ContainerItems: specContainerSummaries(obj.Spec.Template.Spec.Containers), Owners: owners, Events: events,
		Truncated: t1 || t2 || t3 || t4 || t5 || t6}, nil
}

func statefulSetDetail(ctx context.Context, c eventSource, obj *appsv1.StatefulSet) (ResourceDetail, error) {
	health, _, _ := statefulSetHealth(obj)
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	conditions, t3 := conditionRows(statefulSetConditions(obj.Status.Conditions))
	containers, t4 := containerFields(obj.Spec.Template.Spec.Containers, nil)
	owners, t5 := ownerFields(obj.OwnerReferences)
	events, t6 := c.eventsForObject(ctx, "StatefulSet", obj.Namespace, obj.Name)
	return ResourceDetail{Kind: KindStatefulSets, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()), ResourceField{Label: "Service", Value: cleanSingleLine(obj.Spec.ServiceName, 120)}),
		Labels: labels, Annotations: annotations, Conditions: conditions, Containers: containers, ContainerItems: specContainerSummaries(obj.Spec.Template.Spec.Containers), Owners: owners, Events: events,
		Truncated: t1 || t2 || t3 || t4 || t5 || t6}, nil
}

func daemonSetDetail(ctx context.Context, c eventSource, obj *appsv1.DaemonSet) (ResourceDetail, error) {
	health, _, _ := daemonSetHealth(obj)
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	conditions, t3 := conditionRows(daemonSetConditions(obj.Status.Conditions))
	containers, t4 := containerFields(obj.Spec.Template.Spec.Containers, nil)
	owners, t5 := ownerFields(obj.OwnerReferences)
	events, t6 := c.eventsForObject(ctx, "DaemonSet", obj.Namespace, obj.Name)
	return ResourceDetail{Kind: KindDaemonSets, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: objectMetaFields(obj.ObjectMeta, time.Now()), Labels: labels, Annotations: annotations, Conditions: conditions,
		Containers: containers, ContainerItems: specContainerSummaries(obj.Spec.Template.Spec.Containers), Owners: owners, Events: events, Truncated: t1 || t2 || t3 || t4 || t5 || t6}, nil
}

func jobDetail(ctx context.Context, c eventSource, obj *batchv1.Job) (ResourceDetail, error) {
	health, _, _ := jobHealth(obj)
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	conditions, t3 := conditionRows(jobConditions(obj.Status.Conditions))
	containers, t4 := containerFields(obj.Spec.Template.Spec.Containers, nil)
	owners, t5 := ownerFields(obj.OwnerReferences)
	events, t6 := c.eventsForObject(ctx, "Job", obj.Namespace, obj.Name)
	return ResourceDetail{Kind: KindJobs, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()), ResourceField{Label: "Succeeded", Value: strconv.Itoa(int(obj.Status.Succeeded))}, ResourceField{Label: "Failed", Value: strconv.Itoa(int(obj.Status.Failed))}),
		Labels: labels, Annotations: annotations, Conditions: conditions, Containers: containers, ContainerItems: specContainerSummaries(obj.Spec.Template.Spec.Containers), Owners: owners, Events: events,
		Truncated: t1 || t2 || t3 || t4 || t5 || t6}, nil
}

func cronJobDetail(ctx context.Context, c eventSource, obj *batchv1.CronJob) (ResourceDetail, error) {
	health := cronJobHealth(obj)
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	containers, t3 := containerFields(obj.Spec.JobTemplate.Spec.Template.Spec.Containers, nil)
	owners, t4 := ownerFields(obj.OwnerReferences)
	events, t5 := c.eventsForObject(ctx, "CronJob", obj.Namespace, obj.Name)
	return ResourceDetail{Kind: KindCronJobs, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()), ResourceField{Label: "Schedule", Value: cleanSingleLine(obj.Spec.Schedule, 80)}),
		Labels: labels, Annotations: annotations, Containers: containers, ContainerItems: specContainerSummaries(obj.Spec.JobTemplate.Spec.Template.Spec.Containers), Owners: owners, Events: events,
		Truncated: t1 || t2 || t3 || t4 || t5}, nil
}

func podDetail(ctx context.Context, c eventSource, obj *corev1.Pod) (ResourceDetail, error) {
	health, ready, total, restarts := podHealth(obj)
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	conditions, t3 := podConditionFields(obj.Status.Conditions)
	containers, t4 := containerFields(obj.Spec.Containers, obj.Status.ContainerStatuses)
	owners, t5 := ownerFields(obj.OwnerReferences)
	events, t6 := c.eventsForObject(ctx, "Pod", obj.Namespace, obj.Name)
	return ResourceDetail{Kind: KindPods, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()),
			ResourceField{Label: "Phase", Value: cleanSingleLine(string(obj.Status.Phase), 32)},
			ResourceField{Label: "Ready", Value: fmt.Sprintf("%d/%d", ready, total)},
			ResourceField{Label: "Restarts", Value: strconv.Itoa(restarts)},
			ResourceField{Label: "Node", Value: cleanSingleLine(obj.Spec.NodeName, 120)},
			ResourceField{Label: "Pod IP", Value: cleanSingleLine(obj.Status.PodIP, 64)},
		),
		Labels: labels, Annotations: annotations, Conditions: conditions, Containers: containers, ContainerItems: podContainerSummaries(obj), Owners: owners, Events: events,
		Truncated: t1 || t2 || t3 || t4 || t5 || t6}, nil
}

func serviceDetail(ctx context.Context, c eventSource, obj *corev1.Service) (ResourceDetail, error) {
	health := infoState(string(obj.Spec.Type), ToneAccent)
	if health.Status == "" {
		health.Status = "ClusterIP"
	}
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	owners, t3 := ownerFields(obj.OwnerReferences)
	events, t4 := c.eventsForObject(ctx, "Service", obj.Namespace, obj.Name)
	return ResourceDetail{Kind: KindServices, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()), ResourceField{Label: "Type", Value: cleanSingleLine(string(obj.Spec.Type), 32)}, ResourceField{Label: "Cluster IP", Value: cleanSingleLine(obj.Spec.ClusterIP, 64)}),
		Labels: labels, Annotations: annotations, Owners: owners, Events: events, Truncated: t1 || t2 || t3 || t4}, nil
}

func ingressDetail(ctx context.Context, c eventSource, obj *networkingv1.Ingress) (ResourceDetail, error) {
	health := infoState("Ingress", ToneAccent)
	labels, t1 := safeFields(obj.Labels, MaxDetailLabels, 120)
	annotations, t2 := safeFields(obj.Annotations, MaxDetailLabels, 200)
	owners, t3 := ownerFields(obj.OwnerReferences)
	events, t4 := c.eventsForObject(ctx, "Ingress", obj.Namespace, obj.Name)
	return ResourceDetail{Kind: KindIngresses, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: health.Status, Tone: health.Tone, Health: health.Health, Severity: health.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()), ResourceField{Label: "Hosts", Value: labelsSummary(hostMap(obj))}, ResourceField{Label: "Class", Value: ingressClassName(obj)}),
		Labels: labels, Annotations: annotations, Owners: owners, Events: events, Truncated: t1 || t2 || t3 || t4}, nil
}

func hostMap(obj *networkingv1.Ingress) map[string]string {
	out := map[string]string{}
	for _, rule := range obj.Spec.Rules {
		if rule.Host != "" {
			out[rule.Host] = "rule"
		}
	}
	return out
}

func eventDetail(obj *corev1.Event) ResourceDetail {
	item := eventItem(obj, time.Now())
	detail := ResourceDetail{Kind: KindEvents, Namespace: sanitizeNamespace(obj.Namespace), Name: sanitizeName(obj.Name),
		Status: item.Status, Tone: item.Tone, Health: item.Health, Severity: item.Severity,
		Fields: append(objectMetaFields(obj.ObjectMeta, time.Now()),
			ResourceField{Label: "Type", Value: cleanSingleLine(obj.Type, 32)},
			ResourceField{Label: "Reason", Value: cleanSingleLine(obj.Reason, 80)},
			ResourceField{Label: "Object", Value: item.Subtitle},
			ResourceField{Label: "Count", Value: strconv.Itoa(int(obj.Count))},
			ResourceField{Label: "Message", Value: cleanSingleLine(redactSensitive(obj.Message), 500)},
		)}
	if relatedKind, ok := relatedKindForEvent(obj.InvolvedObject.Kind); ok && cleanSingleLine(obj.InvolvedObject.Name, 253) != "" {
		namespace := sanitizeNamespace(obj.InvolvedObject.Namespace)
		if namespace == "" {
			namespace = sanitizeNamespace(obj.Namespace)
		}
		if relatedKind == KindNodes {
			namespace = ""
		}
		detail.RelatedKind = relatedKind
		detail.RelatedName = sanitizeName(obj.InvolvedObject.Name)
		detail.RelatedNamespace = namespace
	}
	return detail
}
