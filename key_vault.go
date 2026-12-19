package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"mterm/internal/credential"
	"mterm/internal/model"
)

type keyInventoryItem struct {
	ID          string
	Name        string
	Path        string
	PublicKey   string
	Fingerprint string
	Registered  bool
	Local       bool
	Encrypted   bool
	OpenPerm    bool
	HostCount   int
}

func keyInventory(f model.File) []keyInventoryItem {
	index := map[string]int{}
	items := make([]keyInventoryItem, 0, len(f.Keys)+2)
	add := func(item keyInventoryItem) {
		path := strings.TrimSpace(item.Path)
		if path == "" {
			return
		}
		key := canonicalKeyPath(path)
		if i, ok := index[key]; ok {
			if items[i].Name == "" || items[i].Name == items[i].Path {
				items[i].Name = item.Name
			}
			if item.ID != "" {
				items[i].ID = item.ID
			}
			if item.PublicKey != "" {
				items[i].PublicKey = item.PublicKey
				items[i].Fingerprint = keyFingerprint(item.PublicKey)
			}
			items[i].Registered = items[i].Registered || item.Registered
			items[i].HostCount += item.HostCount
			return
		}
		if item.Name == "" {
			item.Name = filepath.Base(path)
		}
		item.Fingerprint = keyFingerprint(item.PublicKey)
		index[key] = len(items)
		items = append(items, item)
	}
	for _, k := range f.Keys {
		add(keyInventoryItem{ID: k.ID, Name: k.Name, Path: k.Path, PublicKey: k.PublicKey, Registered: true})
	}
	for _, h := range f.Hosts {
		if h.KeyPath != "" && (h.Auth == model.AuthKey || h.IdentityID != "") {
			add(keyInventoryItem{ID: h.IdentityID, Name: h.Label(), Path: h.KeyPath, HostCount: 1})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name) })
	return items
}

func canonicalKeyPath(path string) string {
	if expanded, err := credential.ExpandPath(path); err == nil {
		path = expanded
	}
	return filepath.Clean(path)
}

func keyFingerprint(publicKey string) string {
	publicKey = strings.TrimSpace(publicKey)
	if publicKey == "" {
		return ""
	}
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(publicKey))
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(pk)
}

func mergeLocalKeys(items []keyInventoryItem, local []credential.LocalKey) []keyInventoryItem {
	index := make(map[string]int, len(items))
	for i, item := range items {
		index[canonicalKeyPath(item.Path)] = i
	}
	for _, key := range local {
		path := canonicalKeyPath(key.Path)
		if i, ok := index[path]; ok {
			items[i].Local = true
			items[i].Encrypted = key.Encrypted
			items[i].OpenPerm = key.OpenPerm
			if key.PublicKey != "" {
				items[i].PublicKey = key.PublicKey
				items[i].Fingerprint = keyFingerprint(key.PublicKey)
			}
			continue
		}
		item := keyInventoryItem{Name: key.Name, Path: key.Path, PublicKey: key.PublicKey,
			Fingerprint: keyFingerprint(key.PublicKey), Local: true, Encrypted: key.Encrypted, OpenPerm: key.OpenPerm}
		index[path] = len(items)
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool { return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name) })
	return items
}

func keyCount(f model.File) int { return len(keyInventory(f)) }

type keyVaultState struct {
	open        *ui.Signal[bool]
	items       *ui.Signal[[]keyInventoryItem]
	selected    *ui.Signal[string]
	revealed    *ui.Signal[bool]
	content     *ui.Signal[string]
	err         *ui.Signal[string]
	dir         string
	deleteOpen  *ui.Signal[bool]
	deletePath  string
	deleteLabel string
}

func newKeyVaultState() *keyVaultState {
	return &keyVaultState{
		open:       ui.NewSignal(false),
		items:      ui.NewSignalFunc([]keyInventoryItem(nil), func(a, b []keyInventoryItem) bool { return reflect.DeepEqual(a, b) }),
		selected:   ui.NewSignal(""),
		revealed:   ui.NewSignal(false),
		content:    ui.NewSignal(""),
		err:        ui.NewSignal(""),
		deleteOpen: ui.NewSignal(false),
	}
}

func (a *app) openKeyManagement() {
	a.overview.Set(1)
	a.refreshKeyVault()
}

func (a *app) refreshKeyVault() {
	items := a.allKeyInventory()
	a.keyVault.items.Set(items)
	selected := a.keyVault.selected.Peek()
	found := false
	for _, item := range items {
		if canonicalKeyPath(item.Path) == canonicalKeyPath(selected) {
			found = true
		}
	}
	if !found {
		selected = ""
		if len(items) > 0 {
			selected = items[0].Path
		}
	}
	a.selectKeyVaultPath(selected)
}

func (a *app) allKeyInventory() []keyInventoryItem {
	items := a.keyInventory()
	if a.keyVault.dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			a.keyVault.dir = filepath.Join(home, ".ssh")
		}
	}
	if a.keyVault.dir != "" {
		local, err := credential.ScanDir(a.keyVault.dir)
		if err != nil {
			a.keyVault.err.Set(err.Error())
		} else {
			items = mergeLocalKeys(items, local)
			a.keyVault.err.Set("")
		}
	}
	return items
}

func (a *app) keyInventory() []keyInventoryItem {
	if a.store == nil {
		return nil
	}
	return keyInventory(a.store.Snapshot())
}

func (a *app) askDeleteKey(path, name string) {
	a.keyVault.deletePath = path
	a.keyVault.deleteLabel = name
	a.keyVault.deleteOpen.Set(true)
}

func (a *app) deleteKeyFile() {
	path := a.keyVault.deletePath
	dir := a.keyVault.dir
	if path == "" || dir == "" {
		return
	}
	expanded := canonicalKeyPath(path)
	expandedDir := canonicalKeyPath(dir)
	if filepath.Dir(expanded) != expandedDir {
		ui.Current().Toast(uiT417)
		return
	}
	if err := os.Remove(expanded); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	_ = os.Remove(expanded + ".pub")
	if a.store != nil {
		if keys := a.store.Identities(); len(keys) > 0 {
			for _, key := range keys {
				if canonicalKeyPath(key.Path) == expanded {
					_ = a.store.RemoveIdentity(key.ID)
				}
			}
		}
	}
	a.keyVault.deleteOpen.Set(false)
	a.keyVault.deletePath = ""
	a.refreshStore()
	a.refreshKeyVault()
	ui.Current().Toast(uiT419)
}

func (a *app) deleteKeyDialog() {
	title := uiT417
	message := uiT418
	if name := a.keyVault.deleteLabel; name != "" {
		title = fmt.Sprintf(uiT428, name)
	}
	for _, item := range a.keyVault.items.Peek() {
		if canonicalKeyPath(item.Path) == canonicalKeyPath(a.keyVault.deletePath) && item.HostCount > 0 {
			message = fmt.Sprintf(uiT433, item.HostCount) + "\n" + message
			break
		}
	}
	ui.AlertDialog(a.keyVault.deleteOpen, title, message,
		ui.AlertButton{Label: uiT423, OnClick: func() { a.keyVault.deletePath = "" }},
		ui.AlertButton{Label: uiT422, Destructive: true, OnClick: a.deleteKeyFile},
	)
}

func (a *app) keyCount() int { return len(a.allKeyInventory()) }

func (a *app) selectKeyVaultPath(path string) {
	a.keyVault.selected.Set(path)
	a.keyVault.revealed.Set(false)
	a.keyVault.content.Set("")
}

func (a *app) toggleKeyVaultReveal() {
	if a.keyVault.revealed.Peek() {
		a.keyVault.revealed.Set(false)
		a.keyVault.content.Set("")
		return
	}
	path := a.keyVault.selected.Peek()
	if path == "" {
		return
	}
	expanded, err := credential.ExpandPath(path)
	if err != nil {
		a.keyVault.err.Set(err.Error())
		return
	}
	b, err := readBoundedFile(expanded, 1<<20)
	if err != nil {
		a.keyVault.err.Set(err.Error())
		return
	}
	a.keyVault.err.Set("")
	a.keyVault.content.Set(string(b))
	a.keyVault.revealed.Set(true)
}

func readBoundedFile(path string, max int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(uiT291)
	}
	if info.Size() > max {
		return nil, fmt.Errorf(uiT295, max)
	}
	return os.ReadFile(path)
}

func (a *app) keyManagementPage() {
	kv := a.keyVault
	ui.Dynamic(func() {
		items := kv.items.Get()
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Padding(24, 26), s.Gap(16)).Children(func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Gap(3)).Children(func() {
						ui.Text(uiT139).Style(s.Of(s.FontSize(20), s.FontWeight(s.Bold)))
						ui.Text(uiT407).Style(muted12)
					})
					ui.Spacer()
					a.outlineButton(uiT421, a.refreshKeyVault)
					a.outlineButton(uiT272, func() { a.openKeyDialog() })
				})

				if len(items) > 0 {
					ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(12, 14),
						s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
						ui.Icon(iconKey).Style(iconStyle(14), s.TextColor(s.Palette.Success))
						ui.Text(fmt.Sprintf(uiT427, len(items))).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium)))
						ui.Spacer()
						ui.Text(uiT426).Style(listCellStyle(mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
					})
				}
				if msg := kv.err.Peek(); msg != "" {
					ui.Text(msg).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
				}

				if len(items) == 0 {
					ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(24), s.Width(s.Fill),
						s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
						ui.Icon(iconKey).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.TextMuted))
						ui.Text(uiT408).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium)))
						ui.Text(uiT409).Style(muted12)
					})
				} else {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						for _, item := range items {
							a.keyCard(item)
						}
					})
				}
			})
		})
	})
}

func (a *app) keyCard(item keyInventoryItem) {
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(14, 16), s.Gap(8), s.Radius(6), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8))).Children(func() {
			ui.Icon(iconKey).Style(iconStyle(14), s.NoShrink(true), s.TextColor(s.Palette.Success))
			ui.Text(item.Name).Style(listGrowCellStyle(1, 0, s.FontSize(13), s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text))).Tooltip(item.Name)
			if item.Local {
				ui.Badge(uiT413).Style(s.Of(s.FontSize(9), s.Padding(1, 6), s.TextColor(s.Palette.Success), s.NoShrink(true)))
			}
			if item.Encrypted {
				ui.Badge(uiT414).Style(s.Of(s.FontSize(9), s.Padding(1, 6), s.TextColor(s.Palette.Warning), s.NoShrink(true)))
			}
			if item.OpenPerm {
				ui.Text(uiT415).Style(listCellStyle(s.FontSize(10), s.TextColor(s.Palette.Warning), s.NoShrink(true)))
			}
		})
		keyPath := a.displayKeyPath(item.Path)
		ui.Text(keyPath).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono,
			s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(keyPath)
		if item.Fingerprint != "" {
			ui.Text(item.Fingerprint).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono,
				s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(item.PublicKey)
		}
		ui.Row().Style(listRowStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8))).Children(func() {
			if item.HostCount > 0 {
				ui.Text(fmt.Sprintf(uiT424, item.HostCount)).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
			}
			ui.Spacer()
			if item.Local {
				a.outlineButton(uiT422, func() { a.askDeleteKey(item.Path, item.Name) })
			}
		})
	})
}

func (a *app) displayKeyPath(path string) string {
	expanded := canonicalKeyPath(path)
	if dir := canonicalKeyPath(a.keyVault.dir); dir != "" && filepath.Dir(expanded) == dir {
		return filepath.Join(uiT426, filepath.Base(expanded))
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, expanded); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.Join("~", rel)
		}
	}
	return path
}
