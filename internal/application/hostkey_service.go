package application

import (
	"context"
	"errors"
	"fmt"

	"mterm/internal/domain/model"
)

// HostKeyService verifies host keys and manages trusted host records.
type HostKeyService struct {
	store     HostKeyStore
	confirmer HostKeyConfirmer
}

func NewHostKeyService(store HostKeyStore, confirmer HostKeyConfirmer) *HostKeyService {
	return &HostKeyService{store: store, confirmer: confirmer}
}

// SetConfirmer replaces the interactive host-key confirmer.
func (s *HostKeyService) SetConfirmer(confirmer HostKeyConfirmer) {
	if s != nil {
		s.confirmer = confirmer
	}
}

func (s *HostKeyService) List() ([]model.TrustedHostEntry, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("主机密钥仓储未配置")
	}
	return s.store.List()
}

func (s *HostKeyService) RemoveHost(host string) (int, error) {
	if s == nil || s.store == nil {
		return 0, errors.New("主机密钥仓储未配置")
	}
	return s.store.RemoveHost(host)
}

// Verifier returns a host-key verifier bound to one session key.
func (s *HostKeyService) Verifier(sessionKey string) HostKeyVerifier {
	return hostKeyVerifier{service: s, sessionKey: sessionKey}
}

func (s *HostKeyService) Verify(ctx context.Context, sessionKey, hostname string, key model.HostKeyMaterial) error {
	if s == nil || s.store == nil {
		return errors.New("主机密钥仓储未配置")
	}
	status, err := s.store.Verify(hostname, key)
	if err != nil {
		return err
	}
	switch status {
	case model.HostKeyMatch:
		return nil
	case model.HostKeyChanged:
		return fmt.Errorf("主机密钥已变化: %s (%s %s)", hostname, key.Type, key.Fingerprint)
	case model.HostKeyUnknown:
		if s.confirmer == nil {
			return fmt.Errorf("未知主机密钥: %s %s", key.Type, key.Fingerprint)
		}
		ok, err := s.confirmer.ConfirmHostKey(ctx, HostKeyPrompt{
			SessionKey: sessionKey, Host: hostname, Type: key.Type, Fingerprint: key.Fingerprint,
		})
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("用户拒绝了主机密钥 %s", key.Fingerprint)
		}
		return s.store.Add(hostname, key)
	default:
		return fmt.Errorf("未知主机密钥状态 %q", status)
	}
}

type hostKeyVerifier struct {
	service    *HostKeyService
	sessionKey string
}

func (v hostKeyVerifier) Verify(ctx context.Context, hostname string, key model.HostKeyMaterial) error {
	if v.service == nil {
		return errors.New("主机密钥服务未配置")
	}
	return v.service.Verify(ctx, v.sessionKey, hostname, key)
}
