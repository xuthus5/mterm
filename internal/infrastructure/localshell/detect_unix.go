//go:build unix

package localshell

import (
	"os"
	"os/exec"
	"strings"

	"mterm/internal/application"
)

func detect() []application.LocalShellCandidate {
	return detectUnix(exec.LookPath, os.ReadFile, os.Getenv)
}

func detectUnix(
	lookPath func(string) (string, error),
	readFile func(string) ([]byte, error),
	getenv func(string) string,
) []application.LocalShellCandidate {
	var out []application.LocalShellCandidate
	seen := map[string]bool{}
	add := func(name, path string) {
		addShellCandidate(&out, seen, name, path, lookPath)
	}

	if shell := strings.TrimSpace(getenv("SHELL")); shell != "" {
		add("", shell)
	}
	for _, item := range []struct{ name, command string }{
		{"Bash", "bash"}, {"Zsh", "zsh"}, {"Fish", "fish"},
		{"sh", "sh"}, {"Dash", "dash"}, {"Nushell", "nu"},
	} {
		add(item.name, item.command)
	}
	for _, item := range []struct{ name, path string }{
		{"Bash", "/bin/bash"}, {"Bash", "/usr/bin/bash"}, {"Bash", "/usr/local/bin/bash"}, {"Bash", "/opt/homebrew/bin/bash"},
		{"Zsh", "/bin/zsh"}, {"Zsh", "/usr/bin/zsh"}, {"Zsh", "/usr/local/bin/zsh"}, {"Zsh", "/opt/homebrew/bin/zsh"},
		{"Fish", "/usr/bin/fish"}, {"Fish", "/usr/local/bin/fish"}, {"Fish", "/opt/homebrew/bin/fish"}, {"Fish", "/bin/fish"},
		{"sh", "/bin/sh"}, {"sh", "/usr/bin/sh"},
		{"Dash", "/bin/dash"}, {"Dash", "/usr/bin/dash"},
		{"Nushell", "/usr/bin/nu"}, {"Nushell", "/usr/local/bin/nu"}, {"Nushell", "/opt/homebrew/bin/nu"},
	} {
		add(item.name, item.path)
	}
	if data, err := readFile("/etc/shells"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			add("", line)
		}
	}
	return out
}

func isShellExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

func platformDefaultShell() string { return "/bin/sh" }

func environmentDefaultShell() string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		return shell
	}
	return ""
}
