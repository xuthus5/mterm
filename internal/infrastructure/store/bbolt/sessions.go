package store

import (
	"fmt"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

// Sessions returns saved session records in display order.
func (s *Store) Sessions() ([]model.SessionRecord, error) {
	var out []model.SessionRecord
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketSessions)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var record model.SessionRecord
			if err := decode(v, &record); err != nil {
				return fmt.Errorf("读取会话记录 %x: %w", k, err)
			}
			out = append(out, record)
			return nil
		})
	})
	return out, err
}

// SaveSessions replaces the persisted session list and active index.
func (s *Store) SaveSessions(records []model.SessionRecord, active int) error {
	if len(records) == 0 {
		active = 0
	} else {
		if active < 0 {
			active = 0
		}
		if active >= len(records) {
			active = len(records) - 1
		}
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketSessions)
		if err != nil {
			return err
		}
		var keys [][]byte
		if err := b.ForEach(func(k, _ []byte) error {
			keys = append(keys, append([]byte(nil), k...))
			return nil
		}); err != nil {
			return err
		}
		for _, key := range keys {
			if err := b.Delete(key); err != nil {
				return err
			}
		}
		for i := range records {
			if err := putJSONBytes(b, orderKey(i), records[i]); err != nil {
				return err
			}
		}
		return putMetaInt(tx, metaActiveTab, active)
	})
}
