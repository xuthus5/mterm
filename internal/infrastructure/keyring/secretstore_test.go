package secretstore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnavailableNeverWritesFallback(t *testing.T) {
	s := &Store{LookPath: func(string) (string, error) { return "", errors.New("missing") }}
	if s.Available() {
		t.Fatal("reported available")
	}
	if err := s.Set("mterm", "host", "secret"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Set = %v", err)
	}
}

func TestSecretToolRoundTripShape(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "secret-tool")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = lookup ]; then printf 'saved-secret'; exit 0; fi\n" +
		"if [ \"$1\" = store ]; then cat >/dev/null; exit 0; fi\n" +
		"if [ \"$1\" = clear ]; then exit 0; fi\nexit 2\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var gotArgs []string
	s := &Store{LookPath: func(name string) (string, error) { return bin, nil },
		Command: func(args []string, stdin string) ([]byte, error) {
			gotArgs = append([]string(nil), args...)
			if strings.HasPrefix(args[0], "lookup") {
				return []byte("saved-secret"), nil
			}
			if args[0] == "store" && stdin != "secret" {
				t.Errorf("stdin = %q", stdin)
			}
			return nil, nil
		}}
	if err := s.Set("mterm", "host", "secret"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(gotArgs, " "), "--label=mterm: mterm/host") {
		t.Fatalf("args = %q", gotArgs)
	}
	got, err := s.Get("mterm", "host")
	if err != nil || got != "saved-secret" {
		t.Fatalf("Get = %q, %v", got, err)
	}
}
