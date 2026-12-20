package hostkey

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"mterm/internal/domain/model"
)

func testMaterial(key ssh.PublicKey) model.HostKeyMaterial {
	return model.HostKeyMaterial{
		Type:        key.Type(),
		Fingerprint: ssh.FingerprintSHA256(key),
		Raw:         append([]byte(nil), key.Marshal()...),
	}
}

func TestStoreVerifyKnownHostsAddressesDoNotPanic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	key := testKey(t)
	content := knownhosts.Line([]string{"[127.0.0.1]:2222"}, key) + "\n" +
		knownhosts.Line([]string{"example.com"}, key) + "\n" +
		knownhosts.Line([]string{"[::1]:2200"}, key) + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(path, nil)
	for _, host := range []string{"127.0.0.1:2222", "example.com", "[::1]:2200"} {
		status, err := store.Verify(host, testMaterial(key))
		if err != nil || status != model.HostKeyMatch {
			t.Fatalf("Verify(%q) = %q, %v; want match", host, status, err)
		}
	}

	// The legacy Checker callback must also tolerate a missing remote addr.
	checker := New(path, nil)
	if err := checker.Callback("127.0.0.1:2222", nil, key); err != nil {
		t.Fatalf("Callback with nil remote = %v", err)
	}
	if _, err := store.Verify("  ", testMaterial(key)); err == nil {
		t.Fatal("empty hostname accepted")
	}
}

func TestStoreVerifyUnknownChangedCompatibilityAndAdd(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "known_hosts")
	compat := filepath.Join(dir, "system-known_hosts")
	key := testKey(t)
	other := testKey(t)
	if err := os.WriteFile(compat, []byte(knownhosts.Line([]string{"[127.0.0.1]:2222"}, key)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewStore(primary, []string{compat})
	status, err := store.Verify("127.0.0.1:2222", testMaterial(key))
	if err != nil || status != model.HostKeyMatch {
		t.Fatalf("compatibility Verify = %q, %v; want match", status, err)
	}

	unknownStore := NewStore(filepath.Join(dir, "empty_known_hosts"), nil)
	status, err = unknownStore.Verify("host.example:22", testMaterial(key))
	if err != nil || status != model.HostKeyUnknown {
		t.Fatalf("unknown Verify = %q, %v; want unknown", status, err)
	}

	changedPath := filepath.Join(dir, "changed_known_hosts")
	if err := os.WriteFile(changedPath, []byte(knownhosts.Line([]string{"[127.0.0.1]:2222"}, other)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changedStore := NewStore(changedPath, nil)
	status, err = changedStore.Verify("127.0.0.1:2222", testMaterial(key))
	if err != nil || status != model.HostKeyChanged {
		t.Fatalf("changed Verify = %q, %v; want changed", status, err)
	}

	addPath := filepath.Join(dir, "added_known_hosts")
	addStore := NewStore(addPath, nil)
	if err := addStore.Add("example.com", testMaterial(key)); err != nil {
		t.Fatal(err)
	}
	status, err = addStore.Verify("example.com", testMaterial(key))
	if err != nil || status != model.HostKeyMatch {
		t.Fatalf("added Verify = %q, %v; want match", status, err)
	}
	raw, err := os.ReadFile(addPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "example.com ") {
		t.Fatalf("added known_hosts entry = %q", string(raw))
	}
	info, err := os.Stat(addPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("known_hosts mode = %o, want 600", info.Mode().Perm())
	}

	if err := addStore.Add("  ", testMaterial(key)); err == nil {
		t.Fatal("Add accepted an empty hostname")
	}
}
