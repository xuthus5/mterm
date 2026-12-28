package plugin

import (
	"sort"
	"strings"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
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
	podErr            *cluster.ErrorInfo
	globalErr         *cluster.ErrorInfo
	targets           map[string]detailTarget
}

var kindButtons = []struct {
	Kind  string
	Label string
}{
	{cluster.KindOverview, "Overview"},
	{cluster.KindNodes, "Nodes"},
	{cluster.KindDeployments, "Deployments"},
	{cluster.KindStatefulSets, "StatefulSets"},
	{cluster.KindDaemonSets, "DaemonSets"},
	{cluster.KindJobs, "Jobs"},
	{cluster.KindCronJobs, "CronJobs"},
	{cluster.KindPods, "Pods"},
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
	} else if !snapshot.remote && snapshot.cfg.KubeconfigPath == "" {
		statusTone, statusText = "warning", "Setup required"
	}
	toggleLabel := "Pause"
	if snapshot.paused {
		toggleLabel = "Resume"
	}
	reloadLabel, reloadAction := "Reload kubeconfig", "reload-kubeconfig"
	if snapshot.remote {
		reloadLabel = "Reload contexts"
	}
	reloadDisabled := !snapshot.remote && snapshot.cfg.KubeconfigPath == ""
	if snapshot.remote {
		reloadDisabled = !snapshot.connected
	}
	refreshDisabled := snapshot.paused || (!snapshot.remote && snapshot.cfg.KubeconfigPath == "") || (snapshot.remote && !snapshot.connected)
	page.Children = append(page.Children, pluginapi.View{Type: "toolbar", Children: []pluginapi.View{
		{Type: "badge", Text: statusText, Tone: statusTone},
		{Type: "button", ID: "toggle-pause", Label: toggleLabel, ActionID: "toggle-pause", Tone: "secondary"},
		{Type: "button", ID: "refresh", Label: "Refresh", ActionID: "refresh", Tone: "primary", Disabled: refreshDisabled},
		{Type: "button", ID: "reload", Label: reloadLabel, ActionID: reloadAction, Tone: "secondary", Disabled: reloadDisabled},
	}})
	if permissionRequired {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "warning", Text: "Grant Session Context and Remote Kubernetes Read permissions to inspect the SSH session; local kubeconfig is not substituted."})
	} else if snapshot.remote && !snapshot.connected {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "danger", Text: "Remote SSH session is disconnected; local kubeconfig is not used."})
	} else if snapshot.globalErr != nil {
		page.Children = append(page.Children, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.globalErr.Message, 240)})
	}
	if snapshot.remote {
		target := "Remote SSH"
		if snapshot.targetLabel != "" {
			target += " · " + snapshot.targetLabel
		}
		page.Children = append(page.Children, pluginapi.View{Type: "text", Label: "Target", Text: clipText(target, 200)})
	}
	if !snapshot.remote && (strings.TrimSpace(snapshot.cfg.KubeconfigPath) == "" || snapshot.globalErr != nil && snapshot.globalErr.Kind == "kubeconfig") {
		page.Children = append(page.Children, setupView(snapshot)...)
		return page
	}
	if snapshot.remote && (permissionRequired || !snapshot.connected) {
		return page
	}
	page.Children = append(page.Children, selectionView(snapshot)...)
	page.Children = append(page.Children, kindToolbar(snapshot.active))
	if snapshot.detail != nil {
		page.Children = append(page.Children, detailView(snapshot)...)
		return page
	}
	page.Children = append(page.Children, listView(snapshot)...)
	return page
}

func setupView(snapshot viewSnapshot) []pluginapi.View {
	description := "Select an explicit kubeconfig path. The plugin does not scan the home directory or read a default kubeconfig automatically."
	return []pluginapi.View{{
		Type: "card", Children: []pluginapi.View{
			{Type: "text", Label: "Kubeconfig required", Text: description},
			{Type: "form", ID: "kubeconfig-form", Children: []pluginapi.View{
				{Type: "text_input", ID: "kubeconfigPath", Label: "Kubeconfig path", Value: snapshot.cfg.KubeconfigPath, Placeholder: "/home/user/.kube/config"},
				{Type: "button", ID: "connect", Label: "Connect", ActionID: "connect-kubeconfig", Tone: "primary"},
			}},
		},
	}}
}

func selectionView(snapshot viewSnapshot) []pluginapi.View {
	contextOptions := make([]pluginapi.Option, 0, len(snapshot.data.Contexts))
	for _, name := range snapshot.data.Contexts {
		contextOptions = append(contextOptions, pluginapi.Option{Value: name, Label: name})
	}
	namespaces := append([]string(nil), snapshot.data.Namespaces...)
	namespaceOptions := []pluginapi.Option{{Value: cluster.NamespaceAll, Label: "All namespaces"}}
	for _, name := range namespaces {
		namespaceOptions = append(namespaceOptions, pluginapi.Option{Value: name, Label: name})
	}
	selectedNamespace := snapshot.cfg.Namespace
	if snapshot.cfg.ShowAllNamespaces || selectedNamespace == "" {
		selectedNamespace = cluster.NamespaceAll
	}
	children := []pluginapi.View{
		{Type: "select", ID: "context", Label: "Context", Value: snapshot.cfg.Context, Options: contextOptions},
		{Type: "select", ID: "namespace", Label: "Namespace", Value: selectedNamespace, Options: namespaceOptions},
		{Type: "button", ID: "apply-selection", Label: "Apply selection", ActionID: "apply-selection", Tone: "primary"},
	}
	if !snapshot.remote {
		children = append(children,
			pluginapi.View{Type: "text_input", ID: "kubeconfigPath", Label: "Kubeconfig path", Value: snapshot.cfg.KubeconfigPath},
			pluginapi.View{Type: "button", ID: "connect", Label: "Connect", ActionID: "connect-kubeconfig", Tone: "secondary"},
		)
	}
	out := []pluginapi.View{{Type: "card", Children: []pluginapi.View{{Type: "form", ID: "cluster-selection", Children: children}}}}
	if snapshot.data.NamespaceError != nil {
		out = append(out, pluginapi.View{Type: "banner", Tone: "warning", Text: "Namespace list unavailable: " + clipText(snapshot.data.NamespaceError.Message, 200)})
	}
	return out
}

func kindToolbar(active string) pluginapi.View {
	children := make([]pluginapi.View, 0, len(kindButtons))
	for _, item := range kindButtons {
		tone := "secondary"
		if item.Kind == active {
			tone = "primary"
		}
		children = append(children, pluginapi.View{
			Type: "button", ID: "view-" + item.Kind, Label: item.Label, ActionID: "view:" + item.Kind, Tone: tone,
		})
	}
	return pluginapi.View{Type: "toolbar", ID: "resource-kinds", Children: children}
}

func listView(snapshot viewSnapshot) []pluginapi.View {
	if !snapshot.hasData {
		return []pluginapi.View{{Type: "text", Text: "Loading…"}}
	}
	if snapshot.data.ActiveKind == cluster.KindOverview {
		return overviewView(snapshot.data)
	}
	out := []pluginapi.View{}
	if snapshot.data.Error != nil {
		out = append(out, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.data.Error.Message, 240)})
	}
	if snapshot.data.Truncated || len(snapshot.data.Items) > 80 {
		out = append(out, pluginapi.View{Type: "banner", Tone: "warning", Text: "Showing a bounded subset of resources; refine by namespace or reload."})
	}
	if snapshot.data.Error != nil && len(snapshot.data.Items) == 0 {
		return out
	}
	if len(snapshot.data.Items) == 0 {
		out = append(out, pluginapi.View{Type: "empty", Text: "No resources in this view."})
		return out
	}
	items := make([]pluginapi.Item, 0, min(len(snapshot.data.Items), 80))
	for _, resource := range snapshot.data.Items {
		if len(items) >= 80 {
			break
		}
		fields := make([]pluginapi.ItemField, 0, 2)
		for _, field := range resource.Fields {
			if len(fields) >= 2 {
				break
			}
			fields = append(fields, pluginapi.ItemField{Label: clipText(field.Label, 24), Value: clipText(field.Value, 100)})
		}
		namespace := resource.Namespace
		if namespace == "" {
			namespace = "-"
		}
		targetID := detailID(resource.Kind, resource.Namespace, resource.Name)
		items = append(items, pluginapi.Item{
			ID: targetID, Title: clipText(resource.Name, 128),
			Subtitle: clipText(namespace, 80), Badge: clipText(resource.Status, 40), Tone: statusTone(resource.Status),
			ActionID: "detail", Fields: fields,
		})
	}
	out = append(out, pluginapi.View{Type: "list", ID: "resources", Items: items})
	return out
}

func overviewView(data cluster.ViewData) []pluginapi.View {
	out := []pluginapi.View{}
	if data.Overview == nil {
		if data.Error != nil {
			out = append(out, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(data.Error.Message, 240)})
		}
		return out
	}
	cards := make([]pluginapi.View, 0, len(data.Overview.Counts))
	for _, count := range data.Overview.Counts {
		cards = append(cards, pluginapi.View{Type: "card", Children: []pluginapi.View{
			{Type: "text", Label: count.Label, Text: count.Value},
		}})
	}
	if len(cards) > 0 {
		out = append(out, pluginapi.View{Type: "row", Children: cards})
	}
	for _, warning := range data.Overview.Warnings {
		out = append(out, pluginapi.View{Type: "banner", Tone: "warning", Text: clipText(warning.Message, 200)})
	}
	if len(data.Overview.RecentEvents) > 0 {
		rows := make([][]string, 0, len(data.Overview.RecentEvents))
		for _, event := range data.Overview.RecentEvents {
			reason, when, message := "", "-", ""
			for _, field := range event.Fields {
				switch field.Label {
				case "Reason":
					reason = clipText(field.Value, 60)
				case "Time":
					when = clipText(field.Value, 24)
				case "Message":
					message = clipText(field.Value, 120)
				}
			}
			rows = append(rows, []string{when, clipText(event.Status, 24), clipText(reason, 60), clipText(event.Subtitle, 100), message})
		}
		out = append(out, pluginapi.View{Type: "section", Label: "Recent events", Children: []pluginapi.View{{
			Type: "table", ID: "recent-events", Columns: []pluginapi.Column{
				{Label: "Time", Width: 52}, {Label: "Type", Width: 48}, {Label: "Reason", Width: 80}, {Label: "Object", Width: 120}, {Label: "Message", Grow: 1},
			}, Rows: rows,
		}}})
	}
	if len(out) == 0 {
		out = append(out, pluginapi.View{Type: "empty", Text: "No overview data."})
	}
	return out
}

func detailView(snapshot viewSnapshot) []pluginapi.View {
	out := []pluginapi.View{{
		Type: "toolbar", Children: []pluginapi.View{
			{Type: "button", ID: "back", Label: "Back", ActionID: "back", Tone: "secondary"},
			{Type: "button", ID: "refresh-detail", Label: "Refresh details", ActionID: "refresh-detail", Tone: "primary", Disabled: snapshot.paused},
		},
	}}
	title := strings.ToUpper(snapshot.detail.Kind[:1]) + snapshot.detail.Kind[1:]
	if snapshot.detail.Namespace != "" && snapshot.detail.Namespace != cluster.NamespaceAll {
		title += " · " + snapshot.detail.Namespace
	}
	title += " · " + snapshot.detail.Name
	out = append(out, pluginapi.View{Type: "text", Label: clipText(title, 240)})
	if snapshot.detailErr != nil {
		out = append(out, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.detailErr.Message, 240)})
		return out
	}
	detail := snapshot.detailVal
	if detail == nil {
		out = append(out, pluginapi.View{Type: "text", Text: "Loading…"})
		return out
	}
	if detail.Truncated {
		out = append(out, pluginapi.View{Type: "banner", Tone: "warning", Text: "Some fields were redacted or truncated."})
	}
	if len(detail.Fields) > 0 {
		out = append(out, keyValueSection("Metadata", detail.Fields, 128, 240))
	}
	if len(detail.Labels) > 0 {
		out = append(out, keyValueSection("Labels", detail.Labels, 128, 160))
	}
	if len(detail.Annotations) > 0 {
		out = append(out, keyValueSection("Annotations (redacted)", detail.Annotations, 128, 180))
	}
	if len(detail.Conditions) > 0 {
		out = append(out, keyValueSection("Conditions", detail.Conditions, 128, 220))
	}
	if len(detail.Containers) > 0 {
		out = append(out, keyValueSection("Containers", detail.Containers, 128, 220))
	}
	if len(detail.Owners) > 0 {
		out = append(out, keyValueSection("Owners", detail.Owners, 128, 180))
	}
	if len(detail.Events) > 0 {
		rows := make([][]string, 0, min(len(detail.Events), 20))
		for _, event := range detail.Events {
			if len(rows) >= 20 {
				break
			}
			reason, when, message := "", "-", ""
			for _, field := range event.Fields {
				switch field.Label {
				case "Reason":
					reason = clipText(field.Value, 50)
				case "Time":
					when = clipText(field.Value, 20)
				case "Message":
					message = clipText(field.Value, 160)
				}
			}
			rows = append(rows, []string{when, clipText(event.Status, 20), reason, message})
		}
		out = append(out, pluginapi.View{Type: "section", Label: "Related events", Children: []pluginapi.View{{
			Type: "table", ID: "detail-events", Columns: []pluginapi.Column{
				{Label: "Time", Width: 48}, {Label: "Type", Width: 44}, {Label: "Reason", Width: 72}, {Label: "Message", Grow: 1},
			}, Rows: rows,
		}}})
	}
	if snapshot.detail.Kind == cluster.KindPods {
		out = append(out, pluginapi.View{Type: "section", Label: "Pod logs", Children: []pluginapi.View{
			{Type: "text", Text: "Logs may contain sensitive information. Only the last 100 lines / 32 KiB are requested after you click Load logs."},
			{Type: "button", ID: "load-logs", Label: "Load logs", ActionID: "pod-logs", Tone: "secondary"},
		}})
		if snapshot.podErr != nil {
			out = append(out, pluginapi.View{Type: "banner", Tone: "danger", Text: clipText(snapshot.podErr.Message, 240)})
		} else if snapshot.podLoaded {
			if snapshot.podLogs == "" {
				out = append(out, pluginapi.View{Type: "empty", Text: "No log lines returned."})
			} else {
				out = append(out, pluginapi.View{Type: "log", ID: "pod-logs", Text: clipText(snapshot.podLogs, 32<<10)})
			}
		}
	}
	return out
}

func keyValueSection(title string, fields []cluster.ResourceField, max int, valueBytes int) pluginapi.View {
	rows := make([][]string, 0, min(len(fields), max))
	for _, field := range fields {
		if len(rows) >= max {
			break
		}
		rows = append(rows, []string{clipText(field.Label, 48), clipText(field.Value, valueBytes)})
	}
	return pluginapi.View{Type: "section", Label: title, Children: []pluginapi.View{{
		Type: "table", ID: strings.ToLower(strings.ReplaceAll(title, " ", "-")),
		Columns: []pluginapi.Column{{Label: "Field", Width: 128}, {Label: "Value", Grow: 1}}, Rows: rows,
	}}}
}

func statusTone(status string) string {
	lower := strings.ToLower(status)
	switch {
	case strings.Contains(lower, "error"), strings.Contains(lower, "failed"), strings.Contains(lower, "crash"), strings.Contains(lower, "notready"), strings.Contains(lower, "unknown"):
		return "danger"
	case strings.Contains(lower, "pending"), strings.Contains(lower, "suspend"), strings.Contains(lower, "terminating"), strings.Contains(lower, "disabled"):
		return "warning"
	case strings.Contains(lower, "running"), strings.Contains(lower, "ready"), strings.Contains(lower, "active"), strings.Contains(lower, "succeeded"), strings.Contains(lower, "normal"):
		return "success"
	default:
		return "secondary"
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

// AllActionIDs returns all action IDs in a view for read-only regression tests.
func AllActionIDs(view pluginapi.View) []string {
	set := map[string]bool{}
	var walk func(pluginapi.View)
	walk = func(v pluginapi.View) {
		if v.ActionID != "" {
			set[v.ActionID] = true
		}
		for _, item := range v.Items {
			if item.ActionID != "" {
				set[item.ActionID] = true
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
