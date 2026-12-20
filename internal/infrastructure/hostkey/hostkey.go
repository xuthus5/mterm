// Package hostkey verifies SSH host keys with an OpenSSH known_hosts file.
// Unknown hosts are confirmed by the user once and then saved; changed
// keys are always refused. Optional compatibility files are read-only and
// are consulted when the primary file has no record for a host.
package hostkey

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"mterm/internal/infrastructure/fileperm"
)

// Confirm asks the user whether to trust a new host key. known holds the
// key already saved for the host, when there is one.
type Confirm func(host string, key ssh.PublicKey, known []ssh.PublicKey) (bool, error)

// Checker is an ssh.HostKeyCallback backed by an OpenSSH known_hosts file.
type Checker struct {
	Path          string
	Compatibility []string
	Confirm       Confirm

	mu sync.Mutex
}

// New returns a checker for path.
func New(path string, confirm Confirm) *Checker {
	return &Checker{Path: path, Confirm: confirm}
}

// NewCompatible returns a checker for path which also consults files
// read-only when path has no entry for a host. Accepted keys are always
// written to path.
func NewCompatible(path string, files []string, confirm Confirm) *Checker {
	return &Checker{Path: path, Compatibility: files, Confirm: confirm}
}

// Callback implements ssh.HostKeyCallback.
func (c *Checker) Callback(hostname string, remote net.Addr, key ssh.PublicKey) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Path == "" {
		return errors.New("known_hosts 路径为空，拒绝 SSH 连接")
	}
	if remote == nil {
		var fallback net.Addr
		var err error
		hostname, fallback, err = normalizeHostKeyAddress(hostname)
		if err != nil {
			return err
		}
		remote = fallback
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return fmt.Errorf("创建 known_hosts 目录: %w", err)
	}
	if _, err := os.Stat(c.Path); errors.Is(err, os.ErrNotExist) {
		f, err := os.OpenFile(c.Path, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_ = f.Close()
	} else if err != nil {
		return err
	} else if _, err := fileperm.EnsurePrivateFile(c.Path, true); err != nil {
		return fmt.Errorf("known_hosts 权限不安全: %w", err)
	}
	check, err := openKnownHosts(c.Path)
	if err != nil {
		return fmt.Errorf("读取 known_hosts: %w", err)
	}
	matched, known, err := checkKnownHosts(check, hostname, remote, key)
	if err != nil {
		return err
	}
	if matched {
		return nil
	}
	knownKeys := append([]ssh.PublicKey(nil), known...)
	for _, compatibilityPath := range c.Compatibility {
		if compatibilityPath == "" || compatibilityPath == c.Path {
			continue
		}
		compatibilityCheck, compatibilityErr := openExistingKnownHosts(compatibilityPath)
		if compatibilityErr != nil || compatibilityCheck == nil {
			continue
		}
		matched, known, compatibilityErr = checkKnownHosts(compatibilityCheck, hostname, remote, key)
		if compatibilityErr != nil {
			var revokedErr *knownhosts.RevokedError
			if errors.As(compatibilityErr, &revokedErr) {
				return compatibilityErr
			}
			continue
		}
		if matched {
			return nil
		}
		knownKeys = append(knownKeys, known...)
	}
	if len(knownKeys) > 0 {
		return changedKeyError(hostname, key, knownKeys)
	}
	if c.Confirm == nil {
		return fmt.Errorf("未知主机密钥: %s %s", key.Type(), ssh.FingerprintSHA256(key))
	}
	ok, err := c.Confirm(hostname, key, nil)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("用户拒绝了主机密钥 %s", ssh.FingerprintSHA256(key))
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(c.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key))
	return err
}

func checkKnownHosts(check ssh.HostKeyCallback, hostname string, remote net.Addr, key ssh.PublicKey) (bool, []ssh.PublicKey, error) {
	err := check(hostname, remote, key)
	if err == nil {
		return true, nil, nil
	}
	var keyErr *knownhosts.KeyError
	if !errors.As(err, &keyErr) {
		return false, nil, err
	}
	if len(keyErr.Want) == 0 {
		return false, nil, nil
	}
	known := make([]ssh.PublicKey, 0, len(keyErr.Want))
	for _, item := range keyErr.Want {
		known = append(known, item.Key)
	}
	return false, known, nil
}

// hostKeyAddr gives knownhosts a non-nil net.Addr. knownhosts.check always
// parses remote.String() before it uses the dial address, so passing nil here
// panics inside x/crypto even when the hostname itself is complete.
type hostKeyAddr string

func (a hostKeyAddr) Network() string { return "tcp" }
func (a hostKeyAddr) String() string  { return string(a) }

func normalizeHostKeyAddress(hostname string) (string, net.Addr, error) {
	hostname = strings.TrimSpace(hostname)
	if hostname == "" {
		return "", nil, errors.New("主机地址为空")
	}
	if _, _, err := net.SplitHostPort(hostname); err == nil {
		return hostname, hostKeyAddr(hostname), nil
	}
	host := strings.TrimPrefix(strings.TrimSuffix(hostname, "]"), "[")
	normalized := net.JoinHostPort(host, "22")
	return normalized, hostKeyAddr(normalized), nil
}

func changedKeyError(hostname string, key ssh.PublicKey, known []ssh.PublicKey) error {
	lines := make([]string, 0, len(known))
	for _, item := range known {
		lines = append(lines, fmt.Sprintf("%s %s", item.Type(), ssh.FingerprintSHA256(item)))
	}
	return fmt.Errorf("主机密钥已变化: %s\n已保存: %s\n本次: %s %s", hostname,
		strings.Join(lines, ", "), key.Type(), ssh.FingerprintSHA256(key))
}

func openExistingKnownHosts(path string) (ssh.HostKeyCallback, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return openKnownHosts(path)
}

// openKnownHosts tolerates entries with key algorithms newer than
// x/crypto knows. A mixed known_hosts must not make every host unusable:
// supported entries still verify, while an unknown entry is ignored and
// therefore cannot authorize a key.
func openKnownHosts(path string) (ssh.HostKeyCallback, error) {
	check, err := knownhosts.New(path)
	if err == nil {
		return check, nil
	}
	b, readErr := os.ReadFile(path)
	if readErr != nil {
		return nil, err
	}
	tmp, tmpErr := os.CreateTemp("", "mterm-known-*.tmp")
	if tmpErr != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	for _, line := range strings.Split(string(b), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if supportedKnownHostLine(trimmed) {
			if _, err := fmt.Fprintln(tmp, trimmed); err != nil {
				tmp.Close()
				return nil, err
			}
		}
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	filtered, filterErr := knownhosts.New(tmpName)
	if filterErr != nil {
		return nil, err
	}
	return filtered, nil
}

func supportedKnownHostLine(line string) bool {
	fields := strings.Fields(line)
	i := 0
	if len(fields) > 0 && strings.HasPrefix(fields[0], "@") {
		i = 1
	}
	if len(fields) < i+3 {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(fields[i+2])
	if err != nil {
		return false
	}
	_, err = ssh.ParsePublicKey(raw)
	return err == nil
}

// Entry is one parsed known_hosts line, for the trusted-host manager.
type Entry struct {
	Host        string
	Type        string
	Fingerprint string
	Marker      string
	Line        int
}

// List reads path and returns supported known-host entries. Unsupported or
// malformed lines are skipped rather than making every connection fail.
func List(path string) ([]Entry, error) {
	if path == "" {
		return nil, errors.New("known_hosts 路径为空")
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if _, err := fileperm.EnsurePrivateFile(path, true); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for i, line := range strings.Split(string(b), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		j := 0
		marker := ""
		if len(fields) > 0 && strings.HasPrefix(fields[0], "@") {
			marker = fields[0]
			j = 1
		}
		if len(fields) < j+3 {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(fields[j+2])
		if err != nil {
			continue
		}
		key, err := ssh.ParsePublicKey(raw)
		if err != nil {
			continue
		}
		out = append(out, Entry{Host: fields[j], Type: key.Type(), Fingerprint: ssh.FingerprintSHA256(key), Marker: marker, Line: i + 1})
	}
	return out, nil
}

// RemoveHost removes entries whose host field equals host. Changed keys are
// only removed by an explicit user action in the trusted-host manager.
func RemoveHost(path, host string) (int, error) {
	if path == "" || host == "" {
		return 0, errors.New("known_hosts 路径或主机为空")
	}
	if _, err := fileperm.EnsurePrivateFile(path, true); err != nil {
		return 0, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	var kept []string
	removed := 0
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		j := 0
		if len(fields) > 0 && strings.HasPrefix(fields[0], "@") {
			j = 1
		}
		if len(fields) > j && fields[j] == host {
			removed++
			continue
		}
		if line != "" {
			kept = append(kept, line)
		}
	}
	if removed == 0 {
		return 0, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mterm-known-*.tmp")
	if err != nil {
		return 0, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return 0, err
	}
	if _, err := tmp.WriteString(strings.Join(kept, "\n") + "\n"); err != nil {
		tmp.Close()
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	return removed, os.Rename(name, path)
}
