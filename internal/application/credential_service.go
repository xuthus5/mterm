package application

import (
	"errors"
	"log"
	"strings"
	"sync"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

// CredentialService coordinates session memory, the local credentials
// bucket and the optional OS keyring.
type CredentialService struct {
	creds   CredentialRepository
	keyring Keyring

	mu      sync.Mutex
	secrets map[string]string
}

func NewCredentialService(creds CredentialRepository, keyring Keyring) *CredentialService {
	return &CredentialService{creds: creds, keyring: keyring, secrets: map[string]string{}}
}

func (s *CredentialService) Get(account string) (string, error) {
	if s == nil || s.creds == nil {
		return "", errors.New("凭据仓储未配置")
	}
	value, err := s.creds.Credential(account)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	return value, err
}

func (s *CredentialService) Set(account, value string) error {
	if s == nil || s.creds == nil {
		return errors.New("凭据仓储未配置")
	}
	return s.creds.SetCredential(account, value)
}

func (s *CredentialService) Delete(account string) error {
	if s == nil || s.creds == nil {
		return errors.New("凭据仓储未配置")
	}
	return s.creds.DeleteCredential(account)
}

func (s *CredentialService) DeleteHost(hostID string) error {
	if s == nil || s.creds == nil {
		return errors.New("凭据仓储未配置")
	}
	if hostID == "" {
		return nil
	}
	if err := s.creds.DeleteHostCredentials(hostID); err != nil {
		return err
	}
	if s.keyring != nil && s.keyring.Available() {
		_ = s.keyring.Delete("mterm", hostID+"#password")
		_ = s.keyring.Delete("mterm", hostID+"#passphrase")
	}
	return nil
}

func (s *CredentialService) MemoryGet(key string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.secrets[key]
}

func (s *CredentialService) MemorySet(key, value string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if value == "" {
		delete(s.secrets, key)
	} else {
		s.secrets[key] = value
	}
	s.mu.Unlock()
}

func (s *CredentialService) ClearSession(key string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.secrets, key)
	delete(s.secrets, key+"#passphrase")
	s.mu.Unlock()
}

// Resolve finds a credential in memory, the local bucket and then the
// optional keyring, caching the result for the active session.
func (s *CredentialService) Resolve(sessionKey, hostID, memorySuffix, keyringSuffix string) string {
	if s == nil {
		return ""
	}
	if v := s.MemoryGet(sessionKey + memorySuffix); v != "" {
		return v
	}
	if hostID != "" && hostID != sessionKey {
		if v := s.MemoryGet(hostID + memorySuffix); v != "" {
			return v
		}
	}
	if keyringSuffix != "" && s.creds != nil {
		accounts := make([]string, 0, 2)
		if hostID != "" {
			accounts = append(accounts, hostID+keyringSuffix)
		}
		if sessionKey != "" && sessionKey != hostID {
			accounts = append(accounts, sessionKey+keyringSuffix)
		}
		for _, account := range accounts {
			if v, err := s.Get(account); err == nil && v != "" {
				s.MemorySet(sessionKey+memorySuffix, v)
				return v
			}
		}
	}
	if keyringSuffix == "" || s.keyring == nil || !s.keyring.Available() {
		return ""
	}
	accounts := []string{sessionKey + keyringSuffix}
	if hostID != "" && hostID != sessionKey {
		accounts = append(accounts, hostID+keyringSuffix)
	}
	for _, account := range accounts {
		if v, err := s.keyring.Get("mterm", account); err == nil && v != "" {
			s.MemorySet(sessionKey+memorySuffix, v)
			if s.creds != nil {
				_ = s.creds.SetCredential(account, v)
			}
			return v
		}
	}
	return ""
}

func (s *CredentialService) StoredHost(hostID, suffix string) string {
	if s == nil || hostID == "" {
		return ""
	}
	v, err := s.Get(hostID + suffix)
	if err != nil {
		return ""
	}
	return v
}

func (s *CredentialService) SaveHost(hostID, suffix, value string) error {
	if hostID == "" {
		return nil
	}
	if value == "" {
		s.DeleteHostSuffix(hostID, suffix)
		return nil
	}
	return s.Set(hostID+suffix, value)
}

func (s *CredentialService) DeleteHostSuffix(hostID, suffix string) {
	if s == nil || hostID == "" {
		return
	}
	_ = s.Delete(hostID + suffix)
	if s.keyring != nil && s.keyring.Available() {
		_ = s.keyring.Delete("mterm", hostID+suffix)
	}
}

func isPasswordPrompt(kind, message string) bool {
	text := strings.ToLower(kind + " " + message)
	return strings.Contains(text, "password") || strings.Contains(text, "密码")
}

// RememberPrompted persists a password entered at the interactive prompt.
func (s *CredentialService) RememberPrompted(host model.Host, kind, message, value string) {
	if s == nil || host.Auth != model.AuthPassword || value == "" || !isPasswordPrompt(kind, message) {
		return
	}
	if host.ID == "" {
		return
	}
	if err := s.SaveHost(host.ID, "#password", value); err != nil {
		log.Printf("event=credential.save host_id=%s account=password err=%v", host.ID, err)
	}
}

func (s *CredentialService) SaveKeyring(hostID, password, passphrase string) error {
	if s == nil || s.keyring == nil || !s.keyring.Available() {
		return domain.ErrUnavailable
	}
	if password != "" {
		if err := s.keyring.Set("mterm", hostID+"#password", password); err != nil {
			return err
		}
	}
	if passphrase != "" {
		if err := s.keyring.Set("mterm", hostID+"#passphrase", passphrase); err != nil {
			return err
		}
	}
	return nil
}

func (s *CredentialService) KeyringAvailable() bool {
	return s != nil && s.keyring != nil && s.keyring.Available()
}

func (s *CredentialService) CopyHost(fromID, toID string) error {
	if s == nil || s.creds == nil || fromID == "" || toID == "" {
		return nil
	}
	for _, suffix := range []string{"#password", "#passphrase"} {
		v, err := s.Get(fromID + suffix)
		if err == nil && v != "" {
			if err := s.Set(toID+suffix, v); err != nil {
				return err
			}
		}
	}
	return nil
}
