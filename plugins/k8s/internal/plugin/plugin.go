package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/k8s/internal/cluster"
)

type detailTarget struct {
	Kind      string
	Namespace string
	Name      string
}

type Service struct {
	mu sync.Mutex

	manager   *cluster.Manager
	cfg       cluster.Config
	active    string
	paused    bool
	data      cluster.ViewData
	hasData   bool
	detail    *detailTarget
	detailVal *cluster.ResourceDetail
	detailErr *cluster.ErrorInfo
	targets   map[string]detailTarget
	podLogs   string
	podLoaded bool
	podErr    *cluster.ErrorInfo
	globalErr *cluster.ErrorInfo
	revision  int64
	seq       uint64
}

func NewService(manager *cluster.Manager) *Service {
	return &Service{manager: manager, cfg: cluster.DefaultConfig(), active: cluster.KindOverview}
}

func ParseConfig(raw json.RawMessage) (cluster.Config, error) {
	cfg := cluster.DefaultConfig()
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" || strings.TrimSpace(string(raw)) == "{}" {
		return cfg, nil
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, fmt.Errorf("invalid Kubernetes plugin configuration")
	}
	return cfg.Normalize(), nil
}

func (s *Service) Configure(ctx context.Context, raw json.RawMessage) error {
	if s == nil || s.manager == nil {
		return errors.New("Kubernetes manager unavailable")
	}
	cfg, err := ParseConfig(raw)
	if err != nil {
		return err
	}
	if err := s.manager.Configure(ctx, cfg); err != nil {
		// Kubeconfig/context errors are recoverable in the panel; invalid
		// configuration JSON is the only fatal validation error.
		s.mu.Lock()
		s.cfg = s.manager.Config()
		info := cluster.ErrorInfoFrom(err)
		s.globalErr = &info
		s.data = cluster.ViewData{}
		s.hasData = false
		s.detail = nil
		s.detailVal = nil
		s.detailErr = nil
		s.targets = nil
		s.clearLogsLocked()
		s.seq++
		s.mu.Unlock()
		return nil
	}
	s.mu.Lock()
	s.cfg = s.manager.Config()
	s.data = cluster.ViewData{}
	s.hasData = false
	s.detail = nil
	s.detailVal = nil
	s.detailErr = nil
	s.targets = nil
	s.podLogs = ""
	s.podLoaded = false
	s.podErr = nil
	s.globalErr = nil
	s.seq++
	s.mu.Unlock()
	return nil
}

func (s *Service) Close() {
	if s != nil && s.manager != nil {
		s.manager.Close()
	}
}

func (s *Service) HandleUI(ctx context.Context, req pluginapi.UIRequest) (pluginapi.UIResponse, error) {
	if s == nil || s.manager == nil {
		return pluginapi.UIResponse{}, errors.New("Kubernetes service unavailable")
	}
	var event pluginapi.UIEvent
	switch req.Action {
	case "config":
		if err := s.Configure(ctx, req.Value); err != nil {
			return pluginapi.UIResponse{}, err
		}
		if s.pathConfigured() && !s.isPaused() {
			s.refresh(ctx)
		}
	case "open":
		if s.pathConfigured() && !s.isPaused() {
			s.refresh(ctx)
		}
	case "event":
		if len(req.Value) > 0 {
			_ = json.Unmarshal(req.Value, &event)
		}
		switch event.Kind {
		case "refresh":
			if s.pathConfigured() && !s.isPaused() {
				s.refresh(ctx)
			}
		case "action":
			s.handleAction(ctx, event)
		}
	}
	return s.view(), nil
}

func (s *Service) pathConfigured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.cfg.KubeconfigPath) != ""
}

func (s *Service) isPaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused
}

func (s *Service) handleAction(ctx context.Context, event pluginapi.UIEvent) {
	payload := eventPayload(event)
	action := strings.TrimSpace(event.Action)
	if action == "" {
		action = strings.TrimSpace(payload.ActionID)
	}
	if action == "" {
		return
	}
	switch {
	case action == "toggle-pause":
		s.mu.Lock()
		s.paused = !s.paused
		paused := s.paused
		s.mu.Unlock()
		if !paused && s.pathConfigured() {
			s.refresh(ctx)
		}
	case action == "refresh":
		if !s.isPaused() && s.pathConfigured() {
			s.refresh(ctx)
		}
	case action == "refresh-detail":
		if !s.isPaused() {
			s.refreshDetail(ctx)
		}
	case action == "apply-selection":
		s.applySelection(ctx, payload.Values["context"], payload.Values["namespace"])
	case action == "select-context":
		s.applySelection(ctx, payload.Values["context"], nil)
	case action == "select-namespace":
		s.applySelection(ctx, nil, payload.Values["namespace"])
	case action == "connect-kubeconfig":
		path := stringValue(payload.Values["kubeconfigPath"])
		if path == "" {
			path = stringValue(payload.Values["path"])
		}
		s.connectKubeconfig(ctx, path)
	case action == "reload-kubeconfig":
		s.reloadKubeconfig(ctx)
	case strings.HasPrefix(action, "view:"):
		kind := strings.TrimPrefix(action, "view:")
		if !cluster.ValidKind(kind) {
			return
		}
		s.mu.Lock()
		s.active = kind
		s.detail = nil
		s.detailVal = nil
		s.detailErr = nil
		s.clearLogsLocked()
		s.seq++
		s.mu.Unlock()
		if !s.isPaused() && s.pathConfigured() {
			s.refresh(ctx)
		}
	case strings.HasPrefix(action, "detail:"):
		parts := strings.SplitN(action, ":", 4)
		if len(parts) != 4 || !cluster.ValidResourceKind(parts[1]) {
			return
		}
		target := &detailTarget{Kind: parts[1], Namespace: parts[2], Name: parts[3]}
		if target.Name == "" {
			return
		}
		s.mu.Lock()
		s.detail = target
		s.detailVal = nil
		s.detailErr = nil
		s.clearLogsLocked()
		s.seq++
		s.mu.Unlock()
		s.refreshDetail(ctx)
	case action == "detail":
		s.mu.Lock()
		target, ok := s.targets[payload.ItemID]
		s.mu.Unlock()
		if !ok {
			return
		}
		s.mu.Lock()
		s.detail = &target
		s.detailVal = nil
		s.detailErr = nil
		s.clearLogsLocked()
		s.seq++
		s.mu.Unlock()
		s.refreshDetail(ctx)
	case action == "back":
		s.mu.Lock()
		s.detail = nil
		s.detailVal = nil
		s.detailErr = nil
		s.clearLogsLocked()
		s.seq++
		s.mu.Unlock()
		if !s.isPaused() && s.pathConfigured() {
			s.refresh(ctx)
		}
	case action == "pod-logs":
		s.loadPodLogs(ctx)
	}
}

type actionPayload struct {
	ActionID string         `json:"actionId"`
	ItemID   string         `json:"itemId"`
	Values   map[string]any `json:"values"`
}

func eventPayload(event pluginapi.UIEvent) actionPayload {
	var payload actionPayload
	if len(event.Value) > 0 {
		_ = json.Unmarshal(event.Value, &payload)
	}
	if payload.Values == nil {
		payload.Values = map[string]any{}
	}
	return payload
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func (s *Service) applySelection(ctx context.Context, contextValue, namespaceValue any) {
	contextName := stringValue(contextValue)
	namespaceName := stringValue(namespaceValue)
	s.mu.Lock()
	currentCfg := s.cfg
	s.mu.Unlock()
	if contextName != "" && contextName != currentCfg.Context {
		if err := s.manager.SwitchContext(ctx, contextName); err != nil {
			s.setGlobalError(err)
			return
		}
		// A namespace from the previous context is never trusted. Start with
		// all namespaces allowed by the new context; the next refresh replaces
		// the namespace options with only names the API server returns.
		_ = s.manager.SelectNamespace(cluster.NamespaceAll)
	} else if namespaceName != "" {
		if err := s.manager.SelectNamespace(namespaceName); err != nil {
			s.setGlobalError(err)
			return
		}
	}
	s.mu.Lock()
	s.cfg = s.manager.Config()
	s.globalErr = nil
	s.detail = nil
	s.detailVal = nil
	s.detailErr = nil
	s.targets = nil
	s.clearLogsLocked()
	s.seq++
	s.mu.Unlock()
	if !s.isPaused() {
		s.refresh(ctx)
	}
}

func (s *Service) connectKubeconfig(ctx context.Context, path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		s.setGlobalError(&cluster.Error{Kind: cluster.ErrKubeconfig, Op: "load kubeconfig", Message: "select an explicit kubeconfig path"})
		return
	}
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	cfg.KubeconfigPath = path
	cfg.Context = ""
	cfg.Namespace = ""
	cfg.ShowAllNamespaces = false
	if err := s.manager.Configure(ctx, cfg.Normalize()); err != nil {
		s.mu.Lock()
		s.cfg = s.manager.Config()
		s.mu.Unlock()
		s.setGlobalError(err)
		return
	}
	s.mu.Lock()
	s.cfg = s.manager.Config()
	s.globalErr = nil
	s.data = cluster.ViewData{}
	s.hasData = false
	s.detail = nil
	s.detailVal = nil
	s.detailErr = nil
	s.targets = nil
	s.clearLogsLocked()
	s.seq++
	s.mu.Unlock()
	if !s.isPaused() {
		s.refresh(ctx)
	}
}

func (s *Service) reloadKubeconfig(ctx context.Context) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	if strings.TrimSpace(cfg.KubeconfigPath) == "" {
		s.setGlobalError(&cluster.Error{Kind: cluster.ErrKubeconfig, Op: "load kubeconfig", Message: "select an explicit kubeconfig path"})
		return
	}
	if err := s.manager.Configure(ctx, cfg); err != nil {
		s.mu.Lock()
		s.cfg = s.manager.Config()
		s.mu.Unlock()
		s.setGlobalError(err)
		return
	}
	s.mu.Lock()
	s.cfg = s.manager.Config()
	s.globalErr = nil
	s.seq++
	s.mu.Unlock()
	if !s.isPaused() {
		s.refresh(ctx)
	}
}

func (s *Service) setGlobalError(err error) {
	info := cluster.ErrorInfoFrom(err)
	s.mu.Lock()
	s.globalErr = &info
	s.seq++
	s.mu.Unlock()
}

func (s *Service) refresh(ctx context.Context) {
	s.mu.Lock()
	detail := s.detail
	s.mu.Unlock()
	if detail != nil {
		s.refreshDetail(ctx)
		return
	}
	s.mu.Lock()
	kind := s.active
	seq := s.seq
	s.mu.Unlock()
	data, err := s.manager.ViewData(ctx, kind)
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq != s.seq {
		return
	}
	s.cfg = s.manager.Config()
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			info := cluster.ErrorInfoFrom(err)
			s.globalErr = &info
		}
		return
	}
	s.globalErr = nil
	s.data = data
	s.hasData = true
	s.active = data.ActiveKind
	s.targets = rebuildTargets(data.Items)
}

func rebuildTargets(items []cluster.ResourceItem) map[string]detailTarget {
	out := make(map[string]detailTarget, len(items))
	for _, item := range items {
		out[detailID(item.Kind, item.Namespace, item.Name)] = detailTarget{Kind: item.Kind, Namespace: item.Namespace, Name: item.Name}
	}
	return out
}

func detailID(kind, namespace, name string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + namespace + "\x00" + name))
	return fmt.Sprintf("%x", sum[:10])
}

func (s *Service) refreshDetail(ctx context.Context) {
	s.mu.Lock()
	target := s.detail
	seq := s.seq
	s.mu.Unlock()
	if target == nil {
		return
	}
	detail, err := s.manager.Detail(ctx, target.Kind, target.Namespace, target.Name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq != s.seq {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		info := cluster.ErrorInfoFrom(err)
		s.detailErr = &info
		return
	}
	s.detailErr = nil
	s.detailVal = &detail
}

func (s *Service) loadPodLogs(ctx context.Context) {
	s.mu.Lock()
	target := s.detail
	if target == nil || target.Kind != cluster.KindPods {
		s.mu.Unlock()
		return
	}
	seq := s.seq
	s.mu.Unlock()
	logs, err := s.manager.PodLogs(ctx, target.Namespace, target.Name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq != s.seq || s.detail == nil || *s.detail != *target {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		info := cluster.ErrorInfoFrom(err)
		s.podErr = &info
		return
	}
	s.podErr = nil
	s.podLogs = cluster.BoundedLogs(logs)
	s.podLoaded = true
}

func (s *Service) clearLogsLocked() {
	s.podLogs = ""
	s.podLoaded = false
	s.podErr = nil
}

func (s *Service) view() pluginapi.UIResponse {
	s.mu.Lock()
	s.revision++
	snapshot := viewSnapshot{
		revision: s.revision, cfg: s.cfg, active: s.active, paused: s.paused,
		data: cloneViewData(s.data), hasData: s.hasData,
		detail: cloneDetailTarget(s.detail), detailVal: cloneDetail(s.detailVal),
		detailErr: cloneErrorInfo(s.detailErr), podLogs: s.podLogs, podLoaded: s.podLoaded,
		podErr: cloneErrorInfo(s.podErr), globalErr: cloneErrorInfo(s.globalErr),
		targets: cloneTargets(s.targets),
	}
	s.mu.Unlock()
	view := buildView(snapshot)
	refreshMs := 0
	if snapshot.cfg.KubeconfigPath != "" && !snapshot.paused && (snapshot.globalErr == nil || (snapshot.globalErr.Kind != "kubeconfig" && snapshot.globalErr.Kind != "context")) {
		refreshMs = snapshot.cfg.RefreshIntervalSeconds * 1000
	}
	view.RefreshMs = refreshMs
	return pluginapi.UIResponse{Revision: snapshot.revision, Title: "Kubernetes", View: view}
}

func cloneTargets(in map[string]detailTarget) map[string]detailTarget {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]detailTarget, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneErrorInfo(in *cluster.ErrorInfo) *cluster.ErrorInfo {
	if in == nil {
		return nil
	}
	copy := *in
	return &copy
}

func cloneDetailTarget(in *detailTarget) *detailTarget {
	if in == nil {
		return nil
	}
	copy := *in
	return &copy
}

func cloneDetail(in *cluster.ResourceDetail) *cluster.ResourceDetail {
	if in == nil {
		return nil
	}
	copy := *in
	copy.Fields = append([]cluster.ResourceField(nil), in.Fields...)
	copy.Labels = append([]cluster.ResourceField(nil), in.Labels...)
	copy.Annotations = append([]cluster.ResourceField(nil), in.Annotations...)
	copy.Conditions = append([]cluster.ResourceField(nil), in.Conditions...)
	copy.Containers = append([]cluster.ResourceField(nil), in.Containers...)
	copy.Owners = append([]cluster.ResourceField(nil), in.Owners...)
	copy.Events = append([]cluster.ResourceItem(nil), in.Events...)
	return &copy
}

func cloneViewData(in cluster.ViewData) cluster.ViewData {
	out := in
	out.Contexts = append([]string(nil), in.Contexts...)
	out.Namespaces = append([]string(nil), in.Namespaces...)
	out.Items = append([]cluster.ResourceItem(nil), in.Items...)
	if in.Overview != nil {
		copy := *in.Overview
		copy.Counts = append([]cluster.OverviewCount(nil), in.Overview.Counts...)
		copy.RecentEvents = append([]cluster.ResourceItem(nil), in.Overview.RecentEvents...)
		copy.Warnings = append([]cluster.ErrorInfo(nil), in.Overview.Warnings...)
		out.Overview = &copy
	}
	out.NamespaceError = cloneErrorInfo(in.NamespaceError)
	out.Error = cloneErrorInfo(in.Error)
	return out
}
