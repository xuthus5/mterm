package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"

	"mterm/internal/application"
)

const (
	defaultExecOutputLimit = 64 << 10
	maxExecOutputLimit     = 4 << 20
	execTerminationGrace   = 500 * time.Millisecond
)

type cappedOutput struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int64
	total     int64
	truncated bool
}

func newCappedOutput(limit int64) *cappedOutput {
	if limit <= 0 {
		limit = defaultExecOutputLimit
	}
	if limit > maxExecOutputLimit {
		limit = maxExecOutputLimit
	}
	return &cappedOutput{limit: limit}
}

func (c *cappedOutput) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.total += int64(len(p))
	remaining := c.limit - int64(c.buf.Len())
	if remaining > 0 {
		n := len(p)
		if int64(n) > remaining {
			n = int(remaining)
		}
		_, _ = c.buf.Write(p[:n])
	}
	if c.total > c.limit {
		c.truncated = true
	}
	c.mu.Unlock()
	return len(p), nil
}

func (c *cappedOutput) result() (data []byte, total int64, truncated bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.buf.Bytes()...), c.total, c.truncated
}

func sanitizeExecOutput(data []byte) ([]byte, string, bool) {
	if utf8.Valid(data) {
		return data, "utf-8", false
	}
	replaced := strings.ToValidUTF8(string(data), "\uFFFD")
	return []byte(replaced), "utf-8-replaced", true
}

// shellQuote quotes one POSIX shell argument using single quotes. The caller
// uses it only for the optional working-directory prefix; the user command
// itself is passed to the remote shell unchanged, matching OpenSSH exec.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func validateWorkDir(workDir string) error {
	if workDir == "" {
		return nil
	}
	for _, r := range workDir {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return errors.New("工作目录包含控制字符")
		}
	}
	return nil
}

func execOnClient(ctx context.Context, client *ssh.Client, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
	if client == nil {
		return application.RemoteExecOutput{}, errors.New("缺少 SSH 传输通道")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(req.Command) == "" {
		return application.RemoteExecOutput{}, errors.New("远端命令为空")
	}
	if err := validateWorkDir(req.WorkDir); err != nil {
		return application.RemoteExecOutput{}, err
	}
	command := req.Command
	if req.WorkDir != "" {
		switch {
		case req.WorkDir == "~":
			command = `cd -- "$HOME" && ` + command
		case strings.HasPrefix(req.WorkDir, "~/"):
			command = `cd -- "$HOME"/` + shellQuote(strings.TrimPrefix(req.WorkDir, "~/")) + " && " + command
		default:
			command = "cd -- " + shellQuote(req.WorkDir) + " && " + command
		}
	}
	execCtx := ctx
	var cancel context.CancelFunc
	if req.Timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	session, err := client.NewSession()
	if err != nil {
		return application.RemoteExecOutput{}, fmt.Errorf("打开远端执行会话: %w", err)
	}
	stdout := newCappedOutput(req.MaxStdoutBytes)
	stderr := newCappedOutput(req.MaxStderrBytes)
	session.Stdout = stdout
	session.Stderr = stderr
	// No PTY is requested and stdin is intentionally not connected. The
	// application rejects known interactive commands before this point.
	start := time.Now()
	if err := session.Start(command); err != nil {
		_ = session.Close()
		return application.RemoteExecOutput{}, fmt.Errorf("启动远端命令: %w", err)
	}
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- session.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-execCtx.Done():
		_ = session.Signal(ssh.SIGTERM)
		grace := time.NewTimer(execTerminationGrace)
		select {
		case waitErr = <-waitDone:
			grace.Stop()
		case <-grace.C:
			_ = session.Signal(ssh.SIGKILL)
			_ = session.Close()
			waitErr = <-waitDone
		}
		// Return the context cause regardless of how the remote process
		// reacted, so the application reports remote_timeout/cancelled.
		out := buildExecOutput(stdout, stderr, -1, time.Since(start))
		return out, context.Cause(execCtx)
	}

	exitCode := 0
	if waitErr != nil {
		var exitErr *ssh.ExitError
		var missing *ssh.ExitMissingError
		switch {
		case errors.As(waitErr, &exitErr):
			exitCode = exitErr.ExitStatus()
			waitErr = nil
		case errors.As(waitErr, &missing):
			exitCode = -1
			waitErr = fmt.Errorf("远端未返回退出状态: %w", waitErr)
		default:
			exitCode = -1
		}
	}
	_ = session.Close()
	out := buildExecOutput(stdout, stderr, exitCode, time.Since(start))
	return out, waitErr
}

func buildExecOutput(stdout, stderr *cappedOutput, exitCode int, duration time.Duration) application.RemoteExecOutput {
	stdoutBytes, stdoutTotal, stdoutTruncated := stdout.result()
	stderrBytes, stderrTotal, stderrTruncated := stderr.result()
	stdoutClean, stdoutEncoding, stdoutReplaced := sanitizeExecOutput(stdoutBytes)
	stderrClean, stderrEncoding, stderrReplaced := sanitizeExecOutput(stderrBytes)
	encoding := "utf-8"
	replaced := stdoutReplaced || stderrReplaced
	if replaced {
		encoding = "utf-8-replaced"
	}
	if stdoutEncoding == "utf-8-replaced" || stderrEncoding == "utf-8-replaced" {
		encoding = "utf-8-replaced"
	}
	return application.RemoteExecOutput{
		ExitCode:        exitCode,
		Stdout:          stdoutClean,
		Stderr:          stderrClean,
		StdoutTruncated: stdoutTruncated,
		StderrTruncated: stderrTruncated,
		StdoutBytes:     stdoutTotal,
		StderrBytes:     stderrTotal,
		Encoding:        encoding,
		NonUTF8Replaced: replaced,
		Duration:        duration,
	}
}
