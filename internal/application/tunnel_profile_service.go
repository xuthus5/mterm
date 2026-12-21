package application

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
	domaintunnel "mterm/internal/domain/tunnel"
)

// TunnelProfileService validates and persists reusable tunnel definitions.
type TunnelProfileService struct {
	repo  TunnelRepository
	hosts *HostService
}

func NewTunnelProfileService(repo TunnelRepository, hosts *HostService) *TunnelProfileService {
	return &TunnelProfileService{repo: repo, hosts: hosts}
}

func (s *TunnelProfileService) List() ([]model.TunnelProfile, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("隧道配置仓储未配置")
	}
	items, err := s.repo.Tunnels()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Sort != items[j].Sort {
			return items[i].Sort < items[j].Sort
		}
		left, right := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
		if left == right {
			return items[i].ID < items[j].ID
		}
		return left < right
	})
	return items, nil
}

func (s *TunnelProfileService) ListForHost(hostID string) ([]model.TunnelProfile, error) {
	if strings.TrimSpace(hostID) == "" {
		return nil, nil
	}
	items, err := s.List()
	if err != nil {
		return nil, err
	}
	out := make([]model.TunnelProfile, 0)
	for _, item := range items {
		if item.HostID == hostID {
			out = append(out, item)
		}
	}
	return out, nil
}

// Get returns one saved tunnel profile by ID.
func (s *TunnelProfileService) Get(id string) (model.TunnelProfile, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return model.TunnelProfile{}, errors.New("隧道配置 ID 为空")
	}
	items, err := s.List()
	if err != nil {
		return model.TunnelProfile{}, err
	}
	for _, item := range items {
		if item.ID == id {
			return item, nil
		}
	}
	return model.TunnelProfile{}, fmt.Errorf("%w: 隧道配置 %s", domain.ErrNotFound, id)
}

func (s *TunnelProfileService) Save(v model.TunnelProfile) (model.TunnelProfile, error) {
	if s == nil || s.repo == nil {
		return model.TunnelProfile{}, errors.New("隧道配置仓储未配置")
	}
	normalized, _, err := domaintunnel.NormalizeProfile(v)
	if err != nil {
		return model.TunnelProfile{}, err
	}
	if s.hosts != nil {
		if _, err := s.hosts.Get(normalized.HostID); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return model.TunnelProfile{}, errors.New("关联主机不存在")
			}
			return model.TunnelProfile{}, err
		}
	}
	existing, err := s.repo.Tunnels()
	if err != nil {
		return model.TunnelProfile{}, err
	}
	maxSort := 0
	for _, item := range existing {
		if item.Sort > maxSort {
			maxSort = item.Sort
		}
		if item.ID == normalized.ID {
			continue
		}
		if item.HostID != normalized.HostID {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(item.Name), normalized.Name) {
			return model.TunnelProfile{}, fmt.Errorf("%w: 同一主机下已存在同名隧道配置 %q", domain.ErrConflict, normalized.Name)
		}
		other, _, compareErr := domaintunnel.NormalizeProfile(item)
		if compareErr == nil && domaintunnel.ListenerClass(other.Protocol) == domaintunnel.ListenerClass(normalized.Protocol) &&
			strings.EqualFold(other.ListenHost, normalized.ListenHost) && other.ListenPort == normalized.ListenPort {
			return model.TunnelProfile{}, fmt.Errorf("%w: 监听地址 %s:%d 已被配置 %q 使用", domain.ErrConflict,
				normalized.ListenHost, normalized.ListenPort, item.Name)
		}
	}
	if normalized.CreatedAt.IsZero() {
		for _, item := range existing {
			if item.ID == normalized.ID {
				normalized.CreatedAt = item.CreatedAt
				break
			}
		}
	}
	if normalized.Sort == 0 {
		for _, item := range existing {
			if item.ID == normalized.ID && item.Sort > 0 {
				normalized.Sort = item.Sort
				break
			}
		}
		if normalized.Sort == 0 {
			normalized.Sort = maxSort + 1
		}
	}
	return s.repo.PutTunnel(normalized)
}

func (s *TunnelProfileService) Remove(id string) error {
	if s == nil || s.repo == nil {
		return errors.New("隧道配置仓储未配置")
	}
	if strings.TrimSpace(id) == "" {
		return errors.New("隧道配置 ID 为空")
	}
	return s.repo.RemoveTunnel(id)
}

func (s *TunnelProfileService) Duplicate(id string) (model.TunnelProfile, error) {
	items, err := s.List()
	if err != nil {
		return model.TunnelProfile{}, err
	}
	var original model.TunnelProfile
	found := false
	for _, item := range items {
		if item.ID == id {
			original, found = item, true
			break
		}
	}
	if !found {
		return model.TunnelProfile{}, fmt.Errorf("%w: 隧道配置 %s", domain.ErrNotFound, id)
	}
	copyProfile := original
	copyProfile.ID = ""
	copyProfile.CreatedAt = time.Time{}
	copyProfile.UpdatedAt = time.Time{}
	copyProfile.Sort = 0
	base := original.Name + " 副本"
	copyProfile.Name = base
	used := make(map[string]bool)
	for _, item := range items {
		if item.HostID == original.HostID {
			used[strings.ToLower(strings.TrimSpace(item.Name))] = true
		}
	}
	for n := 2; used[strings.ToLower(copyProfile.Name)]; n++ {
		copyProfile.Name = fmt.Sprintf("%s %d", base, n)
	}
	if listenConflict(items, copyProfile) {
		for offset := 1; offset <= 65535; offset++ {
			port := original.ListenPort + offset
			if port > 65535 {
				port -= 65535
			}
			copyProfile.ListenPort = port
			if !listenConflict(items, copyProfile) {
				break
			}
		}
	}
	return s.Save(copyProfile)
}

func listenConflict(items []model.TunnelProfile, candidate model.TunnelProfile) bool {
	class := domaintunnel.ListenerClass(candidate.Protocol)
	for _, item := range items {
		if item.HostID != candidate.HostID || domaintunnel.ListenerClass(item.Protocol) != class {
			continue
		}
		if strings.EqualFold(item.ListenHost, candidate.ListenHost) && item.ListenPort == candidate.ListenPort {
			return true
		}
	}
	return false
}
