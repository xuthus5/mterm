// Package localipc defines the protected loopback IPC handshake shared by the
// embedded MCP server and the mterm-mcp stdio bridge. It uses only the Go
// standard library and never opens the application database.
package localipc

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// Version is the current IPC state-file schema.
	Version = 1
	// DefaultFileName is stored in mterm's private user-data directory.
	DefaultFileName = "mcp-ipc.json"
	// TokenHeader may carry the IPC secret on the loopback /ipc endpoint.
	TokenHeader = "X-Mterm-IPC-Token"
	// IPCPath is the dedicated loopback path used by the stdio bridge.
	IPCPath = "/ipc"
)

// DefaultPath returns mterm's private IPC descriptor path. MTERM_USER_DATA
// overrides the directory for tests and portable deployments.
func DefaultPath() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("MTERM_USER_DATA")); dir != "" {
		return filepath.Join(dir, DefaultFileName), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mterm", DefaultFileName), nil
}

// Config is the protected loopback descriptor written by a running mterm.
type Config struct {
	Version   int       `json:"version"`
	Endpoint  string    `json:"endpoint"`
	Token     string    `json:"token"`
	PID       int       `json:"pid"`
	UpdatedAt time.Time `json:"updatedAt"`
}

var (
	// ErrInvalidConfig means the IPC descriptor is missing required fields,
	// points at a non-loopback endpoint, or has unsafe file permissions.
	ErrInvalidConfig = errors.New("本地 IPC 配置无效")
	// ErrStale means no running mterm with this IPC descriptor is reachable.
	ErrStale = errors.New("mterm 未运行或 IPC 已失效")
)

// GenerateToken returns a 256-bit random URL-safe secret.
func GenerateToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("生成 IPC Token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// Validate checks a descriptor before use.
func Validate(cfg Config) error {
	if cfg.Version != Version {
		return fmt.Errorf("%w: 不支持的版本 %d", ErrInvalidConfig, cfg.Version)
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return fmt.Errorf("%w: Token 为空", ErrInvalidConfig)
	}
	if _, err := ParseLoopbackEndpoint(cfg.Endpoint); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	return nil
}

// ParseLoopbackEndpoint accepts only http://<loopback>:<port>/ipc with no
// userinfo, query or fragment.
func ParseLoopbackEndpoint(endpoint string) (*url.URL, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, errors.New("端点为空")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("只允许本地 http 回环端点")
	}
	if u.Path != IPCPath {
		return nil, fmt.Errorf("路径必须是 %s", IPCPath)
	}
	host, portText, err := net.SplitHostPort(u.Host)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("端口无效")
	}
	if !isLoopbackHost(host) {
		return nil, errors.New("拒绝非回环端点")
	}
	return u, nil
}

func isLoopbackHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// WriteFile atomically writes cfg with owner-only permissions.
func WriteFile(path string, cfg Config) error {
	if err := Validate(cfg); err != nil {
		return err
	}
	if cfg.UpdatedAt.IsZero() {
		cfg.UpdatedAt = time.Now().UTC()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil && runtime.GOOS != "windows" {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	temp, err := os.CreateTemp(dir, ".mcp-ipc-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}
	if err := temp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		cleanup()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	_ = os.Chmod(path, 0o600)
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		// Some platforms cannot atomically replace an existing file. Removing
		// the old descriptor first keeps the failure visible to the caller.
		if removeErr := os.Remove(path); removeErr == nil || os.IsNotExist(removeErr) {
			if retryErr := os.Rename(tempPath, path); retryErr == nil {
				_ = os.Chmod(path, 0o600)
				return nil
			}
		}
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// ReadFile reads and validates a descriptor, rejecting group/world-readable
// files on Unix.
func ReadFile(path string) (Config, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, fmt.Errorf("%w: %s 不存在", ErrStale, path)
		}
		return Config{}, err
	}
	if !info.Mode().IsRegular() {
		return Config{}, fmt.Errorf("%w: 不是普通文件", ErrInvalidConfig)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return Config{}, fmt.Errorf("%w: 拒绝符号链接", ErrInvalidConfig)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return Config{}, fmt.Errorf("%w: 权限必须为 0600", ErrInvalidConfig)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := Validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// RemoveFile removes the descriptor, ignoring a missing file.
func RemoveFile(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
