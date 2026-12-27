package sshx

import (
	"context"
	"errors"
	"net"

	"golang.org/x/crypto/ssh"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

// Transport exposes the authenticated SSH transport behind the application's
// opaque SSHTransport port while remaining usable by infrastructure adapters.
type Transport struct {
	client  *ssh.Client
	closeFn func() error
}

func (t *Transport) RawClient() *ssh.Client { return t.client }

func (t *Transport) Close() error {
	if t == nil || t.closeFn == nil {
		return nil
	}
	return t.closeFn()
}

type shellConn struct {
	*Conn
	transport application.SSHTransport
}

func (c shellConn) Transport() application.SSHTransport {
	return c.transport
}

type clientConn struct {
	inner     *Client
	transport application.SSHTransport
}

func (c clientConn) Transport() application.SSHTransport {
	return c.transport
}

func (c clientConn) Close() error { return c.inner.Close() }

func newShellConn(conn *Conn) shellConn {
	return shellConn{
		Conn:      conn,
		transport: &Transport{client: conn.Client(), closeFn: conn.Close},
	}
}

func newClientConn(client *Client) clientConn {
	return clientConn{
		inner:     client,
		transport: &Transport{client: client.Client(), closeFn: client.Close},
	}
}

// Adapter implements application.SSHPort over the concrete SSH client.
type Adapter struct{}

var _ application.SSHPort = Adapter{}
var _ application.RemoteExecPort = Adapter{}

func NewAdapter() Adapter { return Adapter{} }

func (Adapter) Dial(ctx context.Context, req application.SSHRequest) (application.SSHConn, error) {
	conn, err := Dial(ctx, dialOptions(ctx, req))
	if err != nil {
		return nil, err
	}
	return newShellConn(conn), nil
}

func (Adapter) DialClient(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
	client, err := DialClient(ctx, dialOptions(ctx, req))
	if err != nil {
		return nil, err
	}
	return newClientConn(client), nil
}

// Exec runs one bounded non-interactive command on an existing authenticated
// transport. It never requests a PTY and never reuses an interactive shell
// channel.
func (Adapter) Exec(ctx context.Context, transport application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
	raw, ok := transport.(interface{ RawClient() *ssh.Client })
	if !ok || raw.RawClient() == nil {
		return application.RemoteExecOutput{}, errors.New("缺少 SSH 传输通道")
	}
	return execOnClient(ctx, raw.RawClient(), req)
}

func dialOptions(ctx context.Context, req application.SSHRequest) DialOptions {
	var prompt Prompt
	if req.Prompt != nil {
		prompt = func(kind, message string) (string, error) { return req.Prompt(kind, message) }
	}
	return DialOptions{
		Host:              req.Host,
		Password:          req.Password,
		Passphrase:        req.Passphrase,
		Identity:          req.Identity,
		Certificate:       req.Certificate,
		HostKey:           hostKeyCallback(ctx, req.HostKey),
		Prompt:            prompt,
		Agent:             req.Agent,
		AgentForwarding:   req.AgentForwarding,
		Timeout:           req.Timeout,
		Keepalive:         req.Keepalive,
		KeepaliveFails:    req.KeepaliveFails,
		Cols:              req.Cols,
		Rows:              req.Rows,
		ShellHistoryToken: req.ShellHistoryToken,
	}
}

func hostKeyCallback(ctx context.Context, verifier application.HostKeyVerifier) ssh.HostKeyCallback {
	return func(hostname string, _ net.Addr, key ssh.PublicKey) error {
		if verifier == nil {
			return errors.New("缺少主机密钥校验")
		}
		return verifier.Verify(ctx, hostname, model.HostKeyMaterial{
			Type:        key.Type(),
			Fingerprint: ssh.FingerprintSHA256(key),
			Raw:         append([]byte(nil), key.Marshal()...),
		})
	}
}

// HostKeyCallback exposes the host-key adapter for infrastructure clients
// that still dial directly (for example dedicated SFTP transports).
func HostKeyCallback(ctx context.Context, verifier application.HostKeyVerifier) ssh.HostKeyCallback {
	return hostKeyCallback(ctx, verifier)
}
