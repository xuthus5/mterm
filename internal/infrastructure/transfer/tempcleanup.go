package transfer

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

func staleTempCutoff(opts Options) (time.Time, bool) {
	if opts.TempRetentionDays <= 0 {
		return time.Time{}, false
	}
	return time.Now().Add(-time.Duration(opts.TempRetentionDays) * 24 * time.Hour), true
}

func localTempPrefix(localPath string) string {
	return "." + filepath.Base(localPath) + ".mterm-"
}

func remoteTempPrefix(remotePath string) string {
	return "." + path.Base(remotePath) + ".mterm-"
}

func cleanupStaleLocalTemps(localPath string, cutoff time.Time) {
	dir := filepath.Dir(localPath)
	prefix := localTempPrefix(localPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		candidate := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(candidate)
		if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		if info.ModTime().IsZero() || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(candidate)
	}
}

func cleanupStaleRemoteTemps(remote RemoteFS, remotePath string, cutoff time.Time) {
	dir := path.Dir(remotePath)
	prefix := remoteTempPrefix(remotePath)
	entries, err := remote.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		candidate := path.Join(dir, entry.Name())
		info, err := remote.Lstat(candidate)
		if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		if info.ModTime().IsZero() || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = remote.Remove(candidate)
	}
}
