package hostkey

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func testKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer.PublicKey()
}

func TestUnknownKeyNeedsConfirmationAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	key := testKey(t)
	asked := 0
	c := New(path, func(host string, got ssh.PublicKey, known []ssh.PublicKey) (bool, error) {
		asked++
		if got.Type() != key.Type() {
			t.Fatalf("key type = %s", got.Type())
		}
		return true, nil
	})
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	if err := c.Callback("127.0.0.1:2222", addr, key); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("asked = %d, want 1", asked)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	// The same key now verifies without asking again.
	if err := c.Callback("127.0.0.1:2222", addr, key); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("asked = %d after known key, want 1", asked)
	}
}

func TestCompatibilityKnownHostsIsReadOnlyAndTrusted(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "known_hosts")
	compatibility := filepath.Join(dir, "system-known_hosts")
	key := testKey(t)
	if err := os.WriteFile(compatibility, []byte(knownhosts.Line([]string{"[127.0.0.1]:2222"}, key)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewCompatible(primary, []string{compatibility}, func(string, ssh.PublicKey, []ssh.PublicKey) (bool, error) {
		t.Fatal("compatible known host asked for confirmation")
		return false, nil
	})
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	if err := c.Callback("127.0.0.1:2222", addr, key); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(primary)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != "" {
		t.Fatalf("compatible key was copied into primary known_hosts: %q", string(b))
	}
	info, err := os.Stat(compatibility)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("compatibility file mode changed to %o", info.Mode().Perm())
	}
}

func TestPrimaryAndCompatibilityRecordsAreCombined(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "known_hosts")
	compatibility := filepath.Join(dir, "system-known_hosts")
	primaryKey := testKey(t)
	otherKey := testKey(t)
	if err := os.WriteFile(primary, []byte(knownhosts.Line([]string{"[127.0.0.1]:2222"}, primaryKey)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(compatibility, []byte(knownhosts.Line([]string{"[127.0.0.1]:2222"}, otherKey)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewCompatible(primary, []string{compatibility}, func(string, ssh.PublicKey, []ssh.PublicKey) (bool, error) {
		t.Fatal("primary key asked for confirmation")
		return false, nil
	})
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	for _, key := range []ssh.PublicKey{primaryKey, otherKey} {
		if err := c.Callback("127.0.0.1:2222", addr, key); err != nil {
			t.Fatalf("known key was rejected: %v", err)
		}
	}
}

func TestCompatibilityMismatchBlocksUnknownPrimaryHost(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "known_hosts")
	compatibility := filepath.Join(dir, "system-known_hosts")
	knownKey := testKey(t)
	currentKey := testKey(t)
	if err := os.WriteFile(compatibility, []byte(knownhosts.Line([]string{"[127.0.0.1]:2222"}, knownKey)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewCompatible(primary, []string{compatibility}, func(string, ssh.PublicKey, []ssh.PublicKey) (bool, error) {
		t.Fatal("changed compatible key asked for confirmation")
		return false, nil
	})
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	if err := c.Callback("127.0.0.1:2222", addr, currentKey); err == nil || !strings.Contains(err.Error(), "主机密钥已变化") {
		t.Fatalf("compatibility mismatch error = %v", err)
	}
}

func TestAcceptedCompatibilityUnknownIsWrittenOnlyToPrimary(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "known_hosts")
	compatibility := filepath.Join(dir, "system-known_hosts")
	otherKey := testKey(t)
	newKey := testKey(t)
	compatLine := knownhosts.Line([]string{"[10.0.0.1]:22"}, otherKey) + "\n"
	if err := os.WriteFile(compatibility, []byte(compatLine), 0o644); err != nil {
		t.Fatal(err)
	}
	oldContent, err := os.ReadFile(compatibility)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	c := NewCompatible(primary, []string{compatibility}, func(string, ssh.PublicKey, []ssh.PublicKey) (bool, error) {
		asked++
		return true, nil
	})
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	if err := c.Callback("127.0.0.1:2222", addr, newKey); err != nil {
		t.Fatal(err)
	}
	afterContent, err := os.ReadFile(compatibility)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterContent) != string(oldContent) || string(afterContent) != compatLine {
		t.Fatalf("compatibility file was modified: %q", string(afterContent))
	}
	if asked != 1 {
		t.Fatalf("asked = %d, want 1", asked)
	}
}

func TestChangedKeyIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	old := testKey(t)
	next := testKey(t)
	c := New(path, func(string, ssh.PublicKey, []ssh.PublicKey) (bool, error) { return true, nil })
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	if err := c.Callback("127.0.0.1:2222", addr, old); err != nil {
		t.Fatal(err)
	}
	if err := c.Callback("127.0.0.1:2222", addr, next); err == nil {
		t.Fatal("changed host key was accepted")
	}
}

func TestRejectedKeyIsNotSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	c := New(path, func(string, ssh.PublicKey, []ssh.PublicKey) (bool, error) { return false, nil })
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	if err := c.Callback("127.0.0.1:2222", addr, testKey(t)); err == nil {
		t.Fatal("rejected key was accepted")
	}
}

func TestEmptyPathFailsClosed(t *testing.T) {
	c := New("", func(string, ssh.PublicKey, []ssh.PublicKey) (bool, error) { return true, nil })
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22}
	if err := c.Callback("127.0.0.1:22", addr, testKey(t)); err == nil {
		t.Fatal("empty known_hosts path accepted a key")
	}
}

func TestUnknownAlgorithmLineDoesNotBreakKnownHosts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	key := testKey(t)
	good := knownhosts.Line([]string{"127.0.0.1"}, key)
	content := "127.0.0.1 ssh-mldsa44-ed25519 AAAA-not-a-key\n" + good + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c := New(path, func(string, ssh.PublicKey, []ssh.PublicKey) (bool, error) {
		t.Fatal("known key asked for confirmation")
		return false, nil
	})
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22}
	if err := c.Callback("127.0.0.1:22", addr, key); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "ssh-mldsa44-ed25519") {
		t.Fatal("test fixture lost its unknown key line")
	}
}

func TestListAndRemoveHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	key := testKey(t)
	line := knownhosts.Line([]string{"[127.0.0.1]:2222"}, key)
	if err := os.WriteFile(path, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := List(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Host != "[127.0.0.1]:2222" || !strings.HasPrefix(entries[0].Fingerprint, "SHA256:") {
		t.Fatalf("entries = %+v", entries)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	n, err := RemoveHost(path, "[127.0.0.1]:2222")
	if err != nil || n != 1 {
		t.Fatalf("remove = %d, %v", n, err)
	}
	entries, err = List(path)
	if err != nil || len(entries) != 0 {
		t.Fatalf("entries after remove = %+v, %v", entries, err)
	}
}
