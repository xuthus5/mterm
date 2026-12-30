package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/plugins/system-monitor/internal/collector"
)

type fakeRemoteSampler struct {
	mu        sync.Mutex
	calls     []string
	snapshots []pluginapi.SessionSystemSnapshot
	err       error
}

func (f *fakeRemoteSampler) Snapshot(ctx context.Context, sessionKey string) (pluginapi.SessionSystemSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, sessionKey)
	if f.err != nil {
		return pluginapi.SessionSystemSnapshot{}, f.err
	}
	if len(f.snapshots) == 0 {
		return pluginapi.SessionSystemSnapshot{}, errors.New("no snapshot configured")
	}
	if len(f.snapshots) == 1 {
		return f.snapshots[0], nil
	}
	snapshot := f.snapshots[0]
	f.snapshots = f.snapshots[1:]
	return snapshot, nil
}

func (f *fakeRemoteSampler) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func remoteSnapshot(hostname string, cpuUser, cpuIdle float64) pluginapi.SessionSystemSnapshot {
	return pluginapi.SessionSystemSnapshot{
		Hostname: hostname, OS: "Linux", Platform: "Ubuntu 24.04", UptimeSeconds: 3600,
		LoadAvg: []float64{1.5, 1.0, 0.5},
		CPU: pluginapi.SessionSystemCPU{
			Total:        pluginapi.SessionCPUTime{User: cpuUser * 2, Idle: cpuIdle * 2},
			Cores:        []pluginapi.SessionCPUTime{{User: cpuUser, Idle: cpuIdle}, {User: cpuUser, Idle: cpuIdle}},
			LogicalCores: 2,
		},
		Memory: pluginapi.SessionSystemMemory{
			TotalBytes: 4 << 30, AvailableBytes: 3 << 30, FreeBytes: 2 << 30,
			SwapTotalBytes: 1 << 30, SwapFreeBytes: 512 << 20,
		},
		Disks:     []pluginapi.SessionDiskStats{{Mountpoint: "/", TotalBytes: 100 << 30, UsedBytes: 25 << 30, AvailableBytes: 75 << 30}},
		Networks:  []pluginapi.SessionNetworkStats{{Name: "eth0", BytesRecv: 1000, BytesSent: 500}},
		Processes: []pluginapi.SessionProcessStats{{PID: 42, Name: "remote-" + hostname, User: "app", Status: "R", CPUPercent: 12.5, MemoryPercent: 3, ResidentBytes: 64 << 20}},
	}
}

func remoteSession(key, hostID, hostName string, connected bool) *pluginapi.SessionInfo {
	return &pluginapi.SessionInfo{Key: key, PaneKey: key, HostID: hostID, HostName: hostName, Connected: connected, Remote: true}
}

func TestRemoteSessionUsesRemoteSamplerAndNeverLocalCollector(t *testing.T) {
	local := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}}
	remote := &fakeRemoteSampler{snapshots: []pluginapi.SessionSystemSnapshot{
		remoteSnapshot("remote-prod", 100, 100),
		remoteSnapshot("remote-prod", 150, 150),
	}}
	service := NewServiceWithRemote(local, remote)
	now := time.Unix(1_700_000_000, 0)
	service.now = func() time.Time { now = now.Add(time.Second); return now }
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession("pane-1", "h1", "web-1", true)})
	if err != nil {
		t.Fatal(err)
	}
	if local.calls.Load() != 0 || len(remote.Calls()) != 1 || remote.Calls()[0] != "pane-1" {
		t.Fatalf("first sample local=%d remote=%v", local.calls.Load(), remote.Calls())
	}
	text := strings.Join(viewTexts(response.View), "\n")
	for _, want := range []string{"Remote SSH · web-1", "remote-prod", "Ubuntu 24.04", "remote-remote-prod", "/"} {
		if !strings.Contains(text, want) {
			t.Fatalf("remote view missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "prod-host-1") || strings.Contains(text, "ext4") {
		t.Fatalf("remote view leaked local collector data: %s", text)
	}
	response, err = service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession("pane-1", "h1", "web-1", true)})
	if err != nil {
		t.Fatal(err)
	}
	text = strings.Join(viewTexts(response.View), "\n")
	if !strings.Contains(text, "CPU utilization") || !strings.Contains(text, "50.0%") {
		t.Fatalf("second remote sample did not compute CPU difference: %s", text)
	}
	if local.calls.Load() != 0 {
		t.Fatalf("remote session sampled local collector %d times", local.calls.Load())
	}
}

func TestRemoteFailureAndDisconnectNeverFallBackToLocal(t *testing.T) {
	local := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}}
	remote := &fakeRemoteSampler{err: errors.New("remote probe denied")}
	service := NewServiceWithRemote(local, remote)
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession("pane-1", "h1", "web-1", true)})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(viewTexts(response.View), "\n")
	if local.calls.Load() != 0 || len(remote.Calls()) != 1 {
		t.Fatalf("failure fallback local=%d remote=%v", local.calls.Load(), remote.Calls())
	}
	if !strings.Contains(text, "Unavailable") || !strings.Contains(text, "remote probe denied") || strings.Contains(text, "prod-host-1") {
		t.Fatalf("remote failure view = %s", text)
	}

	disconnectedRemote := &fakeRemoteSampler{snapshots: []pluginapi.SessionSystemSnapshot{remoteSnapshot("never", 1, 1)}}
	disconnected := NewServiceWithRemote(local, disconnectedRemote)
	response, err = disconnected.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession("pane-2", "h2", "db-1", false)})
	if err != nil {
		t.Fatal(err)
	}
	text = strings.Join(viewTexts(response.View), "\n")
	if local.calls.Load() != 0 || len(disconnectedRemote.Calls()) != 0 || response.View.RefreshMs != 0 {
		t.Fatalf("disconnected fallback local=%d remote=%v refresh=%d", local.calls.Load(), disconnectedRemote.Calls(), response.View.RefreshMs)
	}
	if !strings.Contains(text, "Disconnected") || !strings.Contains(text, "no local metrics are shown") || strings.Contains(text, "prod-host-1") {
		t.Fatalf("disconnected view = %s", text)
	}

	missingPermission := NewServiceWithRemote(local, remote)
	response, err = missingPermission.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: &pluginapi.SessionInfo{Key: "pane-3", Remote: true}})
	if err != nil {
		t.Fatal(err)
	}
	text = strings.Join(viewTexts(response.View), "\n")
	if local.calls.Load() != 0 || len(remote.Calls()) != 1 || response.View.RefreshMs != 0 {
		t.Fatalf("missing-permission fallback local=%d remote=%v refresh=%d", local.calls.Load(), remote.Calls(), response.View.RefreshMs)
	}
	if !strings.Contains(text, "Permission required") || !strings.Contains(text, "local metrics are not substituted") {
		t.Fatalf("missing permission view = %s", text)
	}
}

func TestRemoteReadPermissionDeniedShowsPermissionRequired(t *testing.T) {
	local := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}}
	remote := &fakeRemoteSampler{err: &pluginapi.HostCallError{
		Code: pluginapi.HostErrorCodePermissionDenied, Reason: pluginapi.HostErrorReasonPermissionDenied,
		Message: "permission_denied: missing session:system-read",
	}}
	service := NewServiceWithRemote(local, remote)
	session := remoteSession("pane-perm", "h1", "web-1", true)

	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: session})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(viewTexts(response.View), "\n")
	if local.calls.Load() != 0 || len(remote.Calls()) != 1 || response.View.RefreshMs != 0 {
		t.Fatalf("permission-denied fallback local=%d remote=%v refresh=%d", local.calls.Load(), remote.Calls(), response.View.RefreshMs)
	}
	if !strings.Contains(text, "Permission required") || !strings.Contains(text, "local metrics are not substituted") {
		t.Fatalf("host permission-denied view = %s", text)
	}

	remote.err = nil
	remote.snapshots = []pluginapi.SessionSystemSnapshot{remoteSnapshot("remote-prod", 100, 100)}
	response, err = service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: session})
	if err != nil {
		t.Fatal(err)
	}
	text = strings.Join(viewTexts(response.View), "\n")
	if local.calls.Load() != 0 || len(remote.Calls()) != 2 || response.View.RefreshMs != 1000 {
		t.Fatalf("permission recovery local=%d remote=%v refresh=%d", local.calls.Load(), remote.Calls(), response.View.RefreshMs)
	}
	if strings.Contains(text, "Permission required") || !strings.Contains(text, "remote-prod") {
		t.Fatalf("remote permission recovery view = %s", text)
	}
}

func TestRemotePermissionErrorDetection(t *testing.T) {
	if !isRemotePermissionDenied(&pluginapi.HostCallError{Code: pluginapi.HostErrorCodePermissionDenied}) {
		t.Fatal("permission error code was not recognized")
	}
	if !isRemotePermissionDenied(&pluginapi.HostCallError{Reason: pluginapi.HostErrorReasonPermissionDenied}) {
		t.Fatal("permission error reason was not recognized")
	}
	if isRemotePermissionDenied(&pluginapi.HostCallError{Code: -32007, Reason: pluginapi.HostErrorReasonKubectlForbidden}) {
		t.Fatal("unrelated host error was treated as missing plugin permission")
	}
}

func TestLocalShellStillUsesLocalCollector(t *testing.T) {
	local := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}}
	remote := &fakeRemoteSampler{snapshots: []pluginapi.SessionSystemSnapshot{remoteSnapshot("never", 1, 1)}}
	service := NewServiceWithRemote(local, remote)
	response, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: &pluginapi.SessionInfo{Key: "local-1", Connected: true}})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(viewTexts(response.View), "\n")
	if local.calls.Load() != 1 || len(remote.Calls()) != 0 || !strings.Contains(text, "prod-host-1") || !strings.Contains(text, "Local shell") {
		t.Fatalf("local shell view = %s local=%d remote=%v", text, local.calls.Load(), remote.Calls())
	}
}

func TestMultipleRemoteSessionsKeepIndependentState(t *testing.T) {
	local := &fakeCollector{snapshots: []collector.Snapshot{baseSnapshot()}}
	remote := &fakeRemoteSampler{snapshots: []pluginapi.SessionSystemSnapshot{
		remoteSnapshot("host-a", 10, 90),
		remoteSnapshot("host-b", 80, 20),
	}}
	service := NewServiceWithRemote(local, remote)
	first, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession("pane-a", "h1", "web-1", true)})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession("pane-b", "h2", "db-1", true)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(viewTexts(first.View), "\n"), "host-a") || !strings.Contains(strings.Join(viewTexts(second.View), "\n"), "host-b") {
		t.Fatalf("sessions were not isolated: first=%s second=%s", viewTexts(first.View), viewTexts(second.View))
	}
	eventRaw, _ := json.Marshal(pluginapi.UIEvent{Kind: "action", Action: "toggle-pause"})
	if _, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "event", Session: remoteSession("pane-a", "h1", "web-1", true), Value: eventRaw}); err != nil {
		t.Fatal(err)
	}
	paused, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession("pane-a", "h1", "web-1", true)})
	if err != nil {
		t.Fatal(err)
	}
	active, err := service.HandleUI(context.Background(), pluginapi.UIRequest{Action: "open", Session: remoteSession("pane-b", "h2", "db-1", true)})
	if err != nil {
		t.Fatal(err)
	}
	if paused.View.RefreshMs != 0 || active.View.RefreshMs != 1000 {
		t.Fatalf("pause state bled across sessions: a=%d b=%d", paused.View.RefreshMs, active.View.RefreshMs)
	}
	if local.calls.Load() != 0 {
		t.Fatalf("multi-session remote view sampled local collector %d times", local.calls.Load())
	}
}

func TestSnapshotFromRemoteAvailability(t *testing.T) {
	service := NewServiceWithRemote(&fakeCollector{}, &fakeRemoteSampler{})
	state := service.stateFor(remoteSession("pane-1", "h1", "web-1", true))
	snap := snapshotFromRemote(pluginapi.SessionSystemSnapshot{
		Hostname: "empty", OS: "Linux", DisksUnavailable: true, NetworksUnavailable: true, ProcessesUnavailable: true,
	}, state, time.Now())
	if snap.CPU.Unavailable != "N/A" || snap.Memory.Unavailable != "N/A" || snap.DisksUnavailable != "N/A" || snap.NetworkUnavailable != "N/A" || snap.ProcessesUnavailable != "N/A" {
		t.Fatalf("unavailable remote snapshot = %+v", snap)
	}
}

func TestHostRemoteSamplerUsesSessionSystemMethod(t *testing.T) {
	toHostR, toHostW := io.Pipe()
	defer toHostR.Close()
	defer toHostW.Close()
	host := pluginapi.NewHostClient(toHostW)
	defer host.Close(nil)
	requestCh := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(toHostR)
		frame, err := pluginapi.ReadFrame(reader, pluginapi.MaxFrameBytes)
		if err != nil {
			requestCh <- err
			return
		}
		var request pluginapi.RPCRequest
		if err := json.Unmarshal(frame, &request); err != nil {
			requestCh <- err
			return
		}
		if request.Method != pluginapi.HostMethodSessionSystemSnapshot {
			requestCh <- errors.New("unexpected host method " + request.Method)
			return
		}
		var params pluginapi.SessionSystemSnapshotRequest
		if err := json.Unmarshal(request.Params, &params); err != nil {
			requestCh <- err
			return
		}
		if params.SessionKey != "pane-1" {
			requestCh <- errors.New("unexpected session key " + params.SessionKey)
			return
		}
		result, _ := json.Marshal(pluginapi.SessionSystemSnapshot{Hostname: "remote-host"})
		host.HandleResponse(request.ID, result, nil)
		requestCh <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	snapshot, err := NewHostRemoteSampler(host).Snapshot(ctx, "pane-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-requestCh; err != nil {
		t.Fatal(err)
	}
	if snapshot.Hostname != "remote-host" {
		t.Fatalf("host remote snapshot = %+v", snapshot)
	}
}
