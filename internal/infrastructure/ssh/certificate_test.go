package sshx

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/model"
)

func newCertificateServer(t *testing.T, ca ssh.PublicKey) *testServer {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	checker := &ssh.CertChecker{IsUserAuthority: func(auth ssh.PublicKey) bool {
		return bytes.Equal(auth.Marshal(), ca.Marshal())
	}}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		cert, ok := key.(*ssh.Certificate)
		if !ok || c.User() != "deploy" {
			return nil, io.EOF
		}
		return checker.Authenticate(c, cert)
	}}
	cfg.AddHostKey(hostSigner)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &testServer{ln: ln, config: cfg, key: hostSigner.PublicKey(), user: "deploy",
		priv: hostSigner, connections: map[net.Conn]struct{}{}}
	go server.serve(t)
	t.Cleanup(func() { _ = ln.Close() })
	return server
}

func signedUserIdentity(t *testing.T, ca ssh.Signer, validBefore time.Time) (identity, certificate string) {
	t.Helper()
	_, userPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	userSigner, err := ssh.NewSignerFromKey(userPriv)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(userPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{
		Key:             userSigner.PublicKey(),
		CertType:        ssh.UserCert,
		ValidPrincipals: []string{"deploy"},
		ValidAfter:      uint64(time.Now().Add(-time.Minute).Unix()),
		ValidBefore:     uint64(validBefore.Unix()),
	}
	if err := cert.SignCert(rand.Reader, ca); err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block)), string(ssh.MarshalAuthorizedKey(cert))
}

func TestDialCertificate(t *testing.T) {
	_, caPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caSigner, err := ssh.NewSignerFromKey(caPriv)
	if err != nil {
		t.Fatal(err)
	}
	server := newCertificateServer(t, caSigner.PublicKey())
	identity, certificate := signedUserIdentity(t, caSigner, time.Now().Add(time.Hour))
	port := server.ln.Addr().(*net.TCPAddr).Port
	conn, err := Dial(context.Background(), DialOptions{
		Host:        model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthKey},
		Identity:    identity,
		Certificate: certificate,
		HostKey:     ssh.FixedHostKey(server.key),
		Timeout:     5 * time.Second,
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

func TestDialCertificateRejectsExpiredOrMismatchedCert(t *testing.T) {
	_, caPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caSigner, err := ssh.NewSignerFromKey(caPriv)
	if err != nil {
		t.Fatal(err)
	}
	server := newCertificateServer(t, caSigner.PublicKey())
	port := server.ln.Addr().(*net.TCPAddr).Port
	expiredIdentity, expiredCertificate := signedUserIdentity(t, caSigner, time.Now().Add(-time.Minute))
	_, err = Dial(context.Background(), DialOptions{
		Host:        model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthKey},
		Identity:    expiredIdentity,
		Certificate: expiredCertificate,
		HostKey:     ssh.FixedHostKey(server.key),
		Timeout:     5 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Fatalf("expired certificate error = %v", err)
	}

	otherIdentity, _ := signedUserIdentity(t, caSigner, time.Now().Add(time.Hour))
	_, otherCertificate := signedUserIdentity(t, caSigner, time.Now().Add(time.Hour))
	_, err = Dial(context.Background(), DialOptions{
		Host:        model.Host{Addr: "127.0.0.1", Port: port, User: "deploy", Auth: model.AuthKey},
		Identity:    otherIdentity,
		Certificate: otherCertificate,
		HostKey:     ssh.FixedHostKey(server.key),
		Timeout:     5 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "证书与私钥不匹配") {
		t.Fatalf("mismatched certificate error = %v", err)
	}
}
