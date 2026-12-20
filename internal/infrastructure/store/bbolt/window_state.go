package store

import (
	"fmt"

	"github.com/egoist/mygo"
	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

// WindowStates returns the persisted window geometries. It implements the
// data half of mygo.WindowStateStore and keeps every field, including the
// Windows pixel bounds.
func (s *Store) WindowStates() (map[string]mygo.WindowState, error) {
	out := map[string]mygo.WindowState{}
	err := s.view(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketWindowState)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error {
			var state mygo.WindowState
			if err := decode(v, &state); err != nil {
				return fmt.Errorf("读取窗口状态 %s: %w", string(k), err)
			}
			out[string(k)] = state
			return nil
		})
	})
	return out, err
}

// LoadWindowStates implements mygo.WindowStateStore.
func (s *Store) LoadWindowStates() (map[string]mygo.WindowState, error) {
	return s.WindowStates()
}

// SaveWindowStates atomically replaces the persisted window geometries and
// implements mygo.WindowStateStore.
func (s *Store) SaveWindowStates(states map[string]mygo.WindowState) error {
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketWindowState)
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
		for key, state := range states {
			if err := putJSON(b, key, state); err != nil {
				return err
			}
		}
		return nil
	})
}

// ModelWindowStateRepository adapts the bbolt store to the application's
// framework-neutral WindowStateRepository port.
type ModelWindowStateRepository struct {
	Store *Store
}

func (r ModelWindowStateRepository) WindowStates() (map[string]model.WindowState, error) {
	if r.Store == nil {
		return nil, ErrClosed
	}
	states, err := r.Store.WindowStates()
	if err != nil {
		return nil, err
	}
	out := make(map[string]model.WindowState, len(states))
	for key, state := range states {
		out[key] = model.WindowState{
			X: state.X, Y: state.Y, Width: state.Width, Height: state.Height,
			Maximized: state.Maximized, FullScreen: state.FullScreen,
			PixelX: state.PixelX, PixelY: state.PixelY,
			PixelWidth: state.PixelWidth, PixelHeight: state.PixelHeight,
		}
	}
	return out, nil
}

func (r ModelWindowStateRepository) SaveWindowStates(states map[string]model.WindowState) error {
	if r.Store == nil {
		return ErrClosed
	}
	converted := make(map[string]mygo.WindowState, len(states))
	for key, state := range states {
		converted[key] = mygo.WindowState{
			X: state.X, Y: state.Y, Width: state.Width, Height: state.Height,
			Maximized: state.Maximized, FullScreen: state.FullScreen,
			PixelX: state.PixelX, PixelY: state.PixelY,
			PixelWidth: state.PixelWidth, PixelHeight: state.PixelHeight,
		}
	}
	return r.Store.SaveWindowStates(converted)
}
