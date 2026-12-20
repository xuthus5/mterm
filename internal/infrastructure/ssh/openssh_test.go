package sshx

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	osuser "os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/model"
)

func TestOpenSSHEndToEndShellResizeAndClose(t *testing.T) {
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		t.Skip("sshd not installed; real OpenSSH fixture skipped")
	}
	sshKeygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen not installed; real OpenSSH fixture skipped")
	}
	dir := t.TempDir()
	hostKey := filepath.Join(dir, "host_ed25519")
	userKey := filepath.Join(dir, "user_ed25519")
	for _, pair := range []struct {
		path    string
		comment string
	}{{hostKey, "mterm-test-host"}, {userKey, "mterm-test-user"}} {
		cmd := exec.Command(sshKeygen, "-q", "-t", "ed25519", "-N", "", "-C", pair.comment, "-f", pair.path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v: %s", err, out)
		}
	}
	authKeys := filepath.Join(dir, "authorized_keys")
	pub, err := os.ReadFile(userKey + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authKeys, pub, 0o600); err != nil {
		t.Fatal(err)
	}
	port := freeLoopbackPort(t)
	configPath := filepath.Join(dir, "sshd_config")
	config := fmt.Sprintf(`Port %d
ListenAddress 127.0.0.1
HostKey %s
PidFile %s
AuthorizedKeysFile %s
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
PermitRootLogin no
StrictModes no
UsePAM no
PrintMotd no
LogLevel ERROR
Subsystem sftp internal-sftp
`, port, hostKey, filepath.Join(dir, "sshd.pid"), authKeys)
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sshd, "-D", "-e", "-f", configPath)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sshd: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	waitOpenSSH(t, port, &logs)

	hostBytes, err := os.ReadFile(hostKey + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	hostPub, _, _, _, err := ssh.ParseAuthorizedKey(hostBytes)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := os.ReadFile(userKey)
	if err != nil {
		t.Fatal(err)
	}
	user := os.Getenv("USER")
	if user == "" {
		if current, err := osuser.Current(); err == nil {
			user = current.Username
		}
	}
	if user == "" {
		t.Skip("cannot determine current user for OpenSSH fixture")
	}
	conn, err := Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: user, Auth: model.AuthKey},
		Identity: string(identity), HostKey: ssh.FixedHostKey(hostPub), Timeout: 10 * time.Second,
		Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("dial OpenSSH: %v\nsshd log:\n%s", err, logs.String())
	}
	defer conn.Close()
	if err := conn.Resize(100, 30); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if _, err := conn.Write([]byte("printf 'MTERM_E2E_OK\\n'\n")); err != nil {
		t.Fatal(err)
	}
	output := make(chan string, 1)
	go func() {
		var got strings.Builder
		buf := make([]byte, 4096)
		for !strings.Contains(got.String(), "MTERM_E2E_OK") {
			n, err := conn.Read(buf)
			if n > 0 {
				got.Write(buf[:n])
			}
			if err != nil {
				output <- got.String()
				return
			}
		}
		output <- got.String()
	}()
	select {
	case got := <-output:
		if !strings.Contains(got, "MTERM_E2E_OK") {
			t.Fatalf("shell output = %q; sshd log:\n%s", got, logs.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("shell did not produce output; sshd log:\n%s", logs.String())
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-conn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("session did not finish after close")
	}
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func waitOpenSSH(t *testing.T, port int, logs *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)), 100*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("sshd did not listen: %s", logs.String())
}
