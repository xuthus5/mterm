package fakes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	pathpkg "path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mterm/internal/application"
)

// SSHClient is a no-op authenticated transport fake.
type SSHClient struct {
	TransportRef *Transport
	mu           sync.Mutex
	Closed       bool
	CloseCount   int
	CloseFunc    func() error
}

func (c *SSHClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Closed = true
	c.CloseCount++
	if c.CloseFunc != nil {
		return c.CloseFunc()
	}
	if c.TransportRef != nil {
		return c.TransportRef.Close()
	}
	return nil
}

func (c *SSHClient) Transport() application.SSHTransport {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.TransportRef == nil {
		c.TransportRef = &Transport{}
	}
	return c.TransportRef
}

// RemoteExec records non-PTY executions and returns configured results.
type RemoteExec struct {
	mu         sync.Mutex
	Calls      []application.RemoteExecRequest
	Transports []application.SSHTransport
	ExecFunc   func(context.Context, application.SSHTransport, application.RemoteExecRequest) (application.RemoteExecOutput, error)
}

func (r *RemoteExec) Exec(ctx context.Context, transport application.SSHTransport, req application.RemoteExecRequest) (application.RemoteExecOutput, error) {
	r.mu.Lock()
	r.Calls = append(r.Calls, req)
	r.Transports = append(r.Transports, transport)
	fn := r.ExecFunc
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, transport, req)
	}
	return application.RemoteExecOutput{Stdout: []byte("ok"), StdoutBytes: 2, Encoding: "utf-8", Duration: time.Millisecond}, nil
}

// TunnelManagerFake is an in-memory application.TunnelManager.
type TunnelManagerFake struct {
	mu            sync.Mutex
	SnapshotsList []application.TunnelSnapshot
	StartCalls    []application.TunnelConfig
	StopCalls     []string
	Closed        bool
	StartFunc     func(context.Context, application.TunnelConfig) (application.TunnelSnapshot, error)
	StopFunc      func(string) error
	CloseFunc     func() error
}

func (m *TunnelManagerFake) Start(ctx context.Context, cfg application.TunnelConfig) (application.TunnelSnapshot, error) {
	m.mu.Lock()
	m.StartCalls = append(m.StartCalls, cfg)
	fn := m.StartFunc
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, cfg)
	}
	snapshot := application.TunnelSnapshot{
		ID: cfg.ID, ProfileID: cfg.ProfileID, Name: cfg.Name, Protocol: cfg.Protocol,
		Listen: net.JoinHostPort(cfg.ListenHost, strconv.Itoa(cfg.ListenPort)), Target: cfg.TargetHost, State: "running",
	}
	m.mu.Lock()
	m.SnapshotsList = append(m.SnapshotsList, snapshot)
	m.mu.Unlock()
	return snapshot, nil
}

func (m *TunnelManagerFake) Stop(id string) error {
	m.mu.Lock()
	m.StopCalls = append(m.StopCalls, id)
	fn := m.StopFunc
	kept := m.SnapshotsList[:0]
	for _, snapshot := range m.SnapshotsList {
		if snapshot.ID != id {
			kept = append(kept, snapshot)
		}
	}
	m.SnapshotsList = kept
	m.mu.Unlock()
	if fn != nil {
		return fn(id)
	}
	return nil
}

func (m *TunnelManagerFake) Close() error {
	m.mu.Lock()
	m.Closed = true
	m.SnapshotsList = nil
	fn := m.CloseFunc
	m.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

func (m *TunnelManagerFake) Snapshots() []application.TunnelSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]application.TunnelSnapshot(nil), m.SnapshotsList...)
}

// TunnelPortFake implements application.TunnelPort.
type TunnelPortFake struct {
	mu       sync.Mutex
	Managers []*TunnelManagerFake
	NewFunc  func(application.SSHTransport) (application.TunnelManager, error)
}

func (p *TunnelPortFake) NewManager(transport application.SSHTransport) (application.TunnelManager, error) {
	p.mu.Lock()
	fn := p.NewFunc
	p.mu.Unlock()
	if fn != nil {
		return fn(transport)
	}
	manager := &TunnelManagerFake{}
	p.mu.Lock()
	p.Managers = append(p.Managers, manager)
	p.mu.Unlock()
	return manager, nil
}

type memoryNode struct {
	isDir bool
	data  []byte
	mode  fs.FileMode
	mod   time.Time
}

// MemorySFTP is a deterministic in-memory SFTP implementation for tests.
type MemorySFTP struct {
	mu             sync.Mutex
	Files          map[string]memoryNode
	Cwd            string
	OpenErr        error
	BlockReadDirCh chan struct{}
	ReadDirStarted chan struct{}
}

func NewMemorySFTP() *MemorySFTP {
	now := time.Unix(1_700_000_000, 0).UTC()
	return &MemorySFTP{
		Files: map[string]memoryNode{
			"/": {isDir: true, mode: fs.ModeDir | 0o755, mod: now},
		},
		Cwd: "/home/user",
	}
}

func (s *MemorySFTP) SeedDir(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureParentsLocked(name)
	s.Files[cleanMemoryPath(s.Cwd, name)] = memoryNode{
		isDir: true, mode: fs.ModeDir | 0o755, mod: time.Unix(1_700_000_000, 0).UTC(),
	}
}

func (s *MemorySFTP) SeedFile(name string, data []byte, mode fs.FileMode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureParentsLocked(name)
	cleaned := cleanMemoryPath(s.Cwd, name)
	if mode == 0 {
		mode = 0o644
	}
	s.Files[cleaned] = memoryNode{
		data: append([]byte(nil), data...), mode: mode, mod: time.Unix(1_700_000_000, 0).UTC(),
	}
}

func (s *MemorySFTP) ensureParentsLocked(name string) {
	cleaned := cleanMemoryPath(s.Cwd, name)
	parent := pathpkg.Dir(cleaned)
	for parent != "/" && parent != "." {
		if _, ok := s.Files[parent]; !ok {
			s.Files[parent] = memoryNode{
				isDir: true, mode: fs.ModeDir | 0o755, mod: time.Unix(1_700_000_000, 0).UTC(),
			}
		}
		parent = pathpkg.Dir(parent)
	}
}

func (s *MemorySFTP) Open(ctx context.Context, transport application.SSHTransport, packetSize int) (application.SFTPClient, error) {
	s.mu.Lock()
	err := s.OpenErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &MemorySFTPClient{fs: s, closedCh: make(chan struct{})}, nil
}

func (s *MemorySFTP) IsLogicalError(err error) bool { return true }
func (s *MemorySFTP) Owner(info fs.FileInfo) string {
	if info == nil {
		return ""
	}
	return "1000:1000"
}

func cleanMemoryPath(cwd, name string) string {
	if name == "" {
		name = "/"
	}
	if !pathpkg.IsAbs(name) {
		name = pathpkg.Join(cwd, name)
	}
	return pathpkg.Clean(name)
}

type MemorySFTPClient struct {
	fs       *MemorySFTP
	mu       sync.Mutex
	closed   bool
	closedCh chan struct{}
	once     sync.Once
}

func (c *MemorySFTPClient) checkOpen() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return os.ErrClosed
	}
	return nil
}

func (c *MemorySFTPClient) Getwd() (string, error) {
	if err := c.checkOpen(); err != nil {
		return "", err
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	return c.fs.Cwd, nil
}

func (c *MemorySFTPClient) Lstat(name string) (fs.FileInfo, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	cleaned := cleanMemoryPath(c.fs.Cwd, name)
	node, ok := c.fs.Files[cleaned]
	if !ok {
		return nil, &fs.PathError{Op: "lstat", Path: name, Err: os.ErrNotExist}
	}
	return memoryFileInfo{name: pathpkg.Base(cleaned), node: node}, nil
}

func (c *MemorySFTPClient) Open(name string) (io.ReadCloser, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	cleaned := cleanMemoryPath(c.fs.Cwd, name)
	node, ok := c.fs.Files[cleaned]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: os.ErrNotExist}
	}
	if node.isDir {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errors.New("is a directory")}
	}
	return io.NopCloser(bytes.NewReader(append([]byte(nil), node.data...))), nil
}

type memoryFileWriter struct {
	fs     *MemorySFTP
	path   string
	buf    bytes.Buffer
	closed bool
	mu     sync.Mutex
}

func (w *memoryFileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	return w.buf.Write(p)
}

func (w *memoryFileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	w.fs.mu.Lock()
	defer w.fs.mu.Unlock()
	data := append([]byte(nil), w.buf.Bytes()...)
	w.fs.Files[w.path] = memoryNode{
		data: data, mode: 0o644, mod: time.Now().UTC(),
	}
	return nil
}

func (c *MemorySFTPClient) Create(name string) (io.WriteCloser, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	c.fs.mu.Lock()
	cleaned := cleanMemoryPath(c.fs.Cwd, name)
	parent := pathpkg.Dir(cleaned)
	parentNode, ok := c.fs.Files[parent]
	if !ok || !parentNode.isDir {
		c.fs.mu.Unlock()
		return nil, &fs.PathError{Op: "create", Path: name, Err: os.ErrNotExist}
	}
	c.fs.mu.Unlock()
	return &memoryFileWriter{fs: c.fs, path: cleaned}, nil
}

func (c *MemorySFTPClient) CreateExclusive(name string) (io.WriteCloser, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	c.fs.mu.Lock()
	cleaned := cleanMemoryPath(c.fs.Cwd, name)
	if _, exists := c.fs.Files[cleaned]; exists {
		c.fs.mu.Unlock()
		return nil, &fs.PathError{Op: "create", Path: name, Err: os.ErrExist}
	}
	c.fs.mu.Unlock()
	return &memoryFileWriter{fs: c.fs, path: cleaned}, nil
}

func (c *MemorySFTPClient) Rename(oldPath, newPath string) error {
	return c.PosixRename(oldPath, newPath)
}

func (c *MemorySFTPClient) PosixRename(oldPath, newPath string) error {
	if err := c.checkOpen(); err != nil {
		return err
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	oldClean := cleanMemoryPath(c.fs.Cwd, oldPath)
	newClean := cleanMemoryPath(c.fs.Cwd, newPath)
	node, ok := c.fs.Files[oldClean]
	if !ok {
		return &fs.PathError{Op: "rename", Path: oldPath, Err: os.ErrNotExist}
	}
	parent := c.fs.Files[pathpkg.Dir(newClean)]
	if !parent.isDir {
		return &fs.PathError{Op: "rename", Path: newPath, Err: os.ErrNotExist}
	}
	delete(c.fs.Files, oldClean)
	c.fs.Files[newClean] = node
	return nil
}

func (c *MemorySFTPClient) Remove(name string) error {
	if err := c.checkOpen(); err != nil {
		return err
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	cleaned := cleanMemoryPath(c.fs.Cwd, name)
	node, ok := c.fs.Files[cleaned]
	if !ok {
		return &fs.PathError{Op: "remove", Path: name, Err: os.ErrNotExist}
	}
	if node.isDir {
		for path := range c.fs.Files {
			if path != cleaned && strings.HasPrefix(path, cleaned+"/") {
				return &fs.PathError{Op: "remove", Path: name, Err: errors.New("directory not empty")}
			}
		}
	}
	delete(c.fs.Files, cleaned)
	return nil
}

func (c *MemorySFTPClient) Mkdir(name string, perm fs.FileMode) error {
	if err := c.checkOpen(); err != nil {
		return err
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	cleaned := cleanMemoryPath(c.fs.Cwd, name)
	if _, exists := c.fs.Files[cleaned]; exists {
		return &fs.PathError{Op: "mkdir", Path: name, Err: os.ErrExist}
	}
	c.fs.Files[cleaned] = memoryNode{isDir: true, mode: fs.ModeDir | perm, mod: time.Now().UTC()}
	return nil
}

func (c *MemorySFTPClient) ReadDir(name string) ([]fs.DirEntry, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	c.fs.mu.Lock()
	block := c.fs.BlockReadDirCh
	started := c.fs.ReadDirStarted
	c.fs.mu.Unlock()
	if block != nil {
		if started != nil {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		select {
		case <-block:
		case <-c.closedCh:
		}
		if err := c.checkOpen(); err != nil {
			return nil, err
		}
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	cleaned := cleanMemoryPath(c.fs.Cwd, name)
	node, ok := c.fs.Files[cleaned]
	if !ok || !node.isDir {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: os.ErrNotExist}
	}
	var entries []fs.DirEntry
	for path, item := range c.fs.Files {
		if path == cleaned || pathpkg.Dir(path) != cleaned {
			continue
		}
		entries = append(entries, memoryDirEntry{name: pathpkg.Base(path), node: item})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

func (c *MemorySFTPClient) OpenFile(name string, flag int) (io.ReadWriteCloser, error) {
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	cleaned := cleanMemoryPath(c.fs.Cwd, name)
	node, exists := c.fs.Files[cleaned]
	if exists && node.isDir {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errors.New("is a directory")}
	}
	if exists && flag&os.O_EXCL != 0 && flag&os.O_CREATE != 0 {
		return nil, &fs.PathError{Op: "open", Path: name, Err: os.ErrExist}
	}
	if !exists && flag&os.O_CREATE == 0 {
		return nil, &fs.PathError{Op: "open", Path: name, Err: os.ErrNotExist}
	}
	mode := fs.FileMode(0o644)
	var data []byte
	if exists {
		mode = node.mode
		if flag&os.O_TRUNC == 0 {
			data = append([]byte(nil), node.data...)
		}
	}
	pos := 0
	if flag&os.O_APPEND != 0 {
		pos = len(data)
	}
	file := &memoryOpenFile{fs: c.fs, path: cleaned, mode: mode, data: data, pos: pos}
	if flag&os.O_TRUNC != 0 {
		file.pos = 0
	}
	return file, nil
}

type memoryOpenFile struct {
	mu     sync.Mutex
	fs     *MemorySFTP
	path   string
	mode   fs.FileMode
	data   []byte
	pos    int
	closed bool
}

func (f *memoryOpenFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, os.ErrClosed
	}
	if f.pos >= len(f.data) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.pos:])
	f.pos += n
	return n, nil
}

func (f *memoryOpenFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, os.ErrClosed
	}
	if f.pos > len(f.data) {
		f.data = append(f.data, make([]byte, f.pos-len(f.data))...)
	}
	end := f.pos + len(p)
	if end > len(f.data) {
		f.data = append(f.data, make([]byte, end-len(f.data))...)
	}
	copy(f.data[f.pos:], p)
	f.pos = end
	return len(p), nil
}

func (f *memoryOpenFile) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	data := append([]byte(nil), f.data...)
	mode := f.mode
	f.mu.Unlock()
	f.fs.mu.Lock()
	f.fs.Files[f.path] = memoryNode{data: data, mode: mode, mod: time.Now().UTC()}
	f.fs.mu.Unlock()
	return nil
}

func (c *MemorySFTPClient) Chmod(name string, mode fs.FileMode) error {
	return nil
}

func (c *MemorySFTPClient) Abort() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.once.Do(func() { close(c.closedCh) })
}

func (c *MemorySFTPClient) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.once.Do(func() { close(c.closedCh) })
	return nil
}

type memoryFileInfo struct {
	name string
	node memoryNode
}

func (i memoryFileInfo) Name() string { return i.name }
func (i memoryFileInfo) Size() int64 {
	if i.node.isDir {
		return 0
	}
	return int64(len(i.node.data))
}
func (i memoryFileInfo) Mode() fs.FileMode {
	mode := i.node.mode
	if i.node.isDir {
		mode |= fs.ModeDir
	}
	return mode
}
func (i memoryFileInfo) ModTime() time.Time { return i.node.mod }
func (i memoryFileInfo) IsDir() bool        { return i.node.isDir }
func (i memoryFileInfo) Sys() any           { return nil }

type memoryDirEntry struct {
	name string
	node memoryNode
}

func (e memoryDirEntry) Name() string { return e.name }
func (e memoryDirEntry) IsDir() bool  { return e.node.isDir }
func (e memoryDirEntry) Type() fs.FileMode {
	mode := e.node.mode & fs.ModeType
	if e.node.isDir {
		mode |= fs.ModeDir
	}
	return mode
}
func (e memoryDirEntry) Info() (fs.FileInfo, error) {
	return memoryFileInfo{name: e.name, node: e.node}, nil
}

var _ application.SFTPClient = (*MemorySFTPClient)(nil)
var _ application.SFTPPort = (*MemorySFTP)(nil)
var _ application.RemoteExecPort = (*RemoteExec)(nil)
var _ application.TunnelPort = (*TunnelPortFake)(nil)
var _ application.SSHClient = (*SSHClient)(nil)
