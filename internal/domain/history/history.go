// Package history contains the pure command-history rules: secret
// detection, redaction and search matching. Persistence lives behind the
// application's HistoryRepository port.
package history

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"mterm/internal/domain/model"
	"mterm/internal/domain/security"
)

const (
	// DefaultMaxEntries is the default number of commands retained.
	DefaultMaxEntries = model.HistoryDefaultMaxEntries
	// MaxEntries is the hard upper bound for retained command history.
	MaxEntries = model.HistoryMaxEntries
)

var secretCommand = regexp.MustCompile(`(?i)(password|passwd|passphrase|token|api[_-]?key|secret)\s*[=:]\s*\S+|curl\s+[^\n]*\s-[uU]\s+\S+`)

// Sensitive reports whether command appears to contain a secret.
func Sensitive(command string) bool { return secretCommand.MatchString(command) }

// Prepare validates, trims and redacts a history entry. Sensitive commands
// are refused unless force is set; callers should prompt before forcing.
func Prepare(entry model.HistoryEntry, force bool) (model.HistoryEntry, error) {
	entry.Command = strings.TrimSpace(entry.Command)
	if entry.Command == "" {
		return model.HistoryEntry{}, errors.New("命令为空")
	}
	if Sensitive(entry.Command) && !force {
		return model.HistoryEntry{}, errors.New("命令可能包含秘密，已拒绝记录")
	}
	if entry.At.IsZero() {
		entry.At = time.Now()
	}
	entry.At = entry.At.UTC()
	entry.Command = security.Redact(entry.Command)
	return entry, nil
}

// NormalizeSearch canonicalizes host and prefix filters.
func NormalizeSearch(host, prefix string) (string, string) {
	return strings.TrimSpace(host), strings.ToLower(strings.TrimSpace(prefix))
}

// Match reports whether entry matches an already-normalized host and prefix.
func Match(entry model.HistoryEntry, host, prefix string) bool {
	if host != "" && entry.HostID != host {
		return false
	}
	if prefix != "" && !strings.HasPrefix(strings.ToLower(entry.Command), prefix) {
		return false
	}
	return true
}
