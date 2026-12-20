// Package secretstore stores optional secrets in the desktop keyring. It
// never falls back to plaintext files: when no supported keyring command
// is available, callers must keep the secret in memory and tell the user.
package secretstore

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"mterm/internal/application"
)

// ErrUnavailable means the desktop keyring is not reachable.
var ErrUnavailable = errors.New("系统钥匙串不可用")

// Store talks to the freedesktop Secret Service through secret-tool.
type Store struct {
	// LookPath is injectable for tests.
	LookPath func(string) (string, error)
	// Command is injectable for tests; it runs secret-tool with args and
	// returns its standard output.
	Command func(args []string, stdin string) ([]byte, error)
}

var _ application.Keyring = (*Store)(nil)

// New returns a store for the current machine.
func New() *Store {
	return &Store{LookPath: exec.LookPath, Command: runSecretTool}
}

func runSecretTool(args []string, stdin string) ([]byte, error) {
	cmd := exec.Command("secret-tool", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, msg)
	}
	return out.Bytes(), nil
}

// Available reports whether secret-tool is installed.
func (s *Store) Available() bool {
	if s == nil {
		return false
	}
	look := s.LookPath
	if look == nil {
		look = exec.LookPath
	}
	_, err := look("secret-tool")
	return err == nil
}

// Set stores secret under service/user. Empty secrets are rejected.
func (s *Store) Set(service, user, secret string) error {
	if secret == "" {
		return errors.New("秘密为空")
	}
	if !s.Available() {
		return ErrUnavailable
	}
	label := "mterm: " + service + "/" + user
	args := []string{"store", "--label=" + label, "service", service, "account", user}
	run := s.Command
	if run == nil {
		run = runSecretTool
	}
	_, err := run(args, secret)
	return err
}

// Get returns the saved secret. A missing entry is reported as an empty
// string without an error, so the caller can prompt for it.
func (s *Store) Get(service, user string) (string, error) {
	if !s.Available() {
		return "", ErrUnavailable
	}
	run := s.Command
	if run == nil {
		run = runSecretTool
	}
	b, err := run([]string{"lookup", "service", service, "account", user}, "")
	if err != nil {
		if strings.Contains(err.Error(), "No such secret") || strings.Contains(err.Error(), "not found") {
			return "", nil
		}
		return "", err
	}
	return string(b), nil
}

// Delete removes a saved secret. A missing entry is not an error.
func (s *Store) Delete(service, user string) error {
	if !s.Available() {
		return ErrUnavailable
	}
	run := s.Command
	if run == nil {
		run = runSecretTool
	}
	_, err := run([]string{"clear", "service", service, "account", user}, "")
	if err != nil && !strings.Contains(err.Error(), "No such secret") && !strings.Contains(err.Error(), "not found") {
		return err
	}
	return nil
}
