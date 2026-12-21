package application

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

type defaultGroupRepository interface {
	SetDefaultGroup(id string) error
}

type groupDeleteRepository interface {
	RemoveGroupWithDelete(id string) error
}

// GroupService coordinates group CRUD, ordering and host migration.
type GroupService struct {
	groups GroupRepository
	hosts  HostRepository

	hostRemovedMu sync.Mutex
	hostRemovedFn []func([]string)
}

// AddHostRemovalListener registers a callback for hosts removed by a group
// cascade delete.
func (s *GroupService) AddHostRemovalListener(fn func([]string)) {
	if s == nil || fn == nil {
		return
	}
	s.hostRemovedMu.Lock()
	s.hostRemovedFn = append(s.hostRemovedFn, fn)
	s.hostRemovedMu.Unlock()
}

func (s *GroupService) notifyHostsRemoved(ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	s.hostRemovedMu.Lock()
	listeners := append([]func([]string){}, s.hostRemovedFn...)
	s.hostRemovedMu.Unlock()
	copied := append([]string(nil), ids...)
	for _, fn := range listeners {
		fn(copied)
	}
}

func NewGroupService(groups GroupRepository, hosts HostRepository) *GroupService {
	return &GroupService{groups: groups, hosts: hosts}
}

func (s *GroupService) List() ([]model.Group, error) {
	if s == nil || s.groups == nil {
		return nil, errors.New("分组仓储未配置")
	}
	out, err := s.groups.Groups()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sort < out[j].Sort })
	return out, nil
}

func (s *GroupService) FindByName(name string) (model.Group, bool, error) {
	name = strings.TrimSpace(name)
	groups, err := s.List()
	if err != nil {
		return model.Group{}, false, err
	}
	for _, g := range groups {
		if strings.EqualFold(strings.TrimSpace(g.Name), name) {
			return g, true, nil
		}
	}
	return model.Group{}, false, nil
}

// Default returns the group marked as the default destination for new hosts.
func (s *GroupService) Default() (model.Group, bool, error) {
	groups, err := s.List()
	if err != nil {
		return model.Group{}, false, err
	}
	for _, group := range groups {
		if group.IsDefault {
			return group, true, nil
		}
	}
	for _, group := range groups {
		if group.ID == model.DefaultGroupID {
			return group, true, nil
		}
	}
	return model.Group{}, false, nil
}

// SetDefault marks one group as the only default group.
func (s *GroupService) SetDefault(id string) error {
	if s == nil || s.groups == nil {
		return errors.New("分组仓储未配置")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("分组 ID 为空")
	}
	groups, err := s.List()
	if err != nil {
		return err
	}
	found := false
	for _, group := range groups {
		if group.ID == id {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, id)
	}
	if repo, ok := s.groups.(defaultGroupRepository); ok {
		return repo.SetDefaultGroup(id)
	}
	for _, group := range groups {
		want := group.ID == id
		if group.IsDefault == want {
			continue
		}
		group.IsDefault = want
		if err := s.groups.PutGroup(group); err != nil {
			return err
		}
	}
	return nil
}

// Save creates or renames a group after enforcing non-empty unique names.
func (s *GroupService) Save(g model.Group) (model.Group, error) {
	if s == nil || s.groups == nil {
		return model.Group{}, errors.New("分组仓储未配置")
	}
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" {
		return model.Group{}, errors.New("分组名称不能为空")
	}
	groups, err := s.List()
	if err != nil {
		return model.Group{}, err
	}
	for _, other := range groups {
		if other.ID != g.ID && strings.EqualFold(other.Name, g.Name) {
			return model.Group{}, errors.New("分组名称已存在")
		}
	}
	existingDefault := false
	for _, other := range groups {
		if other.ID == g.ID {
			existingDefault = other.IsDefault
			break
		}
	}
	if g.ID == "" {
		g.ID = model.NewID("g")
		g.Sort = len(groups) + 1
	} else {
		g.IsDefault = g.IsDefault || existingDefault
	}
	if err := s.groups.PutGroup(g); err != nil {
		return model.Group{}, err
	}
	if g.IsDefault {
		if repo, ok := s.groups.(defaultGroupRepository); ok {
			if err := repo.SetDefaultGroup(g.ID); err != nil {
				return model.Group{}, err
			}
		} else {
			for _, other := range groups {
				if other.ID == g.ID || !other.IsDefault {
					continue
				}
				other.IsDefault = false
				if err := s.groups.PutGroup(other); err != nil {
					return model.Group{}, err
				}
			}
		}
	}
	return g, nil
}

// ResolveOrCreate returns the group with name, creating it when missing.
func (s *GroupService) ResolveOrCreate(name string) (model.Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return model.Group{}, nil
	}
	if g, ok, err := s.FindByName(name); err != nil {
		return model.Group{}, err
	} else if ok {
		return g, nil
	}
	return s.Save(model.Group{Name: name})
}

func (s *GroupService) Remove(id string) error {
	if s == nil || s.groups == nil {
		return errors.New("分组仓储未配置")
	}
	if strings.TrimSpace(id) == "" {
		return errors.New("分组 ID 为空")
	}
	if err := s.rejectDefault(id); err != nil {
		return err
	}
	return s.groups.RemoveGroup(id)
}

func (s *GroupService) RemoveWithMove(id, targetID string) error {
	if s == nil || s.groups == nil {
		return errors.New("分组仓储未配置")
	}
	if strings.TrimSpace(id) == "" {
		return errors.New("分组 ID 为空")
	}
	if err := s.rejectDefault(id); err != nil {
		return err
	}
	return s.groups.RemoveGroupWithMove(id, targetID)
}

// RemoveWithDefault moves every host in id to the current default group
// before deleting id.
func (s *GroupService) RemoveWithDefault(id string) error {
	if s == nil || s.groups == nil {
		return errors.New("分组仓储未配置")
	}
	if id == "" {
		return errors.New("分组 ID 为空")
	}
	if err := s.rejectDefault(id); err != nil {
		return err
	}
	defaultGroup, ok, err := s.Default()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("尚未设置默认分组")
	}
	return s.groups.RemoveGroupWithMove(id, defaultGroup.ID)
}

// RemoveWithDelete deletes id and every host assigned to it. It returns the
// removed host IDs so the caller can close their open sessions.
func (s *GroupService) RemoveWithDelete(id string) ([]string, error) {
	if s == nil || s.groups == nil {
		return nil, errors.New("分组仓储未配置")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("分组 ID 为空")
	}
	if err := s.rejectDefault(id); err != nil {
		return nil, err
	}
	var hostIDs []string
	if s.hosts != nil {
		hosts, err := s.hosts.Hosts()
		if err != nil {
			return nil, err
		}
		for _, host := range hosts {
			if host.GroupID == id {
				hostIDs = append(hostIDs, host.ID)
			}
		}
	}
	if repo, ok := s.groups.(groupDeleteRepository); ok {
		if err := repo.RemoveGroupWithDelete(id); err != nil {
			return nil, err
		}
		s.notifyHostsRemoved(hostIDs)
		return hostIDs, nil
	}
	if s.hosts == nil {
		return nil, errors.New("主机仓储未配置")
	}
	if _, err := s.hosts.RemoveHosts(hostIDs); err != nil {
		return nil, err
	}
	if err := s.groups.RemoveGroupWithMove(id, ""); err != nil {
		return nil, err
	}
	s.notifyHostsRemoved(hostIDs)
	return hostIDs, nil
}

func (s *GroupService) rejectDefault(id string) error {
	groups, err := s.List()
	if err != nil {
		return err
	}
	for _, group := range groups {
		if group.ID == id && group.IsDefault {
			return domain.ErrDefaultGroup
		}
	}
	return nil
}

func (s *GroupService) MoveHosts(ids []string, groupID string) error {
	if s == nil || s.hosts == nil {
		return errors.New("主机仓储未配置")
	}
	if len(ids) == 0 {
		return errors.New("未选择主机")
	}
	if groupID != "" {
		groups, err := s.List()
		if err != nil {
			return err
		}
		found := false
		for _, g := range groups {
			if g.ID == groupID {
				found = true
				break
			}
		}
		if !found {
			return errors.New("目标分组不存在")
		}
	}
	return s.hosts.MoveHosts(ids, groupID)
}

func (s *GroupService) Sort(ids []string) error {
	if s == nil || s.groups == nil {
		return errors.New("分组仓储未配置")
	}
	return s.groups.SortGroups(ids)
}
