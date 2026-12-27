package store

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

func historyIdentity(hostID, command string) string {
	return hostID + "\x00" + command
}

func loadHistoryIndex(b *bolt.Bucket) (map[string]string, [][]byte, error) {
	index := map[string]string{}
	var duplicates [][]byte
	cursor := b.Cursor()
	for k, v := cursor.First(); k != nil; k, v = cursor.Next() {
		var entry model.HistoryEntry
		if err := decode(v, &entry); err != nil {
			return nil, nil, fmt.Errorf("读取历史记录 %x: %w", k, err)
		}
		identity := historyIdentity(entry.HostID, entry.Command)
		if old, duplicate := index[identity]; duplicate {
			duplicates = append(duplicates, []byte(old))
		}
		index[identity] = string(k)
	}
	return index, duplicates, nil
}

// AppendHistory records one entry, moves an identical command for the same
// host to the newest position, and trims the bucket in the same transaction.
func (s *Store) AppendHistory(entry model.HistoryEntry, max int) (model.HistoryEntry, error) {
	entry.Command = strings.TrimSpace(entry.Command)
	if entry.Command == "" {
		return model.HistoryEntry{}, errors.New("命令为空")
	}
	if max <= 0 {
		max = MaxHistoryEntries
	}
	if entry.At.IsZero() {
		entry.At = time.Now()
	}
	entry.At = entry.At.UTC()

	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	err := s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHistory)
		if err != nil {
			return err
		}
		count, err := historyCountTx(tx, b)
		if err != nil {
			return err
		}
		if !s.historyIndexLoaded {
			index, duplicates, err := loadHistoryIndex(b)
			if err != nil {
				return err
			}
			s.historyIndex, s.historyIndexLoaded = index, true
			for _, key := range duplicates {
				if err := b.Delete(key); err != nil {
					return err
				}
				count--
			}
		}
		if s.historyIndex == nil {
			s.historyIndex = map[string]string{}
		}
		identity := historyIdentity(entry.HostID, entry.Command)
		if oldKey, duplicate := s.historyIndex[identity]; duplicate {
			if err := b.Delete([]byte(oldKey)); err != nil {
				return err
			}
			count--
		}
		previous, err := getMetaUint64(tx, metaHistorySeq)
		if err != nil {
			return err
		}
		seq := previous + 1
		if err := putMetaUint64(tx, metaHistorySeq, seq); err != nil {
			return err
		}
		if entry.ID == "" {
			entry.ID = fmt.Sprintf("hist-%d-%d", entry.At.UnixMilli(), seq)
		}
		key := historyKey(entry.At.UnixMilli(), seq)
		if err := putJSONBytes(b, key, entry); err != nil {
			return err
		}
		s.historyIndex[identity] = string(key)
		count++
		removed, err := trimHistoryBucket(b, count, max, func(_, value []byte) error {
			var existing model.HistoryEntry
			if err := decode(value, &existing); err != nil {
				return err
			}
			delete(s.historyIndex, historyIdentity(existing.HostID, existing.Command))
			return nil
		})
		if err != nil {
			return err
		}
		count -= removed
		return putMetaInt(tx, metaHistoryCount, count)
	})
	if err != nil {
		s.historyIndex = nil
		s.historyIndexLoaded = false
		return model.HistoryEntry{}, err
	}
	return entry, nil
}

func historyCountTx(tx *bolt.Tx, b *bolt.Bucket) (int, error) {
	meta, err := requireBucket(tx, bucketMeta)
	if err != nil {
		return 0, err
	}
	if raw := meta.Get([]byte(metaHistoryCount)); raw != nil {
		n, err := strconv.Atoi(string(raw))
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%w: meta/%s = %q", ErrCorrupt, metaHistoryCount, string(raw))
		}
		return n, nil
	}
	count := 0
	if err := b.ForEach(func(_, _ []byte) error {
		count++
		return nil
	}); err != nil {
		return 0, err
	}
	return count, nil
}

func trimHistoryBucket(b *bolt.Bucket, count, max int, onDelete func(key, value []byte) error) (int, error) {
	if max <= 0 {
		max = MaxHistoryEntries
	}
	excess := count - max
	removed := 0
	for i := 0; i < excess; i++ {
		key, value := b.Cursor().First()
		if key == nil {
			break
		}
		if onDelete != nil {
			if err := onDelete(key, value); err != nil {
				return removed, err
			}
		}
		if err := b.Delete(key); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// TrimHistory removes the oldest entries until at most max remain.
func (s *Store) TrimHistory(max int) error {
	if max <= 0 {
		max = MaxHistoryEntries
	}
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	err := s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHistory)
		if err != nil {
			return err
		}
		count, err := historyCountTx(tx, b)
		if err != nil {
			return err
		}
		removed, err := trimHistoryBucket(b, count, max, func(_, value []byte) error {
			if !s.historyIndexLoaded {
				return nil
			}
			var entry model.HistoryEntry
			if err := decode(value, &entry); err != nil {
				return err
			}
			delete(s.historyIndex, historyIdentity(entry.HostID, entry.Command))
			return nil
		})
		if err != nil {
			return err
		}
		return putMetaInt(tx, metaHistoryCount, count-removed)
	})
	if err != nil {
		s.historyIndex = nil
		s.historyIndexLoaded = false
		return err
	}
	return nil
}

// SearchHistory returns newest-first entries filtered by host and command
// prefix. A zero limit defaults to 100 entries.
func (s *Store) SearchHistory(host, prefix string, limit int) ([]model.HistoryEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	var out []model.HistoryEntry
	seen := map[string]struct{}{}
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHistory)
		if err != nil {
			return err
		}
		c := b.Cursor()
		for k, v := c.Last(); k != nil && len(out) < limit; k, v = c.Prev() {
			var entry model.HistoryEntry
			if err := decode(v, &entry); err != nil {
				return fmt.Errorf("读取历史记录 %x: %w", k, err)
			}
			if host != "" && entry.HostID != host {
				continue
			}
			if prefix != "" && !strings.HasPrefix(strings.ToLower(entry.Command), prefix) {
				continue
			}
			identity := historyIdentity(entry.HostID, entry.Command)
			if _, duplicate := seen[identity]; duplicate {
				continue
			}
			seen[identity] = struct{}{}
			out = append(out, entry)
		}
		return nil
	})
	return out, err
}

// History returns all entries in chronological order.
func (s *Store) History() ([]model.HistoryEntry, error) {
	var out []model.HistoryEntry
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHistory)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var entry model.HistoryEntry
			if err := decode(v, &entry); err != nil {
				return fmt.Errorf("读取历史记录 %x: %w", k, err)
			}
			out = append(out, entry)
			return nil
		})
	})
	return out, err
}
