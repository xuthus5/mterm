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

// AppendHistory records one entry and trims the oldest records in the same
// transaction so the bucket never exceeds MaxHistoryEntries.
func (s *Store) AppendHistory(entry model.HistoryEntry) (model.HistoryEntry, error) {
	entry.Command = strings.TrimSpace(entry.Command)
	if entry.Command == "" {
		return model.HistoryEntry{}, errors.New("命令为空")
	}
	if entry.At.IsZero() {
		entry.At = time.Now()
	}
	entry.At = entry.At.UTC()
	err := s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHistory)
		if err != nil {
			return err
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
		count, err := historyCountTx(tx, b)
		if err != nil {
			return err
		}
		if err := putJSONBytes(b, historyKey(entry.At.UnixMilli(), seq), entry); err != nil {
			return err
		}
		count++
		removed, err := trimHistoryBucket(b, count, MaxHistoryEntries)
		if err != nil {
			return err
		}
		count -= removed
		return putMetaInt(tx, metaHistoryCount, count)
	})
	return entry, err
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

func trimHistoryBucket(b *bolt.Bucket, count, max int) (int, error) {
	if max <= 0 {
		max = MaxHistoryEntries
	}
	excess := count - max
	removed := 0
	for i := 0; i < excess; i++ {
		key, _ := b.Cursor().First()
		if key == nil {
			break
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
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHistory)
		if err != nil {
			return err
		}
		count, err := historyCountTx(tx, b)
		if err != nil {
			return err
		}
		removed, err := trimHistoryBucket(b, count, max)
		if err != nil {
			return err
		}
		return putMetaInt(tx, metaHistoryCount, count-removed)
	})
}

// SearchHistory returns newest-first entries filtered by host and command
// prefix. A zero limit defaults to 100 entries.
func (s *Store) SearchHistory(host, prefix string, limit int) ([]model.HistoryEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	var out []model.HistoryEntry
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
