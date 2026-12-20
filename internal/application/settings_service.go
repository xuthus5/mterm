package application

import (
	"fmt"

	"mterm/internal/domain/model"
)

// SettingsService owns settings normalization, persistence and reset.
type SettingsService struct {
	repo SettingsRepository
}

func NewSettingsService(repo SettingsRepository) *SettingsService {
	return &SettingsService{repo: repo}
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
	normalized, _ := model.NormalizeSettings(v)
	return s.repo.SaveSettings(normalized)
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
