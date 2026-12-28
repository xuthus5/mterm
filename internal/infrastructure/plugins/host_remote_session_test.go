package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
)

type fakeSessionReadPort struct {
	mu        sync.Mutex
	systemReq [][2]string
	kubeReq   []struct {
		hostID  string
		paneKey string
		req     pluginapi.SessionKubectlRequest
	}
	snapshot pluginapi.SessionSystemSnapshot
	result   pluginapi.SessionKubectlResult
	err      error
}

func (f *fakeSessionReadPort) SystemSnapshot(_ context.Context, hostID, paneKey string) (pluginapi.SessionSystemSnapshot, error) {
	f.mu.Lock()
	f.systemReq = append(f.systemReq, [2]string{hostID, paneKey})
	err := f.err
	snapshot := f.snapshot
	f.mu.Unlock()
	if err != nil {
		return pluginapi.SessionSystemSnapshot{}, err
	}
	return snapshot, nil
}

func (f *fakeSessionReadPort) Kubectl(_ context.Context, hostID, paneKey string, req pluginapi.SessionKubectlRequest) (pluginapi.SessionKubectlResult, error) {
	f.mu.Lock()
	f.kubeReq = append(f.kubeReq, struct {
		hostID  string
		paneKey string
		req     pluginapi.SessionKubectlRequest
	}{hostID: hostID, paneKey: paneKey, req: req})
	err := f.err
	result := f.result
	f.mu.Unlock()
	if err != nil {
		return pluginapi.SessionKubectlResult{}, err
	}
	return result, nil
}

func requireHostErrorReason(t *testing.T, err error, code int, reason string) {
	t.Helper()
	var hostErr *HostError
	if !errors.As(err, &hostErr) {
		t.Fatalf("error = %v, want *HostError", err)
	}
	if hostErr.Code != code || hostErr.Reason != reason {
		t.Fatalf("host error = code %d reason %q message %q, want code %d reason %q", hostErr.Code, hostErr.Reason, hostErr.Message, code, reason)
	}
}

func TestPluginRemoteSessionHostCallsRequirePermissionsAndBinding(t *testing.T) {
	f := newPluginFixture(t)
	item := plugin.Installation{
		ID: "com.example.remote", Name: "Remote", ActiveVersion: "0.2.0", Version: "0.2.0",
		Trust: plugin.TrustOfficial, Source: "bundled",
		Permissions: []string{
			plugin.PermissionSessionContext, plugin.PermissionSessionSystemRead, plugin.PermissionSessionK8sRead,
		},
		GrantedPermissions: []string{
			plugin.PermissionSessionContext, plugin.PermissionSessionSystemRead, plugin.PermissionSessionK8sRead,
		},
	}
	f.manager.rememberSession(item.ID, application.PluginSession{
		Key: "pane-1", TabKey: "tab-1", PaneKey: "pane-1", HostID: "h1", HostName: "web-1",
		Connected: true, Remote: true,
	})

	result, err := hostCall(t, f, item, context.Background(), hostMethodSessionSystem, map[string]any{"sessionKey": "pane-1"})
	if err != nil || result == nil {
		t.Fatalf("remote system snapshot = %#v, %v", result, err)
	}
	if len(f.host.invokes) != 1 || f.host.invokes[0].Operation != "session.system.snapshot" {
		t.Fatalf("system invokes = %+v", f.host.invokes)
	}
	var systemTarget hostSessionReadTarget
	if err := json.Unmarshal(f.host.invokes[0].Params, &systemTarget); err != nil || systemTarget.HostID != "h1" || systemTarget.PaneKey != "pane-1" {
		t.Fatalf("system target = %+v, %v params=%s", systemTarget, err, f.host.invokes[0].Params)
	}

	_, err = hostCall(t, f, item, context.Background(), hostMethodSessionKubectl, map[string]any{
		"sessionKey": "pane-1", "operation": "list", "resource": "pods", "namespace": "default", "context": "prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.host.invokes) != 2 || f.host.invokes[1].Operation != "session.kubectl" {
		t.Fatalf("kubectl invokes = %+v", f.host.invokes)
	}
	var kubeTarget hostSessionKubectlParams
	if err := json.Unmarshal(f.host.invokes[1].Params, &kubeTarget); err != nil || kubeTarget.HostID != "h1" || kubeTarget.PaneKey != "pane-1" || kubeTarget.Operation != "list" || kubeTarget.Resource != "pods" {
		t.Fatalf("kubectl target = %+v, %v", kubeTarget, err)
	}
	if len(f.host.leases) != 0 {
		t.Fatalf("remote read unexpectedly entered approval path: %+v", f.host.leases)
	}

	noContext := item
	noContext.GrantedPermissions = []string{plugin.PermissionSessionSystemRead, plugin.PermissionSessionK8sRead}
	before := len(f.host.invokes)
	_, err = hostCall(t, f, noContext, context.Background(), hostMethodSessionSystem, map[string]any{"sessionKey": "pane-1"})
	requireHostError(t, err, hostErrPermission, "session:context")
	var permissionErr *HostError
	if !errors.As(err, &permissionErr) || permissionErr.Reason != pluginapi.HostErrorReasonPermissionDenied {
		t.Fatalf("missing session:context reason = %+v, err=%v", permissionErr, err)
	}
	if len(f.host.invokes) != before {
		t.Fatal("missing session:context reached the bridge")
	}

	noRead := item
	noRead.GrantedPermissions = []string{plugin.PermissionSessionContext}
	_, err = hostCall(t, f, noRead, context.Background(), hostMethodSessionKubectl, map[string]any{"sessionKey": "pane-1", "operation": "contexts"})
	requireHostError(t, err, hostErrPermission, "session:k8s-read")
	permissionErr = nil
	if !errors.As(err, &permissionErr) || permissionErr.Reason != pluginapi.HostErrorReasonPermissionDenied {
		t.Fatalf("missing session:k8s-read reason = %+v, err=%v", permissionErr, err)
	}
	if len(f.host.invokes) != before {
		t.Fatal("missing session:k8s-read reached the bridge")
	}

	f.manager.rememberSession(item.ID, application.PluginSession{Key: "pane-local", Connected: true})
	_, err = hostCall(t, f, item, context.Background(), hostMethodSessionSystem, map[string]any{"sessionKey": "pane-local"})
	requireHostErrorReason(t, err, hostErrUnavailable, pluginapi.HostErrorReasonSessionUnavailable)

	f.manager.rememberSession(item.ID, application.PluginSession{Key: "pane-off", HostID: "h1", Connected: false, Remote: true})
	_, err = hostCall(t, f, item, context.Background(), hostMethodSessionSystem, map[string]any{"sessionKey": "pane-off"})
	requireHostErrorReason(t, err, hostErrUnavailable, pluginapi.HostErrorReasonSessionDisconnected)

	_, err = hostCall(t, f, item, context.Background(), hostMethodSessionSystem, map[string]any{"sessionKey": "unknown"})
	requireHostError(t, err, hostErrNotFound, "未绑定")

	for _, audit := range f.audits {
		if audit.Action == hostMethodSessionSystem && audit.Status == "success" && audit.TargetHost != "h1" {
			t.Fatalf("remote system audit target = %+v", audit)
		}
		if audit.Action == hostMethodSessionKubectl && audit.Status == "success" && audit.TargetHost != "h1" {
			t.Fatalf("remote kubectl audit target = %+v", audit)
		}
	}
}

func TestPluginRemoteReadAuditThrottlesHighFrequencyCalls(t *testing.T) {
	f := newPluginFixture(t)
	item := plugin.Installation{
		ID: "com.example.auditremote", ActiveVersion: "0.2.0", Version: "0.2.0",
		Permissions:        []string{plugin.PermissionSessionContext, plugin.PermissionSessionSystemRead},
		GrantedPermissions: []string{plugin.PermissionSessionContext, plugin.PermissionSessionSystemRead},
	}
	f.manager.rememberSession(item.ID, application.PluginSession{Key: "pane-1", HostID: "h1", Connected: true, Remote: true})
	f.host.invokeErr = hostFailureReason(hostErrUnavailable, pluginapi.HostErrorReasonRemoteReadFailed, "remote probe failed")
	for i := 0; i < 2; i++ {
		_, err := hostCall(t, f, item, context.Background(), hostMethodSessionSystem, map[string]any{"sessionKey": "pane-1"})
		requireHostErrorReason(t, err, hostErrUnavailable, pluginapi.HostErrorReasonRemoteReadFailed)
	}
	errorAudits := 0
	for _, audit := range f.audits {
		if audit.Action == hostMethodSessionSystem && audit.Status == "error" {
			errorAudits++
		}
	}
	if errorAudits != 1 {
		t.Fatalf("remote read error audits = %d, want one per minute", errorAudits)
	}
	f.host.invokeErr = nil
	for i := 0; i < 2; i++ {
		if _, err := hostCall(t, f, item, context.Background(), hostMethodSessionSystem, map[string]any{"sessionKey": "pane-1"}); err != nil {
			t.Fatal(err)
		}
	}
	successAudits := 0
	for _, audit := range f.audits {
		if audit.Action == hostMethodSessionSystem && audit.Status == "success" {
			successAudits++
		}
	}
	if successAudits != 1 {
		t.Fatalf("remote read success audits = %d, want one per minute", successAudits)
	}
	denied := item
	denied.GrantedPermissions = []string{plugin.PermissionSessionContext}
	for i := 0; i < 2; i++ {
		_, err := hostCall(t, f, denied, context.Background(), hostMethodSessionSystem, map[string]any{"sessionKey": "pane-1"})
		requireHostError(t, err, hostErrPermission, "session:system-read")
	}
	deniedAudits := 0
	for _, audit := range f.audits {
		if audit.Action == hostMethodSessionSystem && audit.Status == "denied" {
			deniedAudits++
		}
	}
	if deniedAudits != 2 {
		t.Fatalf("denied remote read audits = %d, want every denied attempt", deniedAudits)
	}
}

func TestHostBridgeRemoteSessionReadsDoNotDependOnAI(t *testing.T) {
	read := &fakeSessionReadPort{
		snapshot: pluginapi.SessionSystemSnapshot{Hostname: "remote-host"},
		result:   pluginapi.SessionKubectlResult{Contexts: []string{"prod"}, CurrentContext: "prod"},
	}
	bridge := NewHostBridge(nil, read)
	caller := bridgeCaller("com.example.bridge", plugin.PermissionSessionContext, plugin.PermissionSessionSystemRead, plugin.PermissionSessionK8sRead)
	result, err := bridge.Invoke(context.Background(), caller, "session.system.snapshot", json.RawMessage(`{"host_id":"h1","pane_key":"pane-1"}`))
	if err != nil {
		t.Fatalf("session system read failed without AI: %v", err)
	}
	if got := result.(pluginapi.SessionSystemSnapshot).Hostname; got != "remote-host" {
		t.Fatalf("system snapshot = %+v", result)
	}
	if _, err := bridge.Invoke(context.Background(), caller, "session.kubectl", json.RawMessage(`{"host_id":"h1","pane_key":"pane-1","operation":"contexts"}`)); err != nil {
		t.Fatalf("session kubectl read failed without AI: %v", err)
	}
	if len(read.systemReq) != 1 || read.systemReq[0] != [2]string{"h1", "pane-1"} {
		t.Fatalf("system read targets = %+v", read.systemReq)
	}
	if len(read.kubeReq) != 1 || read.kubeReq[0].hostID != "h1" || read.kubeReq[0].paneKey != "pane-1" || read.kubeReq[0].req.Operation != "contexts" {
		t.Fatalf("kubectl read targets = %+v", read.kubeReq)
	}

	missingContext := bridgeCaller("com.example.bridge", plugin.PermissionSessionSystemRead, plugin.PermissionSessionK8sRead)
	_, err = bridge.Invoke(context.Background(), missingContext, "session.system.snapshot", json.RawMessage(`{"host_id":"h1","pane_key":"pane-1"}`))
	requireHostError(t, err, hostErrPermission, "session:context")
	_, err = bridge.Invoke(context.Background(), missingContext, "session.kubectl", json.RawMessage(`{"host_id":"h1","pane_key":"pane-1","operation":"contexts"}`))
	requireHostError(t, err, hostErrPermission, "session:context")
	if len(read.systemReq) != 1 || len(read.kubeReq) != 1 {
		t.Fatal("missing session:context reached SessionReadService")
	}
}

func TestHostBridgeMapsSessionReadErrorReasons(t *testing.T) {
	cases := []struct {
		reason   string
		code     int
		snapshot bool
	}{
		{reason: application.SessionReadReasonSessionUnavailable, code: hostErrUnavailable, snapshot: true},
		{reason: application.SessionReadReasonSessionDisconnected, code: hostErrUnavailable, snapshot: true},
		{reason: application.SessionReadReasonSessionMismatch, code: hostErrUnavailable, snapshot: true},
		{reason: application.SessionReadReasonRemoteUnsupported, code: hostErrUnavailable},
		{reason: application.SessionReadReasonRemoteReadFailed, code: hostErrUnavailable},
		{reason: application.SessionReadReasonRemoteTimeout, code: hostErrUnavailable},
		{reason: application.SessionReadReasonKubectlMissing, code: hostErrUnavailable},
		{reason: application.SessionReadReasonKubectlForbidden, code: hostErrDenied},
		{reason: application.SessionReadReasonKubectlUnauthorized, code: hostErrDenied},
		{reason: application.SessionReadReasonKubectlContext, code: hostErrNotFound},
		{reason: application.SessionReadReasonKubectlNotFound, code: hostErrNotFound},
		{reason: application.SessionReadReasonKubectlUnreachable, code: hostErrUnavailable},
		{reason: application.SessionReadReasonKubectlTimeout, code: hostErrUnavailable},
		{reason: application.SessionReadReasonInvalidRequest, code: hostErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			read := &fakeSessionReadPort{err: &application.SessionReadError{Reason: tc.reason, Message: "token=secret " + tc.reason}}
			bridge := NewHostBridge(nil, read)
			caller := bridgeCaller("com.example.bridge", plugin.PermissionSessionContext, plugin.PermissionSessionSystemRead, plugin.PermissionSessionK8sRead)
			var err error
			if tc.snapshot {
				_, err = bridge.Invoke(context.Background(), caller, "session.system.snapshot", json.RawMessage(`{"host_id":"h1","pane_key":"pane-1"}`))
			} else {
				_, err = bridge.Invoke(context.Background(), caller, "session.kubectl", json.RawMessage(`{"host_id":"h1","pane_key":"pane-1","operation":"contexts"}`))
			}
			requireHostErrorReason(t, err, tc.code, tc.reason)
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("session read error leaked secret: %v", err)
			}
		})
	}
}
