package application

import (
	"errors"
	"sync"

	"mterm/internal/domain/history"
	"mterm/internal/domain/model"
)

const historyQueueCapacity = 1024

// HistoryService enforces secret filtering, persistence bounds and async
// terminal recording.
type HistoryService struct {
	repo     HistoryRepository
	settings *SettingsService

	queue chan model.HistoryEntry
	stop  chan struct{}
	mu    sync.Mutex
	start bool
	ended bool
	wg    sync.WaitGroup
}

func NewHistoryService(repo HistoryRepository, settings *SettingsService) *HistoryService {
	return &HistoryService{
		repo: repo, settings: settings,
		queue: make(chan model.HistoryEntry, historyQueueCapacity),
		stop:  make(chan struct{}),
	}
}

func historyLimit(v int) int {
	if v < 1 || v > history.MaxEntries {
		return history.DefaultMaxEntries
	}
	return v
}

func (s *HistoryService) maxEntries() int {
	if s != nil && s.settings != nil {
		if cfg, err := s.settings.Get(); err == nil {
			return historyLimit(cfg.HistoryMaxEntries)
		}
	}
	return history.DefaultMaxEntries
}

// Record appends entry only while history recording is enabled.
func (s *HistoryService) Record(entry model.HistoryEntry) (model.HistoryEntry, bool, error) {
	if s == nil || s.repo == nil {
		return model.HistoryEntry{}, false, errors.New("历史仓储未配置")
	}
	limit := history.DefaultMaxEntries
	if s.settings != nil {
		cfg, err := s.settings.Get()
		if err != nil {
			return model.HistoryEntry{}, false, err
		}
		if !cfg.HistoryEnabled {
			return model.HistoryEntry{}, false, nil
		}
		limit = historyLimit(cfg.HistoryMaxEntries)
	}
	out, err := s.appendWithLimit(entry, false, limit)
	return out, err == nil, err
}

// Enqueue records a terminal command without blocking the terminal reader.
func (s *HistoryService) Enqueue(entry model.HistoryEntry) {
	if s == nil || s.repo == nil {
		return
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	if !s.start {
		s.start = true
		s.wg.Add(1)
		go s.run()
	}
	s.mu.Unlock()
	select {
	case s.queue <- entry:
	default:
	}
}

func (s *HistoryService) run() {
	defer s.wg.Done()
	for {
		select {
		case entry := <-s.queue:
			_, _, _ = s.Record(entry)
		case <-s.stop:
			for {
				select {
				case entry := <-s.queue:
					_, _, _ = s.Record(entry)
				default:
					return
				}
			}
		}
	}
}

// Close flushes queued terminal commands and stops the worker.
func (s *HistoryService) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.ended {
		s.ended = true
		close(s.stop)
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// Append validates, redacts and stores one history entry.
func (s *HistoryService) Append(entry model.HistoryEntry, force bool) (model.HistoryEntry, error) {
	if s == nil || s.repo == nil {
		return model.HistoryEntry{}, errors.New("历史仓储未配置")
	}
	return s.appendWithLimit(entry, force, s.maxEntries())
}

func (s *HistoryService) appendWithLimit(entry model.HistoryEntry, force bool, limit int) (model.HistoryEntry, error) {
	prepared, err := history.Prepare(entry, force)
	if err != nil {
		return model.HistoryEntry{}, err
	}
	return s.repo.AppendHistory(prepared, historyLimit(limit))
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
	return s.repo.TrimHistory(s.maxEntries())
}
