// Package history stores optional command history with bounded size and
// conservative filtering of secrets.
package history

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"mterm/internal/model"
	"mterm/internal/security"
)

var secretCommand = regexp.MustCompile(`(?i)(password|passwd|passphrase|token|api[_-]?key|secret)\s*[=:]\s*\S+|curl\s+[^\n]*\s-[uU]\s+\S+`)

// Store is an in-memory history with an optional JSON backing file.
type Store struct {
	mu      sync.Mutex
	path    string
	max     int
	entries []model.HistoryEntry
}

// New returns a history capped at max entries. max <= 0 uses 2000.
func New(path string, max int) *Store {
	if max <= 0 {
		max = 2000
	}
	s := &Store{path: path, max: max}
	if path != "" {
		_ = s.load()
	}
	return s
}

// Sensitive reports whether command appears to contain a secret.
func Sensitive(command string) bool { return secretCommand.MatchString(command) }

// Add records a command. Sensitive commands are refused unless force is set;
// callers should prompt before forcing.
func (s *Store) Add(e model.HistoryEntry, force bool) error {
	e.Command = strings.TrimSpace(e.Command)
	if e.Command == "" {
		return errors.New("命令为空")
	}
	if Sensitive(e.Command) && !force {
		return errors.New("命令可能包含秘密，已拒绝记录")
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	if e.ID == "" {
		e.ID = "hist-" + e.At.UTC().Format("20060102150405.000000000")
	}
	e.Command = security.Redact(e.Command)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)
	if len(s.entries) > s.max {
		s.entries = append([]model.HistoryEntry(nil), s.entries[len(s.entries)-s.max:]...)
	}
	return s.saveLocked()
}

// Search returns newest-first entries for host with a command prefix.
func (s *Store) Search(host, prefix string, limit int) []model.HistoryEntry {
	if limit <= 0 {
		limit = 100
	}
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.HistoryEntry, 0, limit)
	for i := len(s.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := s.entries[i]
		if host != "" && e.HostID != host {
			continue
		}
		if prefix != "" && !strings.HasPrefix(strings.ToLower(e.Command), prefix) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// All returns a copy in chronological order.
func (s *Store) All() []model.HistoryEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.HistoryEntry(nil), s.entries...)
}

func (s *Store) load() error {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var entries []model.HistoryEntry
	if err := json.Unmarshal(b, &entries); err != nil {
		return err
	}
	if len(entries) > s.max {
		entries = entries[len(entries)-s.max:]
	}
	s.entries = entries
	return nil
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".mterm-history-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, s.path)
}
