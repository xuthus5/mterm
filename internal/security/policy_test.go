package security

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTTPURL(t *testing.T) {
	for _, raw := range []string{"https://example.com/a", "http://127.0.0.1:8080/x"} {
		if got, err := HTTPURL(raw); err != nil || got == "" {
			t.Fatalf("HTTPURL(%q) = %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "data:text/plain,x", "https://\n", "http://"} {
		if _, err := HTTPURL(raw); !errors.Is(err, ErrUnsafeURL) {
			t.Fatalf("HTTPURL(%q) error = %v, want ErrUnsafeURL", raw, err)
		}
	}
}

func TestLocalPath(t *testing.T) {
	root := t.TempDir()
	got, err := LocalPath(root, "dir/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(root, "dir", "file.txt") {
		t.Fatalf("path = %q", got)
	}
	for _, rel := range []string{"", "../x", "a/../../x", "/etc/passwd", "a\x00b", "a\nb"} {
		if _, err := LocalPath(root, rel); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("LocalPath(%q) error = %v, want ErrUnsafePath", rel, err)
		}
	}
}

func TestEnsurePrivateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	repaired, err := EnsurePrivateFile(path, true)
	if err != nil || !repaired {
		t.Fatalf("repair = %v, %v", repaired, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	if repaired, err := EnsurePrivateFile(path, false); err != nil || repaired {
		t.Fatalf("already private = %v, %v", repaired, err)
	}
}

func TestRedact(t *testing.T) {
	in := "password=hunter2 token: abc123 Authorization: Bearer eyJhbGciOiJ\n-----BEGIN OPENSSH PRIVATE KEY-----\nsecret\n-----END OPENSSH PRIVATE KEY-----"
	got := Redact(in)
	for _, leaked := range []string{"hunter2", "abc123", "eyJhbGciOiJ", "secret"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("Redact leaked %q: %q", leaked, got)
		}
	}
}
