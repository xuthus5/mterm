// Package logx provides a small, size-bounded log writer for application
// diagnostics. Command history has its own bounded store.
package logx

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Writer appends to path and rotates at maxBytes, keeping keep old files.
type Writer struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	keep     int
	file     *os.File
	size     int64
}

// New opens or creates path. maxBytes <= 0 uses 1 MiB and keep is clamped
// to 1..9.
func New(path string, maxBytes int64, keep int) (*Writer, error) {
	if path == "" {
		return nil, fmt.Errorf("日志路径为空")
	}
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	if keep < 1 {
		keep = 3
	}
	if keep > 9 {
		keep = 9
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Writer{path: path, maxBytes: maxBytes, keep: keep, file: f, size: st.Size()}, nil
}

// Write appends at most maxBytes of p after rotating when needed.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return 0, os.ErrClosed
	}
	if int64(len(p)) > w.maxBytes {
		p = p[len(p)-int(w.maxBytes):]
	}
	if w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *Writer) rotateLocked() error {
	if err := w.file.Close(); err != nil {
		return err
	}
	_ = os.Remove(fmt.Sprintf("%s.%d", w.path, w.keep))
	for i := w.keep - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", w.path, i), fmt.Sprintf("%s.%d", w.path, i+1))
	}
	if err := os.Rename(w.path, w.path+".1"); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w.file, w.size = f, 0
	return nil
}

// Close closes the current log file.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
