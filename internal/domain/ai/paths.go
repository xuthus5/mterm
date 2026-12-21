package ai

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
)

var (
	// ErrUnsafeRemotePath means a remote path contains traversal, control
	// characters or an ambiguous home expansion.
	ErrUnsafeRemotePath = errors.New("不安全的远端路径")
	// ErrUnsafeDeletePath means the target is a root/home path that must not
	// be removed through an AI tool.
	ErrUnsafeDeletePath = errors.New("禁止删除根目录或主目录")
)

// ValidateRemotePath validates and cleans a POSIX remote path. It permits
// absolute and relative paths plus the exact home shorthand "~" / "~/...".
// Any ".." segment, NUL/control character or "~user" form is rejected.
func ValidateRemotePath(raw string, allowEmpty bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if allowEmpty {
			return ".", nil
		}
		return "", fmt.Errorf("%w: 路径为空", ErrUnsafeRemotePath)
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", fmt.Errorf("%w: 包含控制字符", ErrUnsafeRemotePath)
	}
	for _, segment := range strings.Split(raw, "/") {
		if segment == ".." {
			return "", fmt.Errorf("%w: 不允许 .. 路径段", ErrUnsafeRemotePath)
		}
	}
	if strings.HasPrefix(raw, "~") && raw != "~" && !strings.HasPrefix(raw, "~/") {
		return "", fmt.Errorf("%w: 不支持 ~user 形式", ErrUnsafeRemotePath)
	}
	cleaned := path.Clean(raw)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: 路径穿越", ErrUnsafeRemotePath)
	}
	return cleaned, nil
}

// ValidateRemoteDeletePath applies delete-specific safety: root, current
// directory and home shorthand may never be removed.
func ValidateRemoteDeletePath(raw string) (string, error) {
	cleaned, err := ValidateRemotePath(raw, false)
	if err != nil {
		return "", err
	}
	switch cleaned {
	case "/", ".", "~":
		return "", ErrUnsafeDeletePath
	}
	return cleaned, nil
}

// ExpandRemoteHome resolves the leading ~ / ~/ shorthand against the SFTP
// working directory (normally the authenticated user's home directory).
func ExpandRemoteHome(home, cleaned string) string {
	if cleaned == "~" {
		if home == "" {
			return "/"
		}
		return path.Clean(home)
	}
	if strings.HasPrefix(cleaned, "~/") {
		if home == "" {
			return path.Clean("/" + strings.TrimPrefix(cleaned, "~/"))
		}
		return path.Join(path.Clean(home), strings.TrimPrefix(cleaned, "~/"))
	}
	return cleaned
}
