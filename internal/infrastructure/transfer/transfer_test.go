package transfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

type fakeFile struct {
	name    string
	mode    fs.FileMode
	data    []byte
	entries []fs.DirEntry
}

func (f fakeFile) Name() string       { return f.name }
func (f fakeFile) Size() int64        { return int64(len(f.data)) }
func (f fakeFile) Mode() fs.FileMode  { return f.mode }
func (f fakeFile) ModTime() time.Time { return time.Time{} }
func (f fakeFile) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFile) Sys() any           { return nil }

type fakeEntry struct {
	name string
	mode fs.FileMode
}

func (e fakeEntry) Name() string               { return e.name }
func (e fakeEntry) IsDir() bool                { return e.mode.IsDir() }
func (e fakeEntry) Type() fs.FileMode          { return e.mode.Type() }
func (e fakeEntry) Info() (fs.FileInfo, error) { return fakeFile{name: e.name, mode: e.mode}, nil }

type fakeRemote struct {
	mu               sync.Mutex
	files            map[string]fakeFile
	openErr          []error
	readErr          error
	writes           int
	maxWrite         int
	removed          []string
	renameCalls      [][2]string
	posixRenameCalls [][2]string
	posixRenameErr   error
	renameErr        error
}

func newFakeRemote() *fakeRemote { return &fakeRemote{files: map[string]fakeFile{}} }
func (f *fakeRemote) add(name string, mode fs.FileMode, data string) {
	f.files[name] = fakeFile{name: path.Base(name), mode: mode, data: []byte(data)}
}
func (f *fakeRemote) Lstat(name string) (fs.FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return v, nil
}
func (f *fakeRemote) Open(name string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.openErr) > 0 {
		err := f.openErr[0]
		f.openErr = f.openErr[1:]
		if err != nil {
			return nil, err
		}
	}
	v, ok := f.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	if f.readErr != nil {
		return io.NopCloser(&errorReader{data: v.data, err: f.readErr}), nil
	}
	return io.NopCloser(bytes.NewReader(v.data)), nil
}
func (f *fakeRemote) Create(name string) (io.WriteCloser, error) {
	return &fakeWrite{f: f, name: name}, nil
}
func (f *fakeRemote) Rename(oldName, newName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renameCalls = append(f.renameCalls, [2]string{oldName, newName})
	if f.renameErr != nil {
		return f.renameErr
	}
	v, ok := f.files[oldName]
	if !ok {
		return os.ErrNotExist
	}
	delete(f.files, oldName)
	f.files[newName] = v
	return nil
}
func (f *fakeRemote) PosixRename(oldName, newName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posixRenameCalls = append(f.posixRenameCalls, [2]string{oldName, newName})
	if f.posixRenameErr != nil {
		return f.posixRenameErr
	}
	v, ok := f.files[oldName]
	if !ok {
		return os.ErrNotExist
	}
	delete(f.files, oldName)
	f.files[newName] = v
	return nil
}
func (f *fakeRemote) Remove(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, name)
	delete(f.files, name)
	return nil
}
func (f *fakeRemote) Mkdir(name string, perm fs.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[name] = fakeFile{name: path.Base(name), mode: fs.ModeDir | perm}
	return nil
}
func (f *fakeRemote) ReadDir(name string) ([]fs.DirEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.files[name]; !ok {
		return nil, os.ErrNotExist
	}
	var out []fs.DirEntry
	prefix := strings.TrimSuffix(name, "/") + "/"
	for p, v := range f.files {
		if p == name || !strings.HasPrefix(p, prefix) {
			continue
		}
		rest := strings.TrimPrefix(p, prefix)
		if strings.Contains(rest, "/") {
			continue
		}
		out = append(out, fakeEntry{name: v.name, mode: v.mode})
	}
	return out, nil
}

type fakeWrite struct {
	f    *fakeRemote
	name string
	buf  bytes.Buffer
}

func (w *fakeWrite) Write(p []byte) (int, error) {
	w.f.mu.Lock()
	w.f.writes++
	if w.f.maxWrite > 0 && w.f.writes > w.f.maxWrite {
		w.f.mu.Unlock()
		return 0, errors.New("注入写失败")
	}
	w.f.mu.Unlock()
	return w.buf.Write(p)
}
func (w *fakeWrite) Close() error {
	w.f.mu.Lock()
	defer w.f.mu.Unlock()
	w.f.files[w.name] = fakeFile{name: path.Base(w.name), mode: 0o644, data: append([]byte(nil), w.buf.Bytes()...)}
	return nil
}

type errorReader struct {
	data []byte
	err  error
}

func (r *errorReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestLocalPathRejectsTraversalAndControlCharacters(t *testing.T) {
	root := t.TempDir()
	e, err := New(root, newFakeRemote())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.LocalPath("a/b.txt"); err != nil || got != filepath.Join(root, "a", "b.txt") {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, name := range []string{"", "../x", "a/../../x", "/etc/passwd", "a\x00b", "a\nb"} {
		if _, err := e.LocalPath(name); !errors.Is(err, ErrUnsafeLocalPath) {
			t.Errorf("LocalPath(%q) = %v, want ErrUnsafeLocalPath", name, err)
		}
	}
}

func TestDownloadUsesTemporaryFileAndAtomicallyReplacesTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "dir", "file.txt")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newFakeRemote()
	remote.add("/remote/file.txt", 0o644, "new contents")
	e, err := New(root, remote)
	if err != nil {
		t.Fatal(err)
	}
	var progress []int64
	task, err := e.NewTask(Request{ID: "d1", Direction: Download, LocalPath: "dir/file.txt", RemotePath: "/remote/file.txt", OnProgress: func(p Progress) { progress = append(progress, p.Bytes) }})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded || snap.TempPath != "" {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "new contents" {
		t.Fatalf("target=%q err=%v", got, err)
	}
	if len(progress) == 0 || progress[len(progress)-1] != int64(len("new contents")) {
		t.Fatalf("progress=%v", progress)
	}
	matches, _ := filepath.Glob(filepath.Join(root, "dir", ".*.mterm-*"))
	if len(matches) != 0 {
		t.Fatalf("temporary files left: %v", matches)
	}
}

func TestDownloadFailureKeepsExistingTargetAndCleansTemporaryFile(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "file.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newFakeRemote()
	remote.add("/file.txt", 0o644, "partial")
	remote.readErr = errors.New("network cut")
	e, _ := New(root, remote)
	task, err := e.NewTask(Request{ID: "d2", Direction: Download, LocalPath: "file.txt", RemotePath: "/file.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed || !snap.Resumable {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "old" {
		t.Fatalf("target=%q", got)
	}
	matches, _ := filepath.Glob(filepath.Join(root, ".*.mterm-*"))
	if len(matches) != 0 {
		t.Fatalf("temporary files left: %v", matches)
	}
}

func TestDownloadRetriesThenSucceeds(t *testing.T) {
	root := t.TempDir()
	remote := newFakeRemote()
	remote.add("/file", 0o644, "ok")
	remote.openErr = []error{errors.New("transient"), nil}
	e, _ := New(root, remote)
	task, _ := e.NewTask(Request{ID: "r1", Direction: Download, LocalPath: "file", RemotePath: "/file", MaxRetries: 1, RetryDelay: time.Millisecond})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded || snap.Attempts != 2 {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
}

func TestManualRetryAfterFailure(t *testing.T) {
	root := t.TempDir()
	remote := newFakeRemote()
	remote.add("/file", 0o644, "ok")
	remote.openErr = []error{errors.New("first failure")}
	e, _ := New(root, remote)
	task, _ := e.NewTask(Request{ID: "manual", Direction: Download, LocalPath: "file", RemotePath: "/file"})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed || !snap.Resumable {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if err := task.Retry(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err = task.Wait(context.Background())
	if err != nil || snap.State != StateSucceeded || snap.Attempts != 2 {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "file")); string(got) != "ok" {
		t.Fatalf("file=%q", got)
	}
}

func TestCancelDuringTransferCleansTemporaryFile(t *testing.T) {
	root := t.TempDir()
	remote := newFakeRemote()
	remote.add("/file", 0o644, strings.Repeat("x", 512*1024))
	e, _ := New(root, remote)
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	task, _ := e.NewTask(Request{ID: "c1", Direction: Download, LocalPath: "file", RemotePath: "/file", OnProgress: func(Progress) {
		once.Do(cancel)
	}})
	if err := task.Start(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if !errors.Is(err, context.Canceled) || snap.State != StateCanceled || !snap.Resumable {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	matches, _ := filepath.Glob(filepath.Join(root, ".*.mterm-*"))
	if len(matches) != 0 {
		t.Fatalf("temporary files left: %v", matches)
	}
}

func TestUploadUsesRemoteTemporaryAndRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local"), []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newFakeRemote()
	e, _ := New(root, remote)
	task, _ := e.NewTask(Request{ID: "u1", Direction: Upload, LocalPath: "local", RemotePath: "/dest"})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := task.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := remote.files["/dest"].data; string(got) != "payload" {
		t.Fatalf("dest=%q", got)
	}
	for name := range remote.files {
		if strings.Contains(name, "mterm-") {
			t.Fatalf("temporary remote file left: %s", name)
		}
	}

	if err := os.Symlink(filepath.Join(root, "local"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	task, err := e.NewTask(Request{ID: "u2", Direction: Upload, LocalPath: "link", RemotePath: "/dest2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
}

func TestUploadOverwriteRequiresConfirmationAndPreservesTarget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newFakeRemote()
	remote.add("/dest", 0o644, "old")
	e, _ := New(root, remote)
	task, _ := e.NewTask(Request{ID: "overwrite-denied", Direction: Upload, LocalPath: "local", RemotePath: "/dest"})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if got := remote.files["/dest"].data; string(got) != "old" {
		t.Fatalf("target was changed without confirmation: %q", got)
	}
	if len(remote.posixRenameCalls) != 0 || len(remote.renameCalls) != 0 {
		t.Fatalf("rename called without confirmation: posix=%v rename=%v", remote.posixRenameCalls, remote.renameCalls)
	}
	for name := range remote.files {
		if strings.Contains(name, "mterm-") {
			t.Fatalf("temporary remote file left: %s", name)
		}
	}
}

func TestUploadOverwriteUsesPosixRename(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newFakeRemote()
	remote.add("/dest", 0o644, "old")
	e, _ := New(root, remote)
	task, _ := e.NewTask(Request{ID: "overwrite-posix", Direction: Upload, LocalPath: "local", RemotePath: "/dest", Overwrite: true})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := task.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := remote.files["/dest"].data; string(got) != "new" {
		t.Fatalf("target=%q", got)
	}
	if len(remote.posixRenameCalls) != 1 || len(remote.renameCalls) != 0 {
		t.Fatalf("posix=%v rename=%v", remote.posixRenameCalls, remote.renameCalls)
	}
}

func TestUploadOverwriteFallsBackWhenPosixRenameUnsupported(t *testing.T) {
	for _, unsupported := range []error{sftp.ErrSSHFxOpUnsupported, &sftp.StatusError{Code: 8}} {
		t.Run(fmt.Sprintf("%T", unsupported), func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "local"), []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			remote := newFakeRemote()
			remote.add("/dest", 0o644, "old")
			remote.posixRenameErr = unsupported
			e, _ := New(root, remote)
			task, _ := e.NewTask(Request{ID: "overwrite-fallback", Direction: Upload, LocalPath: "local", RemotePath: "/dest", Overwrite: true})
			if err := task.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			if _, err := task.Wait(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := remote.files["/dest"].data; string(got) != "new" {
				t.Fatalf("target=%q", got)
			}
			if len(remote.posixRenameCalls) != 1 || len(remote.renameCalls) != 1 {
				t.Fatalf("posix=%v rename=%v", remote.posixRenameCalls, remote.renameCalls)
			}
		})
	}
}

func TestUploadOverwriteDoesNotMaskPosixRenameFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := newFakeRemote()
	remote.add("/dest", 0o644, "old")
	remote.posixRenameErr = os.ErrPermission
	e, _ := New(root, remote)
	task, _ := e.NewTask(Request{ID: "overwrite-error", Direction: Upload, LocalPath: "local", RemotePath: "/dest", Overwrite: true})
	if err := task.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap, err := task.Wait(context.Background())
	if err == nil || snap.State != StateFailed || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if got := remote.files["/dest"].data; string(got) != "old" {
		t.Fatalf("target was changed after failed atomic replace: %q", got)
	}
	if len(remote.renameCalls) != 0 {
		t.Fatalf("regular rename called after permission failure: %v", remote.renameCalls)
	}
	for name := range remote.files {
		if strings.Contains(name, "mterm-") {
			t.Fatalf("temporary remote file left: %s", name)
		}
	}
}

func TestDeleteRequiresConfirmationAndDoesNotFollowSymlink(t *testing.T) {
	root := t.TempDir()
	remote := newFakeRemote()
	remote.add("/dir", fs.ModeDir|0o755, "")
	remote.add("/dir/target", 0o644, "keep")
	remote.add("/dir/link", fs.ModeSymlink|0o777, "/dir/target")
	e, _ := New(root, remote)
	if err := e.Delete(context.Background(), "/dir/link", DeleteOptions{}); !errors.Is(err, ErrConfirmationRequired) {
		t.Fatalf("err=%v", err)
	}
	if err := e.Delete(context.Background(), "/dir/link", DeleteOptions{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok := remote.files["/dir/link"]; ok {
		t.Fatal("link still present")
	}
	if got := remote.files["/dir/target"].data; string(got) != "keep" {
		t.Fatalf("symlink target deleted: %q", got)
	}
}

func TestMkdirAndRenameValidatePaths(t *testing.T) {
	e, _ := New(t.TempDir(), newFakeRemote())
	if err := e.Mkdir(context.Background(), "", 0o755); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("err=%v", err)
	}
	if err := e.Rename(context.Background(), "/a", "/a"); err == nil {
		t.Fatal("expected same-path error")
	}
	if err := e.Mkdir(context.Background(), "/new", 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentTransfersHaveIndependentState(t *testing.T) {
	root := t.TempDir()
	remote := newFakeRemote()
	const n = 8
	for i := 0; i < n; i++ {
		remote.add("/src"+strconv.Itoa(i), 0o644, "payload-"+strconv.Itoa(i))
	}
	e, _ := New(root, remote)
	tasks := make([]*Task, n)
	for i := 0; i < n; i++ {
		id := strconv.Itoa(i)
		tasks[i], _ = e.NewTask(Request{ID: id, Direction: Download, LocalPath: "dst" + id, RemotePath: "/src" + id})
		if err := tasks[i].Start(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for i, task := range tasks {
		snap, err := task.Wait(context.Background())
		if err != nil || snap.State != StateSucceeded || snap.ID != strconv.Itoa(i) {
			t.Fatalf("task %d: snapshot=%+v err=%v", i, snap, err)
		}
		b, err := os.ReadFile(filepath.Join(root, "dst"+strconv.Itoa(i)))
		if err != nil || string(b) != "payload-"+strconv.Itoa(i) {
			t.Fatalf("file %d: %q err=%v", i, b, err)
		}
	}
}
