package application

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"mterm/internal/domain/model"
)

// HostKeyService verifies host keys and manages trusted host records.
type HostKeyService struct {
	mu        sync.Mutex
	store     HostKeyStore
	confirmer HostKeyConfirmer
}

func NewHostKeyService(store HostKeyStore, confirmer HostKeyConfirmer) *HostKeyService {
	return &HostKeyService{store: store, confirmer: confirmer}
}

// SetConfirmer replaces the interactive host-key confirmer.
func (s *HostKeyService) SetConfirmer(confirmer HostKeyConfirmer) {
	if s != nil {
		s.mu.Lock()
		s.confirmer = confirmer
		s.mu.Unlock()
	}
}

func (s *HostKeyService) List() ([]model.TrustedHostEntry, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("主机密钥仓储未配置")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.List()
}

func (s *HostKeyService) RemoveHost(host string) (int, error) {
	if s == nil || s.store == nil {
		return 0, errors.New("主机密钥仓储未配置")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.RemoveHost(host)
}

// Verifier returns the interactive host-key verifier bound to one session
// key. Unknown keys require first-use confirmation; changed keys require an
// explicit replacement confirmation before known_hosts is updated.
func (s *HostKeyService) Verifier(sessionKey string) HostKeyVerifier {
	return hostKeyVerifier{service: s, sessionKey: sessionKey}
}

// StrictVerifier returns a verifier that accepts only an already-trusted
// exact host key. Unknown and changed keys always fail without prompting or
// auto-trusting; this is the verifier used by MCP operations in every policy
// mode, including YOLO.
func (s *HostKeyService) StrictVerifier(sessionKey string) HostKeyVerifier {
	return strictHostKeyVerifier{service: s, sessionKey: sessionKey}
}

func (s *HostKeyService) Verify(ctx context.Context, sessionKey, hostname string, key model.HostKeyMaterial) error {
	if s == nil || s.store == nil {
		return errors.New("主机密钥仓储未配置")
	}
	status, err := s.verifyStore(hostname, key)
	if err != nil {
		return err
	}
	confirmer := s.confirmerValue()
	switch status {
	case model.HostKeyMatch:
		return nil
	case model.HostKeyChanged:
		if confirmer == nil {
			return fmt.Errorf("%w: %s (%s %s)", ErrHostKeyChanged, hostname, key.Type, key.Fingerprint)
		}
		ok, err := confirmer.ConfirmHostKey(ctx, HostKeyPrompt{
			SessionKey: sessionKey, Host: hostname, Type: key.Type, Fingerprint: key.Fingerprint,
			Status: model.HostKeyChanged, Known: s.knownEntries(hostname),
		})
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: 用户拒绝了已变化的主机密钥 %s", ErrHostKeyChanged, key.Fingerprint)
		}
		if err := s.replaceHostKey(hostname, key); err != nil {
			return fmt.Errorf("%w: 更新主机密钥失败: %v", ErrHostKeyChanged, err)
		}
		return nil
	case model.HostKeyUnknown:
		if confirmer == nil {
			return fmt.Errorf("%w: %s %s", ErrHostKeyUnknown, key.Type, key.Fingerprint)
		}
		ok, err := confirmer.ConfirmHostKey(ctx, HostKeyPrompt{
			SessionKey: sessionKey, Host: hostname, Type: key.Type, Fingerprint: key.Fingerprint,
			Status: model.HostKeyUnknown,
		})
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: 用户拒绝了主机密钥 %s", ErrHostKeyUnknown, key.Fingerprint)
		}
		return s.addHostKey(hostname, key)
	default:
		return fmt.Errorf("未知主机密钥状态 %q", status)
	}
}

func (s *HostKeyService) confirmerValue() HostKeyConfirmer {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.confirmer
}

func (s *HostKeyService) verifyStore(hostname string, key model.HostKeyMaterial) (model.HostKeyStatus, error) {
	if s == nil || s.store == nil {
		return "", errors.New("主机密钥仓储未配置")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.Verify(hostname, key)
}

func (s *HostKeyService) addHostKey(hostname string, key model.HostKeyMaterial) error {
	if s == nil || s.store == nil {
		return errors.New("主机密钥仓储未配置")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.Add(hostname, key)
}

func (s *HostKeyService) replaceHostKey(hostname string, key model.HostKeyMaterial) error {
	if s == nil || s.store == nil {
		return errors.New("主机密钥仓储未配置")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.store.RemoveHost(normalizeHostKeyName(hostname)); err != nil {
		return fmt.Errorf("清理旧主机密钥: %w", err)
	}
	if err := s.store.Add(hostname, key); err != nil {
		return fmt.Errorf("保存新主机密钥: %w", err)
	}
	return nil
}

func (s *HostKeyService) knownEntries(hostname string) []model.TrustedHostEntry {
	if s == nil || s.store == nil {
		return nil
	}
	s.mu.Lock()
	entries, err := s.store.List()
	s.mu.Unlock()
	if err != nil {
		return nil
	}
	target := normalizeHostKeyName(hostname)
	seen := map[string]bool{}
	out := make([]model.TrustedHostEntry, 0, len(entries))
	for _, entry := range entries {
		if normalizeHostKeyName(entry.Host) != target {
			continue
		}
		key := entry.Type + "\x00" + entry.Fingerprint
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, entry)
	}
	return out
}

// normalizeHostKeyName mirrors OpenSSH known_hosts host normalization so
// RemoveHost receives the same host field that Add/knownhosts writes.
func normalizeHostKeyName(hostname string) string {
	hostname = strings.TrimSpace(hostname)
	if hostname == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(hostname)
	if err != nil {
		host = hostname
		port = "22"
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if port == "22" {
		return host
	}
	return "[" + host + "]:" + port
}

type hostKeyVerifier struct {
	service    *HostKeyService
	sessionKey string
}

type strictHostKeyVerifier struct {
	service    *HostKeyService
	sessionKey string
}

func (v strictHostKeyVerifier) Verify(ctx context.Context, hostname string, key model.HostKeyMaterial) error {
	if v.service == nil || v.service.store == nil {
		return errors.New("主机密钥仓储未配置")
	}
	status, err := v.service.verifyStore(hostname, key)
	if err != nil {
		return err
	}
	switch status {
	case model.HostKeyMatch:
		return nil
	case model.HostKeyChanged:
		return fmt.Errorf("%w: %s (%s %s)", ErrHostKeyChanged, hostname, key.Type, key.Fingerprint)
	case model.HostKeyUnknown:
		return fmt.Errorf("%w: %s (%s %s)；请先在 mterm 中手动确认并信任该主机密钥",
			ErrHostKeyUnknown, hostname, key.Type, key.Fingerprint)
	default:
		return fmt.Errorf("未知主机密钥状态 %q", status)
	}
}

func (v hostKeyVerifier) Verify(ctx context.Context, hostname string, key model.HostKeyMaterial) error {
	if v.service == nil {
		return errors.New("主机密钥服务未配置")
	}
	return v.service.Verify(ctx, v.sessionKey, hostname, key)
}
