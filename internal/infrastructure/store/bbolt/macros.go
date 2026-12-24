package store

import (
	"fmt"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

// Macros returns saved macros in display order.
func (s *Store) Macros() ([]model.Macro, error) {
	var out []model.Macro
	err := s.view(func(tx *bolt.Tx) error {
		var err error
		out, err = loadMacrosTx(tx)
		return err
	})
	return out, err
}

// SaveMacros atomically replaces the saved macros.
func (s *Store) SaveMacros(macros []model.Macro) error {
	return s.update(func(tx *bolt.Tx) error {
		return saveMacrosTx(tx, macros)
	})
}

func loadMacrosTx(tx *bolt.Tx) ([]model.Macro, error) {
	b, err := requireBucket(tx, bucketMacros)
	if err != nil {
		return nil, err
	}
	var out []model.Macro
	if err := b.ForEach(func(k, v []byte) error {
		var macro model.Macro
		if err := decode(v, &macro); err != nil {
			return fmt.Errorf("读取宏 %x: %w", k, err)
		}
		out = append(out, macro)
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

func saveMacrosTx(tx *bolt.Tx, macros []model.Macro) error {
	b, err := requireBucket(tx, bucketMacros)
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
	for i := range macros {
		if err := putJSONBytes(b, orderKey(i), macros[i]); err != nil {
			return err
		}
	}
	return nil
}
