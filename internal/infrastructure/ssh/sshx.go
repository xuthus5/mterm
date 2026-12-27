// Package sshx dials a host over SSH and turns the remote PTY into the
// byte stream a MyGo terminal shows. It does not parse terminal output:
// the terminal's libghostty-vt does that.
package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"mterm/internal/domain/model"
	"mterm/internal/infrastructure/shellhistory"
)

// Prompt asks the user for a secret, such as a password.
type Prompt func(kind, message string) (string, error)

// DialOptions is everything needed to open one shell.
type DialOptions struct {
	Host              model.Host
	Password          string
	Passphrase        string
	Identity          string
	Certificate       string
	HostKey           ssh.HostKeyCallback
	Prompt            Prompt
	Agent             bool
	AgentForwarding   bool
	Timeout           time.Duration
	Keepalive         time.Duration
	KeepaliveFails    int
	Cols, Rows        int
	ShellHistoryToken string
}

// Conn is an SSH shell session as an io.ReadWriteCloser that can resize
// the remote PTY. terminal.Options.Conn takes it directly.
type Conn struct {
	client  *ssh.Client
	jump    *ssh.Client
	session *ssh.Session
	stdin   io.WriteCloser
	stdout  *io.PipeReader
	pipe    *io.PipeWriter

	closeOnce sync.Once
	closed    chan struct{}
	done      chan struct{}

	exitMu   sync.Mutex
	exitCode int
	exitErr  error
	waitOnce sync.Once

	agentConn net.Conn
	agent     agent.Agent

	mu     sync.Mutex
	cols   int
	rows   int
	lastAt time.Time
}

// Dial opens an SSH connection, authenticates, requests a PTY and starts
// the remote shell.
func Dial(ctx context.Context, o DialOptions) (*Conn, error) {
	if o.Host.Addr == "" {
		return nil, errors.New("主机地址为空")
	}
	if o.HostKey == nil {
		return nil, errors.New("缺少主机密钥校验")
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	if o.Cols <= 0 {
		o.Cols = 80
	}
	if o.Rows <= 0 {
		o.Rows = 24
	}
	if o.KeepaliveFails <= 0 {
		o.KeepaliveFails = 1
	}
	client, jump, agentConn, ag, err := dialClient(ctx, o)
	if err != nil {
		return nil, err
	}
	bashHistory := o.Host.Startup == "" && shellhistory.ValidToken(o.ShellHistoryToken) && isBashLoginShell(client)
	session, err := client.NewSession()
	if err != nil {
		client.Close()
		if jump != nil {
			jump.Close()
		}
		if agentConn != nil {
			agentConn.Close()
		}
		return nil, fmt.Errorf("打开 SSH 会话: %w", err)
	}
	if o.AgentForwarding && ag != nil {
		if err := agent.RequestAgentForwarding(session); err != nil {
			session.Close()
			client.Close()
			if jump != nil {
				jump.Close()
			}
			if agentConn != nil {
				agentConn.Close()
			}
			return nil, fmt.Errorf("请求 agent forwarding: %w", err)
		}
	}
	if err := session.RequestPty("xterm-256color", o.Rows, o.Cols, ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}); err != nil {
		session.Close()
		client.Close()
		if jump != nil {
			jump.Close()
		}
		if agentConn != nil {
			agentConn.Close()
		}
		return nil, fmt.Errorf("请求远端 PTY: %w", err)
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		session.Close()
		client.Close()
		if jump != nil {
			jump.Close()
		}
		if agentConn != nil {
			agentConn.Close()
		}
		return nil, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		session.Close()
		client.Close()
		if jump != nil {
			jump.Close()
		}
		if agentConn != nil {
			agentConn.Close()
		}
		return nil, err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		session.Close()
		client.Close()
		if jump != nil {
			jump.Close()
		}
		if agentConn != nil {
			agentConn.Close()
		}
		return nil, err
	}
	if o.Host.Startup != "" {
		if err := session.Start(o.Host.Startup); err != nil {
			session.Close()
			client.Close()
			if jump != nil {
				jump.Close()
			}
			if agentConn != nil {
				agentConn.Close()
			}
			return nil, fmt.Errorf("执行启动命令: %w", err)
		}
	} else if bashHistory {
		if err := session.Start(shellhistory.BashBootstrap(o.ShellHistoryToken)); err != nil {
			session.Close()
			client.Close()
			if jump != nil {
				jump.Close()
			}
			if agentConn != nil {
				agentConn.Close()
			}
			return nil, fmt.Errorf("启动远端 shell: %w", err)
		}
	} else if err := session.Shell(); err != nil {
		session.Close()
		client.Close()
		if jump != nil {
			jump.Close()
		}
		if agentConn != nil {
			agentConn.Close()
		}
		return nil, fmt.Errorf("启动远端 shell: %w", err)
	}
	pr, pw := io.Pipe()
	merged := &mergeWriter{w: pw}
	go func() {
		_, _ = io.Copy(merged, stdout)
		merged.done()
	}()
	go func() {
		_, _ = io.Copy(merged, stderr)
		merged.done()
	}()
	conn := &Conn{
		client:    client,
		jump:      jump,
		session:   session,
		stdin:     stdin,
		stdout:    pr,
		pipe:      pw,
		closed:    make(chan struct{}),
		done:      make(chan struct{}),
		cols:      o.Cols,
		rows:      o.Rows,
		agentConn: agentConn,
		agent:     ag,
	}
	// Wait owns the real remote exit status. The terminal ends when the
	// merged output closes; Done lets the application distinguish a user
	// close from a remote exit and show the code exactly once.
	go conn.wait()
	if o.Keepalive > 0 {
		go conn.keepalive(o.Keepalive, o.KeepaliveFails)
	}
	return conn, nil
}

func isBashLoginShell(client *ssh.Client) bool {
	if client == nil {
		return false
	}
	probe, err := client.NewSession()
	if err != nil {
		return false
	}
	out, err := probe.Output("echo $SHELL")
	_ = probe.Close()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		path := strings.TrimSpace(line)
		if strings.HasPrefix(path, "/") && path != "" {
			if filepath.Base(path) == "bash" {
				return true
			}
		}
	}
	return false
}

// Client is an authenticated SSH transport without a shell session. It is
// used for bulk subsystems that must not share the interactive channel's
// window or terminal exit lifecycle.
type Client struct {
	client    *ssh.Client
	jump      *ssh.Client
	agentConn net.Conn
	closeOnce sync.Once
	closed    chan struct{}
}

// DialClient establishes an independent authenticated SSH transport. It does
// not request a PTY or start a remote shell.
func DialClient(ctx context.Context, o DialOptions) (*Client, error) {
	if o.Host.Addr == "" {
		return nil, errors.New("主机地址为空")
	}
	if o.HostKey == nil {
		return nil, errors.New("缺少主机密钥校验")
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	if o.KeepaliveFails <= 0 {
		o.KeepaliveFails = 1
	}
	client, jump, agentConn, _, err := dialClient(ctx, o)
	if err != nil {
		return nil, err
	}
	out := &Client{client: client, jump: jump, agentConn: agentConn, closed: make(chan struct{})}
	if o.Keepalive > 0 {
		go out.keepalive(o.Keepalive, o.KeepaliveFails)
	}
	return out, nil
}

// Client returns the underlying transport. The caller must not close it.
func (c *Client) Client() *ssh.Client { return c.client }

// Close tears down the independent transport once.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	var err error
	c.closeOnce.Do(func() {
		close(c.closed)
		if c.client != nil {
			if e := c.client.Close(); e != nil && !errors.Is(e, io.EOF) {
				err = e
			}
		}
		if c.jump != nil {
			_ = c.jump.Close()
		}
		if c.agentConn != nil {
			_ = c.agentConn.Close()
		}
	})
	return err
}

func (c *Client) keepalive(every time.Duration, fails int) {
	t := time.NewTicker(every)
	defer t.Stop()
	consecutive := 0
	for {
		select {
		case <-c.closed:
			return
		case <-t.C:
			if _, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				consecutive++
				if consecutive >= fails {
					_ = c.Close()
					return
				}
				continue
			}
			consecutive = 0
		}
	}
}

// dialClient opens the target directly or through ProxyJump. Auth values
// are reused for the jump host unless it has no explicit user and the
// target's credentials do not authenticate it.
func dialClient(ctx context.Context, o DialOptions) (*ssh.Client, *ssh.Client, net.Conn, agent.Agent, error) {
	port := o.Host.Port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(o.Host.Addr, strconv.Itoa(port))
	if jumpSpec := strings.TrimSpace(o.Host.ProxyJump); jumpSpec != "" {
		ju, jaddr, err := parseJump(jumpSpec)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		jumpHost := o.Host
		jumpHost.Addr, jumpHost.Port = hostPort(jaddr)
		if ju != "" {
			jumpHost.User = ju
		}
		jumpHost.ProxyJump = ""
		jc, _, jumpAC, jumpAgent, err := dialOne(ctx, jumpHost, o)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("跳板机 %s: %w", jaddr, err)
		}
		_ = jumpAgent
		dialCtx, cancelDial := context.WithTimeout(ctx, o.Timeout)
		nc, err := jc.DialContext(dialCtx, "tcp", addr)
		cancelDial()
		if err != nil {
			jc.Close()
			if jumpAC != nil {
				_ = jumpAC.Close()
			}
			return nil, nil, nil, nil, fmt.Errorf("连接目标 %s: %w", addr, err)
		}
		_ = nc.SetDeadline(time.Now().Add(o.Timeout))
		cfg, ac, ag, err := clientConfig(o)
		if err != nil {
			nc.Close()
			jc.Close()
			if jumpAC != nil {
				_ = jumpAC.Close()
			}
			return nil, nil, nil, nil, err
		}
		cfg.HostKeyCallback = withHostKeyPromptDeadline(nc, o.HostKey, o.Timeout)
		if jumpAC != nil {
			_ = jumpAC.Close()
		}
		c, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
		if err != nil {
			nc.Close()
			jc.Close()
			if ac != nil {
				ac.Close()
			}
			return nil, nil, nil, nil, fmt.Errorf("SSH 握手 %s: %w", addr, err)
		}
		_ = nc.SetDeadline(time.Time{})
		return ssh.NewClient(c, chans, reqs), jc, ac, ag, nil
	}
	client, ac, ag, err := dialDirect(ctx, addr, o)
	return client, nil, ac, ag, err
}

func dialDirect(ctx context.Context, addr string, o DialOptions) (*ssh.Client, net.Conn, agent.Agent, error) {
	dialer := net.Dialer{Timeout: o.Timeout}
	nc, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("连接 %s: %w", addr, err)
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = nc.Close() })
	defer stopCancel()
	_ = nc.SetDeadline(time.Now().Add(o.Timeout))
	cfg, ac, ag, err := clientConfig(o)
	if err != nil {
		nc.Close()
		if ac != nil {
			ac.Close()
		}
		return nil, nil, nil, err
	}
	cfg.HostKeyCallback = withHostKeyPromptDeadline(nc, o.HostKey, o.Timeout)
	c, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		if ac != nil {
			ac.Close()
		}
		return nil, nil, nil, fmt.Errorf("SSH 握手: %w", err)
	}
	_ = nc.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), ac, ag, nil
}

func dialOne(ctx context.Context, host model.Host, o DialOptions) (*ssh.Client, net.Conn, net.Conn, agent.Agent, error) {
	port := host.Port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(host.Addr, strconv.Itoa(port))
	nc, err := (&net.Dialer{Timeout: o.Timeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	_ = nc.SetDeadline(time.Now().Add(o.Timeout))
	cfg, ac, ag, err := clientConfigFor(host, o)
	if err != nil {
		nc.Close()
		return nil, nil, nil, nil, err
	}
	cfg.HostKeyCallback = withHostKeyPromptDeadline(nc, o.HostKey, o.Timeout)
	c, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		if ac != nil {
			ac.Close()
		}
		return nil, nil, nil, nil, err
	}
	_ = nc.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nc, ac, ag, nil
}

const hostKeyPromptGrace = 2*time.Minute + 30*time.Second

// withHostKeyPromptDeadline gives interactive host-key confirmation its own
// bounded window instead of consuming the TCP connect timeout. Once the
// callback returns, the remaining handshake/auth gets a fresh connect timeout.
func withHostKeyPromptDeadline(nc net.Conn, callback ssh.HostKeyCallback, timeout time.Duration) ssh.HostKeyCallback {
	if nc == nil || callback == nil {
		return callback
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		_ = nc.SetDeadline(time.Now().Add(hostKeyPromptGrace))
		err := callback(hostname, remote, key)
		_ = nc.SetDeadline(time.Now().Add(timeout))
		return err
	}
}

func clientConfig(o DialOptions) (*ssh.ClientConfig, net.Conn, agent.Agent, error) {
	return clientConfigFor(o.Host, o)
}

func clientConfigFor(host model.Host, o DialOptions) (*ssh.ClientConfig, net.Conn, agent.Agent, error) {
	cfg := &ssh.ClientConfig{User: host.User, HostKeyCallback: o.HostKey, Timeout: o.Timeout}
	methods, ac, ag, err := authMethods(o)
	if err != nil {
		return nil, nil, nil, err
	}
	cfg.Auth = methods
	if len(cfg.Auth) == 0 {
		return nil, ac, ag, errors.New("没有可用的认证方式")
	}
	return cfg, ac, ag, nil
}

func parseJump(spec string) (string, string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.ContainsAny(spec, " \t\r\n") {
		return "", "", errors.New("ProxyJump 格式无效")
	}
	user := ""
	host := spec
	if i := strings.LastIndex(spec, "@"); i >= 0 {
		user, host = spec[:i], spec[i+1:]
	}
	if host == "" || strings.Contains(host, "//") {
		return "", "", errors.New("ProxyJump 主机为空")
	}
	if !strings.Contains(host, ":") {
		host = net.JoinHostPort(host, "22")
	} else if _, _, err := net.SplitHostPort(host); err != nil {
		// A bare IPv6 address has multiple colons but no port.
		if net.ParseIP(host) != nil {
			host = net.JoinHostPort(host, "22")
		} else {
			return "", "", fmt.Errorf("ProxyJump 地址无效: %w", err)
		}
	}
	return user, host, nil
}

// ValidateProxyJump checks a ProxyJump specification without connecting.
// It accepts the same user@host[:port] form as Dial and rejects control
// characters and whitespace, which OpenSSH would split into extra options.
func ValidateProxyJump(spec string) error {
	_, _, err := parseJump(spec)
	return err
}

func hostPort(addr string) (string, int) {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, 22
	}
	n, _ := strconv.Atoi(p)
	if n <= 0 {
		n = 22
	}
	return h, n
}

func authMethods(o DialOptions) ([]ssh.AuthMethod, net.Conn, agent.Agent, error) {
	var methods []ssh.AuthMethod
	var agentConn net.Conn
	var ag agent.Agent
	if (o.Host.Auth == model.AuthAgent || o.Host.Auth == "") && o.Agent {
		if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
			if nc, err := net.Dial("unix", sock); err == nil {
				ag = agent.NewClient(nc)
				agentConn = nc
				methods = append(methods, ssh.PublicKeysCallback(ag.Signers))
			}
		}
	}
	if o.Identity != "" {
		signer, err := parseIdentitySigner(o.Identity, o.Passphrase)
		if err != nil {
			var missing *ssh.PassphraseMissingError
			if !errors.As(err, &missing) {
				if agentConn != nil {
					agentConn.Close()
				}
				return nil, nil, nil, fmt.Errorf("解析私钥: %w", err)
			}
			if o.Prompt == nil {
				if agentConn != nil {
					agentConn.Close()
				}
				return nil, nil, nil, errors.New("私钥需要口令，但没有可用的口令输入")
			}
			pass, perr := o.Prompt("passphrase", "输入私钥口令")
			if perr != nil {
				if agentConn != nil {
					agentConn.Close()
				}
				return nil, nil, nil, perr
			}
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(o.Identity), []byte(pass))
			if err != nil {
				if agentConn != nil {
					agentConn.Close()
				}
				return nil, nil, nil, fmt.Errorf("解析私钥: %w", err)
			}
		}
		if o.Certificate != "" {
			cert, err := parseCertificate([]byte(o.Certificate))
			if err != nil {
				if agentConn != nil {
					agentConn.Close()
				}
				return nil, nil, nil, err
			}
			signer, err = ssh.NewCertSigner(cert, signer)
			if err != nil {
				if agentConn != nil {
					agentConn.Close()
				}
				return nil, nil, nil, fmt.Errorf("证书与私钥不匹配: %w", err)
			}
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if o.Password != "" {
		methods = append(methods, ssh.Password(o.Password))
	}
	if o.Prompt != nil {
		methods = append(methods, ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i, q := range questions {
				v, err := o.Prompt(name, q)
				if err != nil {
					return nil, err
				}
				answers[i] = v
			}
			return answers, nil
		}))
	}
	return methods, agentConn, ag, nil
}

func parseIdentitySigner(identity, passphrase string) (ssh.Signer, error) {
	if passphrase != "" {
		return ssh.ParsePrivateKeyWithPassphrase([]byte(identity), []byte(passphrase))
	}
	return ssh.ParsePrivateKey([]byte(identity))
}

func parseCertificate(data []byte) (*ssh.Certificate, error) {
	pub, _, _, rest, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return nil, fmt.Errorf("解析 SSH 证书: %w", err)
	}
	if strings.TrimSpace(string(rest)) != "" {
		return nil, errors.New("解析 SSH 证书: 证书文件包含多余内容")
	}
	cert, ok := pub.(*ssh.Certificate)
	if !ok {
		return nil, errors.New("解析 SSH 证书: 文件不是 OpenSSH 证书")
	}
	return cert, nil
}

// Read reads the remote output.
func (c *Conn) Read(p []byte) (int, error) { return c.stdout.Read(p) }

// Write writes the user's input to the remote shell.
func (c *Conn) Write(p []byte) (int, error) { return c.stdin.Write(p) }

// Resize tells the remote PTY the terminal's new size.
func (c *Conn) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	c.mu.Lock()
	if cols == c.cols && rows == c.rows {
		c.mu.Unlock()
		return nil
	}
	c.cols, c.rows = cols, rows
	c.mu.Unlock()
	return c.session.WindowChange(rows, cols)
}

// Wait waits for the remote session to finish. It is safe to call more
// than once.
func (c *Conn) Wait() error {
	c.waitOnce.Do(func() {
		err := c.session.Wait()
		c.exitMu.Lock()
		c.exitErr = err
		c.exitCode = exitCode(err)
		c.exitMu.Unlock()
		close(c.done)
	})
	<-c.done
	c.exitMu.Lock()
	defer c.exitMu.Unlock()
	return c.exitErr
}

// Done is closed once the remote session has ended.
func (c *Conn) Done() <-chan struct{} { return c.done }

// ExitStatus returns the remote exit code and a diagnostic error. A
// missing status from the server is reported, not silently mapped to 0.
func (c *Conn) ExitStatus() (int, error) {
	<-c.done
	c.exitMu.Lock()
	defer c.exitMu.Unlock()
	return c.exitCode, c.exitErr
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return ee.ExitStatus()
	}
	var em *ssh.ExitMissingError
	if errors.As(err, &em) {
		return -1
	}
	return -1
}

func (c *Conn) wait() {
	_ = c.Wait()
}

// Client returns the underlying SSH client for subsystems and forwards.
// The caller must not close it; Conn.Close owns it.
func (c *Conn) Client() *ssh.Client { return c.client }

// Close ends the shell, the SSH session and the TCP connection once.
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.closed)
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		if c.pipe != nil {
			_ = c.pipe.Close()
		}
		if c.stdout != nil {
			_ = c.stdout.Close()
		}
		if c.session != nil {
			if e := c.session.Close(); e != nil && !errors.Is(e, io.EOF) {
				err = e
			}
		}
		if c.client != nil {
			if e := c.client.Close(); e != nil && err == nil {
				err = e
			}
		}
		if c.jump != nil {
			_ = c.jump.Close()
		}
		if c.agentConn != nil {
			_ = c.agentConn.Close()
		}
	})
	return err
}

type mergeWriter struct {
	mu   sync.Mutex
	w    *io.PipeWriter
	left int
}

func (m *mergeWriter) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.w.Write(p)
}

func (m *mergeWriter) done() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.left++
	if m.left >= 2 {
		_ = m.w.Close()
	}
}

func (c *Conn) keepalive(every time.Duration, fails int) {
	t := time.NewTicker(every)
	defer t.Stop()
	consecutive := 0
	for {
		select {
		case <-c.closed:
			return
		case <-t.C:
			if _, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				consecutive++
				if consecutive >= fails {
					c.exitMu.Lock()
					if c.exitErr == nil {
						c.exitErr = fmt.Errorf("keepalive 连续失败 %d 次: %w", consecutive, err)
					}
					c.exitMu.Unlock()
					_ = c.Close()
					return
				}
				continue
			}
			consecutive = 0
		}
	}
}

// CommandResult is the result of a non-interactive remote command.
type CommandResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
	Err      error
}

// RunCommand opens a separate non-interactive channel on a new SSH
// connection. It never reuses the interactive terminal's channel.
func RunCommand(ctx context.Context, o DialOptions, command string) (CommandResult, error) {
	client, jump, ac, _, err := dialClient(ctx, o)
	if err != nil {
		return CommandResult{}, err
	}
	defer client.Close()
	if jump != nil {
		defer jump.Close()
	}
	if ac != nil {
		defer ac.Close()
	}
	session, err := client.NewSession()
	if err != nil {
		return CommandResult{}, err
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	select {
	case err := <-done:
		code := exitCode(err)
		if err != nil {
			var ee *ssh.ExitError
			var em *ssh.ExitMissingError
			if !errors.As(err, &ee) && !errors.As(err, &em) {
				return CommandResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: code, Err: err}, err
			}
		}
		return CommandResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: code}, nil
	case <-ctx.Done():
		_ = session.Signal(ssh.SIGTERM)
		_ = session.Close()
		<-done
		return CommandResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: -1, Err: ctx.Err()}, ctx.Err()
	}
}
