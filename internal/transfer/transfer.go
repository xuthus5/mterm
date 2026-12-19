// Package transfer implements the local orchestration for SFTP transfers.
//
// The package deliberately keeps the wire protocol behind RemoteFS. A caller
// backed by golang.org/x/crypto/ssh can provide an SFTP implementation without
// coupling progress, retry, cancellation and local path safety to that
// protocol. The orchestration in this package is complete: callers inject an
// already-open SFTP subsystem through RemoteFS.
package transfer

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/pkg/sftp"
)

var (
	// ErrUnsafeLocalPath is returned when a remote name would escape the
	// configured local download directory.
	ErrUnsafeLocalPath = errors.New("不安全的本地路径")
	// ErrInvalidPath is returned for an empty, unclean or control-character
	// containing remote path.
	ErrInvalidPath = errors.New("无效的远端路径")
	// ErrRemoteSymlink means the operation refused to follow a remote symlink.
	ErrRemoteSymlink = errors.New("拒绝跟随远端符号链接")
	// ErrConfirmationRequired means a destructive operation was not confirmed.
	ErrConfirmationRequired = errors.New("删除操作需要显式确认")
	// ErrTaskNotStarted means Wait was called before Start.
	ErrTaskNotStarted = errors.New("传输任务尚未启动")
	// ErrTaskRunning means Start or Retry was called while a task was active.
	ErrTaskRunning = errors.New("传输任务正在运行")
	// ErrTaskNotRetryable means Retry was called in a non-retryable state.
	ErrTaskNotRetryable = errors.New("当前传输状态不可重试")
)

// Direction identifies whether bytes move to or from the local host.
type Direction string

const (
	// Download copies a remote file into the local root.
	Download Direction = "download"
	// Upload copies a local file into the remote filesystem.
	Upload Direction = "upload"
)

// State is the externally visible state of a transfer task.
type State string

const (
	// StatePending means the task has not started.
	StatePending State = "pending"
	// StateRunning means bytes are being transferred.
	StateRunning State = "running"
	// StateRetrying means a previous attempt failed and a retry is queued.
	StateRetrying State = "retrying"
	// StateSucceeded means the destination was committed atomically.
	StateSucceeded State = "succeeded"
	// StateFailed means the task stopped with an error and may be retried.
	StateFailed State = "failed"
	// StateCanceled means cancellation stopped the task before commit.
	StateCanceled State = "canceled"
)

// RemoteFS is the subset of SFTP used by mterm. All paths are remote paths.
// Implementations must not follow symlinks in Lstat; operations on a returned
// symlink are performed on the link itself. Open and Create may block; callers
// should close the returned stream to unblock cancellation.
type RemoteFS interface {
	Lstat(path string) (fs.FileInfo, error)
	Open(path string) (io.ReadCloser, error)
	Create(path string) (io.WriteCloser, error)
	Rename(oldPath, newPath string) error
	Remove(path string) error
	Mkdir(path string, perm fs.FileMode) error
	ReadDir(path string) ([]fs.DirEntry, error)
}

// Progress reports bytes copied so far. Total is -1 when the size is unknown.
type Progress struct {
	TaskID    string
	Direction Direction
	Bytes     int64
	Total     int64
}

// ProgressFunc receives progress callbacks from the task goroutine. It must
// return promptly and must not call back into the task and block.
type ProgressFunc func(Progress)

// Request describes one transfer. LocalPath is always relative to the
// Engine's local root; RemotePath is interpreted by RemoteFS.
type Request struct {
	ID         string
	Direction  Direction
	LocalPath  string
	RemotePath string
	MaxRetries int
	RetryDelay time.Duration
	OnProgress ProgressFunc
	// Overwrite permits an upload to replace a confirmed existing remote
	// file. Servers that support the posix-rename extension use an atomic
	// replace; other implementations fall back to their rename operation.
	Overwrite bool
	// Options is the transfer policy snapshot captured when the task is
	// created. A zero value uses the conservative sequential defaults.
	Options Options
	// OnCompatibilityFallback is invoked once when automatic compatibility
	// detection downgrades a task to the safe 32 KiB sequential path.
	OnCompatibilityFallback func()
}

// Snapshot is an immutable task observation suitable for UI rendering.
type Snapshot struct {
	ID           string
	Direction    Direction
	State        State
	Bytes        int64
	Total        int64
	Attempts     int
	Error        string
	Notice       string
	Resumable    bool
	TempPath     string
	ResumeOffset int64
}

// Engine owns a local root and a remote filesystem. It is safe for concurrent
// use when RemoteFS is safe for concurrent use.
type Engine struct {
	root   string
	remote RemoteFS
}

// New validates root and returns an Engine. The root must already exist and be
// a directory so downloads cannot accidentally create files in a typo path.
func New(root string, remote RemoteFS) (*Engine, error) {
	if root == "" || strings.ContainsRune(root, 0) || strings.ContainsFunc(root, unicode.IsControl) {
		return nil, fmt.Errorf("%w: 本地根目录为空或含控制字符", ErrUnsafeLocalPath)
	}
	if remote == nil {
		return nil, errors.New("缺少远端文件系统接口")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("解析本地根目录: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("检查本地根目录: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: %s 不是目录", ErrUnsafeLocalPath, abs)
	}
	return &Engine{root: abs, remote: remote}, nil
}

// Root returns the absolute local download root.
func (e *Engine) Root() string { return e.root }

// LocalPath resolves a remote-supplied relative name below the local root.
// Absolute paths, traversal, NUL and control characters are rejected.
func (e *Engine) LocalPath(rel string) (string, error) {
	if rel == "" || strings.ContainsRune(rel, 0) || strings.ContainsFunc(rel, unicode.IsControl) {
		return "", fmt.Errorf("%w: 名称为空或含控制字符", ErrUnsafeLocalPath)
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: 不能使用绝对路径 %q", ErrUnsafeLocalPath, rel)
	}
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: 路径穿越 %q", ErrUnsafeLocalPath, rel)
	}
	joined := filepath.Join(e.root, clean)
	relToRoot, err := filepath.Rel(e.root, joined)
	if err != nil || relToRoot == ".." || strings.HasPrefix(relToRoot, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: 路径越界 %q", ErrUnsafeLocalPath, rel)
	}
	return joined, nil
}

// NewTask validates a request and creates a pending task. Start performs the
// actual transfer. The same task can be retried after failure or cancellation.
func (e *Engine) NewTask(req Request) (*Task, error) {
	if req.ID == "" || strings.ContainsFunc(req.ID, unicode.IsControl) {
		return nil, errors.New("传输任务 ID 为空或含控制字符")
	}
	if req.Direction != Download && req.Direction != Upload {
		return nil, fmt.Errorf("不支持的传输方向 %q", req.Direction)
	}
	if _, err := e.LocalPath(req.LocalPath); err != nil {
		return nil, err
	}
	if err := validateRemotePath(req.RemotePath); err != nil {
		return nil, err
	}
	if req.MaxRetries < 0 {
		return nil, errors.New("重试次数不能为负数")
	}
	if req.RetryDelay < 0 {
		return nil, errors.New("重试间隔不能为负数")
	}
	if req.RetryDelay == 0 {
		req.RetryDelay = 250 * time.Millisecond
	}
	req.Options = normalizeOptions(req.Options)
	if req.Options.Limiter == nil {
		req.Options.Limiter = NewLimiter(limiterCapacityFor(req.Options))
	}
	return &Task{
		engine: e,
		req:    req,
		state:  StatePending,
		done:   make(chan struct{}),
	}, nil
}

// Task is one upload or download state machine. All methods are safe for
// concurrent use. Progress callbacks are serialized by the transfer goroutine.
type Task struct {
	engine *Engine
	req    Request
	opts   Options

	mu           sync.Mutex
	state        State
	bytes        int64
	total        int64
	attempts     int
	err          error
	resumable    bool
	temp         string
	notice       string
	compatForced bool
	resumeOffset int64
	remoteTemp   string
	localTemp    string
	sourceSize   int64
	sourceMod    int64
	sourceSet    bool
	cancel       context.CancelFunc
	done         chan struct{}
	finished     bool
}

// Start launches a pending task. It returns immediately; use Wait for the
// terminal result. Canceling ctx aborts the transfer and cleans temporary
// files. Start is a no-op error for an already started task.
func (t *Task) Start(ctx context.Context) error {
	t.mu.Lock()
	if t.state != StatePending {
		state := t.state
		t.mu.Unlock()
		if state == StateRunning || state == StateRetrying || state == StateSucceeded {
			return ErrTaskRunning
		}
		return ErrTaskNotRetryable
	}
	runCtx, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	t.state = StateRunning
	t.mu.Unlock()
	go t.run(runCtx, cancel)
	return nil
}

// Retry starts a fresh attempt after a failed or canceled task. It is
// deliberately rejected while running or after success.
func (t *Task) Retry(ctx context.Context) error {
	t.mu.Lock()
	if t.state != StateFailed && t.state != StateCanceled {
		t.mu.Unlock()
		return ErrTaskNotRetryable
	}
	runCtx, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	t.state = StateRunning
	t.err = nil
	t.resumable = false
	t.notice = ""
	t.bytes = t.resumeOffset
	t.finished = false
	t.done = make(chan struct{})
	t.mu.Unlock()
	go t.run(runCtx, cancel)
	return nil
}

// Cancel requests cancellation. It is safe to call multiple times and from a
// progress callback. The task reaches StateCanceled after cleanup.
func (t *Task) Cancel() {
	t.mu.Lock()
	cancel := t.cancel
	if t.state == StatePending {
		t.state = StateCanceled
		t.err = context.Canceled
		t.resumable = true
		t.finishLocked()
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Wait blocks until the current run reaches a terminal state. It returns the
// terminal snapshot and the transfer error. A later Retry starts a new run and
// must be followed by a new Wait call.
func (t *Task) Wait(ctx context.Context) (Snapshot, error) {
	t.mu.Lock()
	if t.state == StatePending {
		t.mu.Unlock()
		return t.Snapshot(), ErrTaskNotStarted
	}
	done := t.done
	t.mu.Unlock()
	select {
	case <-ctx.Done():
		return t.Snapshot(), ctx.Err()
	case <-done:
		return t.Snapshot(), t.Error()
	}
}

// Snapshot returns a consistent observation of the task.
func (t *Task) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := Snapshot{
		ID: t.req.ID, Direction: t.req.Direction, State: t.state,
		Bytes: t.bytes, Total: t.total, Attempts: t.attempts,
		Notice: t.notice, Resumable: t.resumable, TempPath: t.temp,
		ResumeOffset: t.resumeOffset,
	}
	if t.err != nil {
		s.Error = t.err.Error()
	}
	return s
}

// Error returns the terminal or latest transfer error.
func (t *Task) Error() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

func (t *Task) run(ctx context.Context, cancel context.CancelFunc) {
	defer cancel()

	maxAttempts := 1 + t.req.MaxRetries
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		t.mu.Lock()
		t.attempts++
		attemptNo := t.attempts
		if attemptNo > 1 {
			t.state = StateRetrying
		} else {
			t.state = StateRunning
		}
		t.err = nil
		t.resumable = false
		t.notice = ""
		t.mu.Unlock()

		t.mu.Lock()
		opts := t.req.Options
		if t.compatForced {
			opts.CompatibilityMode = CompatibilityForce
			opts = applyCompatibilityMode(opts)
		}
		t.mu.Unlock()
		var err error
		// A transfer starts with the requested window. In automatic
		// compatibility mode the first data-plane failure gets one immediate
		// sequential/32 KiB fallback before consuming the user's retry budget.
		for compatAttempt := 0; compatAttempt < 2; compatAttempt++ {
			activity := newActivityClock()
			attemptCtx, attemptCancel, stopWatch := armProgressWatchdog(ctx, activity, opts.NoProgressTimeout)
			if contextual, ok := t.engine.remote.(interface{ SetContext(context.Context) }); ok {
				contextual.SetContext(attemptCtx)
			}
			if t.req.Direction == Download {
				err = t.engine.download(attemptCtx, t, opts, activity)
			} else {
				err = t.engine.upload(attemptCtx, t, opts, activity)
			}
			cause := context.Cause(attemptCtx)
			attemptCancel(nil)
			stopWatch()
			if errors.Is(cause, ErrNoProgress) {
				err = ErrNoProgress
			} else if ctx.Err() != nil {
				err = context.Cause(ctx)
			}
			if err != nil {
				// A failed attempt may have been caused by a dead SFTP
				// subsystem. Drop its lease so the fallback or retry opens a
				// fresh subsystem on the shared transport, or lets the pool
				// replace a dead dedicated transport without wasting a retry.
				if aborter, ok := t.engine.remote.(abortableRemote); ok {
					aborter.AbortTransfer()
				}
			}
			if err == nil || compatAttempt > 0 || opts.CompatibilityMode != CompatibilityAuto || !canCompatibilityFallback(opts, err) {
				break
			}
			// Only server/protocol capabilities justify changing the transfer
			// shape. Local I/O and permission errors must keep the configured
			// policy and consume the normal retry path.
			t.mu.Lock()
			firstFallback := !t.compatForced
			t.compatForced = true
			t.mu.Unlock()
			opts.CompatibilityMode = CompatibilityForce
			opts = applyCompatibilityMode(opts)
			if firstFallback && t.req.OnCompatibilityFallback != nil {
				t.req.OnCompatibilityFallback()
			}
		}
		if err == nil {
			t.mu.Lock()
			t.state = StateSucceeded
			t.temp = ""
			t.resumeOffset = 0
			t.localTemp = ""
			t.remoteTemp = ""
			t.sourceSet = false
			t.finishLocked()
			t.mu.Unlock()
			return
		}

		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			t.mu.Lock()
			t.err = context.Canceled
			t.state = StateCanceled
			t.resumable = true
			t.finishLocked()
			t.mu.Unlock()
			return
		}
		if attempt == maxAttempts {
			t.mu.Lock()
			t.err = err
			t.state = StateFailed
			t.resumable = true
			t.finishLocked()
			t.mu.Unlock()
			return
		}
		t.mu.Lock()
		t.err = err
		t.state = StateRetrying
		t.mu.Unlock()
		delay := t.req.RetryDelay
		for i := 1; i < attempt && delay < 5*time.Minute; i++ {
			if delay > 2*time.Minute {
				break
			}
			delay *= 2
		}
		if delay > 5*time.Minute {
			delay = 5 * time.Minute
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			t.mu.Lock()
			t.err = context.Canceled
			t.state = StateCanceled
			t.resumable = true
			t.finishLocked()
			t.mu.Unlock()
			return
		case <-timer.C:
		}
	}
}

func (t *Task) finishLocked() {
	if !t.finished {
		t.finished = true
		close(t.done)
	}
}

func (t *Task) report(p Progress) {
	t.mu.Lock()
	t.bytes = p.Bytes
	t.total = p.Total
	fn := t.req.OnProgress
	t.mu.Unlock()
	if fn != nil {
		fn(p)
	}
}

func (t *Task) setNotice(message string) {
	t.mu.Lock()
	t.notice = message
	t.mu.Unlock()
}

func sourceSignature(info fs.FileInfo) (size, mod int64) {
	return info.Size(), info.ModTime().UnixNano()
}

func (e *Engine) download(ctx context.Context, task *Task, opts Options, activity *activityClock) (retErr error) {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	stopRemoteAbort := abortRemoteOnCancel(ctx, e.remote)
	defer stopRemoteAbort()
	info, err := e.remote.Lstat(task.req.RemotePath)
	if err != nil {
		return fmt.Errorf("检查远端文件 %q: %w", task.req.RemotePath, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrRemoteSymlink, task.req.RemotePath)
	}
	if info.IsDir() {
		return fmt.Errorf("远端路径 %q 是目录", task.req.RemotePath)
	}
	localPath, err := e.LocalPath(task.req.LocalPath)
	if err != nil {
		return err
	}
	localDir := filepath.Dir(localPath)
	if err := os.MkdirAll(localDir, 0o700); err != nil {
		return fmt.Errorf("创建本地目录: %w", err)
	}
	size, mod := sourceSignature(info)
	resumeOffset, tempName := int64(0), ""
	signatureMatch := false
	if opts.Resume {
		task.mu.Lock()
		tempName = task.localTemp
		if task.sourceSet && task.sourceSize == size && task.sourceMod == mod {
			resumeOffset = task.resumeOffset
			signatureMatch = true
		}
		task.mu.Unlock()
	}
	var reusedInfo fs.FileInfo
	if tempName != "" {
		valid := filepath.Dir(tempName) == localDir && strings.HasPrefix(filepath.Base(tempName), localTempPrefix(localPath))
		info, statErr := os.Lstat(tempName)
		if !valid || statErr != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			if valid && statErr == nil {
				_ = os.Remove(tempName)
			}
			tempName = ""
			resumeOffset = 0
			task.clearResumeState()
		} else {
			reusedInfo = info
		}
	}
	if tempName != "" && !signatureMatch {
		_ = os.Remove(tempName)
		tempName = ""
		resumeOffset = 0
		task.clearResumeState()
	}
	if tempName == "" {
		if cutoff, ok := staleTempCutoff(opts); ok {
			cleanupStaleLocalTemps(localPath, cutoff)
		}
	}

	var tmp *os.File
	createTemp := func() error {
		created, createErr := os.CreateTemp(localDir, localTempPrefix(localPath)+"*")
		if createErr != nil {
			return fmt.Errorf("创建本地临时文件: %w", createErr)
		}
		if chmodErr := created.Chmod(0o600); chmodErr != nil {
			name := created.Name()
			_ = created.Close()
			_ = os.Remove(name)
			return fmt.Errorf("设置临时文件权限: %w", chmodErr)
		}
		tmp = created
		return nil
	}

	if tempName == "" {
		if err := createTemp(); err != nil {
			return err
		}
		tempName = tmp.Name()
	} else {
		tmp, err = os.OpenFile(tempName, os.O_RDWR, 0o600)
		if err != nil && os.IsNotExist(err) {
			resumeOffset = 0
			if cutoff, ok := staleTempCutoff(opts); ok {
				cleanupStaleLocalTemps(localPath, cutoff)
			}
			if err := createTemp(); err != nil {
				return err
			}
			tempName = tmp.Name()
		} else if err != nil {
			return fmt.Errorf("打开本地临时文件: %w", err)
		} else {
			// Lstat and open are separate operations. Verify the opened file is
			// still the same regular inode so a symlink swapped into the temp
			// path cannot redirect writes to an unrelated local file.
			openedInfo, statErr := tmp.Stat()
			if statErr != nil || reusedInfo == nil || !openedInfo.Mode().IsRegular() || !os.SameFile(reusedInfo, openedInfo) {
				name := tempName
				_ = tmp.Close()
				tmp = nil
				_ = os.Remove(name)
				tempName = ""
				resumeOffset = 0
				task.clearResumeState()
				if err := createTemp(); err != nil {
					return err
				}
				tempName = tmp.Name()
			}
		}
	}
	if info, statErr := tmp.Stat(); statErr == nil && resumeOffset > info.Size() {
		resumeOffset = info.Size()
	}
	if resumeOffset < 0 || resumeOffset > size {
		resumeOffset = 0
	}
	task.mu.Lock()
	task.localTemp = tempName
	task.sourceSize = size
	task.sourceMod = mod
	task.sourceSet = true
	task.temp = tempName
	task.total = size
	task.resumeOffset = resumeOffset
	task.bytes = resumeOffset
	task.mu.Unlock()
	defer func() {
		if retErr == nil {
			return
		}
		if tmp != nil {
			_ = tmp.Close()
		}
		if preserveTemporaryFile(opts) {
			if fileInfo, statErr := os.Lstat(tempName); statErr == nil && fileInfo.Mode().IsRegular() {
				offset := fileInfo.Size()
				if offset > size {
					offset = size
				}
				if offset > 0 {
					task.mu.Lock()
					task.resumeOffset = offset
					task.bytes = offset
					task.mu.Unlock()
					return
				}
			}
		}
		_ = os.Remove(tempName)
		task.clearResumeState()
	}()
	if err := tmp.Truncate(resumeOffset); err != nil {
		return fmt.Errorf("准备断点续传偏移: %w", err)
	}
	if _, err := tmp.Seek(resumeOffset, io.SeekStart); err != nil {
		return fmt.Errorf("定位本地临时文件: %w", err)
	}

	src, err := e.remote.Open(task.req.RemotePath)
	if err != nil {
		return fmt.Errorf("打开远端文件 %q: %w", task.req.RemotePath, err)
	}
	stopWatch := closeOnCancel(ctx, src)
	var closeOnce sync.Once
	closeSource := func() {
		closeOnce.Do(func() {
			_ = src.Close()
		})
	}
	defer closeSource()
	// Closing a *sftp.File waits for concurrent ReadAt calls to release its
	// file lock. Tear down the SFTP subsystem first so a stalled sibling
	// request cannot keep an already-failed pipeline alive indefinitely.
	abortPipeline := func() {
		if aborter, ok := e.remote.(abortableRemote); ok {
			aborter.AbortTransfer()
		}
		closeSource()
	}
	defer stopWatch()
	progress := func(n int64) {
		task.report(Progress{TaskID: task.req.ID, Direction: Download, Bytes: n, Total: size})
	}
	progress(resumeOffset)
	var copyErr error
	usePipeline := opts.PerFileConcurrency > 1 && opts.CompatibilityMode != CompatibilityForce
	if readerAt, ok := src.(rangeReader); ok && usePipeline {
		gate := newAdaptiveGate(opts.PerFileConcurrency, opts.AutoConcurrency)
		copyErr = bufferedPipelineRead(ctx, readerAt, tmp, resumeOffset, size, opts, gate, opts.Limiter, activity, progress, abortPipeline)
	} else {
		if resumeOffset > 0 {
			if seeker, ok := src.(io.Seeker); ok {
				if _, err := seeker.Seek(resumeOffset, io.SeekStart); err != nil {
					copyErr = fmt.Errorf("定位远端文件: %w", err)
				}
			} else {
				resumeOffset = 0
				if err := tmp.Truncate(0); err != nil {
					copyErr = fmt.Errorf("重置本地临时文件: %w", err)
				} else if _, err := tmp.Seek(0, io.SeekStart); err != nil {
					copyErr = fmt.Errorf("定位本地临时文件: %w", err)
				} else {
					task.mu.Lock()
					task.resumeOffset = 0
					task.bytes = 0
					task.mu.Unlock()
					progress(0)
				}
			}
		}
		if copyErr == nil {
			bw := bufio.NewWriterSize(tmp, opts.LocalBufferSize)
			copyErr = sequentialCopy(ctx, bw, src, resumeOffset, size, opts, activity, progress)
			if copyErr == nil {
				if flushErr := bw.Flush(); flushErr != nil {
					copyErr = fmt.Errorf("刷新本地文件缓冲: %w", flushErr)
				}
			} else if ctx.Err() == nil {
				_ = bw.Flush()
			}
		}
	}
	stopWatch()
	if copyErr != nil {
		abortPipeline()
		return copyErr
	}
	closeSource()
	task.mu.Lock()
	task.resumeOffset = size
	task.bytes = size
	task.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	if opts.PersistenceMode == PersistenceStrict {
		if err := tmp.Sync(); err != nil {
			return fmt.Errorf("同步临时文件: %w", err)
		}
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件: %w", err)
	}
	if err := os.Rename(tempName, localPath); err != nil {
		return fmt.Errorf("原子替换本地文件: %w", err)
	}
	task.clearResumeState()
	return nil
}

func (e *Engine) upload(ctx context.Context, task *Task, opts Options, activity *activityClock) (retErr error) {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	stopRemoteAbort := abortRemoteOnCancel(ctx, e.remote)
	defer stopRemoteAbort()
	localPath, err := e.LocalPath(task.req.LocalPath)
	if err != nil {
		return err
	}
	info, err := os.Lstat(localPath)
	if err != nil {
		return fmt.Errorf("检查本地文件 %q: %w", localPath, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("拒绝上传符号链接 %q", localPath)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("本地路径 %q 不是普通文件", localPath)
	}
	size, mod := sourceSignature(info)
	src, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("打开本地文件: %w", err)
	}
	defer src.Close()

	resumeOffset, remoteTemp := int64(0), ""
	signatureMatch := false
	if opts.Resume {
		task.mu.Lock()
		remoteTemp = task.remoteTemp
		if task.sourceSet && task.sourceSize == size && task.sourceMod == mod {
			resumeOffset = task.resumeOffset
			signatureMatch = true
		}
		task.mu.Unlock()
	}
	if remoteTemp != "" && !signatureMatch {
		_ = e.remote.Remove(remoteTemp)
		remoteTemp = ""
		resumeOffset = 0
		task.clearResumeState()
	}
	fromState := remoteTemp != ""
	cleanupEarlyTemp := func() {
		if preserveTemporaryFile(opts) {
			task.mu.Lock()
			owned := remoteTemp != "" && task.remoteTemp == remoteTemp
			task.mu.Unlock()
			if owned {
				return
			}
		}
		if remoteTemp != "" {
			_ = e.remote.Remove(remoteTemp)
		}
		task.clearResumeState()
	}
	if !fromState {
		if cutoff, ok := staleTempCutoff(opts); ok {
			cleanupStaleRemoteTemps(e.remote, task.req.RemotePath, cutoff)
		}
	}
	existingSize := int64(-1)
	if fromState {
		info, statErr := e.remote.Lstat(remoteTemp)
		switch {
		case statErr == nil && info.Mode()&fs.ModeSymlink != 0:
			if err := e.remote.Remove(remoteTemp); err != nil {
				return fmt.Errorf("移除远端临时符号链接 %q: %w", remoteTemp, err)
			}
			remoteTemp = ""
			fromState = false
			resumeOffset = 0
			task.clearResumeState()
		case statErr == nil && !info.Mode().IsRegular():
			return fmt.Errorf("远端临时路径 %q 不是普通文件", remoteTemp)
		case statErr == nil:
			existingSize = info.Size()
			if info.Size() < resumeOffset {
				resumeOffset = 0
			}
		case errors.Is(statErr, fs.ErrNotExist) || os.IsNotExist(statErr):
			remoteTemp = ""
			fromState = false
			resumeOffset = 0
			task.clearResumeState()
		default:
			return fmt.Errorf("检查远端临时文件 %q: %w", remoteTemp, statErr)
		}
		if resumeOffset == 0 {
			existingSize = -1
		}
	}
	if resumeOffset < 0 || resumeOffset > size {
		resumeOffset = 0
	}

	var dst io.WriteCloser
	if !fromState {
		remoteTemp, dst, err = e.createFreshRemoteTemp(task.req.RemotePath)
		if err != nil {
			return err
		}
		existingSize = -1
	}

	usePipeline := opts.PerFileConcurrency > 1 && opts.CompatibilityMode != CompatibilityForce
	if fromState {
		var opened io.ReadWriteCloser
		if opener, ok := e.remote.(remoteFileOpener); ok {
			opened, err = opener.OpenFile(remoteTemp, os.O_WRONLY)
		}
		if err != nil && (errors.Is(err, fs.ErrNotExist) || os.IsNotExist(err)) {
			remoteTemp, dst, err = e.createFreshRemoteTemp(task.req.RemotePath)
			if err != nil {
				cleanupEarlyTemp()
				return err
			}
			fromState = false
			resumeOffset = 0
			existingSize = -1
		} else if err != nil && isSFTPUnsupported(err) {
			err = nil
			opened = nil
		} else if err != nil {
			cleanupEarlyTemp()
			return fmt.Errorf("打开远端临时文件 %q: %w", remoteTemp, err)
		} else if opened != nil {
			dst = opened
		}
	}

	if fromState && dst != nil {
		needFallback := false
		truncater, canTruncate := dst.(interface{ Truncate(int64) error })
		if !canTruncate {
			needFallback = true
		} else if resumeOffset > 0 {
			if existingSize < 0 {
				needFallback = true
			} else if err := truncater.Truncate(resumeOffset); err != nil {
				_ = dst.Close()
				cleanupEarlyTemp()
				return fmt.Errorf("截断远端临时文件: %w", err)
			}
			if !usePipeline {
				if _, seekable := dst.(io.Seeker); !seekable {
					needFallback = true
				}
			}
		} else if err := truncater.Truncate(0); err != nil {
			_ = dst.Close()
			cleanupEarlyTemp()
			return fmt.Errorf("截断远端临时文件: %w", err)
		}
		if needFallback {
			_ = dst.Close()
			dst = nil
			resumeOffset = 0
			existingSize = -1
		} else if seeker, ok := dst.(io.Seeker); ok {
			if _, err := seeker.Seek(resumeOffset, io.SeekStart); err != nil {
				_ = dst.Close()
				cleanupEarlyTemp()
				return fmt.Errorf("定位远端临时文件: %w", err)
			}
		}
	}
	if dst == nil {
		// The remote filesystem has no reusable seekable handle. Truncate the
		// already validated temporary path and restart the upload safely.
		resumeOffset = 0
		dst, err = e.remote.Create(remoteTemp)
		if err != nil {
			cleanupEarlyTemp()
			return fmt.Errorf("创建远端临时文件 %q: %w", remoteTemp, err)
		}
	}
	stopWatch := closeOnCancel(ctx, dst)
	var closeOnce sync.Once
	var closeResult error
	closeDst := func() error {
		closeOnce.Do(func() {
			if dst != nil {
				closeResult = dst.Close()
			}
		})
		return closeResult
	}
	abortPipeline := func() {
		if aborter, ok := e.remote.(abortableRemote); ok {
			aborter.AbortTransfer()
		}
		_ = closeDst()
	}
	written := resumeOffset
	task.mu.Lock()
	task.remoteTemp = remoteTemp
	task.sourceSize = size
	task.sourceMod = mod
	task.sourceSet = true
	task.temp = remoteTemp
	task.total = size
	task.resumeOffset = resumeOffset
	task.bytes = resumeOffset
	task.mu.Unlock()
	discardTemp := false
	defer func() {
		if retErr == nil {
			return
		}
		_ = closeDst()
		if !discardTemp && preserveTemporaryFile(opts) && written > 0 {
			offset := written
			if offset > size {
				offset = size
			}
			// Retry revalidates the remote temporary file before reuse. Keep
			// the resume record even when cancellation also shut down the
			// remote subsystem and a cleanup stat would be impossible.
			task.mu.Lock()
			task.resumeOffset = offset
			task.bytes = offset
			task.mu.Unlock()
			return
		}
		_ = e.remote.Remove(remoteTemp)
		task.clearResumeState()
	}()
	defer stopWatch()

	progress := func(n int64) {
		written = n
		task.report(Progress{TaskID: task.req.ID, Direction: Upload, Bytes: n, Total: size})
	}
	progress(resumeOffset)
	var copyErr error
	if writerAt, ok := dst.(rangeWriter); ok && usePipeline {
		gate := newAdaptiveGate(opts.PerFileConcurrency, opts.AutoConcurrency)
		var safe int64
		safe, copyErr = pipelineWrite(ctx, src, writerAt, resumeOffset, size, opts, gate, opts.Limiter, activity, progress, abortPipeline)
		if safe > written {
			written = safe
		}
	} else {
		if resumeOffset > 0 {
			if seeker, ok := dst.(io.Seeker); ok {
				if _, err := seeker.Seek(resumeOffset, io.SeekStart); err != nil {
					copyErr = fmt.Errorf("定位远端临时文件: %w", err)
				}
			} else {
				copyErr = fmt.Errorf("远端临时文件不支持定位，无法从 %d 字节续传", resumeOffset)
			}
		}
		if copyErr == nil {
			if _, err := src.Seek(resumeOffset, io.SeekStart); err != nil {
				copyErr = fmt.Errorf("定位本地文件: %w", err)
			}
		}
		if copyErr == nil {
			br := bufio.NewReaderSize(src, opts.LocalBufferSize)
			copyErr = sequentialCopy(ctx, dst, br, resumeOffset, size, opts, activity, progress)
			if copyErr == nil {
				written = size
			}
		}
	}
	stopWatch()
	if copyErr != nil {
		abortPipeline()
		return copyErr
	}
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	if truncater, ok := dst.(interface{ Truncate(int64) error }); ok {
		if err := truncater.Truncate(size); err != nil {
			return fmt.Errorf("截断远端临时文件: %w", err)
		}
	}
	if opts.PersistenceMode == PersistenceStrict {
		if syncer, ok := dst.(interface{ Sync() error }); ok {
			if err := syncer.Sync(); err != nil {
				if !isSFTPUnsupported(err) {
					return fmt.Errorf("同步远端临时文件: %w", err)
				}
				task.setNotice("服务端不支持严格同步，已按可用能力完成")
			}
		} else {
			task.setNotice("服务端不支持严格同步，已按可用能力完成")
		}
	}
	if err := closeDst(); err != nil {
		return fmt.Errorf("关闭远端临时文件: %w", err)
	}
	if !task.req.Overwrite {
		if _, err := e.remote.Lstat(task.req.RemotePath); err == nil {
			discardTemp = true
			_ = e.remote.Remove(remoteTemp)
			task.clearResumeState()
			return fmt.Errorf("远端目标已存在，未确认覆盖: %s", task.req.RemotePath)
		} else if !errors.Is(err, fs.ErrNotExist) && !os.IsNotExist(err) {
			discardTemp = true
			_ = e.remote.Remove(remoteTemp)
			task.clearResumeState()
			return fmt.Errorf("检查远端目标 %q: %w", task.req.RemotePath, err)
		}
	}
	var commitErr error
	if task.req.Overwrite {
		if replacer, ok := e.remote.(interface{ PosixRename(string, string) error }); ok {
			commitErr = replacer.PosixRename(remoteTemp, task.req.RemotePath)
			if commitErr == nil {
				task.clearResumeState()
				return nil
			}
			if !isSFTPUnsupported(commitErr) {
				return fmt.Errorf("原子替换远端文件: %w", commitErr)
			}
		}
	}
	commitErr = e.remote.Rename(remoteTemp, task.req.RemotePath)
	if commitErr != nil {
		return fmt.Errorf("提交远端文件: %w", commitErr)
	}
	task.clearResumeState()
	return nil
}

func (t *Task) clearResumeState() {
	t.mu.Lock()
	t.localTemp = ""
	t.remoteTemp = ""
	t.resumeOffset = 0
	t.sourceSet = false
	t.temp = ""
	t.mu.Unlock()
}

func isSFTPUnsupported(err error) bool {
	if errors.Is(err, sftp.ErrSSHFxOpUnsupported) {
		return true
	}
	var status *sftp.StatusError
	return errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxOpUnsupported
}

// DeleteOptions controls a destructive remote operation.
type DeleteOptions struct {
	Confirm   bool
	Recursive bool
}

// Delete removes a remote file or directory. Confirmation is mandatory.
// Directories are traversed with Lstat entries so a symlink is removed as a
// link and never followed to its target.
func (e *Engine) Delete(ctx context.Context, remotePath string, opt DeleteOptions) error {
	if !opt.Confirm {
		return ErrConfirmationRequired
	}
	if err := validateRemotePath(remotePath); err != nil {
		return err
	}
	return e.removeRemote(ctx, remotePath, opt.Recursive)
}

func (e *Engine) removeRemote(ctx context.Context, remotePath string, recursive bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := e.remote.Lstat(remotePath)
	if err != nil {
		return fmt.Errorf("检查远端路径 %q: %w", remotePath, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		if err := e.remote.Remove(remotePath); err != nil {
			return fmt.Errorf("删除远端路径 %q: %w", remotePath, err)
		}
		return nil
	}
	if !recursive {
		if err := e.remote.Remove(remotePath); err != nil {
			return fmt.Errorf("删除远端目录 %q（可能需要递归确认）: %w", remotePath, err)
		}
		return nil
	}
	entries, err := e.remote.ReadDir(remotePath)
	if err != nil {
		return fmt.Errorf("列出远端目录 %q: %w", remotePath, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || strings.ContainsFunc(name, unicode.IsControl) {
			return fmt.Errorf("拒绝不安全的远端目录项 %q", name)
		}
		if err := e.removeRemote(ctx, path.Join(remotePath, name), true); err != nil {
			return err
		}
	}
	if err := e.remote.Remove(remotePath); err != nil {
		return fmt.Errorf("删除远端目录 %q: %w", remotePath, err)
	}
	return nil
}

// Mkdir creates one remote directory.
func (e *Engine) Mkdir(ctx context.Context, remotePath string, perm fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateRemotePath(remotePath); err != nil {
		return err
	}
	if err := e.remote.Mkdir(remotePath, perm); err != nil {
		return fmt.Errorf("创建远端目录 %q: %w", remotePath, err)
	}
	return nil
}

// Rename renames a remote path without following symlinks.
func (e *Engine) Rename(ctx context.Context, oldPath, newPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if oldPath == newPath {
		return errors.New("新旧远端路径相同")
	}
	if err := validateRemotePath(oldPath); err != nil {
		return err
	}
	if err := validateRemotePath(newPath); err != nil {
		return err
	}
	if err := e.remote.Rename(oldPath, newPath); err != nil {
		return fmt.Errorf("重命名 %q 为 %q: %w", oldPath, newPath, err)
	}
	return nil
}

func validateRemotePath(p string) error {
	if p == "" || strings.ContainsRune(p, 0) || strings.ContainsFunc(p, unicode.IsControl) {
		return fmt.Errorf("%w: 路径为空或含控制字符", ErrInvalidPath)
	}
	clean := path.Clean(p)
	if clean == "." {
		return fmt.Errorf("%w: 路径为当前目录", ErrInvalidPath)
	}
	return nil
}

func remoteTempPath(p string) string {
	dir := path.Dir(p)
	base := path.Base(p)
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return path.Join(dir, fmt.Sprintf(".%s.mterm-%d-%d", base, os.Getpid(), time.Now().UnixNano()))
	}
	return path.Join(dir, "."+base+".mterm-"+hex.EncodeToString(buf[:]))
}

// createFreshRemoteTemp reserves a new random remote temporary file. It uses
// O_EXCL when the remote exposes POSIX-style open flags, then falls back to the
// exclusive creator and finally to the legacy Create contract for minimal
// RemoteFS implementations.
func (e *Engine) createFreshRemoteTemp(remotePath string) (string, io.WriteCloser, error) {
	for i := 0; i < 8; i++ {
		candidate := remoteTempPath(remotePath)
		if opener, ok := e.remote.(remoteFileOpener); ok {
			dst, err := opener.OpenFile(candidate, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
			if err == nil {
				return candidate, dst, nil
			}
			if isRemoteExistsError(err) {
				continue
			}
			if !isSFTPUnsupported(err) {
				return "", nil, fmt.Errorf("创建远端临时文件 %q: %w", candidate, err)
			}
		}
		if creator, ok := e.remote.(remoteExclusiveCreator); ok {
			dst, err := creator.CreateExclusive(candidate)
			if err == nil {
				return candidate, dst, nil
			}
			if isRemoteExistsError(err) {
				continue
			}
			if !isSFTPUnsupported(err) {
				return "", nil, fmt.Errorf("创建远端临时文件 %q: %w", candidate, err)
			}
		}
		info, err := e.remote.Lstat(candidate)
		switch {
		case err == nil:
			// Never reuse a candidate that already exists, including a
			// symlink. Random generation is cheap, so choose another name.
			if info.Mode()&fs.ModeSymlink != 0 || info.Mode().IsRegular() {
				continue
			}
			continue
		case errors.Is(err, fs.ErrNotExist) || os.IsNotExist(err):
		default:
			return "", nil, fmt.Errorf("检查远端临时路径 %q: %w", candidate, err)
		}
		dst, err := e.remote.Create(candidate)
		if err == nil {
			return candidate, dst, nil
		}
		if isRemoteExistsError(err) {
			continue
		}
		return "", nil, fmt.Errorf("创建远端临时文件 %q: %w", candidate, err)
	}
	return "", nil, errors.New("无法创建唯一的远端临时文件名")
}

func isRemoteExistsError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fs.ErrExist) || os.IsExist(err) {
		return true
	}
	var status *sftp.StatusError
	if errors.As(err, &status) {
		// SSH_FX_FILE_ALREADY_EXISTS (draft v4+; pkg/sftp does not export it).
		return status.Code == 11
	}
	return false
}

// closeOnCancel closes c when ctx is canceled. RemoteFS implementations are
// required to unblock a pending Read/Write when the stream is closed.
func closeOnCancel(ctx context.Context, c io.Closer) func() {
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			_ = c.Close()
		case <-done:
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			<-stopped
		})
	}
}

type abortableRemote interface {
	AbortTransfer()
}

// abortRemoteOnCancel lets an SFTP-backed RemoteFS close its own subsystem so
// a stalled read/write cannot keep a canceled transfer alive forever. Closing
// the per-task subsystem is safe while other files continue on the same SSH
// transport.
func abortRemoteOnCancel(ctx context.Context, remote RemoteFS) func() {
	aborter, ok := remote.(abortableRemote)
	if !ok {
		return func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		aborter.AbortTransfer()
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}
