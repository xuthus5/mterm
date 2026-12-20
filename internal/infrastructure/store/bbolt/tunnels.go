package store

import (
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

// Tunnels returns every saved tunnel forwarding profile.
func (s *Store) Tunnels() ([]model.TunnelProfile, error) {
	var out []model.TunnelProfile
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketTunnels)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var item model.TunnelProfile
			if err := decode(v, &item); err != nil {
				return fmt.Errorf("读取隧道配置 %s: %w", string(k), err)
			}
			out = append(out, item)
			return nil
		})
	})
	return out, err
}

// PutTunnel adds or replaces a tunnel profile.
func (s *Store) PutTunnel(v model.TunnelProfile) (model.TunnelProfile, error) {
	if v.ID == "" {
		v.ID = model.NewID("tunnel")
	}
	err := s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketTunnels)
		if err != nil {
			return err
		}
		now := time.Now()
		if raw := b.Get([]byte(v.ID)); raw != nil {
			var old model.TunnelProfile
			if err := decode(raw, &old); err != nil {
				return fmt.Errorf("更新隧道配置 %s: %w", v.ID, err)
			}
			if v.CreatedAt.IsZero() {
				v.CreatedAt = old.CreatedAt
			}
			if v.Sort == 0 {
				v.Sort = old.Sort
			}
		} else if v.Sort == 0 {
			maxSort := 0
			if err := b.ForEach(func(_, value []byte) error {
				var item model.TunnelProfile
				if err := decode(value, &item); err != nil {
					return err
				}
				if item.Sort > maxSort {
					maxSort = item.Sort
				}
				return nil
			}); err != nil {
				return err
			}
			v.Sort = maxSort + 1
		}
		if v.CreatedAt.IsZero() {
			v.CreatedAt = now
		}
		v.UpdatedAt = now
		return putJSON(b, v.ID, v)
	})
	return v, err
}

// RemoveTunnel deletes a saved tunnel profile.
func (s *Store) RemoveTunnel(id string) error {
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketTunnels)
		if err != nil {
			return err
		}
		if b.Get([]byte(id)) == nil {
			return fmt.Errorf("%w: 隧道配置 %s", ErrNotFound, id)
		}
		return b.Delete([]byte(id))
	})
}

func deleteHostTunnelsTx(tx *bolt.Tx, hostID string) error {
	b, err := requireBucket(tx, bucketTunnels)
	if err != nil {
		return err
	}
	var keys [][]byte
	if err := b.ForEach(func(k, v []byte) error {
		var item model.TunnelProfile
		if err := decode(v, &item); err != nil {
			return fmt.Errorf("读取隧道配置 %s: %w", string(k), err)
		}
		if item.HostID == hostID {
			keys = append(keys, append([]byte(nil), k...))
		}
		return nil
	}); err != nil {
		return err
	}
	for _, key := range keys {
		if err := b.Delete(key); err != nil {
			return err
		}
	}
	return nil
}
