//go:build windows

package localshell

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectWindowsFindsPowerShellCmdAndGitBash(t *testing.T) {
	dir := t.TempDir()
	makeFile := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	pwsh := makeFile(filepath.Join(dir, "pwsh.exe"))
	powershell := makeFile(filepath.Join(dir, "powershell.exe"))
	programFiles := filepath.Join(dir, "Program Files")
	gitBash := makeFile(filepath.Join(programFiles, "Git", "bin", "bash.exe"))
	systemRoot := filepath.Join(dir, "Windows")
	cmd := makeFile(filepath.Join(systemRoot, "System32", "cmd.exe"))
	lookPath := func(name string) (string, error) {
		switch name {
		case "pwsh.exe":
			return pwsh, nil
		case "powershell.exe":
			return powershell, nil
		case "cmd.exe":
			return cmd, nil
		default:
			return "", os.ErrNotExist
		}
	}
	getenv := func(key string) string {
		switch key {
		case "ProgramFiles":
			return programFiles
		case "SystemRoot":
			return systemRoot
		case "COMSPEC":
			return cmd
		default:
			return ""
		}
	}
	got := detectWindows(lookPath, getenv)
	byName := map[string]string{}
	for _, candidate := range got {
		byName[candidate.Name] = candidate.Path
	}
	if byName["PowerShell"] != pwsh || byName["Windows PowerShell"] != powershell ||
		byName["cmd"] != cmd || byName["Git Bash"] != gitBash {
		t.Fatalf("detected windows shells = %+v", got)
	}
	cmdCount := 0
	for _, candidate := range got {
		if candidate.Path == cmd {
			cmdCount++
		}
	}
	if cmdCount != 1 {
		t.Fatalf("duplicate cmd candidates = %+v", got)
	}
}
