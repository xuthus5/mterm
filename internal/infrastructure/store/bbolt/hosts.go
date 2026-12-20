package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

// Hosts returns all hosts in bucket order.
func (s *Store) Hosts() ([]model.Host, error) {
	var out []model.Host
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var h model.Host
			if err := decode(v, &h); err != nil {
				return fmt.Errorf("读取主机 %s: %w", string(k), err)
			}
			out = append(out, h)
			return nil
		})
	})
	return out, err
}

// Host returns one host by ID.
func (s *Store) Host(id string) (model.Host, error) {
	if strings.TrimSpace(id) == "" {
		return model.Host{}, ErrNotFound
	}
	var h model.Host
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		raw := b.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("%w: 主机 %s", ErrNotFound, id)
		}
		if err := decode(raw, &h); err != nil {
			return fmt.Errorf("读取主机 %s: %w", id, err)
		}
		return nil
	})
	return h, err
}

// AddHost stores a new host and assigns an ID when it has none.
func (s *Store) AddHost(h model.Host) (model.Host, error) {
	if h.ID == "" {
		h.ID = model.NewID("h")
	}
	if h.Port == 0 {
		h.Port = 22
	}
	now := time.Now()
	if h.CreatedAt.IsZero() {
		h.CreatedAt = now
	}
	h.UpdatedAt = now
	err := s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		if err := requireHostGroupTx(tx, h.GroupID); err != nil {
			return err
		}
		if b.Get([]byte(h.ID)) != nil {
			return fmt.Errorf("%w: 主机 %s 已存在", ErrConflict, h.ID)
		}
		return putJSON(b, h.ID, h)
	})
	return h, err
}

// PutHost adds or replaces a host.
func (s *Store) PutHost(h model.Host) error {
	if h.Port == 0 {
		h.Port = 22
	}
	if h.ID == "" {
		h.ID = model.NewID("h")
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		if err := requireHostGroupTx(tx, h.GroupID); err != nil {
			return err
		}
		if raw := b.Get([]byte(h.ID)); raw != nil {
			var old model.Host
			if err := decode(raw, &old); err != nil {
				return fmt.Errorf("更新主机 %s: %w", h.ID, err)
			}
			if h.CreatedAt.IsZero() {
				h.CreatedAt = old.CreatedAt
			}
		}
		now := time.Now()
		if h.CreatedAt.IsZero() {
			h.CreatedAt = now
		}
		h.UpdatedAt = now
		return putJSON(b, h.ID, h)
	})
}

func requireHostGroupTx(tx *bolt.Tx, groupID string) error {
	if groupID == "" {
		return nil
	}
	groups, err := requireBucket(tx, bucketGroups)
	if err != nil {
		return err
	}
	if groups.Get([]byte(groupID)) == nil {
		return fmt.Errorf("%w: 分组 %s", ErrNotFound, groupID)
	}
	return nil
}

// RemoveHost deletes a host and its credentials in one transaction.
func (s *Store) RemoveHost(id string) error {
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		if b.Get([]byte(id)) == nil {
			return fmt.Errorf("%w: 主机 %s", ErrNotFound, id)
		}
		if err := b.Delete([]byte(id)); err != nil {
			return err
		}
		if err := deleteCredentialPrefix(tx, id+"#"); err != nil {
			return err
		}
		return deleteHostTunnelsTx(tx, id)
	})
}

// RemoveHosts removes selected hosts and reports how many existed.
func (s *Store) RemoveHosts(ids []string) (int, error) {
	removed := 0
	err := s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if id == "" || b.Get([]byte(id)) == nil {
				continue
			}
			if err := b.Delete([]byte(id)); err != nil {
				return err
			}
			if err := deleteCredentialPrefix(tx, id+"#"); err != nil {
				return err
			}
			if err := deleteHostTunnelsTx(tx, id); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
	return removed, err
}

// MoveHosts moves selected hosts to groupID in one transaction.
func (s *Store) MoveHosts(ids []string, groupID string) error {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	return s.update(func(tx *bolt.Tx) error {
		if groupID != "" {
			groups, err := requireBucket(tx, bucketGroups)
			if err != nil {
				return err
			}
			if groups.Get([]byte(groupID)) == nil {
				return fmt.Errorf("%w: 目标分组 %s", ErrNotFound, groupID)
			}
		}
		b, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		var updates []model.Host
		if err := b.ForEach(func(k, v []byte) error {
			if !want[string(k)] {
				return nil
			}
			var h model.Host
			if err := decode(v, &h); err != nil {
				return fmt.Errorf("读取主机 %s: %w", string(k), err)
			}
			h.GroupID = groupID
			updates = append(updates, h)
			return nil
		}); err != nil {
			return err
		}
		for i := range updates {
			if err := putJSON(b, updates[i].ID, updates[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

// SortHosts assigns Sort by the given order in one transaction.
func (s *Store) SortHosts(ids []string) error {
	rank := make(map[string]int, len(ids))
	for i, id := range ids {
		rank[id] = i + 1
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		var updates []model.Host
		if err := b.ForEach(func(k, v []byte) error {
			value, ok := rank[string(k)]
			if !ok {
				return nil
			}
			var h model.Host
			if err := decode(v, &h); err != nil {
				return fmt.Errorf("读取主机 %s: %w", string(k), err)
			}
			h.Sort = value
			updates = append(updates, h)
			return nil
		}); err != nil {
			return err
		}
		for i := range updates {
			if err := putJSON(b, updates[i].ID, updates[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

// SortedHosts returns hosts in sort order, then by label.
func (s *Store) SortedHosts() ([]model.Host, error) {
	out, err := s.Hosts()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return strings.ToLower(out[i].Label()) < strings.ToLower(out[j].Label())
	})
	return out, nil
}
