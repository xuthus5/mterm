package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
)

type integrationTunnelPort struct{}

func (integrationTunnelPort) NewManager(transport application.SSHTransport) (application.TunnelManager, error) {
	client, ok := transport.(Client)
	if !ok {
		return nil, errors.New("transport does not implement tunnel client")
	}
	return &managerAdapter{manager: NewManager(client, nil)}, nil
}

type integrationTransport struct {
	token *int
}

func (t *integrationTransport) Close() error { return nil }

func (t *integrationTransport) Dial(network, addr string) (net.Conn, error) {
	return net.Dial(network, addr)
}

type integrationSSHConn struct {
	token  *int
	closed chan struct{}
	once   sync.Once
}

func newIntegrationSSHConn() *integrationSSHConn {
	return &integrationSSHConn{token: new(int), closed: make(chan struct{})}
}

func (c *integrationSSHConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, io.EOF
}

func (c *integrationSSHConn) Write(p []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, io.ErrClosedPipe
	default:
		return len(p), nil
	}
}

func (c *integrationSSHConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *integrationSSHConn) Transport() application.SSHTransport {
	return &integrationTransport{token: c.token}
}

func TestTunnelServiceRealForwardSelfCheck(t *testing.T) {
	echoAddr, closeEcho := echoServer(t)
	defer closeEcho()
	echoHost, echoPortText, err := net.SplitHostPort(echoAddr)
	if err != nil {
		t.Fatal(err)
	}
	echoPort, err := strconv.Atoi(echoPortText)
	if err != nil {
		t.Fatal(err)
	}
	listenPort := freePort(t)
	listenAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(listenPort))

	sshPort := &fakes.SSH{}
	sshPort.DialFunc = func(context.Context, application.SSHRequest) (application.SSHConn, error) {
		return newIntegrationSSHConn(), nil
	}
	connections := application.NewConnectionManager(application.ConnectionManagerDeps{
		SSH: sshPort, Terminals: &fakes.TerminalPort{},
	})
	defer func() {
		connections.CloseAll()
		connections.Wait()
	}()
	host := model.Host{ID: "h1", Name: "web", Addr: "127.0.0.1", Port: 22, User: "deploy"}
	connections.Open("h1", "h1", host, false)
	deadline := time.Now().Add(2 * time.Second)
	for connections.Transport("h1") == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if connections.Transport("h1") == nil {
		t.Fatal("session transport did not establish")
	}

	service := application.NewTunnelService(integrationTunnelPort{}, connections)
	cfg := application.TunnelConfig{
		ID: "profile-1", ProfileID: "profile-1", Name: "self-check", Protocol: "local",
		ListenHost: "127.0.0.1", ListenPort: listenPort, TargetHost: echoHost, TargetPort: echoPort,
	}
	snapshot, err := service.Start(context.Background(), "h1", cfg)
	if err != nil || snapshot.State != "running" {
		t.Fatalf("start real tunnel = %+v, %v", snapshot, err)
	}
	for i := 0; i < 10; i++ {
		snapshots := service.Snapshots("h1")
		if len(snapshots) != 1 || snapshots[0].ID != cfg.ID || snapshots[0].State != "running" {
			t.Fatalf("refresh %d dropped the real tunnel: %+v", i, snapshots)
		}
	}

	conn, err := net.DialTimeout("tcp", listenAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("real local forward listener is not reachable: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte("real-forward")); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	buf := make([]byte, len("real-forward"))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "real-forward" {
		_ = conn.Close()
		t.Fatalf("forwarded payload = %q, %v", buf, err)
	}
	_ = conn.Close()

	if _, err := service.Start(context.Background(), "h1", cfg); err == nil {
		t.Fatal("duplicate start of the same tunnel configuration succeeded")
	}
	duplicateListener := cfg
	duplicateListener.ID = "profile-2"
	duplicateListener.ProfileID = "profile-2"
	if _, err := service.Start(context.Background(), "h1", duplicateListener); err == nil {
		t.Fatal("starting a second tunnel on the same listener address succeeded")
	}
	if snapshots := service.Snapshots("h1"); len(snapshots) != 1 || snapshots[0].ID != cfg.ID {
		t.Fatalf("duplicate start changed running tunnels: %+v", snapshots)
	}
	if err := service.StopTunnel("h1", cfg.ID); err != nil {
		t.Fatal(err)
	}
	if snapshots := service.Snapshots("h1"); len(snapshots) != 0 {
		t.Fatalf("snapshots after stop = %+v", snapshots)
	}
	released, err := net.Listen("tcp", listenAddr)
	if err != nil {
		t.Fatalf("stopping the tunnel did not release the listener: %v", err)
	}
	_ = released.Close()
}
