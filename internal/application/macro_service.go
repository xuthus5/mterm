package application

import (
	"errors"

	"mterm/internal/domain/macro"
	"mterm/internal/domain/model"
)

// MacroService coordinates macro validation, ordering and persistence.
type MacroService struct {
	repo   MacroRepository
	groups *MacroGroupService
}

func NewMacroService(repo MacroRepository, groups *MacroGroupService) *MacroService {
	return &MacroService{repo: repo, groups: groups}
}

func (s *MacroService) List() ([]model.Macro, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("宏仓储未配置")
	}
	return s.repo.Macros()
}

// Upsert validates a macro against the current list and saves the result.
func (s *MacroService) Upsert(id string, value model.Macro) (model.Macro, error) {
	items, err := s.List()
	if err != nil {
		return model.Macro{}, err
	}
	existingID := id
	if existingID == "" {
		existingID = value.ID
	}
	existingGroup := ""
	for _, item := range items {
		if item.ID == existingID {
			existingGroup = item.GroupID
			break
		}
	}
	groupID, err := s.resolveGroupID(value.GroupID, existingGroup)
	if err != nil {
		return model.Macro{}, err
	}
	value.GroupID = groupID
	manager := macro.New(items)
	saved, err := manager.Put(id, value)
	if err != nil {
		return model.Macro{}, err
	}
	if err := s.repo.SaveMacros(manager.List()); err != nil {
		return model.Macro{}, err
	}
	return saved, nil
}

func (s *MacroService) Remove(id string) error {
	items, err := s.List()
	if err != nil {
		return err
	}
	manager := macro.New(items)
	if !manager.Remove(id) {
		return errors.New("宏不存在")
	}
	return s.repo.SaveMacros(manager.List())
}

func (s *MacroService) Replace(items []model.Macro) error {
	if len(items) == 0 {
		return s.repo.SaveMacros(nil)
	}
	if s.groups == nil {
		return errors.New("宏分组服务未配置")
	}
	groups, err := s.groups.List()
	if err != nil {
		return err
	}
	defaultGroup, ok, err := s.groups.Default()
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(groups))
	for _, group := range groups {
		known[group.ID] = true
	}
	manager := macro.New(nil)
	for i := range items {
		item := items[i]
		if item.GroupID == "" {
			if !ok {
				return errors.New("尚未设置默认宏分组")
			}
			item.GroupID = defaultGroup.ID
		} else if !known[item.GroupID] {
			return errors.New("宏分组不存在")
		}
		saved, err := manager.Put(item.ID, item)
		if err != nil {
			return err
		}
		_ = saved
	}
	return s.repo.SaveMacros(manager.List())
}

func DangerousCommand(command string) bool { return macro.Dangerous(command) }

func (s *MacroService) resolveGroupID(groupID, existingGroupID string) (string, error) {
	if s.groups == nil {
		return "", errors.New("宏分组服务未配置")
	}
	groups, err := s.groups.List()
	if err != nil {
		return "", err
	}
	if groupID != "" {
		for _, group := range groups {
			if group.ID == groupID {
				return groupID, nil
			}
		}
		return "", errors.New("宏分组不存在")
	}
	if existingGroupID != "" {
		for _, group := range groups {
			if group.ID == existingGroupID {
				return existingGroupID, nil
			}
		}
	}
	if def, ok, err := s.groups.Default(); err != nil {
		return "", err
	} else if ok {
		return def.ID, nil
	}
	return "", errors.New("尚未设置默认宏分组")
}
