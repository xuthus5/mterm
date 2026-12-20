package fileperm

import (
	"os"
	"path/filepath"
	"testing"
)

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
