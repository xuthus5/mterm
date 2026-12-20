package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain/model"
	"mterm/internal/domain/transfer"
)

type transferMainQueue struct {
	mu   sync.Mutex
	fns  []func()
	wake chan struct{}
}

func installTransferMainQueue(t *testing.T) *transferMainQueue {
	t.Helper()
	previous := runTransferOnMain
	q := &transferMainQueue{wake: make(chan struct{}, 1)}
	runTransferOnMain = q.run
	t.Cleanup(func() { runTransferOnMain = previous })
	return q
}

func (q *transferMainQueue) run(fn func()) {
	if fn == nil {
		return
	}
	q.mu.Lock()
	q.fns = append(q.fns, fn)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *transferMainQueue) drain() {
	for {
		q.mu.Lock()
		if len(q.fns) == 0 {
			q.mu.Unlock()
			return
		}
		fns := q.fns
		q.fns = nil
		q.mu.Unlock()
		for _, fn := range fns {
			fn()
		}
	}
}

func (q *transferMainQueue) waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		q.drain()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		select {
		case <-q.wake:
		case <-ticker.C:
		}
	}
}

type runtimeRemoteFS struct {
	root string

	mu         sync.Mutex
	readDelay  time.Duration
	failOffset int64
	failOnce   atomic.Bool
	failErr    error
	readStarts []int64

	activeReads atomic.Int32
	maxReads    atomic.Int32
	closed      atomic.Int32

	openGates   map[string]chan struct{}
	openStarted chan string
	readGate    chan struct{}
	readStarted chan string
}

func newRuntimeRemoteFS(t *testing.T) *runtimeRemoteFS {
	t.Helper()
	return &runtimeRemoteFS{root: t.TempDir(), openGates: map[string]chan struct{}{}}
}

func (r *runtimeRemoteFS) resolve(remotePath string) string {
	clean := path.Clean("/" + strings.TrimPrefix(remotePath, "/"))
	return filepath.Join(r.root, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
}

func (r *runtimeRemoteFS) addFile(remotePath string, data []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	local := r.resolve(remotePath)
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		panic(err)
	}
	if err := os.WriteFile(local, data, 0o600); err != nil {
		panic(err)
	}
}

func (r *runtimeRemoteFS) Lstat(remotePath string) (fs.FileInfo, error) {
	return os.Lstat(r.resolve(remotePath))
}

func (r *runtimeRemoteFS) Open(remotePath string) (io.ReadCloser, error) {
	if gate, ok := r.openGates[remotePath]; ok {
		if r.openStarted != nil {
			select {
			case r.openStarted <- remotePath:
			default:
			}
		}
		<-gate
	}
	file, err := os.Open(r.resolve(remotePath))
	if err != nil {
		return nil, err
	}
	return &runtimeReadFile{File: file, remote: r, name: remotePath}, nil
}

func (r *runtimeRemoteFS) Create(remotePath string) (io.WriteCloser, error) {
	local := r.resolve(remotePath)
	if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(local, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
}

func (r *runtimeRemoteFS) OpenFile(remotePath string, flag int) (io.ReadWriteCloser, error) {
	local := r.resolve(remotePath)
	if flag&os.O_CREATE != 0 {
		if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(local, flag, 0o600)
}

func (r *runtimeRemoteFS) Rename(oldPath, newPath string) error {
	return os.Rename(r.resolve(oldPath), r.resolve(newPath))
}

func (r *runtimeRemoteFS) PosixRename(oldPath, newPath string) error {
	return os.Rename(r.resolve(oldPath), r.resolve(newPath))
}

func (r *runtimeRemoteFS) Remove(remotePath string) error {
	return os.Remove(r.resolve(remotePath))
}

func (r *runtimeRemoteFS) Mkdir(remotePath string, perm fs.FileMode) error {
	return os.Mkdir(r.resolve(remotePath), perm)
}

func (r *runtimeRemoteFS) ReadDir(remotePath string) ([]fs.DirEntry, error) {
	return os.ReadDir(r.resolve(remotePath))
}

func (r *runtimeRemoteFS) Close() error {
	r.closed.Add(1)
	return nil
}

func (r *runtimeRemoteFS) clearReadStarts() {
	r.mu.Lock()
	r.readStarts = nil
	r.mu.Unlock()
}

func (r *runtimeRemoteFS) readStartSnapshot() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int64(nil), r.readStarts...)
}

func (r *runtimeRemoteFS) beginRead(off int64) (func(), error) {
	n := r.activeReads.Add(1)
	bumpRuntimeMax(&r.maxReads, n)
	r.mu.Lock()
	r.readStarts = append(r.readStarts, off)
	var failErr error
	if r.failOnce.Load() && off >= r.failOffset {
		failErr = r.failErr
		if failErr == nil {
			failErr = errors.New("injected read failure")
		}
		r.failOnce.Store(false)
	}
	gate := r.readGate
	started := r.readStarted
	delay := r.readDelay
	r.mu.Unlock()
	if gate != nil {
		if started != nil {
			select {
			case started <- "read":
			default:
			}
		}
		<-gate
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	return func() {
		r.activeReads.Add(-1)
	}, failErr
}

func bumpRuntimeMax(dst *atomic.Int32, n int32) {
	for {
		old := dst.Load()
		if n <= old || dst.CompareAndSwap(old, n) {
			return
		}
	}
}

type runtimeReadFile struct {
	*os.File
	remote *runtimeRemoteFS
	name   string
}

func (f *runtimeReadFile) Read(p []byte) (int, error) {
	done, failErr := f.remote.beginRead(0)
	defer done()
	if failErr != nil {
		return 0, failErr
	}
	return f.File.Read(p)
}

func (f *runtimeReadFile) ReadAt(p []byte, off int64) (int, error) {
	done, failErr := f.remote.beginRead(off)
	defer done()
	if failErr != nil {
		return 0, failErr
	}
	return f.File.ReadAt(p, off)
}

func TestFileTransferSchedulerLimitsConcurrentFiles(t *testing.T) {
	a := uiAppFixture(t)
	settings := appSettings(a)
	settings.Transfer.MaxConcurrentFiles = 2
	if err := a.services.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	q := installTransferMainQueue(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/"
	p.pathEdit.Set(p.path)
	remote := newRuntimeRemoteFS(t)
	p.fs = remote
	remote.openStarted = make(chan string, 16)
	type gateHandle struct {
		once sync.Once
		ch   chan struct{}
	}
	gates := make([]gateHandle, 4)
	release := func(i int) {
		gates[i].once.Do(func() { close(gates[i].ch) })
	}
	for i := range gates {
		gates[i].ch = make(chan struct{})
		remote.openGates[fmt.Sprintf("/f%d", i)] = gates[i].ch
		defer release(i)
		remote.addFile(fmt.Sprintf("/f%d", i), bytes.Repeat([]byte{byte('a' + i)}, 128*1024))
	}

	settings = appSettings(a)
	opts := application.TransferOptionsFromSettings(settings.Transfer)
	root := t.TempDir()
	var trs []*fileTransfer
	for i := 0; i < 4; i++ {
		eng, err := a.services.Transfer.NewEngine(root, remote)
		if err != nil {
			t.Fatal(err)
		}
		spec := &fileTransferTaskSpec{
			engine:     eng,
			remotePath: fmt.Sprintf("/f%d", i),
			localPath:  filepath.Join(root, fmt.Sprintf("out-%d", i)),
			name:       fmt.Sprintf("f%d", i),
			request: application.TransferRequest{
				Direction:  transfer.Download,
				LocalPath:  fmt.Sprintf("out-%d", i),
				RemotePath: fmt.Sprintf("/f%d", i),
				Options:    opts,
			},
		}
		tr := a.newFileTransfer(p, spec)
		a.enqueueFileTransfer(tr)
		trs = append(trs, tr)
	}

	var started []string
	for len(started) < 2 {
		select {
		case name := <-remote.openStarted:
			started = append(started, name)
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d transfers started, want 2", len(started))
		}
	}
	select {
	case name := <-remote.openStarted:
		t.Fatalf("scheduler exceeded MaxConcurrentFiles=2 and started %s", name)
	case <-time.After(80 * time.Millisecond):
	}
	if trs[0].state != transfer.StateRunning || trs[1].state != transfer.StateRunning ||
		trs[2].state != transfer.StatePending || trs[3].state != transfer.StatePending {
		t.Fatalf("initial states = [%s %s %s %s]", trs[0].state, trs[1].state, trs[2].state, trs[3].state)
	}

	release(0)
	q.waitFor(t, "first transfer to finish and third to start", func() bool {
		return trs[0].state == transfer.StateSucceeded && !trs[0].endedAt.IsZero() &&
			trs[2].state == transfer.StateRunning && trs[3].state == transfer.StatePending
	})
	select {
	case name := <-remote.openStarted:
		if name != "/f2" {
			t.Fatalf("scheduler started %s, want /f2", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing open signal for /f2")
	}
	select {
	case name := <-remote.openStarted:
		t.Fatalf("scheduler started %s while two transfers were running", name)
	case <-time.After(50 * time.Millisecond):
	}

	release(1)
	q.waitFor(t, "second transfer to finish and fourth to start", func() bool {
		return trs[1].state == transfer.StateSucceeded && !trs[1].endedAt.IsZero() &&
			trs[3].state == transfer.StateRunning
	})
	release(2)
	release(3)
	q.waitFor(t, "all transfers to finish", func() bool {
		for _, tr := range trs {
			if tr.state != transfer.StateSucceeded || tr.endedAt.IsZero() {
				return false
			}
		}
		return true
	})
	for i, tr := range trs {
		got, err := os.ReadFile(tr.local)
		want := bytes.Repeat([]byte{byte('a' + i)}, 128*1024)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("download %d content mismatch: len=%d err=%v", i, len(got), err)
		}
	}
}

func TestFileTransferRuntimeSharesGlobalLimiterAcrossFiles(t *testing.T) {
	a := uiAppFixture(t)
	settings := appSettings(a)
	settings.Transfer.MaxConcurrentFiles = 2
	settings.Transfer.AutoConcurrency = false
	settings.Transfer.MaxRequestsPerFile = 16
	settings.Transfer.MaxGlobalRequests = 16
	settings.Transfer.MemoryBudgetMiB = 8
	settings.Transfer.SFTPPacketKiB = 32
	settings.Transfer.CompatibilityMode = model.TransferCompatibilityAuto
	settings.Transfer.NoProgressSecs = 0
	if err := a.services.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	q := installTransferMainQueue(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/"
	p.pathEdit.Set(p.path)
	remote := newRuntimeRemoteFS(t)
	remote.readDelay = 8 * time.Millisecond
	p.fs = remote
	payloads := [][]byte{
		bytes.Repeat([]byte("A"), 1<<20),
		bytes.Repeat([]byte("B"), 1<<20),
	}
	remote.addFile("/f0", payloads[0])
	remote.addFile("/f1", payloads[1])
	a.sftpLocalDir = t.TempDir()

	plan, err := a.planSFTPDownload(p, []string{"f0", "f1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.tasks) != 2 {
		t.Fatalf("planned tasks = %d, want 2", len(plan.tasks))
	}
	a.executeSFTPPlan(p, plan)
	if len(a.fileTransfers) != 2 {
		t.Fatalf("queued transfers = %d, want 2", len(a.fileTransfers))
	}
	q.waitFor(t, "pipelined transfers to finish", func() bool {
		for _, tr := range a.fileTransfers {
			if tr.state != transfer.StateSucceeded || tr.endedAt.IsZero() {
				return false
			}
		}
		return true
	})
	if got := remote.maxReads.Load(); got < 2 || got > 16 {
		t.Fatalf("max concurrent reads = %d, want 2..16 with shared global limiter", got)
	}
	for i, want := range payloads {
		got, err := os.ReadFile(filepath.Join(a.sftpLocalDir, fmt.Sprintf("f%d", i)))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("download %d mismatch: len=%d err=%v", i, len(got), err)
		}
	}
}

func TestFileTransferManualRetryResumesDownload(t *testing.T) {
	a := uiAppFixture(t)
	settings := appSettings(a)
	settings.Transfer.MaxConcurrentFiles = 1
	settings.Transfer.AutoConcurrency = false
	settings.Transfer.MaxRequestsPerFile = 4
	settings.Transfer.MaxGlobalRequests = 64
	settings.Transfer.MemoryBudgetMiB = 8
	settings.Transfer.SFTPPacketKiB = 32
	settings.Transfer.Resume = true
	settings.Transfer.TempRetentionDays = 7
	settings.Transfer.MaxRetries = 0
	settings.Transfer.NoProgressSecs = 0
	settings.Transfer.CompatibilityMode = model.TransferCompatibilityAuto
	if err := a.services.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	q := installTransferMainQueue(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/"
	p.pathEdit.Set(p.path)
	remote := newRuntimeRemoteFS(t)
	payload := bytes.Repeat([]byte("resume-runtime-"), 32*1024)
	remote.addFile("/resume.bin", payload)
	remote.failOffset = 96 * 1024
	remote.failErr = os.ErrPermission
	remote.failOnce.Store(true)
	p.fs = remote
	a.sftpLocalDir = t.TempDir()

	plan, err := a.planSFTPDownload(p, []string{"resume.bin"})
	if err != nil {
		t.Fatal(err)
	}
	a.executeSFTPPlan(p, plan)
	if len(a.fileTransfers) != 1 {
		t.Fatalf("queued transfers = %d, want 1", len(a.fileTransfers))
	}
	tr := a.fileTransfers[0]
	taskBefore := tr.task
	q.waitFor(t, "first attempt to fail", func() bool {
		return tr.state == transfer.StateFailed && !tr.endedAt.IsZero()
	})
	snap := tr.task.Snapshot()
	if !snap.Resumable || snap.ResumeOffset <= 0 || snap.TempPath == "" {
		t.Fatalf("failed attempt snapshot = %+v", snap)
	}
	resumeAt := snap.ResumeOffset
	if tr.bytes <= 0 {
		t.Fatalf("UI transfer bytes after failure = %d, want resumed progress", tr.bytes)
	}
	remote.clearReadStarts()
	a.retryFileTransfer(tr)
	q.waitFor(t, "manual retry to succeed", func() bool {
		return tr.task == taskBefore && tr.state == transfer.StateSucceeded && !tr.endedAt.IsZero()
	})
	got, err := os.ReadFile(filepath.Join(a.sftpLocalDir, "resume.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: len=%d err=%v", len(got), err)
	}
	starts := remote.readStartSnapshot()
	foundResumeStart := false
	for _, off := range starts {
		if off < resumeAt {
			t.Fatalf("retry read below resumed offset %d: %v", resumeAt, starts)
		}
		if off == resumeAt {
			foundResumeStart = true
		}
	}
	if !foundResumeStart {
		t.Fatalf("retry read offsets = %v, want one at resumed offset %d", starts, resumeAt)
	}
	final := tr.task.Snapshot()
	if final.Attempts != 2 || final.Bytes != int64(len(payload)) || final.TempPath != "" {
		t.Fatalf("final snapshot = %+v", final)
	}
}

func TestFileTransferDisabledStallWatchdogKeepsTransferAlive(t *testing.T) {
	a := uiAppFixture(t)
	settings := appSettings(a)
	settings.Transfer.MaxConcurrentFiles = 1
	settings.Transfer.AutoConcurrency = false
	settings.Transfer.MaxRequestsPerFile = 1
	settings.Transfer.NoProgressSecs = 0
	settings.Transfer.MaxRetries = 0
	if err := a.services.Settings.Save(settings); err != nil {
		t.Fatal(err)
	}
	q := installTransferMainQueue(t)
	p := a.ensureFilePanel("h1")
	p.open = true
	p.path = "/"
	p.pathEdit.Set(p.path)
	remote := newRuntimeRemoteFS(t)
	payload := bytes.Repeat([]byte("stall-off-"), 8*1024)
	remote.addFile("/stall.bin", payload)
	gate := make(chan struct{})
	var gateOnce sync.Once
	defer gateOnce.Do(func() { close(gate) })
	remote.readGate = gate
	remote.readStarted = make(chan string, 1)
	p.fs = remote
	a.sftpLocalDir = t.TempDir()

	plan, err := a.planSFTPDownload(p, []string{"stall.bin"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.tasks[0].request.Options.NoProgressTimeout != 0 {
		t.Fatalf("plan NoProgressTimeout = %s, want disabled (0)", plan.tasks[0].request.Options.NoProgressTimeout)
	}
	a.executeSFTPPlan(p, plan)
	select {
	case <-remote.readStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("transfer did not reach the blocked read")
	}
	time.Sleep(350 * time.Millisecond)
	q.drain()
	if len(a.fileTransfers) != 1 || a.fileTransfers[0].state != transfer.StateRunning || !a.fileTransfers[0].endedAt.IsZero() {
		t.Fatalf("disabled stall detection ended the transfer: %+v", a.fileTransfers[0])
	}
	gateOnce.Do(func() { close(gate) })
	q.waitFor(t, "blocked transfer to finish after release", func() bool {
		return a.fileTransfers[0].state == transfer.StateSucceeded && !a.fileTransfers[0].endedAt.IsZero()
	})
	got, err := os.ReadFile(filepath.Join(a.sftpLocalDir, "stall.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: len=%d err=%v", len(got), err)
	}
}

type trackableRemoteFS struct {
	packet int
	closed atomic.Int32
}
