package application

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

// HostService validates and coordinates host operations.
type HostService struct {
	hosts      HostRepository
	groups     GroupRepository
	identities IdentityRepository
	creds      CredentialRepository

	hooksMu   sync.Mutex
	removedFn []func([]string)
}

// AddRemovalListener registers a callback invoked after hosts are deleted.
func (s *HostService) AddRemovalListener(fn func([]string)) {
	if s == nil || fn == nil {
		return
	}
	s.hooksMu.Lock()
	s.removedFn = append(s.removedFn, fn)
	s.hooksMu.Unlock()
}

func (s *HostService) notifyRemoved(ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	s.hooksMu.Lock()
	listeners := append([]func([]string){}, s.removedFn...)
	s.hooksMu.Unlock()
	copied := append([]string(nil), ids...)
	for _, fn := range listeners {
		fn(copied)
	}
}

func NewHostService(hosts HostRepository, groups GroupRepository, identities IdentityRepository, creds CredentialRepository) *HostService {
	return &HostService{hosts: hosts, groups: groups, identities: identities, creds: creds}
}

func (s *HostService) List() ([]model.Host, error) {
	if s == nil || s.hosts == nil {
		return nil, errors.New("主机仓储未配置")
	}
	return s.hosts.Hosts()
}

func (s *HostService) Get(id string) (model.Host, error) {
	if s == nil || s.hosts == nil {
		return model.Host{}, errors.New("主机仓储未配置")
	}
	return s.hosts.Host(id)
}

// Validate normalizes and checks a host before persistence.
func (s *HostService) Validate(h model.Host) (model.Host, error) {
	h.Addr = model.NormalizeAddress(h.Addr)
	h.Name = strings.TrimSpace(h.Name)
	h.User = strings.TrimSpace(h.User)
	h.ProxyJump = strings.TrimSpace(h.ProxyJump)
	h.KeyPath = strings.TrimSpace(h.KeyPath)
	h.CertPath = strings.TrimSpace(h.CertPath)
	if h.Addr == "" {
		return model.Host{}, errors.New("主机地址不能为空")
	}
	if h.User == "" {
		return model.Host{}, errors.New("用户名不能为空")
	}
	if h.Port == 0 {
		h.Port = 22
	}
	if h.Port < 1 || h.Port > 65535 {
		return model.Host{}, fmt.Errorf("端口无效: %d", h.Port)
	}
	if h.Name == "" {
		h.Name = h.Addr
	}
	switch h.Auth {
	case "", model.AuthAgent, model.AuthPassword, model.AuthKey, model.AuthKeyboardExec:
		if h.Auth == "" {
			h.Auth = model.AuthAgent
		}
	default:
		return model.Host{}, fmt.Errorf("不支持的认证方式: %s", h.Auth)
	}
	if h.ProxyJump != "" {
		if err := ValidateProxyJump(h.ProxyJump); err != nil {
			return model.Host{}, err
		}
	}
	if h.GroupID != "" && s.groups != nil {
		groups, err := s.groups.Groups()
		if err != nil {
			return model.Host{}, err
		}
		found := false
		for _, g := range groups {
			if g.ID == h.GroupID {
				found = true
				break
			}
		}
		if !found {
			return model.Host{}, errors.New("目标分组不存在")
		}
	}
	return h, nil
}

func (s *HostService) Save(h model.Host) (model.Host, error) {
	if s == nil || s.hosts == nil {
		return model.Host{}, errors.New("主机仓储未配置")
	}
	validated, err := s.Validate(h)
	if err != nil {
		return model.Host{}, err
	}
	h = validated
	if h.ID == "" {
		return s.hosts.AddHost(h)
	}
	if old, err := s.hosts.Host(h.ID); err == nil {
		if h.CreatedAt.IsZero() {
			h.CreatedAt = old.CreatedAt
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return model.Host{}, err
	}
	if err := s.hosts.PutHost(h); err != nil {
		return model.Host{}, err
	}
	return h, nil
}

// SaveWithGroup saves h and resolves/creates a group by display name.
func (s *HostService) SaveWithGroup(h model.Host, groupName string, groups *GroupService) (model.Host, error) {
	groupName = strings.TrimSpace(groupName)
	if groupName != "" && groups != nil {
		g, err := groups.ResolveOrCreate(groupName)
		if err != nil {
			return model.Host{}, err
		}
		h.GroupID = g.ID
	} else if groupName == "" {
		h.GroupID = ""
	}
	return s.Save(h)
}

func (s *HostService) Delete(id string) error {
	if s == nil || s.hosts == nil {
		return errors.New("主机仓储未配置")
	}
	if err := s.hosts.RemoveHost(id); err != nil {
		return err
	}
	s.notifyRemoved([]string{id})
	return nil
}

func (s *HostService) DeleteMany(ids []string) (int, error) {
	if s == nil || s.hosts == nil {
		return 0, errors.New("主机仓储未配置")
	}
	removed, err := s.hosts.RemoveHosts(ids)
	if err == nil && removed > 0 {
		s.notifyRemoved(ids)
	}
	return removed, err
}

// Duplicate copies a host, resetting identity/timestamps, and copies its
// locally stored credentials to the new host ID.
func (s *HostService) Duplicate(id string) (model.Host, error) {
	original, err := s.Get(id)
	if err != nil {
		return model.Host{}, err
	}
	duplicate := original
	duplicate.ID = ""
	duplicate.Name = original.Label() + " 副本"
	duplicate.CreatedAt = time.Time{}
	duplicate.UpdatedAt = time.Time{}
	duplicate.LastConnectedAt = time.Time{}
	duplicate.Sort = 0
	saved, err := s.Save(duplicate)
	if err != nil {
		return model.Host{}, err
	}
	if s.creds != nil {
		for _, suffix := range []string{"#password", "#passphrase"} {
			if secret, getErr := s.creds.Credential(original.ID + suffix); getErr == nil && secret != "" {
				if setErr := s.creds.SetCredential(saved.ID+suffix, secret); setErr != nil {
					_ = s.hosts.RemoveHost(saved.ID)
					return model.Host{}, setErr
				}
			}
		}
	}
	return saved, nil
}

func (s *HostService) Move(ids []string, groupID string) error {
	if s == nil || s.hosts == nil {
		return errors.New("主机仓储未配置")
	}
	return s.hosts.MoveHosts(ids, groupID)
}

func (s *HostService) Sort(ids []string) error {
	if s == nil || s.hosts == nil {
		return errors.New("主机仓储未配置")
	}
	return s.hosts.SortHosts(ids)
}

// Reorder moves src to target's group and places it immediately before
// target in the same group, matching the sidebar drag behavior.
func (s *HostService) Reorder(src, target string) error {
	if src == "" || target == "" || src == target {
		return nil
	}
	host, err := s.Get(src)
	if err != nil {
		return err
	}
	tgt, err := s.Get(target)
	if err != nil {
		return err
	}
	host.GroupID = tgt.GroupID
	if _, err := s.Save(host); err != nil {
		return err
	}
	all, err := s.List()
	if err != nil {
		return err
	}
	var ids []string
	for _, h := range all {
		if h.GroupID != host.GroupID || h.ID == host.ID {
			continue
		}
		if h.ID == target {
			ids = append(ids, host.ID)
		}
		ids = append(ids, h.ID)
	}
	found := false
	for _, id := range ids {
		if id == host.ID {
			found = true
		}
	}
	if !found {
		ids = append(ids, host.ID)
	}
	return s.Sort(ids)
}

// TouchLastConnected updates the host's last successful connection time.
func (s *HostService) TouchLastConnected(id string) error {
	h, err := s.Get(id)
	if err != nil {
		return err
	}
	if !h.LastConnectedAt.IsZero() && time.Since(h.LastConnectedAt) <= time.Second {
		return nil
	}
	h.LastConnectedAt = time.Now()
	_, err = s.Save(h)
	return err
}

// ValidateProxyJump accepts user@host[:port], rejects whitespace and keeps
// the same semantics as the SSH adapter.
func ValidateProxyJump(spec string) error {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.ContainsAny(spec, " \t\r\n") {
		return errors.New("ProxyJump 格式无效")
	}
	host := spec
	if i := strings.LastIndex(spec, "@"); i >= 0 {
		host = spec[i+1:]
	}
	if host == "" || strings.Contains(host, "//") {
		return errors.New("ProxyJump 主机为空")
	}
	if !strings.Contains(host, ":") {
		return nil
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		if net.ParseIP(host) == nil {
			return fmt.Errorf("ProxyJump 地址无效: %w", err)
		}
	}
	return nil
}
