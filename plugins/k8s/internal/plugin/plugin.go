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

type sessionTarget struct {
	key               string
	remote            bool
	permissionMissing bool
	sessionKey        string
	hostID            string
	hostName          string
	connected         bool
}

type sessionState struct {
	target           sessionTarget
	remote           *cluster.RemoteManager
	cfg              cluster.Config
	active           string
	paused           bool
	data             cluster.ViewData
	hasData          bool
	detail           *detailTarget
	detailVal        *cluster.ResourceDetail
	detailErr        *cluster.ErrorInfo
	targets          map[string]detailTarget
	items            map[string]cluster.ResourceItem
	query            string
	healthFilter     string
	sortBy           string
	reveal           int
	formEpoch        int
	relation         *relationFilter
	changeKubeconfig bool
	podLogs          string
	podLoaded        bool
	podErr           *cluster.ErrorInfo
	podContainer     string
	terminalNotice   string
	terminalTone     string
	globalErr        *cluster.ErrorInfo
	seq              uint64
}

type relationFilter struct {
	SourceKind    string
	SourceName    string
	Namespace     string
	LabelSelector string
	FieldSelector string
}

type TerminalInserter interface {
	Insert(ctx context.Context, sessionKey, text string) error
}

type Service struct {
	mu          sync.Mutex
	localLoadMu sync.Mutex

	local         *cluster.Manager
	remoteFactory func(sessionKey string) cluster.RemoteSource
	terminal      TerminalInserter
	cfg           cluster.Config
	localErr      *cluster.ErrorInfo
	localLoaded   bool
	states        map[string]*sessionState
	revision      int64
	closed        bool
}

func NewService(manager *cluster.Manager) *Service {
	return NewServiceWithRemote(manager, nil)
}

func NewServiceWithRemote(manager *cluster.Manager, factory func(sessionKey string) cluster.RemoteSource) *Service {
	return &Service{
		local: manager, remoteFactory: factory, cfg: cluster.DefaultConfig(),
		states: map[string]*sessionState{},
	}
}

func (s *Service) SetTerminalInserter(inserter TerminalInserter) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.terminal = inserter
	s.mu.Unlock()
}

func (s *Service) configureLocalLocked(ctx context.Context, cfg cluster.Config) error {
	s.mu.Lock()
	local := s.local
	closed := s.closed
	s.mu.Unlock()
	if closed || local == nil {
		err := &cluster.Error{Kind: cluster.ErrKubeconfig, Message: "local Kubernetes manager is unavailable"}
		s.mu.Lock()
		s.localLoaded = true
		info := cluster.ErrorInfoFrom(err)
		s.localErr = &info
		s.mu.Unlock()
		return err
	}
	err := local.Configure(ctx, cfg)
	s.mu.Lock()
	s.localLoaded = true
	if err != nil {
		info := cluster.ErrorInfoFrom(err)
		s.localErr = &info
	} else {
		s.localErr = nil
	}
	s.mu.Unlock()
	return err
}

func (s *Service) configureLocal(ctx context.Context, cfg cluster.Config) error {
	s.localLoadMu.Lock()
	defer s.localLoadMu.Unlock()
	return s.configureLocalLocked(ctx, cfg)
}

func (s *Service) ensureLocalConfigured(ctx context.Context, cfg cluster.Config) error {
	s.mu.Lock()
	loaded := s.localLoaded
	s.mu.Unlock()
	if loaded {
		return nil
	}
	s.localLoadMu.Lock()
	defer s.localLoadMu.Unlock()
	s.mu.Lock()
	loaded = s.localLoaded
	s.mu.Unlock()
	if loaded {
		return nil
	}
	return s.configureLocalLocked(ctx, cfg)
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

func targetForSession(session *pluginapi.SessionInfo) sessionTarget {
	if session == nil || strings.TrimSpace(session.Key) == "" {
		return sessionTarget{key: "local"}
	}
	key := strings.TrimSpace(session.Key)
	if session.Remote {
		hostID := strings.TrimSpace(session.HostID)
		if hostID == "" {
			return sessionTarget{
				key: "remote-permission:" + key, remote: true, permissionMissing: true, sessionKey: key,
			}
		}
		label := strings.TrimSpace(session.HostName)
		if label == "" {
			label = strings.TrimSpace(session.Title)
		}
		if label == "" {
			label = hostID
		}
		return sessionTarget{
			key: "remote:" + key + ":" + hostID, remote: true, sessionKey: key,
			hostID: hostID, hostName: label, connected: session.Connected,
		}
	}
	return sessionTarget{key: "local", sessionKey: key, connected: session.Connected}
}

func (s *Service) stateFor(session *pluginapi.SessionInfo) *sessionState {
	if s == nil {
		return nil
	}
	target := targetForSession(session)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if s.states == nil {
		s.states = map[string]*sessionState{}
	}
	if state := s.states[target.key]; state != nil {
		if state.target.remote {
			state.target.hostName = target.hostName
			state.target.connected = target.connected
			state.target.sessionKey = target.sessionKey
			state.target.permissionMissing = target.permissionMissing
		} else {
			state.target.connected = target.connected
			state.target.sessionKey = target.sessionKey
		}
		return state
	}
	state := &sessionState{target: target, active: cluster.KindOverview, sortBy: "name", reveal: defaultReveal}
	if target.remote {
		if target.permissionMissing {
			info := cluster.ErrorInfo{Kind: "session", Message: "Session Context permission is required to read the current SSH session"}
			state.globalErr = &info
			s.states[target.key] = state
			return state
		}
		state.cfg = cluster.DefaultConfig()
		state.cfg.RefreshIntervalSeconds = s.cfg.RefreshIntervalSeconds
		if s.remoteFactory == nil {
			info := cluster.ErrorInfo{Kind: "session", Message: "remote session support is unavailable; update the plugin and mterm"}
			state.globalErr = &info
		} else {
			state.remote = cluster.NewRemoteManager(s.remoteFactory(target.sessionKey))
			state.remote.SetRefreshInterval(s.cfg.RefreshIntervalSeconds)
			state.cfg = state.remote.Config()
		}
	} else {
		state.cfg = s.cfg
		if s.localErr != nil {
			copy := *s.localErr
			state.globalErr = &copy
		}
	}
	s.states[target.key] = state
	return state
}

func (s *Service) Configure(ctx context.Context, raw json.RawMessage) error {
	cfg, err := ParseConfig(raw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg = cfg
	hasLocal := false
	for _, state := range s.states {
		if !state.target.remote {
			hasLocal = true
			break
		}
	}
	if !hasLocal {
		s.localLoaded = false
		s.localErr = nil
	}
	s.mu.Unlock()
	if hasLocal {
		_ = s.configureLocal(ctx, cfg)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, state := range s.states {
		if state.target.remote {
			if state.remote != nil {
				state.remote.SetRefreshInterval(cfg.RefreshIntervalSeconds)
			}
			state.cfg.RefreshIntervalSeconds = cfg.RefreshIntervalSeconds
			state.cfg.ExecShell = cfg.ExecShell
			state.cfg.LogTailLines = cfg.LogTailLines
			continue
		}
		state.cfg = cfg
		state.changeKubeconfig = false
		if s.localErr != nil {
			copy := *s.localErr
			state.globalErr = &copy
		} else {
			state.globalErr = nil
		}
		state.data = cluster.ViewData{}
		state.hasData = false
		state.detail = nil
		state.detailVal = nil
		state.detailErr = nil
		state.targets = nil
		state.items = nil
		state.relation = nil
		state.query = ""
		state.healthFilter = ""
		state.sortBy = "name"
		state.reveal = defaultReveal
		state.formEpoch++
		state.terminalNotice = ""
		state.terminalTone = ""
		state.clearLogs()
		state.seq++
	}
	return nil
}

func (s *Service) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	local := s.local
	var remotes []*cluster.RemoteManager
	for _, state := range s.states {
		state.clearLogs()
		state.podLogs = ""
		state.podLoaded = false
		state.podErr = nil
		state.terminalNotice = ""
		state.terminalTone = ""
		if state.remote != nil {
			remotes = append(remotes, state.remote)
		}
	}
	s.mu.Unlock()
	if local != nil {
		local.Close()
	}
	for _, remote := range remotes {
		remote.Close()
	}
}

func (s *Service) HandleUI(ctx context.Context, req pluginapi.UIRequest) (pluginapi.UIResponse, error) {
	if s == nil {
		return pluginapi.UIResponse{}, errors.New("Kubernetes service unavailable")
	}
	if req.Action == "config" {
		if err := s.Configure(ctx, req.Value); err != nil {
			return pluginapi.UIResponse{}, err
		}
		if req.Session == nil {
			s.mu.Lock()
			s.revision++
			revision := s.revision
			s.mu.Unlock()
			return pluginapi.UIResponse{Revision: revision, Title: "Kubernetes", View: pluginapi.View{Type: "page", ID: "kubernetes"}}, nil
		}
		state := s.stateFor(req.Session)
		if state == nil {
			return s.closedView(), nil
		}
		if !s.statePaused(state) && s.canRefresh(state) {
			s.refreshState(ctx, state)
		}
		return s.view(state), nil
	}
	state := s.stateFor(req.Session)
	if state == nil {
		return s.closedView(), nil
	}
	switch req.Action {
	case "open":
		if !s.statePaused(state) && s.canRefresh(state) {
			s.refreshState(ctx, state)
		}
	case "event":
		var event pluginapi.UIEvent
		if len(req.Value) > 0 {
			_ = json.Unmarshal(req.Value, &event)
		}
		switch event.Kind {
		case "refresh":
			if !s.statePaused(state) && s.canRefresh(state) {
				s.refreshState(ctx, state)
			}
		case "action":
			s.handleAction(ctx, state, event)
		}
	}
	return s.view(state), nil
}

func (s *Service) closedView() pluginapi.UIResponse {
	s.mu.Lock()
	s.revision++
	revision := s.revision
	s.mu.Unlock()
	return pluginapi.UIResponse{Revision: revision, Title: "Kubernetes", View: pluginapi.View{Type: "page", ID: "kubernetes"}}
}

func (s *Service) statePaused(state *sessionState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return state == nil || state.paused
}

func (s *Service) canRefresh(state *sessionState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || state == nil {
		return false
	}
	if state.target.remote {
		return state.remote != nil && state.target.connected
	}
	return strings.TrimSpace(state.cfg.KubeconfigPath) != ""
}

func (s *Service) handleAction(ctx context.Context, state *sessionState, event pluginapi.UIEvent) {
	payload := eventPayload(event)
	action := strings.TrimSpace(event.Action)
	if action == "" {
		action = strings.TrimSpace(payload.ActionID)
	}
	if action == "" {
		return
	}
	s.mu.Lock()
	state.terminalNotice = ""
	state.terminalTone = ""
	s.mu.Unlock()
	switch {
	case action == "toggle-pause":
		s.mu.Lock()
		state.paused = !state.paused
		paused := state.paused
		s.mu.Unlock()
		if !paused && s.canRefresh(state) {
			s.refreshState(ctx, state)
		}
	case action == "refresh":
		if !s.statePaused(state) && s.canRefresh(state) {
			s.refreshState(ctx, state)
		}
	case action == "refresh-detail":
		if !s.statePaused(state) && s.canRefresh(state) {
			s.refreshDetail(ctx, state)
		}
	case action == "apply-selection":
		s.applySelection(ctx, state, payload.Values["context"], payload.Values["namespace"])
	case action == "select-context":
		s.applySelection(ctx, state, payload.Values["context"], nil)
	case action == "select-namespace":
		s.applySelection(ctx, state, nil, payload.Values["namespace"])
	case action == "connect-kubeconfig":
		if s.isRemote(state) {
			return
		}
		path := stringValue(payload.Values["kubeconfigPath"])
		if path == "" {
			path = stringValue(payload.Values["path"])
		}
		s.connectKubeconfig(ctx, state, path)
	case action == "change-kubeconfig":
		s.mu.Lock()
		if !state.target.remote {
			state.changeKubeconfig = true
		}
		s.mu.Unlock()
	case action == "cancel-kubeconfig-change":
		s.mu.Lock()
		state.changeKubeconfig = false
		s.mu.Unlock()
	case action == "reload-kubeconfig":
		s.reload(ctx, state)
	case strings.HasPrefix(action, "view:"):
		kind := strings.TrimPrefix(action, "view:")
		if !cluster.ValidKind(kind) {
			return
		}
		s.mu.Lock()
		state.active = kind
		state.detail = nil
		state.detailVal = nil
		state.detailErr = nil
		state.relation = nil
		state.query = ""
		state.healthFilter = ""
		state.sortBy = "name"
		state.reveal = defaultReveal
		state.formEpoch++
		state.clearLogs()
		state.seq++
		s.mu.Unlock()
		if !s.statePaused(state) && s.canRefresh(state) {
			s.refreshState(ctx, state)
		}
	case action == "apply-query":
		s.mu.Lock()
		state.query = cleanQuery(payload.Values["query"])
		state.healthFilter = normalizeHealthFilter(stringValue(payload.Values["filter"]))
		state.sortBy = normalizeSort(stringValue(payload.Values["sort"]))
		state.reveal = defaultReveal
		s.mu.Unlock()
	case action == "show-more":
		s.mu.Lock()
		state.reveal = min(state.reveal+revealStep, maxReveal)
		s.mu.Unlock()
	case action == "clear-relation":
		s.mu.Lock()
		state.relation = nil
		state.reveal = defaultReveal
		s.mu.Unlock()
		if !s.statePaused(state) && s.canRefresh(state) {
			s.refreshState(ctx, state)
		}
	case action == "related-pods":
		s.openRelatedPods(ctx, state, payload.ItemID)
	case strings.HasPrefix(action, "detail:"):
		parts := strings.SplitN(action, ":", 4)
		if len(parts) != 4 || !cluster.ValidResourceKind(parts[1]) {
			return
		}
		target := &detailTarget{Kind: parts[1], Namespace: parts[2], Name: parts[3]}
		if target.Name == "" || (target.Kind != cluster.KindNodes && target.Namespace == "") {
			return
		}
		s.mu.Lock()
		state.detail = target
		state.detailVal = nil
		state.detailErr = nil
		state.clearLogs()
		state.seq++
		s.mu.Unlock()
		s.refreshDetail(ctx, state)
	case action == "detail":
		s.mu.Lock()
		target, ok := state.targets[payload.ItemID]
		if !ok {
			if item, exists := state.items[payload.ItemID]; exists {
				target = detailTarget{Kind: item.Kind, Namespace: item.Namespace, Name: item.Name}
				ok = true
			}
		}
		if ok {
			state.detail = &target
			state.detailVal = nil
			state.detailErr = nil
			state.clearLogs()
			state.seq++
		}
		s.mu.Unlock()
		if ok {
			s.refreshDetail(ctx, state)
		}
	case action == "back":
		s.mu.Lock()
		state.detail = nil
		state.detailVal = nil
		state.detailErr = nil
		state.podContainer = ""
		state.clearLogs()
		state.seq++
		s.mu.Unlock()
		if !s.statePaused(state) && s.canRefresh(state) {
			s.refreshState(ctx, state)
		}
	case action == "open-related":
		s.openRelatedDetail(ctx, state)
	case action == "describe-terminal":
		s.insertDescribeCommand(ctx, state)
	case action == "pod-enter":
		s.handlePodRowTerminal(ctx, state, payload.ItemID, true)
	case action == "pod-logs-terminal":
		s.handlePodRowTerminal(ctx, state, payload.ItemID, false)
	case strings.HasPrefix(action, "pod-enter:"):
		s.insertPodExec(ctx, state, strings.TrimPrefix(action, "pod-enter:"))
	case strings.HasPrefix(action, "pod-logs-terminal:"):
		s.insertPodLogsCommand(ctx, state, strings.TrimPrefix(action, "pod-logs-terminal:"))
	case strings.HasPrefix(action, "pod-logs:"):
		s.loadPodLogs(ctx, state, strings.TrimPrefix(action, "pod-logs:"))
	case action == "pod-logs":
		s.loadPodLogs(ctx, state, "")
	}
}

func (s *Service) setNotice(state *sessionState, text, tone string) {
	s.mu.Lock()
	state.terminalNotice = clipText(strings.TrimSpace(text), 240)
	state.terminalTone = tone
	s.mu.Unlock()
}

func (s *Service) openRelatedPods(ctx context.Context, state *sessionState, itemID string) {
	s.mu.Lock()
	item, ok := state.items[itemID]
	remote := state.target.remote
	s.mu.Unlock()
	if !ok {
		return
	}
	_ = remote
	var (
		labelSelector string
		fieldSelector string
		namespace     string
		err           error
	)
	if item.Kind == cluster.KindNodes {
		labelSelector, fieldSelector, err = cluster.BuildPodSelectors(nil, item.Name)
		namespace = cluster.NamespaceAll
	} else {
		labelSelector, fieldSelector, err = cluster.BuildPodSelectors(item.Selector, "")
		namespace = item.Namespace
	}
	if err != nil {
		s.setNotice(state, "No related Pod selector is available for "+clipText(item.Name, 80), "danger")
		return
	}
	s.mu.Lock()
	state.relation = &relationFilter{
		SourceKind: item.Kind, SourceName: item.Name, Namespace: namespace,
		LabelSelector: labelSelector, FieldSelector: fieldSelector,
	}
	state.active = cluster.KindPods
	state.detail = nil
	state.detailVal = nil
	state.detailErr = nil
	state.query = ""
	state.healthFilter = ""
	state.sortBy = "name"
	state.reveal = defaultReveal
	state.formEpoch++
	state.clearLogs()
	state.seq++
	s.mu.Unlock()
	if !s.statePaused(state) && s.canRefresh(state) {
		s.refreshState(ctx, state)
	}
}

func (s *Service) openRelatedDetail(ctx context.Context, state *sessionState) {
	s.mu.Lock()
	if state.detailVal == nil || state.detailVal.RelatedKind == "" || state.detailVal.RelatedName == "" {
		s.mu.Unlock()
		return
	}
	target := detailTarget{Kind: state.detailVal.RelatedKind, Namespace: state.detailVal.RelatedNamespace, Name: state.detailVal.RelatedName}
	state.detail = &target
	state.detailVal = nil
	state.detailErr = nil
	state.podContainer = ""
	state.clearLogs()
	state.seq++
	s.mu.Unlock()
	s.refreshDetail(ctx, state)
}

func (s *Service) handlePodRowTerminal(ctx context.Context, state *sessionState, itemID string, enter bool) {
	s.mu.Lock()
	item, ok := state.items[itemID]
	s.mu.Unlock()
	if !ok || item.Kind != cluster.KindPods {
		s.setNotice(state, "Pod information is no longer available; refresh and try again.", "danger")
		return
	}
	if len(item.Containers) == 0 {
		s.setNotice(state, "This Pod has no containers available for terminal actions.", "danger")
		return
	}
	if len(item.Containers) > 1 {
		target := detailTarget{Kind: cluster.KindPods, Namespace: item.Namespace, Name: item.Name}
		s.mu.Lock()
		state.detail = &target
		state.detailVal = nil
		state.detailErr = nil
		state.clearLogs()
		state.seq++
		s.mu.Unlock()
		if enter {
			s.setNotice(state, "Select a container below to open a terminal.", "accent")
		} else {
			s.setNotice(state, "Select a container below to follow logs in the terminal.", "accent")
		}
		s.refreshDetail(ctx, state)
		return
	}
	container := item.Containers[0].Name
	target := detailTarget{Kind: cluster.KindPods, Namespace: item.Namespace, Name: item.Name}
	s.mu.Lock()
	state.detail = &target
	state.detailVal = &cluster.ResourceDetail{
		Kind: cluster.KindPods, Namespace: item.Namespace, Name: item.Name,
		Status: item.Status, Tone: item.Tone, Health: item.Health, Severity: item.Severity,
		ContainerItems: append([]cluster.ContainerSummary(nil), item.Containers...),
	}
	s.mu.Unlock()
	if enter {
		s.insertPodExec(ctx, state, container)
	} else {
		s.insertPodLogsCommand(ctx, state, container)
	}
}

func (s *Service) commandConfig(state *sessionState) cluster.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := state.cfg
	cfg.ExecShell = s.cfg.ExecShell
	cfg.LogTailLines = s.cfg.LogTailLines
	if state.target.remote {
		cfg.KubeconfigPath = ""
	}
	return cfg
}

func (s *Service) insertPodExec(ctx context.Context, state *sessionState, container string) {
	s.mu.Lock()
	detail := cloneDetailTarget(state.detail)
	detailVal := cloneDetail(state.detailVal)
	remote := state.target.remote
	s.mu.Unlock()
	if detail == nil || detail.Kind != cluster.KindPods || detailVal == nil {
		s.setNotice(state, "Open the Pod details before entering a container.", "danger")
		return
	}
	container = strings.TrimSpace(container)
	if container == "" {
		if len(detailVal.ContainerItems) > 0 {
			container = detailVal.ContainerItems[0].Name
		}
	}
	if !detailHasContainer(detailVal, container) {
		s.setNotice(state, "The selected container is no longer part of this Pod.", "danger")
		return
	}
	command, err := buildExecCommand(commandSpecFor(remote, s.commandConfig(state), detail.Namespace), detail.Name, container)
	if err != nil {
		s.setNotice(state, err.Error(), "danger")
		return
	}
	s.insertTerminal(ctx, state, command)
}

func (s *Service) insertPodLogsCommand(ctx context.Context, state *sessionState, container string) {
	s.mu.Lock()
	detail := cloneDetailTarget(state.detail)
	detailVal := cloneDetail(state.detailVal)
	remote := state.target.remote
	s.mu.Unlock()
	if detail == nil || detail.Kind != cluster.KindPods || detailVal == nil {
		s.setNotice(state, "Open the Pod details before following logs in the terminal.", "danger")
		return
	}
	container = strings.TrimSpace(container)
	if container == "" {
		if len(detailVal.ContainerItems) > 0 {
			container = detailVal.ContainerItems[0].Name
		}
	}
	if container != "" && !detailHasContainer(detailVal, container) {
		s.setNotice(state, "The selected container is no longer part of this Pod.", "danger")
		return
	}
	command, err := buildTerminalLogsCommand(commandSpecFor(remote, s.commandConfig(state), detail.Namespace), detail.Name, container)
	if err != nil {
		s.setNotice(state, err.Error(), "danger")
		return
	}
	s.insertTerminal(ctx, state, command)
}

func (s *Service) insertDescribeCommand(ctx context.Context, state *sessionState) {
	s.mu.Lock()
	detail := cloneDetailTarget(state.detail)
	remote := state.target.remote
	s.mu.Unlock()
	if detail == nil {
		return
	}
	namespace := detail.Namespace
	if namespace == "" {
		namespace = cluster.NamespaceAll
	}
	command, err := buildDescribeCommand(commandSpecFor(remote, s.commandConfig(state), namespace), detail.Kind, detail.Namespace, detail.Name)
	if err != nil {
		s.setNotice(state, err.Error(), "danger")
		return
	}
	s.insertTerminal(ctx, state, command)
}

func (s *Service) insertTerminal(ctx context.Context, state *sessionState, command string) {
	s.mu.Lock()
	inserter := s.terminal
	sessionKey := strings.TrimSpace(state.target.sessionKey)
	remote := state.target.remote
	connected := state.target.connected
	s.mu.Unlock()
	if sessionKey == "" {
		s.setNotice(state, "Terminal actions are unavailable because this panel has no active session terminal.", "danger")
		return
	}
	if remote && !connected {
		s.setNotice(state, "The SSH session is disconnected; terminal actions are unavailable.", "danger")
		return
	}
	if inserter == nil {
		s.setNotice(state, "Terminal actions are unavailable in this version of mterm.", "danger")
		return
	}
	if err := inserter.Insert(ctx, sessionKey, command); err != nil {
		s.setNotice(state, "Unable to insert command: "+clipText(err.Error(), 180), "danger")
		return
	}
	s.setNotice(state, "Command inserted into the terminal — review and press Enter to run.", "success")
}

func detailHasContainer(detail *cluster.ResourceDetail, container string) bool {
	if detail == nil || container == "" {
		return false
	}
	for _, item := range detail.ContainerItems {
		if item.Name == container {
			return true
		}
	}
	return false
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

func (s *Service) isRemote(state *sessionState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return state != nil && state.target.remote
}

func (s *Service) applySelection(ctx context.Context, state *sessionState, contextValue, namespaceValue any) {
	contextName := stringValue(contextValue)
	namespaceName := stringValue(namespaceValue)
	s.mu.Lock()
	remote := state.target.remote
	currentCfg := state.cfg
	remoteManager := state.remote
	local := s.local
	s.mu.Unlock()
	var err error
	if remote {
		if remoteManager == nil {
			s.setGlobalError(state, &cluster.Error{Kind: cluster.ErrSession, Message: "remote Kubernetes source is unavailable"})
			return
		}
		if contextName != "" && contextName != currentCfg.Context {
			if err = remoteManager.SwitchContext(ctx, contextName); err == nil {
				_ = remoteManager.SelectNamespace(cluster.NamespaceAll)
			}
		} else if namespaceName != "" {
			err = remoteManager.SelectNamespace(namespaceName)
		}
		if err != nil {
			s.setGlobalError(state, err)
			return
		}
		s.mu.Lock()
		state.cfg = remoteManager.Config()
		state.globalErr = nil
		state.cfg.ExecShell = s.cfg.ExecShell
		state.cfg.LogTailLines = s.cfg.LogTailLines
		resetBrowseLocked(state)
		state.seq++
		s.mu.Unlock()
	} else {
		if local == nil {
			s.setGlobalError(state, &cluster.Error{Kind: cluster.ErrKubeconfig, Message: "local Kubernetes manager is unavailable"})
			return
		}
		if err = s.ensureLocalConfigured(ctx, currentCfg); err != nil {
			s.setGlobalError(state, err)
			return
		}
		if contextName != "" && contextName != currentCfg.Context {
			if err = local.SwitchContext(ctx, contextName); err == nil {
				_ = local.SelectNamespace(cluster.NamespaceAll)
			}
		} else if namespaceName != "" {
			err = local.SelectNamespace(namespaceName)
		}
		if err != nil {
			s.setGlobalError(state, err)
			return
		}
		s.mu.Lock()
		state.cfg = local.Config()
		state.globalErr = nil
		resetBrowseLocked(state)
		state.seq++
		s.mu.Unlock()
	}
	if !s.statePaused(state) && s.canRefresh(state) {
		s.refreshState(ctx, state)
	}
}

func (s *Service) connectKubeconfig(ctx context.Context, state *sessionState, path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		s.setGlobalError(state, &cluster.Error{Kind: cluster.ErrKubeconfig, Op: "load kubeconfig", Message: "select an explicit kubeconfig path"})
		return
	}
	if s.local == nil {
		s.setGlobalError(state, &cluster.Error{Kind: cluster.ErrKubeconfig, Message: "local Kubernetes manager is unavailable"})
		return
	}
	s.mu.Lock()
	cfg := state.cfg
	s.mu.Unlock()
	cfg.KubeconfigPath = path
	cfg.Context = ""
	cfg.Namespace = ""
	cfg.ShowAllNamespaces = false
	if err := s.configureLocal(ctx, cfg.Normalize()); err != nil {
		s.mu.Lock()
		state.cfg = s.local.Config()
		info := cluster.ErrorInfoFrom(err)
		state.globalErr = &info
		state.seq++
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	state.cfg = s.local.Config()
	state.globalErr = nil
	state.data = cluster.ViewData{}
	state.hasData = false
	state.changeKubeconfig = false
	resetBrowseLocked(state)
	state.seq++
	s.mu.Unlock()
	if !s.statePaused(state) && s.canRefresh(state) {
		s.refreshState(ctx, state)
	}
}

func (s *Service) reload(ctx context.Context, state *sessionState) {
	s.mu.Lock()
	remote := state.target.remote
	cfg := state.cfg
	rm := state.remote
	local := s.local
	s.mu.Unlock()
	if remote {
		if rm == nil || !s.canRefresh(state) {
			return
		}
		if err := rm.Reload(ctx); err != nil {
			s.setGlobalError(state, err)
			return
		}
		s.mu.Lock()
		state.cfg = rm.Config()
		state.cfg.ExecShell = s.cfg.ExecShell
		state.cfg.LogTailLines = s.cfg.LogTailLines
		state.globalErr = nil
		resetBrowseLocked(state)
		state.seq++
		s.mu.Unlock()
	} else {
		if local == nil {
			return
		}
		if strings.TrimSpace(cfg.KubeconfigPath) == "" {
			s.setGlobalError(state, &cluster.Error{Kind: cluster.ErrKubeconfig, Op: "load kubeconfig", Message: "select an explicit kubeconfig path"})
			return
		}
		if err := s.configureLocal(ctx, cfg); err != nil {
			s.mu.Lock()
			state.cfg = local.Config()
			info := cluster.ErrorInfoFrom(err)
			state.globalErr = &info
			state.seq++
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		state.cfg = local.Config()
		state.globalErr = nil
		resetBrowseLocked(state)
		state.seq++
		s.mu.Unlock()
	}
	if !s.statePaused(state) && s.canRefresh(state) {
		s.refreshState(ctx, state)
	}
}

func (s *Service) setGlobalError(state *sessionState, err error) {
	info := cluster.ErrorInfoFrom(err)
	s.mu.Lock()
	state.globalErr = &info
	state.seq++
	s.mu.Unlock()
}

func resetBrowseLocked(state *sessionState) {
	state.detail = nil
	state.detailVal = nil
	state.detailErr = nil
	state.targets = nil
	state.items = nil
	state.relation = nil
	state.query = ""
	state.healthFilter = ""
	state.sortBy = "name"
	state.reveal = defaultReveal
	state.formEpoch++
	state.podContainer = ""
	state.terminalNotice = ""
	state.terminalTone = ""
	state.clearLogs()
}

func (s *Service) refreshState(ctx context.Context, state *sessionState) {
	s.mu.Lock()
	if s.closed || state == nil || state.paused {
		s.mu.Unlock()
		return
	}
	if state.detail != nil {
		s.mu.Unlock()
		s.refreshDetail(ctx, state)
		return
	}
	kind := state.active
	relation := state.relation
	seq := state.seq
	remoteManager := state.remote
	local := s.local
	remote := state.target.remote
	connected := state.target.connected
	kubeconfig := strings.TrimSpace(state.cfg.KubeconfigPath)
	previousData := state.data
	s.mu.Unlock()
	if remote && (!connected || remoteManager == nil) {
		return
	}
	if !remote && (local == nil || kubeconfig == "") {
		return
	}
	if !remote {
		if err := s.ensureLocalConfigured(ctx, state.cfg); err != nil {
			s.mu.Lock()
			if state.seq == seq && !s.closed {
				state.cfg = local.Config()
				info := cluster.ErrorInfoFrom(err)
				state.globalErr = &info
			}
			s.mu.Unlock()
			return
		}
	}

	var (
		data cluster.ViewData
		err  error
	)
	if kind == cluster.KindPods && relation != nil {
		var (
			items     []cluster.ResourceItem
			truncated bool
		)
		if remote {
			items, truncated, err = remoteManager.LoadRelatedPods(ctx, relation.Namespace, relation.LabelSelector, relation.FieldSelector)
		} else {
			items, truncated, err = local.LoadRelatedPods(ctx, relation.Namespace, relation.LabelSelector, relation.FieldSelector)
		}
		if err == nil {
			data = previousData
			data.ActiveKind = cluster.KindPods
			data.Items = items
			data.Truncated = truncated
			data.Error = nil
			data.Overview = nil
			if remote {
				cfg := remoteManager.Config()
				data.Context = cfg.Context
				data.Contexts = append([]string(nil), remoteManager.Contexts()...)
				data.Namespaces = append([]string(nil), remoteManager.Namespaces()...)
			} else {
				cfg := local.Config()
				data.Context = cfg.Context
				data.Contexts = append([]string(nil), local.Contexts()...)
				data.Namespaces = append([]string(nil), local.Namespaces()...)
			}
		}
	} else if remote {
		data, err = remoteManager.ViewData(ctx, kind)
	} else {
		data, err = local.ViewData(ctx, kind)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if state.seq != seq || s.closed {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		info := cluster.ErrorInfoFrom(err)
		state.globalErr = &info
		return
	}
	if remote {
		state.cfg = remoteManager.Config()
		state.cfg.ExecShell = s.cfg.ExecShell
		state.cfg.LogTailLines = s.cfg.LogTailLines
	} else {
		state.cfg = local.Config()
	}
	state.globalErr = nil
	state.data = data
	state.hasData = true
	if data.ActiveKind != "" {
		state.active = data.ActiveKind
	}
	state.targets, state.items = indexResources(data)
}

func indexResources(data cluster.ViewData) (map[string]detailTarget, map[string]cluster.ResourceItem) {
	targets := make(map[string]detailTarget)
	items := make(map[string]cluster.ResourceItem)
	add := func(list []cluster.ResourceItem) {
		for _, item := range list {
			id := detailID(item.Kind, item.Namespace, item.Name)
			targets[id] = detailTarget{Kind: item.Kind, Namespace: item.Namespace, Name: item.Name}
			items[id] = item
		}
	}
	add(data.Items)
	if data.Overview != nil {
		add(data.Overview.Attention)
		add(data.Overview.RecentEvents)
	}
	return targets, items
}

func detailID(kind, namespace, name string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + namespace + "\x00" + name))
	return fmt.Sprintf("%x", sum[:10])
}

func (s *Service) refreshDetail(ctx context.Context, state *sessionState) {
	s.mu.Lock()
	target := state.detail
	seq := state.seq
	remoteManager := state.remote
	local := s.local
	remote := state.target.remote
	connected := state.target.connected
	s.mu.Unlock()
	if target == nil {
		return
	}
	if remote && (!connected || remoteManager == nil) {
		return
	}
	if !remote && local == nil {
		return
	}
	var (
		detail cluster.ResourceDetail
		err    error
	)
	if remote {
		detail, err = remoteManager.Detail(ctx, target.Kind, target.Namespace, target.Name)
	} else {
		detail, err = local.Detail(ctx, target.Kind, target.Namespace, target.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if state.seq != seq || s.closed {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		info := cluster.ErrorInfoFrom(err)
		state.detailErr = &info
		return
	}
	state.detailErr = nil
	state.detailVal = &detail
	if state.globalErr != nil && state.globalErr.Kind == "permission" {
		state.globalErr = nil
	}
}

func (s *Service) loadPodLogs(ctx context.Context, state *sessionState, container string) {
	s.mu.Lock()
	target := state.detail
	if target == nil || target.Kind != cluster.KindPods {
		s.mu.Unlock()
		return
	}
	detailVal := cloneDetail(state.detailVal)
	container = strings.TrimSpace(container)
	if container == "" {
		container = strings.TrimSpace(state.podContainer)
	}
	if detailVal != nil && len(detailVal.ContainerItems) > 0 {
		if container == "" {
			container = detailVal.ContainerItems[0].Name
		}
		if container != "" && !detailHasContainer(detailVal, container) {
			container = ""
		}
	}
	if container == "" {
		info := cluster.ErrorInfo{Kind: "pod logs", Message: "select a valid container before loading logs"}
		state.podErr = &info
		s.mu.Unlock()
		return
	}
	seq := state.seq
	remoteManager := state.remote
	local := s.local
	remote := state.target.remote
	connected := state.target.connected
	s.mu.Unlock()
	if remote && (!connected || remoteManager == nil) {
		return
	}
	if !remote && local == nil {
		return
	}
	var (
		logs string
		err  error
	)
	if remote {
		logs, err = remoteManager.PodLogs(ctx, target.Namespace, target.Name, container)
	} else {
		logs, err = local.PodLogs(ctx, target.Namespace, target.Name, container)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq != state.seq || state.detail == nil || *state.detail != *target || s.closed {
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		info := cluster.ErrorInfoFrom(err)
		state.podErr = &info
		return
	}
	state.podErr = nil
	state.podLogs = cluster.BoundedLogs(logs)
	state.podLoaded = true
	state.podContainer = container
	if state.globalErr != nil && state.globalErr.Kind == "permission" {
		state.globalErr = nil
	}
}

func (state *sessionState) clearLogs() {
	state.podLogs = ""
	state.podLoaded = false
	state.podErr = nil
	state.podContainer = ""
}

func (s *Service) view(state *sessionState) pluginapi.UIResponse {
	s.mu.Lock()
	s.revision++
	permissionDenied := permissionDeniedInfo(state.globalErr) || permissionDeniedInfo(state.detailErr) ||
		permissionDeniedInfo(state.podErr) || permissionDeniedInfo(state.data.Error)
	snapshot := viewSnapshot{
		revision: s.revision, cfg: state.cfg, remote: state.target.remote,
		permissionMissing: state.target.permissionMissing,
		permissionDenied:  permissionDenied,
		targetLabel:       state.target.hostName, connected: state.target.connected,
		active: state.active, paused: state.paused,
		data: cloneViewData(state.data), hasData: state.hasData,
		detail: cloneDetailTarget(state.detail), detailVal: cloneDetail(state.detailVal),
		detailErr: cloneErrorInfo(state.detailErr), podLogs: state.podLogs, podLoaded: state.podLoaded,
		podContainer: state.podContainer,
		podErr:       cloneErrorInfo(state.podErr), globalErr: cloneErrorInfo(state.globalErr),
		targets: cloneTargets(state.targets),
		query:   state.query, healthFilter: state.healthFilter, sortBy: state.sortBy, reveal: state.reveal,
		formEpoch:        state.formEpoch,
		relation:         cloneRelation(state.relation),
		changeKubeconfig: state.changeKubeconfig,
		terminalNotice:   state.terminalNotice, terminalTone: state.terminalTone,
		canInsertTerminal: s.terminal != nil && state.target.sessionKey != "" && (!state.target.remote || state.target.connected),
	}
	closed := s.closed
	hasRemote := state.remote != nil
	s.mu.Unlock()
	view := buildView(snapshot)
	refreshMs := 0
	if !closed && !snapshot.paused {
		if snapshot.remote {
			if snapshot.connected && hasRemote && !snapshot.permissionMissing && !snapshot.permissionDenied {
				refreshMs = snapshot.cfg.RefreshIntervalSeconds * 1000
			}
		} else if snapshot.cfg.KubeconfigPath != "" && (snapshot.globalErr == nil || (snapshot.globalErr.Kind != "kubeconfig" && snapshot.globalErr.Kind != "context")) {
			refreshMs = snapshot.cfg.RefreshIntervalSeconds * 1000
		}
	}
	view.RefreshMs = refreshMs
	return pluginapi.UIResponse{Revision: snapshot.revision, Title: "Kubernetes", View: view}
}

func permissionDeniedInfo(info *cluster.ErrorInfo) bool {
	return info != nil && info.Kind == "permission"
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

func cloneRelation(in *relationFilter) *relationFilter {
	if in == nil {
		return nil
	}
	copy := *in
	return &copy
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
	copy.ContainerItems = append([]cluster.ContainerSummary(nil), in.ContainerItems...)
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
		copy.Attention = append([]cluster.ResourceItem(nil), in.Overview.Attention...)
		copy.RecentEvents = append([]cluster.ResourceItem(nil), in.Overview.RecentEvents...)
		copy.Warnings = append([]cluster.ErrorInfo(nil), in.Overview.Warnings...)
		out.Overview = &copy
	}
	out.NamespaceError = cloneErrorInfo(in.NamespaceError)
	out.Error = cloneErrorInfo(in.Error)
	return out
}
