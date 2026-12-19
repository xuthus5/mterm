// Package localshell starts a local shell in its own process group and
// guarantees that closing the terminal terminates the entire group and reaps
// the leader. Platform-specific process-group logic lives in the process_*
// files.
package localshell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNoShell means the shell path is invalid.
	ErrNoShell = errors.New("找不到本地 shell")
)

// DefaultShell returns the shell mterm should launch for a local terminal:
// the user's $SHELL, then $COMSPEC on Windows, falling back to /bin/sh.
func DefaultShell() string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		return shell
	}
	if shell := strings.TrimSpace(os.Getenv("COMSPEC")); shell != "" {
		return shell
	}
	return "/bin/sh"
}

// Options configures a local shell.
type Options struct {
	// Shell defaults to $SHELL, then $COMSPEC, then /bin/sh.
	Shell string
	Args  []string
	Env   []string
	Dir   string
	// GracePeriod is how long SIGTERM is given before SIGKILL. Defaults to 2s.
	GracePeriod time.Duration
	// Stdout and Stderr default to the corresponding process streams.
	Stdout io.Writer
	Stderr io.Writer
}

// Shell is one running local shell process group.
type Shell struct {
	cmd   *exec.Cmd
	grace time.Duration
	stdin io.WriteCloser
	done  chan struct{}

	closeOnce sync.Once
	closeDone chan struct{}

	mu       sync.Mutex
	waitErr  error
	closeErr error
}

// Start launches a shell in a new process group. The leader is waited on
// exactly once by an internal goroutine. Canceling ctx terminates the group.
func Start(ctx context.Context, opt Options) (*Shell, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	shell := opt.Shell
	if shell == "" {
		shell = DefaultShell()
	}
	if strings.ContainsRune(shell, 0) {
		return nil, fmt.Errorf("%w: 路径含 NUL", ErrNoShell)
	}
	if opt.GracePeriod <= 0 {
		opt.GracePeriod = 2 * time.Second
	}
	cmd := exec.Command(shell, opt.Args...)
	cmd.Dir = opt.Dir
	if opt.Env != nil {
		cmd.Env = append([]string(nil), opt.Env...)
	} else {
		cmd.Env = os.Environ()
	}
	setProcessGroup(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("创建本地 shell stdin: %w", err)
	}
	cmd.Stdout = defaultWriter(opt.Stdout, os.Stdout)
	cmd.Stderr = defaultWriter(opt.Stderr, os.Stderr)
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("启动本地 shell: %w", err)
	}
	s := &Shell{cmd: cmd, grace: opt.GracePeriod, stdin: stdin,
		done: make(chan struct{}), closeDone: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		s.waitErr = err
		s.mu.Unlock()
		close(s.done)
	}()
	go func() {
		select {
		case <-ctx.Done():
			_ = s.Close()
		case <-s.done:
		}
	}()
	return s, nil
}

func defaultWriter(w io.Writer, fallback io.Writer) io.Writer {
	if w != nil {
		return w
	}
	return fallback
}

// PID returns the shell leader PID.
func (s *Shell) PID() int {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// Stdin returns the writable shell input stream.
func (s *Shell) Stdin() io.WriteCloser { return s.stdin }

// Done closes when the process leader has been reaped.
func (s *Shell) Done() <-chan struct{} {
	if s == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return s.done
}

// Wait reaps and returns the leader's exit status.
func (s *Shell) Wait() error {
	if s == nil {
		return nil
	}
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitErr
}

// Close terminates the whole process group: SIGTERM first, then SIGKILL after
// GracePeriod, and waits for the leader to be reaped. It is idempotent.
func (s *Shell) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		_ = s.stdin.Close()
		err := terminateGroup(s.PID(), s.grace)
		<-s.done
		s.mu.Lock()
		s.closeErr = err
		s.mu.Unlock()
		close(s.closeDone)
	})
	<-s.closeDone
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeErr
}
