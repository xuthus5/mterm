package application

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"mterm/internal/domain"
	"mterm/internal/domain/model"
	"mterm/internal/domain/sessionimport"
	"mterm/internal/domain/sshconfig"
)

// ImportRowResult is one per-row outcome for config/CSV imports.
type ImportRowResult struct {
	Row    int
	Name   string
	Host   string
	Status string
	Error  string
}

// ImportResult is the aggregate result of a config import.
type ImportResult struct {
	Total    int
	Imported int
	Updated  int
	Skipped  int
	Failed   int
	Results  []ImportRowResult
}

// ImportService orchestrates OpenSSH config and session CSV imports.
type ImportService struct {
	repo        ImportRepository
	sshConfig   SSHConfigPort
	sessionCSV  SessionCSVPort
	hosts       *HostService
	groups      *GroupService
	identities  *IdentityService
	credentials *CredentialService
}

func NewImportService(repo ImportRepository, sshConfig SSHConfigPort, sessionCSV SessionCSVPort, hosts *HostService, groups *GroupService, identities *IdentityService, credentials *CredentialService) *ImportService {
	return &ImportService{repo: repo, sshConfig: sshConfig, sessionCSV: sessionCSV, hosts: hosts, groups: groups, identities: identities, credentials: credentials}
}

func (s *ImportService) PreviewSSHConfig(path, fallbackUser string) (SSHConfigPreview, error) {
	if s == nil || s.sshConfig == nil {
		return SSHConfigPreview{}, errors.New("SSH 配置导入适配器未配置")
	}
	return s.sshConfig.ParseFile(path, fallbackUser)
}

func (s *ImportService) PreviewSessionCSV(path string) (sessionimport.Preview, error) {
	if s == nil || s.sessionCSV == nil {
		return sessionimport.Preview{}, errors.New("会话 CSV 导入适配器未配置")
	}
	return s.sessionCSV.PreviewFile(path)
}

func (s *ImportService) ParseSessionCSV(path string, mapping, defaults map[sessionimport.Field]string) ([]sessionimport.ParsedRow, error) {
	if s == nil || s.sessionCSV == nil {
		return nil, errors.New("会话 CSV 导入适配器未配置")
	}
	return s.sessionCSV.ParseFile(path, mapping, defaults)
}

func importConflictKey(name, addr string, port int, user string) string {
	return strings.ToLower(strings.TrimSpace(name)) + "\x00" +
		strings.ToLower(strings.TrimSpace(addr)) + "\x00" + fmt.Sprint(port) + "\x00" +
		strings.ToLower(strings.TrimSpace(user))
}

// ImportSSHConfig validates and atomically upserts parsed OpenSSH hosts.
func (s *ImportService) ImportSSHConfig(entries []sshconfig.Host, overwrite bool, groupName string) (ImportResult, error) {
	result := ImportResult{Total: len(entries)}
	if s == nil || s.repo == nil || s.hosts == nil || s.groups == nil {
		return result, errors.New("导入服务未配置")
	}
	existingHosts, err := s.hosts.List()
	if err != nil {
		return result, err
	}
	existingGroups, err := s.groups.List()
	if err != nil {
		return result, err
	}
	byConflict := map[string]int{}
	for i, h := range existingHosts {
		byConflict[importConflictKey(h.Name, h.Addr, h.Port, h.User)] = i
	}
	groupByName := map[string]model.Group{}
	for _, g := range existingGroups {
		groupByName[strings.ToLower(strings.TrimSpace(g.Name))] = g
	}
	var batchGroups []model.Group
	var batchHosts []model.Host
	var batchIdentities []model.Identity
	batchIdentityIndex := map[string]int{}
	groupName = strings.TrimSpace(groupName)
	groupForImport := func() (model.Group, error) {
		if groupName == "" {
			return model.Group{}, nil
		}
		key := strings.ToLower(groupName)
		if group, ok := groupByName[key]; ok {
			return group, nil
		}
		group := model.Group{ID: model.NewID("g"), Name: groupName, Sort: len(existingGroups) + len(batchGroups) + 1}
		groupByName[key] = group
		batchGroups = append(batchGroups, group)
		return group, nil
	}
	for index, entry := range entries {
		auth := model.AuthAgent
		if strings.TrimSpace(entry.KeyPath) != "" {
			auth = model.AuthKey
		}
		h := model.Host{
			GroupID: "", Name: entry.Name, Addr: entry.Addr, Port: entry.Port, User: entry.User,
			Auth: auth, KeyPath: entry.KeyPath, CertPath: entry.CertPath, ProxyJump: entry.ProxyJump,
		}
		validated, err := s.hosts.Validate(h)
		row := ImportRowResult{Row: index + 1, Name: entry.Name, Host: entry.Addr}
		if err != nil {
			row.Status = sessionimport.StatusFailed
			row.Error = err.Error()
			result.Failed++
			result.Results = append(result.Results, row)
			continue
		}
		h = validated
		key := importConflictKey(h.Name, h.Addr, h.Port, h.User)
		sliceIndex := -1
		updated := false
		if existingIndex, exists := byConflict[key]; exists {
			if !overwrite {
				row.Status = sessionimport.StatusSkipped
				result.Skipped++
				result.Results = append(result.Results, row)
				continue
			}
			previous := existingHosts[existingIndex]
			h.ID = previous.ID
			h.CreatedAt = previous.CreatedAt
			h.LastConnectedAt = previous.LastConnectedAt
			h.Sort = previous.Sort
			h.Startup = previous.Startup
			h.AgentForwarding = previous.AgentForwarding
			h.Tags = previous.Tags
			h.Environment = previous.Environment
			h.Project = previous.Project
			h.Notes = previous.Notes
			sliceIndex = existingIndex
			updated = true
		} else {
			h.ID = model.NewID("h")
			byConflict[key] = len(existingHosts)
			existingHosts = append(existingHosts, h)
			sliceIndex = len(existingHosts) - 1
		}
		if groupName != "" {
			group, err := groupForImport()
			if err != nil {
				row.Status = sessionimport.StatusFailed
				row.Error = err.Error()
				result.Failed++
				result.Results = append(result.Results, row)
				continue
			}
			h.GroupID = group.ID
		}
		if h.KeyPath != "" {
			identityID, identityErr := s.ensureImportIdentity(h.KeyPath, "", "", batchIdentityIndex, &batchIdentities)
			if identityErr != nil {
				row.Status = sessionimport.StatusFailed
				row.Error = identityErr.Error()
				result.Failed++
				result.Results = append(result.Results, row)
				continue
			}
			h.IdentityID = identityID
		}
		existingHosts[sliceIndex] = h
		batchHosts = append(batchHosts, h)
		if updated {
			row.Status = sessionimport.StatusUpdated
			result.Updated++
		} else {
			row.Status = sessionimport.StatusImported
			result.Imported++
		}
		result.Results = append(result.Results, row)
	}
	if len(batchHosts) == 0 && len(batchGroups) == 0 && len(batchIdentities) == 0 {
		return result, nil
	}
	if err := s.repo.ApplyImport(ImportBatch{Groups: batchGroups, Hosts: batchHosts, Identities: batchIdentities}); err != nil {
		return result, err
	}
	return result, nil
}

// ApplySessionCSV imports parsed CSV rows atomically and reports per-row
// results. Invalid rows are reported without preventing valid rows from being
// committed together.
func (s *ImportService) ApplySessionCSV(rows []sessionimport.ParsedRow, skipDuplicates bool) (sessionimport.Summary, int, error) {
	summary := sessionimport.Summary{Total: len(rows)}
	if s == nil || s.repo == nil || s.hosts == nil || s.groups == nil {
		return summary, 0, errors.New("导入服务未配置")
	}
	existingHosts, err := s.hosts.List()
	if err != nil {
		return summary, 0, err
	}
	existingGroups, err := s.groups.List()
	if err != nil {
		return summary, 0, err
	}
	groups := append([]model.Group(nil), existingGroups...)
	groupIDs := map[string]string{}
	groupNames := map[string]string{}
	for _, group := range groups {
		key := strings.ToLower(strings.TrimSpace(group.Name))
		groupIDs[key] = group.ID
		groupNames[key] = group.Name
	}
	hosts := append([]model.Host(nil), existingHosts...)
	hostIndex := map[string]int{}
	for i, host := range hosts {
		hostIndex[importConflictKey(host.Name, host.Addr, host.Port, host.User)] = i
	}
	keys := s.keyInventory()
	var batchGroups []model.Group
	var batchHosts []model.Host
	var batchIdentities []model.Identity
	batchIdentityIndex := map[string]int{}
	batchCredentials := map[string]string{}

	ensureGroup := func(folderPath []string) (string, error) {
		cleaned := make([]string, 0, len(folderPath))
		for _, part := range folderPath {
			if part = strings.TrimSpace(part); part != "" {
				cleaned = append(cleaned, part)
			}
		}
		if len(cleaned) == 0 {
			return "", nil
		}
		name := strings.Join(cleaned, " / ")
		key := strings.ToLower(name)
		if id := groupIDs[key]; id != "" {
			return id, nil
		}
		group := model.Group{ID: model.NewID("g"), Name: name, Sort: len(groups) + 1, Expanded: true}
		groups = append(groups, group)
		batchGroups = append(batchGroups, group)
		groupIDs[key] = group.ID
		groupNames[key] = group.Name
		return group.ID, nil
	}

	for _, parsed := range rows {
		record := parsed.Record
		result := sessionimport.Result{Row: parsed.Row, Name: record.Name, Host: record.Host}
		fail := func(message string) {
			result.Status = sessionimport.StatusFailed
			result.Error = message
			summary.Add(result)
		}
		if parsed.Error != "" {
			fail(parsed.Error)
			continue
		}
		conflict := importConflictKey(record.Name, record.Host, record.Port, record.Username)
		existingIndex, exists := hostIndex[conflict]
		if exists && skipDuplicates {
			result.Status = sessionimport.StatusSkipped
			summary.Add(result)
			continue
		}
		keyPath, identityID, err := s.resolveSessionCSVKey(record, keys)
		if err != nil {
			fail(err.Error())
			continue
		}
		if keyPath != "" {
			identityID, err = s.ensureImportIdentity(keyPath, identityID, "", batchIdentityIndex, &batchIdentities)
			if err != nil {
				fail(err.Error())
				continue
			}
		}
		groupID, err := ensureGroup(record.FolderPath)
		if err != nil {
			fail(err.Error())
			continue
		}
		host := model.Host{
			GroupID: groupID, Name: record.Name, Addr: record.Host, Port: record.Port, User: record.Username,
			Auth: record.AuthMethod, IdentityID: identityID, KeyPath: keyPath, Tags: append([]string(nil), record.Tags...),
			Notes: record.Notes, Environment: record.Environment, Project: record.Project, ProxyJump: record.ProxyJump,
		}
		host.GroupID = ""
		if exists {
			previous := hosts[existingIndex]
			host.ID = previous.ID
			host.CreatedAt = previous.CreatedAt
			host.LastConnectedAt = previous.LastConnectedAt
			host.Sort = previous.Sort
			host.CertPath = previous.CertPath
			host.Startup = previous.Startup
			host.AgentForwarding = previous.AgentForwarding
		}
		validated, err := s.hosts.Validate(host)
		if err != nil {
			fail(err.Error())
			continue
		}
		host = validated
		host.GroupID = groupID
		if exists {
			hosts[existingIndex] = host
			result.Status = sessionimport.StatusUpdated
		} else {
			host.ID = model.NewID("h")
			hostIndex[conflict] = len(hosts)
			hosts = append(hosts, host)
			result.Status = sessionimport.StatusImported
		}
		batchHosts = append(batchHosts, host)
		if record.Password != "" {
			batchCredentials[host.ID+"#password"] = record.Password
			if s.credentials != nil {
				s.credentials.MemorySet(host.ID, record.Password)
			}
		}
		summary.Add(result)
	}
	if len(batchHosts) > 0 || len(batchGroups) > 0 || len(batchIdentities) > 0 {
		if err := s.repo.ApplyImport(ImportBatch{Groups: batchGroups, Hosts: batchHosts, Credentials: batchCredentials, Identities: batchIdentities}); err != nil {
			return summary, 0, err
		}
	}
	keyringWarnings := 0
	if s.credentials != nil {
		for account, password := range batchCredentials {
			hostID := strings.TrimSuffix(account, "#password")
			if err := s.credentials.SaveKeyring(hostID, password, ""); err != nil {
				keyringWarnings++
			}
		}
	}
	return summary, keyringWarnings, nil
}

func (s *ImportService) ensureImportIdentity(path, preferredID, publicKey string, batchIndex map[string]int, batch *[]model.Identity) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" || s == nil || s.identities == nil {
		return preferredID, nil
	}
	expanded := path
	if value, err := s.identities.ExpandPath(path); err == nil && value != "" {
		expanded = value
	}
	expanded = filepath.Clean(expanded)
	if existing, err := s.identities.FindByPath(expanded); err == nil {
		return existing.ID, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return "", err
	}
	if index, ok := batchIndex[expanded]; ok {
		return (*batch)[index].ID, nil
	}
	info, err := s.identities.CheckKey(expanded)
	if err != nil || !info.Exists {
		return preferredID, nil
	}
	if publicKey == "" {
		publicKey = info.PublicKey
	}
	if preferredID == "" {
		preferredID = model.NewID("key")
	}
	*batch = append(*batch, model.Identity{
		ID: preferredID, Name: filepath.Base(expanded), Path: expanded, PublicKey: publicKey,
	})
	batchIndex[expanded] = len(*batch) - 1
	return preferredID, nil
}

type importKey struct {
	ID        string
	Name      string
	Path      string
	PublicKey string
}

func (s *ImportService) keyInventory() []importKey {
	if s == nil || s.identities == nil {
		return nil
	}
	identities, _ := s.identities.List()
	hosts, _ := s.hosts.List()
	index := map[string]int{}
	var items []importKey
	add := func(item importKey) {
		path := strings.TrimSpace(item.Path)
		if path == "" {
			return
		}
		if expanded, err := s.identities.ExpandPath(path); err == nil {
			path = filepath.Clean(expanded)
		}
		if i, ok := index[path]; ok {
			if items[i].Name == "" || items[i].Name == items[i].Path {
				items[i].Name = item.Name
			}
			if item.ID != "" {
				items[i].ID = item.ID
			}
			if item.PublicKey != "" {
				items[i].PublicKey = item.PublicKey
			}
			return
		}
		if item.Name == "" {
			item.Name = filepath.Base(path)
		}
		item.Path = path
		index[path] = len(items)
		items = append(items, item)
	}
	for _, item := range identities {
		add(importKey{ID: item.ID, Name: item.Name, Path: item.Path, PublicKey: item.PublicKey})
	}
	for _, host := range hosts {
		if host.KeyPath != "" && (host.Auth == model.AuthKey || host.IdentityID != "") {
			add(importKey{ID: host.IdentityID, Name: host.Label(), Path: host.KeyPath})
		}
	}
	if dir, err := s.identities.ExpandPath("~/.ssh"); err == nil {
		if local, scanErr := s.identities.ScanDir(dir); scanErr == nil {
			for _, key := range local {
				add(importKey{Name: key.Name, Path: key.Path, PublicKey: key.PublicKey})
			}
		}
	}
	return items
}

func (s *ImportService) resolveSessionCSVKey(record sessionimport.Record, keys []importKey) (string, string, error) {
	if record.AuthMethod != model.AuthKey {
		return "", "", nil
	}
	if record.KeyPublicKey != "" {
		for _, key := range keys {
			if strings.TrimSpace(key.PublicKey) == record.KeyPublicKey {
				return key.Path, key.ID, nil
			}
		}
	}
	if record.KeyName == "" {
		if record.KeyPublicKey != "" {
			return "", "", fmt.Errorf("找不到公钥匹配的密钥: %s", record.KeyPublicKey)
		}
		return "", "", errors.New("密钥认证缺少密钥名称或公钥")
	}
	manual, err := s.identities.ExpandPath(record.KeyName)
	if err == nil && (strings.Contains(record.KeyName, "/") || strings.HasPrefix(record.KeyName, "~")) {
		if info, checkErr := s.identities.CheckKey(manual); checkErr == nil && info.Exists {
			return record.KeyName, "", nil
		}
	}
	type candidate struct{ path, id string }
	var matches []candidate
	wantedBase := filepath.Base(record.KeyName)
	for _, key := range keys {
		pathMatch := err == nil && manual != "" && strings.EqualFold(filepath.Clean(key.Path), filepath.Clean(manual))
		if strings.EqualFold(key.Name, record.KeyName) || strings.EqualFold(filepath.Base(key.Path), wantedBase) || pathMatch {
			matches = append(matches, candidate{path: key.Path, id: key.ID})
		}
	}
	if len(matches) == 1 {
		return matches[0].path, matches[0].id, nil
	}
	if len(matches) > 1 {
		return "", "", fmt.Errorf("密钥名称 %q 匹配到多个密钥", record.KeyName)
	}
	return "", "", fmt.Errorf("找不到密钥 %q", record.KeyName)
}

// ResolveSessionCSVKey resolves a key reference against the current local and
// indexed key inventory.
func (s *ImportService) ResolveSessionCSVKey(record sessionimport.Record) (string, string, error) {
	if s == nil {
		return "", "", errors.New("导入服务未配置")
	}
	return s.resolveSessionCSVKey(record, s.keyInventory())
}
