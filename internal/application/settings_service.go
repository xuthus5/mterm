package application

import (
	"fmt"
	"sync"

	"mterm/internal/domain/model"
)

// SettingsService owns settings normalization, persistence and reset.
type SettingsService struct {
	repo SettingsRepository

	mu        sync.RWMutex
	listeners []func(old, new model.Settings)
}

func NewSettingsService(repo SettingsRepository) *SettingsService {
	return &SettingsService{repo: repo}
}

// AddSaveListener registers a callback invoked synchronously after a
// successful settings save, outside the settings service lock.
func (s *SettingsService) AddSaveListener(fn func(old, new model.Settings)) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	s.listeners = append(s.listeners, fn)
	s.mu.Unlock()
}

func (s *SettingsService) Get() (model.Settings, error) {
	if s == nil || s.repo == nil {
		return model.DefaultSettings(), fmt.Errorf("设置仓储未配置")
	}
	return s.repo.Settings()
}

func (s *SettingsService) Save(v model.Settings) error {
	if s == nil || s.repo == nil {
		return fmt.Errorf("设置仓储未配置")
	}
	old, _ := s.repo.Settings()
	normalized, _ := model.NormalizeSettings(v)
	if err := s.repo.SaveSettings(normalized); err != nil {
		return err
	}
	s.mu.RLock()
	listeners := append([]func(old, new model.Settings){}, s.listeners...)
	s.mu.RUnlock()
	for _, fn := range listeners {
		fn(old, normalized)
	}
	return nil
}

func (s *SettingsService) Reset() (model.Settings, error) {
	v := model.DefaultSettings()
	if err := s.Save(v); err != nil {
		return model.Settings{}, err
	}
	return v, nil
}

func (s *SettingsService) Warnings() []string {
	if s == nil || s.repo == nil {
		return nil
	}
	return s.repo.Warnings()
}
