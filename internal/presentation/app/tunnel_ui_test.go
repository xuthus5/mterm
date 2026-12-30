package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

type tunnelUIPort struct {
	mu       sync.Mutex
	managers []*tunnelUIManager
}

func (p *tunnelUIPort) NewManager(application.SSHTransport) (application.TunnelManager, error) {
	mgr := &tunnelUIManager{}
	p.mu.Lock()
	p.managers = append(p.managers, mgr)
	p.mu.Unlock()
	return mgr, nil
}

func (p *tunnelUIPort) all() []*tunnelUIManager {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*tunnelUIManager(nil), p.managers...)
}

type tunnelUIManager struct {
	mu       sync.Mutex
	starts   []application.TunnelConfig
	stops    []string
	states   []application.TunnelSnapshot
	closed   int
	startErr error
}

func (m *tunnelUIManager) Start(_ context.Context, cfg application.TunnelConfig) (application.TunnelSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.states {
		if existing.ID == cfg.ID {
			return application.TunnelSnapshot{}, fmt.Errorf("隧道 ID %q 已存在", cfg.ID)
		}
	}
	m.starts = append(m.starts, cfg)
	target := cfg.TargetHost
	if cfg.TargetPort > 0 {
		target = fmt.Sprintf("%s:%d", cfg.TargetHost, cfg.TargetPort)
	}
	if cfg.Protocol == "socks5" {
		target = "dynamic"
	}
	snapshot := application.TunnelSnapshot{
		ID: cfg.ID, ProfileID: cfg.ProfileID, Name: cfg.Name, Protocol: cfg.Protocol,
		Listen: fmt.Sprintf("%s:%d", cfg.ListenHost, cfg.ListenPort), Target: target, State: "running",
	}
	if m.startErr != nil {
		snapshot.State = "error"
		snapshot.Error = m.startErr.Error()
		m.states = append(m.states, snapshot)
		return snapshot, m.startErr
	}
	m.states = append(m.states, snapshot)
	return snapshot, nil
}

func (m *tunnelUIManager) Stop(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stops = append(m.stops, id)
	kept := m.states[:0]
	for _, snapshot := range m.states {
		if snapshot.ID != id {
			kept = append(kept, snapshot)
		}
	}
	m.states = kept
	return nil
}

func (m *tunnelUIManager) Close() error {
	m.mu.Lock()
	m.closed++
	m.states = nil
	m.mu.Unlock()
	return nil
}

func (m *tunnelUIManager) Snapshots() []application.TunnelSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]application.TunnelSnapshot(nil), m.states...)
}

func (m *tunnelUIManager) startConfigs() []application.TunnelConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]application.TunnelConfig(nil), m.starts...)
}

func (m *tunnelUIManager) stopCalls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.stops...)
}

func (m *tunnelUIManager) closeCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

type tunnelIdentityTransport struct {
	token *int
}

func (t *tunnelIdentityTransport) Close() error { return nil }

type tunnelBlockingSSHConn struct {
	token  *int
	once   sync.Once
	closed chan struct{}
}

func newTunnelBlockingSSHConn() *tunnelBlockingSSHConn {
	return &tunnelBlockingSSHConn{token: new(int), closed: make(chan struct{})}
}

func (c *tunnelBlockingSSHConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, io.EOF
}

func (c *tunnelBlockingSSHConn) Write(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, io.ErrClosedPipe
	default:
		return len(p), nil
	}
}

func (c *tunnelBlockingSSHConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *tunnelBlockingSSHConn) Transport() application.SSHTransport {
	return &tunnelIdentityTransport{token: c.token}
}

func newTunnelUIApp(t *testing.T) (*app, *appHarness, *tunnelUIPort) {
	t.Helper()
	a, h := uiAppHarnessFixture(t)
	port := &tunnelUIPort{}
	a.services.Tunnels = application.NewTunnelService(port, a.services.Connections)
	return a, h, port
}

func connectTunnelUIPane(t *testing.T, a *app, h *appHarness, key string) {
	t.Helper()
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	h.ssh.DialFunc = func(context.Context, application.SSHRequest) (application.SSHConn, error) {
		return newTunnelBlockingSSHConn(), nil
	}
	a.startConnect(key)
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.main.pump()
		if a.connections().HasTransport(key) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("session transport did not become available")
		}
		time.Sleep(time.Millisecond)
	}
}

func saveTunnelProfile(t *testing.T, a *app, profile model.TunnelProfile) model.TunnelProfile {
	t.Helper()
	saved, err := a.services.TunnelProfiles.Save(profile)
	if err != nil {
		t.Fatal(err)
	}
	a.refreshTunnelProfiles()
	return saved
}

func TestTunnelConfigNavigationAndCRUD(t *testing.T) {
	a, _, _ := newTunnelUIApp(t)
	a.nav.Set(0)
	a.overview.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(uiT395); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.overview.Peek() != 2 {
		t.Fatalf("overview page = %d, want tunnel configuration", a.overview.Peek())
	}
	if !tt.HasExactText(uiT792) || !tt.HasExactText(uiT793) {
		t.Fatalf("tunnel configuration page is incomplete: %v", tt.Texts())
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			t.Fatalf("tunnel configuration opened as a dialog: %+v", info)
		}
	}

	a.tunnelCfgName.Set("web loopback")
	a.tunnelCfgHost.Set(tunnelHostOption(a.hosts.Peek()[0], a.hosts.Peek()))
	a.tunnelCfgProto.Set(uiT797)
	a.tunnelCfgListen.Set("127.0.0.1:18080")
	a.tunnelCfgTarget.Set("127.0.0.1:80")
	tt.Frame()
	if err := tt.Click(uiT050); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	items, err := a.services.TunnelProfiles.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Name != "web loopback" || items[0].HostID != "h1" {
		t.Fatalf("saved tunnel profiles = %+v", items)
	}
	originalID := items[0].ID
	if !tt.HasExactText("web loopback") {
		t.Fatalf("saved tunnel profile is missing from the list: %v", tt.Texts())
	}
	if err := tt.Click("web loopback"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.tunnelEditID != items[0].ID {
		t.Fatalf("row click selected %q, want %q", a.tunnelEditID, items[0].ID)
	}

	if err := tt.Click(uiT826); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	items, err = a.services.TunnelProfiles.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("tunnel profiles after duplicate = %d, want 2", len(items))
	}
	var duplicate model.TunnelProfile
	for _, item := range items {
		if item.Name == "web loopback 副本" {
			duplicate = item
		}
	}
	if duplicate.ID == "" || duplicate.ListenPort != 18081 {
		t.Fatalf("duplicated tunnel profile = %+v, want shifted port 18081", duplicate)
	}

	if err := tt.Click(uiT088); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.tunnelDeleteOpen.Peek() || !tt.HasExactText(uiT804) {
		t.Fatalf("tunnel delete confirmation did not open: open=%v texts=%v", a.tunnelDeleteOpen.Peek(), tt.Texts())
	}
	if err := tt.Click(uiT088); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	items, err = a.services.TunnelProfiles.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != originalID {
		t.Fatalf("tunnel profiles after delete = %+v", items)
	}
}

func TestTunnelConfigListAvoidsOverlapAndStacksWhenNarrow(t *testing.T) {
	a, _, _ := newTunnelUIApp(t)
	longName := "production-database-maintenance-bastion-forwarding-rule"
	longTarget := "very-long-target-service-name.internal.example.com"
	saveTunnelProfile(t, a, model.TunnelProfile{
		Name: longName, HostID: "h2", Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 18080,
		TargetHost: longTarget, TargetPort: 443,
	})
	a.nav.Set(0)
	a.openTunnelConfig()

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	name := textAccessInfo(t, tt, longName)
	host := textAccessInfo(t, tt, "db-1")
	protocol := textAccessInfo(t, tt, uiT823)
	listen := textAccessInfo(t, tt, "127.0.0.1:18080")
	target := textAccessInfo(t, tt, longTarget+":443")
	assertColumnsOrdered(t, "name", name.Bounds, "host", host.Bounds)
	assertColumnsOrdered(t, "host", host.Bounds, "protocol", protocol.Bounds)
	assertColumnsOrdered(t, "protocol", protocol.Bounds, "listen", listen.Bounds)
	assertColumnsOrdered(t, "listen", listen.Bounds, "target", target.Bounds)
	if target.Bounds.X+target.Bounds.W > 1281 {
		t.Fatalf("target column escapes the window: %+v", target.Bounds)
	}
	if !tt.HasExactText(uiT822) {
		t.Fatal("wide tunnel list is missing the target column header")
	}

	a.winW.Set(820)
	a.sideW.Set(240)
	tt.Resize(820, 800)
	tt.Frame()
	compactName := textAccessInfo(t, tt, longName)
	compactProtocol := textAccessInfo(t, tt, uiT823)
	compactListen := textAccessInfo(t, tt, "127.0.0.1:18080")
	assertColumnsOrdered(t, "name", compactName.Bounds, "protocol", compactProtocol.Bounds)
	assertColumnsOrdered(t, "protocol", compactProtocol.Bounds, "listen", compactListen.Bounds)
	if compactListen.Bounds.X+compactListen.Bounds.W > 821 {
		t.Fatalf("compact listen column escapes the window: %+v", compactListen.Bounds)
	}
	if tt.HasExactText(uiT822) || tt.HasExactText(longTarget+":443") {
		t.Fatalf("compact tunnel list did not hide secondary columns: %v", tt.Texts())
	}
	editorName, ok := tt.AccessByRole(ui.RoleTextField, uiT103)
	if !ok {
		t.Fatal("narrow tunnel page is missing the editor name field")
	}
	if editorName.Bounds.Y <= compactName.Bounds.Y+compactName.Bounds.H {
		t.Fatalf("narrow tunnel page did not stack the editor below the list: list=%+v editor=%+v",
			compactName.Bounds, editorName.Bounds)
	}
}

func TestTunnelConfigPageListsRunningTunnelsAndStopsThem(t *testing.T) {
	a, h, _ := newTunnelUIApp(t)
	connectTunnelUIPane(t, a, h, "h1")
	saved := saveTunnelProfile(t, a, model.TunnelProfile{
		Name: "overview-running", HostID: "h1", Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 18080,
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	if _, err := a.services.Tunnels.Start(context.Background(), "h1", tunnelConfigFromProfile(saved, false)); err != nil {
		t.Fatal(err)
	}
	temporary, err := a.services.Tunnels.Start(context.Background(), "h1", application.TunnelConfig{
		Name: "temporary-forward", Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 19090,
		TargetHost: "127.0.0.1", TargetPort: 81,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.nav.Set(0)
	a.openTunnelConfig()

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if !tt.HasExactText(uiT834) {
		t.Fatalf("tunnel config page is missing the running-tunnels section: %v", tt.Texts())
	}
	if !tt.HasExactText(saved.Name) || !tt.HasExactText(temporary.Name) {
		t.Fatalf("running tunnels are missing from the overview list: %v", tt.Texts())
	}
	stopSaved := accessInfo(t, tt, fmt.Sprintf("%s %s %s", uiT827, "web-1", saved.Name))
	if stopSaved.Bounds.W <= 0 {
		t.Fatalf("running tunnel stop action has no size: %+v", stopSaved.Bounds)
	}
	if err := tt.Click(fmt.Sprintf("%s %s %s", uiT827, "web-1", saved.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	snapshots := a.services.Tunnels.Snapshots("h1")
	if len(snapshots) != 1 || snapshots[0].ID != temporary.ID {
		t.Fatalf("snapshots after stopping one overview tunnel = %+v", snapshots)
	}
	items, err := a.services.TunnelProfiles.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != saved.ID {
		t.Fatalf("stopping a running tunnel removed its saved config: %+v", items)
	}
	if err := tt.Click(uiT062); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.services.Tunnels.Snapshots("h1")) != 0 {
		t.Fatal("overview stop-all left active tunnels behind")
	}
	if !tt.HasExactText(uiT835) {
		t.Fatalf("empty running-tunnel state is missing after stop-all: %v", tt.Texts())
	}
}

func TestTunnelSessionDockSharesRightPaneWithFiles(t *testing.T) {
	a, h, _ := newTunnelUIApp(t)
	connectTunnelUIPane(t, a, h, "h1")
	p := a.ensureFilePanel("h1")
	p.open = true
	p.fs = newFakeRemoteFS()
	p.entries = []remoteEntry{{Name: "dock.txt", Mode: 0o644}}
	a.touchFilePanelLayout()
	a.nav.Set(1)

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiT307); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.activeDockMode("h1"); got != "tunnel" {
		t.Fatalf("active dock mode = %q, want tunnel", got)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, uiT817); !ok {
		t.Fatal("shared dock is missing the file-management tab")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, uiT818); !ok {
		t.Fatal("shared dock is missing the port-forwarding tab")
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleDialog {
			t.Fatalf("port forwarding opened as a dialog: %+v", info)
		}
	}

	if err := tt.Click(uiT817); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.activeDockMode("h1"); got != "files" {
		t.Fatalf("active dock mode after file tab = %q, want files", got)
	}
	if !tt.HasExactText("dock.txt") {
		t.Fatalf("file tab did not render the file panel: %v", tt.Texts())
	}

	if err := tt.Click(uiT818); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.activeDockMode("h1"); got != "tunnel" {
		t.Fatalf("active dock mode after tunnel tab = %q, want tunnel", got)
	}
	closeInfo := accessInfo(t, tt, uiT1274)
	if closeInfo.Role != ui.RoleButton {
		t.Fatalf("tunnel dock close button role = %v", closeInfo.Role)
	}
	if err := tt.Click(uiT1274); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.activeDockMode("h1"); got != "files" {
		t.Fatalf("closing tunnel dock mode = %q, want existing files panel", got)
	}
	a.closeFilePanelCurrent()
	if a.sessionDockOpenForKey("h1") {
		t.Fatal("closing file panel left the shared dock open")
	}
}

func TestTunnelSessionStartsStopsAndConfirmsExposedProfiles(t *testing.T) {
	a, h, port := newTunnelUIApp(t)
	connectTunnelUIPane(t, a, h, "h1")
	loopback := saveTunnelProfile(t, a, model.TunnelProfile{
		Name: "loopback", HostID: "h1", Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 18080,
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	exposed := saveTunnelProfile(t, a, model.TunnelProfile{
		Name: "exposed", HostID: "h1", Protocol: "remote", ListenHost: "0.0.0.0", ListenPort: 18081,
		TargetHost: "127.0.0.1", TargetPort: 22,
	})
	a.nav.Set(1)

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiT307); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if err := tt.Click(fmt.Sprintf("%s %s", uiT806, loopback.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	managers := port.all()
	if len(managers) != 1 {
		t.Fatalf("tunnel managers after start = %d, want 1", len(managers))
	}
	starts := managers[0].startConfigs()
	if len(starts) != 1 || starts[0].ProfileID != loopback.ID || starts[0].ConfirmExposed {
		t.Fatalf("loopback start config = %+v", starts)
	}
	if _, ok := tt.AccessNamed(fmt.Sprintf("%s %s", uiT827, loopback.Name)); !ok {
		t.Fatal("running tunnel is missing its per-tunnel stop action")
	}
	if _, ok := tt.AccessNamed(fmt.Sprintf("%s %s", uiT832, loopback.Name)); !ok {
		t.Fatal("saved running tunnel is missing its stop action")
	}
	if _, ok := tt.AccessNamed(fmt.Sprintf("%s %s", uiT806, loopback.Name)); ok {
		t.Fatal("running saved tunnel still shows its start action")
	}
	beforeDuplicate := len(managers[0].startConfigs())
	if _, err := a.services.Tunnels.Start(context.Background(), "h1", tunnelConfigFromProfile(loopback, false)); err == nil {
		t.Fatal("starting the same saved tunnel twice reported success")
	}
	if got := len(managers[0].startConfigs()); got != beforeDuplicate {
		t.Fatalf("duplicate start reached the manager %d times, want %d", got, beforeDuplicate)
	}
	if got := len(a.services.Tunnels.Snapshots("h1")); got != 1 {
		t.Fatalf("duplicate start changed running snapshots to %d", got)
	}
	tt.Frame()
	for i := 0; i < 3; i++ {
		tt.Frame()
		if _, ok := tt.AccessNamed(fmt.Sprintf("%s %s", uiT827, loopback.Name)); !ok {
			t.Fatalf("refresh %d dropped the running tunnel row", i)
		}
	}
	if err := tt.Click(fmt.Sprintf("%s %s", uiT832, loopback.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := managers[0].stopCalls(); len(got) != 1 || got[0] != loopback.ID {
		t.Fatalf("stop calls after per-tunnel stop = %v", got)
	}
	if len(a.services.Tunnels.Snapshots("h1")) != 0 {
		t.Fatal("snapshot remained after per-tunnel stop")
	}

	if err := tt.Click(fmt.Sprintf("%s %s", uiT806, exposed.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.tunnelStartConfirmOpen.Peek() {
		t.Fatal("exposed saved profile did not request confirmation")
	}
	if len(managers) != 1 || len(managers[0].startConfigs()) != 1 {
		t.Fatal("exposed saved profile started before confirmation")
	}
	if err := tt.Click(uiT831); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	managers = port.all()
	if len(managers) != 2 {
		t.Fatalf("tunnel managers after exposed confirmation = %d, want 2", len(managers))
	}
	starts = managers[1].startConfigs()
	if len(starts) != 1 || starts[0].ProfileID != exposed.ID || !starts[0].ConfirmExposed {
		t.Fatalf("exposed start config = %+v", starts)
	}
	if err := tt.Click(uiT062); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.services.Tunnels.Snapshots("h1")) != 0 {
		t.Fatal("stop-all left snapshots behind")
	}

	a.tunnelProto.Set(uiT799)
	a.tunnelListen.Set("0.0.0.0:19090")
	a.tunnelConfirm.Set(false)
	tt.Frame()
	beforeManagers := len(port.all())
	if err := tt.Click(uiT108); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := len(port.all()); got != beforeManagers {
		t.Fatal("exposed temporary tunnel started without confirmation")
	}
	a.tunnelConfirm.Set(true)
	tt.Frame()
	if err := tt.Click(uiT108); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	managers = port.all()
	if len(managers) != beforeManagers+1 {
		t.Fatalf("tunnel managers after temporary start = %d, want %d", len(managers), beforeManagers+1)
	}
	starts = managers[len(managers)-1].startConfigs()
	if len(starts) != 1 || starts[0].Protocol != "socks5" || !starts[0].ConfirmExposed {
		t.Fatalf("temporary tunnel starts = %+v", starts)
	}
}

func TestTunnelDockClearsSnapshotsAndDisablesStartAfterDisconnect(t *testing.T) {
	a, h, port := newTunnelUIApp(t)
	connectTunnelUIPane(t, a, h, "h1")
	profile := saveTunnelProfile(t, a, model.TunnelProfile{
		Name: "disconnect", HostID: "h1", Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 18080,
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	a.nav.Set(1)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiT307); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(fmt.Sprintf("%s %s", uiT806, profile.Name)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.services.Tunnels.Snapshots("h1")) != 1 {
		t.Fatal("tunnel did not start before disconnect")
	}

	a.connections().Close("h1")
	tt.Frame()
	if len(a.services.Tunnels.Snapshots("h1")) != 0 {
		t.Fatal("disconnect left stale tunnel snapshots")
	}
	if len(port.all()) == 0 || port.all()[0].closeCalls() == 0 {
		t.Fatal("disconnect did not close the tunnel manager")
	}
	if !tt.HasExactText(uiT176) {
		t.Fatalf("disconnected tunnel dock is missing its warning: %v", tt.Texts())
	}
	start := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT806, profile.Name))
	if !start.Disabled {
		t.Fatal("disconnected session still allows a saved tunnel to start")
	}
}

func TestTunnelDockRowsDoNotOverlapAtNarrowWidth(t *testing.T) {
	a, h, _ := newTunnelUIApp(t)
	connectTunnelUIPane(t, a, h, "h1")
	longName := "a-very-long-running-tunnel-profile-name-that-must-clip-cleanly"
	longTarget := "very-long-forward-target-service.internal.example.com"
	profile := saveTunnelProfile(t, a, model.TunnelProfile{
		Name: longName, HostID: "h1", Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 18080,
		TargetHost: longTarget, TargetPort: 7443,
	})
	if _, err := a.services.Tunnels.Start(context.Background(), "h1", tunnelConfigFromProfile(profile, false)); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func() { a.tunnelSessionPanel("h1") }, 300, 600)
	tt.Frame()
	defer tt.Close()
	if tt.HasExactText("web-1") {
		t.Fatal("saved tunnel section still repeats the session name above its list")
	}

	name := textAccessInfo(t, tt, longName)
	stop := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT827, longName))
	if name.Bounds.W <= 0 || name.Bounds.W >= 220 {
		t.Fatalf("long tunnel name was not clipped inside the narrow pane: %+v", name.Bounds)
	}
	if name.Bounds.X+name.Bounds.W > 301 {
		t.Fatalf("long tunnel name escapes the pane: %+v", name.Bounds)
	}
	assertColumnsOrdered(t, "tunnel name", name.Bounds, "stop action", stop.Bounds)
	savedStop := accessInfo(t, tt, fmt.Sprintf("%s %s", uiT832, longName))
	if savedStop.Bounds.X+savedStop.Bounds.W > 301 {
		t.Fatalf("saved tunnel stop action escapes the pane: %+v", savedStop.Bounds)
	}
	target := textAccessInfo(t, tt, "127.0.0.1:18080 → "+longTarget+":7443")
	if target.Bounds.W <= 0 || target.Bounds.X+target.Bounds.W > 301 {
		t.Fatalf("long tunnel target escapes the pane: %+v", target.Bounds)
	}
}

func TestTunnelDeleteHostConfirmationIncludesAndCascadesProfiles(t *testing.T) {
	a, _, _ := newTunnelUIApp(t)
	saveTunnelProfile(t, a, model.TunnelProfile{
		Name: "cascade", HostID: "h1", Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 18080,
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	a.nav.Set(0)
	a.overview.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(fmt.Sprintf("%s %s", uiT090, "web-1")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.deleteOpen.Peek() {
		t.Fatal("host delete confirmation did not open")
	}
	foundCount := false
	for _, text := range tt.Texts() {
		if strings.Contains(text, fmt.Sprintf(uiT820, 1)) {
			foundCount = true
			break
		}
	}
	if !foundCount {
		t.Fatalf("host delete confirmation is missing the tunnel count: %v", tt.Texts())
	}
	if err := tt.Click(uiT088); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	items, err := a.services.TunnelProfiles.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("deleting host did not cascade tunnel profiles: %+v", items)
	}
}
