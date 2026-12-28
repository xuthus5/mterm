package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/transfer"
)

type fileRemoteFS interface {
	transfer.RemoteFS
	Close() error
}

type remoteEntry struct {
	Name    string
	Dir     bool
	Size    int64
	Mode    fs.FileMode
	ModTime time.Time
	IsLnk   bool
	Owner   string
}

type remoteCrumb struct {
	Name string
	Path string
}

const (
	filePanelFontSize      float32 = 12
	filePanelSecondarySize float32 = 11
	filePanelMicroSize     float32 = 10
	filePanelColumnGap     float32 = 5
	filePanelSizeWidth     float32 = 58
	filePanelPermWidth     float32 = 70
	filePanelOwnerWidth    float32 = 58
	filePanelTimeWidth     float32 = 92
	filePanelListMinWidth  float32 = 560
	filePanelBorderWidth   float32 = 1
	filePanelIconWidth     float32 = 13
)

type filePanel struct {
	key           string
	open          bool
	view          string
	path          string
	pathEdit      *ui.Signal[string]
	entries       []remoteEntry
	selected      *ui.Signal[string]
	selection     map[string]bool
	selectionRev  *ui.Signal[int]
	anchor        string
	sortKey       string
	sortDown      bool
	err           string
	hidden        bool
	fs            fileRemoteFS
	dropOver      bool
	follow        bool
	followLast    string
	followPending *bool
	followCancel  func()
}

type fileTransfer struct {
	id           string
	panelKey     string
	panel        *filePanel
	name         string
	direction    transfer.Direction
	remote       string
	local        string
	spec         *fileTransferTaskSpec
	task         application.TransferTask
	state        transfer.State
	bytes        int64
	total        int64
	err          string
	notice       string
	cancel       context.CancelFunc
	retry        bool
	retryQueued  bool
	startedAt    time.Time
	startedBytes int64
	speed        int64
	eta          int64
	createdAt    time.Time
	endedAt      time.Time
}

type fileTransferPlan struct {
	direction  transfer.Direction
	panelKey   string
	localRoot  string
	tasks      []*fileTransferTaskSpec
	conflicts  []string
	rejections []string
	remoteDirs []string
	localDirs  []string
}

func (plan *fileTransferPlan) dispose() {
	if plan == nil {
		return
	}
	for _, spec := range plan.tasks {
		if spec == nil || spec.remote == nil {
			continue
		}
		_ = spec.remote.Dispose()
		spec.remote = nil
		spec.releaseRemote = nil
	}
}

type fileTransferTaskSpec struct {
	engine        application.TransferEngine
	request       application.TransferRequest
	remote        *application.LazyRemote
	releaseRemote func()
	localPath     string
	remotePath    string
	name          string
	overwrite     bool
	size          int64
}

type remoteChmoder interface {
	Chmod(path string, mode fs.FileMode) error
}

type remoteExclusiveCreator interface {
	CreateExclusive(path string) (io.WriteCloser, error)
}

func isNotExist(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || os.IsNotExist(err)
}

const filePanelFollowInterval = 500 * time.Millisecond

var runTransferOnMain = mygo.RunOnMain

func normalizeTerminalDirectory(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !path.IsAbs(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", false
	}
	return path.Clean(raw), true
}

// remoteBreadcrumbs returns clickable ancestors for a normalized remote
// path. Both absolute and relative paths are supported; "." is shown as
// the connection's initial directory.
func remoteBreadcrumbs(p string) []remoteCrumb {
	p = strings.TrimSpace(p)
	if p == "" {
		p = "."
	}
	clean := path.Clean(p)
	absolute := strings.HasPrefix(clean, "/")
	trimmed := strings.Trim(clean, "/")
	if trimmed == "" {
		return []remoteCrumb{{Name: "/", Path: "/"}}
	}
	parts := strings.Split(trimmed, "/")
	out := make([]remoteCrumb, 0, len(parts)+1)
	if absolute {
		out = append(out, remoteCrumb{Name: "/", Path: "/"})
	}
	current := "."
	if absolute {
		current = ""
	}
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if absolute {
			current = path.Join("/", current, part)
		} else {
			current = path.Join(current, part)
		}
		out = append(out, remoteCrumb{Name: part, Path: current})
	}
	if len(out) == 0 {
		return []remoteCrumb{{Name: ".", Path: "."}}
	}
	return out
}

func (a *app) currentFilePanel() *filePanel {
	_, key, ok := a.currentPane()
	if !ok {
		return nil
	}
	return a.filePanels[key]
}

func (a *app) ensureFilePanel(key string) *filePanel {
	p := a.filePanels[key]
	if p == nil {
		p = &filePanel{
			key:          key,
			view:         "files",
			path:         ".",
			pathEdit:     ui.NewSignal("."),
			selected:     ui.NewSignal(""),
			selection:    map[string]bool{},
			selectionRev: ui.NewSignal(0),
			sortKey:      "name",
		}
		a.filePanels[key] = p
	}
	if p.view == "" {
		p.view = "files"
	}
	if p.selection == nil {
		p.selection = map[string]bool{}
	}
	if p.selectionRev == nil {
		p.selectionRev = ui.NewSignal(0)
	}
	return p
}

func (a *app) touchFilePanel() {
	a.filePanelRev.Set(a.filePanelRev.Peek() + 1)
}

func (a *app) touchFileTransferProgress() {
	a.fileTransferRev.Set(a.fileTransferRev.Peek() + 1)
}

func (a *app) touchFileTransfers() {
	a.touchFileTransferProgress()
	a.fileTransferListRev.Set(a.fileTransferListRev.Peek() + 1)
}

func (a *app) touchFilePanelLayout() {
	a.filePanelOpenRev.Set(a.filePanelOpenRev.Peek() + 1)
}

func (a *app) effectiveFilePanelWidth() float32 {
	width := a.filePanelW.Get()
	if width < 280 {
		return 280
	}
	if width > 720 {
		return 720
	}
	return width
}

func (a *app) filePanelOpen() bool {
	p := a.currentFilePanel()
	return p != nil && p.open
}

func (a *app) filePanelOpenForKey(key string) bool {
	p := a.filePanels[key]
	return p != nil && p.open
}

// openSFTP toggles the docked file panel for the active pane. Opening it
// creates an SFTP subsystem on the pane's existing SSH client.
func (a *app) openSFTP() {
	_, key, ok := a.currentPane()
	if !ok {
		ui.Current().Toast(uiT338)
		return
	}
	a.openSFTPForPane(key)
}

func (a *app) openSFTPForTab() {
	if tab, ok := a.currentTab(); ok {
		if key := tab.activePane(); key != "" {
			a.openSFTPForPane(key)
			return
		}
	}
	a.openSFTP()
}

func (a *app) openSFTPForPane(key string) {
	if a.activeDockMode(key) == "files" {
		a.hideFilePanel(key)
		return
	}
	a.openFilesDock(key)
}

func (a *app) openFilesDock(key string) {
	a.pluginPauseDock(key)
	if a.services == nil || a.connections() == nil || !a.connections().HasTransport(key) {
		ui.Current().Toast(uiT179)
		return
	}
	p := a.ensureFilePanel(key)
	if p.fs == nil {
		packet := a.settings().Transfer.SFTPPacketKiB * 1024
		client, err := a.services.SFTP.Open(context.Background(), a.connections().Transport(key), packet)
		if err != nil {
			ui.Current().Toast(uiT193 + err.Error())
			return
		}
		p.fs = client
		p.path = "."
		if wd, wdErr := client.Getwd(); wdErr == nil && wd != "" {
			p.path = wd
		}
		p.pathEdit.Set(p.path)
		p.selected.Set("")
		p.err = ""
	}
	p.open = true
	p.key = key
	if !(p.follow && a.followFilePanelTerminalDirectory(p)) {
		a.refreshFilePanel(p)
	}
	a.sessionDockMode[key] = "files"
	a.touchFilePanelLayout()
}

func (a *app) hideFilePanel(key string) {
	if p := a.filePanels[key]; p != nil {
		p.open = false
	}
	if a.aiDockOpen[key] && a.aiAssistantEnabled() {
		a.sessionDockMode[key] = "ai"
	} else if a.tunnelDockOpen[key] {
		a.sessionDockMode[key] = "tunnel"
	} else if a.historyDockOpen[key] {
		a.sessionDockMode[key] = "history"
	} else {
		delete(a.sessionDockMode, key)
	}
	a.touchFilePanelLayout()
}

func (a *app) closeFilePanel(key string) {
	p := a.filePanels[key]
	if p == nil {
		return
	}
	a.stopFilePanelFollow(p)
	if a.fileDialogKey == key {
		a.closeFileDialog()
	}
	kept := a.fileTransfers[:0]
	for _, tr := range a.fileTransfers {
		if tr.panel != p && tr.panelKey != key {
			kept = append(kept, tr)
			continue
		}
		if tr.task != nil {
			tr.task.Cancel()
		}
		if tr.state == transfer.StatePending || !tr.endedAt.IsZero() {
			a.disposeTransferRemote(tr)
		}
		tr.panel = nil
		tr.panelKey = ""
		tr.cancel = nil
		tr.retryQueued = false
	}
	for i := len(kept); i < len(a.fileTransfers); i++ {
		a.fileTransfers[i] = nil
	}
	a.fileTransfers = kept
	if p.fs != nil {
		_ = p.fs.Close()
		p.fs = nil
	}
	delete(a.filePanels, key)
	delete(a.tunnelDockOpen, key)
	if a.aiDockOpen[key] && a.aiAssistantEnabled() {
		a.sessionDockMode[key] = "ai"
	} else if a.historyDockOpen[key] {
		a.sessionDockMode[key] = "history"
	} else {
		delete(a.sessionDockMode, key)
	}
	a.touchFilePanelLayout()
	a.scheduleFileTransfers()
}

// dropFilePanelPaths uploads files dropped on a docked panel. Native drag
// callbacks can arrive after a tab switch or close, so callers pass the key
// of the panel that received the drop instead of resolving it again.
func (a *app) dropFilePanelPaths(key string, paths []string) {
	panel := a.filePanels[key]
	if panel == nil || !panel.open || panel.fs == nil {
		return
	}
	panel.dropOver = false
	panel.view = "files"
	a.touchFilePanel()
	if len(paths) == 0 {
		return
	}
	a.uploadPathsToPanel(panel, paths)
}

func (a *app) closeAllFilePanels() {
	for key := range a.filePanels {
		a.closeFilePanel(key)
	}
	for key := range a.sessionDockMode {
		delete(a.sessionDockMode, key)
	}
	for key := range a.tunnelDockOpen {
		delete(a.tunnelDockOpen, key)
	}
	for key := range a.aiDockOpen {
		delete(a.aiDockOpen, key)
	}
	for key := range a.historyDockOpen {
		delete(a.historyDockOpen, key)
	}
}

func (a *app) closeFilePanelCurrent() {
	if _, key, ok := a.currentPane(); ok {
		a.hideFilePanel(key)
		return
	}
	a.touchFilePanelLayout()
}

func (a *app) syncFilePanelDirectory(panel *filePanel, raw string, notify bool) bool {
	if panel == nil || panel.fs == nil {
		return false
	}
	dir, ok := normalizeTerminalDirectory(raw)
	if !ok {
		if notify {
			if strings.TrimSpace(raw) == "" {
				ui.Current().Toast(uiT624)
			} else {
				ui.Current().Toast(fmt.Sprintf(uiT625, strings.TrimSpace(raw)))
			}
		}
		return false
	}
	if panel.path != dir {
		panel.path = dir
		panel.pathEdit.Set(dir)
		panel.clearSelection(a)
		a.refreshFilePanel(panel)
	} else if notify {
		a.refreshFilePanel(panel)
	}
	if panel.err != "" {
		if notify {
			ui.Current().Toast(fmt.Sprintf(uiT625, panel.err))
		}
		return false
	}
	if notify {
		ui.Current().Toast(fmt.Sprintf(uiT623, dir))
	}
	return true
}

func (a *app) syncFilePanelToTerminal(panel *filePanel) {
	if panel == nil || panel.fs == nil {
		return
	}
	var raw string
	if term := a.terminal(panel.key); term != nil {
		raw = term.Dir()
	}
	if dir, ok := normalizeTerminalDirectory(raw); ok && panel.follow {
		panel.followLast = dir
	}
	a.syncFilePanelDirectory(panel, raw, true)
}

func (a *app) followFilePanelTerminalDirectory(panel *filePanel) bool {
	if panel == nil || panel.fs == nil || !panel.open || !panel.follow {
		return false
	}
	term := a.terminal(panel.key)
	if term == nil {
		return false
	}
	dir, ok := normalizeTerminalDirectory(term.Dir())
	if !ok || dir == panel.followLast {
		return false
	}
	panel.followLast = dir
	return a.syncFilePanelDirectory(panel, dir, false)
}

func (a *app) scheduleFilePanelFollow(panel *filePanel) {
	if panel == nil || !panel.open || !panel.follow || panel.followPending != nil {
		return
	}
	done := false
	panel.followPending = &done
	panel.followCancel = ui.Current().After(filePanelFollowInterval, func() {
		if panel.followPending == &done {
			panel.followPending = nil
			panel.followCancel = nil
		}
		if a.filePanels[panel.key] != panel || !panel.open || !panel.follow {
			return
		}
		a.followFilePanelTerminalDirectory(panel)
		a.scheduleFilePanelFollow(panel)
	})
}

func (a *app) stopFilePanelFollow(panel *filePanel) {
	if panel == nil {
		return
	}
	panel.followPending = nil
	if panel.followCancel != nil {
		panel.followCancel()
		panel.followCancel = nil
	}
}

func (a *app) toggleFilePanelFollow(panel *filePanel) {
	if panel == nil || panel.fs == nil {
		return
	}
	panel.follow = !panel.follow
	if panel.follow {
		panel.followLast = ""
		a.followFilePanelTerminalDirectory(panel)
	} else {
		a.stopFilePanelFollow(panel)
	}
	a.touchFilePanel()
}

func (a *app) terminalDirectoryChanged(key, dir string) {
	runTransferOnMain(func() {
		a.applyTerminalDirectory(key, dir)
	})
}

func (a *app) applyTerminalDirectory(key, dir string) {
	panel := a.filePanels[key]
	if panel == nil || panel.fs == nil || !panel.open || !panel.follow {
		return
	}
	target, ok := normalizeTerminalDirectory(dir)
	if !ok || target == panel.followLast {
		return
	}
	panel.followLast = target
	a.syncFilePanelDirectory(panel, target, false)
}

func (a *app) refreshSFTP() {
	if p := a.currentFilePanel(); p != nil {
		a.refreshFilePanel(p)
	}
}

func (a *app) remoteOwner(info fs.FileInfo) string {
	if a == nil || a.services == nil || a.services.SFTP == nil {
		return ""
	}
	return a.services.SFTP.Owner(info)
}

func (a *app) refreshFilePanel(p *filePanel) {
	if p == nil || p.fs == nil {
		if p != nil {
			p.entries = nil
		}
		a.touchFilePanel()
		return
	}
	dir := p.path
	infos, err := p.fs.ReadDir(dir)
	if err != nil {
		p.err = err.Error()
		p.entries = nil
		a.touchFilePanel()
		return
	}
	list := make([]remoteEntry, 0, len(infos))
	for _, e := range infos {
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		mode := info.Mode()
		list = append(list, remoteEntry{
			Name: e.Name(), Dir: e.IsDir(), Size: info.Size(),
			Mode: mode, ModTime: info.ModTime(),
			IsLnk: mode&fs.ModeSymlink != 0,
			Owner: a.remoteOwner(info),
		})
	}
	list = filterAndSortRemoteEntries(list, p.hidden, p.sortKey)
	if p.sortDown {
		reverseRemoteGroups(list)
	}
	p.entries = list
	p.pruneSelection()
	p.err = ""
	a.touchFilePanel()
}

func reverseRemoteGroups(list []remoteEntry) {
	split := 0
	for split < len(list) && list[split].Dir {
		split++
	}
	reverseEntries := func(part []remoteEntry) {
		for i, j := 0, len(part)-1; i < j; i, j = i+1, j-1 {
			part[i], part[j] = part[j], part[i]
		}
	}
	reverseEntries(list[:split])
	reverseEntries(list[split:])
}

func filterAndSortRemoteEntries(list []remoteEntry, showHidden bool, sortKey string) []remoteEntry {
	if !showHidden {
		kept := list[:0]
		for _, e := range list {
			if !strings.HasPrefix(e.Name, ".") {
				kept = append(kept, e)
			}
		}
		list = kept
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Dir != list[j].Dir {
			return list[i].Dir
		}
		switch sortKey {
		case "size":
			return list[i].Size > list[j].Size
		case "time":
			if !list[i].ModTime.Equal(list[j].ModTime) {
				return list[i].ModTime.After(list[j].ModTime)
			}
			return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
		default:
			return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
		}
	})
	return list
}

func (a *app) sftpOpenPath(p string) {
	panel := a.currentFilePanel()
	if panel == nil {
		return
	}
	p = strings.TrimSpace(p)
	if p == "" {
		panel.err = uiT529
		a.touchFilePanel()
		return
	}
	panel.path = path.Clean(p)
	panel.pathEdit.Set(panel.path)
	panel.clearSelection(a)
	a.refreshFilePanel(panel)
}

func (a *app) sftpEnter(name string) {
	panel := a.currentFilePanel()
	if panel == nil || name == "" {
		return
	}
	panel.path = path.Join(panel.path, name)
	panel.pathEdit.Set(panel.path)
	panel.clearSelection(a)
	a.refreshFilePanel(panel)
}

func (a *app) sftpUp() {
	panel := a.currentFilePanel()
	if panel == nil {
		return
	}
	panel.path = path.Dir(panel.path)
	panel.pathEdit.Set(panel.path)
	panel.clearSelection(a)
	a.refreshFilePanel(panel)
}

func remoteHasParent(p string) bool {
	clean := path.Clean(strings.TrimSpace(p))
	return clean != path.Dir(clean)
}

func filePanelDisplayEntries(panel *filePanel) []remoteEntry {
	if panel == nil {
		return nil
	}
	if !remoteHasParent(panel.path) {
		return panel.entries
	}
	entries := make([]remoteEntry, 0, len(panel.entries)+1)
	entries = append(entries, remoteEntry{Name: "..", Dir: true})
	return append(entries, panel.entries...)
}

func (p *filePanel) selectedNames() []string {
	if p == nil {
		return nil
	}
	out := make([]string, 0, len(p.selection))
	for _, entry := range p.entries {
		if p.selection[entry.Name] {
			out = append(out, entry.Name)
		}
	}
	if len(out) == 0 {
		if name := p.selected.Peek(); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func (p *filePanel) pruneSelection() {
	if p == nil {
		return
	}
	valid := make(map[string]bool, len(p.entries))
	for _, entry := range p.entries {
		valid[entry.Name] = true
	}
	changed := false
	for name := range p.selection {
		if !valid[name] {
			delete(p.selection, name)
			changed = true
		}
	}
	if name := p.selected.Peek(); name != "" && !valid[name] {
		p.selected.Set("")
		changed = true
	}
	if changed && p.selectionRev != nil {
		p.selectionRev.Set(p.selectionRev.Peek() + 1)
	}
}

func (p *filePanel) clearSelection(a *app) {
	if p == nil {
		return
	}
	p.selection = map[string]bool{}
	p.anchor = ""
	p.selected.Set("")
	if p.selectionRev != nil {
		p.selectionRev.Set(p.selectionRev.Peek() + 1)
	}
}

func (a *app) selectFileEntry(panel *filePanel, name string, mods ui.Modifiers) {
	if panel == nil || name == "" {
		return
	}
	if mods&ui.Shift != 0 && panel.anchor != "" {
		start, end := -1, -1
		for i, entry := range panel.entries {
			if entry.Name == panel.anchor {
				start = i
			}
			if entry.Name == name {
				end = i
			}
		}
		if start >= 0 && end >= 0 {
			if start > end {
				start, end = end, start
			}
			panel.selection = map[string]bool{}
			for i := start; i <= end; i++ {
				panel.selection[panel.entries[i].Name] = true
			}
			panel.selected.Set(name)
			panel.selectionRev.Set(panel.selectionRev.Peek() + 1)
			return
		}
	}
	if mods&ui.Cmd != 0 {
		if panel.selection[name] {
			delete(panel.selection, name)
		} else {
			panel.selection[name] = true
		}
		panel.anchor = name
		if panel.selection[name] {
			panel.selected.Set(name)
		} else if panel.selected.Peek() == name {
			next := ""
			for _, entry := range panel.entries {
				if panel.selection[entry.Name] {
					next = entry.Name
					break
				}
			}
			panel.selected.Set(next)
		}
		panel.selectionRev.Set(panel.selectionRev.Peek() + 1)
		return
	}
	panel.selection = map[string]bool{name: true}
	panel.anchor = name
	panel.selected.Set(name)
	panel.selectionRev.Set(panel.selectionRev.Peek() + 1)
}

func (p *filePanel) selectionCount() int {
	if p == nil {
		return 0
	}
	return len(p.selection)
}

func (p *filePanel) selectedCountReactive() int {
	if p == nil {
		return 0
	}
	if p.selectionRev != nil {
		p.selectionRev.Get()
	}
	if p.selected != nil {
		p.selected.Get()
	}
	return len(p.selectedNames())
}

func (a *app) openFileDialog(mode, initial string) {
	panel := a.currentFilePanel()
	if panel == nil {
		return
	}
	if a.fileDialogPlan != nil {
		a.fileDialogPlan.dispose()
		a.fileDialogPlan = nil
	}
	a.fileDialogMode = mode
	a.fileDialogKey = panel.key
	a.fileDialogTarget = initial
	a.fileDialogPlan = nil
	if mode == "delete" {
		if len(a.fileDialogTargets) == 0 {
			a.fileDialogTargets = []string{initial}
		}
	} else {
		a.fileDialogTargets = nil
	}
	if mode == "rename" || mode == "delete" {
		a.fileDialogTarget = initial
	}
	if mode == "properties" {
		a.fileDialogTarget = initial
		for _, entry := range panel.entries {
			if entry.Name == initial {
				a.fileDialogName.Set(fmt.Sprintf("%04o", entry.Mode.Perm()))
				break
			}
		}
	} else {
		a.fileDialogName.Set(initial)
	}
	a.fileDialogErr.Set("")
	a.fileDialogOpen.Set(true)
}

func (a *app) closeFileDialog() {
	if a.fileDialogPlan != nil {
		a.fileDialogPlan.dispose()
		a.fileDialogPlan = nil
	}
	a.fileDialogOpen.Set(false)
	a.fileDialogErr.Set("")
	a.fileDialogTarget = ""
	a.fileDialogTargets = nil
}

func validRemoteName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\") &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

func (a *app) submitFileDialog() {
	panel := a.filePanels[a.fileDialogKey]
	if panel == nil || panel.fs == nil {
		a.closeFileDialog()
		return
	}
	if a.fileDialogMode == "properties" {
		a.submitFileProperties(panel)
		return
	}
	name := strings.TrimSpace(a.fileDialogName.Peek())
	if !validRemoteName(name) {
		a.fileDialogErr.Set(uiT223)
		return
	}
	base := panel.path
	switch a.fileDialogMode {
	case "mkdir":
		if err := panel.fs.Mkdir(path.Join(base, name), 0o755); err != nil {
			a.fileDialogErr.Set(err.Error())
			return
		}
	case "create":
		remotePath := path.Join(base, name)
		var f io.WriteCloser
		var err error
		if creator, ok := panel.fs.(remoteExclusiveCreator); ok {
			f, err = creator.CreateExclusive(remotePath)
		} else {
			if _, lerr := panel.fs.Lstat(remotePath); lerr == nil {
				a.fileDialogErr.Set(uiT530)
				return
			} else if !isNotExist(lerr) {
				a.fileDialogErr.Set(lerr.Error())
				return
			}
			f, err = panel.fs.Create(remotePath)
		}
		if err != nil {
			a.fileDialogErr.Set(err.Error())
			return
		}
		_ = f.Close()
	case "rename":
		old := a.fileDialogTarget
		if old == "" {
			a.fileDialogErr.Set(uiT343)
			return
		}
		if old != name {
			if _, err := panel.fs.Lstat(path.Join(base, name)); err == nil {
				a.fileDialogErr.Set(uiT530)
				return
			}
			if err := panel.fs.Rename(path.Join(base, old), path.Join(base, name)); err != nil {
				a.fileDialogErr.Set(err.Error())
				return
			}
		}
		panel.selection = map[string]bool{name: true}
		panel.anchor = name
		panel.selected.Set(name)
	}
	panel.err = ""
	a.closeFileDialog()
	a.refreshFilePanel(panel)
}

func (a *app) submitFileProperties(panel *filePanel) {
	if panel == nil || panel.fs == nil || a.fileDialogTarget == "" {
		a.fileDialogErr.Set(uiT594)
		return
	}
	raw := strings.TrimSpace(a.fileDialogName.Peek())
	if raw == "" || len(raw) > 4 {
		a.fileDialogErr.Set(uiT550)
		return
	}
	value, err := strconv.ParseUint(raw, 8, 32)
	if err != nil || value > 0o7777 {
		a.fileDialogErr.Set(uiT550)
		return
	}
	chmoder, ok := panel.fs.(remoteChmoder)
	if !ok {
		a.fileDialogErr.Set(uiT551)
		return
	}
	entry, found := findRemoteEntry(panel.entries, a.fileDialogTarget)
	if !found {
		a.fileDialogErr.Set(uiT594)
		return
	}
	if entry.IsLnk {
		a.fileDialogErr.Set(fmt.Sprintf(uiT610, entry.Name))
		return
	}
	if err := chmoder.Chmod(path.Join(panel.path, entry.Name), fs.FileMode(value)); err != nil {
		a.fileDialogErr.Set(err.Error())
		return
	}
	panel.err = ""
	a.closeFileDialog()
	a.refreshFilePanel(panel)
}

func (a *app) requestSftpDelete(name string) {
	panel := a.currentFilePanel()
	if panel == nil || panel.fs == nil || name == "" {
		return
	}
	panel.selection = map[string]bool{name: true}
	panel.anchor = name
	panel.selected.Set(name)
	a.fileDialogTargets = []string{name}
	a.openFileDialog("delete", name)
}

func (a *app) requestSelectedSftpDelete() {
	panel := a.currentFilePanel()
	if panel == nil || panel.fs == nil {
		return
	}
	names := panel.selectedNames()
	if len(names) == 0 {
		ui.Current().Toast(uiT527)
		return
	}
	a.fileDialogTargets = names
	a.openFileDialog("delete", names[0])
}

func (a *app) confirmSftpDelete() {
	panel := a.filePanels[a.fileDialogKey]
	if panel == nil || panel.fs == nil {
		a.closeFileDialog()
		return
	}
	names := append([]string(nil), a.fileDialogTargets...)
	if len(names) == 0 && a.fileDialogTarget != "" {
		names = []string{a.fileDialogTarget}
	}
	if len(names) == 0 {
		a.closeFileDialog()
		return
	}
	if a.services == nil || a.services.Transfer == nil {
		a.fileDialogErr.Set(uiT218)
		return
	}
	eng, err := a.services.Transfer.NewEngine(a.sftpLocalRoot(), panel.fs)
	if err != nil {
		a.fileDialogErr.Set(err.Error())
		return
	}
	for _, name := range names {
		recursive := false
		for _, e := range panel.entries {
			if e.Name == name {
				recursive = e.Dir
				break
			}
		}
		if err := eng.Delete(context.Background(), path.Join(panel.path, name), recursive); err != nil {
			a.fileDialogErr.Set(err.Error())
			return
		}
		delete(panel.selection, name)
	}
	panel.selected.Set("")
	panel.anchor = ""
	a.closeFileDialog()
	a.refreshFilePanel(panel)
}

func findRemoteEntry(entries []remoteEntry, name string) (remoteEntry, bool) {
	for _, entry := range entries {
		if entry.Name == name {
			return entry, true
		}
	}
	return remoteEntry{}, false
}

func (a *app) sftpLocalRoot() string {
	if a.sftpLocalDir != "" {
		return a.sftpLocalDir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	dir := filepath.Join(home, "Downloads")
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir
	}
	return home
}

func (a *app) sftpDownload(name string) {
	panel := a.currentFilePanel()
	if panel == nil || panel.fs == nil || name == "" {
		return
	}
	a.sftpDownloadNames(panel, []string{name})
}

func (a *app) sftpDownloadNames(panel *filePanel, names []string) {
	a.sftpDownloadNamesTo(panel, names, a.sftpLocalRoot())
}

func (a *app) sftpDownloadNamesTo(panel *filePanel, names []string, root string) {
	if panel == nil || panel.fs == nil || len(names) == 0 {
		return
	}
	root = strings.TrimSpace(root)
	if root == "" {
		root = a.sftpLocalRoot()
	}
	plan, err := a.planSFTPDownloadTo(panel, names, root)
	if err != nil {
		if plan != nil {
			plan.dispose()
		}
		panel.err = fmt.Sprintf(uiT632, err.Error())
		a.touchFilePanel()
		return
	}
	a.showOrExecuteSFTPPlan(panel, plan)
}

func (a *app) downloadNamesToDialog(panel *filePanel, names []string) {
	if panel == nil || panel.fs == nil || len(names) == 0 {
		ui.Current().Toast(uiT527)
		return
	}
	targets := append([]string(nil), names...)
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       uiT620,
		DefaultPath: a.sftpLocalRoot(),
		Directory:   true,
	})
	if err != nil {
		ui.Current().Toast(fmt.Sprintf(uiT632, err.Error()))
		return
	}
	if len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
		return
	}
	a.sftpDownloadNamesTo(panel, targets, paths[0])
}

func (a *app) showOrExecuteSFTPPlan(panel *filePanel, plan *fileTransferPlan) {
	if plan == nil {
		return
	}
	if panel == nil || panel.fs == nil {
		plan.dispose()
		return
	}
	if len(plan.rejections) > 0 && len(plan.tasks) == 0 {
		msg := plan.rejections[0]
		if plan.direction == transfer.Download {
			msg = fmt.Sprintf(uiT632, msg)
		}
		plan.dispose()
		panel.err = msg
		a.touchFilePanel()
		return
	}
	if len(plan.conflicts) > 0 {
		if a.fileDialogPlan != nil {
			a.fileDialogPlan.dispose()
		}
		a.fileDialogTargets = append([]string(nil), plan.conflicts...)
		a.fileDialogMode = "overwrite"
		a.fileDialogKey = panel.key
		a.fileDialogPlan = plan
		a.fileDialogErr.Set("")
		a.fileDialogOpen.Set(true)
		return
	}
	a.executeSFTPPlan(panel, plan)
}

func (a *app) sftpUpload(localPath string) {
	panel := a.currentFilePanel()
	if panel == nil || panel.fs == nil || localPath == "" {
		return
	}
	a.sftpUploadPaths([]string{localPath})
}

func (a *app) uploadFilesDialog() {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: uiT031, Multiple: true})
	if err != nil || len(paths) == 0 {
		return
	}
	a.sftpUploadPaths(paths)
}

func (a *app) uploadFolderDialog() {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:     uiT618,
		Directory: true,
		Multiple:  true,
	})
	if err != nil || len(paths) == 0 {
		return
	}
	a.sftpUploadPaths(paths)
}

func (a *app) sftpUploadPaths(paths []string) {
	panel := a.currentFilePanel()
	if panel == nil || panel.fs == nil || len(paths) == 0 {
		return
	}
	a.uploadPathsToPanel(panel, paths)
}

func (a *app) uploadPathsToPanel(panel *filePanel, paths []string) {
	if panel == nil || panel.fs == nil || len(paths) == 0 {
		return
	}
	plan, err := a.planSFTPUpload(panel, paths)
	if err != nil {
		if plan != nil {
			plan.dispose()
		}
		panel.err = err.Error()
		a.touchFilePanel()
		return
	}
	a.showOrExecuteSFTPPlan(panel, plan)
}

func (a *app) planSFTPUpload(panel *filePanel, paths []string) (*fileTransferPlan, error) {
	plan := &fileTransferPlan{direction: transfer.Upload, panelKey: panel.key}
	snapshot, err := a.newTransferPlanSnapshot(panel)
	if err != nil {
		return nil, err
	}
	for _, input := range paths {
		localPath := strings.TrimSpace(input)
		if localPath == "" {
			continue
		}
		info, err := os.Lstat(localPath)
		if err != nil {
			plan.rejections = append(plan.rejections, err.Error())
			continue
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			plan.rejections = append(plan.rejections, fmt.Sprintf(uiT609, filepath.Base(localPath)))
			continue
		}
		remoteRoot := path.Join(panel.path, filepath.Base(localPath))
		if info.IsDir() {
			if err := a.collectUploadPlan(plan, panel, snapshot, localPath, remoteRoot); err != nil {
				plan.rejections = append(plan.rejections, err.Error())
			}
			continue
		}
		if !info.Mode().IsRegular() {
			plan.rejections = append(plan.rejections, fmt.Sprintf(uiT554, filepath.Base(localPath)))
			continue
		}
		spec, conflict, rejection, err := a.newUploadSpecWithSnapshot(panel, snapshot, localPath, remoteRoot, info.Size())
		if err != nil {
			plan.rejections = append(plan.rejections, err.Error())
			continue
		}
		if rejection != "" {
			plan.rejections = append(plan.rejections, rejection)
			continue
		}
		if conflict {
			spec.overwrite = true
			plan.conflicts = append(plan.conflicts, remoteRoot)
		}
		plan.tasks = append(plan.tasks, spec)
	}
	if len(plan.tasks) == 0 && len(plan.rejections) > 0 {
		return plan, errors.New(plan.rejections[0])
	}
	return plan, nil
}

func (a *app) collectUploadPlan(plan *fileTransferPlan, panel *filePanel, snapshot *application.TransferPlanSnapshot, localRoot, remoteRoot string) error {
	if info, err := panel.fs.Lstat(remoteRoot); err == nil {
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			plan.rejections = append(plan.rejections, fmt.Sprintf(uiT553, remoteRoot))
			return nil
		}
	} else if !isNotExist(err) {
		return err
	} else {
		plan.remoteDirs = append(plan.remoteDirs, remoteRoot)
	}
	var walk func(string, string) error
	walk = func(localDir, remoteDir string) error {
		entries, err := os.ReadDir(localDir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !validRemoteName(name) {
				return fmt.Errorf("%w: %q", transfer.ErrInvalidPath, name)
			}
			localPath := filepath.Join(localDir, name)
			remotePath := path.Join(remoteDir, name)
			info, err := os.Lstat(localPath)
			if err != nil {
				return err
			}
			if info.Mode()&fs.ModeSymlink != 0 {
				plan.rejections = append(plan.rejections, fmt.Sprintf(uiT609, name))
				continue
			}
			if info.IsDir() {
				if remoteInfo, err := panel.fs.Lstat(remotePath); err == nil {
					if !remoteInfo.IsDir() || remoteInfo.Mode()&fs.ModeSymlink != 0 {
						plan.rejections = append(plan.rejections, fmt.Sprintf(uiT553, remotePath))
						continue
					}
				} else if !isNotExist(err) {
					return err
				} else {
					plan.remoteDirs = append(plan.remoteDirs, remotePath)
				}
				if err := walk(localPath, remotePath); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			spec, conflict, rejection, err := a.newUploadSpecWithSnapshot(panel, snapshot, localPath, remotePath, info.Size())
			if err != nil {
				return err
			}
			if rejection != "" {
				plan.rejections = append(plan.rejections, rejection)
				continue
			}
			if conflict {
				spec.overwrite = true
				plan.conflicts = append(plan.conflicts, remotePath)
			}
			plan.tasks = append(plan.tasks, spec)
		}
		return nil
	}
	return walk(localRoot, remoteRoot)
}

func (a *app) newUploadSpec(panel *filePanel, localPath, remotePath string, size int64) (*fileTransferTaskSpec, bool, string, error) {
	snapshot, err := a.newTransferPlanSnapshot(panel)
	if err != nil {
		return nil, false, "", err
	}
	return a.newUploadSpecWithSnapshot(panel, snapshot, localPath, remotePath, size)
}

func (a *app) newUploadSpecWithSnapshot(panel *filePanel, snapshot *application.TransferPlanSnapshot, localPath, remotePath string, size int64) (*fileTransferTaskSpec, bool, string, error) {
	conflict := false
	if info, err := panel.fs.Lstat(remotePath); err == nil {
		if info.IsDir() {
			return nil, false, fmt.Sprintf(uiT553, remotePath), nil
		}
		conflict = true
	} else if !isNotExist(err) {
		return nil, false, "", err
	}
	s := snapshot.Settings
	opts := snapshot.Options
	remote := snapshot.NewRemote()
	var engineRemote transfer.RemoteFS = panel.fs
	if remote != nil {
		engineRemote = remote
	}
	eng, err := a.services.Transfer.NewEngine(filepath.Dir(localPath), engineRemote)
	if err != nil {
		if remote != nil {
			_ = remote.Dispose()
		}
		return nil, false, "", err
	}
	spec := &fileTransferTaskSpec{
		engine: eng,
		request: application.TransferRequest{Direction: transfer.Upload,
			LocalPath: filepath.Base(localPath), RemotePath: remotePath,
			MaxRetries: s.Transfer.MaxRetries,
			RetryDelay: time.Duration(s.Transfer.RetryBaseSecs) * time.Second,
			Options:    opts},
		remote:    remote,
		localPath: localPath, remotePath: remotePath, name: filepath.Base(localPath), size: size,
	}
	if remote != nil {
		spec.releaseRemote = func() { _ = remote.Close() }
	}
	return spec, conflict, "", nil
}

func (a *app) planSFTPDownload(panel *filePanel, names []string) (*fileTransferPlan, error) {
	return a.planSFTPDownloadTo(panel, names, a.sftpLocalRoot())
}

func (a *app) planSFTPDownloadTo(panel *filePanel, names []string, root string) (*fileTransferPlan, error) {
	plan := &fileTransferPlan{direction: transfer.Download, panelKey: panel.key, localRoot: root}
	handedOff := false
	defer func() {
		if !handedOff {
			plan.dispose()
		}
	}()
	snapshot, err := a.newTransferPlanSnapshot(panel)
	if err != nil {
		return nil, err
	}
	eng, err := a.services.Transfer.NewEngine(root, panel.fs)
	if err != nil {
		return nil, err
	}
	var walk func(remoteDir, localRel string) error
	walk = func(remoteDir, localRel string) error {
		entries, err := panel.fs.ReadDir(remoteDir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !validRemoteName(name) {
				return fmt.Errorf("%w: %q", transfer.ErrInvalidPath, name)
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			remotePath := path.Join(remoteDir, name)
			rel := filepath.Join(localRel, name)
			if info.Mode()&fs.ModeSymlink != 0 {
				plan.rejections = append(plan.rejections, fmt.Sprintf(uiT610, remotePath))
				continue
			}
			if info.IsDir() {
				plan.localDirs = append(plan.localDirs, rel)
				if err := walk(remotePath, rel); err != nil {
					return err
				}
				continue
			}
			spec, conflict, rejection, err := a.newDownloadSpecWithSnapshot(panel, snapshot, eng, rel, remotePath, info.Size())
			if err != nil {
				return err
			}
			if rejection != "" {
				plan.rejections = append(plan.rejections, rejection)
				continue
			}
			if conflict {
				spec.overwrite = true
				plan.conflicts = append(plan.conflicts, filepath.Join(root, rel))
			}
			plan.tasks = append(plan.tasks, spec)
		}
		return nil
	}
	for _, name := range names {
		if !validRemoteName(name) {
			plan.rejections = append(plan.rejections, fmt.Errorf("%w: %q", transfer.ErrInvalidPath, name).Error())
			continue
		}
		info, err := panel.fs.Lstat(path.Join(panel.path, name))
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			plan.rejections = append(plan.rejections, fmt.Sprintf(uiT610, name))
			continue
		}
		if info.IsDir() {
			plan.localDirs = append(plan.localDirs, name)
			if err := walk(path.Join(panel.path, name), name); err != nil {
				return nil, err
			}
			continue
		}
		spec, conflict, rejection, err := a.newDownloadSpecWithSnapshot(panel, snapshot, eng, name, path.Join(panel.path, name), info.Size())
		if err != nil {
			return nil, err
		}
		if rejection != "" {
			plan.rejections = append(plan.rejections, rejection)
			continue
		}
		if conflict {
			spec.overwrite = true
			plan.conflicts = append(plan.conflicts, filepath.Join(root, name))
		}
		plan.tasks = append(plan.tasks, spec)
	}
	if len(plan.tasks) == 0 && len(plan.rejections) > 0 {
		handedOff = true
		return plan, errors.New(plan.rejections[0])
	}
	handedOff = true
	return plan, nil
}

func (a *app) newDownloadSpec(panel *filePanel, eng application.TransferEngine, localRel, remotePath string, size int64) (*fileTransferTaskSpec, bool, string, error) {
	snapshot, err := a.newTransferPlanSnapshot(panel)
	if err != nil {
		return nil, false, "", err
	}
	return a.newDownloadSpecWithSnapshot(panel, snapshot, eng, localRel, remotePath, size)
}

func (a *app) newDownloadSpecWithSnapshot(panel *filePanel, snapshot *application.TransferPlanSnapshot, eng application.TransferEngine, localRel, remotePath string, size int64) (*fileTransferTaskSpec, bool, string, error) {
	localPath, err := eng.LocalPath(localRel)
	if err != nil {
		return nil, false, "", err
	}
	conflict := false
	if info, err := os.Lstat(localPath); err == nil {
		if info.IsDir() {
			return nil, false, fmt.Sprintf(uiT553, localPath), nil
		}
		conflict = true
	} else if !os.IsNotExist(err) {
		return nil, false, "", err
	}
	if panel == nil || panel.fs == nil {
		return nil, false, uiT179, nil
	}
	s := snapshot.Settings
	opts := snapshot.Options
	remote := snapshot.NewRemote()
	var engineRemote transfer.RemoteFS = panel.fs
	if remote != nil {
		engineRemote = remote
	}
	taskEngine, err := a.services.Transfer.NewEngine(eng.Root(), engineRemote)
	if err != nil {
		if remote != nil {
			_ = remote.Dispose()
		}
		return nil, false, "", err
	}
	spec := &fileTransferTaskSpec{
		engine: taskEngine,
		request: application.TransferRequest{Direction: transfer.Download,
			LocalPath: localRel, RemotePath: remotePath,
			MaxRetries: s.Transfer.MaxRetries,
			RetryDelay: time.Duration(s.Transfer.RetryBaseSecs) * time.Second,
			Options:    opts},
		remote:    remote,
		localPath: localPath, remotePath: remotePath, name: path.Base(remotePath), size: size,
	}
	if remote != nil {
		spec.releaseRemote = func() { _ = remote.Close() }
	}
	return spec, conflict, "", nil
}

func (a *app) confirmSFTPOverwrite() {
	plan := a.fileDialogPlan
	if plan == nil {
		a.closeFileDialog()
		return
	}
	panel := a.filePanels[plan.panelKey]
	if panel == nil || panel.fs == nil {
		a.closeFileDialog()
		return
	}
	a.fileDialogPlan = nil
	a.closeFileDialog()
	a.executeSFTPPlan(panel, plan)
}

func (a *app) executeSFTPPlan(panel *filePanel, plan *fileTransferPlan) {
	if plan == nil {
		return
	}
	if panel == nil || panel.fs == nil {
		plan.dispose()
		return
	}
	for _, dir := range plan.remoteDirs {
		if info, err := panel.fs.Lstat(dir); err == nil {
			if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
				plan.dispose()
				panel.err = fmt.Sprintf(uiT553, dir)
				a.touchFilePanel()
				return
			}
			continue
		} else if !isNotExist(err) {
			plan.dispose()
			panel.err = fmt.Sprintf(uiT574, dir) + ": " + err.Error()
			a.touchFilePanel()
			return
		}
		if err := panel.fs.Mkdir(dir, 0o755); err != nil {
			plan.dispose()
			panel.err = fmt.Sprintf(uiT574, dir) + ": " + err.Error()
			a.touchFilePanel()
			return
		}
	}
	if len(plan.localDirs) > 0 {
		root := plan.localRoot
		if root == "" {
			root = a.sftpLocalRoot()
		}
		localEngine, err := a.services.Transfer.NewEngine(root, panel.fs)
		if err != nil {
			plan.dispose()
			panel.err = err.Error()
			a.touchFilePanel()
			return
		}
		for _, dir := range plan.localDirs {
			localPath, err := localEngine.LocalPath(dir)
			if err != nil {
				plan.dispose()
				panel.err = fmt.Sprintf(uiT611, dir) + ": " + err.Error()
				a.touchFilePanel()
				return
			}
			if err := os.MkdirAll(localPath, 0o700); err != nil {
				plan.dispose()
				panel.err = fmt.Sprintf(uiT611, dir) + ": " + err.Error()
				a.touchFilePanel()
				return
			}
		}
	}
	for _, spec := range plan.tasks {
		tr := a.newFileTransfer(panel, spec)
		if tr != nil {
			a.enqueueFileTransfer(tr)
		}
	}
	if len(plan.tasks) > 0 {
		panel.view = "files"
	}
	if len(plan.rejections) > 0 {
		panel.err = plan.rejections[0]
	}
	a.touchFilePanel()
}

func (a *app) newFileTransfer(panel *filePanel, spec *fileTransferTaskSpec) *fileTransfer {
	if panel == nil || spec == nil {
		return nil
	}
	a.fileTransferSeq++
	id := fmt.Sprintf("sftp-%d", a.fileTransferSeq)
	tr := &fileTransfer{id: id, panelKey: panel.key, panel: panel, name: spec.name,
		direction: spec.request.Direction, remote: spec.remotePath, local: spec.localPath,
		spec: spec, state: transfer.StatePending, createdAt: time.Now()}
	spec.request.ID = id
	spec.request.Overwrite = spec.overwrite
	a.fileTransfers = append(a.fileTransfers, tr)
	return tr
}

func (a *app) enqueueFileTransfer(tr *fileTransfer) {
	if tr == nil || tr.spec == nil {
		return
	}
	if tr.panel == nil || a.filePanels[tr.panel.key] != tr.panel || tr.panel.fs == nil {
		tr.state = transfer.StateFailed
		tr.err = uiT179
		tr.endedAt = time.Now()
		a.disposeTransferRemote(tr)
		a.touchFileTransfers()
		return
	}
	wrapper := &transferProgressWrap{a: a, tr: tr}
	tr.spec.request.OnProgress = wrapper.report
	if tr.spec.remote != nil {
		tr.spec.request.OnCompatibilityFallback = tr.spec.remote.ForceCompatible
	}
	task, err := tr.spec.engine.NewTask(tr.spec.request)
	if err != nil {
		tr.state = transfer.StateFailed
		tr.err = err.Error()
		tr.endedAt = time.Now()
		a.disposeTransferRemote(tr)
		a.touchFileTransfers()
		return
	}
	tr.task = task
	tr.state = transfer.StatePending
	a.touchFileTransfers()
	a.scheduleFileTransfers()
}

type transferProgressWrap struct {
	a    *app
	tr   *fileTransfer
	last time.Time
}

func (w *transferProgressWrap) report(progress transfer.Progress) {
	if w == nil || w.a == nil || w.tr == nil {
		return
	}
	now := time.Now()
	if progress.Total > 0 && progress.Bytes < progress.Total && now.Sub(w.last) < 100*time.Millisecond {
		return
	}
	w.last = now
	runTransferOnMain(func() {
		w.tr.bytes = progress.Bytes
		w.tr.total = progress.Total
		if w.tr.startedAt.IsZero() {
			w.tr.startedAt = now
		}
		transferred := w.tr.bytes - w.tr.startedBytes
		remainingTotal := w.tr.total
		if remainingTotal > 0 {
			remainingTotal -= w.tr.startedBytes
		}
		w.tr.speed, w.tr.eta = transferMetrics(transferred, remainingTotal, w.tr.startedAt, now)
		w.a.touchFileTransferProgress()
	})
}

func (a *app) releaseTransferRemote(tr *fileTransfer) {
	if tr == nil || tr.spec == nil || tr.spec.releaseRemote == nil {
		return
	}
	tr.spec.releaseRemote()
}

func (a *app) disposeTransferRemote(tr *fileTransfer) {
	if tr == nil || tr.spec == nil || tr.spec.remote == nil {
		return
	}
	_ = tr.spec.remote.Dispose()
}

func (a *app) startFileTransfer(tr *fileTransfer) {
	if tr == nil || tr.task == nil {
		return
	}
	if tr.panel == nil || a.filePanels[tr.panel.key] != tr.panel || tr.panel.fs == nil {
		tr.state = transfer.StateFailed
		tr.err = uiT179
		tr.endedAt = time.Now()
		a.disposeTransferRemote(tr)
		a.touchFileTransfers()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	tr.cancel = cancel
	tr.state = transfer.StateRunning
	tr.err = ""
	tr.notice = ""
	tr.retry = false
	tr.startedAt = time.Now()
	tr.startedBytes = tr.bytes
	tr.speed = 0
	tr.eta = 0
	if tr.spec != nil && tr.spec.remote != nil {
		tr.spec.remote.SetContext(ctx)
	}
	var startErr error
	if tr.retryQueued {
		tr.retryQueued = false
		startErr = tr.task.Retry(ctx)
	} else {
		startErr = tr.task.Start(ctx)
	}
	if startErr != nil {
		cancel()
		tr.state = transfer.StateFailed
		tr.err = startErr.Error()
		tr.retry = true
		tr.endedAt = time.Now()
		a.releaseTransferRemote(tr)
		a.touchFileTransfers()
		return
	}
	go func() {
		defer cancel()
		// Wait for the engine's cleanup snapshot instead of returning on the
		// UI cancellation context; otherwise resume temp preservation and
		// connection teardown can race with the next queued task.
		snap, err := tr.task.Wait(context.Background())
		runTransferOnMain(func() { a.finishFileTransfer(tr, snap, err) })
	}()
}

func (a *app) finishFileTransfer(tr *fileTransfer, snap transfer.Snapshot, err error) {
	if tr == nil {
		return
	}
	tr.bytes = snap.Bytes
	tr.total = snap.Total
	tr.notice = snap.Notice
	tr.cancel = nil
	tr.retryQueued = false
	if err != nil {
		if errors.Is(err, context.Canceled) || snap.State == transfer.StateCanceled {
			tr.state = transfer.StateCanceled
			tr.err = uiT521
		} else {
			tr.state = transfer.StateFailed
			tr.err = err.Error()
			if tr.direction == transfer.Download {
				tr.err = fmt.Sprintf(uiT632, tr.err)
			}
			tr.retry = true
		}
	} else {
		tr.state = transfer.StateSucceeded
		tr.err = ""
		tr.retry = false
	}
	tr.endedAt = time.Now()
	if speed, _ := transferMetrics(tr.bytes-tr.startedBytes, tr.total, tr.startedAt, tr.endedAt); speed > 0 {
		tr.speed = speed
	}
	tr.eta = 0
	a.releaseTransferRemote(tr)
	panelAttached := tr.panel != nil && a.filePanels[tr.panel.key] == tr.panel
	if tr.state == transfer.StateSucceeded || !panelAttached {
		a.disposeTransferRemote(tr)
	}
	if panelAttached {
		a.refreshFilePanel(tr.panel)
	}
	a.touchFileTransfers()
	a.scheduleFileTransfers()
}

func (a *app) retryFileTransfer(tr *fileTransfer) {
	if tr == nil || tr.task == nil || tr.state != transfer.StateFailed && tr.state != transfer.StateCanceled {
		return
	}
	snap := tr.task.Snapshot()
	tr.bytes = snap.ResumeOffset
	if tr.bytes < 0 {
		tr.bytes = 0
	}
	tr.retryQueued = true
	tr.state = transfer.StatePending
	tr.endedAt = time.Time{}
	tr.retry = false
	tr.err = ""
	tr.notice = ""
	tr.startedAt = time.Time{}
	tr.startedBytes = tr.bytes
	tr.speed = 0
	tr.eta = 0
	if tr.spec != nil {
		tr.total = tr.spec.size
	}
	a.touchFileTransfers()
	a.scheduleFileTransfers()
}

func (a *app) cancelFileTransfer(tr *fileTransfer) {
	if tr == nil || tr.task == nil {
		return
	}
	if tr.state == transfer.StatePending {
		if !tr.retryQueued {
			tr.task.Cancel()
		}
		tr.retryQueued = false
		tr.state = transfer.StateCanceled
		tr.err = uiT521
		tr.endedAt = time.Now()
		a.releaseTransferRemote(tr)
	} else if tr.state == transfer.StateRunning {
		tr.task.Cancel()
	}
	a.touchFileTransfers()
	if !tr.endedAt.IsZero() {
		a.scheduleFileTransfers()
	}
}

func (a *app) removeFileTransfer(tr *fileTransfer) {
	if tr == nil || tr.endedAt.IsZero() {
		return
	}
	for i, item := range a.fileTransfers {
		if item == tr {
			a.fileTransfers = append(a.fileTransfers[:i], a.fileTransfers[i+1:]...)
			break
		}
	}
	a.disposeTransferRemote(tr)
	a.touchFileTransfers()
}

func (a *app) clearFinishedFileTransfers(panel *filePanel) {
	kept := a.fileTransfers[:0]
	for _, tr := range a.fileTransfers {
		if tr.panel == panel && !tr.endedAt.IsZero() {
			a.disposeTransferRemote(tr)
			continue
		}
		kept = append(kept, tr)
	}
	for i := len(kept); i < len(a.fileTransfers); i++ {
		a.fileTransfers[i] = nil
	}
	a.fileTransfers = kept
	a.touchFileTransfers()
}

func (a *app) panelActiveTransfer(panel *filePanel) *fileTransfer {
	if panel == nil {
		return nil
	}
	for _, tr := range a.fileTransfers {
		if tr.panel == panel && tr.endedAt.IsZero() {
			return tr
		}
	}
	return nil
}

func (a *app) transferCount(panel *filePanel) (active, recent int) {
	if panel == nil {
		return 0, 0
	}
	for _, tr := range a.fileTransfers {
		if tr.panel != panel {
			continue
		}
		if tr.endedAt.IsZero() {
			active++
		} else {
			recent++
		}
	}
	return active, recent
}

func transferStateLabel(state transfer.State) string {
	switch state {
	case transfer.StatePending:
		return uiT537
	case transfer.StateRunning:
		return uiT538
	case transfer.StateRetrying:
		return uiT542
	case transfer.StateSucceeded:
		return uiT539
	case transfer.StateFailed:
		return uiT540
	case transfer.StateCanceled:
		return uiT541
	default:
		return uiT537
	}
}

func transferProgressValue(tr *fileTransfer) float64 {
	if tr == nil || tr.total <= 0 {
		return -1
	}
	value := float64(tr.bytes) / float64(tr.total)
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

const minTransferMetricWindow = 100 * time.Millisecond

func transferMetrics(bytes, total int64, startedAt, now time.Time) (speed, eta int64) {
	if bytes <= 0 || startedAt.IsZero() || !now.After(startedAt) {
		return 0, 0
	}
	elapsed := now.Sub(startedAt)
	if elapsed < minTransferMetricWindow {
		return 0, 0
	}
	speed = int64(float64(bytes) / elapsed.Seconds())
	if speed <= 0 {
		return 0, 0
	}
	if total > bytes {
		eta = int64(math.Ceil(float64(total-bytes) / float64(speed)))
	}
	return speed, eta
}

func formatTransferMetrics(tr *fileTransfer) string {
	if tr == nil {
		return ""
	}
	if tr.speed <= 0 {
		if tr.endedAt.IsZero() && (tr.state == transfer.StateRunning || tr.state == transfer.StateRetrying) {
			return uiT626
		}
		return ""
	}
	text := humanBytes(tr.speed) + "/s"
	if tr.endedAt.IsZero() && tr.total > tr.bytes {
		switch {
		case tr.eta > 0 && tr.eta < 60:
			text += " · " + fmt.Sprintf(uiT628, tr.eta)
		case tr.eta > 0:
			text += " · " + fmt.Sprintf(uiT629, (tr.eta+59)/60)
		default:
			text += " · " + uiT627
		}
	}
	return text
}

func (a *app) fileTransferPanel(panel *filePanel) {
	ui.Dynamic(func() {
		a.fileTransferListRev.Get()
		active, recent := a.transferCount(panel)
		ui.Row().Style(s.Height(32), s.Width(s.Fill), s.Padding(0, 10), s.Gap(8), s.Direction(s.Horizontal), s.Align(s.Center),
			s.NoShrink(true), s.Background(s.Palette.Background), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text(fmt.Sprintf("%s %d · %s %d", uiT533, active, uiT534, recent)).Style(listGrowCellStyle(1, 0,
				s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.TextMuted)))
			a.panelTextButton(uiT535, func() { a.clearFinishedFileTransfers(panel) })
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(8), s.Gap(8)).Children(func() {
				activeRows := make([]*fileTransfer, 0, active)
				recentRows := make([]*fileTransfer, 0, recent)
				for _, item := range a.fileTransfers {
					if item.panel != panel {
						continue
					}
					if item.endedAt.IsZero() {
						activeRows = append(activeRows, item)
					} else {
						recentRows = append(recentRows, item)
					}
				}
				if len(activeRows) == 0 && len(recentRows) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(24, 12), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Icon(iconHistory).Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.TextMuted))
						ui.Text(uiT536).Style(s.Of(s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.TextMuted)))
					})
					return
				}
				if len(activeRows) > 0 {
					ui.Text(uiT533).Style(s.Of(s.FontSize(filePanelSecondarySize), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted), s.Padding(0, 2)))
					for _, item := range activeRows {
						a.fileTransferRow(item)
					}
				}
				if len(recentRows) > 0 {
					ui.Text(uiT534).Style(s.Of(s.FontSize(filePanelSecondarySize), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted), s.Padding(0, 2)))
					for i := len(recentRows) - 1; i >= 0; i-- {
						a.fileTransferRow(recentRows[i])
					}
				}
			})
		})
	})
}

func (a *app) fileTransferRow(tr *fileTransfer) {
	if tr == nil {
		return
	}
	active := tr.endedAt.IsZero()
	ui.Column().Style(s.Width(s.Fill), s.Padding(8), s.Gap(5), s.Background(s.Palette.Background),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(4)).Children(func() {
		ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Gap(6), s.Direction(s.Horizontal), s.Align(s.Center))).Children(func() {
			dirIcon := iconDownload
			if tr.direction == transfer.Upload {
				dirIcon = iconUpload
			}
			ui.Icon(dirIcon).Style(iconStyle(13), s.TextColor(s.Palette.Accent))
			ui.Text(tr.name).Style(listGrowCellStyle(1, 0, s.FontSize(filePanelFontSize),
				s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))).TooltipTruncated()
			ui.Badge(transferStateLabel(tr.state)).Style(s.Of(s.FontSize(filePanelMicroSize), s.Padding(1, 4), s.NoShrink(true)))
			if active {
				a.smallIconButton(iconX, uiT588, func() { a.cancelFileTransfer(tr) })
			}
			if !active && tr.task != nil && (tr.state == transfer.StateFailed || tr.state == transfer.StateCanceled) {
				a.smallIconButton(iconRefresh, uiT587, func() { a.retryFileTransfer(tr) })
			}
			if !active {
				a.smallIconButton(iconX, uiT543, func() { a.removeFileTransfer(tr) })
			}
		})
		if active {
			ui.ProgressBar(func() float64 {
				a.fileTransferRev.Get()
				return transferProgressValue(tr)
			}).Style(s.Width(s.Fill))
		}
		ui.Text(func() string {
			a.fileTransferRev.Get()
			return transferProgressLabel(tr)
		}).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0),
			mono, s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
		ui.Text(uiT584 + "：" + tr.remote).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0),
			mono, s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
		if tr.notice != "" {
			ui.Text(tr.notice).Style(s.Of(s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.Warning), s.NoWrap(false)))
		}
		if tr.err != "" {
			ui.Text(tr.err).Style(s.Of(s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.Danger), s.NoWrap(false)))
		}
		if !active && tr.state == transfer.StateSucceeded && tr.direction == transfer.Download && tr.local != "" {
			a.panelTextButton(uiT630, func() { a.revealDownloadedFile(tr) })
		}
	})
}

func (a *app) revealDownloadedFile(tr *fileTransfer) {
	if tr == nil || tr.local == "" {
		return
	}
	if _, err := os.Stat(tr.local); err != nil {
		ui.Current().Toast(fmt.Sprintf(uiT631, err.Error()))
		return
	}
	mygo.Shell.ShowItemInFolder(tr.local)
}

func formatSFTPProgress(p transfer.Progress) string {
	if p.Total <= 0 {
		return fmt.Sprintf("%s：%s", p.Direction, humanBytes(p.Bytes))
	}
	percent := float64(p.Bytes) * 100 / float64(p.Total)
	if percent > 100 {
		percent = 100
	}
	return fmt.Sprintf("%s：%.0f%%（%s / %s）", p.Direction, percent, humanBytes(p.Bytes), humanBytes(p.Total))
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, suffix := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		if value < unit {
			return fmt.Sprintf("%.1f %s", value, suffix)
		}
	}
	return fmt.Sprintf("%.1f PiB", value/unit)
}

func (a *app) cancelPanelTransfers(panel *filePanel) {
	if panel == nil {
		return
	}
	for _, tr := range a.fileTransfers {
		if tr.panel != panel || !tr.endedAt.IsZero() || tr.task == nil {
			continue
		}
		if tr.state == transfer.StatePending {
			if !tr.retryQueued {
				tr.task.Cancel()
			}
			tr.retryQueued = false
			tr.state = transfer.StateCanceled
			tr.err = uiT521
			tr.endedAt = time.Now()
			a.releaseTransferRemote(tr)
		} else {
			tr.task.Cancel()
		}
	}
	a.touchFileTransfers()
	a.scheduleFileTransfers()
}

// sftpPanel renders the docked file manager inside the terminal workspace.
func (a *app) sftpPanel() {
	panel := a.currentFilePanel()
	if panel == nil {
		return
	}
	dropFiles := func(files []string) {
		a.dropFilePanelPaths(panel.key, files)
	}
	root := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(s.Palette.Surface)).Children(func() {
		a.scheduleFilePanelFollow(panel)
		ui.Dynamic(func() {
			a.filePanelRev.Get()
			a.filePanelHeader(panel)
			if panel.view == "transfers" {
				a.fileTransferPanel(panel)
			} else {
				a.filePanelPathBar(panel)
				a.filePanelActions(panel)
				if panel.err != "" {
					ui.Row().Style(s.Padding(4, 10), s.Gap(6), s.Align(s.Center), s.Background(s.Palette.Background),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
						ui.Text(panel.err).Style(listGrowCellStyle(1, 0, s.FontSize(filePanelSecondarySize),
							s.TextColor(s.Palette.Danger))).TooltipTruncated()
						a.smallIconButton(iconX, uiT067, func() { panel.err = ""; a.touchFilePanel() })
					})
				}
				a.filePanelList(panel)
				a.filePanelFooter(panel)
			}
			if panel.dropOver {
				ui.Column().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.ZIndex(20),
					s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Background(a.appTokens().OverlaySurface),
					s.BorderWidth(2), s.BorderColor(s.Palette.Accent), s.Radius(4)).Children(func() {
					ui.Icon(iconUpload).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.Accent))
					ui.Text(uiT583).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(a.appTokens().OverlayText)))
				})
			}
		})
	})
	root.OnFileDrop(dropFiles).OnFileDragOver(func(over bool) {
		if a.filePanels[panel.key] != panel {
			return
		}
		if panel.dropOver != over {
			panel.dropOver = over
			a.touchFilePanel()
		}
	})
}

func (a *app) filePanelHeader(panel *filePanel) {
	showWide := func() bool { return a.effectiveFilePanelWidth() >= 360 }
	ui.Row().Style(s.Height(36), s.Width(s.Fill), s.Padding(0, 10), s.Gap(6), s.Direction(s.Horizontal),
		s.Align(s.Center), s.NoShrink(true), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Icon(iconFiles).Style(iconStyle(13), s.TextColor(s.Palette.Accent))
		ui.Show(showWide, func() {
			ui.Text(uiT221).Style(s.Of(s.FontSize(filePanelFontSize), s.FontWeight(s.Medium), s.NoShrink(true)))
		})
		ui.Show(showWide, func() {
			if !panel.follow {
				return
			}
			ui.Badge(uiT633).Style(s.Of(s.FontSize(filePanelMicroSize), s.Padding(1, 4)))
		})
		ui.Spacer()
		a.smallIconButton(iconFolderUp, uiT621, func() { a.syncFilePanelToTerminal(panel) })
		followAttrs := []s.Attr{s.Width(24), s.Height(24), s.Padding(0), s.NoShrink(true), s.Radius(4),
			s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(0), s.Cursor(s.CursorPointer)}
		if panel.follow {
			followAttrs = append(followAttrs, s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Accent))
		} else {
			followAttrs = append(followAttrs, s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover)))
		}
		ui.Button("").Label(uiT622).Tooltip(uiT622).Checked(func() bool { return panel.follow }).Style(s.Of(followAttrs...)).OnClick(func() {
			a.toggleFilePanelFollow(panel)
		}).Children(func() { ui.Icon(iconLink).Style(iconStyle(13)) })
		a.filePanelTabButton(panel, uiT531, "files", iconFiles, showWide)
		a.filePanelTabButton(panel, uiT532, "transfers", iconHistory, showWide)
		ui.Show(func() bool {
			a.fileTransferListRev.Get()
			active, _ := a.transferCount(panel)
			return active > 0
		}, func() {
			ui.Badge(func() string {
				a.fileTransferListRev.Get()
				active, _ := a.transferCount(panel)
				return fmt.Sprintf("%d", active)
			}).Style(s.Of(s.FontSize(filePanelMicroSize), s.Padding(1, 4)))
		})
		if panel.view == "files" {
			a.smallIconButton(iconRefresh, uiT094, func() { a.refreshFilePanel(panel) })
		}
		a.smallIconButton(iconX, uiT067, a.closeFilePanelCurrent)
	})
}

func (a *app) filePanelTabButton(panel *filePanel, label, mode string, icon *ui.SVG, showLabel func() bool) {
	active := panel.view == mode
	attrs := []s.Attr{s.Height(24), s.Padding(0, 6), s.Gap(3), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Radius(4), s.BorderWidth(0), s.FontSize(filePanelSecondarySize), s.NoShrink(true), s.Cursor(s.CursorPointer)}
	if active {
		attrs = append(attrs, s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text))
	} else {
		attrs = append(attrs, s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.Hover(s.Background(s.Palette.SurfaceHover)))
	}
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(attrs...)).OnClick(func() {
		panel.view = mode
		a.touchFilePanel()
	}).Children(func() {
		ui.Icon(icon).Style(iconStyle(11))
		ui.Show(showLabel, func() {
			ui.Text(label).Style(listCellStyle(s.FontSize(filePanelSecondarySize),
				s.TextColor(s.Palette.Text)))
		})
	})
}

func (a *app) filePanelPathBar(panel *filePanel) {
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(s.Palette.Background),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Row().Style(s.Height(34), s.Width(s.Fill), s.Padding(0, 8), s.Gap(4), s.Direction(s.Horizontal),
			s.Align(s.Center), s.NoShrink(true)).Children(func() {
			a.smallIconButton(iconChevronUp, uiT032, a.sftpUp)
			ui.TextInput(panel.pathEdit).OnSubmit(func() {
				a.sftpOpenPath(panel.pathEdit.Peek())
			}).Style(s.Grow(1), s.MinWidth(0), s.Height(28), s.FontSize(filePanelFontSize), s.Padding(0, 8), s.Radius(4)).Label(uiT514)
			a.panelTextButton(uiT513, func() { a.sftpOpenPath(panel.pathEdit.Peek()) })
		})
		hidden, visible := compactRemoteBreadcrumbs(remoteBreadcrumbs(panel.path), filePanelBreadcrumbTail)
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 6, 2, 6), s.Direction(s.Horizontal),
			s.Align(s.Center), s.NoWrap(true), s.Overflow(s.Clip)).Children(func() {
			if len(hidden) > 0 {
				hiddenCrumbs := append([]remoteCrumb(nil), hidden...)
				ui.Button("").Label(uiT836).Tooltip(uiT836).Style(s.Of(
					s.Width(20), s.Height(20), s.Padding(0), s.Radius(3), s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.Transparent), s.BorderWidth(0), s.FontSize(filePanelSecondarySize),
					s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				)).PopoverMenuButton(func(menu *ui.Menu) {
					for _, crumb := range hiddenCrumbs {
						crumb := crumb
						menu.Item(crumb.Path).OnClick(func() { a.sftpOpenPath(crumb.Path) })
					}
				}).Children(func() {
					ui.Text("…").Style(s.FontSize(filePanelSecondarySize))
				})
			}
			for i, crumb := range visible {
				crumb := crumb
				if len(hidden) > 0 || i > 0 {
					fileBreadcrumbSeparator()
				}
				current := i == len(visible)-1
				attrs := []s.Attr{s.Height(20), s.Padding(0, 3), s.Radius(3), s.Background(s.Transparent),
					s.BorderWidth(0), s.FontSize(filePanelSecondarySize), s.NoShrink(true), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover))}
				if current {
					attrs = append(attrs, s.TextColor(s.Palette.Text))
				} else {
					attrs = append(attrs, s.TextColor(s.Palette.Accent))
				}
				ui.Button(crumb.Name).Label(uiT353 + crumb.Path).Style(s.Of(attrs...)).
					OnClick(func() { a.sftpOpenPath(crumb.Path) })
			}
		})
	})
}

const filePanelBreadcrumbTail = 4

func compactRemoteBreadcrumbs(crumbs []remoteCrumb, maxVisible int) (hidden, visible []remoteCrumb) {
	if maxVisible < 1 {
		maxVisible = 1
	}
	if len(crumbs) <= maxVisible {
		return nil, crumbs
	}
	cut := len(crumbs) - maxVisible
	return crumbs[:cut], crumbs[cut:]
}

func fileBreadcrumbSeparator() {
	ui.Text(">").Style(s.Of(s.Width(8), s.NoShrink(true), s.FontSize(10), s.TextAlign(s.Center),
		s.TextColor(s.Palette.TextMuted)))
}

func (a *app) filePanelActions(panel *filePanel) {
	ui.Row().Style(s.Height(34), s.Width(s.Fill), s.Padding(0, 8), s.Gap(2), s.Direction(s.Horizontal),
		s.Align(s.Center), s.NoShrink(true), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		a.panelActionButton(iconUpload, uiT030, a.uploadFilesDialog)
		a.panelActionButton(iconDownload, uiT035, func() {
			selected := panel.selectedNames()
			if len(selected) == 0 {
				ui.Current().Toast(uiT527)
				return
			}
			a.sftpDownloadNames(panel, selected)
		})
		a.panelActionButton(iconFolderPlus, uiT229, func() { a.openFileDialog("mkdir", "") })
		a.panelActionButton(iconFilePlus, uiT508, func() { a.openFileDialog("create", "") })
		a.panelActionButton(iconPencil, uiT384, func() {
			selected := panel.selectedNames()
			if len(selected) == 1 {
				a.openFileDialog("rename", selected[0])
			} else {
				ui.Current().Toast(uiT594)
			}
		})
		a.panelActionButton(iconTrash, uiT088, func() {
			selected := panel.selectedNames()
			if len(selected) == 0 {
				ui.Current().Toast(uiT527)
				return
			}
			a.fileDialogTargets = append([]string(nil), selected...)
			a.openFileDialog("delete", selected[0])
		})
		a.panelActionButton(iconInfo, uiT547, func() {
			if selected := panel.selectedNames(); len(selected) == 1 {
				a.openFileDialog("properties", selected[0])
			}
		}).Disabled(func() bool { return panel.selectedCountReactive() != 1 })
		ui.Spacer()
		a.panelActionButton(iconEye, uiT233, func() {
			panel.hidden = !panel.hidden
			a.refreshFilePanel(panel)
		})
		sortLabel := uiT509
		switch panel.sortKey {
		case "size":
			sortLabel = uiT510
		case "time":
			sortLabel = uiT511
		}
		a.panelActionButton(iconSort, sortLabel, func() {
			switch panel.sortKey {
			case "name":
				panel.sortKey = "size"
			case "size":
				panel.sortKey = "time"
			default:
				panel.sortKey = "name"
			}
			panel.sortDown = false
			a.refreshFilePanel(panel)
		})
		a.panelMenuButton(iconMore, uiT634, func(m *ui.Menu) {
			m.Item(uiT617).OnClick(a.uploadFolderDialog)
			m.Item(uiT619).OnClick(func() { a.downloadNamesToDialog(panel, panel.selectedNames()) })
		})
	})
	ui.Show(func() bool { return panel.selectedCountReactive() > 1 }, func() {
		ui.Row().Style(s.Height(24), s.Width(s.Fill), s.Padding(0, 10), s.Direction(s.Horizontal), s.Align(s.Center),
			s.NoShrink(true), s.Background(s.Palette.Background), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text(func() string { return fmt.Sprintf(uiT615, panel.selectedCountReactive()) }).Style(listGrowCellStyle(1, 0,
				s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.Accent)))
			a.panelTextButton(uiT579, func() { panel.clearSelection(a) })
		})
	})
}

func (a *app) panelTextButton(label string, fn func()) {
	ui.Button(label).Style(s.Of(s.Height(26), s.Padding(0, 8), s.Radius(4), s.FontSize(filePanelSecondarySize),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.Accent), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)))).OnClick(fn)
}

func (a *app) panelActionButton(icon *ui.SVG, label string, fn func()) ui.Element {
	return ui.Button("").Label(label).Tooltip(label).Style(s.Of(s.Width(24), s.Height(24), s.Padding(0),
		s.NoShrink(true), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Transparent),
		s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer), s.Disabled(s.Opacity(0.38)),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))).OnClick(fn).Children(func() {
		ui.Icon(icon).Style(iconStyle(14))
	})
}

func (a *app) panelMenuButton(icon *ui.SVG, label string, build func(m *ui.Menu)) {
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(s.Width(24), s.Height(24), s.Padding(0),
		s.NoShrink(true), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.Background(s.Transparent),
		s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))).PopoverMenuButton(build).Children(func() {
		ui.Icon(icon).Style(iconStyle(14))
	})
}

func (a *app) filePanelList(panel *filePanel) {
	entries := filePanelDisplayEntries(panel)
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.ScrollBoth)).Children(func() {
		ui.Column().Style(s.Width(func() float32 {
			return filePanelListContentWidth(a.effectiveFilePanelWidth(), len(entries) > 0)
		}), s.Overflow(s.ClipX)).Children(func() {
			a.fileListHeader(panel)
			if len(entries) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Padding(24, 12), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Icon(iconFolder).Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.TextMuted))
					ui.Text(uiT512).Style(s.Of(s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.TextMuted)))
				})
				return
			}
			for _, entry := range entries {
				entry := entry
				row := a.fileEntryRow(panel, entry)
				if entry.Name != ".." {
					row.ContextMenu(func(m *ui.Menu) {
						if !panel.selection[entry.Name] {
							a.selectFileEntry(panel, entry.Name, 0)
						}
						a.fileEntryMenu(panel, entry, m)
					})
				}
			}
		})
	})
}

func filePanelListContentWidth(panelWidth float32, hasEntries bool) float32 {
	viewport := max(panelWidth-filePanelBorderWidth, 0)
	if !hasEntries {
		return viewport
	}
	return max(panelWidth, filePanelListMinWidth) - filePanelBorderWidth
}

func (a *app) fileListHeader(panel *filePanel) {
	header := func(label, sortKey string, grow bool, width float32, align s.Alignment) {
		attrs := []s.Attr{
			s.Height(28), s.Padding(0), s.FontSize(filePanelSecondarySize), s.FontWeight(s.Medium),
			s.TextColor(s.Palette.TextMuted), s.Background(s.Transparent), s.BorderWidth(0), s.Radius(0),
			s.Justify(align), s.TextAlign(align),
			s.Hover(s.Background(s.Transparent), s.TextColor(s.Palette.Text)),
		}
		if grow {
			attrs = append(attrs, s.Grow(1), s.MinWidth(0), s.NoShrink(false))
		} else {
			attrs = append(attrs, s.Width(width), s.NoShrink(true))
		}
		ui.Button(label).Label(label).Style(listCellStyle(attrs...)).OnClick(func() {
			if panel.sortKey == sortKey {
				panel.sortDown = !panel.sortDown
			} else {
				panel.sortKey = sortKey
				panel.sortDown = false
			}
			a.refreshFilePanel(panel)
		})
	}
	ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(filePanelColumnGap), s.Direction(s.Horizontal),
		s.Align(s.Center), s.NoShrink(true), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))).Children(func() {
		ui.Box().Style(s.Width(filePanelIconWidth), s.NoShrink(true))
		header(uiT103, "name", true, 0, s.Start)
		header(uiT522, "size", false, filePanelSizeWidth, s.End)
		ui.Text(uiT523).Style(listFixedCellStyle(filePanelPermWidth, s.FontSize(filePanelSecondarySize),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		ui.Text(uiT559).Style(listFixedCellStyle(filePanelOwnerWidth, s.FontSize(filePanelSecondarySize),
			s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
		header(uiT524, "time", false, filePanelTimeWidth, s.End)
	})
}

func (a *app) fileEntryRow(panel *filePanel, entry remoteEntry) ui.Element {
	row := ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(filePanelColumnGap), s.Direction(s.Horizontal),
		s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			panel.selectionRev.Get()
			selected := panel.selected.Get()
			if panel.selection[entry.Name] || (len(panel.selection) == 0 && selected == entry.Name) {
				return s.Palette.SurfacePressed
			}
			return s.Transparent
		}), s.Hover(s.Background(s.Palette.SurfaceHover)))).Children(func() {
		if entry.Dir {
			ui.Icon(iconFolder).Style(iconStyle(filePanelIconWidth), s.NoShrink(true), s.TextColor(s.Palette.Warning))
		} else {
			ui.Icon(iconFile).Style(iconStyle(filePanelIconWidth), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		}
		ui.Text(entry.Name).Style(listGrowCellStyle(1, 0, mono, s.FontSize(filePanelFontSize),
			s.TextColor(s.Palette.Text))).TooltipTruncated()
		ui.Text(func() string {
			if entry.Dir {
				return "-"
			}
			return humanBytes(entry.Size)
		}()).Style(listFixedCellStyle(filePanelSizeWidth, mono, s.FontSize(filePanelSecondarySize),
			s.TextAlign(s.End), s.TextColor(s.Palette.TextMuted)))
		ui.Text(permissionText(entry.Mode)).Style(listFixedCellStyle(filePanelPermWidth, mono,
			s.FontSize(filePanelSecondarySize), s.TextColor(s.Palette.TextMuted)))
		owner := entry.Owner
		if owner == "" {
			owner = "-"
		}
		ui.Text(owner).Style(listFixedCellStyle(filePanelOwnerWidth, mono, s.FontSize(filePanelSecondarySize),
			s.TextColor(s.Palette.TextMuted))).TooltipTruncated()
		ui.Text(func() string {
			if entry.ModTime.IsZero() {
				return "-"
			}
			return entry.ModTime.Local().Format("01-02 15:04")
		}()).Style(listFixedCellStyle(filePanelTimeWidth, mono, s.FontSize(filePanelSecondarySize),
			s.TextAlign(s.End), s.TextColor(s.Palette.TextMuted)))
	})
	row.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerPress || ev.Button != 0 {
			return
		}
		if entry.Name == ".." {
			if ev.Clicks >= 2 {
				a.sftpUp()
			}
			return
		}
		if ev.Clicks < 2 {
			a.selectFileEntry(panel, entry.Name, ev.Mods)
			return
		}
		a.selectFileEntry(panel, entry.Name, 0)
		if entry.Dir {
			a.sftpEnter(entry.Name)
		} else if panel.fs != nil {
			a.sftpDownload(entry.Name)
		}
	})
	return row
}

func entryIsDir(entries []remoteEntry, name string) bool {
	for _, entry := range entries {
		if entry.Name == name {
			return entry.Dir
		}
	}
	return false
}

func permissionText(mode fs.FileMode) string {
	if mode == 0 {
		return "-"
	}
	t := mode.Type()
	kb := "-"
	if t&fs.ModeDir != 0 {
		kb = "d"
	} else if t&fs.ModeSymlink != 0 {
		kb = "l"
	}
	bits := []byte(kb + "---------")
	flags := []struct {
		bit fs.FileMode
		ch  byte
	}{{0400, 'r'}, {0200, 'w'}, {0100, 'x'}, {0040, 'r'}, {0020, 'w'}, {0010, 'x'}, {0004, 'r'}, {0002, 'w'}, {0001, 'x'}}
	for i, f := range flags {
		if mode&f.bit != 0 {
			bits[i+1] = f.ch
		}
	}
	return string(bits)
}

func (a *app) fileEntryMenu(panel *filePanel, entry remoteEntry, m *ui.Menu) {
	selected := panel.selectedNames()
	if entry.Dir {
		m.Item(uiT192).OnClick(func() { a.sftpEnter(entry.Name) })
	}
	if entry.Dir {
		m.Item(uiT035).OnClick(func() { a.sftpDownloadNames(panel, []string{entry.Name}) })
	} else {
		m.Item(uiT035).OnClick(func() {
			if len(selected) > 1 {
				a.sftpDownloadNames(panel, selected)
			} else {
				a.sftpDownload(entry.Name)
			}
		})
	}
	m.Item(uiT619).OnClick(func() {
		if len(selected) > 1 {
			a.downloadNamesToDialog(panel, selected)
		} else {
			a.downloadNamesToDialog(panel, []string{entry.Name})
		}
	})
	m.Separator()
	m.Item(uiT547).OnClick(func() { a.openFileDialog("properties", entry.Name) })
	m.Item(uiT384).OnClick(func() {
		a.selectFileEntry(panel, entry.Name, 0)
		a.openFileDialog("rename", entry.Name)
	})
	m.Item(uiT088).Danger().OnClick(func() {
		if len(selected) > 1 {
			a.fileDialogTargets = append([]string(nil), selected...)
			a.openFileDialog("delete", selected[0])
		} else {
			a.requestSftpDelete(entry.Name)
		}
	})
	m.Separator()
	m.Item(uiT030).OnClick(a.uploadFilesDialog)
	m.Item(uiT617).OnClick(a.uploadFolderDialog)
	m.Item(uiT229).OnClick(func() { a.openFileDialog("mkdir", "") })
	m.Item(uiT508).OnClick(func() { a.openFileDialog("create", "") })
	m.Separator()
	m.Item(uiT094).OnClick(func() { a.refreshFilePanel(panel) })
}

func (a *app) filePanelFooter(panel *filePanel) {
	ui.Show(func() bool {
		a.fileTransferListRev.Get()
		return a.panelActiveTransfer(panel) != nil
	}, func() {
		ui.Row().Style(s.Height(30), s.Width(s.Fill), s.Padding(0, 10), s.Gap(6), s.Direction(s.Horizontal),
			s.Align(s.Center), s.NoShrink(true), s.Background(s.Palette.Surface),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Badge(uiT046).Style(s.Of(s.FontSize(filePanelMicroSize), s.Padding(1, 5)))
			tone := s.Palette.TextMuted
			ui.Text(func() string {
				a.fileTransferRev.Get()
				return transferProgressLabel(a.panelActiveTransfer(panel))
			}).Style(listGrowCellStyle(1, 0, s.FontSize(filePanelSecondarySize), s.TextColor(tone))).TooltipTruncated()
			a.smallIconButton(iconX, uiT099, func() { a.cancelPanelTransfers(panel) })
		})
	})
}

func transferProgressLabel(tr *fileTransfer) string {
	if tr == nil {
		return ""
	}
	label := ""
	if tr.total > 0 {
		percent := int(float64(tr.bytes) * 100 / float64(tr.total))
		if percent > 100 {
			percent = 100
		}
		label = fmt.Sprintf("%s · %d%% · %s / %s", tr.name, percent, humanBytes(tr.bytes), humanBytes(tr.total))
	} else if tr.bytes > 0 {
		label = fmt.Sprintf("%s · %s", tr.name, humanBytes(tr.bytes))
	} else {
		label = tr.name
	}
	if metrics := formatTransferMetrics(tr); metrics != "" {
		label += " · " + metrics
	}
	return label
}

func (a *app) filePanelDialog() {
	ui.Dialog(a.fileDialogOpen, func(panel ui.Element) {
		panel.Style(a.dialogStyle(420))
		mode := a.fileDialogMode
		title := uiT229
		placeholder := uiT519
		switch mode {
		case "create":
			title = uiT508
			placeholder = uiT520
		case "rename":
			title = uiT384
			placeholder = uiT386
		case "delete":
			title = uiT093
		case "properties":
			title = uiT548
			placeholder = uiT549
		case "overwrite":
			title = uiT544
		}
		ui.Text(title).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		switch mode {
		case "delete":
			targets := a.fileDialogTargets
			if len(targets) > 1 {
				ui.Text(fmt.Sprintf(uiT613, len(targets))).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(false)))
			} else if len(targets) == 1 {
				ui.Text(fmt.Sprintf(uiT516, targets[0])).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(false)))
			} else {
				ui.Text(fmt.Sprintf(uiT516, a.fileDialogTarget)).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(false)))
			}
		case "overwrite":
			ui.Text(uiT545).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(false)))
			for i, target := range a.fileDialogTargets {
				if i >= 6 {
					break
				}
				ui.Text(target).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono, s.FontSize(10),
					s.TextColor(s.Palette.TextMuted), s.Padding(0, 2))).TooltipTruncated()
			}
			if len(a.fileDialogTargets) > 6 {
				ui.Text(fmt.Sprintf(uiT616, len(a.fileDialogTargets)-6)).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
			}
		case "properties":
			a.filePropertiesSummary(panel)
		}
		if mode != "delete" && mode != "overwrite" {
			inputLabel := uiT103
			if mode == "properties" {
				inputLabel = uiT549
			}
			ui.TextInput(a.fileDialogName).Placeholder(placeholder).OnSubmit(func() {
				a.submitFileDialog()
			}).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12)).Label(inputLabel).AutoFocus()
		}
		if msg := a.fileDialogErr.Get(); msg != "" {
			ui.Text(msg).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, a.closeFileDialog)
			switch mode {
			case "delete":
				ui.Button(uiT088).Style(s.Of(s.Height(30), s.Padding(0, 12), s.Radius(3), s.FontSize(11),
					s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
					s.TextColor(s.Palette.Danger), s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover)))).OnClick(a.confirmSftpDelete)
			case "overwrite":
				ui.PrimaryButton(uiT546).OnClick(a.confirmSFTPOverwrite)
			default:
				ui.PrimaryButton(uiT284).OnClick(a.submitFileDialog)
			}
		})
	})
}

func (a *app) filePropertiesSummary(panel ui.Element) {
	filePanel := a.filePanels[a.fileDialogKey]
	if filePanel == nil {
		return
	}
	entry, ok := findRemoteEntry(filePanel.entries, a.fileDialogTarget)
	if !ok {
		return
	}
	kind := uiT564
	if entry.Dir {
		kind = uiT563
	} else if entry.IsLnk {
		kind = uiT562
	}
	rows := [][2]string{
		{uiT598, fmt.Sprintf("%d B (%s)", entry.Size, humanBytes(entry.Size))},
		{uiT558, kind},
		{uiT523, permissionText(entry.Mode)},
		{uiT559, entry.Owner},
		{uiT560, entry.ModTime.Local().Format("2006-01-02 15:04:05")},
		{uiT599, path.Join(filePanel.path, entry.Name)},
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(8), s.Background(s.Palette.Background), s.Radius(4)).Children(func() {
		for _, row := range rows {
			value := row[1]
			if value == "" {
				value = "-"
			}
			ui.Row().Style(listRowStyle(s.Width(s.Fill), s.Gap(8), s.Direction(s.Horizontal))).Children(func() {
				ui.Text(row[0]).Style(listFixedCellStyle(72, s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
				ui.Text(value).Style(listGrowCellStyle(1, 0, mono, s.FontSize(10), s.TextColor(s.Palette.Text))).TooltipTruncated()
			})
		}
	})
}
