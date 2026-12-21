package localshell

import "mterm/internal/application"

// Adapter implements the application ShellPort.
type Adapter struct{}

var _ application.ShellPort = Adapter{}

func NewAdapter() Adapter { return Adapter{} }

func (Adapter) DefaultShell() string { return DefaultShell() }

func (Adapter) DetectShells() []application.LocalShellCandidate { return DetectShells() }
