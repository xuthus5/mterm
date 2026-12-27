// Package fakes provides deterministic in-memory implementations of the
// application ports for service and presentation tests.
package fakes

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mterm/internal/application"
	"mterm/internal/domain"
	"mterm/internal/domain/history"
	"mterm/internal/domain/model"
)

type historyRecord struct {
	seq   uint64
	entry model.HistoryEntry
}

// Store is an in-memory implementation of every repository port.
type Store struct {
	mu sync.Mutex

	hosts           map[string]model.Host
	hostOrder       []string
	groups          map[string]model.Group
	groupOrder      []string
	macroGroups     map[string]model.Group
	macroGroupOrder []string
	identities      map[string]model.Identity
	identityIDs     []string
	identityByPath  map[string]string
	tunnels         map[string]model.TunnelProfile
	tunnelOrder     []string
	settings        model.Settings
	sessions        []model.SessionRecord
	activeTab       int
	macros          []model.Macro
	history         []historyRecord
	historySeq      uint64
	creds           map[string]string
	window          map[string]model.WindowState
	audits          map[string]model.AIAuditRecord
	AuditPutErr     error
	AuditRecordsErr error
}

var (
	_ application.HostRepository        = (*Store)(nil)
	_ application.GroupRepository       = (*Store)(nil)
	_ application.IdentityRepository    = (*Store)(nil)
	_ application.SettingsRepository    = (*Store)(nil)
	_ application.SessionRepository     = (*Store)(nil)
	_ application.MacroRepository       = (*Store)(nil)
	_ application.HistoryRepository     = (*Store)(nil)
	_ application.CredentialRepository  = (*Store)(nil)
	_ application.WindowStateRepository = (*Store)(nil)
	_ application.ImportRepository      = (*Store)(nil)
	_ application.TunnelRepository      = (*Store)(nil)
	_ application.AIAuditRepository     = (*Store)(nil)
)

func NewStore() *Store {
	defaultGroup := model.Group{
		ID:        model.DefaultGroupID,
		Name:      model.DefaultGroupName,
		IsDefault: true,
	}
	defaultMacroGroup := model.Group{
		ID:        model.DefaultGroupID,
		Name:      model.DefaultGroupName,
		IsDefault: true,
	}
	return &Store{
		hosts:           map[string]model.Host{},
		groups:          map[string]model.Group{defaultGroup.ID: defaultGroup},
		groupOrder:      []string{defaultGroup.ID},
		macroGroups:     map[string]model.Group{defaultMacroGroup.ID: defaultMacroGroup},
		macroGroupOrder: []string{defaultMacroGroup.ID},
		identities:      map[string]model.Identity{},
		identityByPath:  map[string]string{},
		tunnels:         map[string]model.TunnelProfile{},
		settings:        cloneSettings(model.DefaultSettings()),
		creds:           map[string]string{},
		window:          map[string]model.WindowState{},
		audits:          map[string]model.AIAuditRecord{},
	}
}

func (s *Store) SetAuditPutError(err error) {
	s.mu.Lock()
	s.AuditPutErr = err
	s.mu.Unlock()
}

func (s *Store) SetAuditRecordsError(err error) {
	s.mu.Lock()
	s.AuditRecordsErr = err
	s.mu.Unlock()
}

func (s *Store) PutAudit(record model.AIAuditRecord, retentionDays, maxEntries int, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.AuditPutErr != nil {
		return s.AuditPutErr
	}
	if record.ID == "" {
		record.ID = model.NewID("aud")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if record.At.IsZero() {
		record.At = now
	} else {
		record.At = record.At.UTC()
	}
	if retentionDays < model.MinAIAuditRetentionDays || retentionDays > model.MaxAIAuditRetentionDays {
		retentionDays = model.DefaultAIAuditRetentionDays
	}
	if maxEntries <= 0 {
		maxEntries = model.MaxAIAuditEntries
	}
	if s.audits == nil {
		s.audits = map[string]model.AIAuditRecord{}
	}
	s.audits[record.ID] = record
	cutoff := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
	for id, item := range s.audits {
		if id != record.ID && !item.At.IsZero() && item.At.Before(cutoff) {
			delete(s.audits, id)
		}
	}
	if len(s.audits) > maxEntries {
		items := make([]model.AIAuditRecord, 0, len(s.audits))
		for _, item := range s.audits {
			items = append(items, item)
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].At.Equal(items[j].At) {
				return items[i].ID > items[j].ID
			}
			return items[i].At.After(items[j].At)
		})
		for _, item := range items[maxEntries:] {
			delete(s.audits, item.ID)
		}
	}
	return nil
}

func (s *Store) AuditRecords(limit int) ([]model.AIAuditRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.AuditRecordsErr != nil {
		return nil, s.AuditRecordsErr
	}
	if limit <= 0 {
		limit = 100
	}
	out := make([]model.AIAuditRecord, 0, len(s.audits))
	for _, item := range s.audits {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At.Equal(out[j].At) {
			return out[i].ID > out[j].ID
		}
		return out[i].At.After(out[j].At)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) AuditCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.audits)
}

func cloneHost(h model.Host) model.Host {
	h.Tags = append([]string(nil), h.Tags...)
	return h
}

func cloneSettings(v model.Settings) model.Settings {
	out := v
	out.Shortcuts = map[string]string{}
	for k, value := range v.Shortcuts {
		out.Shortcuts[k] = value
	}
	return out
}

func (s *Store) Hosts() ([]model.Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.Host, 0, len(s.hostOrder))
	for _, id := range s.hostOrder {
		out = append(out, cloneHost(s.hosts[id]))
	}
	return out, nil
}

func (s *Store) Host(id string) (model.Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.hosts[id]
	if !ok {
		return model.Host{}, fmt.Errorf("%w: 主机 %s", domain.ErrNotFound, id)
	}
	return cloneHost(h), nil
}

func (s *Store) AddHost(h model.Host) (model.Host, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.ID == "" {
		h.ID = model.NewID("h")
	}
	if _, exists := s.hosts[h.ID]; exists {
		return model.Host{}, fmt.Errorf("%w: 主机 %s", domain.ErrConflict, h.ID)
	}
	now := time.Now()
	if h.Port == 0 {
		h.Port = 22
	}
	if h.CreatedAt.IsZero() {
		h.CreatedAt = now
	}
	h.UpdatedAt = now
	s.hosts[h.ID] = cloneHost(h)
	s.hostOrder = append(s.hostOrder, h.ID)
	return cloneHost(h), nil
}

func (s *Store) PutHost(h model.Host) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.ID == "" {
		h.ID = model.NewID("h")
	}
	if h.Port == 0 {
		h.Port = 22
	}
	now := time.Now()
	if old, ok := s.hosts[h.ID]; ok {
		if h.CreatedAt.IsZero() {
			h.CreatedAt = old.CreatedAt
		}
	} else {
		s.hostOrder = append(s.hostOrder, h.ID)
	}
	if h.CreatedAt.IsZero() {
		h.CreatedAt = now
	}
	h.UpdatedAt = now
	s.hosts[h.ID] = cloneHost(h)
	return nil
}

func (s *Store) deleteHostLocked(id string) {
	if _, ok := s.hosts[id]; !ok {
		return
	}
	delete(s.hosts, id)
	for i, candidate := range s.hostOrder {
		if candidate == id {
			s.hostOrder = append(s.hostOrder[:i], s.hostOrder[i+1:]...)
			break
		}
	}
	for key := range s.creds {
		if strings.HasPrefix(key, id+"#") {
			delete(s.creds, key)
		}
	}
	for i := 0; i < len(s.tunnelOrder); {
		tunnelID := s.tunnelOrder[i]
		if s.tunnels[tunnelID].HostID == id {
			delete(s.tunnels, tunnelID)
			s.tunnelOrder = append(s.tunnelOrder[:i], s.tunnelOrder[i+1:]...)
			continue
		}
		i++
	}
}

func (s *Store) RemoveHost(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.hosts[id]; !ok {
		return fmt.Errorf("%w: 主机 %s", domain.ErrNotFound, id)
	}
	s.deleteHostLocked(id)
	return nil
}

func (s *Store) RemoveHosts(ids []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for _, id := range ids {
		if _, ok := s.hosts[id]; ok {
			s.deleteHostLocked(id)
			removed++
		}
	}
	return removed, nil
}

func (s *Store) MoveHosts(ids []string, groupID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if groupID != "" {
		if _, ok := s.groups[groupID]; !ok {
			return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, groupID)
		}
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for id, h := range s.hosts {
		if want[id] {
			h.GroupID = groupID
			s.hosts[id] = h
		}
	}
	return nil
}

func (s *Store) SortHosts(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, id := range ids {
		if h, ok := s.hosts[id]; ok {
			h.Sort = i + 1
			s.hosts[id] = h
		}
	}
	return nil
}

func (s *Store) Groups() ([]model.Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.Group, 0, len(s.groupOrder))
	for _, id := range s.groupOrder {
		out = append(out, s.groups[id])
	}
	return out, nil
}

func (s *Store) PutGroup(g model.Group) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g.ID == "" {
		g.ID = model.NewID("g")
	}
	if g.IsDefault {
		for id, existing := range s.groups {
			if id == g.ID || !existing.IsDefault {
				continue
			}
			existing.IsDefault = false
			s.groups[id] = existing
		}
	}
	if _, ok := s.groups[g.ID]; !ok {
		s.groupOrder = append(s.groupOrder, g.ID)
	}
	s.groups[g.ID] = g
	return nil
}

func (s *Store) SetDefaultGroup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.groups[id]; !ok {
		return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, id)
	}
	for groupID, group := range s.groups {
		group.IsDefault = groupID == id
		s.groups[groupID] = group
	}
	return nil
}

func (s *Store) RemoveGroup(id string) error {
	return s.RemoveGroupWithMove(id, "")
}

func (s *Store) RemoveGroupWithMove(id, targetID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	group, ok := s.groups[id]
	if !ok {
		return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, id)
	}
	if group.IsDefault {
		return domain.ErrDefaultGroup
	}
	if targetID != "" {
		if _, ok := s.groups[targetID]; !ok {
			return fmt.Errorf("%w: 目标分组 %s", domain.ErrNotFound, targetID)
		}
	}
	for hostID, h := range s.hosts {
		if h.GroupID == id {
			h.GroupID = targetID
			s.hosts[hostID] = h
		}
	}
	delete(s.groups, id)
	for i, candidate := range s.groupOrder {
		if candidate == id {
			s.groupOrder = append(s.groupOrder[:i], s.groupOrder[i+1:]...)
			break
		}
	}
	return nil
}

func (s *Store) RemoveGroupWithDelete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	group, ok := s.groups[id]
	if !ok {
		return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, id)
	}
	if group.IsDefault {
		return domain.ErrDefaultGroup
	}
	var hostIDs []string
	for hostID, host := range s.hosts {
		if host.GroupID == id {
			hostIDs = append(hostIDs, hostID)
		}
	}
	for _, hostID := range hostIDs {
		s.deleteHostLocked(hostID)
	}
	delete(s.groups, id)
	for i, candidate := range s.groupOrder {
		if candidate == id {
			s.groupOrder = append(s.groupOrder[:i], s.groupOrder[i+1:]...)
			break
		}
	}
	return nil
}

func (s *Store) SortGroups(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, id := range ids {
		if g, ok := s.groups[id]; ok {
			g.Sort = i + 1
			s.groups[id] = g
		}
	}
	return nil
}

func canonicalPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

func (s *Store) Identities() ([]model.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.Identity, 0, len(s.identityIDs))
	for _, id := range s.identityIDs {
		out = append(out, s.identities[id])
	}
	return out, nil
}

func (s *Store) FindIdentityByPath(path string) (model.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.identityByPath[canonicalPath(path)]
	if id == "" {
		return model.Identity{}, fmt.Errorf("%w: 密钥路径 %s", domain.ErrNotFound, path)
	}
	return s.identities[id], nil
}

func (s *Store) PutIdentity(v model.Identity) (model.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := canonicalPath(v.Path)
	if path == "" {
		return model.Identity{}, errors.New("密钥路径为空")
	}
	if id := s.identityByPath[path]; id != "" {
		v.ID = id
	}
	if v.ID == "" {
		v.ID = model.NewID("key")
	}
	old, existed := s.identities[v.ID]
	if existed && old.Path != "" && canonicalPath(old.Path) != path {
		if s.identityByPath[canonicalPath(old.Path)] == v.ID {
			delete(s.identityByPath, canonicalPath(old.Path))
		}
	}
	if v.Name == "" {
		v.Name = filepath.Base(path)
	}
	if v.CreatedAt.IsZero() {
		if existed && !old.CreatedAt.IsZero() {
			v.CreatedAt = old.CreatedAt
		} else {
			v.CreatedAt = time.Now()
		}
	}
	if !existed {
		s.identityIDs = append(s.identityIDs, v.ID)
	}
	s.identities[v.ID] = v
	s.identityByPath[path] = v.ID
	return v, nil
}

func (s *Store) RemoveIdentity(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.identities[id]
	if !ok {
		return fmt.Errorf("%w: 密钥 %s", domain.ErrNotFound, id)
	}
	delete(s.identities, id)
	if s.identityByPath[canonicalPath(item.Path)] == id {
		delete(s.identityByPath, canonicalPath(item.Path))
	}
	for i, candidate := range s.identityIDs {
		if candidate == id {
			s.identityIDs = append(s.identityIDs[:i], s.identityIDs[i+1:]...)
			break
		}
	}
	return nil
}

func (s *Store) Tunnels() ([]model.TunnelProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.TunnelProfile, 0, len(s.tunnelOrder))
	for _, id := range s.tunnelOrder {
		out = append(out, s.tunnels[id])
	}
	return out, nil
}

func (s *Store) PutTunnel(v model.TunnelProfile) (model.TunnelProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.ID == "" {
		v.ID = model.NewID("tunnel")
	}
	now := time.Now()
	old, existed := s.tunnels[v.ID]
	if existed {
		if v.CreatedAt.IsZero() {
			v.CreatedAt = old.CreatedAt
		}
		if v.Sort == 0 {
			v.Sort = old.Sort
		}
	} else {
		s.tunnelOrder = append(s.tunnelOrder, v.ID)
	}
	if v.Sort == 0 {
		maxSort := 0
		for _, item := range s.tunnels {
			if item.Sort > maxSort {
				maxSort = item.Sort
			}
		}
		v.Sort = maxSort + 1
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = now
	}
	v.UpdatedAt = now
	s.tunnels[v.ID] = v
	return v, nil
}

func (s *Store) RemoveTunnel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tunnels[id]; !ok {
		return fmt.Errorf("%w: 隧道配置 %s", domain.ErrNotFound, id)
	}
	delete(s.tunnels, id)
	for i, candidate := range s.tunnelOrder {
		if candidate == id {
			s.tunnelOrder = append(s.tunnelOrder[:i], s.tunnelOrder[i+1:]...)
			break
		}
	}
	return nil
}

func (s *Store) Settings() (model.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSettings(s.settings), nil
}

func (s *Store) SaveSettings(v model.Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	normalized, _ := model.NormalizeSettings(v)
	s.settings = cloneSettings(normalized)
	return nil
}

func (s *Store) Warnings() []string { return nil }

func (s *Store) Sessions() ([]model.SessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.SessionRecord(nil), s.sessions...), nil
}

func (s *Store) ActiveTab() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeTab, nil
}

func (s *Store) SaveSessions(records []model.SessionRecord, active int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = append([]model.SessionRecord(nil), records...)
	if len(records) == 0 {
		active = 0
	} else if active < 0 {
		active = 0
	} else if active >= len(records) {
		active = len(records) - 1
	}
	s.activeTab = active
	return nil
}

func (s *Store) Macros() ([]model.Macro, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]model.Macro(nil), s.macros...), nil
}

func (s *Store) SaveMacros(macros []model.Macro) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.macros = append([]model.Macro(nil), macros...)
	return nil
}

func (s *Store) MacroGroups() ([]model.Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.Group, 0, len(s.macroGroupOrder))
	for _, id := range s.macroGroupOrder {
		out = append(out, s.macroGroups[id])
	}
	return out, nil
}

func (s *Store) PutMacroGroup(g model.Group) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g.ID == "" {
		g.ID = model.NewID("mg")
	}
	if g.IsDefault {
		for id, existing := range s.macroGroups {
			if id == g.ID || !existing.IsDefault {
				continue
			}
			existing.IsDefault = false
			s.macroGroups[id] = existing
		}
	}
	if _, ok := s.macroGroups[g.ID]; !ok {
		s.macroGroupOrder = append(s.macroGroupOrder, g.ID)
	}
	s.macroGroups[g.ID] = g
	return nil
}

func (s *Store) SetDefaultMacroGroup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.macroGroups[id]; !ok {
		return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, id)
	}
	for groupID, group := range s.macroGroups {
		group.IsDefault = groupID == id
		s.macroGroups[groupID] = group
	}
	return nil
}

func (s *Store) RemoveMacroGroupWithMove(id, targetID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	group, ok := s.macroGroups[id]
	if !ok {
		return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, id)
	}
	if group.IsDefault {
		return domain.ErrDefaultGroup
	}
	if targetID == "" || id == targetID {
		return errors.New("宏分组迁移目标无效")
	}
	if _, ok := s.macroGroups[targetID]; !ok {
		return fmt.Errorf("%w: 目标分组 %s", domain.ErrNotFound, targetID)
	}
	for i := range s.macros {
		if s.macros[i].GroupID == id {
			s.macros[i].GroupID = targetID
		}
	}
	delete(s.macroGroups, id)
	for i, candidate := range s.macroGroupOrder {
		if candidate == id {
			s.macroGroupOrder = append(s.macroGroupOrder[:i], s.macroGroupOrder[i+1:]...)
			break
		}
	}
	return nil
}

func (s *Store) RemoveMacroGroupWithDelete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	group, ok := s.macroGroups[id]
	if !ok {
		return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, id)
	}
	if group.IsDefault {
		return domain.ErrDefaultGroup
	}
	kept := s.macros[:0]
	for _, macro := range s.macros {
		if macro.GroupID != id {
			kept = append(kept, macro)
		}
	}
	s.macros = kept
	delete(s.macroGroups, id)
	for i, candidate := range s.macroGroupOrder {
		if candidate == id {
			s.macroGroupOrder = append(s.macroGroupOrder[:i], s.macroGroupOrder[i+1:]...)
			break
		}
	}
	return nil
}

func (s *Store) AppendHistory(entry model.HistoryEntry, max int) (model.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(entry.Command) == "" {
		return model.HistoryEntry{}, errors.New("命令为空")
	}
	if max <= 0 {
		max = history.MaxEntries
	}
	if entry.At.IsZero() {
		entry.At = time.Now()
	}
	entry.At = entry.At.UTC()
	kept := s.history[:0]
	for _, record := range s.history {
		if record.entry.HostID == entry.HostID && record.entry.Command == entry.Command {
			continue
		}
		kept = append(kept, record)
	}
	s.history = kept
	s.historySeq++
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("hist-%d-%d", entry.At.UnixMilli(), s.historySeq)
	}
	s.history = append(s.history, historyRecord{seq: s.historySeq, entry: entry})
	if len(s.history) > max {
		s.history = append([]historyRecord(nil), s.history[len(s.history)-max:]...)
	}
	return entry, nil
}

func (s *Store) TrimHistory(max int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if max <= 0 {
		max = history.MaxEntries
	}
	if len(s.history) > max {
		s.history = append([]historyRecord(nil), s.history[len(s.history)-max:]...)
	}
	return nil
}

func (s *Store) SearchHistory(host, prefix string, limit int) ([]model.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 100
	}
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	out := make([]model.HistoryEntry, 0, limit)
	seen := map[string]struct{}{}
	for i := len(s.history) - 1; i >= 0 && len(out) < limit; i-- {
		entry := s.history[i].entry
		if host != "" && entry.HostID != host {
			continue
		}
		if prefix != "" && !strings.HasPrefix(strings.ToLower(entry.Command), prefix) {
			continue
		}
		identity := entry.HostID + "\x00" + entry.Command
		if _, duplicate := seen[identity]; duplicate {
			continue
		}
		seen[identity] = struct{}{}
		out = append(out, entry)
	}
	return out, nil
}

func (s *Store) History() ([]model.HistoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.HistoryEntry, 0, len(s.history))
	for _, record := range s.history {
		out = append(out, record.entry)
	}
	return out, nil
}

func (s *Store) Credential(account string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(account) == "" {
		return "", errors.New("凭据键为空")
	}
	value, ok := s.creds[account]
	if !ok {
		return "", fmt.Errorf("%w: 凭据 %s", domain.ErrNotFound, account)
	}
	return value, nil
}

func (s *Store) SetCredential(account, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(account) == "" {
		return errors.New("凭据键为空")
	}
	if value == "" {
		delete(s.creds, account)
		return nil
	}
	s.creds[account] = value
	return nil
}

func (s *Store) DeleteCredential(account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(account) == "" {
		return errors.New("凭据键为空")
	}
	delete(s.creds, account)
	return nil
}

func (s *Store) DeleteHostCredentials(hostID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.creds {
		if strings.HasPrefix(key, hostID+"#") {
			delete(s.creds, key)
		}
	}
	return nil
}

func (s *Store) WindowStates() (map[string]model.WindowState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]model.WindowState, len(s.window))
	for key, value := range s.window {
		out[key] = value
	}
	return out, nil
}

func (s *Store) SaveWindowStates(states map[string]model.WindowState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.window = make(map[string]model.WindowState, len(states))
	for key, value := range states {
		s.window[key] = value
	}
	return nil
}

// ApplyImport atomically upserts imported hosts, groups, credentials and
// identities while preserving unrelated existing records.
func (s *Store) ApplyImport(batch application.ImportBatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	groups := make(map[string]model.Group, len(batch.Groups))
	for _, g := range batch.Groups {
		if g.ID == "" {
			g.ID = model.NewID("g")
		}
		if _, duplicate := groups[g.ID]; duplicate {
			return fmt.Errorf("%w: 分组 %s", domain.ErrConflict, g.ID)
		}
		groups[g.ID] = g
	}
	hosts := make(map[string]model.Host, len(batch.Hosts))
	for _, h := range batch.Hosts {
		if h.ID == "" {
			h.ID = model.NewID("h")
		}
		if _, duplicate := hosts[h.ID]; duplicate {
			return fmt.Errorf("%w: 主机 %s", domain.ErrConflict, h.ID)
		}
		if h.GroupID != "" {
			if _, inBatch := groups[h.GroupID]; !inBatch {
				if _, exists := s.groups[h.GroupID]; !exists {
					return fmt.Errorf("%w: 分组 %s", domain.ErrNotFound, h.GroupID)
				}
			}
		}
		hosts[h.ID] = cloneHost(h)
	}
	for id, group := range groups {
		if _, exists := s.groups[id]; !exists {
			s.groupOrder = append(s.groupOrder, id)
		}
		s.groups[id] = group
	}
	for id, host := range hosts {
		if old, exists := s.hosts[id]; exists {
			if host.CreatedAt.IsZero() {
				host.CreatedAt = old.CreatedAt
			}
		} else {
			s.hostOrder = append(s.hostOrder, id)
		}
		s.hosts[id] = host
	}
	for key, value := range batch.Credentials {
		if value != "" {
			s.creds[key] = value
		}
	}
	for _, item := range batch.Identities {
		path := canonicalPath(item.Path)
		if path == "" {
			continue
		}
		if byPath := s.identityByPath[path]; byPath != "" {
			item.ID = byPath
		}
		if item.ID == "" {
			item.ID = model.NewID("key")
		}
		if old, exists := s.identities[item.ID]; exists {
			if old.Path != "" && canonicalPath(old.Path) != path && s.identityByPath[canonicalPath(old.Path)] == item.ID {
				delete(s.identityByPath, canonicalPath(old.Path))
			}
			if item.CreatedAt.IsZero() {
				item.CreatedAt = old.CreatedAt
			}
		} else {
			s.identityIDs = append(s.identityIDs, item.ID)
		}
		s.identities[item.ID] = item
		s.identityByPath[path] = item.ID
	}
	return nil
}

// SortedHosts is a test helper mirroring repository display ordering.
func (s *Store) SortedHosts() ([]model.Host, error) {
	hosts, err := s.Hosts()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(hosts, func(i, j int) bool {
		if hosts[i].Sort != hosts[j].Sort {
			return hosts[i].Sort < hosts[j].Sort
		}
		return strings.ToLower(hosts[i].Label()) < strings.ToLower(hosts[j].Label())
	})
	return hosts, nil
}
