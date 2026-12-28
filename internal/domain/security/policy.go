// Package security holds pure policies shared by the application and UI:
// URL schemes, local paths and log redaction. Filesystem permission checks
// live in infrastructure/fileperm.
package security

import (
	"errors"
	"fmt"
	"net/url"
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

var (
	secretKey        = `(?:password|passwd|passphrase|(?:access|refresh|id)[_-]?token|token|client[_-]?secret|secret|api[_-]?key|apikey|private[_-]?key|authorization|credentials?|cookie|session[_-]?id)`
	secretAssignment = regexp.MustCompile(`(?i)\b(` + secretKey + `)\b(\s*[:=]\s*)([^\s,;]+)`)
	quotedSecret     = regexp.MustCompile(`(?i)("` + secretKey + `"\s*:\s*)"[^"]*"`)
	quotedSecretText = regexp.MustCompile(`(?i)('` + secretKey + `'\s*[:=]\s*)'[^']*'`)
	authScheme       = regexp.MustCompile(`(?i)\b(authorization)\b(\s*[:=]\s*)(?:basic|bearer|digest|token)\s+[A-Za-z0-9._~+/=-]+`)
	bearer           = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]+`)
	urlUserInfo      = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^/\s:@]+):([^/\s@]+)@`)
	privateKeyBlock  = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----`)
)

// Redact removes common secret shapes from text before it reaches a log or
// diagnostic preview. It is deliberately conservative: callers should still
// avoid passing secret values in the first place.
func Redact(s string) string {
	s = privateKeyBlock.ReplaceAllString(s, "[REDACTED PRIVATE KEY]")
	s = quotedSecret.ReplaceAllString(s, `$1"[REDACTED]"`)
	s = quotedSecretText.ReplaceAllString(s, `$1'[REDACTED]'`)
	s = authScheme.ReplaceAllString(s, "$1$2[REDACTED]")
	s = secretAssignment.ReplaceAllString(s, "$1$2[REDACTED]")
	s = bearer.ReplaceAllString(s, "$1 [REDACTED]")
	s = urlUserInfo.ReplaceAllString(s, "${1}[REDACTED]@")
	return s
}
