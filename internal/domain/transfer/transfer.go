// Package transfer defines protocol-neutral transfer state, progress and
// remote filesystem contracts shared by application and infrastructure.
package transfer

import (
	"errors"
	"io"
	"io/fs"
)

var (
	ErrUnsafeLocalPath      = errors.New("不安全的本地路径")
	ErrInvalidPath          = errors.New("无效的远端路径")
	ErrRemoteSymlink        = errors.New("拒绝跟随远端符号链接")
	ErrConfirmationRequired = errors.New("删除操作需要显式确认")
	ErrTaskNotStarted       = errors.New("传输任务尚未启动")
	ErrTaskRunning          = errors.New("传输任务正在运行")
	ErrTaskNotRetryable     = errors.New("当前传输状态不可重试")
	ErrNoProgress           = errors.New("传输长时间没有进展")
)

type Direction string

const (
	Download Direction = "download"
	Upload   Direction = "upload"
)

type State string

const (
	StatePending   State = "pending"
	StateRunning   State = "running"
	StateRetrying  State = "retrying"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
	StateCanceled  State = "canceled"
)

// RemoteFS is the subset of SFTP used by mterm. All paths are remote paths.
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
