package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain"
	"mterm/internal/domain/plugin"
	"mterm/internal/domain/security"
)

const (
	hostMethodHostsList             = "host.hosts.list"
	hostMethodSessionGet            = "host.session.get"
	hostMethodSessionSystem         = "host.session.system.snapshot"
	hostMethodSessionKubectl        = "host.session.kubectl"
	hostMethodSessionTerminalInsert = "host.session.terminal.insert"
	hostMethodStorageGet            = "host.storage.get"
	hostMethodStorageSet            = "host.storage.set"
	hostMethodStorageDelete         = "host.storage.delete"
	hostMethodStorageList           = "host.storage.list"
	hostMethodSecretsGet            = "host.secrets.get"
	hostMethodSecretsSet            = "host.secrets.set"
	hostMethodSecretsDelete         = "host.secrets.delete"
	hostMethodNotify                = "host.notify"
	hostMethodClipboardWrite        = "host.clipboard.write"
	hostMethodLinksOpen             = "host.links.open"
	hostMethodSSHExecute            = "host.ssh.execute"
	hostMethodSFTPRead              = "host.sftp.read"
	hostMethodSFTPWrite             = "host.sftp.write"
	hostMethodTunnelsList           = "host.tunnels.list"
	hostMethodTunnelsStart          = "host.tunnels.start"
	hostMethodTunnelsStop           = "host.tunnels.stop"
	hostMethodActionRequest         = "host.action.request"
	hostMethodActionComplete        = "host.action.complete"
)

const (
	hostErrParse          = -32700
	hostErrInvalidRequest = -32600
	hostErrMethodNotFound = -32601
	hostErrInvalidParams  = -32602
	hostErrInternal       = -32000
	hostErrPermission     = pluginapi.HostErrorCodePermissionDenied
	hostErrNotFound       = -32004
	hostErrInvalid        = -32005
	hostErrRateLimited    = -32006
	hostErrDenied         = -32007
	hostErrUnavailable    = -32008
	hostErrCancelled      = -32800
)

type actionLeaseRecord struct {
	PluginID string
	Action   string
	Expires  time.Time
}

var (
	storageNamespacePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	storageKeyPattern       = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	secretKeyPattern        = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

func hostMethodCatalog() []string {
	return []string{
		hostMethodHostsList, hostMethodSessionGet, hostMethodSessionSystem, hostMethodSessionKubectl,
		hostMethodSessionTerminalInsert,
		hostMethodStorageGet, hostMethodStorageSet, hostMethodStorageDelete, hostMethodStorageList,
		hostMethodSecretsGet, hostMethodSecretsSet, hostMethodSecretsDelete,
		hostMethodNotify, hostMethodClipboardWrite, hostMethodLinksOpen,
		hostMethodSSHExecute, hostMethodSFTPRead, hostMethodSFTPWrite,
		hostMethodTunnelsList, hostMethodTunnelsStart, hostMethodTunnelsStop,
		hostMethodActionRequest, hostMethodActionComplete,
	}
}

func hostFailure(code int, message string) error {
	return &HostError{Code: code, Message: message}
}

func hostFailureReason(code int, reason, message string) error {
	return &HostError{Code: code, Reason: reason, Message: message}
}

func permissionDenied(permission string) error {
	return hostFailureReason(hostErrPermission, pluginapi.HostErrorReasonPermissionDenied, "permission_denied: 缺少权限 "+permission)
}

func (m *Manager) handleHostCall(ctx context.Context, item plugin.Installation, method string, params json.RawMessage) (any, error) {
	start := time.Now()
	granted := item.ActivePermissions()
	has := func(permission string) bool { return containsString(granted, permission) }
	require := func(permission string) error {
		if !has(permission) {
			return permissionDenied(permission)
		}
		return nil
	}
	if len(params) > pluginapi.MaxFrameBytes || !utf8.Valid(params) {
		return nil, hostFailure(hostErrInvalidParams, "宿主请求参数无效或超过上限")
	}
	if len(params) > 0 && !json.Valid(params) {
		return nil, hostFailure(hostErrInvalidParams, "宿主请求参数不是合法 JSON")
	}
	if hardDeniedHostMethod(method) {
		return nil, hostFailureReason(hostErrPermission, pluginapi.HostErrorReasonPermissionDenied, "permission_denied: 该宿主能力被核心永久禁止")
	}
	var (
		result      any
		err         error
		risk        = "low"
		auditTarget = ""
	)
	switch method {
	case hostMethodHostsList:
		if err = require(plugin.PermissionHostsRead); err == nil {
			result, err = m.hostInvoke(ctx, item, "hosts.list", params)
		}
	case hostMethodSessionGet:
		if err = require(plugin.PermissionSessionContext); err == nil {
			result, err = m.hostSession(item.ID, params)
		}
	case hostMethodSessionSystem:
		risk = "elevated"
		if err = require(plugin.PermissionSessionContext); err == nil {
			if err = require(plugin.PermissionSessionSystemRead); err == nil {
				result, auditTarget, err = m.hostSessionSystem(ctx, item, params)
			}
		}
	case hostMethodSessionKubectl:
		risk = "elevated"
		if err = require(plugin.PermissionSessionContext); err == nil {
			if err = require(plugin.PermissionSessionK8sRead); err == nil {
				result, auditTarget, err = m.hostSessionKubectl(ctx, item, params)
			}
		}
	case hostMethodSessionTerminalInsert:
		risk = "elevated"
		if err = require(plugin.PermissionSessionContext); err == nil {
			if err = require(plugin.PermissionSessionTerminalInsert); err == nil {
				result, auditTarget, err = m.hostSessionTerminalInsert(ctx, item, params)
			}
		}
	case hostMethodStorageGet:
		if err = require(plugin.PermissionStorageSelf); err == nil {
			result, err = m.hostStorageGet(item.ID, params)
		}
	case hostMethodStorageSet:
		if err = require(plugin.PermissionStorageSelf); err == nil {
			result, err = m.hostStorageSet(item.ID, params)
		}
	case hostMethodStorageDelete:
		if err = require(plugin.PermissionStorageSelf); err == nil {
			result, err = m.hostStorageDelete(item.ID, params)
		}
	case hostMethodStorageList:
		if err = require(plugin.PermissionStorageSelf); err == nil {
			result, err = m.hostStorageList(item.ID, params)
		}
	case hostMethodSecretsGet:
		if err = require(plugin.PermissionSecretsSelf); err == nil {
			result, err = m.hostSecretsGet(item.ID, params)
		}
	case hostMethodSecretsSet:
		if err = require(plugin.PermissionSecretsSelf); err == nil {
			result, err = m.hostSecretsSet(item.ID, params)
		}
	case hostMethodSecretsDelete:
		if err = require(plugin.PermissionSecretsSelf); err == nil {
			result, err = m.hostSecretsDelete(item.ID, params)
		}
	case hostMethodNotify:
		if err = require(plugin.PermissionNotifications); err == nil {
			result, err = m.hostNotify(ctx, item.ID, params)
		}
	case hostMethodClipboardWrite:
		risk = "elevated"
		if err = require(plugin.PermissionClipboardWrite); err == nil {
			result, err = m.hostClipboardWrite(ctx, item.ID, params)
		}
	case hostMethodLinksOpen:
		risk = "elevated"
		if err = require(plugin.PermissionLinksOpen); err == nil {
			result, err = m.hostOpenLink(ctx, params)
		}
	case hostMethodSSHExecute:
		risk = "high"
		if err = require(plugin.PermissionSSHExecute); err == nil {
			result, err = m.hostInvoke(ctx, item, "ssh.execute", params)
		}
	case hostMethodSFTPRead:
		risk = "elevated"
		if err = require(plugin.PermissionSFTPRead); err == nil {
			result, err = m.hostInvoke(ctx, item, "sftp.read", params)
		}
	case hostMethodSFTPWrite:
		risk = "high"
		if err = require(plugin.PermissionSFTPWrite); err == nil {
			result, err = m.hostInvoke(ctx, item, "sftp.write", params)
		}
	case hostMethodTunnelsList, hostMethodTunnelsStart, hostMethodTunnelsStop:
		risk = "high"
		if err = require(plugin.PermissionTunnelsManage); err == nil {
			result, err = m.hostInvoke(ctx, item, strings.TrimPrefix(method, "host."), params)
		}
	case hostMethodActionRequest:
		risk = "high"
		if err = require(plugin.PermissionExternalAction); err == nil {
			result, err = m.hostRequestAction(ctx, item, params)
		}
	case hostMethodActionComplete:
		risk = "high"
		if err = require(plugin.PermissionExternalAction); err == nil {
			result, err = m.hostCompleteAction(item.ID, params)
		}
	default:
		err = hostFailure(hostErrMethodNotFound, "method_not_found: 不支持的宿主方法")
	}
	status := "success"
	if err != nil {
		status = hostAuditStatus(err)
	}
	m.recordHostAudit(ctx, item, method, escalationForMethod(method, risk), status, params, auditTarget, err, start)
	return result, err
}

func hostAuditStatus(err error) string {
	var hostErr *HostError
	if errors.As(err, &hostErr) {
		switch hostErr.Code {
		case hostErrPermission, hostErrDenied:
			return "denied"
		case hostErrCancelled:
			return "cancelled"
		}
	}
	return "error"
}

func escalationForMethod(method, declared string) string {
	// Risk is owned by the host; plugins cannot downgrade it.
	switch method {
	case hostMethodSSHExecute, hostMethodSFTPWrite, hostMethodTunnelsStart, hostMethodTunnelsStop, hostMethodActionRequest, hostMethodActionComplete:
		return "high"
	case hostMethodSFTPRead, hostMethodClipboardWrite, hostMethodLinksOpen, hostMethodSessionSystem, hostMethodSessionKubectl, hostMethodSessionTerminalInsert:
		return "elevated"
	default:
		return declared
	}
}

func hardDeniedHostMethod(method string) bool {
	for _, prefix := range []string{
		"host.updater.", "host.policy.", "host.settings.", "host.database.", "host.db.",
		"host.terminal.", "host.shell.", "host.localexec.", "host.mcp.", "host.credential.",
		"host.credentials.", "host.hostcredential.", "host.privatekey.", "host.secret.app.",
	} {
		if strings.HasPrefix(method, prefix) {
			return true
		}
	}
	return false
}

func isPermissionError(err error) bool {
	var hostErr *HostError
	return errors.As(err, &hostErr) && (hostErr.Code == hostErrPermission || hostErr.Code == hostErrDenied)
}

func (m *Manager) hostInvoke(ctx context.Context, item plugin.Installation, operation string, params json.RawMessage) (any, error) {
	if m.config.HostPort == nil {
		return nil, hostFailure(hostErrUnavailable, "宿主操作桥接未配置")
	}
	caller := application.PluginHostCaller{
		PluginID: item.ID, PluginVersion: item.ActiveVersion, PackageDigest: item.InstalledDigest,
		PublisherFingerprint: item.PublisherFingerprint, Source: item.Source,
		Trust: item.Trust, GrantedPermissions: append([]string(nil), item.ActivePermissions()...),
	}
	result, err := m.config.HostPort.Invoke(ctx, caller, operation, params)
	if err == nil {
		return result, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, hostFailure(hostErrCancelled, "操作已取消或超时")
	}
	var hostErr *HostError
	if errors.As(err, &hostErr) {
		return nil, err
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "policy") || strings.Contains(lower, "deny") || strings.Contains(lower, "denied") || strings.Contains(lower, "审批") || strings.Contains(lower, "拒绝") {
		return nil, hostFailure(hostErrDenied, "operation_denied: "+boundedText(err.Error(), 512))
	}
	return nil, hostFailure(hostErrInternal, boundedText(err.Error(), 512))
}

func (m *Manager) hostSession(pluginID string, params json.RawMessage) (any, error) {
	var req struct {
		Key string `json:"key"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, hostFailure(hostErrInvalidParams, "会话参数无效")
		}
	}
	req.Key = strings.TrimSpace(req.Key)
	if req.Key == "" {
		// The caller supplied no session key; return only an existing
		// explicitly-registered session snapshot, never a terminal buffer.
		return m.latestSanitizedSession(pluginID), nil
	}
	if len(req.Key) > 256 || strings.ContainsAny(req.Key, "\x00\r\n") {
		return nil, hostFailure(hostErrInvalidParams, "会话键无效")
	}
	return m.sanitizedSession(pluginID, req.Key), nil
}

func decodeStrictHostParams(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" {
		raw = json.RawMessage(`{}`)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("多余参数")
	}
	return nil
}

func (m *Manager) remoteSessionForHost(pluginID, sessionKey string) (pluginapi.SessionInfo, error) {
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" || len(sessionKey) > 256 || strings.ContainsFunc(sessionKey, unicode.IsControl) {
		return pluginapi.SessionInfo{}, hostFailure(hostErrInvalidParams, "会话键无效")
	}
	info := m.sanitizedSession(pluginID, sessionKey)
	if info.Key == "" {
		return pluginapi.SessionInfo{}, hostFailure(hostErrNotFound, "当前插件未绑定该会话或会话已失效")
	}
	if strings.TrimSpace(info.HostID) == "" {
		return pluginapi.SessionInfo{}, hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionUnavailable, "当前会话不是远程 SSH 会话")
	}
	if !info.Connected {
		return pluginapi.SessionInfo{}, hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionDisconnected, "当前 SSH 会话未连接或已断开")
	}
	return info, nil
}

func sessionPaneKey(info pluginapi.SessionInfo) string {
	for _, key := range []string{info.PaneKey, info.Key, info.TabKey} {
		if strings.TrimSpace(key) != "" {
			return strings.TrimSpace(key)
		}
	}
	return ""
}

func (m *Manager) hostSessionSystem(ctx context.Context, item plugin.Installation, raw json.RawMessage) (any, string, error) {
	var req pluginapi.SessionSystemSnapshotRequest
	if err := decodeStrictHostParams(raw, &req); err != nil {
		return nil, "", hostFailure(hostErrInvalidParams, "系统指标请求参数无效")
	}
	info, err := m.remoteSessionForHost(item.ID, req.SessionKey)
	if err != nil {
		return nil, "", err
	}
	paneKey := sessionPaneKey(info)
	if paneKey == "" {
		return nil, "", hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionUnavailable, "当前会话缺少有效的终端窗格")
	}
	internal, _ := json.Marshal(hostSessionReadTarget{HostID: info.HostID, PaneKey: paneKey})
	result, err := m.hostInvoke(ctx, item, "session.system.snapshot", internal)
	return result, info.HostID, err
}

func (m *Manager) hostSessionKubectl(ctx context.Context, item plugin.Installation, raw json.RawMessage) (any, string, error) {
	var req pluginapi.SessionKubectlRequest
	if err := decodeStrictHostParams(raw, &req); err != nil {
		return nil, "", hostFailure(hostErrInvalidParams, "Kubernetes 查询参数无效")
	}
	info, err := m.remoteSessionForHost(item.ID, req.SessionKey)
	if err != nil {
		return nil, "", err
	}
	paneKey := sessionPaneKey(info)
	if paneKey == "" {
		return nil, "", hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionUnavailable, "当前会话缺少有效的终端窗格")
	}
	internal, _ := json.Marshal(hostSessionKubectlParams{
		HostID: info.HostID, PaneKey: paneKey,
		Operation: req.Operation, Resource: req.Resource, Namespace: req.Namespace,
		Name: req.Name, Context: req.Context, Container: req.Container,
		RelatedObjectKind: req.RelatedObjectKind, RelatedObjectName: req.RelatedObjectName,
		LabelSelector: req.LabelSelector, FieldSelector: req.FieldSelector,
	})
	result, err := m.hostInvoke(ctx, item, "session.kubectl", internal)
	return result, info.HostID, err
}

func (m *Manager) hostSessionTerminalInsert(ctx context.Context, item plugin.Installation, raw json.RawMessage) (any, string, error) {
	var req pluginapi.SessionTerminalInsertRequest
	if err := decodeStrictHostParams(raw, &req); err != nil {
		return nil, "", hostFailure(hostErrInvalidParams, "终端填入请求参数无效")
	}
	if err := application.ValidateTerminalInsertText(req.Text); err != nil {
		return nil, "", hostFailureReason(hostErrInvalid, pluginapi.HostErrorReasonInvalidText, "建议命令文本无效")
	}
	req.SessionKey = strings.TrimSpace(req.SessionKey)
	if req.SessionKey == "" || len(req.SessionKey) > 256 || strings.ContainsFunc(req.SessionKey, unicode.IsControl) {
		return nil, "", hostFailure(hostErrInvalidParams, "会话键无效")
	}
	info := m.sanitizedSession(item.ID, req.SessionKey)
	if info.Key == "" {
		return nil, "", hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionUnavailable, "当前插件未绑定该会话或会话已失效")
	}
	paneKey := sessionPaneKey(info)
	if paneKey == "" {
		return nil, "", hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionUnavailable, "当前会话缺少有效的终端窗格")
	}
	if info.Remote {
		if strings.TrimSpace(info.HostID) == "" {
			return nil, "", hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionUnavailable, "当前会话不是远程 SSH 会话")
		}
		if !info.Connected {
			return nil, "", hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonSessionDisconnected, "当前 SSH 会话未连接或已断开")
		}
	}
	target := info.HostID
	if target == "" {
		target = "local"
	}
	internal, _ := json.Marshal(hostSessionTerminalInsertParams{
		HostID: info.HostID, PaneKey: paneKey, Remote: info.Remote, Text: req.Text,
	})
	result, err := m.hostInvoke(ctx, item, "session.terminal.insert", internal)
	return result, target, err
}

func (m *Manager) rememberSession(pluginID string, session application.PluginSession) {
	info := pluginapi.SessionInfo{
		Key: cleanBounded(session.Key, 256), TabKey: cleanBounded(session.TabKey, 256),
		PaneKey: cleanBounded(session.PaneKey, 256), Title: cleanBounded(session.Title, 128),
		HostID: cleanBounded(session.HostID, 128), HostName: cleanBounded(session.HostName, 128),
		Connected: session.Connected, Remote: session.Remote || strings.TrimSpace(session.HostID) != "",
	}
	keys := []string{info.Key, info.TabKey, info.PaneKey}
	m.mu.Lock()
	defer m.mu.Unlock()
	set := m.sessions[pluginID]
	if set == nil {
		set = map[string]pluginapi.SessionInfo{}
		m.sessions[pluginID] = set
	}
	for _, key := range keys {
		if key != "" {
			set[key] = info
		}
	}
	if len(set) > 64 {
		for key := range set {
			delete(set, key)
			if len(set) <= 48 {
				break
			}
		}
	}
	m.lastSession[pluginID] = info
}

func (m *Manager) latestSanitizedSession(pluginID string) pluginapi.SessionInfo {
	m.mu.RLock()
	info := m.lastSession[pluginID]
	m.mu.RUnlock()
	return info
}

func (m *Manager) sanitizedSession(pluginID, key string) pluginapi.SessionInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if set := m.sessions[pluginID]; set != nil {
		if info, ok := set[key]; ok {
			return info
		}
	}
	return pluginapi.SessionInfo{}
}

func cleanBounded(value string, maxBytes int) string {
	value = strings.TrimSpace(value)
	if !utf8.ValidString(value) {
		return ""
	}
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	return truncateTextBytes(value, maxBytes, "")
}

type storageParams struct {
	Namespace string          `json:"namespace"`
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value,omitempty"`
}

func validateStorageParams(raw json.RawMessage, needValue bool) (storageParams, error) {
	var req storageParams
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return req, hostFailure(hostErrInvalidParams, "插件存储参数无效")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return req, hostFailure(hostErrInvalidParams, "插件存储参数包含多余内容")
	}
	if !storageNamespacePattern.MatchString(req.Namespace) {
		return req, hostFailure(hostErrInvalid, "插件状态 namespace 非法")
	}
	if !storageKeyPattern.MatchString(req.Key) {
		return req, hostFailure(hostErrInvalid, "插件状态键非法")
	}
	if needValue {
		if len(req.Value) == 0 || len(req.Value) > plugin.MaxConfigBytes || !json.Valid(req.Value) {
			return req, hostFailure(hostErrInvalid, "插件状态值无效或超过上限")
		}
		if err := validateStateJSON(req.Value); err != nil {
			return req, err
		}
	}
	return req, nil
}

func validateStateJSON(raw []byte) error {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return hostFailure(hostErrInvalid, "插件状态不是合法 JSON")
	}
	var walk func(any, int) error
	walk = func(v any, depth int) error {
		if depth > 16 {
			return hostFailure(hostErrInvalid, "插件状态层级过深")
		}
		switch typed := v.(type) {
		case map[string]any:
			for key, item := range typed {
				if key == "" || len(key) > 128 || strings.ContainsFunc(key, unicode.IsControl) {
					return hostFailure(hostErrInvalid, "插件状态键包含非法字符")
				}
				if err := walk(item, depth+1); err != nil {
					return err
				}
			}
		case []any:
			for _, item := range typed {
				if err := walk(item, depth+1); err != nil {
					return err
				}
			}
		case string:
			if len(typed) > plugin.MaxConfigString {
				return hostFailure(hostErrInvalid, "插件状态字符串超过上限")
			}
			for _, r := range typed {
				if r == '\n' || r == '\r' || r == '\t' {
					continue
				}
				if r < 0x20 || r == 0x7f {
					return hostFailure(hostErrInvalid, "插件状态包含控制字符")
				}
			}
		}
		return nil
	}
	return walk(value, 0)
}

func pluginStateDataKey(namespace, key string) string {
	return "data/" + namespace + "/" + key
}

func (m *Manager) hostStorageGet(pluginID string, raw json.RawMessage) (any, error) {
	req, err := validateStorageParams(raw, false)
	if err != nil {
		return nil, err
	}
	value, err := m.repo.PluginState(pluginID, pluginStateDataKey(req.Namespace, req.Key))
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, hostFailure(hostErrNotFound, "not_found: 插件状态不存在")
		}
		return nil, err
	}
	return map[string]any{"value": json.RawMessage(value)}, nil
}

func (m *Manager) hostStorageSet(pluginID string, raw json.RawMessage) (any, error) {
	req, err := validateStorageParams(raw, true)
	if err != nil {
		return nil, err
	}
	if err := m.repo.PutPluginState(pluginID, pluginStateDataKey(req.Namespace, req.Key), req.Value); err != nil {
		return nil, hostFailure(hostErrInvalid, boundedText(err.Error(), 256))
	}
	return map[string]any{"ok": true}, nil
}

func (m *Manager) hostStorageDelete(pluginID string, raw json.RawMessage) (any, error) {
	req, err := validateStorageParams(raw, false)
	if err != nil {
		return nil, err
	}
	if err := m.repo.DeletePluginState(pluginID, pluginStateDataKey(req.Namespace, req.Key)); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (m *Manager) hostStorageList(pluginID string, raw json.RawMessage) (any, error) {
	var req struct {
		Namespace string `json:"namespace"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || !storageNamespacePattern.MatchString(req.Namespace) {
		return nil, hostFailure(hostErrInvalid, "插件状态 namespace 非法")
	}
	keys, err := m.repo.PluginStateKeys(pluginID, "data/"+req.Namespace+"/", 500)
	if err != nil {
		return nil, err
	}
	prefix := "data/" + req.Namespace + "/"
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, strings.TrimPrefix(key, prefix))
	}
	return map[string]any{"keys": out}, nil
}

func secretParams(raw json.RawMessage, needValue bool) (string, string, error) {
	var req struct {
		Key   string  `json:"key"`
		Value *string `json:"value,omitempty"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return "", "", hostFailure(hostErrInvalidParams, "插件密钥参数无效")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return "", "", hostFailure(hostErrInvalidParams, "插件密钥参数包含多余内容")
	}
	if !secretKeyPattern.MatchString(req.Key) {
		return "", "", hostFailure(hostErrInvalid, "插件密钥键非法")
	}
	value := ""
	if req.Value != nil {
		value = *req.Value
	}
	if needValue {
		if len(value) > plugin.MaxConfigBytes || !utf8.ValidString(value) || strings.ContainsRune(value, '\x00') {
			return "", "", hostFailure(hostErrInvalid, "插件密钥值无效或超过上限")
		}
	}
	return req.Key, value, nil
}

func (m *Manager) hostSecretsGet(pluginID string, raw json.RawMessage) (any, error) {
	key, _, err := secretParams(raw, false)
	if err != nil {
		return nil, err
	}
	value, err := m.repo.Credential("plugin#" + pluginID + "#" + key)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, hostFailure(hostErrNotFound, "not_found: 插件密钥不存在")
		}
		return nil, err
	}
	return map[string]any{"value": value}, nil
}

func (m *Manager) hostSecretsSet(pluginID string, raw json.RawMessage) (any, error) {
	key, value, err := secretParams(raw, true)
	if err != nil {
		return nil, err
	}
	if err := m.repo.SetCredential("plugin#"+pluginID+"#"+key, value); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (m *Manager) hostSecretsDelete(pluginID string, raw json.RawMessage) (any, error) {
	key, _, err := secretParams(raw, false)
	if err != nil {
		return nil, err
	}
	if err := m.repo.DeleteCredential("plugin#" + pluginID + "#" + key); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (m *Manager) hostNotify(ctx context.Context, pluginID string, raw json.RawMessage) (any, error) {
	if !HostInteractive(ctx) {
		return nil, hostFailure(hostErrDenied, "permission_denied: 后台通知必须由用户动作触发")
	}
	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Tone  string `json:"tone"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || strings.TrimSpace(req.Title) == "" || len([]rune(req.Title)) > 80 || len([]rune(req.Body)) > 1000 {
		return nil, hostFailure(hostErrInvalidParams, "通知内容无效")
	}
	if strings.ContainsFunc(req.Title, unicode.IsControl) || containsControl(req.Body) || strings.ContainsRune(req.Body, '\x00') {
		return nil, hostFailure(hostErrInvalidParams, "通知内容包含控制字符")
	}
	tone := req.Tone
	if tone != "info" && tone != "success" && tone != "warning" && tone != "error" {
		tone = "info"
	}
	notify, _, _ := m.uiCallbacks()
	if notify != nil {
		notify(pluginID, cleanBounded(req.Title, 80), cleanBounded(req.Body, 1000), tone)
	}
	return map[string]any{"ok": true}, nil
}

func containsControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	})
}

func (m *Manager) hostClipboardWrite(ctx context.Context, pluginID string, raw json.RawMessage) (any, error) {
	if !HostInteractive(ctx) {
		return nil, hostFailure(hostErrDenied, "permission_denied: 后台剪贴板写入被拒绝")
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || len(req.Text) > 256<<10 || !utf8.ValidString(req.Text) || strings.ContainsRune(req.Text, '\x00') {
		return nil, hostFailure(hostErrInvalidParams, "剪贴板内容无效")
	}
	_, _, writeClipboard := m.uiCallbacks()
	if writeClipboard == nil {
		return nil, hostFailure(hostErrUnavailable, "剪贴板不可用")
	}
	if err := writeClipboard(pluginID, req.Text); err != nil {
		return nil, hostFailure(hostErrInternal, "写入剪贴板失败")
	}
	return map[string]any{"ok": true}, nil
}

func (m *Manager) hostOpenLink(ctx context.Context, raw json.RawMessage) (any, error) {
	if !HostInteractive(ctx) {
		return nil, hostFailure(hostErrDenied, "permission_denied: 后台打开链接被拒绝")
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, hostFailure(hostErrInvalidParams, "链接参数无效")
	}
	target, err := security.HTTPURL(req.URL)
	if err != nil {
		return nil, hostFailure(hostErrInvalid, "仅允许 http/https 外部链接")
	}
	if parsed, parseErr := url.Parse(target); parseErr != nil || parsed.User != nil || parsed.Host == "" {
		return nil, hostFailure(hostErrInvalid, "外部链接不能包含用户信息")
	}
	_, openURL, _ := m.uiCallbacks()
	if openURL == nil {
		return nil, hostFailure(hostErrUnavailable, "外部链接打开器不可用")
	}
	if err := openURL(target); err != nil {
		return nil, hostFailure(hostErrInternal, "打开外部链接失败")
	}
	return map[string]any{"ok": true}, nil
}

func (m *Manager) hostRequestAction(ctx context.Context, item plugin.Installation, raw json.RawMessage) (any, error) {
	var req pluginapi.ActionRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, hostFailure(hostErrInvalidParams, "外部动作参数无效")
	}
	if strings.TrimSpace(req.Action) == "" || len(req.Action) > 128 || strings.TrimSpace(req.Summary) == "" || len([]rune(req.Summary)) > 500 ||
		len([]rune(req.Description)) > 4096 || len(req.Parameters) > 64<<10 || (len(req.Parameters) > 0 && !json.Valid(req.Parameters)) {
		return nil, hostFailure(hostErrInvalidParams, "外部动作请求无效")
	}
	if strings.ContainsFunc(req.Action+req.Summary, unicode.IsControl) || strings.ContainsFunc(req.Description, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) {
		return nil, hostFailure(hostErrInvalidParams, "外部动作请求包含控制字符")
	}
	req.Action = strings.TrimSpace(req.Action)
	req.Summary = strings.TrimSpace(req.Summary)
	req.Description = strings.TrimSpace(req.Description)
	if m.config.HostPort == nil {
		return nil, hostFailure(hostErrUnavailable, "动作审批桥接未配置")
	}
	caller := application.PluginHostCaller{
		PluginID: item.ID, PluginVersion: item.ActiveVersion, PackageDigest: item.InstalledDigest,
		PublisherFingerprint: item.PublisherFingerprint, Source: item.Source,
		Trust: item.Trust, GrantedPermissions: append([]string(nil), item.ActivePermissions()...),
	}
	lease, err := m.config.HostPort.RequestAction(ctx, caller, req)
	if err != nil {
		return nil, hostFailure(hostErrDenied, "action_denied: "+boundedText(err.Error(), 512))
	}
	if lease.ID == "" || lease.ExpiresAt == "" || len(lease.ID) > 128 {
		return nil, hostFailure(hostErrInternal, "动作审批返回的 lease 无效")
	}
	expires, err := time.Parse(time.RFC3339, lease.ExpiresAt)
	if err != nil || !expires.After(time.Now()) || expires.After(time.Now().Add(10*time.Minute)) {
		return nil, hostFailure(hostErrInternal, "动作审批 lease 已过期或时限无效")
	}
	m.mu.Lock()
	// Drop expired leases before adding the new bounded record.
	now := time.Now()
	for id, record := range m.leases {
		if !record.Expires.After(now) {
			delete(m.leases, id)
		}
	}
	if len(m.leases) >= 256 {
		m.mu.Unlock()
		return nil, hostFailure(hostErrRateLimited, "待完成动作 lease 数量已达上限")
	}
	m.leases[lease.ID] = actionLeaseRecord{PluginID: item.ID, Action: req.Action, Expires: expires}
	m.mu.Unlock()
	return lease, nil
}

func (m *Manager) hostCompleteAction(pluginID string, raw json.RawMessage) (any, error) {
	var req struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || !storageKeyPattern.MatchString(req.ID) {
		return nil, hostFailure(hostErrInvalidParams, "动作完成参数无效")
	}
	m.mu.Lock()
	lease, ok := m.leases[req.ID]
	if ok && lease.PluginID == pluginID && lease.Expires.After(time.Now()) {
		delete(m.leases, req.ID)
	} else {
		ok = false
	}
	m.mu.Unlock()
	if !ok {
		return nil, hostFailure(hostErrDenied, "action_denied: lease 无效、已使用或已过期")
	}
	return map[string]any{"ok": true}, nil
}

func (m *Manager) deletePluginLeasesLocked(pluginID string) {
	for id, record := range m.leases {
		if record.PluginID == pluginID {
			delete(m.leases, id)
		}
	}
}

func (m *Manager) recordHostAudit(ctx context.Context, item plugin.Installation, method, risk, status string, params json.RawMessage, targetHost string, err error, start time.Time) {
	if targetHost == "" {
		targetHost = auditTargetHost(params)
	}
	if (method == hostMethodSessionSystem || method == hostMethodSessionKubectl) && status != "denied" {
		if !m.allowRemoteReadAudit(item.ID, method, targetHost, status) {
			return
		}
	}
	event := application.PluginAuditEvent{
		PluginID: item.ID, PluginVersion: item.ActiveVersion, PackageDigest: item.InstalledDigest,
		PublisherFingerprint: item.PublisherFingerprint, Source: item.Source,
		Operation: "host_api", Action: method, GrantedPermissions: append([]string(nil), item.ActivePermissions()...),
		Risk: risk, PolicyResult: "host_permission", ApprovalResult: "not_required", Status: status,
		ArgumentsSummary: auditHostArgumentsForMethod(method, params),
		TargetHost:       targetHost,
		DurationMS:       time.Since(start).Milliseconds(),
	}
	if status == "success" {
		event.ApprovalResult = "allowed"
		if strings.HasSuffix(method, "action.request") {
			event.ApprovalResult = "approved"
		}
	} else if isPermissionError(err) {
		event.PolicyResult = "denied"
		event.ErrorCode = "permission_denied"
		event.Error = boundedText(err.Error(), 512)
	} else if err != nil {
		event.ErrorCode = "host_error"
		event.Error = boundedText(err.Error(), 512)
	}
	if method == hostMethodActionRequest || method == hostMethodSSHExecute || method == hostMethodSFTPWrite || strings.HasPrefix(method, "host.tunnels.") {
		event.ApprovalResult = "delegated_core"
	}
	_ = ctx
	if m.config.Audit != nil {
		m.config.Audit(event)
	} else if m.config.HostPort != nil {
		m.config.HostPort.Audit(m.rootCtx, event)
	}
}

func auditHostArgumentsForMethod(method string, params json.RawMessage) string {
	if method != hostMethodSessionTerminalInsert {
		return auditHostArguments(params)
	}
	var req pluginapi.SessionTerminalInsertRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return `{"textLength":0}`
	}
	raw, _ := json.Marshal(map[string]any{
		"sessionKey": boundedText(req.SessionKey, 256),
		"textLength": len(req.Text),
	})
	return string(raw)
}

func (m *Manager) allowRemoteReadAudit(pluginID, method, targetHost, status string) bool {
	key := pluginID + "\x00" + method + "\x00" + targetHost + "\x00" + status
	now := time.Now()
	m.auditMu.Lock()
	defer m.auditMu.Unlock()
	if last, ok := m.auditRecent[key]; ok && now.Sub(last) < time.Minute {
		return false
	}
	if len(m.auditRecent) > 256 {
		for itemKey, at := range m.auditRecent {
			if now.Sub(at) > 10*time.Minute {
				delete(m.auditRecent, itemKey)
			}
		}
	}
	m.auditRecent[key] = now
	return true
}

func auditHostArguments(params json.RawMessage) string {
	if len(params) == 0 {
		return "{}"
	}
	decoder := json.NewDecoder(bytes.NewReader(params))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "bytes=" + strconv.Itoa(len(params))
	}
	raw, err := json.Marshal(sanitizeAuditValue(value, 0))
	if err != nil {
		return "bytes=" + strconv.Itoa(len(params))
	}
	return boundedText(singleLinePluginText(security.Redact(string(raw))), 512)
}

func sanitizeAuditValue(value any, depth int) any {
	if depth > 8 {
		return "[TRUNCATED]"
	}
	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := make(map[string]any, len(typed))
		for _, key := range keys {
			if sensitiveAuditKey(key) {
				out[key] = "[REDACTED]"
				continue
			}
			out[key] = sanitizeAuditValue(typed[key], depth+1)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = sanitizeAuditValue(item, depth+1)
		}
		return out
	case string:
		return security.Redact(truncateTextBytes(typed, 512, "…"))
	default:
		return typed
	}
}

func sensitiveAuditKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.NewReplacer("-", "", "_", "", " ", "").Replace(normalized)
	switch normalized {
	case "value", "text", "content", "body", "data", "auth":
		return true
	}
	for _, marker := range []string{
		"password", "passwd", "passphrase", "token", "secret", "apikey", "privatekey",
		"authorization", "credential", "cookie", "sessionid",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

func auditTargetHost(params json.RawMessage) string {
	if len(params) == 0 || !utf8.Valid(params) {
		return ""
	}
	var object map[string]any
	if json.Unmarshal(params, &object) != nil {
		return ""
	}
	for _, key := range []string{"host_id", "hostId", "host"} {
		if value, ok := object[key].(string); ok {
			return cleanBounded(value, 128)
		}
	}
	return ""
}
