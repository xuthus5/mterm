package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pkgSftp "github.com/pkg/sftp"
)

var errInjected = errors.New("injected transfer failure")

type memInfo struct {
	name string
	size int64
	mode fs.FileMode
	mod  time.Time
}

func (i memInfo) Name() string       { return i.name }
func (i memInfo) Size() int64        { return i.size }
func (i memInfo) Mode() fs.FileMode  { return i.mode }
func (i memInfo) ModTime() time.Time { return i.mod }
func (i memInfo) IsDir() bool        { return i.mode.IsDir() }
func (i memInfo) Sys() any           { return nil }

type memNode struct {
	name string
	data []byte
	mode fs.FileMode
	mod  time.Time
}

type memDirEntry struct {
	name string
	mode fs.FileMode
	mod  time.Time
}

func (e memDirEntry) Name() string      { return e.name }
func (e memDirEntry) IsDir() bool       { return e.mode.IsDir() }
func (e memDirEntry) Type() fs.FileMode { return e.mode.Type() }
func (e memDirEntry) Info() (fs.FileInfo, error) {
	return memInfo{name: e.name, mode: e.mode, mod: e.mod}, nil
}

type memRemote struct {
	mu    sync.Mutex
	files map[string]memNode
	dirs  map[string]bool

	readDelay  time.Duration
	writeDelay time.Duration

	readFailAfter  int64
	readErr        error
	readAttempts   int
	readStarts     []int64
	readOffsets    []int64
	writeFailAfter int64
	writeErr       error
	writeAttempts  int
	writeStarts    []int64
	truncates      []int64

	activeReads  atomic.Int32
	maxReads     atomic.Int32
	activeWrites atomic.Int32
	maxWrites    atomic.Int32
	syncCalls    atomic.Int32
}

func newMemRemote() *memRemote {
	return &memRemote{files: map[string]memNode{}, dirs: map[string]bool{"/": true, ".": true}}
}

func (r *memRemote) addFile(name string, data []byte, mode fs.FileMode, mod time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for dir := path.Dir(name); dir != "/" && dir != "." && dir != ""; dir = path.Dir(dir) {
		r.dirs[dir] = true
	}
	if mode == 0 {
		mode = 0o644
	}
	r.files[name] = memNode{name: path.Base(name), data: append([]byte(nil), data...), mode: mode, mod: mod}
}

func (r *memRemote) fileData(name string) ([]byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	node, ok := r.files[name]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), node.data...), true
}

func (r *memRemote) Lstat(name string) (fs.FileInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if node, ok := r.files[name]; ok {
		return memInfo{name: node.name, size: int64(len(node.data)), mode: node.mode, mod: node.mod}, nil
	}
	if r.dirs[name] {
		return memInfo{name: path.Base(name), mode: fs.ModeDir | 0o755}, nil
	}
	return nil, os.ErrNotExist
}

func (r *memRemote) Open(name string) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	node, ok := r.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	r.readAttempts++
	attempt := r.readAttempts
	var failAfter int64
	var failErr error
	if attempt == 1 {
		failAfter = r.readFailAfter
		failErr = r.readErr
		if failErr == nil {
			failErr = errInjected
		}
	}
	return &memReadHandle{
		remote:    r,
		data:      append([]byte(nil), node.data...),
		attempt:   attempt,
		failAfter: failAfter,
		failErr:   failErr,
	}, nil
}

func (r *memRemote) Create(name string) (io.WriteCloser, error) {
	return r.openWrite(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
}

func (r *memRemote) OpenFile(name string, flag int) (io.ReadWriteCloser, error) {
	return r.openWrite(name, flag)
}

func (r *memRemote) openWrite(name string, flag int) (*memWriteHandle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	node, exists := r.files[name]
	if !exists && flag&os.O_CREATE == 0 {
		return nil, os.ErrNotExist
	}
	var data []byte
	mode := fs.FileMode(0o644)
	if exists {
		data = append([]byte(nil), node.data...)
		mode = node.mode
	}
	if exists && flag&os.O_TRUNC != 0 {
		data = nil
	}
	r.writeAttempts++
	attempt := r.writeAttempts
	var failAfter int64
	var failErr error
	if attempt == 1 {
		failAfter = r.writeFailAfter
		failErr = r.writeErr
		if failErr == nil {
			failErr = errInjected
		}
	}
	return &memWriteHandle{
		remote:    r,
		name:      name,
		data:      data,
		mode:      mode,
		failAfter: failAfter,
		failErr:   failErr,
		attempt:   attempt,
	}, nil
}

func (r *memRemote) Rename(oldPath, newPath string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	node, ok := r.files[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	delete(r.files, oldPath)
	node.name = path.Base(newPath)
	r.files[newPath] = node
	return nil
}

func (r *memRemote) PosixRename(oldPath, newPath string) error { return r.Rename(oldPath, newPath) }

func (r *memRemote) Remove(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.files[name]; ok {
		delete(r.files, name)
		return nil
	}
	if r.dirs[name] {
		delete(r.dirs, name)
		return nil
	}
	return os.ErrNotExist
}

func (r *memRemote) Mkdir(name string, _ fs.FileMode) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dirs[name] = true
	return nil
}

func (r *memRemote) ReadDir(name string) ([]fs.DirEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.dirs[name] {
		return nil, os.ErrNotExist
	}
	var entries []fs.DirEntry
	for p, node := range r.files {
		if path.Dir(p) == name {
			entries = append(entries, memDirEntry{name: path.Base(p), mode: node.mode, mod: node.mod})
		}
	}
	for d := range r.dirs {
		if d != name && path.Dir(d) == name {
			entries = append(entries, memDirEntry{name: path.Base(d), mode: fs.ModeDir | 0o755})
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

func (r *memRemote) enterRead() {
	n := r.activeReads.Add(1)
	updateMax(&r.maxReads, n)
}

func (r *memRemote) exitRead() { r.activeReads.Add(-1) }

func (r *memRemote) enterWrite() {
	n := r.activeWrites.Add(1)
	updateMax(&r.maxWrites, n)
}

func (r *memRemote) exitWrite() { r.activeWrites.Add(-1) }

func updateMax(dst *atomic.Int32, n int32) {
	for {
		old := dst.Load()
		if n <= old || dst.CompareAndSwap(old, n) {
			return
		}
	}
}

func (r *memRemote) recordReadStart(off int64) {
	r.mu.Lock()
	r.readStarts = append(r.readStarts, off)
	r.mu.Unlock()
}

func (r *memRemote) recordReadOffset(off int64) {
	r.mu.Lock()
	r.readOffsets = append(r.readOffsets, off)
	r.mu.Unlock()
}

func (r *memRemote) recordWriteStart(off int64) {
	r.mu.Lock()
	r.writeStarts = append(r.writeStarts, off)
	r.mu.Unlock()
}

func (r *memRemote) recordTruncate(size int64) {
	r.mu.Lock()
	r.truncates = append(r.truncates, size)
	r.mu.Unlock()
}

type memReadHandle struct {
	remote    *memRemote
	data      []byte
	offset    int64
	attempt   int
	failAfter int64
	failErr   error
	started   atomic.Bool
	closed    atomic.Bool
}

func (h *memReadHandle) recordStart() {
	h.recordStartAt(h.offset)
}

func (h *memReadHandle) recordStartAt(off int64) {
	if h.started.CompareAndSwap(false, true) {
		h.remote.recordReadStart(off)
	}
}

func (h *memReadHandle) Read(p []byte) (int, error) {
	if h.closed.Load() {
		return 0, os.ErrClosed
	}
	h.remote.enterRead()
	defer h.remote.exitRead()
	if h.remote.readDelay > 0 {
		time.Sleep(h.remote.readDelay)
	}
	if h.failAfter > 0 && h.offset >= h.failAfter {
		return 0, h.failErr
	}
	h.recordStart()
	if h.offset >= int64(len(h.data)) {
		return 0, io.EOF
	}
	if h.failAfter > 0 && h.offset+int64(len(p)) > h.failAfter {
		p = p[:h.failAfter-h.offset]
	}
	n := copy(p, h.data[h.offset:])
	h.offset += int64(n)
	return n, nil
}

func (h *memReadHandle) ReadAt(p []byte, off int64) (int, error) {
	if h.closed.Load() {
		return 0, os.ErrClosed
	}
	h.remote.enterRead()
	defer h.remote.exitRead()
	if h.remote.readDelay > 0 {
		time.Sleep(h.remote.readDelay)
	}
	h.remote.recordReadOffset(off)
	if h.failAfter > 0 && off >= h.failAfter {
		return 0, h.failErr
	}
	h.recordStartAt(off)
	if off >= int64(len(h.data)) {
		return 0, io.EOF
	}
	n := copy(p, h.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (h *memReadHandle) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		h.offset = offset
	case io.SeekCurrent:
		h.offset += offset
	case io.SeekEnd:
		h.offset = int64(len(h.data)) + offset
	default:
		return 0, errors.New("invalid seek whence")
	}
	if h.offset < 0 {
		return 0, errors.New("negative seek offset")
	}
	return h.offset, nil
}

func (h *memReadHandle) Close() error {
	h.closed.Store(true)
	return nil
}

type memWriteHandle struct {
	remote    *memRemote
	name      string
	data      []byte
	mode      fs.FileMode
	offset    int64
	written   int64
	attempt   int
	failAfter int64
	failErr   error
	started   bool
	closed    bool
	mu        sync.Mutex
}

func (h *memWriteHandle) recordStart(off int64) {
	if h.started {
		return
	}
	h.started = true
	h.remote.recordWriteStart(off)
}

func (h *memWriteHandle) writeAtLocked(p []byte, off int64) int {
	end := off + int64(len(p))
	if end > int64(len(h.data)) {
		h.data = append(h.data, make([]byte, end-int64(len(h.data)))...)
	}
	n := copy(h.data[off:], p)
	h.written += int64(n)
	return n
}

func (h *memWriteHandle) Read(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0, os.ErrClosed
	}
	if h.offset >= int64(len(h.data)) {
		return 0, io.EOF
	}
	n := copy(p, h.data[h.offset:])
	h.offset += int64(n)
	return n, nil
}

func (h *memWriteHandle) Write(p []byte) (int, error) {
	h.remote.enterWrite()
	defer h.remote.exitWrite()
	if h.remote.writeDelay > 0 {
		time.Sleep(h.remote.writeDelay)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0, os.ErrClosed
	}
	if h.failAfter > 0 && h.offset >= h.failAfter {
		return 0, h.failErr
	}
	h.recordStart(h.offset)
	n := h.writeAtLocked(p, h.offset)
	h.offset += int64(n)
	return n, nil
}

func (h *memWriteHandle) WriteAt(p []byte, off int64) (int, error) {
	h.remote.enterWrite()
	defer h.remote.exitWrite()
	if h.remote.writeDelay > 0 {
		time.Sleep(h.remote.writeDelay)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0, os.ErrClosed
	}
	if h.failAfter > 0 && off >= h.failAfter {
		return 0, h.failErr
	}
	h.recordStart(off)
	n := h.writeAtLocked(p, off)
	h.offset = off + int64(n)
	return n, nil
}

func (h *memWriteHandle) Seek(offset int64, whence int) (int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch whence {
	case io.SeekStart:
		h.offset = offset
	case io.SeekCurrent:
		h.offset += offset
	case io.SeekEnd:
		h.offset = int64(len(h.data)) + offset
	default:
		return 0, errors.New("invalid seek whence")
	}
	if h.offset < 0 {
		return 0, errors.New("negative seek offset")
	}
	return h.offset, nil
}

func (h *memWriteHandle) Truncate(size int64) error {
	h.mu.Lock()
	if size < int64(len(h.data)) {
		h.data = h.data[:size]
	} else if size > int64(len(h.data)) {
		h.data = append(h.data, make([]byte, size-int64(len(h.data)))...)
	}
	h.mu.Unlock()
	h.remote.recordTruncate(size)
	return nil
}

func (h *memWriteHandle) Sync() error {
	h.remote.syncCalls.Add(1)
	return nil
}

func (h *memWriteHandle) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.closed = true
	h.remote.mu.Lock()
	h.remote.files[h.name] = memNode{name: path.Base(h.name), data: append([]byte(nil), h.data...), mode: h.mode, mod: time.Now()}
	h.remote.mu.Unlock()
	return nil
}

func testTransferOptions(perFile int, packet int) Options {
	return Options{
		PerFileConcurrency: perFile,
		PacketSize:         packet,
		LocalBufferSize:    32 * 1024,
		AutoConcurrency:    false,
		CompatibilityMode:  CompatibilityAuto,
		PersistenceMode:    PersistencePerformance,
		MemoryBudgetBytes:  32 << 20,
		MaxGlobalRequests:  256,
	}
}

func TestPipelineDownloadUsesBoundedConcurrentReads(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("0123456789abcdef"), 32*1024)
	remote := newMemRemote()
	remote.addFile("/remote.bin", payload, 0o644, time.Now())
	remote.readDelay = 8 * time.Millisecond
	eng, err := New(root, remote)
	if err != nil {
		t.Fatal(err)
	}
	opts := testTransferOptions(5, 32*1024)
	opts.Limiter = NewLimiter(32)
	task, err := eng.NewTask(Request{
		ID: "pipeline-download", Direction: Download,
		LocalPath: "out.bin", RemotePath: "/remote.bin", Options: opts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if got := remote.maxReads.Load(); got < 2 || got > 5 {
		t.Fatalf("max concurrent reads = %d, want 2..5", got)
	}
	got, err := os.ReadFile(filepath.Join(root, "out.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: len=%d err=%v", len(got), err)
	}
}

func TestPipelineUploadUsesBoundedConcurrentWrites(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("abcdef0123456789"), 32*1024)
	if err := os.WriteFile(filepath.Join(root, "local.bin"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newMemRemote()
	remote.writeDelay = 8 * time.Millisecond
	eng, err := New(root, remote)
	if err != nil {
		t.Fatal(err)
	}
	opts := testTransferOptions(4, 32*1024)
	opts.Limiter = NewLimiter(32)
	task, err := eng.NewTask(Request{
		ID: "pipeline-upload", Direction: Upload,
		LocalPath: "local.bin", RemotePath: "/remote.bin", Options: opts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if got := remote.maxWrites.Load(); got < 2 || got > 4 {
		t.Fatalf("max concurrent writes = %d, want 2..4", got)
	}
	if got := remote.syncCalls.Load(); got != 0 {
		t.Fatalf("performance mode called Sync %d times", got)
	}
	got, ok := remote.fileData("/remote.bin")
	if !ok || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded content mismatch: len=%d ok=%v", len(got), ok)
	}
}

func TestStrictPersistenceSyncsUploadedFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local.bin"), []byte("strict payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newMemRemote()
	eng, _ := New(root, remote)
	opts := testTransferOptions(2, 32*1024)
	opts.PersistenceMode = PersistenceStrict
	task, _ := eng.NewTask(Request{ID: "strict", Direction: Upload, LocalPath: "local.bin", RemotePath: "/dest.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := task.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := remote.syncCalls.Load(); got != 1 {
		t.Fatalf("strict Sync calls = %d, want 1", got)
	}
}

type noSyncRemote struct {
	*memRemote
}

func (r *noSyncRemote) OpenFile(name string, flag int) (io.ReadWriteCloser, error) {
	f, err := r.memRemote.OpenFile(name, flag)
	if err != nil {
		return nil, err
	}
	return struct{ io.ReadWriteCloser }{ReadWriteCloser: f}, nil
}

func TestStrictPersistenceReportsMissingSyncCapability(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local.bin"), []byte("strict fallback"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := &noSyncRemote{memRemote: newMemRemote()}
	engine, err := New(root, remote)
	if err != nil {
		t.Fatal(err)
	}
	opts := testTransferOptions(1, 32*1024)
	opts.PersistenceMode = PersistenceStrict
	task, err := engine.NewTask(Request{
		ID: "strict-no-sync", Direction: Upload,
		LocalPath: "local.bin", RemotePath: "/dest.bin", Options: opts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded || snap.Notice == "" {
		t.Fatalf("snapshot=%+v err=%v, want success with missing-sync notice", snap, err)
	}
}

func TestGlobalLimiterBoundsRequestsAcrossTasks(t *testing.T) {
	root := t.TempDir()
	remote := newMemRemote()
	payload := bytes.Repeat([]byte("g"), 320*1024)
	for i := 0; i < 3; i++ {
		remote.addFile("/src"+string(rune('0'+i)), payload, 0o644, time.Now())
	}
	remote.readDelay = 8 * time.Millisecond
	eng, _ := New(root, remote)
	limiter := NewLimiter(4)
	opts := testTransferOptions(4, 32*1024)
	opts.Limiter = limiter
	tasks := make([]*Task, 3)
	for i := range tasks {
		id := string(rune('0' + i))
		tasks[i], _ = eng.NewTask(Request{
			ID: "global-" + id, Direction: Download,
			LocalPath: "out" + id, RemotePath: "/src" + id, Options: opts,
		})
		if err := tasks[i].Start(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for i, task := range tasks {
		snap, err := task.Wait(context.Background())
		if err != nil || snap.State != StateSucceeded {
			t.Fatalf("task %d: snapshot=%+v err=%v", i, snap, err)
		}
	}
	if got := remote.maxReads.Load(); got < 2 || got > 4 {
		t.Fatalf("global max concurrent reads = %d, want 2..4", got)
	}
}

func TestNoProgressWatchdogAbortsStalledDownload(t *testing.T) {
	root := t.TempDir()
	base := newMemRemote()
	base.addFile("/stall.bin", bytes.Repeat([]byte("x"), 256*1024), 0o644, time.Now())
	remote := &stallingRemote{memRemote: base}
	eng, _ := New(root, remote)
	opts := testTransferOptions(1, 32*1024)
	opts.NoProgressTimeout = 80 * time.Millisecond
	task, _ := eng.NewTask(Request{ID: "stall", Direction: Download, LocalPath: "stall.bin", RemotePath: "/stall.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	snap, err := task.Wait(waitCtx)
	if !errors.Is(err, ErrNoProgress) || snap.State != StateFailed {
		t.Fatalf("snapshot=%+v err=%v, want ErrNoProgress failure", snap, err)
	}
}

func TestNoProgressWatchdogResetsOnProgress(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("p"), 5*32*1024)
	remote := newMemRemote()
	remote.addFile("/paced.bin", payload, 0o644, time.Now())
	remote.readDelay = 60 * time.Millisecond
	eng, _ := New(root, remote)
	opts := testTransferOptions(1, 32*1024)
	opts.NoProgressTimeout = 160 * time.Millisecond
	started := time.Now()
	task, _ := eng.NewTask(Request{ID: "paced", Direction: Download, LocalPath: "paced.bin", RemotePath: "/paced.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if elapsed := time.Since(started); elapsed <= opts.NoProgressTimeout {
		t.Fatalf("test completed in %s, expected transfer to outlive the stall threshold", elapsed)
	}
}

type gatedDownloadRemote struct {
	*memRemote
	release chan struct{}
}

func (r *gatedDownloadRemote) Open(string) (io.ReadCloser, error) {
	payload := bytes.Repeat([]byte("gated"), 64*1024)
	return &gatedReadCloser{data: payload, release: r.release, closed: make(chan struct{})}, nil
}

type gatedReadCloser struct {
	data     []byte
	offset   int
	released bool
	release  <-chan struct{}
	closed   chan struct{}
	once     sync.Once
}

func (r *gatedReadCloser) Read(p []byte) (int, error) {
	select {
	case <-r.closed:
		return 0, os.ErrClosed
	default:
	}
	if r.offset == 0 {
		n := copy(p, r.data[:32*1024])
		r.offset = n
		return n, nil
	}
	if !r.released {
		select {
		case <-r.release:
			r.released = true
		case <-r.closed:
			return 0, os.ErrClosed
		}
	}
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.offset:])
	r.offset += n
	return n, nil
}

func (r *gatedReadCloser) Close() error {
	r.once.Do(func() { close(r.closed) })
	return nil
}

func TestNoProgressWatchdogDisabledKeepsTransferAlive(t *testing.T) {
	root := t.TempDir()
	base := newMemRemote()
	base.addFile("/gated.bin", bytes.Repeat([]byte("gated"), 64*1024), 0o644, time.Now())
	release := make(chan struct{})
	remote := &gatedDownloadRemote{memRemote: base, release: release}
	eng, _ := New(root, remote)
	opts := testTransferOptions(1, 32*1024)
	opts.NoProgressTimeout = 0
	task, _ := eng.NewTask(Request{ID: "stall-disabled", Direction: Download, LocalPath: "gated.bin", RemotePath: "/gated.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	if snap := task.Snapshot(); snap.State != StateRunning {
		t.Fatalf("disabled watchdog ended transfer early: %+v", snap)
	}
	close(release)
	snap, err := task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
}

func TestDownloadResumeContinuesFromPreservedOffset(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("resume-download-"), 16*1024)
	remote := newMemRemote()
	remote.addFile("/file.bin", payload, 0o644, time.Now())
	remote.readFailAfter = 96 * 1024
	eng, _ := New(root, remote)
	opts := testTransferOptions(1, 32*1024)
	opts.Resume = true
	opts.TempRetentionDays = 7
	task, _ := eng.NewTask(Request{ID: "resume-download", Direction: Download, LocalPath: "file.bin", RemotePath: "/file.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed || snap.ResumeOffset <= 0 || snap.TempPath == "" {
		t.Fatalf("first attempt snapshot=%+v err=%v", snap, err)
	}
	if _, statErr := os.Stat(snap.TempPath); statErr != nil {
		t.Fatalf("resume temp was not preserved: %v", statErr)
	}
	resumeAt := snap.ResumeOffset
	if err := task.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err = task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("retry snapshot=%+v err=%v", snap, err)
	}
	got, err := os.ReadFile(filepath.Join(root, "file.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: len=%d err=%v", len(got), err)
	}
	remote.mu.Lock()
	starts := append([]int64(nil), remote.readStarts...)
	remote.mu.Unlock()
	if len(starts) != 2 || starts[0] != 0 || starts[1] != resumeAt {
		t.Fatalf("read starts = %v, want [0 %d]", starts, resumeAt)
	}
}

func TestPipelineDownloadResumePreservesContiguousPrefix(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("pipeline-resume-"), 16*1024)
	remote := newMemRemote()
	remote.addFile("/file.bin", payload, 0o644, time.Now())
	remote.readFailAfter = 96 * 1024
	remote.readErr = os.ErrPermission
	eng, _ := New(root, remote)
	opts := testTransferOptions(4, 32*1024)
	opts.Resume = true
	opts.TempRetentionDays = 7
	task, _ := eng.NewTask(Request{ID: "pipeline-resume-download", Direction: Download, LocalPath: "file.bin", RemotePath: "/file.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed || snap.ResumeOffset != 96*1024 || snap.TempPath == "" {
		t.Fatalf("first attempt snapshot=%+v err=%v", snap, err)
	}
	resumeAt := snap.ResumeOffset
	remote.mu.Lock()
	remote.readOffsets = nil
	remote.mu.Unlock()
	if err := task.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err = task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("retry snapshot=%+v err=%v", snap, err)
	}
	got, err := os.ReadFile(filepath.Join(root, "file.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: len=%d err=%v", len(got), err)
	}
	remote.mu.Lock()
	offsets := append([]int64(nil), remote.readOffsets...)
	remote.mu.Unlock()
	if len(offsets) == 0 {
		t.Fatal("retry issued no pipeline reads")
	}
	for _, off := range offsets {
		if off < resumeAt {
			t.Fatalf("retry read below resumed offset %d: %v", resumeAt, offsets)
		}
	}
}

func TestDownloadResumeRejectsReplacedLocalTempSymlink(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("safe-local-"), 16*1024)
	remote := newMemRemote()
	remote.addFile("/file.bin", payload, 0o644, time.Now())
	remote.readFailAfter = 64 * 1024
	eng, _ := New(root, remote)
	opts := testTransferOptions(1, 32*1024)
	opts.Resume = true
	opts.TempRetentionDays = 7
	task, _ := eng.NewTask(Request{ID: "symlink-local-temp", Direction: Download, LocalPath: "file.bin", RemotePath: "/file.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.TempPath == "" {
		t.Fatalf("first attempt snapshot=%+v err=%v", snap, err)
	}
	victim := filepath.Join(root, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(snap.TempPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, snap.TempPath); err != nil {
		t.Fatal(err)
	}
	if err := task.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err = task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("retry snapshot=%+v err=%v", snap, err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Fatalf("symlink target was modified: %q", got)
	}
	got, err := os.ReadFile(filepath.Join(root, "file.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: len=%d err=%v", len(got), err)
	}
	remote.mu.Lock()
	starts := append([]int64(nil), remote.readStarts...)
	remote.mu.Unlock()
	if len(starts) < 2 || starts[1] != 0 {
		t.Fatalf("unsafe temp was not restarted from zero: %v", starts)
	}
}

func TestDownloadImmediateCleanupDiscardsResumeProgress(t *testing.T) {
	root := t.TempDir()
	remote := newMemRemote()
	remote.addFile("/file.bin", bytes.Repeat([]byte("q"), 256*1024), 0o644, time.Now())
	remote.readFailAfter = 96 * 1024
	eng, _ := New(root, remote)
	opts := testTransferOptions(1, 32*1024)
	opts.Resume = true
	opts.TempRetentionDays = 0
	task, _ := eng.NewTask(Request{ID: "immediate-cleanup", Direction: Download, LocalPath: "file.bin", RemotePath: "/file.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed || snap.ResumeOffset != 0 || snap.TempPath != "" {
		t.Fatalf("snapshot=%+v err=%v, want immediate cleanup", snap, err)
	}
	matches, _ := filepath.Glob(filepath.Join(root, ".*.mterm-*"))
	if len(matches) != 0 {
		t.Fatalf("temporary files left with retention=0: %v", matches)
	}
	if err := task.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	if snap, err = task.Wait(context.Background()); err != nil || snap.State != StateSucceeded {
		t.Fatalf("retry snapshot=%+v err=%v", snap, err)
	}
	remote.mu.Lock()
	starts := append([]int64(nil), remote.readStarts...)
	remote.mu.Unlock()
	if len(starts) != 2 || starts[1] != 0 {
		t.Fatalf("read starts = %v, want restart at zero", starts)
	}
}

func TestUploadResumeTruncatesUnsafeTailAndContinues(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("resume-upload-"), 16*1024)
	if err := os.WriteFile(filepath.Join(root, "local.bin"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newMemRemote()
	remote.writeFailAfter = 96 * 1024
	remote.writeErr = os.ErrPermission
	eng, _ := New(root, remote)
	opts := testTransferOptions(4, 32*1024)
	opts.Resume = true
	opts.TempRetentionDays = 7
	task, _ := eng.NewTask(Request{ID: "resume-upload", Direction: Upload, LocalPath: "local.bin", RemotePath: "/dest.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed || snap.ResumeOffset <= 0 || snap.TempPath == "" {
		t.Fatalf("first attempt snapshot=%+v err=%v", snap, err)
	}
	resumeAt := snap.ResumeOffset
	if err := task.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err = task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("retry snapshot=%+v err=%v", snap, err)
	}
	got, ok := remote.fileData("/dest.bin")
	if !ok || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded content mismatch: len=%d ok=%v", len(got), ok)
	}
	remote.mu.Lock()
	truncates := append([]int64(nil), remote.truncates...)
	starts := append([]int64(nil), remote.writeStarts...)
	remote.mu.Unlock()
	foundResumeTruncate := false
	for _, size := range truncates {
		if size == resumeAt {
			foundResumeTruncate = true
		}
	}
	if !foundResumeTruncate {
		t.Fatalf("truncate calls = %v, want resume offset %d", truncates, resumeAt)
	}
	if len(starts) < 2 || starts[1] < resumeAt {
		t.Fatalf("write starts = %v, want second attempt at >= %d", starts, resumeAt)
	}
}

func TestUploadResumeRejectsReplacedRemoteTempSymlink(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("safe-remote-"), 16*1024)
	if err := os.WriteFile(filepath.Join(root, "local.bin"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newMemRemote()
	remote.addFile("/victim.bin", []byte("keep"), 0o644, time.Now())
	remote.writeFailAfter = 64 * 1024
	remote.writeErr = os.ErrPermission
	eng, _ := New(root, remote)
	opts := testTransferOptions(4, 32*1024)
	opts.Resume = true
	opts.TempRetentionDays = 7
	task, _ := eng.NewTask(Request{ID: "symlink-remote-temp", Direction: Upload, LocalPath: "local.bin", RemotePath: "/dest.bin", Options: opts})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.TempPath == "" {
		t.Fatalf("first attempt snapshot=%+v err=%v", snap, err)
	}
	remote.mu.Lock()
	remote.files[snap.TempPath] = memNode{name: path.Base(snap.TempPath), data: []byte("/victim.bin"), mode: fs.ModeSymlink | 0o777}
	remote.mu.Unlock()
	if err := task.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err = task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("retry snapshot=%+v err=%v", snap, err)
	}
	if got, _ := remote.fileData("/victim.bin"); string(got) != "keep" {
		t.Fatalf("remote symlink target was modified: %q", got)
	}
	got, ok := remote.fileData("/dest.bin")
	if !ok || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded content mismatch: len=%d ok=%v", len(got), ok)
	}
}

func TestCompatibilityFallbackPersistsAcrossRetries(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("compat-"), 32*1024)
	if err := os.WriteFile(filepath.Join(root, "local.bin"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := &compatRemote{memRemote: newMemRemote(), failSequentialOnce: true}
	eng, _ := New(root, remote)
	opts := testTransferOptions(4, 64*1024)
	opts.AutoConcurrency = false
	opts.Limiter = NewLimiter(32)
	fallbacks := 0
	task, _ := eng.NewTask(Request{
		ID: "compat", Direction: Upload, LocalPath: "local.bin", RemotePath: "/dest.bin",
		MaxRetries: 1, RetryDelay: time.Millisecond, Options: opts,
		OnCompatibilityFallback: func() { fallbacks++ },
	})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if snap.Attempts != 2 || fallbacks != 1 {
		t.Fatalf("attempts=%d fallbacks=%d, want 2/1", snap.Attempts, fallbacks)
	}
	got, ok := remote.fileData("/dest.bin")
	if !ok || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded content mismatch: len=%d ok=%v", len(got), ok)
	}
}

func TestStaleTemporaryCleanupSkipsFreshAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "file.bin")
	prefix := localTempPrefix(target)
	old := time.Now().Add(-10 * 24 * time.Hour)
	cutoff := time.Now().Add(-3 * 24 * time.Hour)
	if err := os.WriteFile(filepath.Join(dir, prefix+"old"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, prefix+"old"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, prefix+"fresh"), []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("victim"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, prefix+"link")); err != nil {
		t.Fatal(err)
	}
	cleanupStaleLocalTemps(target, cutoff)
	if _, err := os.Stat(filepath.Join(dir, prefix+"old")); !os.IsNotExist(err) {
		t.Fatalf("stale local temp was not removed: %v", err)
	}
	for _, name := range []string{prefix + "fresh", prefix + "link", "victim"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s was removed: %v", name, err)
		}
	}

	remote := newMemRemote()
	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	freshTime := time.Now()
	remote.addFile("/dir/.file.bin.mterm-old", []byte("old"), 0o644, oldTime)
	remote.addFile("/dir/.file.bin.mterm-fresh", []byte("fresh"), 0o644, freshTime)
	remote.addFile("/dir/.file.bin.mterm-link", []byte("/dir/victim"), fs.ModeSymlink|0o777, oldTime)
	remote.addFile("/dir/victim", []byte("victim"), 0o644, oldTime)
	cleanupStaleRemoteTemps(remote, "/dir/file.bin", cutoff)
	for _, name := range []string{"/dir/.file.bin.mterm-old"} {
		if _, err := remote.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("stale remote temp %s was not removed: %v", name, err)
		}
	}
	for _, name := range []string{"/dir/.file.bin.mterm-fresh", "/dir/.file.bin.mterm-link", "/dir/victim"} {
		if _, err := remote.Lstat(name); err != nil {
			t.Fatalf("%s was removed: %v", name, err)
		}
	}
}

func TestLimiterCapacityHonorsMemoryAndGlobalRequestLimits(t *testing.T) {
	opts := Options{
		MaxGlobalRequests: 256,
		MemoryBudgetBytes: 8 << 20,
		PacketSize:        128 * 1024,
	}
	if got := limiterCapacityFor(opts); got != 64 {
		t.Fatalf("memory-limited capacity = %d, want 64", got)
	}
	opts.MaxGlobalRequests = 32
	if got := limiterCapacityFor(opts); got != 32 {
		t.Fatalf("request-limited capacity = %d, want 32", got)
	}
}

type abortRaceRemote struct {
	*memRemote
	aborted   chan struct{}
	abortOnce sync.Once
}

type abortRaceReader struct {
	remote *abortRaceRemote
	mu     sync.RWMutex
}

func (r *abortRaceReader) ReadAt(p []byte, off int64) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if off == 0 {
		<-r.remote.aborted
		return 0, os.ErrClosed
	}
	return 0, os.ErrPermission
}

func (r *abortRaceReader) Read(p []byte) (int, error) {
	return r.ReadAt(p, 0)
}

func (r *abortRaceReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return nil
}

func (r *abortRaceRemote) Open(string) (io.ReadCloser, error) {
	return &abortRaceReader{remote: r}, nil
}

func (r *abortRaceRemote) AbortTransfer() {
	r.abortOnce.Do(func() { close(r.aborted) })
}

func TestPipelineFailureAbortsBlockedSFTPHandle(t *testing.T) {
	remote := &abortRaceRemote{memRemote: newMemRemote(), aborted: make(chan struct{})}
	remote.addFile("/blocked.bin", bytes.Repeat([]byte{'x'}, 128*1024), 0o644, time.Now())
	root := t.TempDir()
	engine, err := New(root, remote)
	if err != nil {
		t.Fatal(err)
	}
	opts := testTransferOptions(2, 32*1024)
	opts.NoProgressTimeout = 0
	opts.Resume = false
	opts.Limiter = NewLimiter(4)
	task, err := engine.NewTask(Request{
		ID: "abort-pipeline", Direction: Download,
		LocalPath: "out.bin", RemotePath: "/blocked.bin", Options: opts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan Snapshot, 1)
	go func() {
		snap, _ := task.Wait(context.Background())
		done <- snap
	}()
	select {
	case snap := <-done:
		if snap.State != StateFailed || !errors.Is(task.Error(), os.ErrPermission) {
			t.Fatalf("snapshot=%+v err=%v, want permission failure", snap, task.Error())
		}
	case <-time.After(2 * time.Second):
		remote.AbortTransfer()
		t.Fatal("pipeline failure did not abort a blocked sibling SFTP read")
	}
}

type abortOpenRemote struct {
	*memRemote
	blocked   chan struct{}
	abortOnce sync.Once
	aborted   atomic.Bool
}

func (r *abortOpenRemote) Lstat(string) (fs.FileInfo, error) {
	<-r.blocked
	if r.aborted.Load() {
		return nil, os.ErrClosed
	}
	return nil, errors.New("remote open was released without abort")
}

func (r *abortOpenRemote) AbortTransfer() {
	r.abortOnce.Do(func() {
		r.aborted.Store(true)
		close(r.blocked)
	})
}

func TestNoProgressAbortsBlockedRemoteOpen(t *testing.T) {
	remote := &abortOpenRemote{memRemote: newMemRemote(), blocked: make(chan struct{})}
	root := t.TempDir()
	engine, err := New(root, remote)
	if err != nil {
		t.Fatal(err)
	}
	opts := testTransferOptions(1, 32*1024)
	opts.NoProgressTimeout = 80 * time.Millisecond
	opts.Limiter = NewLimiter(4)
	task, err := engine.NewTask(Request{
		ID: "abort-open", Direction: Download,
		LocalPath: "out.bin", RemotePath: "/blocked.bin", Options: opts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var snap Snapshot
	var waitErr error
	go func() {
		snap, waitErr = task.Wait(context.Background())
		close(done)
	}()
	select {
	case <-done:
		if snap.State != StateFailed || !errors.Is(waitErr, ErrNoProgress) || !remote.aborted.Load() {
			t.Fatalf("snapshot=%+v err=%v aborted=%t, want no-progress failure", snap, waitErr, remote.aborted.Load())
		}
	case <-time.After(2 * time.Second):
		remote.AbortTransfer()
		t.Fatal("no-progress watchdog did not abort a blocked remote open")
	}
}

type abortableMemRemote struct {
	*memRemote
	aborted atomic.Bool
}

func (r *abortableMemRemote) Lstat(name string) (fs.FileInfo, error) {
	if r.aborted.Load() {
		return nil, os.ErrClosed
	}
	return r.memRemote.Lstat(name)
}

func (r *abortableMemRemote) AbortTransfer() {
	r.aborted.Store(true)
}

func TestCanceledUploadPreservesResumeStateWithoutRemoteStat(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("cancel-upload-"), 32*1024)
	if err := os.WriteFile(filepath.Join(root, "local.bin"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := &abortableMemRemote{memRemote: newMemRemote()}
	remote.writeDelay = 5 * time.Millisecond
	engine, err := New(root, remote)
	if err != nil {
		t.Fatal(err)
	}
	opts := testTransferOptions(1, 32*1024)
	opts.Resume = true
	opts.TempRetentionDays = 7
	opts.Limiter = NewLimiter(4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task, err := engine.NewTask(Request{
		ID: "cancel-upload", Direction: Upload,
		LocalPath: "local.bin", RemotePath: "/dest.bin", Options: opts,
		OnProgress: func(p Progress) {
			if p.Bytes >= 32*1024 && p.Bytes < p.Total {
				cancel()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if !errors.Is(err, context.Canceled) || snap.State != StateCanceled {
		t.Fatalf("snapshot=%+v err=%v, want canceled task", snap, err)
	}
	if snap.ResumeOffset <= 0 || snap.TempPath == "" {
		t.Fatalf("canceled upload lost resume state: %+v", snap)
	}
}

type stallingRemote struct {
	*memRemote
}

func (r *stallingRemote) Open(string) (io.ReadCloser, error) {
	return &stallingReadCloser{closed: make(chan struct{}), first: bytes.Repeat([]byte("x"), 32*1024)}, nil
}

type stallingReadCloser struct {
	closed chan struct{}
	once   sync.Once
	first  []byte
	served bool
}

func (r *stallingReadCloser) Read(p []byte) (int, error) {
	if !r.served {
		r.served = true
		return copy(p, r.first), nil
	}
	select {
	case <-r.closed:
		return 0, os.ErrClosed
	case <-time.After(2 * time.Second):
		return 0, errInjected
	}
}

func (r *stallingReadCloser) Close() error {
	r.once.Do(func() { close(r.closed) })
	return nil
}

type compatRemote struct {
	*memRemote
	failSequentialOnce bool
	mu                 sync.Mutex
}

func (r *compatRemote) OpenFile(name string, flag int) (io.ReadWriteCloser, error) {
	f, err := r.memRemote.OpenFile(name, flag)
	if err != nil {
		return nil, err
	}
	return &compatWriter{memWriteHandle: f.(*memWriteHandle), remote: r}, nil
}

type compatWriter struct {
	*memWriteHandle
	remote *compatRemote
}

func (w *compatWriter) Write(p []byte) (int, error) {
	if len(p) > 32*1024 {
		return 0, pkgSftp.ErrSSHFxOpUnsupported
	}
	w.remote.mu.Lock()
	fail := w.remote.failSequentialOnce
	if fail {
		w.remote.failSequentialOnce = false
	}
	w.remote.mu.Unlock()
	if fail {
		return 0, errInjected
	}
	return w.memWriteHandle.Write(p)
}

func (w *compatWriter) WriteAt(p []byte, off int64) (int, error) {
	if len(p) > 32*1024 {
		return 0, pkgSftp.ErrSSHFxOpUnsupported
	}
	return w.memWriteHandle.WriteAt(p, off)
}

func TestTransferOptionsRejectUnsafeValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
		want int
	}{
		{name: "zero", opts: Options{PerFileConcurrency: 0, PacketSize: 0, CompatibilityMode: CompatibilityAuto}, want: 1},
		{name: "too-large", opts: Options{PerFileConcurrency: 999, PacketSize: 1 << 20, CompatibilityMode: CompatibilityAuto}, want: 256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeOptions(tc.opts)
			if got.PerFileConcurrency != tc.want {
				t.Fatalf("PerFileConcurrency=%d, want %d", got.PerFileConcurrency, tc.want)
			}
			if got.PacketSize < 8*1024 || got.PacketSize > 256*1024 {
				t.Fatalf("PacketSize=%d out of bounds", got.PacketSize)
			}
		})
	}
	force := normalizeOptions(Options{PerFileConcurrency: 64, PacketSize: 128 * 1024, AutoConcurrency: true, CompatibilityMode: CompatibilityForce})
	if force.PerFileConcurrency != 1 || force.PacketSize != defaultPacketSize || force.AutoConcurrency {
		t.Fatalf("forced compatibility options = %+v", force)
	}
}

var _ = strings.Builder{}
