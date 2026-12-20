// Package batch executes one command over multiple hosts with bounded
// concurrency. The Executor is responsible for opening a new non-interactive
// channel per invocation; this package never reuses an interactive terminal.
package batch

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrInvalidRequest means hosts, command or limits are invalid.
	ErrInvalidRequest = errors.New("批量执行请求无效")
	// ErrDangerousNotConfirmed means a high-risk command was not confirmed.
	ErrDangerousNotConfirmed = errors.New("高危命令需要显式确认")
	// ErrPartialFailure means at least one host did not succeed.
	ErrPartialFailure = errors.New("批量执行存在失败主机")
	// ErrNonZeroExit means the executor returned a non-zero remote exit status.
	ErrNonZeroExit = errors.New("远端命令以非零状态退出")
)

// Host is one batch target. ID must be unique within a request.
type Host struct {
	ID   string
	Name string
}

// Output is the result of one non-interactive command.
type Output struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Executor runs command for exactly one host. Implementations must create a
// fresh non-interactive SSH channel/session for each call and honor ctx.
type Executor func(ctx context.Context, host Host, command string) (Output, error)

// State is the per-host outcome.
type State string

const (
	// StatePending means the host has not been scheduled yet.
	StatePending State = "pending"
	// StateRunning means the executor is active for this host.
	StateRunning State = "running"
	// StateSuccess means exit code 0 and no error.
	StateSuccess State = "success"
	// StateFailed means a transport error or non-zero exit code.
	StateFailed State = "failed"
	// StateCanceled means the host did not complete because of cancellation.
	StateCanceled State = "canceled"
)

// Result contains one host's independent outcome.
type Result struct {
	Host     Host
	State    State
	Output   Output
	Err      error
	Duration time.Duration
}

// Request describes one batch run.
type Request struct {
	Hosts            []Host
	Command          string
	Concurrency      int
	Timeout          time.Duration
	PerHostTimeout   time.Duration
	ConfirmDangerous bool
	// OnResult is called once per terminal result. Calls are serialized.
	OnResult func(Result)
}

// Summary is the complete per-host result set.
type Summary struct {
	Results   []Result
	StartedAt time.Time
	Duration  time.Duration
	Canceled  bool
}

// Success is true only when there is at least one result and every host
// succeeded. A partial failure or cancellation never reports success.
func (s Summary) Success() bool {
	if len(s.Results) == 0 {
		return false
	}
	for _, r := range s.Results {
		if r.State != StateSuccess {
			return false
		}
	}
	return true
}

// Counts returns result counts by state.
func (s Summary) Counts() map[State]int {
	out := make(map[State]int)
	for _, r := range s.Results {
		out[r.State]++
	}
	return out
}

// Err joins host failures. Canceled hosts contribute context.Canceled so a
// caller cannot mistake a canceled batch for success.
func (s Summary) Err() error {
	var errs []error
	for _, r := range s.Results {
		if r.State == StateFailed && r.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.Host.ID, r.Err))
		}
		if r.State == StateCanceled {
			errs = append(errs, fmt.Errorf("%s: %w", r.Host.ID, context.Canceled))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.Join(append([]error{ErrPartialFailure}, errs...)...)
}

// Runner holds the injectable executor and danger detector.
type Runner struct {
	execute   Executor
	dangerous func(string) bool
}

// New returns a Runner. A nil danger detector uses DangerousCommand.
func New(execute Executor, dangerous func(string) bool) (*Runner, error) {
	if execute == nil {
		return nil, errors.New("缺少批量执行器")
	}
	if dangerous == nil {
		dangerous = DangerousCommand
	}
	return &Runner{execute: execute, dangerous: dangerous}, nil
}

// Run executes all hosts and waits for completion. Request validation and
// confirmation failures also return a Summary so the caller can show why
// nothing ran. Per-host failures are represented in Results and Summary.Err
// rather than being converted into an overall success.
func (r *Runner) Run(ctx context.Context, req Request) (Summary, error) {
	started := time.Now()
	if r == nil || r.execute == nil {
		return Summary{StartedAt: started}, errors.New("批量执行器为空")
	}
	if err := validateRequest(req); err != nil {
		return canceledSummary(req.Hosts, started, err), err
	}
	if r.dangerous(req.Command) && !req.ConfirmDangerous {
		return canceledSummary(req.Hosts, started, ErrDangerousNotConfirmed), ErrDangerousNotConfirmed
	}

	runCtx := ctx
	cancel := func() {}
	if req.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, req.Timeout)
	}
	defer cancel()

	results := make([]Result, len(req.Hosts))
	for i, h := range req.Hosts {
		results[i] = Result{Host: h, State: StatePending}
	}
	concurrency := req.Concurrency
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > len(req.Hosts) {
		concurrency = len(req.Hosts)
	}
	var next atomic.Int64
	var callbackMu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(concurrency)
	for worker := 0; worker < concurrency; worker++ {
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= len(results) {
					return
				}
				res := r.runOne(runCtx, req, results[i].Host)
				results[i] = res
				if req.OnResult != nil {
					callbackMu.Lock()
					req.OnResult(res)
					callbackMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	for i := range results {
		if results[i].State == StatePending {
			results[i].State = StateCanceled
			results[i].Err = context.Canceled
		}
	}
	summary := Summary{Results: results, StartedAt: started, Duration: time.Since(started), Canceled: runCtx.Err() != nil}
	return summary, summary.Err()
}

func (r *Runner) runOne(parent context.Context, req Request, host Host) (result Result) {
	if parent.Err() != nil {
		return Result{Host: host, State: StateCanceled, Err: parent.Err()}
	}
	started := time.Now()
	result = Result{Host: host, State: StateRunning}
	ctx := parent
	cancel := func() {}
	if req.PerHostTimeout > 0 {
		ctx, cancel = context.WithTimeout(parent, req.PerHostTimeout)
	}
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			result.State = StateFailed
			result.Err = fmt.Errorf("执行器 panic: %v", recovered)
		}
		result.Duration = time.Since(started)
	}()
	out, err := r.execute(ctx, host, req.Command)
	result.Output = out
	if err != nil {
		if parent.Err() != nil {
			result.State = StateCanceled
			result.Err = parent.Err()
		} else {
			result.State = StateFailed
			result.Err = err
		}
		return result
	}
	if out.ExitCode != 0 {
		result.State = StateFailed
		result.Err = fmt.Errorf("%w: %d", ErrNonZeroExit, out.ExitCode)
		return result
	}
	result.State = StateSuccess
	return result
}

func validateRequest(req Request) error {
	if len(req.Hosts) == 0 {
		return fmt.Errorf("%w: 主机列表为空", ErrInvalidRequest)
	}
	if strings.TrimSpace(req.Command) == "" || strings.ContainsRune(req.Command, 0) {
		return fmt.Errorf("%w: 命令为空或含 NUL", ErrInvalidRequest)
	}
	if req.Concurrency < 0 || req.Timeout < 0 || req.PerHostTimeout < 0 {
		return fmt.Errorf("%w: 并发数或超时不能为负数", ErrInvalidRequest)
	}
	seen := make(map[string]bool, len(req.Hosts))
	for _, h := range req.Hosts {
		if h.ID == "" || strings.ContainsFunc(h.ID, func(r rune) bool { return r == 0 || (r < 0x20) }) {
			return fmt.Errorf("%w: 主机 ID 为空或含控制字符", ErrInvalidRequest)
		}
		if seen[h.ID] {
			return fmt.Errorf("%w: 主机 ID %q 重复", ErrInvalidRequest, h.ID)
		}
		seen[h.ID] = true
	}
	return nil
}

func canceledSummary(hosts []Host, started time.Time, err error) Summary {
	results := make([]Result, len(hosts))
	for i, h := range hosts {
		results[i] = Result{Host: h, State: StateCanceled, Err: err}
	}
	return Summary{Results: results, StartedAt: started, Duration: time.Since(started), Canceled: true}
}

var dangerPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?rm\s+(-[a-z]*[rf][a-z]*\s+)*-[a-z]*[rf][a-z]*\s+/(\s|$|;)`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?(mkfs(\.[a-z0-9]+)?|wipefs)\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?dd\b.*\bof=/dev/(sd|hd|vd|nvme|mmcblk)`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?(shutdown|reboot|poweroff|halt)\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?chmod\s+(-R\s+)?777\s+/(\s|$|;)`),
	regexp.MustCompile(`(?i):\s*\(\s*\)\s*\{[^}]*\};?\s*:`),
}

// DangerousCommand recognizes common destructive shell commands. It is a
// confirmation aid, not a security boundary.
func DangerousCommand(command string) bool {
	for _, re := range dangerPatterns {
		if re.MatchString(command) {
			return true
		}
	}
	return false
}
