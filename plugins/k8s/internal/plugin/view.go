package plugin

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
)

const (
	defaultReveal = 20
	revealStep    = 20
	maxReveal     = 100
)

type viewSnapshot struct {
	revision          int64
	cfg               cluster.Config
	remote            bool
	permissionMissing bool
	permissionDenied  bool
	targetLabel       string
	connected         bool
	active            string
	paused            bool
	data              cluster.ViewData
	hasData           bool
	detail            *detailTarget
	detailVal         *cluster.ResourceDetail
	detailErr         *cluster.ErrorInfo
	podLogs           string
	podLoaded         bool
	podContainer      string
	podErr            *cluster.ErrorInfo
	globalErr         *cluster.ErrorInfo
	targets           map[string]detailTarget
	query             string
	healthFilter      string
	sortBy            string
	reveal            int
	formEpoch         int
	relation          *relationFilter
	changeKubeconfig  bool
	terminalNotice    string
	terminalTone      string
	canInsertTerminal bool
}

var kindTabs = []struct {
	Kind  string
	Label string
}{
	{cluster.KindOverview, "Overview"},
	{cluster.KindPods, "Pods"},
	{cluster.KindNodes, "Nodes"},
	{cluster.KindDeployments, "Deployments"},
	{cluster.KindStatefulSets, "StatefulSets"},
	{cluster.KindDaemonSets, "DaemonSets"},
	{cluster.KindJobs, "Jobs"},
	{cluster.KindCronJobs, "CronJobs"},
	{cluster.KindServices, "Services"},
	{cluster.KindIngresses, "Ingresses"},
	{cluster.KindEvents, "Events"},
}

func buildView(snapshot viewSnapshot) pluginapi.View {
	page := pluginapi.View{Type: "page", ID: "kubernetes"}
	statusTone, statusText := "success", "Ready"
	permissionRequired := snapshot.remote && (snapshot.permissionMissing || snapshot.permissionDenied)
	if snapshot.paused {
		statusTone, statusText = "warning", "Paused"
	} else if permissionRequired {
		statusTone, statusText = "warning", "Permission required"
	} else if snapshot.remote && !snapshot.connected {
		statusTone, statusText = "danger", "Disconnected"
	} else if snapshot.globalErr != nil {
		statusTone, statusText = "danger", "Unavailable"
	} else if !snapshot.remote && strings.TrimSpace(snapshot.cfg.KubeconfigPath) == "" {
		statusTone, statusText = "warning", "Setup required"
	}
	toggleLabel := "Pause"
	if snapshot.paused {
		toggleLabel = "Resume"
	}
	refreshDisabled := snapshot.paused || (!snapshot.remote && snapshot.cfg.KubeconfigPath == "") || (snapshot.remote && !snapshot.connected)
	toolbar := []pluginapi.View{
		{Type: "badge", Text: statusText, Tone: statusTone},
		{Type: "button", ID: "toggle-pause", Label: toggleLabel, ActionID: "toggle-pause", Tone: "secondary"},
		{Type: "button", ID: "refresh", Label: "Refresh", ActionID: "refresh", Tone: "primary", Disabled: refreshDisabled},
	}
	if snapshot.remote {
		target := "Remote SSH"
		if snapshot.targetLabel != "" {
			target += " · " + snapshot.targetLabel
		}
		toolbar = append(toolbar, pluginapi.View{Type: "badge", Text: clipText(target, 80), Tone: "accent"})
	} else if snapshot.cfg.KubeconfigPath != "" {
		toolbar = append(toolbar, pluginapi.View{Type: "badge", Text: "Local kubeconfig", Tone: "accent"})
	}
	page.Children = append(page.Children, pluginapi.View{Type: "toolbar", ID: "main-toolbar", Children: toolbar})
	if permissionRequired {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "warning", Text: "Grant Session Context and Remote Kubernetes Read permissions to inspect the SSH session; local kubeconfig is not substituted."})
	} else if snapshot.remote && !snapshot.connected {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "danger", Text: "Remote SSH session is disconnected; local kubeconfig is not used."})
	} else if snapshot.globalErr != nil {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.globalErr.Message, 240)})
	}
	if snapshot.terminalNotice != "" {
		tone := snapshot.terminalTone
		if tone == "" {
			tone = "accent"
		}
		page.Children = append(page.Children, pluginapi.View{Type: "banner", ID: "terminal-notice", Tone: tone, Text: snapshot.terminalNotice})
	}
	if !snapshot.remote && (strings.TrimSpace(snapshot.cfg.KubeconfigPath) == "" || snapshot.globalErr != nil && snapshot.globalErr.Kind == "kubeconfig" || snapshot.changeKubeconfig) {
		page.Children = append(page.Children, setupView(snapshot)...)
		return page
	}
	if snapshot.remote && (permissionRequired || !snapshot.connected) {
		return page
	}
	page.Children = append(page.Children, selectionView(snapshot)...)
	page.Children = append(page.Children, tabsView(snapshot))
	if snapshot.detail != nil {
		page.Children = append(page.Children, detailView(snapshot)...)
		return page
	}
	page.Children = append(page.Children, listView(snapshot)...)
	return page
}

func setupView(snapshot viewSnapshot) []pluginapi.View {
	changing := snapshot.changeKubeconfig && strings.TrimSpace(snapshot.cfg.KubeconfigPath) != ""
	label := "Kubeconfig required"
	description := "Select an explicit kubeconfig path. The plugin does not scan the home directory or read a default kubeconfig automatically."
	if changing {
		label = "Change kubeconfig"
		description = "Enter another explicit kubeconfig path. The current cluster view is replaced only after the new path connects."
	}
	children := []pluginapi.View{
		{Type: "text_input", ID: "kubeconfigPath", Label: "Kubeconfig path", Value: snapshot.cfg.KubeconfigPath, Placeholder: "/home/user/.kube/config"},
		{Type: "button", ID: "connect", Label: "Connect", ActionID: "connect-kubeconfig", Tone: "primary"},
	}
	if changing {
		children = append(children, pluginapi.View{Type: "button", ID: "cancel-kubeconfig-change", Label: "Cancel", ActionID: "cancel-kubeconfig-change", Tone: "secondary"})
	}
	return []pluginapi.View{{
		Type: "card", ID: "kubeconfig-card", Children: []pluginapi.View{
			{Type: "text", Label: label, Text: description},
			{Type: "form", ID: "kubeconfig-form", Children: children},
		},
	}}
}

func selectionView(snapshot viewSnapshot) []pluginapi.View {
	contextOptions := make([]pluginapi.Option, 0, len(snapshot.data.Contexts))
	for _, name := range snapshot.data.Contexts {
		contextOptions = append(contextOptions, pluginapi.Option{Value: name, Label: name})
	}
	namespaceOptions := []pluginapi.Option{{Value: cluster.NamespaceAll, Label: "All namespaces"}}
	for _, name := range snapshot.data.Namespaces {
		namespaceOptions = append(namespaceOptions, pluginapi.Option{Value: name, Label: name})
	}
	selectedNamespace := snapshot.cfg.Namespace
	if snapshot.cfg.ShowAllNamespaces || selectedNamespace == "" {
		selectedNamespace = cluster.NamespaceAll
	}
	reloadLabel, reloadDisabled := "Reload", false
	if snapshot.remote {
		reloadLabel, reloadDisabled = "Reload contexts", !snapshot.connected
	} else {
		reloadDisabled = snapshot.cfg.KubeconfigPath == ""
	}
	actions := []pluginapi.View{
		{Type: "button", ID: "apply-selection", Label: "Apply", ActionID: "apply-selection", Tone: "primary"},
		{Type: "button", ID: "reload", Label: reloadLabel, ActionID: "reload-kubeconfig", Tone: "secondary", Disabled: reloadDisabled},
	}
	if !snapshot.remote {
		actions = append(actions, pluginapi.View{Type: "button", ID: "change-kubeconfig", Label: "Change kubeconfig", ActionID: "change-kubeconfig", Tone: "secondary"})
	}
	out := []pluginapi.View{{Type: "card", ID: "scope-card", Children: []pluginapi.View{
		{Type: "form", ID: "cluster-selection", Children: []pluginapi.View{
			{Type: "grid", GridColumns: 2, Children: []pluginapi.View{
				{Type: "select", ID: "context", Label: "Context", Value: snapshot.cfg.Context, Options: contextOptions},
				{Type: "select", ID: "namespace", Label: "Namespace", Value: selectedNamespace, Options: namespaceOptions},
			}},
			{Type: "row", Children: actions},
		}},
	}}}
	if snapshot.data.NamespaceError != nil {
		out = append(out, pluginapi.View{Type: "banner", Tone: "warning", Text: "Namespace list unavailable: " + clipText(snapshot.data.NamespaceError.Message, 200)})
	}
	return out
}

func tabsView(snapshot viewSnapshot) pluginapi.View {
	active := snapshot.active
	if active == "" {
		active = cluster.KindOverview
	}
	tabs := make([]pluginapi.Tab, 0, len(kindTabs))
	for _, item := range kindTabs {
		tabs = append(tabs, pluginapi.Tab{Value: item.Kind, Label: item.Label, ActionID: "view:" + item.Kind})
	}
	return pluginapi.View{Type: "tabs", ID: "kinds", Value: active, Tabs: tabs}
}

func listView(snapshot viewSnapshot) []pluginapi.View {
	if !snapshot.hasData {
		return []pluginapi.View{{Type: "text", Text: "Loading…"}}
	}
	if snapshot.active == cluster.KindOverview {
		return overviewView(snapshot)
	}
	out := []pluginapi.View{}
	if snapshot.data.Error != nil {
		out = append(out, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.data.Error.Message, 240)})
	}
	if snapshot.relation != nil {
		out = append(out, relationCard(snapshot.relation))
	}
	if snapshot.data.Truncated {
		out = append(out, pluginapi.View{Type: "banner", Tone: "warning", Text: "The cluster returned a bounded subset (up to 200 resources); refine search or namespace."})
	}
	if snapshot.data.Error != nil && len(snapshot.data.Items) == 0 {
		return out
	}
	out = append(out, resourceQueryForm(snapshot))
	items, totalBeforeFilter := filterAndSortResources(snapshot.data.Items, snapshot.query, snapshot.healthFilter, snapshot.sortBy)
	label := kindLabel(snapshot.active)
	reveal := snapshot.reveal
	if reveal <= 0 {
		reveal = defaultReveal
	}
	if reveal > maxReveal {
		reveal = maxReveal
	}
	shown := min(len(items), reveal)
	if len(items) == 0 {
		out = append(out, pluginapi.View{Type: "text", ID: "result-summary", Text: fmt.Sprintf("No matching %s · %d total", label, totalBeforeFilter)})
		if totalBeforeFilter == 0 {
			out = append(out, pluginapi.View{Type: "empty", Text: "No resources in this view."})
		} else {
			out = append(out, pluginapi.View{Type: "empty", Text: "No matching resources — adjust the search or health filter."})
		}
		return out
	}
	summary := fmt.Sprintf("Showing %d of %d %s", shown, len(items), label)
	if totalBeforeFilter != len(items) {
		summary += fmt.Sprintf(" · %d total before filters", totalBeforeFilter)
	}
	out = append(out, pluginapi.View{Type: "text", ID: "result-summary", Text: summary})
	rowItems := make([]pluginapi.Item, 0, shown)
	for _, resource := range items[:shown] {
		rowItems = append(rowItems, resourceListItem(resource, snapshot))
	}
	out = append(out, pluginapi.View{Type: "list", ID: "resources", Items: rowItems})
	if len(items) > shown {
		if shown < maxReveal {
			out = append(out, pluginapi.View{Type: "button", ID: "show-more", Label: fmt.Sprintf("Load more (%d remaining)", len(items)-shown), ActionID: "show-more", Tone: "secondary"})
		} else {
			out = append(out, pluginapi.View{Type: "text", ID: "result-limit", Text: fmt.Sprintf("Showing the first %d of %d %s — refine search to narrow results.", maxReveal, len(items), label)})
		}
	}
	return out
}

func resourceQueryForm(snapshot viewSnapshot) pluginapi.View {
	filterValue := normalizeHealthFilter(snapshot.healthFilter)
	sortValue := normalizeSort(snapshot.sortBy)
	formID := "resource-query-" + strconv.Itoa(snapshot.formEpoch)
	return pluginapi.View{Type: "card", ID: "resource-query-card", Children: []pluginapi.View{{
		Type: "form", ID: formID, Children: []pluginapi.View{
			{Type: "text_input", ID: "query", Label: "Search", Value: snapshot.query, Placeholder: "name or namespace"},
			{Type: "grid", GridColumns: 2, Children: []pluginapi.View{
				{Type: "select", ID: "filter", Label: "Health", Value: filterValue, Options: []pluginapi.Option{
					{Value: "all", Label: "All"}, {Value: cluster.HealthHealthy, Label: "Healthy"},
					{Value: cluster.HealthWarning, Label: "Warning"}, {Value: cluster.HealthDanger, Label: "Danger"},
				}},
				{Type: "select", ID: "sort", Label: "Sort", Value: sortValue, Options: []pluginapi.Option{
					{Value: "name", Label: "Name"}, {Value: "status", Label: "Status"},
					{Value: "newest", Label: "Newest"}, {Value: "restarts", Label: "Restarts"},
				}},
			}},
			{Type: "button", ID: "apply-query", Label: "Apply", ActionID: "apply-query", Tone: "primary"},
		},
	}}}
}

func relationCard(relation *relationFilter) pluginapi.View {
	source := kindLabel(relation.SourceKind) + "/" + relation.SourceName
	selector := ""
	if relation.LabelSelector != "" {
		selector = "labels: " + relation.LabelSelector
	}
	if relation.FieldSelector != "" {
		if selector != "" {
			selector += " · "
		}
		selector += "field: " + relation.FieldSelector
	}
	return pluginapi.View{Type: "card", ID: "relation-filter", Children: []pluginapi.View{
		{Type: "row", Children: []pluginapi.View{
			{Type: "badge", Text: "Related Pods", Tone: "accent"},
			{Type: "text", Text: "Pods for " + clipText(source, 120)},
			{Type: "button", ID: "clear-relation", Label: "Clear filter", ActionID: "clear-relation", Tone: "secondary"},
		}},
		{Type: "text", Hint: clipText(selector, 200)},
	}}
}

func resourceListItem(resource cluster.ResourceItem, snapshot viewSnapshot) pluginapi.Item {
	allNamespaces := snapshot.cfg.ShowAllNamespaces || snapshot.data.Namespace == cluster.NamespaceAll ||
		(snapshot.relation != nil && snapshot.relation.Namespace == cluster.NamespaceAll)
	title := clipText(resource.Name, 128)
	subtitle := clipText(resource.Subtitle, 160)
	fields := summaryItemFields(resource, 2)
	if resource.Kind == cluster.KindEvents {
		reason, object, age := "", "", resource.Age
		for _, field := range resource.Summary {
			switch field.Label {
			case "Reason":
				reason = field.Value
			case "Object":
				object = field.Value
			case "Age":
				age = field.Value
			}
		}
		if reason == "" {
			reason = "Event"
		}
		title = clipText(reason, 80)
		subtitle = clipText(object, 120)
		if allNamespaces && resource.Namespace != "" {
			subtitle = clipText(resource.Namespace+" · "+subtitle, 160)
		}
		fields = []pluginapi.ItemField{{Label: "Age", Value: clipText(age, 48)}, {Label: "Type", Value: clipText(resource.Status, 32)}}
	} else if allNamespaces && resource.Namespace != "" {
		if subtitle != "" {
			subtitle = resource.Namespace + " · " + subtitle
		} else {
			subtitle = resource.Namespace
		}
		subtitle = clipText(subtitle, 180)
	}
	id := detailID(resource.Kind, resource.Namespace, resource.Name)
	tone := resource.Tone
	if tone == "" {
		tone = statusTone(resource.Status)
	}
	actions := []pluginapi.ItemAction{{ID: "view", Label: "View", ActionID: "detail"}}
	switch resource.Kind {
	case cluster.KindPods:
		terminalDisabled := !snapshot.canInsertTerminal || len(resource.Containers) == 0
		actions = append(actions,
			pluginapi.ItemAction{ID: "enter", Label: "Enter", ActionID: "pod-enter", Tone: "accent", Disabled: terminalDisabled},
			pluginapi.ItemAction{ID: "logs", Label: "Logs", ActionID: "pod-logs-terminal", Tone: "accent", Disabled: terminalDisabled},
		)
	case cluster.KindNodes:
		actions = append(actions, pluginapi.ItemAction{ID: "pods", Label: "Pods", ActionID: "related-pods", Tone: "accent"})
	case cluster.KindDeployments, cluster.KindStatefulSets, cluster.KindDaemonSets, cluster.KindJobs, cluster.KindCronJobs:
		if len(resource.Selector) > 0 {
			actions = append(actions, pluginapi.ItemAction{ID: "pods", Label: "Pods", ActionID: "related-pods", Tone: "accent"})
		}
	case cluster.KindServices:
		if len(resource.Selector) > 0 {
			actions = append(actions, pluginapi.ItemAction{ID: "pods", Label: "Pods", ActionID: "related-pods", Tone: "accent"})
		}
	}
	return pluginapi.Item{
		ID: id, Title: title, Subtitle: subtitle, Badge: clipText(compactBadgeStatus(resource.Status), 40), Tone: tone,
		Fields: fields, Actions: actions,
	}
}

func summaryItemFields(resource cluster.ResourceItem, limit int) []pluginapi.ItemField {
	source := resource.Summary
	if len(source) == 0 {
		source = resource.Fields
	}
	out := make([]pluginapi.ItemField, 0, min(len(source), limit))
	for _, field := range source {
		if len(out) >= limit {
			break
		}
		if strings.TrimSpace(field.Value) == "" {
			continue
		}
		out = append(out, pluginapi.ItemField{Label: clipText(field.Label, 24), Value: clipText(field.Value, 100)})
	}
	return out
}

func overviewView(snapshot viewSnapshot) []pluginapi.View {
	out := []pluginapi.View{}
	overview := snapshot.data.Overview
	if overview == nil {
		if snapshot.data.Error != nil {
			out = append(out, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.data.Error.Message, 240)})
		}
		return append(out, pluginapi.View{Type: "empty", Text: "No overview data."})
	}
	for _, warning := range overview.Warnings {
		out = append(out, pluginapi.View{Type: "banner", Tone: "warning", Text: clipText(warning.Message, 200)})
	}
	stats := overview.Stats
	nodesValue, nodesHint, nodesTone := "N/A", "Node metrics unavailable", ""
	if stats.NodesKnown {
		nodesValue = fmt.Sprintf("%d/%d", stats.NodesReady, stats.NodesTotal)
		if stats.NodesTotal == 0 || stats.NodesReady == stats.NodesTotal {
			nodesHint, nodesTone = "All nodes ready", "success"
		} else if stats.NodesReady == 0 {
			nodesHint, nodesTone = fmt.Sprintf("%d not ready", stats.NodesTotal), "danger"
		} else {
			nodesHint, nodesTone = fmt.Sprintf("%d not ready", stats.NodesTotal-stats.NodesReady), "warning"
		}
	}
	podsValue, podsHint, podsTone := "N/A", "Pod metrics unavailable", ""
	if stats.PodsKnown {
		podsValue = fmt.Sprintf("%d/%d", stats.PodsRunning, stats.PodsTotal)
		switch {
		case stats.PodsAbnormal == 0:
			podsHint, podsTone = "All Pods healthy", "success"
		case stats.PodsRunning == 0 && stats.PodsTotal > 0 && stats.PodsAbnormal > 0:
			podsHint, podsTone = fmt.Sprintf("%d abnormal", stats.PodsAbnormal), "danger"
		default:
			podsHint, podsTone = fmt.Sprintf("%d abnormal", stats.PodsAbnormal), "warning"
		}
	}
	workloadsValue, workloadsHint := "N/A", "Workload metrics unavailable"
	if stats.WorkloadsKnown {
		workloadsValue = strconv.Itoa(stats.Workloads)
		workloadsHint = "All workload kinds"
	}
	eventsValue, eventsHint, eventsTone := "N/A", "Event metrics unavailable", ""
	if stats.EventsKnown {
		eventsValue = strconv.Itoa(stats.WarningEvents)
		if stats.WarningEvents > 0 {
			eventsHint, eventsTone = "Needs review", "warning"
		} else {
			eventsHint, eventsTone = "None", "success"
		}
	}
	out = append(out, pluginapi.View{Type: "section", Label: "Cluster overview", Description: "Current scope health at a glance", Children: []pluginapi.View{
		{Type: "grid", ID: "overview-stats", Children: []pluginapi.View{
			{Type: "stat", ID: "stat-nodes", Label: "Nodes", Text: nodesValue, Description: "Ready / total", Hint: nodesHint, Tone: nodesTone},
			{Type: "stat", ID: "stat-pods", Label: "Pods", Text: podsValue, Description: "Running / total", Hint: podsHint, Tone: podsTone},
			{Type: "stat", ID: "stat-workloads", Label: "Workloads", Text: workloadsValue, Description: "Controllers", Hint: workloadsHint, Tone: "accent"},
			{Type: "stat", ID: "stat-events", Label: "Warning events", Text: eventsValue, Description: "Recent events", Hint: eventsHint, Tone: eventsTone},
		}},
	}})
	if len(overview.Attention) > 0 {
		rows := make([]pluginapi.Item, 0, len(overview.Attention))
		for _, resource := range overview.Attention {
			rows = append(rows, resourceListItem(resource, snapshot))
		}
		out = append(out, pluginapi.View{Type: "section", Label: "Needs attention", Description: "Abnormal Pods and Nodes in the current scope", Children: []pluginapi.View{
			{Type: "list", ID: "attention", Items: rows},
		}})
	}
	if len(overview.RecentEvents) > 0 {
		rows := make([]pluginapi.Item, 0, min(len(overview.RecentEvents), 20))
		for _, resource := range overview.RecentEvents {
			if len(rows) >= 20 {
				break
			}
			rows = append(rows, resourceListItem(resource, snapshot))
		}
		out = append(out, pluginapi.View{Type: "section", Label: "Recent events", Description: "Newest events in the current scope", Children: []pluginapi.View{
			{Type: "list", ID: "recent-events", Items: rows},
		}})
	} else if stats.EventsKnown {
		out = append(out, pluginapi.View{Type: "section", Label: "Recent events", Children: []pluginapi.View{
			{Type: "empty", Text: "No recent events."},
		}})
	}
	return out
}

func detailView(snapshot viewSnapshot) []pluginapi.View {
	detail := snapshot.detail
	if detail == nil {
		return nil
	}
	out := []pluginapi.View{}
	toolbar := []pluginapi.View{
		{Type: "button", ID: "back", Label: "Back", ActionID: "back", Tone: "secondary"},
		{Type: "button", ID: "refresh-detail", Label: "Refresh", ActionID: "refresh-detail", Tone: "primary", Disabled: snapshot.paused},
	}
	if snapshot.detailVal != nil && snapshot.detailVal.RelatedKind != "" && snapshot.detailVal.RelatedName != "" {
		toolbar = append(toolbar, pluginapi.View{Type: "button", ID: "open-related", Label: "Open related", ActionID: "open-related", Tone: "secondary"})
	}
	if snapshot.canInsertTerminal {
		toolbar = append(toolbar, pluginapi.View{Type: "button", ID: "describe-terminal", Label: "Describe in terminal", ActionID: "describe-terminal", Tone: "secondary", Disabled: snapshot.detailVal == nil})
	}
	out = append(out, pluginapi.View{Type: "toolbar", ID: "detail-toolbar", Children: toolbar})
	if snapshot.detailErr != nil {
		out = append(out, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.detailErr.Message, 240)})
	}
	status := ""
	tone := ""
	if snapshot.detailVal != nil {
		status = snapshot.detailVal.Status
		tone = snapshot.detailVal.Tone
	}
	if tone == "" {
		status = fallbackStatus(detail.Kind)
		tone = "accent"
	}
	title := detail.Name
	if detail.Namespace != "" {
		title = detail.Namespace + " / " + detail.Name
	}
	header := []pluginapi.View{
		{Type: "badge", Text: kindLabel(detail.Kind), Tone: "accent"},
		{Type: "badge", Text: clipText(status, 48), Tone: tone},
		{Type: "text", Label: "Resource", Text: clipText(title, 240)},
	}
	out = append(out, pluginapi.View{Type: "card", ID: "detail-header", Children: header})
	if snapshot.detailVal == nil {
		out = append(out, pluginapi.View{Type: "text", Text: "Loading…"})
		return out
	}
	value := snapshot.detailVal
	if value.Truncated {
		out = append(out, pluginapi.View{Type: "banner", Tone: "warning", Text: "Some fields were redacted or truncated."})
	}
	if facts := quickFacts(detail.Kind, value.Fields); len(facts) > 0 {
		children := make([]pluginapi.View, 0, len(facts))
		for _, field := range facts {
			children = append(children, pluginapi.View{Type: "text", Label: clipText(field.Label, 48), Text: clipText(field.Value, 180)})
		}
		out = append(out, pluginapi.View{Type: "section", Label: "Quick facts", Children: []pluginapi.View{
			{Type: "grid", ID: "detail-facts", GridColumns: 2, Children: children},
		}})
	}
	if len(value.ContainerItems) > 0 {
		out = append(out, containersSection(snapshot, value)...)
	}
	if detail.Kind == cluster.KindPods {
		out = append(out, podLogsSection(snapshot)...)
	}
	if len(value.Fields) > 0 {
		out = append(out, pluginapi.View{Type: "section", Label: "Metadata", Children: []pluginapi.View{detailFieldsGrid("detail-metadata", value.Fields, 12)}})
	}
	if len(value.Labels) > 0 {
		out = append(out, pluginapi.View{Type: "section", Label: "Labels", Children: []pluginapi.View{detailFieldsGrid("detail-labels", value.Labels, 12)}})
	}
	if len(value.Annotations) > 0 {
		out = append(out, pluginapi.View{Type: "section", Label: "Annotations (redacted)", Children: []pluginapi.View{detailFieldsGrid("detail-annotations", value.Annotations, 8)}})
	}
	if len(value.Conditions) > 0 {
		out = append(out, pluginapi.View{Type: "section", Label: "Conditions", Children: []pluginapi.View{
			{Type: "list", ID: "detail-conditions", Items: conditionItems(value.Conditions)},
		}})
	}
	if len(value.Owners) > 0 {
		out = append(out, pluginapi.View{Type: "section", Label: "Owners", Children: []pluginapi.View{detailFieldsGrid("detail-owners", value.Owners, 8)}})
	}
	if len(value.Events) > 0 {
		rows := make([]pluginapi.Item, 0, min(len(value.Events), 20))
		for _, event := range value.Events {
			if len(rows) >= 20 {
				break
			}
			item := resourceListItem(event, snapshot)
			item.Actions = []pluginapi.ItemAction{{
				ID: "view", Label: "View", ActionID: "detail:" + cluster.KindEvents + ":" + event.Namespace + ":" + event.Name,
			}}
			rows = append(rows, item)
		}
		out = append(out, pluginapi.View{Type: "section", Label: "Related events", Children: []pluginapi.View{
			{Type: "list", ID: "detail-events", Items: rows},
		}})
	}
	return out
}

func containersSection(snapshot viewSnapshot, detail *cluster.ResourceDetail) []pluginapi.View {
	children := []pluginapi.View{}
	items := make([]pluginapi.Item, 0, len(detail.ContainerItems))
	for _, container := range detail.ContainerItems {
		id := "container:" + container.Name
		title := clipText(container.Name, 80)
		subtitle := clipText(container.Image, 180)
		badge := clipText(compactBadgeStatus(container.State), 40)
		tone := container.Tone
		if tone == "" {
			tone = "accent"
		}
		fields := []pluginapi.ItemField{}
		if snapshot.detail != nil && snapshot.detail.Kind == cluster.KindPods {
			fields = append(fields,
				pluginapi.ItemField{Label: "Ready", Value: strconv.FormatBool(container.Ready)},
				pluginapi.ItemField{Label: "Restarts", Value: strconv.Itoa(container.Restarts)},
			)
		}
		actions := []pluginapi.ItemAction{}
		if snapshot.detail != nil && snapshot.detail.Kind == cluster.KindPods {
			actions = []pluginapi.ItemAction{
				{ID: "enter", Label: "Enter", ActionID: "pod-enter:" + container.Name, Tone: "accent", Disabled: !snapshot.canInsertTerminal},
				{ID: "logs", Label: "Logs", ActionID: "pod-logs-terminal:" + container.Name, Tone: "accent", Disabled: !snapshot.canInsertTerminal},
				{ID: "preview", Label: "Preview", ActionID: "pod-logs:" + container.Name},
			}
		}
		items = append(items, pluginapi.Item{ID: id, Title: title, Subtitle: subtitle, Badge: badge, Tone: tone, Fields: fields, Actions: actions})
	}
	description := "Container images and status"
	if snapshot.detail != nil && snapshot.detail.Kind == cluster.KindPods {
		description = "Enter a container or follow its logs in the terminal; commands are inserted for review and never auto-run."
	}
	children = append(children, pluginapi.View{Type: "list", ID: "containers", Items: items})
	if snapshot.detail != nil && snapshot.detail.Kind == cluster.KindPods && !snapshot.canInsertTerminal {
		children = append(children, pluginapi.View{Type: "text", Text: "Terminal actions are disabled because no active session terminal is available."})
	}
	return []pluginapi.View{{Type: "section", Label: "Containers", Description: description, Children: children}}
}

func podLogsSection(snapshot viewSnapshot) []pluginapi.View {
	children := []pluginapi.View{
		{Type: "text", Text: "Logs may contain sensitive information. Preview loads the last 100 lines / 32 KiB for one container."},
		{Type: "button", ID: "load-logs", Label: "Load logs", ActionID: "pod-logs", Tone: "secondary"},
	}
	if snapshot.podLoaded {
		children = append(children, pluginapi.View{Type: "badge", Text: "Container: " + clipText(snapshot.podContainer, 64), Tone: "accent"})
		if snapshot.podLogs == "" {
			children = append(children, pluginapi.View{Type: "empty", Text: "No log lines returned."})
		} else {
			children = append(children, pluginapi.View{Type: "log", ID: "pod-logs", Text: clipText(snapshot.podLogs, 32<<10)})
		}
	}
	if snapshot.podErr != nil {
		children = append(children, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.podErr.Message, 240)})
	}
	return []pluginapi.View{{Type: "section", Label: "Pod logs", Children: children}}
}

func detailFieldsGrid(id string, fields []cluster.ResourceField, limit int) pluginapi.View {
	children := make([]pluginapi.View, 0, min(len(fields), limit))
	for _, field := range fields {
		if len(children) >= limit {
			break
		}
		children = append(children, pluginapi.View{Type: "text", Label: clipText(field.Label, 64), Text: clipText(field.Value, 240)})
	}
	view := pluginapi.View{Type: "grid", ID: id, GridColumns: 2, Children: children}
	if len(fields) > limit {
		return pluginapi.View{Type: "stack", Children: []pluginapi.View{view, {Type: "text", Text: fmt.Sprintf("+%d more entries", len(fields)-limit)}}}
	}
	return view
}

func quickFacts(kind string, fields []cluster.ResourceField) []cluster.ResourceField {
	priorities := map[string][]string{
		cluster.KindPods:         {"Phase", "Ready", "Restarts", "Node", "Pod IP", "Created"},
		cluster.KindNodes:        {"Roles", "Version", "OS image", "CPU capacity", "Memory capacity", "Created"},
		cluster.KindDeployments:  {"Replicas", "Created"},
		cluster.KindStatefulSets: {"Service", "Created"},
		cluster.KindDaemonSets:   {"Created"},
		cluster.KindJobs:         {"Succeeded", "Failed", "Created"},
		cluster.KindCronJobs:     {"Schedule", "Created"},
		cluster.KindServices:     {"Type", "Cluster IP", "Created"},
		cluster.KindIngresses:    {"Hosts", "Class", "Created"},
		cluster.KindEvents:       {"Type", "Reason", "Object", "Count", "Created"},
	}
	byLabel := make(map[string]cluster.ResourceField, len(fields))
	for _, field := range fields {
		byLabel[field.Label] = field
	}
	out := make([]cluster.ResourceField, 0, 6)
	used := map[string]bool{}
	for _, label := range priorities[kind] {
		if field, ok := byLabel[label]; ok && strings.TrimSpace(field.Value) != "" && strings.TrimSpace(field.Value) != "-" {
			out = append(out, field)
			used[label] = true
			if len(out) >= 6 {
				break
			}
		}
	}
	if len(out) < 6 {
		for _, field := range fields {
			if used[field.Label] || field.Label == "UID" || field.Label == "Resource version" || field.Label == "Namespace" || strings.TrimSpace(field.Value) == "" || strings.TrimSpace(field.Value) == "-" {
				continue
			}
			out = append(out, field)
			if len(out) >= 6 {
				break
			}
		}
	}
	return out
}

func conditionItems(fields []cluster.ResourceField) []pluginapi.Item {
	items := make([]pluginapi.Item, 0, len(fields))
	for _, field := range fields {
		status, rest := field.Value, ""
		if parts := strings.SplitN(field.Value, " ", 2); len(parts) == 2 {
			status, rest = parts[0], parts[1]
		}
		tone := "warning"
		badge := status
		switch strings.ToLower(status) {
		case "true":
			tone, badge = "success", "True"
		case "false":
			tone, badge = "danger", "False"
		case "unknown":
			tone, badge = "warning", "Unknown"
		default:
			rest = field.Value
			badge = "Condition"
		}
		items = append(items, pluginapi.Item{
			ID: "condition:" + field.Label, Title: clipText(field.Label, 64),
			Description: clipText(rest, 240), Badge: badge, Tone: tone,
		})
	}
	return items
}

func filterAndSortResources(items []cluster.ResourceItem, query, healthFilter, sortBy string) ([]cluster.ResourceItem, int) {
	total := len(items)
	needle := strings.ToLower(strings.TrimSpace(cleanQuery(query)))
	filter := normalizeHealthFilter(healthFilter)
	out := make([]cluster.ResourceItem, 0, len(items))
	for _, item := range items {
		if filter != "all" && item.Health != filter {
			continue
		}
		if needle != "" {
			haystack := strings.ToLower(item.Name + " " + item.Namespace + " " + item.Status + " " + item.Subtitle)
			for _, field := range item.Summary {
				haystack += " " + strings.ToLower(field.Value)
			}
			for _, field := range item.Fields {
				if field.Label == "Reason" || field.Label == "Message" {
					haystack += " " + strings.ToLower(field.Value)
				}
			}
			if !strings.Contains(haystack, needle) {
				continue
			}
		}
		out = append(out, item)
	}
	switch normalizeSort(sortBy) {
	case "status":
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].Severity != out[j].Severity {
				return out[i].Severity > out[j].Severity
			}
			return lessResourceName(out[i], out[j])
		})
	case "newest":
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].AgeSeconds != out[j].AgeSeconds {
				return out[i].AgeSeconds < out[j].AgeSeconds
			}
			return lessResourceName(out[i], out[j])
		})
	case "restarts":
		sort.SliceStable(out, func(i, j int) bool {
			if out[i].Restarts != out[j].Restarts {
				return out[i].Restarts > out[j].Restarts
			}
			if out[i].Severity != out[j].Severity {
				return out[i].Severity > out[j].Severity
			}
			return lessResourceName(out[i], out[j])
		})
	default:
		sort.SliceStable(out, func(i, j int) bool { return lessResourceName(out[i], out[j]) })
	}
	return out, total
}

func lessResourceName(a, b cluster.ResourceItem) bool {
	an := strings.ToLower(a.Namespace + "/" + a.Name)
	bn := strings.ToLower(b.Namespace + "/" + b.Name)
	if an == bn {
		return a.Name < b.Name
	}
	return an < bn
}

func normalizeHealthFilter(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case cluster.HealthHealthy, cluster.HealthWarning, cluster.HealthDanger:
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "all"
	}
}

func normalizeSort(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "status", "newest", "restarts":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return "name"
	}
}

func cleanQuery(value any) string {
	text := stringValue(value)
	if len(text) > 128 {
		text = clipText(text, 128)
	}
	return text
}

func kindLabel(kind string) string {
	for _, item := range kindTabs {
		if item.Kind == kind {
			return item.Label
		}
	}
	if kind == "" {
		return "Resources"
	}
	return kind
}

func fallbackStatus(kind string) string {
	switch kind {
	case cluster.KindServices:
		return "ClusterIP"
	case cluster.KindIngresses:
		return "Ingress"
	case cluster.KindEvents:
		return "Normal"
	default:
		return "Unknown"
	}
}

func compactBadgeStatus(status string) string {
	switch status {
	case "CrashLoopBackOff":
		return "CrashLoop"
	case "ImagePullBackOff", "ErrImagePull":
		return "ImagePull"
	case "CreateContainerConfigError":
		return "ConfigErr"
	case "CreateContainerError", "RunContainerError":
		return "StartError"
	case "InvalidImageName":
		return "BadImage"
	case "ContainerCannotRun":
		return "CannotRun"
	case "ErrImageNeverPull":
		return "NoImage"
	case "RegistryUnavailable":
		return "Registry"
	case "SchedulingDisabled":
		return "Cordoned"
	default:
		return status
	}
}

func statusTone(status string) string {
	lower := strings.ToLower(status)
	switch {
	case strings.Contains(lower, "error"), strings.Contains(lower, "failed"), strings.Contains(lower, "crash"),
		strings.Contains(lower, "notready"), strings.Contains(lower, "unavailable"), strings.Contains(lower, "backoff"),
		strings.Contains(lower, "oomkilled"), strings.Contains(lower, "unknown"):
		return "danger"
	case strings.Contains(lower, "pending"), strings.Contains(lower, "suspend"), strings.Contains(lower, "terminating"),
		strings.Contains(lower, "disabled"), strings.Contains(lower, "progressing"), strings.Contains(lower, "warning"):
		return "warning"
	case strings.Contains(lower, "running"), strings.Contains(lower, "ready"), strings.Contains(lower, "active"),
		strings.Contains(lower, "succeeded"), strings.Contains(lower, "completed"), strings.Contains(lower, "normal"):
		return "success"
	default:
		return "accent"
	}
}

func clipText(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	cut := maxBytes
	for cut > 0 && value[cut]&0xc0 == 0x80 {
		cut--
	}
	return value[:cut] + "…"
}

// AllActionIDs returns all action IDs reachable from a view for regression
// tests and the read-only/terminal action surface check.
func AllActionIDs(view pluginapi.View) []string {
	set := map[string]bool{}
	var walk func(pluginapi.View)
	walk = func(v pluginapi.View) {
		if v.ActionID != "" {
			set[v.ActionID] = true
		}
		for _, tab := range v.Tabs {
			if tab.ActionID != "" {
				set[tab.ActionID] = true
			}
		}
		for _, item := range v.Items {
			if item.ActionID != "" {
				set[item.ActionID] = true
			}
			for _, action := range item.Actions {
				if action.ActionID != "" {
					set[action.ActionID] = true
				}
			}
		}
		for _, child := range v.Children {
			walk(child)
		}
	}
	walk(view)
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
