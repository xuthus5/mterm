package application

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	pathpkg "path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"mterm/internal/domain"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/history"
	"mterm/internal/domain/model"
	"mterm/internal/domain/security"
	domaintunnel "mterm/internal/domain/tunnel"
)

const (
	remoteExecOutputLimit = 64 << 10
	maxRemoteDeleteItems  = 10000
	maxRemoteDeleteDepth  = 64
	maxConcurrentRemote   = 4
)

// OpsServiceDeps is the complete dependency set for MCP operations.
type OpsServiceDeps struct {
	Hosts          *HostService
	Groups         *GroupService
	Identities     *IdentityService
	Sessions       *ConnectionManager
	History        *HistoryService
	HostKeys       *HostKeyService
	TunnelProfiles *TunnelProfileService
	Tunnels        *TunnelService
	Credentials    *CredentialService
	Settings       *SettingsService
	SSH            SSHPort
	SFTP           SFTPPort
	Tunnel         TunnelPort
	RemoteExec     RemoteExecPort
	IdleTimeout    time.Duration
}

type bgTunnelBinding struct {
	id        string
	profileID string
	hostID    string
	manager   TunnelManager
	release   func()
}

// OpsService implements the bounded, protocol-neutral operations behind MCP
// tools. It owns no policy or protocol state; AIService adds policy, approval
// and audit around every call.
type OpsService struct {
	hosts          *HostService
	groups         *GroupService
	identities     *IdentityService
	sessions       *ConnectionManager
	history        *HistoryService
	hostKeys       *HostKeyService
	tunnelProfiles *TunnelProfileService
	tunnels        *TunnelService
	sftp           SFTPPort
	tunnelPort     TunnelPort
	exec           RemoteExecPort
	pool           *OpsSessionPool

	mu        sync.Mutex
	bgTunnels map[string]*bgTunnelBinding
	hostBusy  map[string]bool
	remoteSem chan struct{}
}

func NewOpsService(deps OpsServiceDeps) *OpsService {
	pool := NewOpsSessionPool(
		deps.SSH, deps.Credentials, deps.Identities, deps.HostKeys,
		deps.Hosts, deps.Settings, deps.IdleTimeout,
	)
	return &OpsService{
		hosts: deps.Hosts, groups: deps.Groups, identities: deps.Identities,
		sessions: deps.Sessions, history: deps.History, hostKeys: deps.HostKeys,
		tunnelProfiles: deps.TunnelProfiles, tunnels: deps.Tunnels,
		sftp: deps.SFTP, tunnelPort: deps.Tunnel, exec: deps.RemoteExec, pool: pool,
		bgTunnels: map[string]*bgTunnelBinding{},
		hostBusy:  map[string]bool{},
		remoteSem: make(chan struct{}, maxConcurrentRemote),
	}
}

func (s *OpsService) toolHost(hostID string) (model.Host, error) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return model.Host{}, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
	}
	if s == nil || s.hosts == nil {
		return model.Host{}, errors.New("主机服务未配置")
	}
	host, err := s.hosts.Get(hostID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return model.Host{}, &ToolCallError{
				Code: ai.ErrCodeHostNotFound, Message: "主机不存在: " + hostID, Cause: err,
			}
		}
		return model.Host{}, err
	}
	return host, nil
}

func mapOpsError(err error) error {
	if err == nil {
		return nil
	}
	var callErr *ToolCallError
	if errors.As(err, &callErr) {
		return err
	}
	switch {
	case errors.Is(err, ErrHostKeyChanged):
		return &ToolCallError{Code: ai.ErrCodeHostKeyChanged, Message: ai.SafeErrorMessage(err), Cause: err}
	case errors.Is(err, ErrHostKeyUnknown):
		return &ToolCallError{Code: ai.ErrCodeHostKeyUnknown, Message: ai.SafeErrorMessage(err), Cause: err}
	case errors.Is(err, context.Canceled):
		return &ToolCallError{Code: ai.ErrCodeCancelled, Message: ai.SafeErrorMessage(err), Cause: err}
	case errors.Is(err, context.DeadlineExceeded):
		return &ToolCallError{Code: ai.ErrCodeRemoteTimeout, Message: ai.SafeErrorMessage(err), Cause: err}
	case errors.Is(err, domain.ErrDefaultGroup):
		return &ToolCallError{Code: ai.ErrCodeInvalidArgument, Message: "默认分组不能删除", Cause: err}
	case errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrValidation):
		return &ToolCallError{Code: ai.ErrCodeInvalidArgument, Message: ai.SafeErrorMessage(err), Cause: err}
	case errors.Is(err, os.ErrNotExist), errors.Is(err, fs.ErrNotExist), errors.Is(err, domain.ErrNotFound):
		return &ToolCallError{Code: ai.ErrCodeNotFound, Message: ai.SafeErrorMessage(err), Cause: err}
	default:
		return &ToolCallError{Code: ai.ErrCodeInternalError, Message: ai.SafeErrorMessage(err), Cause: err}
	}
}

func pageSlice[T any](items []T, offset, limit int) ([]T, bool, int) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = model.DefaultAIPageSize
	}
	if limit > model.MaxAIPageSize {
		limit = model.MaxAIPageSize
	}
	if offset > len(items) {
		offset = len(items)
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	out := append([]T(nil), items[offset:end]...)
	hasMore := end < len(items)
	next := 0
	if hasMore {
		next = end
	}
	return out, hasMore, next
}

func (s *OpsService) beginHostBusy(hostID string) (func(), bool) {
	if s == nil || hostID == "" {
		return func() {}, true
	}
	s.mu.Lock()
	if s.hostBusy[hostID] {
		s.mu.Unlock()
		return nil, false
	}
	s.hostBusy[hostID] = true
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.hostBusy, hostID)
			s.mu.Unlock()
		})
	}, true
}

type OpsHost struct {
	ID                    string    `json:"id"`
	Name                  string    `json:"name"`
	Addr                  string    `json:"addr"`
	Port                  int       `json:"port"`
	User                  string    `json:"user"`
	GroupID               string    `json:"group_id,omitempty"`
	Auth                  string    `json:"auth"`
	Tags                  []string  `json:"tags,omitempty"`
	Notes                 string    `json:"notes,omitempty"`
	Environment           string    `json:"environment,omitempty"`
	Project               string    `json:"project,omitempty"`
	ProxyJump             string    `json:"proxy_jump,omitempty"`
	AgentForwarding       bool      `json:"agent_forwarding"`
	KeyConfigured         bool      `json:"key_configured"`
	CertificateConfigured bool      `json:"certificate_configured"`
	LastConnectedAt       time.Time `json:"last_connected_at,omitempty"`
	Sort                  int       `json:"sort"`
}

func hostSummary(h model.Host) OpsHost {
	port := h.Port
	if port == 0 {
		port = 22
	}
	return OpsHost{
		ID: h.ID, Name: h.Label(), Addr: h.Addr, Port: port, User: h.User,
		GroupID: h.GroupID, Auth: string(h.Auth), Tags: append([]string(nil), h.Tags...),
		Notes: h.Notes, Environment: h.Environment, Project: h.Project,
		ProxyJump: h.ProxyJump, AgentForwarding: h.AgentForwarding,
		KeyConfigured:         strings.TrimSpace(h.KeyPath) != "",
		CertificateConfigured: strings.TrimSpace(h.CertPath) != "",
		LastConnectedAt:       h.LastConnectedAt, Sort: h.Sort,
	}
}

func hostMatches(h model.Host, groupID, query string) bool {
	if groupID != "" && h.GroupID != groupID {
		return false
	}
	if query == "" {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{
		h.ID, h.Label(), h.Addr, h.User, h.GroupID, h.Environment, h.Project,
		h.Notes, strings.Join(h.Tags, " "),
	}, "\n"))
	return strings.Contains(haystack, query)
}

func (s *OpsService) ListHosts(ctx context.Context, args ListHostsArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	if s == nil || s.hosts == nil {
		return OpsOutcome{}, errors.New("主机服务未配置")
	}
	hosts, err := s.hosts.List()
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	query := strings.ToLower(strings.TrimSpace(args.Query))
	groupID := strings.TrimSpace(args.GroupID)
	filtered := make([]OpsHost, 0, len(hosts))
	for _, host := range hosts {
		if hostMatches(host, groupID, query) {
			filtered = append(filtered, hostSummary(host))
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].Sort != filtered[j].Sort {
			return filtered[i].Sort < filtered[j].Sort
		}
		left, right := strings.ToLower(filtered[i].Name), strings.ToLower(filtered[j].Name)
		if left == right {
			return filtered[i].ID < filtered[j].ID
		}
		return left < right
	})
	page, hasMore, next := pageSlice(filtered, args.Offset, args.Limit)
	return OpsOutcome{
		Data: map[string]any{"hosts": page}, Truncated: hasMore, HasMore: hasMore,
		NextOffset: next, Total: len(filtered),
	}, nil
}

func (s *OpsService) GetHost(ctx context.Context, args GetHostArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	host, err := s.toolHost(args.HostID)
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	return OpsOutcome{Data: hostSummary(host), Total: 1}, nil
}

type OpsGroup struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Sort      int    `json:"sort"`
	IsDefault bool   `json:"is_default"`
	HostCount int    `json:"host_count"`
}

func (s *OpsService) ListGroups(ctx context.Context, args ListGroupsArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	if s == nil || s.groups == nil {
		return OpsOutcome{}, errors.New("分组服务未配置")
	}
	groups, err := s.groups.List()
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	counts := map[string]int{}
	if s.hosts != nil {
		hosts, err := s.hosts.List()
		if err != nil {
			return OpsOutcome{}, mapOpsError(err)
		}
		for _, host := range hosts {
			counts[host.GroupID]++
		}
	}
	items := make([]OpsGroup, 0, len(groups))
	for _, group := range groups {
		items = append(items, OpsGroup{
			ID: group.ID, Name: group.Name, Sort: group.Sort,
			IsDefault: group.IsDefault, HostCount: counts[group.ID],
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Sort != items[j].Sort {
			return items[i].Sort < items[j].Sort
		}
		left, right := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
		if left == right {
			return items[i].ID < items[j].ID
		}
		return left < right
	})
	page, hasMore, next := pageSlice(items, args.Offset, args.Limit)
	return OpsOutcome{
		Data: map[string]any{"groups": page}, Truncated: hasMore, HasMore: hasMore,
		NextOffset: next, Total: len(items),
	}, nil
}

type OpsIdentity struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	Encrypted bool   `json:"encrypted"`
	OpenPerm  bool   `json:"open_permissions"`
	PublicKey string `json:"public_key,omitempty"`
	Status    string `json:"status,omitempty"`
}

func (s *OpsService) ListIdentities(ctx context.Context, args ListIdentitiesArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	if s == nil || s.identities == nil {
		return OpsOutcome{}, errors.New("密钥服务未配置")
	}
	identities, err := s.identities.List()
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	sort.SliceStable(identities, func(i, j int) bool {
		left, right := strings.ToLower(identities[i].Name), strings.ToLower(identities[j].Name)
		if left == right {
			return identities[i].ID < identities[j].ID
		}
		return left < right
	})
	page, hasMore, next := pageSlice(identities, args.Offset, args.Limit)
	items := make([]OpsIdentity, 0, len(page))
	for _, identity := range page {
		item := OpsIdentity{ID: identity.ID, Name: identity.Name, Path: identity.Path}
		info, checkErr := s.identities.CheckKey(identity.Path)
		if checkErr != nil {
			item.Status = "unavailable"
		} else {
			item.Exists = info.Exists
			item.Encrypted = info.Encrypted
			item.OpenPerm = info.OpenPerm
			item.PublicKey = info.PublicKey
		}
		items = append(items, item)
	}
	return OpsOutcome{
		Data: map[string]any{"identities": items}, Truncated: hasMore, HasMore: hasMore,
		NextOffset: next, Total: len(identities),
	}, nil
}

type OpsSession struct {
	Key       string `json:"session_key"`
	TabKey    string `json:"tab_key,omitempty"`
	HostID    string `json:"host_id,omitempty"`
	HostLabel string `json:"host_label,omitempty"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	LatencyMS int    `json:"latency_ms"`
	Local     bool   `json:"local"`
}

func sessionSummary(snapshot SessionSnapshot) OpsSession {
	return OpsSession{
		Key: snapshot.Key, TabKey: snapshot.TabKey, HostID: snapshot.HostID,
		HostLabel: snapshot.HostLabel, Status: snapshot.Status,
		Error: security.Redact(snapshot.Error), LatencyMS: snapshot.LatencyMS, Local: snapshot.Local,
	}
}

func (s *OpsService) ListSessions(ctx context.Context, args ListSessionsArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	var snapshots []SessionSnapshot
	if s != nil && s.sessions != nil {
		snapshots = s.sessions.SessionSnapshots()
	}
	items := make([]OpsSession, 0, len(snapshots))
	for _, snapshot := range snapshots {
		items = append(items, sessionSummary(snapshot))
	}
	page, hasMore, next := pageSlice(items, args.Offset, args.Limit)
	return OpsOutcome{
		Data: map[string]any{"sessions": page}, Truncated: hasMore, HasMore: hasMore,
		NextOffset: next, Total: len(items),
	}, nil
}

type OpsConnectionState struct {
	SessionKey string `json:"session_key,omitempty"`
	HostID     string `json:"host_id,omitempty"`
	HostLabel  string `json:"host_label,omitempty"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	LatencyMS  int    `json:"latency_ms"`
	Connected  bool   `json:"connected"`
}

func (s *OpsService) GetConnectionState(ctx context.Context, args GetConnectionStateArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	args.SessionKey = strings.TrimSpace(args.SessionKey)
	args.HostID = strings.TrimSpace(args.HostID)
	var snapshots []SessionSnapshot
	if s != nil && s.sessions != nil {
		snapshots = s.sessions.SessionSnapshots()
	}
	if args.SessionKey != "" {
		for _, snapshot := range snapshots {
			if snapshot.Key == args.SessionKey {
				if args.HostID != "" && snapshot.HostID != args.HostID {
					continue
				}
				state := sessionSummary(snapshot)
				return OpsOutcome{Data: OpsConnectionState{
					SessionKey: state.Key, HostID: state.HostID, HostLabel: state.HostLabel,
					Status: state.Status, Error: state.Error, LatencyMS: state.LatencyMS,
					Connected: state.Status == "connected",
				}, Total: 1}, nil
			}
		}
		if args.HostID == "" {
			return OpsOutcome{Data: OpsConnectionState{
				SessionKey: args.SessionKey, Status: "disconnected", Connected: false,
			}, Total: 1}, nil
		}
	}
	if args.HostID != "" {
		host, err := s.toolHost(args.HostID)
		if err != nil {
			return OpsOutcome{}, mapOpsError(err)
		}
		for _, snapshot := range snapshots {
			if snapshot.HostID == args.HostID {
				state := sessionSummary(snapshot)
				return OpsOutcome{Data: OpsConnectionState{
					SessionKey: state.Key, HostID: state.HostID, HostLabel: state.HostLabel,
					Status: state.Status, Error: state.Error, LatencyMS: state.LatencyMS,
					Connected: state.Status == "connected",
				}, Total: 1}, nil
			}
		}
		return OpsOutcome{Data: OpsConnectionState{
			HostID: host.ID, HostLabel: host.Label(), Status: "disconnected", Connected: false,
		}, Total: 1}, nil
	}
	return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "session_key 与 host_id 至少提供一个")
}

type OpsTunnel struct {
	ID         string `json:"id"`
	ProfileID  string `json:"profile_id,omitempty"`
	Name       string `json:"name,omitempty"`
	HostID     string `json:"host_id,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	ListenHost string `json:"listen_host,omitempty"`
	ListenPort int    `json:"listen_port,omitempty"`
	TargetHost string `json:"target_host,omitempty"`
	TargetPort int    `json:"target_port,omitempty"`
	Running    bool   `json:"running"`
	State      string `json:"state"`
	Listen     string `json:"listen,omitempty"`
	Target     string `json:"target,omitempty"`
	Error      string `json:"error,omitempty"`
	Conns      int    `json:"conns,omitempty"`
	Source     string `json:"source,omitempty"`
}

func tunnelFromProfile(profile model.TunnelProfile, snapshot *TunnelSnapshot, hostID, source string) OpsTunnel {
	item := OpsTunnel{
		ID: profile.ID, ProfileID: profile.ID, Name: profile.Name, HostID: hostID,
		Protocol: profile.Protocol, ListenHost: profile.ListenHost, ListenPort: profile.ListenPort,
		TargetHost: profile.TargetHost, TargetPort: profile.TargetPort,
		State: "stopped", Source: "saved",
	}
	if item.HostID == "" {
		item.HostID = profile.HostID
	}
	if profile.ListenHost != "" && profile.ListenPort > 0 {
		item.Listen = net.JoinHostPort(profile.ListenHost, strconv.Itoa(profile.ListenPort))
	}
	if profile.TargetHost != "" && profile.TargetPort > 0 && profile.Protocol != domaintunnel.ProtocolSOCKS5 {
		item.Target = net.JoinHostPort(profile.TargetHost, strconv.Itoa(profile.TargetPort))
	}
	if snapshot != nil {
		item.ID = snapshot.ID
		item.ProfileID = snapshot.ProfileID
		if item.ProfileID == "" {
			item.ProfileID = profile.ID
		}
		item.Name = snapshot.Name
		if item.Name == "" {
			item.Name = profile.Name
		}
		item.Protocol = snapshot.Protocol
		item.Running = snapshot.State == "running"
		item.State = snapshot.State
		item.Listen = snapshot.Listen
		item.Target = snapshot.Target
		item.Error = security.Redact(snapshot.Error)
		item.Conns = snapshot.Conns
		item.Source = source
	}
	return item
}

func tunnelFromSnapshot(snapshot TunnelSnapshot, hostID, source string) OpsTunnel {
	return OpsTunnel{
		ID: snapshot.ID, ProfileID: snapshot.ProfileID, Name: snapshot.Name, HostID: hostID,
		Protocol: snapshot.Protocol, Running: snapshot.State == "running", State: snapshot.State,
		Listen: snapshot.Listen, Target: snapshot.Target, Error: security.Redact(snapshot.Error),
		Conns: snapshot.Conns, Source: source,
	}
}

func (s *OpsService) runningTunnelSnapshots() []struct {
	snapshot TunnelSnapshot
	hostID   string
	source   string
} {
	var out []struct {
		snapshot TunnelSnapshot
		hostID   string
		source   string
	}
	if s != nil && s.tunnels != nil {
		for pane, snapshots := range s.tunnels.AllSnapshots() {
			hostID := ""
			if s.sessions != nil {
				if host, ok := s.sessions.HostForKey(pane); ok {
					hostID = host.ID
				}
			}
			for _, snapshot := range snapshots {
				out = append(out, struct {
					snapshot TunnelSnapshot
					hostID   string
					source   string
				}{snapshot: snapshot, hostID: hostID, source: "terminal"})
			}
		}
	}
	if s != nil {
		s.mu.Lock()
		bindings := make([]*bgTunnelBinding, 0, len(s.bgTunnels))
		for _, binding := range s.bgTunnels {
			bindings = append(bindings, binding)
		}
		s.mu.Unlock()
		for _, binding := range bindings {
			for _, snapshot := range binding.manager.Snapshots() {
				out = append(out, struct {
					snapshot TunnelSnapshot
					hostID   string
					source   string
				}{snapshot: snapshot, hostID: binding.hostID, source: "mcp"})
			}
		}
	}
	return out
}

func (s *OpsService) ListTunnels(ctx context.Context, args ListTunnelsArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	args.HostID = strings.TrimSpace(args.HostID)
	if args.HostID != "" {
		if _, err := s.toolHost(args.HostID); err != nil {
			return OpsOutcome{}, mapOpsError(err)
		}
	}
	var items []OpsTunnel
	running := s.runningTunnelSnapshots()
	matchedRunning := map[int]bool{}
	var profiles []model.TunnelProfile
	if s != nil && s.tunnelProfiles != nil {
		list, err := s.tunnelProfiles.List()
		if err != nil {
			return OpsOutcome{}, mapOpsError(err)
		}
		profiles = list
	}
	for _, profile := range profiles {
		if args.HostID != "" && profile.HostID != args.HostID {
			continue
		}
		var match *TunnelSnapshot
		source := ""
		for i := range running {
			if running[i].snapshot.ProfileID == profile.ID {
				snapshot := running[i].snapshot
				match = &snapshot
				source = running[i].source
				matchedRunning[i] = true
				break
			}
		}
		items = append(items, tunnelFromProfile(profile, match, profile.HostID, source))
	}
	for i, binding := range running {
		if matchedRunning[i] {
			continue
		}
		if args.HostID != "" && binding.hostID != args.HostID {
			continue
		}
		items = append(items, tunnelFromSnapshot(binding.snapshot, binding.hostID, binding.source))
	}
	sort.SliceStable(items, func(i, j int) bool {
		leftKey := items[i].HostID + "\x00" + strings.ToLower(items[i].Name) + "\x00" + items[i].ID
		rightKey := items[j].HostID + "\x00" + strings.ToLower(items[j].Name) + "\x00" + items[j].ID
		return leftKey < rightKey
	})
	page, hasMore, next := pageSlice(items, args.Offset, args.Limit)
	return OpsOutcome{
		Data: map[string]any{"tunnels": page}, Truncated: hasMore, HasMore: hasMore,
		NextOffset: next, Total: len(items),
	}, nil
}

func (s *OpsService) StartTunnelProfile(ctx context.Context, args StartTunnelProfileArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	args.ProfileID = strings.TrimSpace(args.ProfileID)
	if args.ProfileID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "profile_id 不能为空")
	}
	if s == nil || s.tunnelProfiles == nil {
		return OpsOutcome{}, errors.New("隧道配置服务未配置")
	}
	profile, err := s.tunnelProfiles.Get(args.ProfileID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return OpsOutcome{}, &ToolCallError{Code: ai.ErrCodeNotFound, Message: "隧道配置不存在", Cause: err}
		}
		return OpsOutcome{}, mapOpsError(err)
	}
	if _, err := s.toolHost(profile.HostID); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	normalized, exposed, err := domaintunnel.NormalizeProfile(profile)
	if err != nil {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
	}
	if exposed && !args.ConfirmExposed {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeExposureConfirmNeeded,
			fmt.Sprintf("隧道将监听非 loopback 地址 %s:%d，必须显式 confirm_exposed=true",
				normalized.ListenHost, normalized.ListenPort))
	}
	for _, running := range s.runningTunnelSnapshots() {
		if running.snapshot.ProfileID == profile.ID && running.snapshot.State == "running" {
			return OpsOutcome{Data: tunnelFromSnapshot(running.snapshot, running.hostID, running.source), Total: 1}, nil
		}
	}
	if s.tunnelPort == nil || s.pool == nil {
		return OpsOutcome{}, errors.New("隧道或 SSH 适配器未配置")
	}
	client, release, err := s.pool.Acquire(ctx, profile.HostID)
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	manager, err := s.tunnelPort.NewManager(client.Transport())
	if err != nil {
		release()
		return OpsOutcome{}, mapOpsError(err)
	}
	tunnelID := "mcp-" + normalized.ID
	snapshot, err := manager.Start(ctx, TunnelConfig{
		ID: tunnelID, ProfileID: normalized.ID, Name: normalized.Name,
		Protocol: normalized.Protocol, ListenHost: normalized.ListenHost, ListenPort: normalized.ListenPort,
		TargetHost: normalized.TargetHost, TargetPort: normalized.TargetPort,
		ConfirmExposed: args.ConfirmExposed,
	})
	if err != nil {
		_ = manager.Close()
		release()
		if strings.Contains(strings.ToLower(err.Error()), "loopback") || strings.Contains(err.Error(), "显式确认") {
			return OpsOutcome{}, NewToolCallError(ai.ErrCodeExposureConfirmNeeded, err.Error())
		}
		return OpsOutcome{}, mapOpsError(err)
	}
	binding := &bgTunnelBinding{
		id: snapshot.ID, profileID: normalized.ID, hostID: normalized.HostID,
		manager: manager, release: release,
	}
	s.mu.Lock()
	if existing := s.bgTunnelByProfileLocked(normalized.ID); existing != nil {
		s.mu.Unlock()
		_ = manager.Close()
		release()
		var existingSnap *TunnelSnapshot
		for _, item := range existing.manager.Snapshots() {
			value := item
			existingSnap = &value
			break
		}
		if existingSnap != nil {
			return OpsOutcome{Data: tunnelFromSnapshot(*existingSnap, existing.hostID, "mcp"), Total: 1}, nil
		}
		return OpsOutcome{Data: tunnelFromProfile(profile, nil, profile.HostID, ""), Total: 1}, nil
	}
	s.bgTunnels[snapshot.ID] = binding
	s.mu.Unlock()
	item := tunnelFromProfile(normalized, &snapshot, normalized.HostID, "mcp")
	return OpsOutcome{Data: item, Total: 1}, nil
}

func (s *OpsService) bgTunnelByProfileLocked(profileID string) *bgTunnelBinding {
	for _, binding := range s.bgTunnels {
		if binding.profileID == profileID {
			return binding
		}
	}
	return nil
}

func (s *OpsService) StopTunnel(ctx context.Context, args StopTunnelArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	args.TunnelID = strings.TrimSpace(args.TunnelID)
	args.ProfileID = strings.TrimSpace(args.ProfileID)
	if args.TunnelID == "" && args.ProfileID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "tunnel_id 与 profile_id 至少提供一个")
	}
	targetID := args.TunnelID
	if targetID == "" {
		targetID = args.ProfileID
	}
	found := false
	var stopErr error
	var background []*bgTunnelBinding
	if s != nil {
		s.mu.Lock()
		for key, binding := range s.bgTunnels {
			matched := args.TunnelID != "" && (key == args.TunnelID || binding.id == args.TunnelID)
			if !matched && args.ProfileID != "" && binding.profileID == args.ProfileID {
				matched = true
			}
			if matched {
				background = append(background, binding)
				delete(s.bgTunnels, key)
			}
		}
		s.mu.Unlock()
	}
	for _, binding := range background {
		found = true
		if err := binding.manager.Close(); err != nil && stopErr == nil {
			stopErr = err
		}
		binding.release()
	}
	if s != nil && s.tunnels != nil {
		if args.TunnelID != "" {
			if ok, err := s.tunnels.StopByIdentifier(args.TunnelID); err != nil && stopErr == nil {
				stopErr = err
			} else if ok {
				found = true
			}
		}
		if args.ProfileID != "" {
			if ok, err := s.tunnels.StopByIdentifier(args.ProfileID); err != nil && stopErr == nil {
				stopErr = err
			} else if ok {
				found = true
			}
		}
	}
	if stopErr != nil {
		return OpsOutcome{}, mapOpsError(stopErr)
	}
	return OpsOutcome{Data: map[string]any{
		"tunnel_id": args.TunnelID, "profile_id": args.ProfileID,
		"state": "stopped", "running": false, "stopped": true, "found": found,
	}, Total: 1}, nil
}

func (s *OpsService) withSFTP(ctx context.Context, hostID string, fn func(SFTPClient) error) error {
	if err := ctx.Err(); err != nil {
		return mapOpsError(err)
	}
	if _, err := s.toolHost(hostID); err != nil {
		return mapOpsError(err)
	}
	if s == nil || s.sftp == nil || s.pool == nil {
		return errors.New("SFTP 适配器未配置")
	}
	client, release, err := s.pool.Acquire(ctx, hostID)
	if err != nil {
		return mapOpsError(err)
	}
	defer release()
	remote, err := s.sftp.Open(ctx, client.Transport(), 32*1024)
	if err != nil {
		return mapOpsError(err)
	}
	done := make(chan error, 1)
	go func() {
		var result error
		defer func() {
			if recovered := recover(); recovered != nil {
				result = fmt.Errorf("SFTP 操作异常: %v", recovered)
			}
			done <- result
		}()
		result = fn(remote)
	}()
	select {
	case err := <-done:
		closeErr := remote.Close()
		if err != nil {
			return mapOpsError(err)
		}
		return mapOpsError(closeErr)
	case <-ctx.Done():
		remote.Abort()
		_ = remote.Close()
		s.pool.InvalidateHosts([]string{hostID})
		<-done
		return mapOpsError(context.Cause(ctx))
	}
}

func resolveRemotePath(remote SFTPClient, cleaned string) (string, error) {
	if cleaned == "~" || strings.HasPrefix(cleaned, "~/") {
		home, err := remote.Getwd()
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(home) == "" {
			return "", NewToolCallError(ai.ErrCodeInternalError, "无法解析远端主目录")
		}
		return ai.ExpandRemoteHome(home, cleaned), nil
	}
	return cleaned, nil
}

type OpsRemoteEntry struct {
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	Size       int64     `json:"size"`
	Mode       string    `json:"mode"`
	ModifiedAt time.Time `json:"modified_at,omitempty"`
}

func remoteFileType(mode fs.FileMode) string {
	switch {
	case mode&fs.ModeSymlink != 0:
		return "symlink"
	case mode.IsDir():
		return "dir"
	case mode.IsRegular():
		return "file"
	default:
		return "other"
	}
}

func (s *OpsService) ListRemoteDir(ctx context.Context, args ListRemoteDirArgs) (OpsOutcome, error) {
	args.HostID = strings.TrimSpace(args.HostID)
	if args.HostID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
	}
	cleaned, err := ai.ValidateRemotePath(args.Path, true)
	if err != nil {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
	}
	args.Path = cleaned
	if args.Limit <= 0 {
		args.Limit = 200
	}
	if args.Limit > 500 {
		args.Limit = 500
	}
	var resolved string
	var entries []OpsRemoteEntry
	var total int
	err = s.withSFTP(ctx, args.HostID, func(remote SFTPClient) error {
		path, err := resolveRemotePath(remote, args.Path)
		if err != nil {
			return err
		}
		resolved = path
		items, err := remote.ReadDir(path)
		if err != nil {
			return err
		}
		sort.SliceStable(items, func(i, j int) bool {
			left, right := strings.ToLower(items[i].Name()), strings.ToLower(items[j].Name())
			if left == right {
				return items[i].Name() < items[j].Name()
			}
			return left < right
		})
		total = len(items)
		if len(items) > args.Limit {
			items = items[:args.Limit]
		}
		entries = make([]OpsRemoteEntry, 0, len(items))
		for _, entry := range items {
			info, infoErr := entry.Info()
			if infoErr != nil {
				info, infoErr = remote.Lstat(pathpkg.Join(path, entry.Name()))
			}
			item := OpsRemoteEntry{Name: entry.Name(), Type: remoteFileType(entry.Type())}
			if infoErr == nil && info != nil {
				item.Type = remoteFileType(info.Mode())
				item.Size = info.Size()
				item.Mode = info.Mode().String()
				item.ModifiedAt = info.ModTime().UTC()
			}
			entries = append(entries, item)
		}
		return nil
	})
	if err != nil {
		return OpsOutcome{}, err
	}
	truncated := total > args.Limit
	return OpsOutcome{
		Data: map[string]any{"path": resolved, "entries": entries}, Truncated: truncated,
		Total: total,
	}, nil
}

type OpsRemoteStat struct {
	Path       string    `json:"path"`
	Type       string    `json:"type"`
	Size       int64     `json:"size"`
	Mode       string    `json:"mode"`
	ModifiedAt time.Time `json:"modified_at,omitempty"`
	Owner      string    `json:"owner,omitempty"`
}

func (s *OpsService) StatRemotePath(ctx context.Context, args StatRemotePathArgs) (OpsOutcome, error) {
	args.HostID = strings.TrimSpace(args.HostID)
	if args.HostID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
	}
	cleaned, err := ai.ValidateRemotePath(args.Path, false)
	if err != nil {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
	}
	args.Path = cleaned
	var result OpsRemoteStat
	err = s.withSFTP(ctx, args.HostID, func(remote SFTPClient) error {
		path, err := resolveRemotePath(remote, args.Path)
		if err != nil {
			return err
		}
		info, err := remote.Lstat(path)
		if err != nil {
			return err
		}
		result = OpsRemoteStat{
			Path: path, Type: remoteFileType(info.Mode()), Size: info.Size(),
			Mode: info.Mode().String(), ModifiedAt: info.ModTime().UTC(),
		}
		if s.sftp != nil {
			result.Owner = s.sftp.Owner(info)
		}
		return nil
	})
	if err != nil {
		return OpsOutcome{}, err
	}
	return OpsOutcome{Data: result, Total: 1}, nil
}

type OpsRemoteText struct {
	Path            string `json:"path"`
	Content         string `json:"content"`
	BytesRead       int    `json:"bytes_read"`
	Size            int64  `json:"size"`
	Truncated       bool   `json:"truncated"`
	Encoding        string `json:"encoding"`
	NonUTF8Replaced bool   `json:"non_utf8_replaced"`
}

func (s *OpsService) ReadRemoteText(ctx context.Context, args ReadRemoteTextArgs) (OpsOutcome, error) {
	args.HostID = strings.TrimSpace(args.HostID)
	if args.HostID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
	}
	cleaned, err := ai.ValidateRemotePath(args.Path, false)
	if err != nil {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
	}
	args.Path = cleaned
	maxBytes := args.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultRemoteRead
	}
	if maxBytes > maxRemoteReadBytes {
		maxBytes = maxRemoteReadBytes
	}
	var result OpsRemoteText
	err = s.withSFTP(ctx, args.HostID, func(remote SFTPClient) error {
		path, err := resolveRemotePath(remote, args.Path)
		if err != nil {
			return err
		}
		info, err := remote.Lstat(path)
		if err != nil {
			return err
		}
		if info.IsDir() || (info.Mode()&fs.ModeType != 0 && !info.Mode().IsRegular()) {
			return NewToolCallError(ai.ErrCodeInvalidArgument, "只能读取常规远端文件")
		}
		file, err := remote.Open(path)
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
		closeErr := file.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		truncated := len(data) > maxBytes
		if truncated {
			data = data[:maxBytes]
		}
		nonUTF8 := !utf8.Valid(data)
		content := string(data)
		if nonUTF8 {
			content = strings.ToValidUTF8(content, "\uFFFD")
		}
		encoding := "utf-8"
		if nonUTF8 {
			encoding = "utf-8-replaced"
		}
		result = OpsRemoteText{
			Path: path, Content: content, BytesRead: len(data), Size: info.Size(),
			Truncated: truncated, Encoding: encoding, NonUTF8Replaced: nonUTF8,
		}
		return nil
	})
	if err != nil {
		return OpsOutcome{}, err
	}
	return OpsOutcome{
		Data: result, Truncated: result.Truncated, OutputBytes: int64(result.BytesRead),
		OutputEncoding: result.Encoding, NonUTF8Replaced: result.NonUTF8Replaced, Total: 1,
	}, nil
}

func (s *OpsService) WriteRemoteText(ctx context.Context, args WriteRemoteTextArgs) (OpsOutcome, error) {
	args.HostID = strings.TrimSpace(args.HostID)
	if args.HostID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
	}
	cleaned, err := ai.ValidateRemotePath(args.Path, false)
	if err != nil {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
	}
	args.Path = cleaned
	args.Encoding = strings.ToLower(strings.TrimSpace(args.Encoding))
	if args.Encoding == "" || args.Encoding == "utf8" {
		args.Encoding = "utf-8"
	}
	var data []byte
	switch args.Encoding {
	case "base64":
		decoded, err := base64.StdEncoding.DecodeString(args.Content)
		if err != nil {
			return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "base64 内容无效")
		}
		data = decoded
	case "utf-8":
		data = []byte(args.Content)
	default:
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "encoding 仅支持 utf-8 或 base64")
	}
	if len(data) > maxRemoteWriteBytes {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "写入内容超过 1 MiB 上限")
	}
	releaseBusy, ok := s.beginHostBusy(args.HostID)
	if !ok {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeRateLimited, "该主机已有高风险操作在运行")
	}
	defer releaseBusy()
	return s.writeRemoteTextLocked(ctx, args, data)
}

func (s *OpsService) writeRemoteTextLocked(ctx context.Context, args WriteRemoteTextArgs, data []byte) (OpsOutcome, error) {
	var resolved string
	err := s.withSFTP(ctx, args.HostID, func(remote SFTPClient) error {
		path, err := resolveRemotePath(remote, args.Path)
		if err != nil {
			return err
		}
		resolved = path
		if !args.Overwrite {
			if _, statErr := remote.Lstat(path); statErr == nil {
				return NewToolCallError(ai.ErrCodeInvalidArgument, "目标已存在且 overwrite=false")
			} else if !errors.Is(statErr, os.ErrNotExist) && !errors.Is(statErr, fs.ErrNotExist) {
				return statErr
			}
		}
		tempName := pathpkg.Join(pathpkg.Dir(path), ".mterm-ai-"+strings.TrimPrefix(model.NewID("w"), "w-")+".tmp")
		file, err := remote.Create(tempName)
		if err != nil {
			return err
		}
		written, writeErr := file.Write(data)
		if writeErr == nil && written != len(data) {
			writeErr = io.ErrShortWrite
		}
		closeErr := file.Close()
		if writeErr != nil {
			_ = remote.Remove(tempName)
			return writeErr
		}
		if closeErr != nil {
			_ = remote.Remove(tempName)
			return closeErr
		}
		if err := remote.PosixRename(tempName, path); err != nil {
			_ = remote.Remove(tempName)
			return err
		}
		return nil
	})
	if err != nil {
		return OpsOutcome{}, err
	}
	return OpsOutcome{
		Data: map[string]any{
			"path": resolved, "bytes_written": len(data), "encoding": args.Encoding,
			"overwrite": args.Overwrite,
		},
		OutputBytes: int64(len(data)), Total: 1,
	}, nil
}

func (s *OpsService) DeleteRemotePath(ctx context.Context, args DeleteRemotePathArgs) (OpsOutcome, error) {
	args.HostID = strings.TrimSpace(args.HostID)
	if args.HostID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
	}
	cleaned, err := ai.ValidateRemoteDeletePath(args.Path)
	if err != nil {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, err.Error())
	}
	args.Path = cleaned
	if !args.Confirm {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "破坏性删除必须显式 confirm=true")
	}
	releaseBusy, ok := s.beginHostBusy(args.HostID)
	if !ok {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeRateLimited, "该主机已有高风险操作在运行")
	}
	defer releaseBusy()
	deleted := 0
	var resolved string
	err = s.withSFTP(ctx, args.HostID, func(remote SFTPClient) error {
		path, err := resolveRemotePath(remote, args.Path)
		if err != nil {
			return err
		}
		if path == "/" || path == "." {
			return NewToolCallError(ai.ErrCodeInvalidArgument, "禁止删除根目录或当前目录")
		}
		resolved = path
		info, err := remote.Lstat(path)
		if err != nil {
			return err
		}
		if info.IsDir() && info.Mode()&fs.ModeSymlink == 0 && !args.Recursive {
			return NewToolCallError(ai.ErrCodeInvalidArgument, "删除目录必须设置 recursive=true")
		}
		removed, err := deleteRemoteTree(remote, path, 0, &deleted)
		if err != nil {
			return err
		}
		if !removed {
			return NewToolCallError(ai.ErrCodeNotFound, "远端路径不存在")
		}
		return nil
	})
	if err != nil {
		return OpsOutcome{}, err
	}
	return OpsOutcome{
		Data: map[string]any{
			"path": resolved, "deleted": deleted, "recursive": args.Recursive,
		},
		Total: 1,
	}, nil
}

func deleteRemoteTree(remote SFTPClient, target string, depth int, counter *int) (bool, error) {
	if depth > maxRemoteDeleteDepth {
		return false, NewToolCallError(ai.ErrCodeInvalidArgument, "远端目录层级超过安全上限")
	}
	info, err := remote.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if info.IsDir() && info.Mode()&fs.ModeSymlink == 0 {
		entries, err := remote.ReadDir(target)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			child := pathpkg.Join(target, entry.Name())
			childInfo, err := remote.Lstat(child)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) || errors.Is(err, fs.ErrNotExist) {
					continue
				}
				return false, err
			}
			if childInfo.IsDir() && childInfo.Mode()&fs.ModeSymlink == 0 {
				if _, err := deleteRemoteTree(remote, child, depth+1, counter); err != nil {
					return false, err
				}
				continue
			}
			if *counter >= maxRemoteDeleteItems {
				return false, NewToolCallError(ai.ErrCodeInvalidArgument, "删除条目数超过安全上限")
			}
			if err := remote.Remove(child); err != nil {
				return false, err
			}
			*counter++
		}
	}
	if *counter >= maxRemoteDeleteItems {
		return false, NewToolCallError(ai.ErrCodeInvalidArgument, "删除条目数超过安全上限")
	}
	if err := remote.Remove(target); err != nil {
		return false, err
	}
	*counter++
	return true, nil
}

type OpsRemoteCommand struct {
	ExitCode        int    `json:"exit_code"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	DurationMS      int64  `json:"duration_ms"`
	StdoutTruncated bool   `json:"stdout_truncated"`
	StderrTruncated bool   `json:"stderr_truncated"`
	StdoutBytes     int64  `json:"stdout_bytes"`
	StderrBytes     int64  `json:"stderr_bytes"`
	Encoding        string `json:"encoding"`
	NonUTF8Replaced bool   `json:"non_utf8_replaced"`
	WorkDir         string `json:"workdir,omitempty"`
}

func (s *OpsService) RunRemoteCommand(ctx context.Context, args RunRemoteCommandArgs) (OpsOutcome, error) {
	args.HostID = strings.TrimSpace(args.HostID)
	if args.HostID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
	}
	if strings.TrimSpace(args.Command) == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "command 不能为空")
	}
	if reason, interactive := ai.InteractiveCommandReason(args.Command); interactive {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInteractiveRequired,
			reason+"。MCP 不会自动执行交互式命令，请在 mterm 中打开主机终端手动运行。")
	}
	if args.WorkDir != "" {
		if len(args.WorkDir) > maxWorkdirLen {
			return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "workdir 过长")
		}
		cleaned, err := ai.ValidateRemotePath(args.WorkDir, false)
		if err != nil {
			return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "workdir: "+err.Error())
		}
		args.WorkDir = cleaned
	}
	if _, err := s.toolHost(args.HostID); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	if s == nil || s.exec == nil || s.pool == nil {
		return OpsOutcome{}, errors.New("远端执行适配器未配置")
	}
	releaseBusy, ok := s.beginHostBusy(args.HostID)
	if !ok {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeRateLimited, "该主机已有高风险操作在运行")
	}
	defer releaseBusy()
	select {
	case s.remoteSem <- struct{}{}:
		defer func() { <-s.remoteSem }()
	default:
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeRateLimited, "并发远端命令数已达上限")
	}
	timeout := time.Duration(args.TimeoutSecs) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if timeout > 300*time.Second {
		timeout = 300 * time.Second
	}
	client, release, err := s.pool.Acquire(ctx, args.HostID)
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	defer release()
	start := time.Now()
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	output, err := s.exec.Exec(execCtx, client.Transport(), RemoteExecRequest{
		Command: args.Command, WorkDir: args.WorkDir, Timeout: timeout,
		MaxStdoutBytes: remoteExecOutputLimit, MaxStderrBytes: remoteExecOutputLimit,
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return OpsOutcome{}, &ToolCallError{
				Code:    ai.ErrCodeRemoteTimeout,
				Message: fmt.Sprintf("远端命令在 %s 后超时，已终止远端会话", timeout.Round(time.Second)),
				Cause:   err,
			}
		}
		if errors.Is(err, context.Canceled) {
			return OpsOutcome{}, &ToolCallError{Code: ai.ErrCodeCancelled, Message: "远端命令已取消", Cause: err}
		}
		return OpsOutcome{}, mapOpsError(err)
	}
	output.Stdout, output.StdoutTruncated, output.StdoutBytes = clampExecBytes(
		output.Stdout, remoteExecOutputLimit, output.StdoutTruncated, output.StdoutBytes,
	)
	output.Stderr, output.StderrTruncated, output.StderrBytes = clampExecBytes(
		output.Stderr, remoteExecOutputLimit, output.StderrTruncated, output.StderrBytes,
	)
	if output.Duration <= 0 {
		output.Duration = time.Since(start)
	}
	encoding := output.Encoding
	if encoding == "" {
		encoding = "utf-8"
	}
	data := OpsRemoteCommand{
		ExitCode: output.ExitCode, Stdout: string(output.Stdout), Stderr: string(output.Stderr),
		DurationMS:      output.Duration.Milliseconds(),
		StdoutTruncated: output.StdoutTruncated, StderrTruncated: output.StderrTruncated,
		StdoutBytes: output.StdoutBytes, StderrBytes: output.StderrBytes,
		Encoding: encoding, NonUTF8Replaced: output.NonUTF8Replaced, WorkDir: args.WorkDir,
	}
	if !utf8.Valid(output.Stdout) {
		data.Stdout = strings.ToValidUTF8(data.Stdout, "\uFFFD")
		data.NonUTF8Replaced = true
	}
	if !utf8.Valid(output.Stderr) {
		data.Stderr = strings.ToValidUTF8(data.Stderr, "\uFFFD")
		data.NonUTF8Replaced = true
	}
	if data.NonUTF8Replaced && data.Encoding == "utf-8" {
		data.Encoding = "utf-8-replaced"
	}
	totalBytes := output.StdoutBytes + output.StderrBytes
	if totalBytes == 0 {
		totalBytes = int64(len(output.Stdout) + len(output.Stderr))
	}
	return OpsOutcome{
		Data: data, Truncated: output.StdoutTruncated || output.StderrTruncated,
		OutputBytes: totalBytes, ExitCode: output.ExitCode,
		StdoutTruncated: output.StdoutTruncated, StderrTruncated: output.StderrTruncated,
		OutputEncoding: data.Encoding, NonUTF8Replaced: data.NonUTF8Replaced, Total: 1,
	}, nil
}

func clampExecBytes(data []byte, limit int64, alreadyTruncated bool, reportedTotal int64) ([]byte, bool, int64) {
	if limit <= 0 {
		limit = remoteExecOutputLimit
	}
	total := reportedTotal
	if total < int64(len(data)) {
		total = int64(len(data))
	}
	if int64(len(data)) > limit {
		data = data[:limit]
		alreadyTruncated = true
	}
	return data, alreadyTruncated, total
}

type OpsTrustedHost struct {
	Host        string `json:"host"`
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	Marker      string `json:"marker,omitempty"`
	Line        int    `json:"line,omitempty"`
}

func (s *OpsService) ListTrustedHosts(ctx context.Context, args ListTrustedHostsArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	if s == nil || s.hostKeys == nil {
		return OpsOutcome{}, errors.New("主机密钥服务未配置")
	}
	entries, err := s.hostKeys.List()
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	query := strings.ToLower(strings.TrimSpace(args.Query))
	items := make([]OpsTrustedHost, 0, len(entries))
	for _, entry := range entries {
		if query != "" && !strings.Contains(strings.ToLower(entry.Host+"\n"+entry.Type+"\n"+entry.Fingerprint+"\n"+entry.Marker), query) {
			continue
		}
		items = append(items, OpsTrustedHost{
			Host: entry.Host, Type: entry.Type, Fingerprint: entry.Fingerprint,
			Marker: entry.Marker, Line: entry.Line,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Host == items[j].Host {
			return items[i].Fingerprint < items[j].Fingerprint
		}
		return items[i].Host < items[j].Host
	})
	page, hasMore, next := pageSlice(items, args.Offset, args.Limit)
	return OpsOutcome{
		Data: map[string]any{"trusted_hosts": page}, Truncated: hasMore, HasMore: hasMore,
		NextOffset: next, Total: len(items),
	}, nil
}

type OpsHistoryEntry struct {
	ID      string    `json:"id"`
	HostID  string    `json:"host_id"`
	Command string    `json:"command"`
	Source  string    `json:"source"`
	At      time.Time `json:"at"`
}

func (s *OpsService) SearchHistory(ctx context.Context, args SearchHistoryArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	if s == nil || s.history == nil {
		return OpsOutcome{}, errors.New("历史服务未配置")
	}
	hostFilter, prefix := history.NormalizeSearch(strings.TrimSpace(args.HostID), strings.TrimSpace(args.Prefix))
	all, err := s.history.Search(hostFilter, prefix, history.MaxEntries+1)
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	items := make([]OpsHistoryEntry, 0, len(all))
	for _, entry := range all {
		if !history.Match(entry, hostFilter, prefix) {
			continue
		}
		items = append(items, OpsHistoryEntry{
			ID: entry.ID, HostID: entry.HostID, Command: security.Redact(entry.Command),
			Source: entry.Source, At: entry.At.UTC(),
		})
	}
	page, hasMore, next := pageSlice(items, args.Offset, args.Limit)
	return OpsOutcome{
		Data: map[string]any{"history": page}, Truncated: hasMore, HasMore: hasMore,
		NextOffset: next, Total: len(items),
	}, nil
}

type OpsHostDelete struct {
	HostID  string `json:"host_id"`
	Deleted bool   `json:"deleted"`
}

func (s *OpsService) SaveHost(ctx context.Context, args SaveHostArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	if s == nil || s.hosts == nil {
		return OpsOutcome{}, errors.New("主机服务未配置")
	}
	if err := normalizeSaveHostArgs(&args); err != nil {
		return OpsOutcome{}, err
	}
	var host model.Host
	if args.HostID != "" {
		existing, err := s.toolHost(args.HostID)
		if err != nil {
			return OpsOutcome{}, mapOpsError(err)
		}
		host = existing
	}
	if args.Name != nil {
		host.Name = *args.Name
	}
	if args.Addr != nil {
		host.Addr = *args.Addr
	}
	if args.Port != nil {
		host.Port = *args.Port
	}
	if args.User != nil {
		host.User = *args.User
	}
	if args.Auth != nil {
		host.Auth = model.AuthMode(*args.Auth)
	}
	if args.GroupID != nil {
		host.GroupID = *args.GroupID
	}
	if args.Tags != nil {
		host.Tags = append([]string(nil), args.Tags...)
	}
	if args.Notes != nil {
		host.Notes = *args.Notes
	}
	if args.Environment != nil {
		host.Environment = *args.Environment
	}
	if args.Project != nil {
		host.Project = *args.Project
	}
	if args.ProxyJump != nil {
		host.ProxyJump = *args.ProxyJump
	}
	if args.AgentForwarding != nil {
		host.AgentForwarding = *args.AgentForwarding
	}
	saved, err := s.hosts.Save(host)
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	return OpsOutcome{Data: hostSummary(saved), Total: 1}, nil
}

func (s *OpsService) DeleteHost(ctx context.Context, args DeleteHostArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	args.HostID = strings.TrimSpace(args.HostID)
	if args.HostID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "host_id 不能为空")
	}
	if !args.Confirm {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "删除主机必须显式 confirm=true")
	}
	if _, err := s.toolHost(args.HostID); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	releaseBusy, ok := s.beginHostBusy(args.HostID)
	if !ok {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeRateLimited, "该主机已有操作在运行")
	}
	defer releaseBusy()
	if err := s.hosts.Delete(args.HostID); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	s.InvalidateHosts([]string{args.HostID})
	return OpsOutcome{Data: OpsHostDelete{HostID: args.HostID, Deleted: true}, Total: 1}, nil
}

type OpsGroupResult struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Sort      int    `json:"sort"`
	IsDefault bool   `json:"is_default"`
	HostCount int    `json:"host_count"`
}

func (s *OpsService) SaveGroup(ctx context.Context, args SaveGroupArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	args.GroupID = strings.TrimSpace(args.GroupID)
	args.Name = strings.TrimSpace(args.Name)
	if args.Name == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "分组名称不能为空")
	}
	if s == nil || s.groups == nil {
		return OpsOutcome{}, errors.New("分组服务未配置")
	}
	groups, err := s.groups.List()
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	group := model.Group{ID: args.GroupID, Name: args.Name}
	if args.GroupID != "" {
		found := false
		for _, existing := range groups {
			if existing.ID == args.GroupID {
				group = existing
				group.Name = args.Name
				found = true
				break
			}
		}
		if !found {
			group.Sort = len(groups) + 1
		}
	}
	if args.Default != nil {
		group.IsDefault = *args.Default
	}
	saved, err := s.groups.Save(group)
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	count := 0
	if s.hosts != nil {
		hosts, err := s.hosts.List()
		if err == nil {
			for _, host := range hosts {
				if host.GroupID == saved.ID {
					count++
				}
			}
		}
	}
	return OpsOutcome{Data: OpsGroupResult{
		ID: saved.ID, Name: saved.Name, Sort: saved.Sort,
		IsDefault: saved.IsDefault, HostCount: count,
	}, Total: 1}, nil
}

func (s *OpsService) DeleteGroup(ctx context.Context, args DeleteGroupArgs) (OpsOutcome, error) {
	if err := ctx.Err(); err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	args.GroupID = strings.TrimSpace(args.GroupID)
	args.TargetGroupID = strings.TrimSpace(args.TargetGroupID)
	if args.GroupID == "" {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "group_id 不能为空")
	}
	if args.DeleteHosts && !args.Confirm {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "连同主机删除分组时必须显式 confirm=true")
	}
	if s == nil || s.groups == nil {
		return OpsOutcome{}, errors.New("分组服务未配置")
	}
	groups, err := s.groups.List()
	if err != nil {
		return OpsOutcome{}, mapOpsError(err)
	}
	found := false
	var target model.Group
	for _, group := range groups {
		if group.ID == args.GroupID {
			target = group
			found = true
			break
		}
	}
	if !found {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeNotFound, "分组不存在: "+args.GroupID)
	}
	if target.IsDefault {
		return OpsOutcome{}, NewToolCallError(ai.ErrCodeInvalidArgument, "默认分组不能删除")
	}
	removedHosts := []string{}
	if args.DeleteHosts {
		ids, err := s.groups.RemoveWithDelete(args.GroupID)
		if err != nil {
			return OpsOutcome{}, mapOpsError(err)
		}
		removedHosts = ids
		if len(ids) > 0 {
			s.InvalidateHosts(ids)
		}
	} else {
		if args.TargetGroupID != "" {
			targetExists := false
			for _, group := range groups {
				if group.ID == args.TargetGroupID && group.ID != args.GroupID {
					targetExists = true
					break
				}
			}
			if !targetExists {
				return OpsOutcome{}, NewToolCallError(ai.ErrCodeNotFound, "目标分组不存在: "+args.TargetGroupID)
			}
		}
		if err := s.groups.RemoveWithMove(args.GroupID, args.TargetGroupID); err != nil {
			return OpsOutcome{}, mapOpsError(err)
		}
	}
	return OpsOutcome{Data: map[string]any{
		"group_id": args.GroupID, "deleted": true, "removed_hosts": removedHosts,
	}, Total: 1}, nil
}

// InvalidateHosts closes background sessions and tunnels for deleted hosts.
func (s *OpsService) InvalidateHosts(ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	idSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			idSet[id] = true
		}
	}
	if len(idSet) == 0 {
		return
	}
	s.mu.Lock()
	var closing []*bgTunnelBinding
	for key, binding := range s.bgTunnels {
		if idSet[binding.hostID] {
			closing = append(closing, binding)
			delete(s.bgTunnels, key)
		}
	}
	s.mu.Unlock()
	for _, binding := range closing {
		_ = binding.manager.Close()
		binding.release()
	}
	if s.pool != nil {
		s.pool.InvalidateHosts(ids)
	}
}

// CloseAll stops every MCP-owned tunnel and releases pooled background SSH
// clients while keeping the service usable after a server restart.
func (s *OpsService) CloseAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	var closing []*bgTunnelBinding
	for key, binding := range s.bgTunnels {
		closing = append(closing, binding)
		delete(s.bgTunnels, key)
	}
	s.mu.Unlock()
	for _, binding := range closing {
		_ = binding.manager.Close()
		binding.release()
	}
	if s.pool != nil {
		s.pool.CloseAll()
	}
}

// SetSessionIdleTimeout overrides the background session idle timeout.
func (s *OpsService) SetSessionIdleTimeout(timeout time.Duration) {
	if s != nil && s.pool != nil {
		s.pool.SetIdleTimeout(timeout)
	}
}

// BackgroundSessionCount reports pooled background host entries.
func (s *OpsService) BackgroundSessionCount() int {
	if s == nil || s.pool == nil {
		return 0
	}
	return s.pool.EntryCount()
}

// Shutdown permanently closes MCP-owned background resources.
func (s *OpsService) Shutdown() {
	if s == nil {
		return
	}
	s.CloseAll()
	if s.pool != nil {
		s.pool.Shutdown()
	}
}
