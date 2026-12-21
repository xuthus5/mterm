package application_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

func TestMCPTunnelStartStop(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
	f.seedHost()
	profile, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "web-local", HostID: "h1", Protocol: "local",
		ListenHost: "127.0.0.1", ListenPort: freeAIPort(t),
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	res := f.call(ai.ToolStartTunnel, map[string]any{"profile_id": profile.ID})
	if !res.OK {
		t.Fatalf("start_tunnel_profile = %+v", res)
	}
	if len(f.tunnelPort.Managers) != 1 {
		t.Fatalf("tunnel managers = %d, want 1", len(f.tunnelPort.Managers))
	}
	manager := f.tunnelPort.Managers[0]
	if len(manager.StartCalls) != 1 || manager.StartCalls[0].ProfileID != profile.ID ||
		manager.StartCalls[0].ConfirmExposed {
		t.Fatalf("tunnel start calls = %+v", manager.StartCalls)
	}
	list := f.call(ai.ToolListTunnels, map[string]any{"host_id": "h1"})
	var listData struct {
		Tunnels []map[string]any `json:"tunnels"`
	}
	f.decode(list, &listData)
	if !list.OK || len(listData.Tunnels) != 1 || listData.Tunnels[0]["running"] != true ||
		listData.Tunnels[0]["state"] != "running" || listData.Tunnels[0]["source"] != "mcp" {
		t.Fatalf("running tunnel list = %+v data=%#v", list, listData.Tunnels)
	}
	// Starting the same profile again is an idempotent snapshot read.
	if again := f.call(ai.ToolStartTunnel, map[string]any{"profile_id": profile.ID}); !again.OK || len(manager.StartCalls) != 1 {
		t.Fatalf("idempotent start = %+v starts=%d", again, len(manager.StartCalls))
	}
	stop := f.call(ai.ToolStopTunnel, map[string]any{"profile_id": profile.ID})
	if !stop.OK || !manager.Closed {
		t.Fatalf("stop_tunnel = %+v closed=%t", stop, manager.Closed)
	}
	list = f.call(ai.ToolListTunnels, map[string]any{"host_id": "h1"})
	f.decode(list, &listData)
	if len(listData.Tunnels) != 1 || listData.Tunnels[0]["running"] != false || listData.Tunnels[0]["state"] != "stopped" {
		t.Fatalf("stopped tunnel list = %#v", listData.Tunnels)
	}
	// Stopping a non-running tunnel is an idempotent success.
	if missing := f.call(ai.ToolStopTunnel, map[string]any{"profile_id": profile.ID}); !missing.OK {
		t.Fatalf("idempotent stop = %+v", missing)
	}

	exposed, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "exposed", HostID: "h1", Protocol: "local",
		ListenHost: "0.0.0.0", ListenPort: freeAIPort(t),
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	beforeManagers := len(f.tunnelPort.Managers)
	rejected := f.call(ai.ToolStartTunnel, map[string]any{"profile_id": exposed.ID})
	if rejected.OK || rejected.Error == nil || rejected.Error.Code != ai.ErrCodeExposureConfirmNeeded {
		t.Fatalf("exposed tunnel without confirmation = %+v", rejected)
	}
	if len(f.tunnelPort.Managers) != beforeManagers {
		t.Fatal("rejected exposed tunnel still created a manager")
	}
	confirmed := f.call(ai.ToolStartTunnel, map[string]any{"profile_id": exposed.ID, "confirm_exposed": true})
	if !confirmed.OK {
		t.Fatalf("confirmed exposed tunnel = %+v", confirmed)
	}
	lastManager := f.tunnelPort.Managers[len(f.tunnelPort.Managers)-1]
	if len(lastManager.StartCalls) != 1 || !lastManager.StartCalls[0].ConfirmExposed {
		t.Fatalf("exposed tunnel start config = %+v", lastManager.StartCalls)
	}
}

func TestMCPDestructiveToolsPolicy(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyReadOnly })
	host := f.seedHost()
	group, err := f.services.Groups.Save(model.Group{Name: "ops-readonly"})
	if err != nil {
		t.Fatal(err)
	}
	deniedCalls := []struct {
		tool string
		args any
	}{
		{ai.ToolWriteRemoteText, map[string]any{"host_id": host.ID, "path": "/srv/app/new.txt", "content": "new"}},
		{ai.ToolDeleteRemotePath, map[string]any{"host_id": host.ID, "path": "/srv/app/readme.txt", "confirm": true}},
		{ai.ToolSaveHost, map[string]any{"addr": "10.0.0.50", "user": "ops"}},
		{ai.ToolDeleteHost, map[string]any{"host_id": host.ID, "confirm": true}},
		{ai.ToolSaveGroup, map[string]any{"name": "ops-new"}},
		{ai.ToolDeleteGroup, map[string]any{"group_id": group.ID}},
	}
	for _, call := range deniedCalls {
		res := f.call(call.tool, call.args)
		if res.OK || res.Error == nil || res.Error.Code != ai.ErrCodePolicyDenied {
			t.Fatalf("readonly %s = %+v", call.tool, res)
		}
	}
	if hosts, _ := f.services.Hosts.List(); len(hosts) != 1 {
		t.Fatalf("readonly policy mutated hosts: %+v", hosts)
	}
	groups, _ := f.services.Groups.List()
	if len(groups) != 2 {
		t.Fatalf("readonly policy mutated groups: %+v", groups)
	}
	if res := f.call(ai.ToolStatRemotePath, map[string]any{"host_id": host.ID, "path": "/srv/app/readme.txt"}); !res.OK {
		t.Fatalf("readonly data file disappeared: %+v", res)
	}

	// Approval mode: write/delete/manage operations each require approval and
	// show the full target/path in the pending request.
	f2 := newAITestFixture(t)
	f2.enableAI(nil)
	f2.seedHost()
	f2.ai.SetUIAvailable(true)
	approved := func(tool string, args any) ai.ToolResult {
		t.Helper()
		ch := make(chan ai.ToolResult, 1)
		go func() { ch <- f2.call(tool, args) }()
		pending := f2.waitPending(1)
		request := pending[0]
		if request.Tool != tool || request.Risk != ai.RiskL2 && request.Risk != ai.RiskL3 {
			t.Fatalf("pending %s metadata = %+v", tool, request)
		}
		if !f2.ai.Approval().Resolve(request.ID, ai.ApprovalAllowOnce) {
			t.Fatalf("failed to approve %s", tool)
		}
		return waitResult(t, ch)
	}
	writeRes := approved(ai.ToolWriteRemoteText, map[string]any{
		"host_id": "h1", "path": "/srv/app/new.txt", "content": "new",
	})
	if !writeRes.OK {
		t.Fatalf("write_remote_text = %+v", writeRes)
	}
	if got := f2.call(ai.ToolReadRemoteText, map[string]any{"host_id": "h1", "path": "/srv/app/new.txt"}); !got.OK {
		t.Fatalf("written file not readable: %+v", got)
	}
	noConfirm := f2.call(ai.ToolDeleteRemotePath, map[string]any{
		"host_id": "h1", "path": "/srv/app/new.txt", "confirm": false,
	})
	if noConfirm.OK || noConfirm.Error == nil || noConfirm.Error.Code != ai.ErrCodeInvalidArgument {
		t.Fatalf("unconfirmed delete = %+v", noConfirm)
	}
	deleteRes := approved(ai.ToolDeleteRemotePath, map[string]any{
		"host_id": "h1", "path": "/srv/app/new.txt", "confirm": true,
	})
	if !deleteRes.OK {
		t.Fatalf("delete_remote_path = %+v", deleteRes)
	}
	if missing := f2.call(ai.ToolReadRemoteText, map[string]any{"host_id": "h1", "path": "/srv/app/new.txt"}); missing.OK ||
		missing.Error == nil || missing.Error.Code != ai.ErrCodeNotFound {
		t.Fatalf("deleted file still readable: %+v", missing)
	}

	saveHost := approved(ai.ToolSaveHost, map[string]any{
		"name": "new-host", "addr": "10.0.0.50", "port": 2222, "user": "ops", "auth": "agent",
	})
	if !saveHost.OK {
		t.Fatalf("save_host = %+v", saveHost)
	}
	var savedHost map[string]any
	f2.decode(saveHost, &savedHost)
	newID, _ := savedHost["id"].(string)
	if newID == "" {
		t.Fatalf("save_host returned no ID: %#v", savedHost)
	}
	if _, err := f2.services.Hosts.Get(newID); err != nil {
		t.Fatalf("saved host missing: %v", err)
	}
	deleteHost := approved(ai.ToolDeleteHost, map[string]any{"host_id": newID, "confirm": true})
	if !deleteHost.OK {
		t.Fatalf("delete_host = %+v", deleteHost)
	}
	if _, err := f2.services.Hosts.Get(newID); err == nil {
		t.Fatal("deleted host still exists")
	}

	saveGroup := approved(ai.ToolSaveGroup, map[string]any{"group_id": "g-ai", "name": "ai-managed"})
	if !saveGroup.OK {
		t.Fatalf("save_group = %+v", saveGroup)
	}
	deleteGroup := approved(ai.ToolDeleteGroup, map[string]any{"group_id": "g-ai"})
	if !deleteGroup.OK {
		t.Fatalf("delete_group = %+v", deleteGroup)
	}
	found := false
	listGroups, listErr := f2.services.Groups.List()
	if listErr != nil {
		t.Fatal(listErr)
	}
	for _, group := range listGroups {
		if group.ID == "g-ai" {
			found = true
		}
	}
	if found {
		t.Fatal("deleted group still exists")
	}
}

func TestOpsBackgroundSessionPool(t *testing.T) {
	t.Run("reuse-idle-and-host-delete", func(t *testing.T) {
		f := newAITestFixture(t)
		f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
		host := f.seedHost()
		f.services.AI.Ops().SetSessionIdleTimeout(100 * time.Millisecond)
		clients := f.trackSSHClients()
		res := f.call(ai.ToolListRemoteDir, map[string]any{"host_id": host.ID, "path": "/srv/app"})
		if !res.OK {
			t.Fatalf("first SFTP call = %+v", res)
		}
		if len(f.ssh.ClientCalls) != 1 || f.services.AI.Ops().BackgroundSessionCount() != 1 {
			t.Fatalf("after first call dials=%d entries=%d", len(f.ssh.ClientCalls), f.services.AI.Ops().BackgroundSessionCount())
		}
		if res := f.call(ai.ToolListRemoteDir, map[string]any{"host_id": host.ID, "path": "/srv/app"}); !res.OK {
			t.Fatalf("second SFTP call = %+v", res)
		}
		if len(f.ssh.ClientCalls) != 1 {
			t.Fatalf("second call dialed again: %d", len(f.ssh.ClientCalls))
		}
		waitFor(t, time.Second, func() bool {
			return f.services.AI.Ops().BackgroundSessionCount() == 0
		})
		snapshot := clients()
		if len(snapshot) != 1 || !snapshot[0].Closed {
			t.Fatalf("idle client was not closed: %+v", snapshot)
		}

		// Host deletion invalidates an active pooled connection immediately.
		if res := f.call(ai.ToolListRemoteDir, map[string]any{"host_id": host.ID, "path": "/srv/app"}); !res.OK {
			t.Fatalf("SFTP before host delete = %+v", res)
		}
		snapshot = clients()
		if len(snapshot) < 2 || f.services.AI.Ops().BackgroundSessionCount() != 1 {
			t.Fatalf("pool before delete entries=%d clients=%d", f.services.AI.Ops().BackgroundSessionCount(), len(snapshot))
		}
		if err := f.services.Hosts.Delete(host.ID); err != nil {
			t.Fatal(err)
		}
		snapshot = clients()
		if f.services.AI.Ops().BackgroundSessionCount() != 0 || !snapshot[len(snapshot)-1].Closed {
			t.Fatalf("host deletion did not clean pool: entries=%d closed=%t",
				f.services.AI.Ops().BackgroundSessionCount(), snapshot[len(snapshot)-1].Closed)
		}
	})

	t.Run("concurrent-dial-dedup", func(t *testing.T) {
		f := newAITestFixture(t)
		f.seedHost()
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		var once sync.Once
		f.ssh.DialClientFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
			once.Do(func() { started <- struct{}{} })
			select {
			case <-release:
				return &fakes.SSHClient{}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if res := f.call(ai.ToolListRemoteDir, map[string]any{"host_id": "h1", "path": "/srv/app"}); !res.OK {
					t.Errorf("concurrent SFTP call = %+v", res)
				}
			}()
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("background dial did not start")
		}
		close(release)
		wg.Wait()
		if len(f.ssh.ClientCalls) != 1 {
			t.Fatalf("concurrent callers dialed %d times, want 1", len(f.ssh.ClientCalls))
		}
	})

	t.Run("stop-server-and-shutdown", func(t *testing.T) {
		f := newAITestFixture(t)
		f.enableAI(func(cfg *model.AISettings) { cfg.PolicyMode = model.AIPolicyYOLO })
		host := f.seedHost()
		clients := f.trackSSHClients()
		if res := f.call(ai.ToolListRemoteDir, map[string]any{"host_id": host.ID, "path": "/srv/app"}); !res.OK {
			t.Fatalf("SFTP call = %+v", res)
		}
		f.ai.StopServer()
		snapshot := clients()
		if f.services.AI.Ops().BackgroundSessionCount() != 0 || len(snapshot) == 0 || !snapshot[0].Closed {
			t.Fatal("StopServer did not close background pool")
		}

		f2 := newAITestFixture(t)
		f2.seedHost()
		clients2 := f2.trackSSHClients()
		if res := f2.call(ai.ToolListRemoteDir, map[string]any{"host_id": "h1", "path": "/srv/app"}); !res.OK {
			t.Fatalf("SFTP call = %+v", res)
		}
		f2.ai.Close()
		snapshot2 := clients2()
		if f2.services.AI.Ops().BackgroundSessionCount() != 0 || len(snapshot2) == 0 || !snapshot2[0].Closed {
			t.Fatal("AI Close did not shut down background pool")
		}
		res := f2.call(ai.ToolListRemoteDir, map[string]any{"host_id": "h1", "path": "/srv/app"})
		if res.OK {
			t.Fatalf("pool accepted work after shutdown: %+v", res)
		}
	})
}

func (f *aiTestFixture) trackSSHClients() func() []*fakes.SSHClient {
	f.t.Helper()
	var mu sync.Mutex
	var clients []*fakes.SSHClient
	f.ssh.DialClientFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
		if req.HostKey != nil {
			if err := req.HostKey.Verify(ctx, req.Host.Address(), model.HostKeyMaterial{
				Type: "ssh-ed25519", Fingerprint: "SHA256:test",
			}); err != nil {
				return nil, err
			}
		}
		client := &fakes.SSHClient{}
		mu.Lock()
		clients = append(clients, client)
		mu.Unlock()
		return client, nil
	}
	return func() []*fakes.SSHClient {
		mu.Lock()
		defer mu.Unlock()
		return append([]*fakes.SSHClient(nil), clients...)
	}
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("condition did not become true before timeout")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestMCPMutatingCallsAreNotRetried(t *testing.T) {
	f := newAITestFixture(t)
	f.enableAI(nil)
	f.seedHost()
	f.ai.SetUIAvailable(true)
	var executions atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	f.exec.ExecFunc = func(context.Context, application.SSHTransport, application.RemoteExecRequest) (application.RemoteExecOutput, error) {
		executions.Add(1)
		if fail.Load() {
			return application.RemoteExecOutput{}, errors.New("connection lost after command start")
		}
		return application.RemoteExecOutput{Stdout: []byte("ok"), StdoutBytes: 2, Encoding: "utf-8"}, nil
	}
	args := map[string]any{"host_id": "h1", "command": "systemctl restart app"}
	callAsync := func() chan ai.ToolResult {
		ch := make(chan ai.ToolResult, 1)
		go func() { ch <- f.call(ai.ToolRunRemoteCommand, args) }()
		return ch
	}
	firstCh := callAsync()
	pending := f.waitPending(1)
	f.ai.Approval().Resolve(pending[0].ID, ai.ApprovalAllowOnce)
	first := waitResult(t, firstCh)
	if first.OK || first.Error == nil || first.Error.Code != ai.ErrCodeInternalError {
		t.Fatalf("first mutating call = %+v", first)
	}
	if executions.Load() != 1 {
		t.Fatalf("server retried mutating call automatically: executions=%d", executions.Load())
	}
	secondCh := callAsync()
	pending = f.waitPending(1)
	if executions.Load() != 1 {
		t.Fatal("retry executed before approval")
	}
	f.ai.Approval().Resolve(pending[0].ID, ai.ApprovalDeny)
	second := waitResult(t, secondCh)
	if second.OK || second.Error == nil || second.Error.Code != ai.ErrCodeApprovalDenied {
		t.Fatalf("retry with deny = %+v", second)
	}
	if executions.Load() != 1 {
		t.Fatal("denied retry executed")
	}

	thirdCh := callAsync()
	pending = f.waitPending(1)
	f.ai.Approval().Resolve(pending[0].ID, ai.ApprovalAllowSession)
	third := waitResult(t, thirdCh)
	if third.OK || third.Error == nil || third.Error.Code != ai.ErrCodeInternalError {
		t.Fatalf("session-granted call = %+v", third)
	}
	if executions.Load() != 2 {
		t.Fatalf("executions after allow_session = %d", executions.Load())
	}
	fail.Store(false)
	// The strict session grant authorizes the identical retry without a new
	// approval prompt, as required by the exception in the checklist.
	retry := f.call(ai.ToolRunRemoteCommand, args)
	if !retry.OK || retry.Meta.Approval != ai.ApprovalApprovedSession {
		t.Fatalf("session-granted retry = %+v", retry)
	}
	if executions.Load() != 3 {
		t.Fatalf("final executions = %d, want 3", executions.Load())
	}
}
