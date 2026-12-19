package store

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"mterm/internal/model"
)

const (
	// MaxImportBytes bounds an imported file before parsing.
	MaxImportBytes = 8 << 20
	// MaxExportHosts bounds a single export to keep the UI responsive.
	MaxExportHosts = 5000
)

// ExportEnvelope is the versioned, secret-free asset document mterm
// writes and accepts. Settings and identities are deliberately absent.
type ExportEnvelope struct {
	Format  string        `json:"format"`
	Version int           `json:"version"`
	Hosts   []model.Host  `json:"hosts"`
	Groups  []model.Group `json:"groups"`
}

// Export returns a secret-free snapshot of hosts and groups.
func (s *Store) Export() ([]byte, error) {
	return s.ExportWithSecrets(false)
}

// ExportWithSecrets is Export with the host key paths kept when withKeys
// is true. Passphrases and secrets are never stored, so the document still
// contains no secret material even then.
func (s *Store) ExportWithSecrets(withKeys bool) ([]byte, error) {
	s.mu.Lock()
	hosts := append([]model.Host(nil), s.data.Hosts...)
	for i := range hosts {
		if !withKeys {
			hosts[i].KeyPath = ""
			hosts[i].IdentityID = ""
		}
		hosts[i].Tags = append([]string(nil), hosts[i].Tags...)
	}
	groups := append([]model.Group(nil), s.data.Groups...)
	s.mu.Unlock()
	if len(hosts) > MaxExportHosts {
		return nil, fmt.Errorf("主机数量 %d 超过导出上限 %d", len(hosts), MaxExportHosts)
	}
	doc := ExportEnvelope{Format: "mterm.assets", Version: model.SchemaVersion, Hosts: hosts, Groups: groups}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ExportCSV returns a secret-free, CSV-friendly inventory of hosts and
// groups. Cells that a spreadsheet could treat as formulas are prefixed
// with an apostrophe, as are all user-controlled text cells.
func (s *Store) ExportCSV() ([]byte, error) {
	s.mu.Lock()
	hosts := append([]model.Host(nil), s.data.Hosts...)
	groups := append([]model.Group(nil), s.data.Groups...)
	s.mu.Unlock()
	if len(hosts) > MaxExportHosts {
		return nil, fmt.Errorf("主机数量 %d 超过导出上限 %d", len(hosts), MaxExportHosts)
	}
	groupNames := make(map[string]string, len(groups))
	for _, g := range groups {
		groupNames[g.ID] = g.Name
	}
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	if err := w.Write([]string{"name", "group", "addr", "port", "user", "auth", "tags", "environment", "project", "proxyJump", "notes", "lastConnectedAt"}); err != nil {
		return nil, err
	}
	for _, h := range hosts {
		last := ""
		if !h.LastConnectedAt.IsZero() {
			last = h.LastConnectedAt.Format(time.RFC3339)
		}
		row := []string{
			csvSafe(h.Label()), csvSafe(groupNames[h.GroupID]), csvSafe(h.Addr),
			fmt.Sprint(h.Port), csvSafe(h.User), csvSafe(string(h.Auth)),
			csvSafe(strings.Join(h.Tags, "|")), csvSafe(h.Environment), csvSafe(h.Project),
			csvSafe(h.ProxyJump), csvSafe(h.Notes), last,
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func csvSafe(v string) string {
	if v == "" {
		return ""
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	default:
		return v
	}
}

// Import validates and atomically replaces hosts and groups. Nothing is
// written when validation fails.
func (s *Store) Import(data []byte) error {
	if len(data) == 0 {
		return errors.New("导入文件为空")
	}
	if len(data) > MaxImportBytes {
		return fmt.Errorf("导入文件超过 %d 字节", MaxImportBytes)
	}
	var doc ExportEnvelope
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("解析导入文件: %w", err)
	}
	if doc.Format != "mterm.assets" {
		return errors.New("不是 mterm 资产文件")
	}
	if doc.Version <= 0 || doc.Version > model.SchemaVersion {
		return fmt.Errorf("不支持的导入版本 %d", doc.Version)
	}
	if len(doc.Hosts) > MaxExportHosts {
		return fmt.Errorf("主机数量 %d 超过导入上限 %d", len(doc.Hosts), MaxExportHosts)
	}
	groupIDs := map[string]bool{}
	for _, g := range doc.Groups {
		if g.ID == "" || groupIDs[g.ID] {
			return errors.New("导入分组 ID 为空或重复")
		}
		groupIDs[g.ID] = true
	}
	hostIDs := map[string]bool{}
	for i := range doc.Hosts {
		h := &doc.Hosts[i]
		if h.ID == "" || hostIDs[h.ID] {
			return errors.New("导入主机 ID 为空或重复")
		}
		hostIDs[h.ID] = true
		if strings.TrimSpace(h.Addr) == "" || strings.TrimSpace(h.User) == "" {
			return fmt.Errorf("主机 %s 缺少地址或用户名", h.ID)
		}
		if h.Port == 0 {
			h.Port = 22
		}
		if h.Port < 1 || h.Port > 65535 {
			return fmt.Errorf("主机 %s 端口无效", h.ID)
		}
		if h.GroupID != "" && !groupIDs[h.GroupID] {
			return fmt.Errorf("主机 %s 引用了不存在的分组", h.ID)
		}
	}
	oldHosts := doc.Hosts
	oldGroups := doc.Groups
	return s.Update(func(f *model.File) error {
		f.Hosts = oldHosts
		f.Groups = oldGroups
		return nil
	})
}

// RestoreBackup validates path and atomically replaces the data file after
// copying the current file to mterm.json.before-restore.
func (s *Store) RestoreBackup(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(b) > MaxImportBytes {
		return errors.New("备份文件过大")
	}
	var probe model.File
	if err := json.Unmarshal(b, &probe); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if probe.Version < 0 || probe.Version > model.SchemaVersion {
		return ErrFutureSchema
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := backupFile(s.path, s.path+".before-restore"); err != nil {
		return err
	}
	next := s.data
	if err := json.Unmarshal(b, &next); err != nil {
		return err
	}
	next.Version = model.SchemaVersion
	next.Settings, _ = normalizeSettings(next.Settings)
	prev := s.data
	s.data = next
	if err := s.save(); err != nil {
		s.data = prev
		return err
	}
	return nil
}

// RemoveGroupWithMove deletes id and moves its hosts to targetID. An empty
// target means ungrouped. The operation is one atomic update.
func (s *Store) RemoveGroupWithMove(id, targetID string) error {
	if id == "" {
		return errors.New("分组 ID 为空")
	}
	if id == targetID {
		return errors.New("迁移目标不能是待删除分组")
	}
	return s.Update(func(f *model.File) error {
		if targetID != "" {
			found := false
			for _, g := range f.Groups {
				if g.ID == targetID {
					found = true
					break
				}
			}
			if !found {
				return errors.New("迁移目标分组不存在")
			}
		}
		for i, g := range f.Groups {
			if g.ID == id {
				f.Groups = append(f.Groups[:i], f.Groups[i+1:]...)
				break
			}
		}
		for i := range f.Hosts {
			if f.Hosts[i].GroupID == id {
				f.Hosts[i].GroupID = targetID
			}
		}
		return nil
	})
}

// MoveHosts moves the selected hosts to groupID in one update.
func (s *Store) MoveHosts(ids []string, groupID string) error {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	return s.Update(func(f *model.File) error {
		if groupID != "" {
			found := false
			for _, g := range f.Groups {
				if g.ID == groupID {
					found = true
					break
				}
			}
			if !found {
				return errors.New("目标分组不存在")
			}
		}
		for i := range f.Hosts {
			if want[f.Hosts[i].ID] {
				f.Hosts[i].GroupID = groupID
			}
		}
		return nil
	})
}

// RemoveHosts removes the selected hosts and reports how many existed.
func (s *Store) RemoveHosts(ids []string) (int, error) {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	removed := 0
	err := s.Update(func(f *model.File) error {
		kept := f.Hosts[:0]
		for _, h := range f.Hosts {
			if want[h.ID] {
				removed++
				continue
			}
			kept = append(kept, h)
		}
		f.Hosts = kept
		return nil
	})
	return removed, err
}

// SortHosts assigns Sort by the given order within one update.
func (s *Store) SortHosts(ids []string) error {
	rank := make(map[string]int, len(ids))
	for i, id := range ids {
		rank[id] = i + 1
	}
	return s.Update(func(f *model.File) error {
		for i := range f.Hosts {
			if v, ok := rank[f.Hosts[i].ID]; ok {
				f.Hosts[i].Sort = v
			}
		}
		return nil
	})
}

// SortGroups assigns Sort by the given order within one update.
func (s *Store) SortGroups(ids []string) error {
	rank := make(map[string]int, len(ids))
	for i, id := range ids {
		rank[id] = i + 1
	}
	return s.Update(func(f *model.File) error {
		for i := range f.Groups {
			if v, ok := rank[f.Groups[i].ID]; ok {
				f.Groups[i].Sort = v
			}
		}
		return nil
	})
}

// BackupPath returns the conventional backup path beside the data file.
func (s *Store) BackupPath() string { return s.path + ".bak" }

// WriteBackup writes the current file bytes to path with 0600, atomically.
func (s *Store) WriteBackup(path string) error {
	if path == "" {
		return errors.New("备份路径为空")
	}
	s.mu.Lock()
	b, err := json.MarshalIndent(s.data, "", "  ")
	s.mu.Unlock()
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mterm-backup-*.tmp")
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
	return os.Rename(name, path)
}

// SortedHosts returns hosts in sort order, then by name.
func (s *Store) SortedHosts() []model.Host {
	s.mu.Lock()
	out := append([]model.Host(nil), s.data.Hosts...)
	s.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return strings.ToLower(out[i].Label()) < strings.ToLower(out[j].Label())
	})
	return out
}
