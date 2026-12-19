// Package security holds policies shared by the UI, storage and protocol
// layers: URL schemes, local paths, file permissions and log redaction.
package security

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var (
	// ErrUnsafeURL is returned for a link mterm must not open.
	ErrUnsafeURL = errors.New("不安全的 URL")
	// ErrUnsafePath is returned for a path that escapes its root or contains
	// control characters.
	ErrUnsafePath = errors.New("不安全的路径")
	// ErrUnsafePermission means a sensitive file belongs to another user or
	// is not a regular file.
	ErrUnsafePermission = errors.New("文件权限不安全")
)

// HTTPURL validates a link that may be opened externally. Only http and
// https are allowed. Control characters and URLs without a host are
// rejected before the scheme is considered.
func HTTPURL(raw string) (string, error) {
	if raw == "" || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", ErrUnsafeURL
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("%w: %q", ErrUnsafeURL, raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.String(), nil
	default:
		return "", fmt.Errorf("%w: scheme %q", ErrUnsafeURL, u.Scheme)
	}
}

// LocalPath resolves rel below root and rejects absolute paths, traversal,
// NUL bytes and control characters. It is used for downloaded files and
// other paths influenced by remote names.
func LocalPath(root, rel string) (string, error) {
	if root == "" || rel == "" || strings.ContainsRune(rel, 0) || strings.ContainsFunc(rel, unicode.IsControl) {
		return "", ErrUnsafePath
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: absolute path", ErrUnsafePath)
	}
	clean := filepath.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: path traversal", ErrUnsafePath)
	}
	root = filepath.Clean(root)
	joined := filepath.Join(root, clean)
	r, err := filepath.Rel(root, joined)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: outside root", ErrUnsafePath)
	}
	return joined, nil
}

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
		return false, fmt.Errorf("%w: %s 不是普通文件", ErrUnsafePermission, path)
	}
	owned, err := fileOwnedByCurrentUser(path, info)
	if err != nil {
		return false, err
	}
	if !owned {
		return false, fmt.Errorf("%w: %s 不属于当前用户", ErrUnsafePermission, path)
	}
	if info.Mode().Perm()&0o077 == 0 {
		return false, nil
	}
	if !repair {
		return true, fmt.Errorf("%w: %s 权限为 %o", ErrUnsafePermission, path, info.Mode().Perm())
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
		return ErrUnsafePath
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: %s 不是目录", ErrUnsafePermission, path)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return err
	}
	return nil
}

var (
	secretAssignment = regexp.MustCompile(`(?i)\b(password|passphrase|token|secret|api[_-]?key|private[_-]?key)\b(\s*[:=]\s*)([^\s,;]+)`)
	bearer           = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]+`)
	privateKeyBlock  = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----`)
)

// Redact removes common secret shapes from text before it reaches a log or
// diagnostic preview. It is deliberately conservative: callers should still
// avoid passing secret values in the first place.
func Redact(s string) string {
	s = privateKeyBlock.ReplaceAllString(s, "[REDACTED PRIVATE KEY]")
	s = secretAssignment.ReplaceAllString(s, "$1$2[REDACTED]")
	s = bearer.ReplaceAllString(s, "$1 [REDACTED]")
	return s
}
