package application

import (
	"errors"

	"mterm/internal/domain/macro"
	"mterm/internal/domain/model"
)

// MacroService coordinates macro validation, ordering and persistence.
type MacroService struct {
	repo MacroRepository
}

func NewMacroService(repo MacroRepository) *MacroService {
	return &MacroService{repo: repo}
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
	manager := macro.New(nil)
	for _, item := range items {
		saved, err := manager.Put(item.ID, item)
		if err != nil {
			return err
		}
		_ = saved
	}
	return s.repo.SaveMacros(manager.List())
}

func DangerousCommand(command string) bool { return macro.Dangerous(command) }
