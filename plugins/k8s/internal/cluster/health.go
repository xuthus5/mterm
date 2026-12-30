package cluster

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	ToneSuccess = "success"
	ToneWarning = "warning"
	ToneDanger  = "danger"
	ToneAccent  = "accent"
)

const (
	HealthHealthy = "healthy"
	HealthWarning = "warning"
	HealthDanger  = "danger"
)

type ResourceHealth struct {
	Status   string
	Tone     string
	Health   string
	Severity int
}

func healthyState(status string) ResourceHealth {
	return ResourceHealth{Status: status, Tone: ToneSuccess, Health: HealthHealthy}
}

func warningState(status string) ResourceHealth {
	return ResourceHealth{Status: status, Tone: ToneWarning, Health: HealthWarning, Severity: 2}
}

func dangerState(status string) ResourceHealth {
	return ResourceHealth{Status: status, Tone: ToneDanger, Health: HealthDanger, Severity: 3}
}

func infoState(status, tone string) ResourceHealth {
	return ResourceHealth{Status: status, Tone: tone, Health: HealthHealthy}
}

func severityForHealth(health string) int {
	switch health {
	case HealthDanger:
		return 3
	case HealthWarning:
		return 2
	default:
		return 0
	}
}

func ageInfo(t, now time.Time) (string, int64) {
	if t.IsZero() {
		return "-", 0
	}
	delta := now.Sub(t)
	if delta < 0 {
		delta = 0
	}
	return formatAge(t, now), int64(delta / time.Second)
}

var fatalPodWaitingReasons = map[string]bool{
	"CrashLoopBackOff":           true,
	"ImagePullBackOff":           true,
	"ErrImagePull":               true,
	"CreateContainerConfigError": true,
	"CreateContainerError":       true,
	"RunContainerError":          true,
	"InvalidImageName":           true,
	"ContainerCannotRun":         true,
	"ErrImageNeverPull":          true,
	"RegistryUnavailable":        true,
}

var fatalTerminatedReasons = map[string]bool{
	"OOMKilled": true,
	"Error":     true,
}

func podHealth(obj *corev1.Pod) (ResourceHealth, int, int, int) {
	ready, total, restarts := podReadyCounts(obj)
	waitingFailure := ""
	for _, status := range obj.Status.ContainerStatuses {
		if status.State.Waiting != nil && status.State.Waiting.Reason != "" {
			reason := cleanSingleLine(status.State.Waiting.Reason, 64)
			if fatalPodWaitingReasons[reason] {
				waitingFailure = reason
				break
			}
		}
		if status.State.Terminated != nil && !status.Ready && status.State.Terminated.ExitCode != 0 {
			reason := cleanSingleLine(status.State.Terminated.Reason, 64)
			if fatalTerminatedReasons[reason] && waitingFailure == "" {
				waitingFailure = reason
			}
		}
	}
	switch {
	case obj.DeletionTimestamp != nil:
		return warningState("Terminating"), ready, total, restarts
	case obj.Status.Phase == corev1.PodFailed:
		return dangerState("Failed"), ready, total, restarts
	case obj.Status.Phase == corev1.PodSucceeded:
		return healthyState("Completed"), ready, total, restarts
	case waitingFailure != "":
		return dangerState(waitingFailure), ready, total, restarts
	case obj.Status.Phase == corev1.PodPending:
		return warningState("Pending"), ready, total, restarts
	case obj.Status.Phase == "" || obj.Status.Phase == corev1.PodUnknown:
		return warningState("Unknown"), ready, total, restarts
	case total == 0 || ready < total:
		return warningState("NotReady"), ready, total, restarts
	default:
		return healthyState("Running"), ready, total, restarts
	}
}

func podContainerSummaries(obj *corev1.Pod) []ContainerSummary {
	statusByName := make(map[string]corev1.ContainerStatus, len(obj.Status.ContainerStatuses))
	for _, status := range obj.Status.ContainerStatuses {
		statusByName[status.Name] = status
	}
	out := make([]ContainerSummary, 0, min(len(obj.Spec.Containers), MaxDetailContainers))
	for index, container := range obj.Spec.Containers {
		if index >= MaxDetailContainers {
			break
		}
		summary := ContainerSummary{
			Name:  cleanSingleLine(container.Name, 80),
			Image: cleanSingleLine(container.Image, 180),
			State: "Pending",
			Tone:  ToneWarning,
		}
		if status, ok := statusByName[container.Name]; ok {
			summary.Ready = status.Ready
			summary.Restarts = int(status.RestartCount)
			switch {
			case status.State.Running != nil:
				if status.Ready {
					summary.State = "Running"
					summary.Tone = ToneSuccess
				} else {
					summary.State = "NotReady"
					summary.Tone = ToneWarning
				}
			case status.State.Waiting != nil:
				if reason := cleanSingleLine(status.State.Waiting.Reason, 64); reason != "" {
					summary.State = reason
				} else {
					summary.State = "Waiting"
				}
				if fatalPodWaitingReasons[summary.State] {
					summary.Tone = ToneDanger
				} else {
					summary.Tone = ToneWarning
				}
			case status.State.Terminated != nil:
				reason := cleanSingleLine(status.State.Terminated.Reason, 64)
				if reason == "" {
					reason = "Terminated"
				}
				summary.State = reason
				if status.State.Terminated.ExitCode == 0 && !fatalTerminatedReasons[reason] {
					summary.Tone = ToneSuccess
				} else {
					summary.Tone = ToneDanger
				}
			default:
				if status.Ready {
					summary.State = "Running"
					summary.Tone = ToneSuccess
				}
			}
		}
		out = append(out, summary)
	}
	return out
}

func selectPodContainer(obj *corev1.Pod, requested string) (string, bool) {
	first := ""
	for _, item := range obj.Spec.Containers {
		if item.Name == "" {
			continue
		}
		if first == "" {
			first = item.Name
		}
		if requested != "" && item.Name == requested {
			return item.Name, true
		}
	}
	if requested != "" {
		return "", false
	}
	return first, first != ""
}

func specContainerSummaries(containers []corev1.Container) []ContainerSummary {
	if len(containers) == 0 {
		return nil
	}
	out := make([]ContainerSummary, 0, min(len(containers), MaxDetailContainers))
	for index, container := range containers {
		if index >= MaxDetailContainers {
			break
		}
		out = append(out, ContainerSummary{
			Name:  cleanSingleLine(container.Name, 80),
			Image: cleanSingleLine(container.Image, 180),
			State: "Spec",
			Tone:  ToneAccent,
		})
	}
	return out
}

func relatedKindForEvent(kind string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "pod":
		return KindPods, true
	case "node":
		return KindNodes, true
	case "deployment":
		return KindDeployments, true
	case "statefulset":
		return KindStatefulSets, true
	case "daemonset":
		return KindDaemonSets, true
	case "job":
		return KindJobs, true
	case "cronjob":
		return KindCronJobs, true
	case "service":
		return KindServices, true
	case "ingress":
		return KindIngresses, true
	default:
		return "", false
	}
}

func replicaHealth(ready, desired int32) ResourceHealth {
	switch {
	case desired == 0 && ready == 0:
		return infoState("Scaled 0", ToneAccent)
	case ready >= desired:
		return healthyState("Ready")
	case ready == 0:
		return dangerState("Unavailable")
	default:
		return warningState("Progressing")
	}
}

func deploymentHealth(obj *appsv1.Deployment) (ResourceHealth, int32, int32) {
	desired := int32(1)
	if obj.Spec.Replicas != nil {
		desired = *obj.Spec.Replicas
	}
	return replicaHealth(obj.Status.ReadyReplicas, desired), obj.Status.ReadyReplicas, desired
}

func statefulSetHealth(obj *appsv1.StatefulSet) (ResourceHealth, int32, int32) {
	desired := int32(1)
	if obj.Spec.Replicas != nil {
		desired = *obj.Spec.Replicas
	}
	return replicaHealth(obj.Status.ReadyReplicas, desired), obj.Status.ReadyReplicas, desired
}

func daemonSetHealth(obj *appsv1.DaemonSet) (ResourceHealth, int32, int32) {
	return replicaHealth(obj.Status.NumberReady, obj.Status.DesiredNumberScheduled), obj.Status.NumberReady, obj.Status.DesiredNumberScheduled
}

func jobHealth(obj *batchv1.Job) (ResourceHealth, int32, int32) {
	desired := int32(1)
	if obj.Spec.Completions != nil {
		desired = *obj.Spec.Completions
	}
	switch {
	case obj.Status.Succeeded >= desired:
		return healthyState("Succeeded"), obj.Status.Succeeded, desired
	case obj.Status.Active > 0:
		if obj.Status.Failed > 0 {
			return warningState("Active"), obj.Status.Succeeded, desired
		}
		return infoState("Active", ToneAccent), obj.Status.Succeeded, desired
	case obj.Status.Failed > 0:
		return dangerState("Failed"), obj.Status.Succeeded, desired
	default:
		return warningState("Pending"), obj.Status.Succeeded, desired
	}
}

func cronJobHealth(obj *batchv1.CronJob) ResourceHealth {
	if obj.Spec.Suspend != nil && *obj.Spec.Suspend {
		return warningState("Suspended")
	}
	if len(obj.Status.Active) > 0 {
		return healthyState("Active")
	}
	return infoState("Idle", ToneAccent)
}

func nodeHealth(obj *corev1.Node) ResourceHealth {
	if !nodeReady(obj) {
		return dangerState("NotReady")
	}
	if obj.Spec.Unschedulable {
		return warningState("SchedulingDisabled")
	}
	return healthyState("Ready")
}

func selectorMap(labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return nil
	}
	out := make(map[string]string, min(len(labels), 64))
	for key, value := range labels {
		if len(out) >= 64 {
			break
		}
		key = cleanSingleLine(key, 128)
		if key == "" {
			continue
		}
		out[key] = cleanSingleLine(value, 128)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func matchLabels(selector *metav1.LabelSelector) map[string]string {
	if selector == nil {
		return nil
	}
	return selectorMap(selector.MatchLabels)
}

func primaryOwner(refs []metav1.OwnerReference) (string, string) {
	if len(refs) == 0 {
		return "", ""
	}
	return cleanSingleLine(refs[0].Kind, 64), cleanSingleLine(refs[0].Name, 128)
}

func labelSelectorString(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sortStrings(keys)
	parts := make([]string, 0, min(len(keys), 8))
	for _, key := range keys {
		if len(parts) >= 8 {
			break
		}
		parts = append(parts, key+"="+labels[key])
	}
	return strings.Join(parts, ",")
}

var (
	labelSelectorKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?(/[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?)?$`)
	labelSelectorValuePattern = regexp.MustCompile(`^([A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?)?$`)
)

// BuildPodSelectors validates and serializes the relation selectors used for
// Pods drilldown. Only label selectors and a small field whitelist are
// accepted so a selector can never smuggle kubectl flags or arbitrary fields.
func BuildPodSelectors(labels map[string]string, nodeName string) (labelSelector, fieldSelector string, err error) {
	if len(labels) > 0 {
		labelSelector = labelSelectorString(labels)
		if labelSelector == "" || len(labelSelector) > 512 {
			return "", "", errors.New("label selector is too long")
		}
		parts := strings.Split(labelSelector, ",")
		if len(parts) > 8 {
			return "", "", errors.New("too many label selector terms")
		}
		for _, part := range parts {
			kv := strings.SplitN(part, "=", 2)
			if len(kv) != 2 || !labelSelectorKeyPattern.MatchString(kv[0]) || !labelSelectorValuePattern.MatchString(kv[1]) {
				return "", "", errors.New("invalid label selector")
			}
		}
	}
	if nodeName = strings.TrimSpace(nodeName); nodeName != "" {
		if len(nodeName) > 253 || !labelSelectorValuePattern.MatchString(nodeName) {
			return "", "", errors.New("invalid node selector")
		}
		fieldSelector = "spec.nodeName=" + nodeName
	}
	if labelSelector == "" && fieldSelector == "" {
		return "", "", errors.New("no relation selector available")
	}
	return labelSelector, fieldSelector, nil
}

func ValidatePodSelectors(labelSelector, fieldSelector string) error {
	if labelSelector == "" && fieldSelector == "" {
		return errors.New("no relation selector available")
	}
	if labelSelector != "" {
		if len(labelSelector) > 512 {
			return errors.New("label selector is too long")
		}
		parts := strings.Split(labelSelector, ",")
		if len(parts) > 8 {
			return errors.New("too many label selector terms")
		}
		for _, part := range parts {
			kv := strings.SplitN(part, "=", 2)
			if len(kv) != 2 || !labelSelectorKeyPattern.MatchString(kv[0]) || !labelSelectorValuePattern.MatchString(kv[1]) {
				return errors.New("invalid label selector")
			}
		}
	}
	if fieldSelector != "" {
		if len(fieldSelector) > 256 {
			return errors.New("field selector is too long")
		}
		parts := strings.Split(fieldSelector, ",")
		if len(parts) > 4 {
			return errors.New("too many field selector terms")
		}
		for _, part := range parts {
			kv := strings.SplitN(part, "=", 2)
			if len(kv) != 2 || len(kv[1]) == 0 {
				return errors.New("invalid field selector")
			}
			switch kv[0] {
			case "metadata.name", "spec.nodeName":
				if !labelSelectorValuePattern.MatchString(kv[1]) {
					return errors.New("invalid field selector value")
				}
			case "metadata.namespace":
				if !labelSelectorValuePattern.MatchString(kv[1]) {
					return errors.New("invalid field selector value")
				}
			case "status.phase":
				switch kv[1] {
				case "Pending", "Running", "Succeeded", "Failed", "Unknown":
				default:
					return errors.New("invalid status phase selector")
				}
			default:
				return errors.New("unsupported field selector key")
			}
		}
	}
	return nil
}

func podMatchesSelectors(obj *corev1.Pod, labelSelector, fieldSelector string) bool {
	if obj == nil {
		return false
	}
	if labelSelector != "" {
		for _, term := range strings.Split(labelSelector, ",") {
			kv := strings.SplitN(term, "=", 2)
			if len(kv) != 2 {
				return false
			}
			if value, ok := obj.Labels[kv[0]]; !ok || value != kv[1] {
				return false
			}
		}
	}
	if fieldSelector != "" {
		for _, term := range strings.Split(fieldSelector, ",") {
			kv := strings.SplitN(term, "=", 2)
			if len(kv) != 2 {
				return false
			}
			switch kv[0] {
			case "spec.nodeName":
				if obj.Spec.NodeName != kv[1] {
					return false
				}
			case "metadata.name":
				if obj.Name != kv[1] {
					return false
				}
			case "metadata.namespace":
				if obj.Namespace != kv[1] {
					return false
				}
			case "status.phase":
				if string(obj.Status.Phase) != kv[1] {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func limitAttention(items []ResourceItem) []ResourceItem {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Severity != items[j].Severity {
			return items[i].Severity > items[j].Severity
		}
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		return items[i].Name < items[j].Name
	})
	if len(items) > 8 {
		items = items[:8]
	}
	if len(items) == 0 {
		return nil
	}
	return items
}

func formatContainerState(summary ContainerSummary) string {
	if summary.State == "" {
		return "Unknown"
	}
	if summary.Restarts > 0 && summary.State == "Running" {
		return fmt.Sprintf("%s · %d restarts", summary.State, summary.Restarts)
	}
	return summary.State
}
