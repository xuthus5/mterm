package application_test

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
)

func TestTunnelProfileServiceCRUDAndValidation(t *testing.T) {
	f := newServiceFixture(t)
	host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.services.Hosts.Save(model.Host{ID: "h2", Name: "db", Addr: "10.0.0.2", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: " web-local ", HostID: host.ID, Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 8080,
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == "" || first.Name != "web-local" || first.Sort != 1 {
		t.Fatalf("saved tunnel profile = %+v", first)
	}
	if _, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "WEB-LOCAL", HostID: host.ID, Protocol: "remote", ListenHost: "127.0.0.1", ListenPort: 9090,
		TargetHost: "127.0.0.1", TargetPort: 22,
	}); err == nil {
		t.Fatal("duplicate tunnel profile name accepted")
	}
	if _, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "conflict", HostID: host.ID, Protocol: "socks5", ListenHost: "127.0.0.1", ListenPort: 8080,
	}); err == nil {
		t.Fatal("conflicting listener address accepted on same host")
	}
	second, err := f.services.TunnelProfiles.Save(model.TunnelProfile{
		Name: "web-local", HostID: other.ID, Protocol: "local", ListenHost: "127.0.0.1", ListenPort: 8080,
		TargetHost: "127.0.0.1", TargetPort: 80,
	})
	if err != nil {
		t.Fatalf("same tunnel on another host was rejected: %v", err)
	}
	duplicate, err := f.services.TunnelProfiles.Duplicate(first.ID)
	if err != nil || duplicate.ID == first.ID || duplicate.Name != "web-local 副本" {
		t.Fatalf("duplicate = %+v, %v", duplicate, err)
	}
	if list, err := f.services.TunnelProfiles.ListForHost(host.ID); err != nil || len(list) != 2 {
		t.Fatalf("host tunnel list = %+v, %v", list, err)
	}
	if err := f.services.TunnelProfiles.Remove(first.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.services.Hosts.Delete(host.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := f.services.TunnelProfiles.ListForHost(host.ID); err != nil || len(list) != 0 {
		t.Fatalf("host delete did not cascade tunnel profiles: %+v, %v", list, err)
	}
	if _, err := f.services.TunnelProfiles.ListForHost(other.ID); err != nil {
		t.Fatal(err)
	}
	_ = second
}

func TestTunnelServicePerTunnelStopAndTransportInvalidation(t *testing.T) {
	f := newServiceFixture(t)
	port := &testTunnelPort{}
	f.services.Tunnels = application.NewTunnelService(port, f.services.Connections)
	host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	f.ssh.DialFunc = func(context.Context, application.SSHRequest) (application.SSHConn, error) {
		return &fakes.SSHConn{TransportRef: &fakes.Transport{}}, nil
	}
	f.services.Connections.Open("h1", "h1", host, false)
	deadline := time.Now().Add(time.Second)
	for f.services.Connections.Transport("h1") == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.services.Connections.Transport("h1") == nil {
		t.Fatal("connection did not establish")
	}
	for i, id := range []string{"t1", "t2"} {
		if _, err := f.services.Tunnels.Start(context.Background(), "h1", application.TunnelConfig{
			ID: id, ProfileID: "profile-" + id, Name: "name-" + id, Protocol: "local",
			ListenHost: "127.0.0.1", ListenPort: 8080 + i, TargetHost: "127.0.0.1", TargetPort: 80,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if snaps := f.services.Tunnels.Snapshots("h1"); len(snaps) != 2 || snaps[0].ProfileID != "profile-t1" || snaps[0].Name != "name-t1" {
		t.Fatalf("started snapshots = %+v", snaps)
	}
	if err := f.services.Tunnels.StopTunnel("h1", "t1"); err != nil {
		t.Fatal(err)
	}
	if snaps := f.services.Tunnels.Snapshots("h1"); len(snaps) != 1 || snaps[0].ID != "t2" {
		t.Fatalf("snapshots after single stop = %+v", snaps)
	}
	if err := f.services.Tunnels.StopTunnel("h1", "t2"); err != nil {
		t.Fatal(err)
	}
	if snaps := f.services.Tunnels.Snapshots("h1"); len(snaps) != 0 {
		t.Fatalf("snapshots after last stop = %+v", snaps)
	}
	if _, err := f.services.Tunnels.Start(context.Background(), "h1", application.TunnelConfig{
		ID: "t3", Protocol: "socks5", ListenHost: "127.0.0.1", ListenPort: 1080,
	}); err != nil {
		t.Fatal(err)
	}
	f.services.Connections.Close("h1")
	if snaps := f.services.Tunnels.Snapshots("h1"); len(snaps) != 0 {
		t.Fatalf("stale transport snapshots = %+v", snaps)
	}
	if _, err := f.services.Tunnels.Start(context.Background(), "h1", application.TunnelConfig{
		ID: "t4", Protocol: "socks5", ListenHost: "127.0.0.1", ListenPort: 1081,
	}); err == nil {
		t.Fatal("tunnel start succeeded without an SSH transport")
	}
	if port.closed == 0 {
		t.Fatal("stale transport did not close tunnel manager")
	}
	f.services.Connections.Wait()
}

type churningTransport struct {
	token *int
}

func (t *churningTransport) Close() error { return nil }

type churningSSHConn struct {
	token  *int
	closed chan struct{}
	once   sync.Once
}

func newChurningSSHConn() *churningSSHConn {
	return &churningSSHConn{token: new(int), closed: make(chan struct{})}
}

func (c *churningSSHConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, io.EOF
}

func (c *churningSSHConn) Write(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, io.ErrClosedPipe
	default:
		return len(p), nil
	}
}

func (c *churningSSHConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *churningSSHConn) Transport() application.SSHTransport {
	return &churningTransport{token: c.token}
}

func TestConnectionManagerStabilizesTransportIdentityAcrossTunnelRefreshes(t *testing.T) {
	f := newServiceFixture(t)
	port := &testTunnelPort{}
	f.services.Tunnels = application.NewTunnelService(port, f.services.Connections)
	host, err := f.services.Hosts.Save(model.Host{ID: "h1", Name: "web", Addr: "10.0.0.1", User: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	f.ssh.DialFunc = func(context.Context, application.SSHRequest) (application.SSHConn, error) {
		return newChurningSSHConn(), nil
	}
	f.services.Connections.Open("h1", "h1", host, false)
	deadline := time.Now().Add(time.Second)
	for f.services.Connections.Transport("h1") == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.services.Connections.Transport("h1") == nil {
		t.Fatal("connection did not establish")
	}
	if first, second := f.services.Connections.Transport("h1"), f.services.Connections.Transport("h1"); first != second {
		t.Fatal("connection manager did not stabilize the transport identity")
	}
	if _, err := f.services.Tunnels.Start(context.Background(), "h1", application.TunnelConfig{
		ID: "stable", ProfileID: "stable", Name: "stable", Protocol: "local",
		ListenHost: "127.0.0.1", ListenPort: 18080, TargetHost: "127.0.0.1", TargetPort: 80,
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if snaps := f.services.Tunnels.Snapshots("h1"); len(snaps) != 1 || snaps[0].ID != "stable" {
			t.Fatalf("refresh %d dropped the running tunnel: %+v", i, snaps)
		}
	}
	if port.closed != 0 {
		t.Fatalf("tunnel manager was closed during refresh %d times", port.closed)
	}
	f.services.Connections.Close("h1")
	if snaps := f.services.Tunnels.Snapshots("h1"); len(snaps) != 0 {
		t.Fatalf("stale snapshots after disconnect = %+v", snaps)
	}
	f.services.Connections.Wait()
}
