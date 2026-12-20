package sessionmarker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMarkerLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	unclean, err := WasUnclean(path)
	if err != nil || unclean {
		t.Fatalf("fresh marker = %v, %v; want false, nil", unclean, err)
	}
	if err := MarkRunning(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("marker mode = %o, want 600", got)
	}
	unclean, err = WasUnclean(path)
	if err != nil || !unclean {
		t.Fatalf("existing marker = %v, %v; want true, nil", unclean, err)
	}
	if err := MarkRunning(path); err != nil {
		t.Fatalf("rewrite running marker: %v", err)
	}
	if err := MarkClean(path); err != nil {
		t.Fatal(err)
	}
	if err := MarkClean(path); err != nil {
		t.Fatalf("clean exit is not idempotent: %v", err)
	}
	unclean, err = WasUnclean(path)
	if err != nil || unclean {
		t.Fatalf("cleaned marker = %v, %v; want false, nil", unclean, err)
	}
}
