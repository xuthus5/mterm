package logx

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestRotatesAndBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mterm.log")
	w, err := New(path, 32, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, err := io.WriteString(w, "0123456789\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + ".1", path + ".2"} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if st.Size() > 32 {
			t.Fatalf("%s size = %d, want <= 32", p, st.Size())
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o", p, st.Mode().Perm())
		}
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Fatalf("unexpected third rotation: %v", err)
	}
}
