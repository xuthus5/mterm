package application

import (
	"errors"

	"mterm/internal/domain/model"
)

// SessionService persists the tab list and active tab.
type SessionService struct {
	repo SessionRepository
}

func NewSessionService(repo SessionRepository) *SessionService {
	return &SessionService{repo: repo}
}

func (s *SessionService) Save(records []model.SessionRecord, active int) error {
	if s == nil || s.repo == nil {
		return errors.New("会话仓储未配置")
	}
	return s.repo.SaveSessions(records, active)
}

func (s *SessionService) Restore() ([]model.SessionRecord, int, error) {
	if s == nil || s.repo == nil {
		return nil, 0, errors.New("会话仓储未配置")
	}
	records, err := s.repo.Sessions()
	if err != nil {
		return nil, 0, err
	}
	active, err := s.repo.ActiveTab()
	if err != nil {
		return nil, 0, err
	}
	if len(records) == 0 {
		return records, 0, nil
	}
	if active < 0 || active >= len(records) {
		active = 0
	}
	return records, active, nil
}
