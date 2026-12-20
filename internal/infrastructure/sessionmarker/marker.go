// Package sessionmarker tracks whether the previous mterm process exited
// cleanly. It deliberately stays outside bbolt so crash detection works even
// if the database cannot be opened.
package sessionmarker

import (
	"errors"
	"os"
	"path/filepath"

	"mterm/internal/application"
)

const FileName = "session-running"

// File implements application.SessionRunMarker on a marker file.
type File struct{ Path string }

var _ application.SessionRunMarker = File{}

func New(path string) File { return File{Path: path} }

func (f File) WasUnclean() (bool, error) { return WasUnclean(f.Path) }
func (f File) MarkRunning() error        { return MarkRunning(f.Path) }
func (f File) MarkClean() error          { return MarkClean(f.Path) }

func WasUnclean(path string) (bool, error) {
	if path == "" {
		return false, nil
	}
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func MarkRunning(path string) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mterm-running-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString("running\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func MarkClean(path string) error {
	if path == "" {
		return nil
	}
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
