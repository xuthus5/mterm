//go:build !unix && !windows

package localshell

import "mterm/internal/application"

func detect() []application.LocalShellCandidate { return nil }

func isShellExecutable(string) bool { return false }

func platformDefaultShell() string { return "/bin/sh" }

func environmentDefaultShell() string { return "" }
