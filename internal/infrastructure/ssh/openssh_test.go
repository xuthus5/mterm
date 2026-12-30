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
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mterm/internal/domain/model"
	"mterm/internal/infrastructure/shellhistory"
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
	const historyToken = "e2e-token-0123456789abcdef"
	probe, err := DialClient(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: user, Auth: model.AuthKey},
		Identity: string(identity), HostKey: ssh.FixedHostKey(hostPub), Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial OpenSSH probe: %v\nsshd log:\n%s", err, logs.String())
	}
	historyEnabled := isBashLoginShell(probe.Client())
	_ = probe.Close()
	shellHistoryToken := ""
	if historyEnabled {
		shellHistoryToken = historyToken
	}
	conn, err := Dial(context.Background(), DialOptions{
		Host:     model.Host{Addr: "127.0.0.1", Port: port, User: user, Auth: model.AuthKey},
		Identity: string(identity), HostKey: ssh.FixedHostKey(hostPub), Timeout: 10 * time.Second,
		Cols: 80, Rows: 24, ShellHistoryToken: shellHistoryToken,
	})
	if err != nil {
		t.Fatalf("dial OpenSSH: %v\nsshd log:\n%s", err, logs.String())
	}
	defer conn.Close()
	if err := conn.Resize(100, 30); err != nil {
		t.Fatalf("resize: %v", err)
	}
	inputs := []string{"printf 'MTERM_E2E_OK\\n'\n"}
	if historyEnabled {
		inputs = []string{
			"# ignored comment\r",
			"/bin/ec\tMTERM_E2E_OK\r",
			"/bin/ec\tMTERM_SECOND_OK\r",
			"if true; then\r",
			"expr 20 + 22\r",
			"fi\r",
		}
	}
	prefix := string(shellhistory.MarkerPrefix(historyToken))
	shellDone := func(got string) bool {
		if !historyEnabled {
			return strings.Contains(got, "MTERM_E2E_OK")
		}
		return strings.Contains(got, "42") && len(extractBashCommands(got, prefix)) >= 3
	}
	output := make(chan string, 1)
	ready := make(chan struct{}, 1)
	go func() {
		var got strings.Builder
		buf := make([]byte, 4096)
		readySent := false
		for !shellDone(got.String()) {
			n, err := conn.Read(buf)
			if n > 0 {
				got.Write(buf[:n])
				if historyEnabled && !readySent && strings.Contains(got.String(), "\x1b[?2004h") {
					readySent = true
					ready <- struct{}{}
				}
			}
			if err != nil {
				output <- got.String()
				return
			}
		}
		output <- got.String()
	}()
	if historyEnabled {
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatalf("shell did not become ready; sshd log:\n%s", logs.String())
		}
	}
	for _, input := range inputs {
		if _, err := conn.Write([]byte(input)); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case got := <-output:
		if !shellDone(got) {
			t.Fatalf("shell output = %q; sshd log:\n%s", got, logs.String())
		}
		if historyEnabled {
			gotCommands := extractBashCommands(got, prefix)
			wantCommands := []string{
				"/bin/echo MTERM_E2E_OK",
				"/bin/echo MTERM_SECOND_OK",
				"if true; then\nexpr 20 + 22\nfi",
			}
			if !reflect.DeepEqual(gotCommands, wantCommands) {
				t.Fatalf("captured commands = %#v, want %#v; output=%q", gotCommands, wantCommands, got)
			}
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

func extractBashCommands(raw, prefix string) []string {
	var commands []string
	for offset := 0; ; {
		start := strings.Index(raw[offset:], prefix)
		if start < 0 {
			return commands
		}
		start += offset
		rest := raw[start+len(prefix):]
		end := strings.IndexByte(rest, '\a')
		if st := strings.Index(rest, "\x1b\\"); end < 0 || st >= 0 && st < end {
			end = st
		}
		if end < 0 {
			return commands
		}
		if command, ok := shellhistory.DecodeCommand(rest[:end]); ok {
			commands = append(commands, command)
		}
		offset = start + len(prefix) + end + 1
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
