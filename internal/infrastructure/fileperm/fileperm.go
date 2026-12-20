// Package fileperm checks and repairs permissions for mterm's sensitive
// local files. It is the OS-facing counterpart of domain/security.
package fileperm

import (
	"fmt"
	"os"
	"strings"
	"unicode"

	"mterm/internal/domain/security"
)

// EnsurePrivateFile checks that path is a regular file owned by the
// current user and has no group/other permission bits. When repair is
// true it changes the mode to 0600; symlinks and files owned by another
// user are always refused.
func EnsurePrivateFile(path string, repair bool) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, fmt.Errorf("%w: %s 不是普通文件", security.ErrUnsafePermission, path)
	}
	owned, err := fileOwnedByCurrentUser(path, info)
	if err != nil {
		return false, err
	}
	if !owned {
		return false, fmt.Errorf("%w: %s 不属于当前用户", security.ErrUnsafePermission, path)
	}
	if info.Mode().Perm()&0o077 == 0 {
		return false, nil
	}
	if !repair {
		return true, fmt.Errorf("%w: %s 权限为 %o", security.ErrUnsafePermission, path, info.Mode().Perm())
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return true, err
	}
	return true, nil
}

// PrivateDir ensures that an application data directory has mode 0700 and
// is not a symlink. It creates the directory when missing.
func PrivateDir(path string) error {
	if path == "" || strings.ContainsFunc(path, unicode.IsControl) {
		return security.ErrUnsafePath
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: %s 不是目录", security.ErrUnsafePermission, path)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return err
	}
	return nil
}
