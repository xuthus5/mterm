package store

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
)

// Groups returns all groups in bucket order.
func (s *Store) Groups() ([]model.Group, error) {
	var out []model.Group
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketGroups)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var g model.Group
			if err := decode(v, &g); err != nil {
				return fmt.Errorf("读取分组 %s: %w", string(k), err)
			}
			out = append(out, g)
			return nil
		})
	})
	return out, err
}

func groupExistsTx(tx *bolt.Tx, id string) bool {
	b := bucketTx(tx, bucketGroups)
	return b != nil && b.Get([]byte(id)) != nil
}

// ensureDefaultGroupTx seeds the built-in default group once per database.
// Existing user-selected defaults are preserved, and deleting the seeded group
// later does not resurrect it on the next open.
func ensureDefaultGroupTx(tx *bolt.Tx) error {
	meta, err := requireBucket(tx, bucketMeta)
	if err != nil {
		return err
	}
	if meta.Get([]byte(metaDefaultSeeded)) != nil {
		return nil
	}
	b, err := requireBucket(tx, bucketGroups)
	if err != nil {
		return err
	}
	if b.Get([]byte(model.DefaultGroupID)) != nil {
		return meta.Put([]byte(metaDefaultSeeded), []byte("1"))
	}
	hasDefault := false
	if err := b.ForEach(func(k, v []byte) error {
		var group model.Group
		if err := decode(v, &group); err != nil {
			return fmt.Errorf("读取分组 %s: %w", string(k), err)
		}
		if group.IsDefault {
			hasDefault = true
		}
		return nil
	}); err != nil {
		return err
	}
	group := model.Group{
		ID:        model.DefaultGroupID,
		Name:      model.DefaultGroupName,
		Sort:      0,
		IsDefault: !hasDefault,
	}
	if err := putJSON(b, group.ID, group); err != nil {
		return err
	}
	return meta.Put([]byte(metaDefaultSeeded), []byte("1"))
}

// PutGroup adds or replaces a group.
func (s *Store) PutGroup(g model.Group) error {
	if g.ID == "" {
		g.ID = model.NewID("g")
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketGroups)
		if err != nil {
			return err
		}
		if g.IsDefault {
			if err := clearOtherDefaultsTx(b, g.ID); err != nil {
				return err
			}
		}
		return putJSON(b, g.ID, g)
	})
}

func clearOtherDefaultsTx(b *bolt.Bucket, keepID string) error {
	var updates []model.Group
	if err := b.ForEach(func(k, v []byte) error {
		id := string(k)
		if id == keepID {
			return nil
		}
		var group model.Group
		if err := decode(v, &group); err != nil {
			return fmt.Errorf("读取分组 %s: %w", id, err)
		}
		if group.IsDefault {
			group.IsDefault = false
			updates = append(updates, group)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, group := range updates {
		if err := putJSON(b, group.ID, group); err != nil {
			return err
		}
	}
	return nil
}

// SetDefaultGroup marks id as the only default group in one transaction.
func (s *Store) SetDefaultGroup(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("分组 ID 为空")
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketGroups)
		if err != nil {
			return err
		}
		if b.Get([]byte(id)) == nil {
			return fmt.Errorf("%w: 分组 %s", ErrNotFound, id)
		}
		var updates []model.Group
		if err := b.ForEach(func(k, v []byte) error {
			groupID := string(k)
			var group model.Group
			if err := decode(v, &group); err != nil {
				return fmt.Errorf("读取分组 %s: %w", groupID, err)
			}
			want := groupID == id
			if group.IsDefault != want {
				group.IsDefault = want
				updates = append(updates, group)
			}
			return nil
		}); err != nil {
			return err
		}
		for _, group := range updates {
			if err := putJSON(b, group.ID, group); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemoveGroup deletes a group and moves its hosts to ungrouped.
func (s *Store) RemoveGroup(id string) error {
	return s.RemoveGroupWithMove(id, "")
}

func moveGroupHostsTx(tx *bolt.Tx, id, targetID string) error {
	hosts, err := requireBucket(tx, bucketHosts)
	if err != nil {
		return err
	}
	var updates []model.Host
	if err := hosts.ForEach(func(k, v []byte) error {
		var h model.Host
		if err := decode(v, &h); err != nil {
			return fmt.Errorf("读取主机 %s: %w", string(k), err)
		}
		if h.GroupID == id {
			h.GroupID = targetID
			updates = append(updates, h)
		}
		return nil
	}); err != nil {
		return err
	}
	for i := range updates {
		if err := putJSON(hosts, updates[i].ID, updates[i]); err != nil {
			return err
		}
	}
	return nil
}

// RemoveGroupWithMove deletes id and moves its hosts to targetID.
func (s *Store) RemoveGroupWithMove(id, targetID string) error {
	if id == "" {
		return errors.New("分组 ID 为空")
	}
	if id == targetID {
		return errors.New("迁移目标不能是待删除分组")
	}
	return s.update(func(tx *bolt.Tx) error {
		groups, err := requireBucket(tx, bucketGroups)
		if err != nil {
			return err
		}
		raw := groups.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("%w: 分组 %s", ErrNotFound, id)
		}
		var group model.Group
		if err := decode(raw, &group); err != nil {
			return fmt.Errorf("读取分组 %s: %w", id, err)
		}
		if group.IsDefault {
			return domain.ErrDefaultGroup
		}
		if targetID != "" && !groupExistsTx(tx, targetID) {
			return fmt.Errorf("%w: 迁移目标分组 %s", ErrNotFound, targetID)
		}
		if err := moveGroupHostsTx(tx, id, targetID); err != nil {
			return err
		}
		return groups.Delete([]byte(id))
	})
}

// RemoveGroupWithDelete deletes a non-default group together with all hosts
// assigned to it, including their credentials and tunnel profiles, in one
// transaction.
func (s *Store) RemoveGroupWithDelete(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("分组 ID 为空")
	}
	return s.update(func(tx *bolt.Tx) error {
		groups, err := requireBucket(tx, bucketGroups)
		if err != nil {
			return err
		}
		raw := groups.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("%w: 分组 %s", ErrNotFound, id)
		}
		var group model.Group
		if err := decode(raw, &group); err != nil {
			return fmt.Errorf("读取分组 %s: %w", id, err)
		}
		if group.IsDefault {
			return domain.ErrDefaultGroup
		}
		hosts, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		var hostIDs []string
		if err := hosts.ForEach(func(k, v []byte) error {
			var host model.Host
			if err := decode(v, &host); err != nil {
				return fmt.Errorf("读取主机 %s: %w", string(k), err)
			}
			if host.GroupID == id {
				hostIDs = append(hostIDs, string(k))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, hostID := range hostIDs {
			if err := deleteCredentialPrefix(tx, hostID+"#"); err != nil {
				return err
			}
			if err := deleteHostTunnelsTx(tx, hostID); err != nil {
				return err
			}
			if err := hosts.Delete([]byte(hostID)); err != nil {
				return err
			}
		}
		return groups.Delete([]byte(id))
	})
}

// SortGroups assigns Sort by the given order in one transaction.
func (s *Store) SortGroups(ids []string) error {
	rank := make(map[string]int, len(ids))
	for i, id := range ids {
		rank[id] = i + 1
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketGroups)
		if err != nil {
			return err
		}
		var updates []model.Group
		if err := b.ForEach(func(k, v []byte) error {
			value, ok := rank[string(k)]
			if !ok {
				return nil
			}
			var g model.Group
			if err := decode(v, &g); err != nil {
				return fmt.Errorf("读取分组 %s: %w", string(k), err)
			}
			g.Sort = value
			updates = append(updates, g)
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

// SortedGroups returns groups in display order.
func (s *Store) SortedGroups() ([]model.Group, error) {
	out, err := s.Groups()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sort < out[j].Sort })
	return out, nil
}
