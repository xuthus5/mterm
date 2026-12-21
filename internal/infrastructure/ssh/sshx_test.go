package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/model"
)

type testServer struct {
	ln            net.Listener
	config        *ssh.ServerConfig
	key           ssh.PublicKey
	user          string
	pass          string
	priv          ssh.Signer
	mu            sync.Mutex
	connections   map[net.Conn]struct{}
	cols          uint32
	rows          uint32
	term          string
	agentRequests int
	shells        int
	shellExitCode int
	execCommand   string
	execExitCode  int
	execHandler   func(ch ssh.Channel, command string, signals <-chan string) int
}

func newTestServer(t *testing.T) *testServer {
	return newAuthServer(t, "deploy", "secret")
}

func newAuthServer(t *testing.T, user, password string) *testServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == user && string(pass) == password {
				return nil, nil
			}
			return nil, io.EOF
		},
		KeyboardInteractiveCallback: func(c ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := challenge("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if c.User() == user && len(answers) == 1 && answers[0] == password {
				return nil, nil
			}
			return nil, io.EOF
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() != user {
				return nil, io.EOF
			}
			return nil, nil
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testServer{ln: ln, config: cfg, key: signer.PublicKey(), user: user, pass: password, priv: signer,
		connections: map[net.Conn]struct{}{}}
	go s.serve(t)
	t.Cleanup(func() { ln.Close() })
	return s
}

func (s *testServer) serve(t *testing.T) {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(t, nc)
	}
}

func (s *testServer) handle(t *testing.T, nc net.Conn) {
	defer nc.Close()
	s.mu.Lock()
	s.connections[nc] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.connections, nc)
		s.mu.Unlock()
	}()
	conn, chans, reqs, err := ssh.NewServerConn(nc, s.config)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for ch := range chans {
		if ch.ChannelType() != "session" {
			_ = ch.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		channel, requests, err := ch.Accept()
		if err != nil {
			continue
		}
		go s.session(channel, requests)
	}
}

func (s *testServer) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range reqs {
		switch req.Type {
		case "pty-req":
			var p struct {
				Term          string
				Cols, Rows    uint32
				Width, Height uint32
				Modes         string
			}
			if err := ssh.Unmarshal(req.Payload, &p); err == nil {
				s.mu.Lock()
				s.cols, s.rows, s.term = p.Cols, p.Rows, p.Term
				s.mu.Unlock()
			}
			_ = req.Reply(true, nil)
		case "auth-agent-req@openssh.com":
			s.mu.Lock()
			s.agentRequests++
			s.mu.Unlock()
			_ = req.Reply(true, nil)
		case "window-change":
			var p struct{ Cols, Rows, Width, Height uint32 }
			if err := ssh.Unmarshal(req.Payload, &p); err == nil {
				s.mu.Lock()
				s.cols, s.rows = p.Cols, p.Rows
				s.mu.Unlock()
			}
			_ = req.Reply(true, nil)
		case "shell":
			s.mu.Lock()
			s.shells++
			exitCode := s.shellExitCode
			s.mu.Unlock()
			_ = req.Reply(true, nil)
			_, _ = io.WriteString(ch, "READY\r\n")
			if exitCode != 0 {
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(exitCode)}))
				return
			}
			go func() {
				buf := make([]byte, 1024)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						_, _ = ch.Write([]byte("ECHO:" + string(buf[:n])))
					}
					if err != nil {
						return
					}
				}
			}()
		case "exec":
			var p struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &p)
			s.mu.Lock()
			s.execCommand = p.Command
			code := s.execExitCode
			handler := s.execHandler
			s.mu.Unlock()
			_ = req.Reply(true, nil)
			if handler != nil {
				signals := make(chan string, 4)
				done := make(chan int, 1)
				go func() { done <- handler(ch, p.Command, signals) }()
				for {
					select {
					case code := <-done:
						_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
						return
					case signalReq, ok := <-reqs:
						if !ok {
							return
						}
						if signalReq.Type != "signal" {
							_ = signalReq.Reply(false, nil)
							continue
						}
						var payload struct{ Signal string }
						_ = ssh.Unmarshal(signalReq.Payload, &payload)
						_ = signalReq.Reply(true, nil)
						select {
						case signals <- payload.Signal:
						default:
						}
					}
				}
			}
			_, _ = io.WriteString(ch, "OUT:"+p.Command+"\n")
			_, _ = io.WriteString(ch.Stderr(), "ERR:"+p.Command+"\n")
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func (s *testServer) size() (uint32, uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cols, s.rows
}

func (s *testServer) ptyType() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.term
}

func (s *testServer) closeConnections() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.connections))
	for nc := range s.connections {
		conns = append(conns, nc)
	}
	s.mu.Unlock()
	for _, nc := range conns {
		_ = nc.Close()
	}
}

func (s *testServer) agentRequestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agentRequests
}

func TestDialPasswordPTYAndResize(t *testing.T) {
	server := newTestServer(t)
	port := server.ln.Addr().(*net.TCPAddr).Port
	conn, err := Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword},
		Password: "secret",
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
		Cols:     80,
		Rows:     24,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := conn.Read(buf)
		got <- string(buf[:n])
	}()
	select {
	case v := <-got:
		if !strings.Contains(v, "READY") {
			t.Fatalf("first output = %q", v)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for shell output")
	}
	if _, err := conn.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, _ := conn.Read(buf)
	if !strings.Contains(string(buf[:n]), "ECHO:hi") {
		t.Fatalf("echo output = %q", buf[:n])
	}
	if err := conn.Resize(100, 40); err != nil {
		t.Fatal(err)
	}
	if got := server.ptyType(); got != "xterm-256color" {
		t.Fatalf("pty type = %q, want xterm-256color", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cols, rows := server.size()
		if cols == 100 && rows == 40 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	cols, rows := server.size()
	t.Fatalf("server size = %dx%d, want 100x40", cols, rows)
}

func TestDialKeyboardInteractive(t *testing.T) {
	server := newTestServer(t)
	port := server.ln.Addr().(*net.TCPAddr).Port
	prompts := 0
	conn, err := Dial(context.Background(), DialOptions{
		Host:    model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthKeyboardExec},
		HostKey: ssh.FixedHostKey(server.key),
		Timeout: 5 * time.Second,
		Prompt: func(kind, message string) (string, error) {
			prompts++
			if kind != "keyboard-interactive" && kind != "" {
				t.Fatalf("prompt kind = %q", kind)
			}
			return "secret", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if prompts == 0 {
		t.Fatal("keyboard-interactive prompt was not used")
	}
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(buf[:n]), "READY") {
		t.Fatalf("output = %q", buf[:n])
	}
}

func TestDialPrivateKey(t *testing.T) {
	server := newTestServer(t)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(block)
	port := server.ln.Addr().(*net.TCPAddr).Port
	conn, err := Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthKey},
		Identity: string(pemBytes),
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
		Cols:     90,
		Rows:     30,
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
}

func TestWrongPasswordFails(t *testing.T) {
	server := newTestServer(t)
	port := server.ln.Addr().(*net.TCPAddr).Port
	_, err := Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword},
		Password: "wrong",
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
	})
	if err == nil {
		t.Fatal("wrong password connected")
	}
	if !strings.Contains(err.Error(), "unable to authenticate") {
		t.Fatalf("error = %v", err)
	}
}

func TestMyGoTerminalShowsSSHOutput(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	server := newTestServer(t)
	port := server.ln.Addr().(*net.TCPAddr).Port
	conn, err := Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword},
		Password: "secret",
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
		Cols:     80,
		Rows:     24,
	})
	if err != nil {
		t.Fatal(err)
	}
	term, err := terminal.New(terminal.Options{Conn: conn, NoExitMessage: true})
	if err != nil {
		conn.Close()
		t.Fatal(err)
	}
	defer term.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(term.Text(), "READY") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("terminal text = %q", term.Text())
}

func TestDialCancelStopsHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			// Never speak SSH: Dial must return once its context ends.
			go func(c net.Conn) {
				_, _ = io.Copy(io.Discard, c)
				_ = c.Close()
			}(nc)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := Dial(ctx, DialOptions{
			Host:    model.Host{Addr: "127.0.0.1", Port: port, User: "deploy"},
			HostKey: ssh.FixedHostKey(signer.PublicKey()),
			Timeout: 10 * time.Second,
		})
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled handshake succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Dial did not stop after its context was canceled")
	}
}

func TestExitStatusAfterRemoteShellEnds(t *testing.T) {
	server := newTestServer(t)
	server.shellExitCode = 7
	port := server.ln.Addr().(*net.TCPAddr).Port
	conn, err := Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword},
		Password: "secret",
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 64)
	if _, err := conn.Read(buf); err != nil {
		t.Fatal(err)
	}
	select {
	case <-conn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("remote shell did not finish")
	}
	code, err := conn.ExitStatus()
	if code != 7 || err == nil {
		t.Fatalf("exit = %d, %v; want 7 and *ssh.ExitError", code, err)
	}
}

func TestRunCommandUsesNonInteractiveChannel(t *testing.T) {
	server := newTestServer(t)
	server.execExitCode = 7
	port := server.ln.Addr().(*net.TCPAddr).Port
	got, err := RunCommand(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthPassword},
		Password: "secret",
		HostKey:  ssh.FixedHostKey(server.key),
		Timeout:  5 * time.Second,
	}, "uname -a")
	if err != nil {
		t.Fatal(err)
	}
	if got.ExitCode != 7 || !strings.Contains(string(got.Stdout), "OUT:uname -a") || !strings.Contains(string(got.Stderr), "ERR:uname -a") {
		t.Fatalf("result = %+v", got)
	}
	server.mu.Lock()
	command := server.execCommand
	server.mu.Unlock()
	if command != "uname -a" {
		t.Fatalf("exec command = %q", command)
	}
}

func TestParseJump(t *testing.T) {
	user, addr, err := parseJump("root@[2001:db8::1]:2200")
	if err != nil || user != "root" || addr != "[2001:db8::1]:2200" {
		t.Fatalf("parseJump = %q, %q, %v", user, addr, err)
	}
	if _, _, err := parseJump("bad host"); err == nil {
		t.Fatal("space in ProxyJump accepted")
	}
}
