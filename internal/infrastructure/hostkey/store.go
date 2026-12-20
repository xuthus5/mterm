package hostkey

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"mterm/internal/application"
	"mterm/internal/domain/model"
	"mterm/internal/infrastructure/fileperm"
)

// Store adapts a known_hosts file to the application's HostKeyStore port.
type Store struct {
	Path          string
	Compatibility []string
}

var _ application.HostKeyStore = (*Store)(nil)

// NewStore returns a known_hosts adapter.
func NewStore(path string, compatibility []string) *Store {
	return &Store{Path: path, Compatibility: append([]string(nil), compatibility...)}
}

func (s *Store) List() ([]model.TrustedHostEntry, error) {
	if s == nil {
		return nil, errors.New("known_hosts 仓储未配置")
	}
	entries, err := List(s.Path)
	if err != nil {
		return nil, err
	}
	out := make([]model.TrustedHostEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, model.TrustedHostEntry{
			Host: entry.Host, Type: entry.Type, Fingerprint: entry.Fingerprint,
			Marker: entry.Marker, Line: entry.Line,
		})
	}
	return out, nil
}

func (s *Store) RemoveHost(host string) (int, error) {
	if s == nil {
		return 0, errors.New("known_hosts 仓储未配置")
	}
	return RemoveHost(s.Path, host)
}

func (s *Store) Verify(hostname string, material model.HostKeyMaterial) (model.HostKeyStatus, error) {
	if s == nil || s.Path == "" {
		return "", errors.New("known_hosts 路径为空，拒绝 SSH 连接")
	}
	address, remote, err := normalizeHostKeyAddress(hostname)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return "", fmt.Errorf("创建 known_hosts 目录: %w", err)
	}
	if _, err := os.Stat(s.Path); errors.Is(err, os.ErrNotExist) {
		f, err := os.OpenFile(s.Path, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return "", err
		}
		_ = f.Close()
	} else if err != nil {
		return "", err
	} else if _, err := fileperm.EnsurePrivateFile(s.Path, true); err != nil {
		return "", fmt.Errorf("known_hosts 权限不安全: %w", err)
	}
	key, err := ssh.ParsePublicKey(material.Raw)
	if err != nil {
		return "", fmt.Errorf("解析主机密钥: %w", err)
	}
	check, err := openKnownHosts(s.Path)
	if err != nil {
		return "", fmt.Errorf("读取 known_hosts: %w", err)
	}
	matched, known, err := checkKnownHosts(check, address, remote, key)
	if err != nil {
		return "", err
	}
	if matched {
		return model.HostKeyMatch, nil
	}
	for _, path := range s.Compatibility {
		if path == "" || path == s.Path {
			continue
		}
		compat, compatErr := openExistingKnownHosts(path)
		if compatErr != nil || compat == nil {
			continue
		}
		matched, extra, compatErr := checkKnownHosts(compat, address, remote, key)
		if compatErr != nil {
			var revoked *knownhosts.RevokedError
			if errors.As(compatErr, &revoked) {
				return model.HostKeyChanged, compatErr
			}
			continue
		}
		if matched {
			return model.HostKeyMatch, nil
		}
		known = append(known, extra...)
	}
	if len(known) > 0 {
		return model.HostKeyChanged, nil
	}
	return model.HostKeyUnknown, nil
}

func (s *Store) Add(hostname string, material model.HostKeyMaterial) error {
	if s == nil || s.Path == "" {
		return errors.New("known_hosts 路径为空")
	}
	address, _, err := normalizeHostKeyAddress(hostname)
	if err != nil {
		return err
	}
	key, err := ssh.ParsePublicKey(material.Raw)
	if err != nil {
		return fmt.Errorf("解析主机密钥: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(s.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, knownhosts.Line([]string{knownhosts.Normalize(address)}, key))
	return err
}
