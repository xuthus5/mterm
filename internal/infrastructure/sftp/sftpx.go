// Package sftpx adapts golang.org/x/crypto/ssh and pkg/sftp to the small
// filesystem interface used by internal/transfer. The SSH connection is
// owned by the caller; Close only closes the SFTP subsystem.
package sftpx

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Options configures an SFTP subsystem. PacketSize is clamped to the
// protocol-safe range; values above 32 KiB are only sent when explicitly
// configured and must be protected by the caller's compatibility fallback.
type Options struct {
	PacketSize int
}

// FS is an SFTP subsystem opened on an existing SSH client. It owns only its
// SSH session/channel; the SSH transport remains owned by the caller.
type FS struct {
	client    *sftp.Client
	session   *ssh.Session
	abortOnce sync.Once
	closeOnce sync.Once
	closeErr  error
}

// New opens an SFTP subsystem on client. It does not create a new SSH
// connection or reuse an interactive terminal channel.
func New(client *ssh.Client) (*FS, error) {
	return NewWithOptions(client, Options{})
}

// NewWithOptions opens an SFTP subsystem with explicit transport tuning.
func NewWithOptions(client *ssh.Client, opts Options) (*FS, error) {
	return NewWithOptionsContext(context.Background(), client, opts)
}

// NewWithOptionsContext opens an SFTP subsystem and aborts the subsystem
// handshake when ctx is canceled. It never closes the caller-owned SSH client.
func NewWithOptionsContext(ctx context.Context, client *ssh.Client, opts Options) (*FS, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if client == nil {
		return nil, errors.New("missing SSH transport")
	}
	packet := opts.PacketSize
	if packet <= 0 {
		packet = 32 * 1024
	}
	if packet < 8*1024 {
		packet = 8 * 1024
	}
	if packet > 256*1024 {
		packet = 256 * 1024
	}
	var options []sftp.ClientOption
	// mterm owns request pipelining and the global in-flight budget. Keep
	// pkg/sftp from silently fanning a single large Read/Write into hidden
	// concurrent requests that would bypass that budget or compatibility mode.
	options = append(options,
		sftp.UseConcurrentReads(false),
		sftp.UseConcurrentWrites(false),
	)
	if packet <= 32*1024 {
		options = append(options, sftp.MaxPacketChecked(packet))
	} else {
		// The protocol does not negotiate a payload limit. Values above the
		// portable 32 KiB ceiling are opt-in and are retried conservatively
		// by the transfer engine if a server rejects them.
		options = append(options, sftp.MaxPacketUnchecked(packet))
	}
	session, err := client.NewSession()
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	stopCancel := context.AfterFunc(ctx, func() { _ = session.Close() })
	fail := func(err error) (*FS, error) {
		stopCancel()
		_ = session.Close()
		if cause := context.Cause(ctx); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return fail(err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return fail(err)
	}
	if err := session.RequestSubsystem("sftp"); err != nil {
		return fail(err)
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	c, err := sftp.NewClientPipe(stdout, stdin, options...)
	if err != nil {
		return fail(err)
	}
	if !stopCancel() {
		_ = c.Close()
		_ = session.Close()
		if cause := context.Cause(ctx); cause != nil {
			return nil, cause
		}
		return nil, context.Canceled
	}
	if cause := context.Cause(ctx); cause != nil {
		_ = c.Close()
		_ = session.Close()
		return nil, cause
	}
	go func() { _ = session.Wait() }()
	return &FS{client: c, session: session}, nil
}

// Abort tears down the SFTP channel without waiting for in-flight requests.
// It is safe from a cancellation watchdog and unblocks a stalled client read
// or write without affecting the caller's interactive SSH channel.
func (f *FS) Abort() {
	if f == nil || f.session == nil {
		return
	}
	f.abortOnce.Do(func() { _ = f.session.Close() })
}

// Close closes the SFTP subsystem and its SSH session. Closing the session
// first guarantees that a server which stopped answering cannot hold shutdown
// forever.
func (f *FS) Close() error {
	if f == nil {
		return nil
	}
	f.closeOnce.Do(func() {
		f.Abort()
		if f.client != nil {
			if err := f.client.Close(); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
				f.closeErr = err
			}
		}
	})
	return f.closeErr
}

// Getwd returns the remote working directory of the SFTP session.
func (f *FS) Getwd() (string, error) { return f.client.Getwd() }

// Lstat returns metadata without following a remote symbolic link.
func (f *FS) Lstat(path string) (fs.FileInfo, error) { return f.client.Lstat(path) }

// Open opens a remote file for reading.
func (f *FS) Open(path string) (io.ReadCloser, error) { return f.client.Open(path) }

// Create creates a remote file for writing.
func (f *FS) Create(path string) (io.WriteCloser, error) { return f.client.Create(path) }

// OpenFile opens a remote file with explicit POSIX flags. The returned value
// is usually *sftp.File, which also implements io.ReaderAt, io.WriterAt,
// Truncate and Sync; callers use optional type assertions for those powers.
func (f *FS) OpenFile(path string, flag int) (io.ReadWriteCloser, error) {
	return f.client.OpenFile(path, flag)
}

// CreateExclusive creates a new remote file and never truncates an existing one.
func (f *FS) CreateExclusive(path string) (io.WriteCloser, error) {
	return f.client.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
}

// ReadDir returns the entries of a remote directory.
func (f *FS) ReadDir(path string) ([]fs.DirEntry, error) {
	infos, err := f.client.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]fs.DirEntry, 0, len(infos))
	for _, info := range infos {
		out = append(out, fs.FileInfoToDirEntry(info))
	}
	return out, nil
}

// Rename renames a remote path.
func (f *FS) Rename(oldPath, newPath string) error { return f.client.Rename(oldPath, newPath) }

// PosixRename atomically replaces newPath with oldPath when the server
// supports the posix-rename@openssh.com extension.
func (f *FS) PosixRename(oldPath, newPath string) error {
	return f.client.PosixRename(oldPath, newPath)
}

// Remove removes a remote file or empty directory.
func (f *FS) Remove(path string) error { return f.client.Remove(path) }

// Mkdir creates a remote directory.
func (f *FS) Mkdir(path string, perm fs.FileMode) error { return f.client.Mkdir(path) }

// Chmod changes a remote path's permission bits.
func (f *FS) Chmod(path string, mode fs.FileMode) error { return f.client.Chmod(path, mode) }
