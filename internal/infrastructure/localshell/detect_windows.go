//go:build windows

package localshell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"mterm/internal/application"
)

func detect() []application.LocalShellCandidate {
	return detectWindows(exec.LookPath, os.Getenv)
}

func detectWindows(lookPath func(string) (string, error), getenv func(string) string) []application.LocalShellCandidate {
	var out []application.LocalShellCandidate
	seen := map[string]bool{}
	add := func(name, path string) {
		addShellCandidate(&out, seen, name, path, lookPath)
	}

	add("PowerShell", "pwsh.exe")
	add("Windows PowerShell", "powershell.exe")
	add("cmd", "cmd.exe")
	if comspec := strings.TrimSpace(getenv("COMSPEC")); comspec != "" {
		add("cmd", comspec)
	}
	if root := strings.TrimSpace(getenv("SystemRoot")); root != "" {
		add("cmd", filepath.Join(root, "System32", "cmd.exe"))
		add("Windows PowerShell", filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
	}
	for _, envName := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		base := strings.TrimSpace(getenv(envName))
		if base == "" {
			continue
		}
		add("PowerShell", filepath.Join(base, "PowerShell", "7", "pwsh.exe"))
		add("PowerShell", filepath.Join(base, "PowerShell", "6", "pwsh.exe"))
		add("Git Bash", filepath.Join(base, "Git", "bin", "bash.exe"))
		add("Git Bash", filepath.Join(base, "Git", "usr", "bin", "bash.exe"))
	}
	if local := strings.TrimSpace(getenv("LOCALAPPDATA")); local != "" {
		add("Git Bash", filepath.Join(local, "Programs", "Git", "bin", "bash.exe"))
		add("Git Bash", filepath.Join(local, "Programs", "Git", "usr", "bin", "bash.exe"))
	}
	add("Bash", "bash.exe")
	add("sh", "sh.exe")
	return out
}

func isShellExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func platformDefaultShell() string {
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		candidate := filepath.Join(root, "System32", "cmd.exe")
		if isShellExecutable(candidate) {
			return candidate
		}
	}
	return "cmd.exe"
}

func environmentDefaultShell() string {
	if shell := strings.TrimSpace(os.Getenv("COMSPEC")); shell != "" {
		return shell
	}
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" && isShellExecutable(shell) {
		return shell
	}
	return ""
}
