package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/plugin"
)

const maxPluginStateBytes = 64 << 10

func (s *Store) PluginInstallations() ([]plugin.Installation, error) {
	var out []plugin.Installation
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPlugins)
		if err != nil {
			return err
		}
		return b.ForEach(func(_, raw []byte) error {
			var item plugin.Installation
			if err := decode(raw, &item); err != nil {
				return fmt.Errorf("读取插件记录: %w", err)
			}
			out = append(out, item)
			return nil
		})
	})
	return out, err
}

func (s *Store) PluginInstallation(id string) (plugin.Installation, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return plugin.Installation{}, errors.New("插件 ID 为空")
	}
	var out plugin.Installation
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPlugins)
		if err != nil {
			return err
		}
		raw := b.Get([]byte(id))
		if raw == nil {
			return fmt.Errorf("%w: 插件 %s", ErrNotFound, id)
		}
		return decode(raw, &out)
	})
	return out, err
}

func (s *Store) PutPluginInstallation(item plugin.Installation) error {
	item.ID = strings.TrimSpace(item.ID)
	if item.ID == "" {
		return errors.New("插件 ID 为空")
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPlugins)
		if err != nil {
			return err
		}
		return b.Put([]byte(item.ID), raw)
	})
}

func (s *Store) DeletePluginInstallation(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("插件 ID 为空")
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPlugins)
		if err != nil {
			return err
		}
		return b.Delete([]byte(id))
	})
}

func pluginStateKey(id, key string) (string, error) {
	id, key = strings.TrimSpace(id), strings.TrimSpace(key)
	if id == "" || key == "" || strings.Contains(id, "#") || strings.Contains(key, "#") || strings.ContainsAny(id+key, "\x00\r\n") {
		return "", errors.New("插件状态键无效")
	}
	return id + "#" + key, nil
}

func (s *Store) PluginState(id, key string) ([]byte, error) {
	full, err := pluginStateKey(id, key)
	if err != nil {
		return nil, err
	}
	var out []byte
	err = s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPluginState)
		if err != nil {
			return err
		}
		raw := b.Get([]byte(full))
		if raw == nil {
			return fmt.Errorf("%w: 插件状态 %s", ErrNotFound, full)
		}
		out = append([]byte(nil), raw...)
		return nil
	})
	return out, err
}

func (s *Store) PutPluginState(id, key string, value []byte) error {
	full, err := pluginStateKey(id, key)
	if err != nil {
		return err
	}
	if len(value) > maxPluginStateBytes {
		return fmt.Errorf("插件状态超过 %d 字节", maxPluginStateBytes)
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPluginState)
		if err != nil {
			return err
		}
		return b.Put([]byte(full), append([]byte(nil), value...))
	})
}

func (s *Store) DeletePluginState(id, key string) error {
	full, err := pluginStateKey(id, key)
	if err != nil {
		return err
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPluginState)
		if err != nil {
			return err
		}
		return b.Delete([]byte(full))
	})
}

// PluginStateKeys returns stable, bounded full state keys under prefix.
func (s *Store) PluginStateKeys(id, prefix string, limit int) ([]string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "#") || strings.ContainsAny(id+prefix, "\x00\r\n") {
		return nil, errors.New("插件状态键无效")
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	fullPrefix := id + "#" + prefix
	var out []string
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPluginState)
		if err != nil {
			return err
		}
		c := b.Cursor()
		for k, _ := c.Seek([]byte(fullPrefix)); k != nil && strings.HasPrefix(string(k), fullPrefix); k, _ = c.Next() {
			out = append(out, strings.TrimPrefix(string(k), id+"#"))
			if len(out) >= limit {
				break
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) DeleteAllPluginState(id string) error {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "#") {
		return errors.New("插件 ID 无效")
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketPluginState)
		if err != nil {
			return err
		}
		prefix := id + "#"
		var keys [][]byte
		if err := b.ForEach(func(k, _ []byte) error {
			if strings.HasPrefix(string(k), prefix) {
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
	})
}

func (s *Store) DeletePluginCredentials(id string) error {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "#") {
		return errors.New("插件 ID 无效")
	}
	return s.update(func(tx *bolt.Tx) error { return deleteCredentialPrefixUnreserved(tx, "plugin#"+id+"#") })
}
