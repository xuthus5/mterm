package application

import (
	"errors"

	"mterm/internal/domain/history"
	"mterm/internal/domain/model"
)

// HistoryService enforces secret filtering and persistence bounds.
type HistoryService struct {
	repo     HistoryRepository
	settings *SettingsService
}

func NewHistoryService(repo HistoryRepository, settings *SettingsService) *HistoryService {
	return &HistoryService{repo: repo, settings: settings}
}

// Record appends entry only while history recording is enabled.
func (s *HistoryService) Record(entry model.HistoryEntry) (model.HistoryEntry, bool, error) {
	if s == nil || s.repo == nil {
		return model.HistoryEntry{}, false, errors.New("历史仓储未配置")
	}
	if s.settings != nil {
		cfg, err := s.settings.Get()
		if err != nil {
			return model.HistoryEntry{}, false, err
		}
		if !cfg.HistoryEnabled {
			return model.HistoryEntry{}, false, nil
		}
	}
	out, err := s.Append(entry, false)
	return out, err == nil, err
}

// Append validates, redacts and stores one history entry.
func (s *HistoryService) Append(entry model.HistoryEntry, force bool) (model.HistoryEntry, error) {
	if s == nil || s.repo == nil {
		return model.HistoryEntry{}, errors.New("历史仓储未配置")
	}
	prepared, err := history.Prepare(entry, force)
	if err != nil {
		return model.HistoryEntry{}, err
	}
	return s.repo.AppendHistory(prepared)
}

func (s *HistoryService) Search(host, prefix string, limit int) ([]model.HistoryEntry, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("历史仓储未配置")
	}
	host, prefix = history.NormalizeSearch(host, prefix)
	return s.repo.SearchHistory(host, prefix, limit)
}

func (s *HistoryService) List() ([]model.HistoryEntry, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("历史仓储未配置")
	}
	return s.repo.History()
}

func (s *HistoryService) Trim() error {
	if s == nil || s.repo == nil {
		return errors.New("历史仓储未配置")
	}
	return s.repo.TrimHistory(history.MaxEntries)
}
