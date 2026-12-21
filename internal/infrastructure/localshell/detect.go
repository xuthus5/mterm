package localshell

import (
	"path/filepath"
	"strings"
	"unicode"

	"mterm/internal/application"
)

// DetectShells discovers shell executables available on the current platform.
// It is intentionally best-effort: a missing probe or unreadable system file
// must not prevent the app from using its normal default shell.
func DetectShells() []application.LocalShellCandidate {
	return detect()
}

func addShellCandidate(out *[]application.LocalShellCandidate, seen map[string]bool, name, declaredPath string, lookPath func(string) (string, error)) {
	declaredPath = strings.TrimSpace(declaredPath)
	if declaredPath == "" || strings.ContainsFunc(declaredPath, unicode.IsControl) {
		return
	}
	resolved := declaredPath
	if found, err := lookPath(declaredPath); err == nil && strings.TrimSpace(found) != "" {
		resolved = found
	}
	resolved = filepath.Clean(resolved)
	if !isShellExecutable(resolved) {
		return
	}
	key := resolved
	if canonical, err := filepath.EvalSymlinks(resolved); err == nil {
		key = canonical
	}
	if seen[key] {
		return
	}
	seen[key] = true
	*out = append(*out, application.LocalShellCandidate{Name: shellName(name, resolved), Path: resolved})
}

func shellName(explicit, path string) string {
	if explicit = strings.TrimSpace(explicit); explicit != "" {
		return explicit
	}
	base := filepath.Base(path)
	lower := strings.ToLower(base)
	lower = strings.TrimSuffix(lower, ".exe")
	switch lower {
	case "bash":
		return "Bash"
	case "zsh":
		return "Zsh"
	case "fish":
		return "Fish"
	case "sh":
		return "sh"
	case "dash":
		return "Dash"
	case "nu":
		return "Nushell"
	case "pwsh":
		return "PowerShell"
	case "powershell":
		return "Windows PowerShell"
	case "cmd":
		return "cmd"
	default:
		return strings.TrimSuffix(base, filepath.Ext(base))
	}
}
