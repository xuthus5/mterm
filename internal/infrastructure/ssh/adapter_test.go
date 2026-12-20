package sshx

import (
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestAdapterCachesStableTransportIdentity(t *testing.T) {
	shell := newShellConn(&Conn{client: &ssh.Client{}})
	if shell.Transport() != shell.Transport() {
		t.Fatal("shell connection returned a different transport identity on repeated calls")
	}
	client := newClientConn(&Client{client: &ssh.Client{}})
	if client.Transport() != client.Transport() {
		t.Fatal("client connection returned a different transport identity on repeated calls")
	}
}
