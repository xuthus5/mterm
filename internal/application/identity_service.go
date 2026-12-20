package application

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"mterm/internal/domain/model"
)

// IdentityService coordinates key inventory records and local key files.
type IdentityService struct {
	identities IdentityRepository
	keyFiles   KeyFilePort
}

func NewIdentityService(identities IdentityRepository, keyFiles KeyFilePort) *IdentityService {
	return &IdentityService{identities: identities, keyFiles: keyFiles}
}

func (s *IdentityService) List() ([]model.Identity, error) {
	if s == nil || s.identities == nil {
		return nil, errors.New("密钥仓储未配置")
	}
	return s.identities.Identities()
}

func (s *IdentityService) Upsert(identity model.Identity) (model.Identity, error) {
	if s == nil || s.identities == nil {
		return model.Identity{}, errors.New("密钥仓储未配置")
	}
	if strings.TrimSpace(identity.Path) == "" {
		return model.Identity{}, errors.New("密钥路径为空")
	}
	return s.identities.PutIdentity(identity)
}

func (s *IdentityService) Remove(id string) error {
	if s == nil || s.identities == nil {
		return errors.New("密钥仓储未配置")
	}
	return s.identities.RemoveIdentity(id)
}

func (s *IdentityService) FindByPath(path string) (model.Identity, error) {
	if s == nil || s.identities == nil {
		return model.Identity{}, errors.New("密钥仓储未配置")
	}
	return s.identities.FindIdentityByPath(path)
}

func (s *IdentityService) ExpandPath(path string) (string, error) {
	if s == nil || s.keyFiles == nil {
		return "", errors.New("密钥文件适配器未配置")
	}
	return s.keyFiles.ExpandPath(path)
}

func (s *IdentityService) CheckKey(path string) (model.KeyFileInfo, error) {
	if s == nil || s.keyFiles == nil {
		return model.KeyFileInfo{}, errors.New("密钥文件适配器未配置")
	}
	return s.keyFiles.CheckKey(path)
}

func (s *IdentityService) ScanDir(dir string) ([]model.LocalKeyInfo, error) {
	if s == nil || s.keyFiles == nil {
		return nil, errors.New("密钥文件适配器未配置")
	}
	return s.keyFiles.ScanDir(dir)
}

func (s *IdentityService) ReadFile(path string) (string, error) {
	if s == nil || s.keyFiles == nil {
		return "", errors.New("密钥文件适配器未配置")
	}
	return s.keyFiles.ReadFile(path)
}

// IdentityFor returns the private-key material for h, or "" when absent.
func (s *IdentityService) IdentityFor(h model.Host) string {
	path := strings.TrimSpace(h.KeyPath)
	if path == "" {
		path = "~/.ssh/id_ed25519"
	}
	expanded, err := s.ExpandPath(path)
	if err != nil {
		return ""
	}
	content, err := s.ReadFile(expanded)
	if err != nil {
		return ""
	}
	return content
}

// CertificateFor returns the SSH certificate for h, or "" when optional and
// absent. An explicitly configured missing certificate is an error.
func (s *IdentityService) CertificateFor(h model.Host) (string, error) {
	explicit := strings.TrimSpace(h.CertPath)
	path := explicit
	if path == "" {
		keyPath := strings.TrimSpace(h.KeyPath)
		if keyPath == "" {
			keyPath = "~/.ssh/id_ed25519"
		}
		path = keyPath + "-cert.pub"
	}
	expanded, err := s.ExpandPath(path)
	if err != nil {
		return "", err
	}
	content, err := s.ReadFile(expanded)
	if err != nil {
		if explicit == "" && errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("读取证书 %s: %w", expanded, err)
	}
	return content, nil
}

// Generate creates a new Ed25519 key pair and records only its inventory
// metadata; private key bytes never enter bbolt.
func (s *IdentityService) Generate(dir, name, comment string) (model.Identity, error) {
	if s == nil || s.keyFiles == nil || s.identities == nil {
		return model.Identity{}, errors.New("密钥服务未配置")
	}
	privatePath, _, publicKey, err := s.keyFiles.GenerateEd25519(dir, name, comment)
	if err != nil {
		return model.Identity{}, err
	}
	return s.Upsert(model.Identity{Name: name, Path: privatePath, PublicKey: publicKey})
}

// DeleteFile removes a private/public key pair inside dir and forgets its
// inventory record. Files outside dir are always refused.
func (s *IdentityService) DeleteFile(dir, path string) error {
	if s == nil || s.identities == nil || s.keyFiles == nil {
		return errors.New("密钥服务未配置")
	}
	dirExpanded, err := s.keyFiles.ExpandPath(dir)
	if err != nil {
		return err
	}
	filePath, err := s.keyFiles.ExpandPath(path)
	if err != nil {
		return err
	}
	dirClean := filepath.Clean(dirExpanded)
	fileClean := filepath.Clean(filePath)
	if filepath.Dir(fileClean) != dirClean {
		return errors.New("只能删除密钥目录内的文件")
	}
	if err := os.Remove(fileClean); err != nil {
		return err
	}
	_ = os.Remove(fileClean + ".pub")
	items, err := s.identities.Identities()
	if err != nil {
		return err
	}
	for _, item := range items {
		expanded, expandErr := s.keyFiles.ExpandPath(item.Path)
		if expandErr == nil && filepath.Clean(expanded) == fileClean {
			if removeErr := s.identities.RemoveIdentity(item.ID); removeErr != nil {
				return removeErr
			}
		}
	}
	return nil
}
