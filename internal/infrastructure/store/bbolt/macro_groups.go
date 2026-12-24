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

// MacroGroups returns all macro groups in bucket order.
func (s *Store) MacroGroups() ([]model.Group, error) {
	var out []model.Group
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketMacroGroups)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var group model.Group
			if err := decode(v, &group); err != nil {
				return fmt.Errorf("读取宏分组 %s: %w", string(k), err)
			}
			out = append(out, group)
			return nil
		})
	})
	return out, err
}

func macroGroupExistsTx(tx *bolt.Tx, id string) bool {
	b := bucketTx(tx, bucketMacroGroups)
	return b != nil && b.Get([]byte(id)) != nil
}

// ensureDefaultMacroGroupTx seeds the built-in macro group once and keeps
// every macro assigned to an existing group, migrating legacy ungrouped
// macros to the current default group.
func ensureDefaultMacroGroupTx(tx *bolt.Tx) error {
	meta, err := requireBucket(tx, bucketMeta)
	if err != nil {
		return err
	}
	b, err := requireBucket(tx, bucketMacroGroups)
	if err != nil {
		return err
	}
	if meta.Get([]byte(metaMacroDefaultSeeded)) == nil {
		if b.Get([]byte(model.DefaultGroupID)) == nil {
			hasDefault := false
			if err := b.ForEach(func(k, v []byte) error {
				var group model.Group
				if err := decode(v, &group); err != nil {
					return fmt.Errorf("读取宏分组 %s: %w", string(k), err)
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
		}
		if err := meta.Put([]byte(metaMacroDefaultSeeded), []byte("1")); err != nil {
			return err
		}
	}

	groups, err := macroGroupsTx(tx)
	if err != nil || len(groups) == 0 {
		return err
	}
	known := make(map[string]bool, len(groups))
	for _, group := range groups {
		known[group.ID] = true
	}
	defaultID := defaultMacroGroupID(groups, known)
	if defaultID == "" {
		return nil
	}
	macros, err := loadMacrosTx(tx)
	if err != nil {
		return err
	}
	changed := false
	for i := range macros {
		if macros[i].GroupID == "" || !known[macros[i].GroupID] {
			macros[i].GroupID = defaultID
			changed = true
		}
	}
	if changed {
		return saveMacrosTx(tx, macros)
	}
	return nil
}

func macroGroupsTx(tx *bolt.Tx) ([]model.Group, error) {
	b, err := requireBucket(tx, bucketMacroGroups)
	if err != nil {
		return nil, err
	}
	var out []model.Group
	if err := b.ForEach(func(k, v []byte) error {
		var group model.Group
		if err := decode(v, &group); err != nil {
			return fmt.Errorf("读取宏分组 %s: %w", string(k), err)
		}
		out = append(out, group)
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

func defaultMacroGroupID(groups []model.Group, known map[string]bool) string {
	for _, group := range groups {
		if group.IsDefault {
			return group.ID
		}
	}
	if known[model.DefaultGroupID] {
		return model.DefaultGroupID
	}
	sorted := append([]model.Group(nil), groups...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Sort < sorted[j].Sort })
	if len(sorted) > 0 {
		return sorted[0].ID
	}
	return ""
}

// PutMacroGroup adds or replaces a macro group.
func (s *Store) PutMacroGroup(g model.Group) error {
	if g.ID == "" {
		g.ID = model.NewID("mg")
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketMacroGroups)
		if err != nil {
			return err
		}
		if g.IsDefault {
			if err := clearOtherDefaultMacroGroupsTx(b, g.ID); err != nil {
				return err
			}
		}
		return putJSON(b, g.ID, g)
	})
}

func clearOtherDefaultMacroGroupsTx(b *bolt.Bucket, keepID string) error {
	var updates []model.Group
	if err := b.ForEach(func(k, v []byte) error {
		id := string(k)
		if id == keepID {
			return nil
		}
		var group model.Group
		if err := decode(v, &group); err != nil {
			return fmt.Errorf("读取宏分组 %s: %w", id, err)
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

// SetDefaultMacroGroup marks id as the only default macro group in one
// transaction.
func (s *Store) SetDefaultMacroGroup(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("分组 ID 为空")
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketMacroGroups)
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
				return fmt.Errorf("读取宏分组 %s: %w", groupID, err)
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

// RemoveMacroGroupWithMove moves macros in id to targetID and deletes id.
func (s *Store) RemoveMacroGroupWithMove(id, targetID string) error {
	id = strings.TrimSpace(id)
	targetID = strings.TrimSpace(targetID)
	if id == "" {
		return errors.New("分组 ID 为空")
	}
	if targetID == "" {
		return errors.New("宏分组迁移目标为空")
	}
	if id == targetID {
		return errors.New("迁移目标不能是待删除分组")
	}
	return s.update(func(tx *bolt.Tx) error {
		groups, err := requireBucket(tx, bucketMacroGroups)
		if err != nil {
			return err
		}
		raw := groups.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("%w: 分组 %s", ErrNotFound, id)
		}
		var group model.Group
		if err := decode(raw, &group); err != nil {
			return fmt.Errorf("读取宏分组 %s: %w", id, err)
		}
		if group.IsDefault {
			return domain.ErrDefaultGroup
		}
		if !macroGroupExistsTx(tx, targetID) {
			return fmt.Errorf("%w: 迁移目标分组 %s", ErrNotFound, targetID)
		}
		macros, err := loadMacrosTx(tx)
		if err != nil {
			return err
		}
		for i := range macros {
			if macros[i].GroupID == id {
				macros[i].GroupID = targetID
			}
		}
		if err := saveMacrosTx(tx, macros); err != nil {
			return err
		}
		return groups.Delete([]byte(id))
	})
}

// RemoveMacroGroupWithDelete deletes a non-default macro group and every
// macro assigned to it in one transaction.
func (s *Store) RemoveMacroGroupWithDelete(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("分组 ID 为空")
	}
	return s.update(func(tx *bolt.Tx) error {
		groups, err := requireBucket(tx, bucketMacroGroups)
		if err != nil {
			return err
		}
		raw := groups.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("%w: 分组 %s", ErrNotFound, id)
		}
		var group model.Group
		if err := decode(raw, &group); err != nil {
			return fmt.Errorf("读取宏分组 %s: %w", id, err)
		}
		if group.IsDefault {
			return domain.ErrDefaultGroup
		}
		macros, err := loadMacrosTx(tx)
		if err != nil {
			return err
		}
		kept := macros[:0]
		for _, macro := range macros {
			if macro.GroupID != id {
				kept = append(kept, macro)
			}
		}
		if err := saveMacrosTx(tx, kept); err != nil {
			return err
		}
		return groups.Delete([]byte(id))
	})
}
