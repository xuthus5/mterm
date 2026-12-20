package store

import (
	"fmt"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

// ApplyImport atomically upserts imported hosts, groups, credentials and
// identities. Existing unrelated records and credentials are preserved.
func (s *Store) ApplyImport(batch application.ImportBatch) error {
	groups := make(map[string]model.Group, len(batch.Groups))
	for _, g := range batch.Groups {
		if g.ID == "" {
			g.ID = model.NewID("g")
		}
		if _, duplicate := groups[g.ID]; duplicate {
			return fmt.Errorf("%w: 分组 %s", ErrConflict, g.ID)
		}
		groups[g.ID] = g
	}
	hosts := make(map[string]model.Host, len(batch.Hosts))
	for _, h := range batch.Hosts {
		if h.ID == "" {
			h.ID = model.NewID("h")
		}
		if _, duplicate := hosts[h.ID]; duplicate {
			return fmt.Errorf("%w: 主机 %s", ErrConflict, h.ID)
		}
		hosts[h.ID] = h
	}
	return s.update(func(tx *bolt.Tx) error {
		groupBucket, err := requireBucket(tx, bucketGroups)
		if err != nil {
			return err
		}
		hostBucket, err := requireBucket(tx, bucketHosts)
		if err != nil {
			return err
		}
		credBucket, err := requireBucket(tx, bucketCredentials)
		if err != nil {
			return err
		}
		identityBucket, err := requireBucket(tx, bucketIdentities)
		if err != nil {
			return err
		}
		pathBucket, err := requireBucket(tx, bucketIdentityPaths)
		if err != nil {
			return err
		}
		for _, host := range hosts {
			if host.GroupID == "" {
				continue
			}
			if _, inBatch := groups[host.GroupID]; inBatch {
				continue
			}
			if groupBucket.Get([]byte(host.GroupID)) == nil {
				return fmt.Errorf("%w: 分组 %s", ErrNotFound, host.GroupID)
			}
		}
		for id, group := range groups {
			if err := putJSON(groupBucket, id, group); err != nil {
				return err
			}
		}
		for id, host := range hosts {
			if raw := hostBucket.Get([]byte(id)); raw != nil && host.CreatedAt.IsZero() {
				var old model.Host
				if err := decode(raw, &old); err != nil {
					return err
				}
				host.CreatedAt = old.CreatedAt
			}
			if err := putJSON(hostBucket, id, host); err != nil {
				return err
			}
		}
		for key, value := range batch.Credentials {
			if value == "" {
				continue
			}
			if err := credBucket.Put([]byte(key), []byte(value)); err != nil {
				return err
			}
		}
		for _, item := range batch.Identities {
			path := canonicalIdentityPath(item.Path)
			if path == "" {
				continue
			}
			if byPath := string(pathBucket.Get([]byte(path))); byPath != "" {
				item.ID = byPath
			}
			if item.ID == "" {
				item.ID = model.NewID("key")
			}
			if raw := identityBucket.Get([]byte(item.ID)); raw != nil {
				var old model.Identity
				if err := decode(raw, &old); err != nil {
					return err
				}
				if old.Path != "" && canonicalIdentityPath(old.Path) != path && string(pathBucket.Get([]byte(canonicalIdentityPath(old.Path)))) == item.ID {
					if err := pathBucket.Delete([]byte(canonicalIdentityPath(old.Path))); err != nil {
						return err
					}
				}
				if item.CreatedAt.IsZero() {
					item.CreatedAt = old.CreatedAt
				}
			}
			if err := putJSON(identityBucket, item.ID, item); err != nil {
				return err
			}
			if err := pathBucket.Put([]byte(path), []byte(item.ID)); err != nil {
				return err
			}
		}
		return nil
	})
}
