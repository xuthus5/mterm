package application

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

// MacroGroupService coordinates macro group CRUD, default selection and
// macro migration when a group is deleted.
type MacroGroupService struct {
	repo MacroRepository
}

func NewMacroGroupService(repo MacroRepository) *MacroGroupService {
	return &MacroGroupService{repo: repo}
}

func (s *MacroGroupService) List() ([]model.Group, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("宏分组仓储未配置")
	}
	out, err := s.repo.MacroGroups()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sort < out[j].Sort })
	return out, nil
}

// Default returns the group new macros use unless another is chosen.
func (s *MacroGroupService) Default() (model.Group, bool, error) {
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

func (s *MacroGroupService) FindByName(name string) (model.Group, bool, error) {
	name = strings.TrimSpace(name)
	groups, err := s.List()
	if err != nil {
		return model.Group{}, false, err
	}
	for _, group := range groups {
		if strings.EqualFold(strings.TrimSpace(group.Name), name) {
			return group, true, nil
		}
	}
	return model.Group{}, false, nil
}

// SetDefault marks one macro group as the only default group.
func (s *MacroGroupService) SetDefault(id string) error {
	if s == nil || s.repo == nil {
		return errors.New("宏分组仓储未配置")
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
	return s.repo.SetDefaultMacroGroup(id)
}

// Save creates or renames a macro group after enforcing unique names.
func (s *MacroGroupService) Save(g model.Group) (model.Group, error) {
	if s == nil || s.repo == nil {
		return model.Group{}, errors.New("宏分组仓储未配置")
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
		g.ID = model.NewID("mg")
		g.Sort = len(groups) + 1
	} else {
		g.IsDefault = g.IsDefault || existingDefault
	}
	if err := s.repo.PutMacroGroup(g); err != nil {
		return model.Group{}, err
	}
	return g, nil
}

// RemoveWithDefault moves every macro in id to the current default group,
// then deletes id.
func (s *MacroGroupService) RemoveWithDefault(id string) error {
	if s == nil || s.repo == nil {
		return errors.New("宏分组仓储未配置")
	}
	id = strings.TrimSpace(id)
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
		return errors.New("尚未设置默认宏分组")
	}
	return s.repo.RemoveMacroGroupWithMove(id, defaultGroup.ID)
}

// RemoveWithDelete deletes id and all macros assigned to it. It returns the
// removed macro IDs.
func (s *MacroGroupService) RemoveWithDelete(id string) ([]string, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("宏分组仓储未配置")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("分组 ID 为空")
	}
	if err := s.rejectDefault(id); err != nil {
		return nil, err
	}
	items, err := s.repo.Macros()
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, item := range items {
		if item.GroupID == id {
			removed = append(removed, item.ID)
		}
	}
	if err := s.repo.RemoveMacroGroupWithDelete(id); err != nil {
		return nil, err
	}
	return removed, nil
}

func (s *MacroGroupService) rejectDefault(id string) error {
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
