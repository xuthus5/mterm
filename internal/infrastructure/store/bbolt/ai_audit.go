package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

// PutAudit upserts one AI/MCP audit record and applies retention in the same
// write transaction. Updates use the record ID so a pre-execution row can be
// completed after the call without creating duplicates.
func (s *Store) PutAudit(record model.AIAuditRecord, retentionDays, maxEntries int, now time.Time) error {
	if strings.TrimSpace(record.ID) == "" {
		record.ID = model.NewID("aud")
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if record.At.IsZero() {
		record.At = now
	} else {
		record.At = record.At.UTC()
	}
	if retentionDays < model.MinAIAuditRetentionDays || retentionDays > model.MaxAIAuditRetentionDays {
		retentionDays = model.DefaultAIAuditRetentionDays
	}
	if maxEntries <= 0 {
		maxEntries = model.MaxAIAuditEntries
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketAudit)
		if err != nil {
			return err
		}
		if err := putJSON(b, record.ID, record); err != nil {
			return err
		}
		return pruneAuditBucketTx(b, time.Duration(retentionDays)*24*time.Hour, maxEntries, now, record.ID)
	})
}

type auditEntry struct {
	key string
	at  time.Time
	id  string
}

func pruneAuditBucketTx(b *bolt.Bucket, retention time.Duration, maxEntries int, now time.Time, keepID string) error {
	cutoff := now.Add(-retention)
	var entries []auditEntry
	var stale [][]byte
	if err := b.ForEach(func(k, v []byte) error {
		var record model.AIAuditRecord
		if err := decode(v, &record); err != nil {
			return fmt.Errorf("读取审计记录 %s: %w", string(k), err)
		}
		id := string(k)
		if id != keepID && !record.At.IsZero() && record.At.UTC().Before(cutoff) {
			stale = append(stale, append([]byte(nil), k...))
			return nil
		}
		entries = append(entries, auditEntry{key: id, at: record.At.UTC(), id: id})
		return nil
	}); err != nil {
		return err
	}
	for _, key := range stale {
		if err := b.Delete(key); err != nil {
			return err
		}
	}
	if maxEntries > 0 && len(entries) > maxEntries {
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].at.Equal(entries[j].at) {
				return entries[i].id > entries[j].id
			}
			return entries[i].at.After(entries[j].at)
		})
		for _, entry := range entries[maxEntries:] {
			if err := b.Delete([]byte(entry.key)); err != nil {
				return err
			}
		}
	}
	return nil
}

// AuditRecords returns newest-first audit rows bounded by limit.
func (s *Store) AuditRecords(limit int) ([]model.AIAuditRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	var records []model.AIAuditRecord
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketAudit)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var record model.AIAuditRecord
			if err := decode(v, &record); err != nil {
				return fmt.Errorf("读取审计记录 %s: %w", string(k), err)
			}
			records = append(records, record)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool {
		left, right := records[i].At.UTC(), records[j].At.UTC()
		if left.Equal(right) {
			return records[i].ID > records[j].ID
		}
		return left.After(right)
	})
	if len(records) > limit {
		records = records[:limit]
	}
	return records, nil
}

// TrimAudit applies retention and the entry cap in one write transaction.
func (s *Store) TrimAudit(retentionDays, maxEntries int, now time.Time) error {
	if retentionDays < model.MinAIAuditRetentionDays || retentionDays > model.MaxAIAuditRetentionDays {
		retentionDays = model.DefaultAIAuditRetentionDays
	}
	if maxEntries <= 0 {
		maxEntries = model.MaxAIAuditEntries
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketAudit)
		if err != nil {
			return err
		}
		return pruneAuditBucketTx(b, time.Duration(retentionDays)*24*time.Hour, maxEntries, now, "")
	})
}
