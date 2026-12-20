package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/model"
)

type jumpTestServer struct {
	ln       net.Listener
	key      ssh.PublicKey
	config   *ssh.ServerConfig
	mu       sync.Mutex
	forwards int
	lastDest string
}

func newJumpTestServer(t *testing.T) *jumpTestServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if c.User() == "deploy" && string(pass) == "secret" {
			return nil, nil
		}
		return nil, errors.New("bad credentials")
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &jumpTestServer{ln: ln, key: signer.PublicKey(), config: cfg}
	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *jumpTestServer) serve() {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(nc)
	}
}

func (s *jumpTestServer) handle(nc net.Conn) {
	defer nc.Close()
	conn, chans, reqs, err := ssh.NewServerConn(nc, s.config)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "direct-tcpip" {
			_ = nch.Reject(ssh.UnknownChannelType, "direct-tcpip only")
			continue
		}
		go s.forward(nch)
	}
}

func (s *jumpTestServer) forward(nch ssh.NewChannel) {
	var p struct {
		DestAddr   string
		DestPort   uint32
		Origin     string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(nch.ExtraData(), &p); err != nil {
		_ = nch.Reject(ssh.ConnectionFailed, "bad payload")
		return
	}
	dest := net.JoinHostPort(p.DestAddr, portString(p.DestPort))
	upstream, err := net.DialTimeout("tcp", dest, time.Second)
	if err != nil {
		_ = nch.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nch.Accept()
	if err != nil {
		_ = upstream.Close()
		return
	}
	defer upstream.Close()
	defer ch.Close()
	go ssh.DiscardRequests(reqs)
	s.mu.Lock()
	s.forwards++
	s.lastDest = dest
	s.mu.Unlock()
	go func() { _, _ = io.Copy(upstream, ch); _ = upstream.Close() }()
	_, _ = io.Copy(ch, upstream)
}

func portString(p uint32) string {
	return fmtUint(uint64(p))
}

func fmtUint(v uint64) string {
	if v == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}

func TestProxyJumpBuildsRealTwoHopChain(t *testing.T) {
	target := newTestServer(t)
	jump := newJumpTestServer(t)
	targetPort := target.ln.Addr().(*net.TCPAddr).Port
	jumpPort := jump.ln.Addr().(*net.TCPAddr).Port
	keys := map[string]bool{string(target.key.Marshal()): true, string(jump.key.Marshal()): true}
	hostKey := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if !keys[string(key.Marshal())] {
			return errors.New("unexpected host key")
		}
		return nil
	}
	conn, err := Dial(context.Background(), DialOptions{
		Host: model.Host{Addr: "127.0.0.1", Port: targetPort, User: "deploy", Auth: model.AuthPassword,
			ProxyJump: "deploy@127.0.0.1:" + fmtUint(uint64(jumpPort))},
		Password: "secret", HostKey: hostKey, Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(buf[:n]), "READY") {
		t.Fatalf("output = %q", buf[:n])
	}
	jump.mu.Lock()
	forwards, dest := jump.forwards, jump.lastDest
	jump.mu.Unlock()
	if forwards != 1 || !strings.HasSuffix(dest, fmtUint(uint64(targetPort))) {
		t.Fatalf("forwards = %d dest = %q", forwards, dest)
	}
}

func TestProxyJumpReportsTargetDialStage(t *testing.T) {
	jump := newJumpTestServer(t)
	jumpPort := jump.ln.Addr().(*net.TCPAddr).Port
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	_ = closed.Close()
	_, err = Dial(context.Background(), DialOptions{
		Host: model.Host{Addr: "127.0.0.1", Port: closedPort, User: "deploy", Auth: model.AuthPassword,
			ProxyJump: "deploy@127.0.0.1:" + fmtUint(uint64(jumpPort))},
		Password: "secret", HostKey: ssh.InsecureIgnoreHostKey(), Timeout: 2 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "连接目标") {
		t.Fatalf("error = %v, want target-dial stage", err)
	}
}
