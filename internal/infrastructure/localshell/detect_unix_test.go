//go:build unix

package localshell

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectUnixProbesEnvironmentPathAndShells(t *testing.T) {
	dir := t.TempDir()
	makeExec := func(name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	bash := makeExec("bash")
	zsh := makeExec("zsh")
	fish := makeExec("fish")
	lookPath := func(name string) (string, error) {
		switch name {
		case "bash":
			return bash, nil
		case "zsh":
			return zsh, nil
		case "fish":
			return fish, nil
		default:
			return "", os.ErrNotExist
		}
	}
	readFile := func(path string) ([]byte, error) {
		if path == "/etc/shells" {
			return []byte("# comment\n" + fish + "\n" + bash + "\n"), nil
		}
		return nil, os.ErrNotExist
	}
	getenv := func(key string) string {
		if key == "SHELL" {
			return zsh
		}
		return ""
	}
	got := detectUnix(lookPath, readFile, getenv)
	if len(got) < 3 || got[0].Path != zsh || got[0].Name != "Zsh" {
		t.Fatalf("detected shells = %+v", got)
	}
	byPath := map[string]string{}
	for _, candidate := range got {
		if _, duplicate := byPath[candidate.Path]; duplicate {
			t.Fatalf("duplicate shell path in detection: %+v", got)
		}
		byPath[candidate.Path] = candidate.Name
	}
	for path, name := range map[string]string{bash: "Bash", zsh: "Zsh", fish: "Fish"} {
		if byPath[path] != name {
			t.Errorf("candidate %s name = %q, want %q (all=%+v)", path, byPath[path], name, got)
		}
	}
}
