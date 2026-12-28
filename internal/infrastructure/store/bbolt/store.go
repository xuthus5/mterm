// Package store implements mterm's structured persistence on bbolt.
//
// This is the only package in mterm that imports go.etcd.io/bbolt. All
// database operations are short-lived and return domain values instead of
// exposing transaction handles or bbolt-owned byte slices.
package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain"
)

// SchemaVersion is the on-disk bbolt schema version.
const SchemaVersion = 5

// MaxHistoryEntries is the hard upper bound for persisted command history.
const MaxHistoryEntries = 10000

var (
	// ErrFutureSchema means the database was written by a newer mterm.
	ErrFutureSchema = domain.ErrFutureSchema
	// ErrCorrupt means the database or a stored value could not be decoded.
	ErrCorrupt = domain.ErrCorrupt
	// ErrNotFound means the requested record does not exist.
	ErrNotFound = domain.ErrNotFound
	// ErrClosed means the store has been closed.
	ErrClosed = domain.ErrClosed
	// ErrConflict means a unique record was duplicated.
	ErrConflict = domain.ErrConflict
	// ErrDefaultGroup means a default group may not be deleted.
	ErrDefaultGroup = domain.ErrDefaultGroup
)

const (
	bucketMeta          = "meta"
	bucketHosts         = "hosts"
	bucketGroups        = "groups"
	bucketIdentities    = "identities"
	bucketIdentityPaths = "identity_paths"
	bucketSessions      = "sessions"
	bucketMacros        = "macros"
	bucketMacroGroups   = "macro_groups"
	bucketHistory       = "history"
	bucketCredentials   = "credentials"
	bucketSettings      = "settings"
	bucketWindowState   = "window_state"
	bucketTunnels       = "tunnels"
	bucketAudit         = "audit"
	bucketPlugins       = "plugins"
	bucketPluginState   = "plugin_state"
)

var buckets = []string{
	bucketMeta,
	bucketHosts,
	bucketGroups,
	bucketIdentities,
	bucketIdentityPaths,
	bucketSessions,
	bucketMacros,
	bucketMacroGroups,
	bucketHistory,
	bucketCredentials,
	bucketSettings,
	bucketWindowState,
	bucketTunnels,
	bucketAudit,
	bucketPlugins,
	bucketPluginState,
}

const (
	metaSchemaVersion      = "schema_version"
	metaActiveTab          = "active_tab"
	metaHistorySeq         = "history_seq"
	metaHistoryCount       = "history_count"
	metaDefaultSeeded      = "default_group_seeded"
	metaMacroDefaultSeeded = "macro_default_group_seeded"
)

// Store owns one bbolt database handle.
type Store struct {
	db   *bolt.DB
	path string

	mu       sync.Mutex
	warnings []string
	closed   atomic.Bool

	historyMu          sync.Mutex
	historyIndex       map[string]string
	historyIndexLoaded bool
}

// Open opens or creates the bbolt database at path.
func Open(path string) (*Store, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("数据库路径为空")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("修正数据目录权限: %w", err)
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		if errors.Is(err, bolt.ErrTimeout) {
			return nil, fmt.Errorf("打开数据库 %s 超时（可能被其他 mterm 进程占用）: %w", path, err)
		}
		return nil, fmt.Errorf("%w: 打开数据库 %s: %v", ErrCorrupt, path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("修正数据库权限: %w", err)
	}
	s := &Store{db: db, path: path}
	if err := s.initialize(); err != nil {
		_ = db.Close()
		if errors.Is(err, ErrCorrupt) || errors.Is(err, ErrFutureSchema) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: 初始化数据库 %s: %v", ErrCorrupt, path, err)
	}
	return s, nil
}

func (s *Store) initialize() error {
	err := s.db.Update(func(tx *bolt.Tx) error {
		// Reject a future schema before creating buckets or writing anything.
		if meta := tx.Bucket([]byte(bucketMeta)); meta != nil {
			if raw := meta.Get([]byte(metaSchemaVersion)); raw != nil {
				version, err := strconv.Atoi(string(raw))
				if err != nil || version < 0 {
					return fmt.Errorf("%w: 非法 schema 版本 %q", ErrCorrupt, string(raw))
				}
				if version > SchemaVersion {
					return fmt.Errorf("%w: 文件版本 %d，当前支持 %d", ErrFutureSchema, version, SchemaVersion)
				}
			}
		}
		for _, name := range buckets {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return fmt.Errorf("初始化 bucket %s: %w", name, err)
			}
		}
		meta := tx.Bucket([]byte(bucketMeta))
		existing := meta.Get([]byte(metaSchemaVersion))
		if existing == nil {
			if err := meta.Put([]byte(metaSchemaVersion), []byte(strconv.Itoa(SchemaVersion))); err != nil {
				return err
			}
		} else {
			version, err := strconv.Atoi(string(existing))
			if err != nil || version < 0 {
				return fmt.Errorf("%w: 非法 schema 版本 %q", ErrCorrupt, string(existing))
			}
			if version < SchemaVersion {
				if err := migrateTx(tx, version); err != nil {
					return err
				}
			}
		}
		if err := ensureDefaultGroupTx(tx); err != nil {
			return err
		}
		if err := ensureDefaultMacroGroupTx(tx); err != nil {
			return err
		}
		if err := migrateLegacyAISettingsTx(tx); err != nil {
			return err
		}
		return ensureDefaultSettings(tx)
	})
	if err != nil {
		return err
	}
	settings, warnings, err := s.readSettings()
	if err != nil {
		return err
	}
	if len(warnings) > 0 {
		if err := s.writeSettings(settings); err != nil {
			return err
		}
		s.setWarnings(warnings)
	}
	return nil
}

// migrateTx applies bbolt schema migrations in ascending order. JSON-file
// migrations from older mterm releases are intentionally not supported.
func migrateTx(tx *bolt.Tx, from int) error {
	for version := from; version < SchemaVersion; version++ {
		switch version {
		case 0:
			// Version 0 is an initialized bbolt envelope without a version
			// marker; bucket creation above is the complete migration.
		case 1:
			// Version 1 had no tunnel profile bucket; bucket creation above
			// creates it before this migration records version 2.
		case 2:
			// Version 2 had no AI audit bucket; bucket creation above creates
			// it before this migration records version 3. Existing hosts,
			// groups, credentials, settings, history, tunnels and window state
			// are preserved untouched.
		case 3:
			// Version 3 had no macro group bucket; bucket creation above
			// creates it, and ensureDefaultMacroGroupTx assigns legacy macros
			// without a group to the default macro group.
		case 4:
			// Version 4 had no runtime plugin records or private state;
			// bucket creation above creates both without touching existing data.
		default:
			return fmt.Errorf("%w: 缺少迁移路径 %d -> %d", ErrCorrupt, version, SchemaVersion)
		}
	}
	meta := tx.Bucket([]byte(bucketMeta))
	return meta.Put([]byte(metaSchemaVersion), []byte(strconv.Itoa(SchemaVersion)))
}

func (s *Store) view(fn func(*bolt.Tx) error) error {
	if s == nil || s.db == nil || s.closed.Load() {
		return ErrClosed
	}
	err := s.db.View(fn)
	return normalizeDBError(err)
}

func (s *Store) update(fn func(*bolt.Tx) error) error {
	if s == nil || s.db == nil || s.closed.Load() {
		return ErrClosed
	}
	err := s.db.Update(fn)
	return normalizeDBError(err)
}

func normalizeDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, bolt.ErrDatabaseNotOpen) {
		return ErrClosed
	}
	return err
}

// Close closes the database. It is safe to call more than once.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	err := s.db.Close()
	if errors.Is(err, bolt.ErrDatabaseNotOpen) {
		return nil
	}
	return err
}

// Path returns the database path.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Warnings returns settings normalization warnings from the last load/save.
func (s *Store) Warnings() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.warnings...)
}

func (s *Store) setWarnings(warnings []string) {
	s.mu.Lock()
	s.warnings = append([]string(nil), warnings...)
	s.mu.Unlock()
}

func bucketTx(tx *bolt.Tx, name string) *bolt.Bucket {
	b := tx.Bucket([]byte(name))
	if b == nil {
		return nil
	}
	return b
}

func requireBucket(tx *bolt.Tx, name string) (*bolt.Bucket, error) {
	b := bucketTx(tx, name)
	if b == nil {
		return nil, fmt.Errorf("%w: 缺少 bucket %s", ErrCorrupt, name)
	}
	return b, nil
}

func getMetaInt(tx *bolt.Tx, key string) (int, error) {
	b, err := requireBucket(tx, bucketMeta)
	if err != nil {
		return 0, err
	}
	value := b.Get([]byte(key))
	if value == nil {
		return 0, nil
	}
	n, err := strconv.Atoi(string(value))
	if err != nil {
		return 0, fmt.Errorf("%w: meta/%s = %q", ErrCorrupt, key, string(value))
	}
	return n, nil
}

func getMetaUint64(tx *bolt.Tx, key string) (uint64, error) {
	b, err := requireBucket(tx, bucketMeta)
	if err != nil {
		return 0, err
	}
	value := b.Get([]byte(key))
	if value == nil {
		return 0, nil
	}
	n, err := strconv.ParseUint(string(value), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: meta/%s = %q", ErrCorrupt, key, string(value))
	}
	return n, nil
}

func putMetaInt(tx *bolt.Tx, key string, value int) error {
	b, err := requireBucket(tx, bucketMeta)
	if err != nil {
		return err
	}
	return b.Put([]byte(key), []byte(strconv.Itoa(value)))
}

func putMetaUint64(tx *bolt.Tx, key string, value uint64) error {
	b, err := requireBucket(tx, bucketMeta)
	if err != nil {
		return err
	}
	return b.Put([]byte(key), []byte(strconv.FormatUint(value, 10)))
}

// ActiveTab returns the persisted active tab index.
func (s *Store) ActiveTab() (int, error) {
	active := 0
	err := s.view(func(tx *bolt.Tx) error {
		var err error
		active, err = getMetaInt(tx, metaActiveTab)
		return err
	})
	return active, err
}
