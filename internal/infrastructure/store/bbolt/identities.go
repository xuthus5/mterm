package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
	"mterm/internal/infrastructure/credential"
)

func canonicalIdentityPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if expanded, err := credential.ExpandPath(path); err == nil {
		path = expanded
	}
	return filepath.Clean(path)
}

// Identities returns the saved key inventory.
func (s *Store) Identities() ([]model.Identity, error) {
	var out []model.Identity
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketIdentities)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var item model.Identity
			if err := decode(v, &item); err != nil {
				return fmt.Errorf("读取密钥记录 %s: %w", string(k), err)
			}
			out = append(out, item)
			return nil
		})
	})
	return out, err
}

// FindIdentityByPath returns the identity indexed for path.
func (s *Store) FindIdentityByPath(path string) (model.Identity, error) {
	canonical := canonicalIdentityPath(path)
	if canonical == "" {
		return model.Identity{}, errors.New("密钥路径为空")
	}
	var out model.Identity
	err := s.view(func(tx *bolt.Tx) error {
		paths, err := requireBucket(tx, bucketIdentityPaths)
		if err != nil {
			return err
		}
		id := string(paths.Get([]byte(canonical)))
		if id == "" {
			return fmt.Errorf("%w: 密钥路径 %s", ErrNotFound, path)
		}
		ids, err := requireBucket(tx, bucketIdentities)
		if err != nil {
			return err
		}
		raw := ids.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("%w: 密钥索引 %s", ErrCorrupt, id)
		}
		if err := decode(raw, &out); err != nil {
			return fmt.Errorf("读取密钥记录 %s: %w", id, err)
		}
		return nil
	})
	return out, err
}

// PutIdentity upserts a key by ID or canonical path.
func (s *Store) PutIdentity(v model.Identity) (model.Identity, error) {
	v.Path = canonicalIdentityPath(v.Path)
	if v.Path == "" {
		return model.Identity{}, errors.New("密钥路径为空")
	}
	if strings.TrimSpace(v.Name) == "" {
		v.Name = filepath.Base(v.Path)
	}
	err := s.update(func(tx *bolt.Tx) error {
		ids, err := requireBucket(tx, bucketIdentities)
		if err != nil {
			return err
		}
		paths, err := requireBucket(tx, bucketIdentityPaths)
		if err != nil {
			return err
		}
		byPath := string(paths.Get([]byte(v.Path)))
		if byPath != "" {
			v.ID = byPath
		}
		if v.ID == "" {
			v.ID = model.NewID("key")
		}
		var existing model.Identity
		hasExisting := false
		if raw := ids.Get([]byte(v.ID)); raw != nil {
			if err := decode(raw, &existing); err != nil {
				return fmt.Errorf("更新密钥 %s: %w", v.ID, err)
			}
			hasExisting = true
		}
		if hasExisting && existing.Path != "" && existing.Path != v.Path {
			if string(paths.Get([]byte(existing.Path))) == existing.ID {
				if err := paths.Delete([]byte(existing.Path)); err != nil {
					return err
				}
			}
		}
		if v.CreatedAt.IsZero() {
			if hasExisting && !existing.CreatedAt.IsZero() {
				v.CreatedAt = existing.CreatedAt
			} else {
				v.CreatedAt = time.Now()
			}
		}
		if err := putJSON(ids, v.ID, v); err != nil {
			return err
		}
		return paths.Put([]byte(v.Path), []byte(v.ID))
	})
	return v, err
}

// RemoveIdentity forgets a key inventory record; it never deletes the file.
func (s *Store) RemoveIdentity(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("密钥 ID 为空")
	}
	return s.update(func(tx *bolt.Tx) error {
		ids, err := requireBucket(tx, bucketIdentities)
		if err != nil {
			return err
		}
		paths, err := requireBucket(tx, bucketIdentityPaths)
		if err != nil {
			return err
		}
		raw := ids.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("%w: 密钥 %s", ErrNotFound, id)
		}
		var item model.Identity
		if err := decode(raw, &item); err != nil {
			return fmt.Errorf("读取密钥 %s: %w", id, err)
		}
		if item.Path != "" && string(paths.Get([]byte(item.Path))) == id {
			if err := paths.Delete([]byte(item.Path)); err != nil {
				return err
			}
		}
		return ids.Delete([]byte(id))
	})
}
