// Package store keeps mterm's hosts, groups and settings in a single JSON
// file, written atomically with 0600 permissions.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mterm/internal/model"
)

var (
	// ErrFutureSchema means the file was written by a newer mterm. The
	// store refuses to touch it rather than silently dropping fields.
	ErrFutureSchema = errors.New("数据文件由更高版本的 mterm 创建")
	// ErrCorrupt means the file could not be parsed into the data model.
	ErrCorrupt = errors.New("数据文件已损坏")
)

// Store is the data file and the in-memory copy the UI reads.
type Store struct {
	mu       sync.Mutex
	path     string
	data     model.File
	warnings []string
}

// Open reads the file at path, making a default one when it does not
// exist. A corrupt file is an error: mterm must not silently discard a
// user's hosts.
func Open(path string) (*Store, error) {
	s := &Store{path: path, data: model.File{Version: model.SchemaVersion, Settings: model.DefaultSettings()}}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &s.data); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, path, err)
		}
		var shape struct {
			Settings map[string]json.RawMessage `json:"settings"`
		}
		_ = json.Unmarshal(b, &shape)
		_, explicitTheme := shape.Settings["themePreset"]
		if s.data.Version < 0 {
			return nil, fmt.Errorf("%w: %s: 非法 schema 版本 %d", ErrCorrupt, path, s.data.Version)
		}
		if s.data.Version > model.SchemaVersion {
			return nil, fmt.Errorf("%w: %s: 文件版本 %d，当前支持 %d", ErrFutureSchema, path, s.data.Version, model.SchemaVersion)
		}
		from := s.data.Version
		if from == 0 {
			from = 1
		}
		if from < model.SchemaVersion {
			if err := backupFile(path, schemaBackupPath(path, from)); err != nil {
				return nil, fmt.Errorf("迁移前备份 %s: %w", path, err)
			}
		}
		s.data.Version = model.SchemaVersion
		s.data.Settings, s.warnings = normalizeSettingsTheme(s.data.Settings, !explicitTheme)
		if from < model.SchemaVersion {
			if err := s.save(); err != nil {
				return nil, fmt.Errorf("迁移数据文件 %s: %w", path, err)
			}
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, fmt.Errorf("修正数据文件权限 %s: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
		if err := s.save(); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("读取数据文件 %s: %w", path, err)
	}
	return s, nil
}

// Warnings returns human-readable repairs made while loading settings.
func (s *Store) Warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.warnings...)
}

// NormalizeSettings repairs missing or out-of-range values written by an
// older build, or by a hand-edited file, without discarding the rest. It
// returns human-readable warnings for the settings it had to replace.
func NormalizeSettings(v model.Settings) (model.Settings, []string) {
	return normalizeSettingsTheme(v, v.ThemePreset == "")
}

func normalizeSettings(v model.Settings) (model.Settings, []string) {
	return normalizeSettingsTheme(v, v.ThemePreset == "")
}

func normalizeSettingsTheme(v model.Settings, legacyTheme bool) (model.Settings, []string) {
	def := model.DefaultSettings()
	tdef := model.DefaultTransferSettings()
	var warnings []string
	warn := func(name string) { warnings = append(warnings, name) }
	if legacyTheme {
		// Older files predate named themes. Their dark value was the old
		// product default, not a deliberate choice, so migrate them to the
		// new product default once and persist the preset on the next save.
		v.ThemePreset = def.ThemePreset
		v.Dark = def.Dark
	} else if v.ThemePreset == "" || v.ThemePreset != def.ThemePreset {
		v.ThemePreset = def.ThemePreset
		warn("主题")
	}
	if v.SideWidth < 200 || v.SideWidth > 360 {
		v.SideWidth = def.SideWidth
		warn("侧栏宽度")
	}
	if v.FilePanelWidth == 0 {
		v.FilePanelWidth = def.FilePanelWidth
	} else if v.FilePanelWidth < 280 || v.FilePanelWidth > 720 {
		v.FilePanelWidth = def.FilePanelWidth
		warn("文件面板宽度")
	}
	if v.Nav < 0 || v.Nav > 2 {
		v.Nav = def.Nav
		warn("导航页")
	}
	if v.FontFamily == "" {
		v.FontFamily = def.FontFamily
		warn("字体")
	}
	if v.FontSize < 8 || v.FontSize > 40 {
		v.FontSize = def.FontSize
		warn("字号")
	}
	if v.Scrollback <= 0 {
		v.Scrollback = def.Scrollback
		warn("滚动回看")
	}
	if v.KeepaliveSecs < 0 || v.KeepaliveSecs > 600 {
		v.KeepaliveSecs = def.KeepaliveSecs
		warn("keepalive 间隔")
	}
	if v.ConnectSecs < 3 || v.ConnectSecs > 120 {
		v.ConnectSecs = def.ConnectSecs
		warn("连接超时")
	}
	switch v.CursorStyle {
	case "block", "bar", "underline":
	default:
		v.CursorStyle = def.CursorStyle
		warn("光标样式")
	}
	if v.PaddingX < -1 || v.PaddingX > 64 {
		v.PaddingX = def.PaddingX
		warn("水平内边距")
	}
	if v.PaddingY < -1 || v.PaddingY > 64 {
		v.PaddingY = def.PaddingY
		warn("垂直内边距")
	}
	switch v.OSC52Write {
	case model.OSC52Deny, model.OSC52Allow:
	default:
		v.OSC52Write = def.OSC52Write
		warn("OSC 52 写入策略")
	}
	switch v.OSC52Read {
	case model.OSC52Deny, model.OSC52Ask, model.OSC52Allow:
	default:
		v.OSC52Read = def.OSC52Read
		warn("OSC 52 读取策略")
	}
	if v.ReconnectMax < 0 || v.ReconnectMax > 100 {
		v.ReconnectMax = def.ReconnectMax
		warn("最大重连次数")
	}
	if v.ReconnectBaseSecs < 1 || v.ReconnectBaseSecs > 60 {
		v.ReconnectBaseSecs = def.ReconnectBaseSecs
		warn("重连基础间隔")
	}
	if v.KeepaliveFails < 1 || v.KeepaliveFails > 20 {
		v.KeepaliveFails = def.KeepaliveFails
		warn("keepalive 失败阈值")
	}
	// A zero ConfigVersion means the nested object was absent or written by
	// an older build. Preserve boolean/zero semantics only once this object
	// has been explicitly saved, so older files receive safe defaults.
	t := v.Transfer
	if t.ConfigVersion == 0 {
		t = tdef
		warn("文件传输")
	}
	if t.ConfigVersion != tdef.ConfigVersion {
		t.ConfigVersion = tdef.ConfigVersion
	}
	if t.NoProgressSecs != 0 && (t.NoProgressSecs < 30 || t.NoProgressSecs > 3600) {
		t.NoProgressSecs = tdef.NoProgressSecs
		warn("无进展超时")
	}
	if t.MaxRetries < 0 || t.MaxRetries > 10 {
		t.MaxRetries = tdef.MaxRetries
		warn("传输重试次数")
	}
	if t.RetryBaseSecs < 1 || t.RetryBaseSecs > 60 {
		t.RetryBaseSecs = tdef.RetryBaseSecs
		warn("传输重试间隔")
	}
	switch t.TempRetentionDays {
	case -1, 0, 1, 3, 7, 30:
	default:
		t.TempRetentionDays = tdef.TempRetentionDays
		warn("中断临时文件保留")
	}
	switch t.PersistenceMode {
	case model.TransferPersistencePerformance, model.TransferPersistenceStrict:
	default:
		t.PersistenceMode = tdef.PersistenceMode
		warn("文件持久化策略")
	}
	if t.MaxConcurrentFiles < 1 || t.MaxConcurrentFiles > 16 {
		t.MaxConcurrentFiles = tdef.MaxConcurrentFiles
		warn("最大并发文件数")
	}
	if t.MaxRequestsPerFile < 1 || t.MaxRequestsPerFile > 256 {
		t.MaxRequestsPerFile = tdef.MaxRequestsPerFile
		warn("单文件请求数")
	}
	if t.MaxGlobalRequests < 16 || t.MaxGlobalRequests > 1024 {
		t.MaxGlobalRequests = tdef.MaxGlobalRequests
		warn("全局请求上限")
	}
	if t.MemoryBudgetMiB < 8 || t.MemoryBudgetMiB > 512 {
		t.MemoryBudgetMiB = tdef.MemoryBudgetMiB
		warn("传输内存预算")
	}
	if t.MaxRequestsPerFile > t.MaxGlobalRequests {
		t.MaxRequestsPerFile = t.MaxGlobalRequests
		warn("单文件请求数")
	}
	switch t.ConnectionMode {
	case model.TransferConnectionShared, model.TransferConnectionDedicated:
	default:
		t.ConnectionMode = tdef.ConnectionMode
		warn("传输连接方式")
	}
	switch t.SFTPPacketKiB {
	case 32, 64, 128:
	default:
		t.SFTPPacketKiB = tdef.SFTPPacketKiB
		warn("SFTP 请求包大小")
	}
	if t.LocalBufferKiB < 64 || t.LocalBufferKiB > 8192 {
		t.LocalBufferKiB = tdef.LocalBufferKiB
		warn("本地 I/O 缓冲")
	}
	switch t.CompatibilityMode {
	case model.TransferCompatibilityAuto, model.TransferCompatibilityForce:
	default:
		t.CompatibilityMode = tdef.CompatibilityMode
		warn("SFTP 兼容模式")
	}
	if t.CompatibilityMode == model.TransferCompatibilityForce {
		t.AutoConcurrency = false
		t.MaxRequestsPerFile = 1
		t.SFTPPacketKiB = 32
	}
	v.Transfer = t
	return v, warnings
}

func schemaBackupPath(path string, from int) string {
	return fmt.Sprintf("%s.v%d.bak", path, from)
}

func backupFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".mterm-backup-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, dst)
}

// Path returns the file the store reads and writes.
func (s *Store) Path() string { return s.path }

// Snapshot returns a copy of everything, safe to read outside the lock.
func (s *Store) Snapshot() model.File {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.data)
}

// Identities returns the saved key inventory.
func (s *Store) Identities() []model.Identity {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.Identity(nil), s.data.Keys...)
}

// PutIdentity upserts a key by ID, or by path when the ID is new. Secrets
// never live here; the identity is an inventory record of a local key file.
func (s *Store) PutIdentity(v model.Identity) (model.Identity, error) {
	if strings.TrimSpace(v.Path) == "" {
		return model.Identity{}, errors.New("密钥路径为空")
	}
	if v.ID == "" {
		v.ID = NewID("key")
	}
	if v.Name == "" {
		v.Name = filepath.Base(v.Path)
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now()
	}
	err := s.Update(func(f *model.File) error {
		for i := range f.Keys {
			if f.Keys[i].ID == v.ID || f.Keys[i].Path == v.Path {
				v.ID = f.Keys[i].ID
				if v.CreatedAt.IsZero() {
					v.CreatedAt = f.Keys[i].CreatedAt
				}
				f.Keys[i] = v
				return nil
			}
		}
		f.Keys = append(f.Keys, v)
		return nil
	})
	return v, err
}

// RemoveIdentity forgets a key inventory record; it never deletes the file.
func (s *Store) RemoveIdentity(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("密钥 ID 为空")
	}
	return s.Update(func(f *model.File) error {
		for i := range f.Keys {
			if f.Keys[i].ID == id {
				f.Keys = append(f.Keys[:i], f.Keys[i+1:]...)
				return nil
			}
		}
		return errors.New("密钥记录不存在")
	})
}

// Update runs fn on a copy and saves it when fn succeeds, so a failed
// edit leaves the file as it was.
func (s *Store) Update(fn func(*model.File) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := clone(s.data)
	if err := fn(&next); err != nil {
		return err
	}
	prev := s.data
	s.data = next
	if err := s.save(); err != nil {
		s.data = prev
		return err
	}
	return nil
}

// Host returns one host by ID.
func (s *Store) Host(id string) (model.Host, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.data.Hosts {
		if h.ID == id {
			return h, true
		}
	}
	return model.Host{}, false
}

// Settings returns the saved settings.
func (s *Store) Settings() model.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Settings
}

// SaveSettings replaces the saved settings.
func (s *Store) SaveSettings(v model.Settings) error {
	v, _ = normalizeSettings(v)
	return s.Update(func(f *model.File) error {
		f.Settings = v
		return nil
	})
}

// AddHost stores h, assigning an ID when it has none.
func (s *Store) AddHost(h model.Host) (model.Host, error) {
	now := time.Now()
	if h.ID == "" {
		h.ID = NewID("h")
	}
	if h.Port == 0 {
		h.Port = 22
	}
	if h.CreatedAt.IsZero() {
		h.CreatedAt = now
	}
	h.UpdatedAt = now
	err := s.Update(func(f *model.File) error {
		for _, other := range f.Hosts {
			if other.ID == h.ID {
				return fmt.Errorf("主机 %s 已存在", h.ID)
			}
		}
		f.Hosts = append(f.Hosts, h)
		return nil
	})
	return h, err
}

// PutHost adds or replaces h.
func (s *Store) PutHost(h model.Host) error {
	if h.Port == 0 {
		h.Port = 22
	}
	h.UpdatedAt = time.Now()
	if h.CreatedAt.IsZero() {
		h.CreatedAt = h.UpdatedAt
	}
	if h.ID == "" {
		h.ID = NewID("h")
	}
	return s.Update(func(f *model.File) error {
		for i, other := range f.Hosts {
			if other.ID == h.ID {
				f.Hosts[i] = h
				return nil
			}
		}
		f.Hosts = append(f.Hosts, h)
		return nil
	})
}

// RemoveHost deletes a host and reports whether it existed.
func (s *Store) RemoveHost(id string) (bool, error) {
	found := false
	err := s.Update(func(f *model.File) error {
		for i, h := range f.Hosts {
			if h.ID == id {
				f.Hosts = append(f.Hosts[:i], f.Hosts[i+1:]...)
				found = true
				return nil
			}
		}
		return nil
	})
	return found, err
}

// PutGroup adds or replaces a group.
func (s *Store) PutGroup(g model.Group) error {
	if g.ID == "" {
		g.ID = NewID("g")
	}
	return s.Update(func(f *model.File) error {
		for i, other := range f.Groups {
			if other.ID == g.ID {
				f.Groups[i] = g
				return nil
			}
		}
		f.Groups = append(f.Groups, g)
		return nil
	})
}

// RemoveGroup deletes a group, moving its hosts to "未分组" (GroupID "").
func (s *Store) RemoveGroup(id string) error {
	return s.Update(func(f *model.File) error {
		for i, g := range f.Groups {
			if g.ID == id {
				f.Groups = append(f.Groups[:i], f.Groups[i+1:]...)
				break
			}
		}
		for i := range f.Hosts {
			if f.Hosts[i].GroupID == id {
				f.Hosts[i].GroupID = ""
			}
		}
		return nil
	})
}

// SortedGroups returns groups in display order.
func (s *Store) SortedGroups() []model.Group {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]model.Group(nil), s.data.Groups...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sort < out[j].Sort })
	return out
}

// save writes the file through a temporary file and a rename, so a crash
// leaves either the old file or the new one.
func (s *Store) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("创建数据目录: %w", err)
	}
	if err := os.Chmod(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("修正数据目录权限: %w", err)
	}
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".mterm-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, s.path)
}

// NewID returns a short unique ID with prefix, such as "h-ab12cd34".
func NewID(prefix string) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	b := make([]byte, 8)
	n := time.Now().UnixNano()
	for i := range b {
		b[i] = alphabet[(n>>uint(4*i))&35]
	}
	return prefix + "-" + string(b)
}

// NormalizeAddress trims a host name and strips an accidental scheme.
func NormalizeAddress(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "ssh://")
	if i := strings.LastIndex(v, "@"); i >= 0 {
		v = v[i+1:]
	}
	return v
}

func clone(f model.File) model.File {
	out := f
	out.Hosts = append([]model.Host(nil), f.Hosts...)
	for i := range out.Hosts {
		out.Hosts[i].Tags = append([]string(nil), f.Hosts[i].Tags...)
	}
	out.Groups = append([]model.Group(nil), f.Groups...)
	out.Keys = append([]model.Identity(nil), f.Keys...)
	out.Sessions = append([]model.SessionRecord(nil), f.Sessions...)
	out.Macros = append([]model.Macro(nil), f.Macros...)
	out.History = append([]model.HistoryEntry(nil), f.History...)
	if f.Settings.Shortcuts != nil {
		out.Settings.Shortcuts = make(map[string]string, len(f.Settings.Shortcuts))
		for k, v := range f.Settings.Shortcuts {
			out.Settings.Shortcuts[k] = v
		}
	}
	return out
}

// Sessions returns a copy of the persisted tab list.
func (s *Store) Sessions() []model.SessionRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.SessionRecord(nil), s.data.Sessions...)
}

// SaveSessions replaces the persisted tab list and active index.
func (s *Store) SaveSessions(records []model.SessionRecord, active int) error {
	if active < 0 {
		active = 0
	}
	return s.Update(func(f *model.File) error {
		f.Sessions = append([]model.SessionRecord(nil), records...)
		f.ActiveTab = active
		return nil
	})
}

// Macros returns a copy of the saved macros.
func (s *Store) Macros() []model.Macro {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.Macro(nil), s.data.Macros...)
}

// SaveMacros atomically replaces the saved macros.
func (s *Store) SaveMacros(macros []model.Macro) error {
	return s.Update(func(f *model.File) error {
		f.Macros = append([]model.Macro(nil), macros...)
		return nil
	})
}
