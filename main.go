package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	mygotransfer "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"mterm/internal/config"
	"mterm/internal/credential"
	"mterm/internal/history"
	"mterm/internal/hostkey"
	"mterm/internal/logx"
	"mterm/internal/macro"
	"mterm/internal/model"
	"mterm/internal/pane"
	"mterm/internal/secretstore"
	"mterm/internal/security"
	"mterm/internal/session"
	"mterm/internal/sshx"
	"mterm/internal/store"
	"mterm/internal/terminalx"
	"mterm/internal/tunnel"
)

// ---------------------------------------------------------------- data

type treeNode struct {
	key    string
	name   string
	folder bool
	host   *model.Host
	kids   []treeNode
}

func (n treeNode) children() []treeNode {
	if n.folder {
		return n.kids
	}
	return nil
}

type tabItem struct {
	key         string
	title       string
	status      string
	err         string
	latency     int
	exitCode    int
	local       bool
	manualTitle bool
	panes       []string
	paneIdx     int
}

func (t tabItem) paneKeys() []string {
	if len(t.panes) > 0 {
		return t.panes
	}
	return []string{t.key}
}

func (t tabItem) activePane() string {
	keys := t.paneKeys()
	if t.paneIdx < 0 || t.paneIdx >= len(keys) {
		return keys[0]
	}
	return keys[t.paneIdx]
}

// connState is the live status of one tab's SSH session.
type connState struct {
	status   string // "", connecting, connected, failed, disconnected
	err      string
	latency  int
	exitCode int
}

type macroItem struct {
	name     string
	shortcut string
	command  string
}

var macroItems = []macroItem{
	{uiT253, "Ctrl+Alt+1", "docker compose ps"},
	{uiT016, "Ctrl+Alt+2", "journalctl -u nginx -n 50 --no-pager"},
	{uiT289, "Ctrl+Alt+3", "df -h"},
	{uiT131, "Ctrl+Alt+4", "tail -f /var/log/app.log"},
}

// ---------------------------------------------------------------- app

type app struct {
	store             *store.Store
	sideW             *ui.Signal[float32]
	collapsed         *ui.Signal[bool]
	nav               *ui.Signal[int] // 0 overview, 1 sessions, 2 macros
	overview          *ui.Signal[int]
	query             *ui.Signal[string]
	tabIdx            *ui.Signal[int]
	tabs              *ui.Signal[[]tabItem]
	selected          *ui.Signal[string]
	expanded          *ui.Set[string]
	dark              *ui.Signal[bool]
	winW              *ui.Signal[float32]
	winH              *ui.Signal[float32]
	hosts             *ui.Signal[[]model.Host]
	groups            *ui.Signal[[]model.Group]
	rev               *ui.Signal[int]
	terms             map[string]*terminal.Terminal
	conns             map[string]*sshx.Conn
	attempts          map[string]*connectAttempt
	paneStates        map[string]connState
	paneTitles        map[string]string
	paneW             *ui.Signal[float32]
	sessions          map[string]*session.Session
	transientHosts    map[string]model.Host
	retryCount        map[string]int
	retryTimers       map[string]*time.Timer
	retryGen          map[string]int
	secrets           map[string]string
	tabScroll         *ui.ScrollState
	linkPrompt        *ui.Signal[string]
	clipPrompt        *ui.Signal[*terminal.ClipboardRequest]
	renameOpen        *ui.Signal[bool]
	renameKey         string
	renameText        *ui.Signal[string]
	groupOpen         *ui.Signal[bool]
	groupID           string
	groupNewName      *ui.Signal[string]
	groupTarget       *ui.Signal[string]
	groupMoveHost     *ui.Signal[string]
	groupMoveTarget   *ui.Signal[string]
	settingsOpen      *ui.Signal[bool]
	settingsTab       *ui.Signal[int]
	settingsWin       settingsWindowHandle
	newSettingsWin    func(func()) settingsWindowHandle
	resetOpen         *ui.Signal[bool]
	quickOpen         *ui.Signal[bool]
	quickText         *ui.Signal[string]
	quickErr          *ui.Signal[string]
	keyOpen           *ui.Signal[bool]
	keyName           *ui.Signal[string]
	keyResult         *ui.Signal[string]
	importOpen        *ui.Signal[bool]
	importText        *ui.Signal[string]
	importDiag        *ui.Signal[string]
	importPreview     *ui.Signal[[]importedHost]
	importOverwrite   *ui.Signal[bool]
	sessionCSV        *sessionCSVImportState
	trustedEntries    *ui.Signal[[]hostkey.Entry]
	trustedErr        *ui.Signal[string]
	trustedQuery      *ui.Signal[string]
	trustedDeleteOpen *ui.Signal[bool]
	trustedDeleteHost string
	closeAllOpen      *ui.Signal[bool]
	groupDeleteOpen   *ui.Signal[bool]
	groupDeleteID     string
	groupEditID       string
	form              *hostForm
	settingsForm      *settingsForm
	termViews         map[string]ui.Element
	hkPrompt          *ui.Signal[*hostKeyRequest]
	hostKeys          map[string]*hostKeyRequest
	prompt            *ui.Signal[*promptRequest]
	promptVal         *ui.Signal[string]
	startupErr        *ui.Signal[string]
	startupOpen       *ui.Signal[bool]
	searchOpen        *ui.Signal[bool]
	searchText        *ui.Signal[string]
	searchRes         *ui.Signal[terminal.SearchStatus]
	searchKey         string
	knownPath         string
	knownCompat       []string
	settingsWarn      string
	historyStore      *history.Store
	macroMgr          *macro.Manager
	macroOpen         *ui.Signal[bool]
	macroEditID       string
	macroName         *ui.Signal[string]
	macroCommand      *ui.Signal[string]
	macroShortcut     *ui.Signal[string]
	macroErr          *ui.Signal[string]
	macroConfirm      *ui.Signal[bool]
	macroConfirmCmd   string
	historyOpen       *ui.Signal[bool]
	historyQuery      *ui.Signal[string]
	historyEntries    *ui.Signal[[]model.HistoryEntry]
	keyVault          *keyVaultState
	keys              *secretstore.Store
	exportKey         *ui.Signal[bool]
	exportKeyAck      *ui.Signal[bool]
	toolsOpen         *ui.Signal[bool]
	toolsKind         *ui.Signal[string]
	toolsTab          string
	filePanelW        *ui.Signal[float32]
	filePanels        map[string]*filePanel
	fileDialogOpen    *ui.Signal[bool]
	fileDialogMode    string
	fileDialogKey     string
	fileDialogTarget  string
	fileDialogTargets []string
	fileDialogPlan    *fileTransferPlan
	fileDialogName    *ui.Signal[string]
	fileDialogErr     *ui.Signal[string]
	filePanelRev      *ui.Signal[int]
	filePanelOpenRev  *ui.Signal[int]
	fileTransfers     []*fileTransfer
	fileTransferSeq   int
	transferRuntime   transferRuntime
	sftpLocalDir      string
	appLog            *logx.Writer
	tunnelProto       *ui.Signal[string]
	tunnelListen      *ui.Signal[string]
	tunnelTarget      *ui.Signal[string]
	tunnelConfirm     *ui.Signal[bool]
	tunnelMsg         *ui.Signal[string]
	tunnelVersion     *ui.Signal[int]
	tunnelMgr         map[string]*tunnel.Manager
	localShellSeq     int
	mu                sync.Mutex
	dialogGate        chan struct{}
	deleteOpen        *ui.Signal[bool]
	deleteID          string
	initialHost       string
	win               *mygo.Window
	sessionMarker     string
	uncleanPrevious   bool
	recovered         []string
	sessionClosed     bool
}

type connectAttempt struct {
	ctx    context.Context
	cancel context.CancelFunc
}

type hostForm struct {
	open         *ui.Signal[bool]
	err          *ui.Signal[string]
	id           string
	name         *ui.Signal[string]
	addr         *ui.Signal[string]
	port         *ui.Signal[string]
	user         *ui.Signal[string]
	group        *ui.Signal[string]
	auth         *ui.Signal[string]
	keyPath      *ui.Signal[string]
	certPath     *ui.Signal[string]
	password     *ui.Signal[string]
	passphrase   *ui.Signal[string]
	startup      *ui.Signal[string]
	keyWarn      *ui.Signal[string]
	tags         *ui.Signal[string]
	environment  *ui.Signal[string]
	project      *ui.Signal[string]
	notes        *ui.Signal[string]
	proxyJump    *ui.Signal[string]
	agentForward *ui.Signal[bool]
}

type hostKeyRequest struct {
	host   string
	key    ssh.PublicKey
	tabKey string
	result chan bool
}

type promptRequest struct {
	kind    string
	title   string
	message string
	result  chan promptResult
}

type promptResult struct {
	text string
	ok   bool
}

const tabStep = 134
const maxOpenTabs = 64

func newApp() *app {
	a := &app{
		sideW:             ui.NewSignal[float32](240),
		collapsed:         ui.NewSignal(false),
		nav:               ui.NewSignal(1),
		overview:          ui.NewSignal(0),
		query:             ui.NewSignal(""),
		tabIdx:            ui.NewSignal(0),
		tabs:              ui.NewSignalFunc([]tabItem(nil), func(a, b []tabItem) bool { return reflect.DeepEqual(a, b) }),
		selected:          ui.NewSignal(""),
		expanded:          ui.NewSet[string](),
		dark:              ui.NewSignal(false),
		winW:              ui.NewSignal[float32](1380),
		winH:              ui.NewSignal[float32](860),
		terms:             map[string]*terminal.Terminal{},
		conns:             map[string]*sshx.Conn{},
		attempts:          map[string]*connectAttempt{},
		paneStates:        map[string]connState{},
		paneTitles:        map[string]string{},
		paneW:             ui.NewSignal[float32](50),
		sessions:          map[string]*session.Session{},
		transientHosts:    map[string]model.Host{},
		retryCount:        map[string]int{},
		retryTimers:       map[string]*time.Timer{},
		retryGen:          map[string]int{},
		secrets:           map[string]string{},
		linkPrompt:        ui.NewSignal(""),
		clipPrompt:        ui.NewSignal[*terminal.ClipboardRequest](nil),
		renameOpen:        ui.NewSignal(false),
		renameText:        ui.NewSignal(""),
		groupOpen:         ui.NewSignal(false),
		groupNewName:      ui.NewSignal(""),
		groupTarget:       ui.NewSignal(""),
		groupMoveHost:     ui.NewSignal(""),
		groupMoveTarget:   ui.NewSignal(uiT244),
		settingsOpen:      ui.NewSignal(false),
		settingsTab:       ui.NewSignal(0),
		resetOpen:         ui.NewSignal(false),
		quickOpen:         ui.NewSignal(false),
		quickText:         ui.NewSignal(""),
		quickErr:          ui.NewSignal(""),
		keyOpen:           ui.NewSignal(false),
		keyName:           ui.NewSignal("id_ed25519"),
		keyResult:         ui.NewSignal(""),
		importOpen:        ui.NewSignal(false),
		importText:        ui.NewSignal(""),
		importDiag:        ui.NewSignal(""),
		importPreview:     ui.NewSignalFunc([]importedHost(nil), func(a, b []importedHost) bool { return reflect.DeepEqual(a, b) }),
		importOverwrite:   ui.NewSignal(false),
		sessionCSV:        newSessionCSVImportState(),
		trustedEntries:    ui.NewSignalFunc([]hostkey.Entry(nil), func(a, b []hostkey.Entry) bool { return reflect.DeepEqual(a, b) }),
		trustedErr:        ui.NewSignal(""),
		trustedQuery:      ui.NewSignal(""),
		trustedDeleteOpen: ui.NewSignal(false),
		closeAllOpen:      ui.NewSignal(false),
		groupDeleteOpen:   ui.NewSignal(false),
		dialogGate:        make(chan struct{}, 1),
		tabScroll:         ui.NewScrollState(),
		hosts:             ui.NewSignalFunc([]model.Host(nil), func(a, b []model.Host) bool { return reflect.DeepEqual(a, b) }),
		groups:            ui.NewSignalFunc([]model.Group(nil), func(a, b []model.Group) bool { return reflect.DeepEqual(a, b) }),
		rev:               ui.NewSignal(0),
		hkPrompt:          ui.NewSignal[*hostKeyRequest](nil),
		hostKeys:          map[string]*hostKeyRequest{},
		prompt:            ui.NewSignal[*promptRequest](nil),
		promptVal:         ui.NewSignal(""),
		startupErr:        ui.NewSignal(""),
		startupOpen:       ui.NewSignal(false),
		searchOpen:        ui.NewSignal(false),
		searchText:        ui.NewSignal(""),
		searchRes:         ui.NewSignal(terminal.SearchStatus{}),
		deleteOpen:        ui.NewSignal(false),
		termViews:         map[string]ui.Element{},
		macroOpen:         ui.NewSignal(false),
		macroName:         ui.NewSignal(""),
		macroCommand:      ui.NewSignal(""),
		macroShortcut:     ui.NewSignal(""),
		macroErr:          ui.NewSignal(""),
		macroConfirm:      ui.NewSignal(false),
		historyOpen:       ui.NewSignal(false),
		historyQuery:      ui.NewSignal(""),
		historyEntries:    ui.NewSignalFunc([]model.HistoryEntry(nil), func(a, b []model.HistoryEntry) bool { return reflect.DeepEqual(a, b) }),
		keys:              secretstore.New(),
		keyVault:          newKeyVaultState(),
		exportKey:         ui.NewSignal(false),
		exportKeyAck:      ui.NewSignal(false),
		toolsOpen:         ui.NewSignal(false),
		toolsKind:         ui.NewSignal(""),
		filePanelW:        ui.NewSignal[float32](360),
		filePanels:        map[string]*filePanel{},
		fileDialogOpen:    ui.NewSignal(false),
		fileDialogName:    ui.NewSignal(""),
		fileDialogErr:     ui.NewSignal(""),
		filePanelRev:      ui.NewSignal(0),
		filePanelOpenRev:  ui.NewSignal(0),
		tunnelProto:       ui.NewSignal("local"),
		tunnelListen:      ui.NewSignal("127.0.0.1:8080"),
		tunnelTarget:      ui.NewSignal("127.0.0.1:80"),
		tunnelConfirm:     ui.NewSignal(false),
		tunnelMsg:         ui.NewSignal(""),
		tunnelVersion:     ui.NewSignal(0),
		tunnelMgr:         map[string]*tunnel.Manager{},
	}
	a.settingsForm = newSettingsForm()
	a.form = &hostForm{
		open:         ui.NewSignal(false),
		err:          ui.NewSignal(""),
		name:         ui.NewSignal(""),
		addr:         ui.NewSignal(""),
		port:         ui.NewSignal("22"),
		user:         ui.NewSignal(""),
		group:        ui.NewSignal(""),
		auth:         ui.NewSignal("agent"),
		keyPath:      ui.NewSignal("~/.ssh/id_ed25519"),
		certPath:     ui.NewSignal(""),
		password:     ui.NewSignal(""),
		passphrase:   ui.NewSignal(""),
		startup:      ui.NewSignal(""),
		keyWarn:      ui.NewSignal(""),
		tags:         ui.NewSignal(""),
		environment:  ui.NewSignal(""),
		project:      ui.NewSignal(""),
		notes:        ui.NewSignal(""),
		proxyJump:    ui.NewSignal(""),
		agentForward: ui.NewSignal(false),
	}
	return a
}

func (a *app) hostByKey(key string) (model.Host, bool) {
	if h, ok := a.transientHosts[key]; ok {
		return h, true
	}
	for _, h := range a.hosts.Peek() {
		if h.ID == key {
			return h, true
		}
	}
	return model.Host{}, false
}

func (a *app) isTransient(key string) bool {
	if tab, ok := a.tabByKey(key); ok && tab.local {
		return true
	}
	_, ok := a.transientHosts[key]
	return ok
}

func (a *app) openInitialHost() {
	arg := strings.TrimSpace(a.initialHost)
	if arg == "" {
		return
	}
	for _, h := range a.hosts.Peek() {
		if h.ID == arg || strings.EqualFold(h.Name, arg) || strings.EqualFold(h.Addr, arg) {
			a.openHost(h.ID)
			return
		}
	}
	if parsed, err := config.QuickConnect(arg, os.Getenv("USER")); err == nil {
		id := store.NewID("quick")
		a.transientHosts[id] = model.Host{ID: id, Name: parsed.Name, Addr: parsed.Addr, Port: parsed.Port,
			User: parsed.User, Auth: model.AuthAgent}
		a.openHost(id)
	}
}

func (a *app) refreshStore() {
	if a.store == nil {
		return
	}
	f := a.store.Snapshot()
	a.hosts.Set(f.Hosts)
	a.groups.Set(f.Groups)
}

func (a *app) setTabStatus(key, status, errText string) {
	tabKey, paneIndex := pane.Parse(key)
	tabs := slices.Clone(a.tabs.Peek())
	for i := range tabs {
		if tabs[i].key != tabKey {
			continue
		}
		if paneIndex == 0 {
			tabs[i].status = status
			tabs[i].err = errText
			if status == "connecting" || status == "connected" {
				tabs[i].exitCode = 0
			}
			if status == "connected" {
				tabs[i].latency = 0
			}
		} else {
			state := a.paneStates[key]
			state.status, state.err = status, errText
			if status == "connecting" || status == "connected" {
				state.exitCode = 0
			}
			if status == "connected" {
				state.latency = 0
			}
			a.paneStates[key] = state
		}
	}
	a.tabs.Set(tabs)
	a.rev.Set(a.rev.Peek() + 1)
	a.persistSessions()
}

// persistSessions saves the tab list without secrets or live connections.
// Active marks sessions that should reconnect only after an unclean exit.
func (a *app) persistSessions() {
	a.saveSessionRecords(true)
}

func (a *app) persistSessionsInactive() {
	a.saveSessionRecords(false)
}

func (a *app) saveSessionRecords(allowActive bool) {
	if a.store == nil {
		return
	}
	if a.sessionClosed {
		allowActive = false
	}
	tabs := a.tabs.Peek()
	records := make([]model.SessionRecord, 0, len(tabs))
	activeIndex := -1
	for i, t := range tabs {
		if t.local {
			if i == a.tabIdx.Peek() && activeIndex < 0 {
				activeIndex = len(records) - 1
			}
			continue
		}
		if i == a.tabIdx.Peek() {
			activeIndex = len(records)
		}
		status := t.status
		live := status == "connected" || status == "connecting"
		active := allowActive && live
		if live {
			status = "disconnected"
		}
		records = append(records, model.SessionRecord{ID: t.key, HostID: t.key, Title: t.title,
			Status: status, Active: active, ExitCode: t.exitCode, ManualTitle: t.manualTitle})
	}
	if activeIndex < 0 {
		activeIndex = 0
	}
	if activeIndex >= len(records) {
		activeIndex = len(records) - 1
	}
	if activeIndex < 0 {
		activeIndex = 0
	}
	if err := a.store.SaveSessions(records, activeIndex); err != nil {
		log.Printf("save sessions: %v", err)
	}
}

func (a *app) restoreSessions(records []model.SessionRecord, active int) {
	a.recovered = nil
	seen := map[string]bool{}
	valid := map[string]bool{}
	for _, h := range a.hosts.Peek() {
		valid[h.ID] = true
	}
	var tabs []tabItem
	for _, r := range records {
		key := r.HostID
		if key == "" {
			key = r.ID
		}
		if key == "" || seen[key] || !valid[key] {
			continue
		}
		seen[key] = true
		title := r.Title
		if title == "" {
			if h, ok := a.hostByKey(key); ok {
				title = h.Label()
			}
		}
		tabs = append(tabs, tabItem{key: key, title: title, status: "disconnected", exitCode: r.ExitCode,
			manualTitle: r.ManualTitle, err: uiT173})
		if a.uncleanPrevious && r.Active {
			a.recovered = append(a.recovered, key)
		}
	}
	if len(tabs) == 0 {
		return
	}
	if active < 0 || active >= len(tabs) {
		active = 0
	}
	a.tabs.Set(tabs)
	a.tabIdx.Set(active)
	a.selected.Set(tabs[active].key)
}

func (a *app) resumeRecoveredSessions() {
	keys := a.recovered
	a.recovered = nil
	for _, key := range keys {
		a.startConnect(key)
	}
}

func (a *app) finishSessionRun() {
	a.sessionClosed = true
	a.persistSessionsInactive()
	if a.sessionMarker != "" {
		if err := markSessionCleanExit(a.sessionMarker); err != nil {
			log.Printf("remove session marker: %v", err)
		}
	}
}

func (a *app) tabState(key string) connState {
	if key != "" {
		tabKey, index := pane.Parse(key)
		if index > 0 {
			state := a.paneStates[key]
			if state.status == "" {
				state.status = "disconnected"
			}
			return state
		}
		_ = tabKey
	}
	for _, t := range a.tabs.Peek() {
		if t.key == key {
			return connState{status: t.status, err: t.err, latency: t.latency, exitCode: t.exitCode}
		}
	}
	return connState{}
}

func (a *app) paneTerminal(key string) *terminal.Terminal {
	return a.terms[key]
}

func (a *app) setPaneStatus(tabKey, paneKey, status, errText string) {
	if paneKey == tabKey {
		a.setTabStatus(tabKey, status, errText)
		return
	}
	state := a.paneStates[paneKey]
	state.status, state.err = status, errText
	if status == "connecting" || status == "connected" {
		state.exitCode = 0
	}
	a.paneStates[paneKey] = state
	a.rev.Set(a.rev.Peek() + 1)
}

func (a *app) currentTab() (tabItem, bool) {
	tabs := a.tabs.Peek()
	i := a.tabIdx.Peek()
	if i < 0 || i >= len(tabs) {
		return tabItem{}, false
	}
	return tabs[i], true
}

func (a *app) currentPane() (tabItem, string, bool) {
	tab, ok := a.currentTab()
	if !ok {
		return tabItem{}, "", false
	}
	return tab, tab.activePane(), true
}

func (a *app) tabByKey(key string) (tabItem, bool) {
	for _, tab := range a.tabs.Peek() {
		if tab.key == key {
			return tab, true
		}
	}
	return tabItem{}, false
}

func (a *app) terminalTitleChanged(key, title string) {
	title = sanitizeTerminalTitle(title)
	if title == "" {
		return
	}
	mygo.RunOnMain(func() {
		tabKey, paneIndex := pane.Parse(key)
		if paneIndex > 0 {
			a.paneTitles[key] = title
			a.rev.Set(a.rev.Peek() + 1)
			return
		}
		tabs := slices.Clone(a.tabs.Peek())
		for i := range tabs {
			if tabs[i].key == tabKey && !tabs[i].manualTitle {
				tabs[i].title = title
			}
		}
		a.tabs.Set(tabs)
		a.persistSessions()
	})
}

func sanitizeTerminalTitle(title string) string {
	title = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(title))
	if runes := []rune(title); len(runes) > 80 {
		title = string(runes[:80])
	}
	return title
}

func (a *app) terminalExited(key string, code int) {
	tabKey, paneIndex := pane.Parse(key)
	if paneIndex > 0 {
		state := a.paneStates[key]
		state.exitCode = code
		a.paneStates[key] = state
		a.rev.Set(a.rev.Peek() + 1)
		return
	}
	tabs := slices.Clone(a.tabs.Peek())
	for i := range tabs {
		if tabs[i].key == tabKey {
			tabs[i].exitCode = code
		}
	}
	a.tabs.Set(tabs)
	a.rev.Set(a.rev.Peek() + 1)
}

func (a *app) exitMessage(code int) string {
	switch {
	case code == 0:
		return uiT370
	case code < 0:
		return uiT368
	default:
		return fmt.Sprintf(uiT369, code)
	}
}

func (a *app) requestLink(link string) bool {
	safe, err := security.HTTPURL(link)
	if err != nil {
		ui.Current().Toast(uiT172)
		return true
	}
	a.linkPrompt.Set(safe)
	return true
}

// recentHosts orders the overview by the last successful connection, with
// hosts that have never connected kept in their stored order after them.
func recentHosts(hosts []model.Host, limit int) []model.Host {
	out := slices.Clone(hosts)
	slices.SortStableFunc(out, func(x, y model.Host) int {
		switch {
		case x.LastConnectedAt.After(y.LastConnectedAt):
			return -1
		case x.LastConnectedAt.Before(y.LastConnectedAt):
			return 1
		default:
			return 0
		}
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (a *app) openLocalShellTab() {
	if len(a.tabs.Peek()) >= maxOpenTabs {
		ui.Current().Toast(fmt.Sprintf(uiT238, maxOpenTabs))
		return
	}
	a.localShellSeq++
	key := fmt.Sprintf("local-%d", a.localShellSeq)
	next := append(slices.Clone(a.tabs.Peek()), tabItem{
		key:    key,
		title:  uiT245,
		status: "connecting",
		local:  true,
		panes:  []string{key},
	})
	a.tabs.Set(next)
	a.tabIdx.Set(len(next) - 1)
	a.selected.Set(key)
	a.tabScroll.ScrollTo(float32(len(next)-1)*tabStep, 0)
	a.startConnect(key)
}

func (a *app) openHost(key string) {
	tabKey, paneIndex := pane.Parse(key)
	key = tabKey
	if paneIndex > 0 {
		for i, t := range a.tabs.Peek() {
			if t.key != tabKey {
				continue
			}
			for j, paneKey := range t.paneKeys() {
				if paneKey == pane.Key(tabKey, paneIndex) {
					tabs := slices.Clone(a.tabs.Peek())
					tabs[i].paneIdx = j
					a.tabs.Set(tabs)
					a.tabIdx.Set(i)
					if term := a.terms[paneKey]; term != nil {
						term.Focus()
					}
					return
				}
			}
		}
		return
	}
	if a.searchOpen.Peek() && a.searchKey != key {
		a.closeSearch()
	}
	a.selected.Set(key)
	for i, t := range a.tabs.Peek() {
		if t.key == key {
			a.tabIdx.Set(i)
			a.tabScroll.ScrollTo(float32(i)*tabStep, 0)
			a.persistSessions()
			if term := a.terms[t.activePane()]; term != nil {
				term.Focus()
			}
			return
		}
	}
	h, ok := a.hostByKey(key)
	if !ok {
		return
	}
	if len(a.tabs.Peek()) >= maxOpenTabs {
		ui.Current().Toast(fmt.Sprintf(uiT238, maxOpenTabs))
		return
	}
	next := append(slices.Clone(a.tabs.Peek()), tabItem{key: key, title: h.Label(), panes: []string{key}})
	a.tabs.Set(next)
	a.tabIdx.Set(len(next) - 1)
	a.tabScroll.ScrollTo(float32(len(next)-1)*tabStep, 0)
	a.startConnect(key)
}

func (a *app) closeTab(i int) {
	tabs := a.tabs.Peek()
	if i < 0 || i >= len(tabs) {
		return
	}
	if tabOf(a.searchKey) == tabs[i].key {
		a.closeSearch()
		a.searchKey = ""
	}
	for _, paneKey := range tabs[i].paneKeys() {
		a.cancelAttempt(paneKey)
		a.stopReconnect(paneKey)
		delete(a.paneStates, paneKey)
		delete(a.paneTitles, paneKey)
		if t := a.terms[paneKey]; t != nil {
			_ = t.Close()
			delete(a.terms, paneKey)
		}
		if c := a.conns[paneKey]; c != nil {
			_ = c.Close()
			delete(a.conns, paneKey)
		}
		delete(a.secrets, paneKey)
		delete(a.secrets, paneKey+"#passphrase")
		a.stopTunnelsFor(paneKey)
		a.closeFilePanel(paneKey)
		delete(a.tunnelMgr, paneKey)
	}
	delete(a.transientHosts, tabs[i].key)
	next := slices.Delete(slices.Clone(tabs), i, i+1)
	a.tabs.Set(next)
	switch {
	case len(next) == 0:
		a.tabIdx.Set(0)
	case i < a.tabIdx.Peek():
		a.tabIdx.Set(a.tabIdx.Peek() - 1)
	case a.tabIdx.Peek() >= len(next):
		a.tabIdx.Set(len(next) - 1)
	}
	a.persistSessions()
}

func tabOf(key string) string {
	tabKey, _ := pane.Parse(key)
	return tabKey
}

// splitTab opens a second, independent SSH session for tabKey. The pane
// keys are stored in the tab so closing the tab releases both terminals,
// attempts and retry timers, while reconnect stays scoped to one pane.
func (a *app) splitTab(tabKey string) string {
	for i, t := range a.tabs.Peek() {
		if t.key != tabKey {
			continue
		}
		if t.local {
			ui.Current().Toast(uiT439)
			return ""
		}
		keys := t.paneKeys()
		if len(keys) > 1 {
			a.setActivePane(keys[len(keys)-1])
			return keys[len(keys)-1]
		}
		second := pane.Key(tabKey, 1)
		tabs := slices.Clone(a.tabs.Peek())
		tabs[i].panes = []string{t.key, second}
		tabs[i].paneIdx = 1
		a.tabs.Set(tabs)
		a.startConnect(second)
		return second
	}
	return ""
}

func (a *app) splitCurrentTab() {
	if tab, ok := a.currentTab(); ok {
		a.splitTab(tab.key)
	} else {
		ui.Current().Toast(uiT337)
	}
}

func (a *app) setActivePane(key string) {
	tabKey, index := pane.Parse(key)
	for i, t := range a.tabs.Peek() {
		if t.key != tabKey {
			continue
		}
		keys := t.paneKeys()
		if index < 0 || index >= len(keys) {
			return
		}
		if a.searchOpen.Peek() && a.searchKey != key {
			a.closeSearch()
		}
		tabs := slices.Clone(a.tabs.Peek())
		tabs[i].paneIdx = index
		a.tabs.Set(tabs)
		a.selected.Set(tabKey)
		if term := a.terms[key]; term != nil {
			term.Focus()
		}
		return
	}
}

func (a *app) closePane(key string) {
	tabKey, index := pane.Parse(key)
	if index == 0 {
		a.closeTabByKey(tabKey)
		return
	}
	for i, t := range a.tabs.Peek() {
		if t.key != tabKey {
			continue
		}
		keys := t.paneKeys()
		found := -1
		for j, candidate := range keys {
			if candidate == key {
				found = j
				break
			}
		}
		if found < 0 {
			return
		}
		if a.searchKey == key {
			a.closeSearch()
			a.searchKey = ""
		}
		a.cancelAttempt(key)
		a.stopReconnect(key)
		delete(a.paneStates, key)
		delete(a.paneTitles, key)
		if term := a.terms[key]; term != nil {
			_ = term.Close()
			delete(a.terms, key)
		}
		if conn := a.conns[key]; conn != nil {
			_ = conn.Close()
			delete(a.conns, key)
		}
		delete(a.secrets, key)
		delete(a.secrets, key+"#passphrase")
		a.stopTunnelsFor(key)
		a.closeFilePanel(key)
		nextKeys := slices.Delete(slices.Clone(keys), found, found+1)
		tabs := slices.Clone(a.tabs.Peek())
		tabs[i].panes = nextKeys
		if len(nextKeys) == 0 {
			a.closeTab(i)
			return
		}
		if tabs[i].paneIdx >= len(nextKeys) {
			tabs[i].paneIdx = len(nextKeys) - 1
		}
		a.tabs.Set(tabs)
		a.rev.Set(a.rev.Peek() + 1)
		if term := a.terms[tabs[i].activePane()]; term != nil {
			term.Focus()
		}
		return
	}
}

func (a *app) closeCurrentPane() {
	tab, key, ok := a.currentPane()
	if !ok {
		return
	}
	if len(tab.paneKeys()) > 1 && tab.paneIdx > 0 {
		a.closePane(key)
		return
	}
	a.closeTabByKey(tab.key)
}

// tree returns the sidebar tree filtered by the search query.
func (a *app) tree() []treeNode {
	q := strings.ToLower(strings.TrimSpace(a.query.Peek()))
	a.rev.Get()
	hosts := a.hosts.Get()
	groups := a.groups.Get()
	slices.SortStableFunc(hosts, func(x, y model.Host) int {
		if x.Sort != y.Sort {
			return x.Sort - y.Sort
		}
		return strings.Compare(strings.ToLower(x.Label()), strings.ToLower(y.Label()))
	})
	groupNames := make(map[string]string, len(groups))
	for _, g := range groups {
		groupNames[g.ID] = g.Name
	}
	match := func(h model.Host) bool {
		if q == "" {
			return true
		}
		text := h.Name + " " + h.Addr + " " + h.User + " " + groupNames[h.GroupID] + " " +
			h.Environment + " " + h.Project + " " + h.Notes + " " + strings.Join(h.Tags, " ")
		return strings.Contains(strings.ToLower(text), q)
	}
	var roots []treeNode
	for _, g := range groups {
		n := treeNode{key: "f:" + g.ID, name: g.Name, folder: true}
		for i := range hosts {
			h := hosts[i]
			if h.GroupID != g.ID || !match(h) {
				continue
			}
			n.kids = append(n.kids, treeNode{key: h.ID, name: h.Label(), host: &h})
		}
		if len(n.kids) > 0 {
			roots = append(roots, n)
		}
	}
	var loose []treeNode
	for i := range hosts {
		h := hosts[i]
		if h.GroupID != "" || !match(h) {
			continue
		}
		loose = append(loose, treeNode{key: h.ID, name: h.Label(), host: &h})
	}
	if len(loose) > 0 {
		roots = append(roots, treeNode{key: "f:__loose", name: uiT244, folder: true, kids: loose})
	}
	var out []treeNode
	for _, n := range roots {
		if len(n.kids) > 0 {
			out = append(out, n)
		}
	}
	return out
}

func (a *app) sessionCount() int {
	n := 0
	for _, root := range a.tree() {
		n += len(root.kids)
	}
	return n
}

func (a *app) onlineCount() int {
	n := 0
	for _, t := range a.tabs.Peek() {
		if t.local {
			continue
		}
		for _, key := range t.paneKeys() {
			if a.tabState(key).status == "connected" {
				n++
			}
		}
	}
	return n
}

func (a *app) termFor(key string) *terminal.Terminal {
	return a.terms[key]
}

func (a *app) currentPaneTerm() *terminal.Terminal {
	_, key, ok := a.currentPane()
	if !ok {
		return nil
	}
	return a.terms[key]
}

func (a *app) startConnect(key string) {
	if t := a.terms[key]; t != nil {
		select {
		case <-t.Done(): // Keep the last frame during a short reconnect.
		default:
			return
		}
	}
	tabKey, _ := pane.Parse(key)
	if tab, ok := a.tabByKey(tabKey); ok && tab.local {
		a.startLocalShell(key)
		return
	}
	if a.terms[key] == nil && a.tabState(key).status == "connecting" {
		return
	}
	h, ok := a.hostByKey(tabKey)
	if !ok {
		return
	}
	a.mu.Lock()
	if a.attempts[key] != nil {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	attempt := &connectAttempt{ctx: ctx, cancel: cancel}
	a.attempts[key] = attempt
	a.mu.Unlock()
	a.setPaneStatus(tabKey, key, "connecting", "")
	cols, rows := a.termSize()
	prompt := func(kind, message string) (string, error) {
		return a.askPrompt(attempt.ctx, key, kind, message)
	}
	go func() {
		credentialID := h.ID
		if credentialID == "" {
			credentialID = tabKey
		}
		secret := a.sessionCredential(key, credentialID, "", "#password")
		certificate, certErr := a.certificateForConnect(h)
		if certErr != nil {
			mygo.RunOnMain(func() { a.finishAttempt(key, attempt, "failed", certErr.Error()) })
			return
		}
		passphraseSuffix := ""
		if h.Auth == model.AuthKey {
			passphraseSuffix = "#passphrase"
		}
		passphrase := a.sessionCredential(key, credentialID, "#passphrase", passphraseSuffix)
		if h.Auth == model.AuthPassword && secret == "" {
			v, err := a.askPrompt(attempt.ctx, key, "password", fmt.Sprintf(uiT011, h.User, h.Addr))
			if err != nil {
				mygo.RunOnMain(func() { a.finishAttempt(key, attempt, "failed", err.Error()) })
				return
			}
			secret = v
		}
		timeout := time.Duration(a.settings().ConnectSecs) * time.Second
		dialCtx, cancelDial := context.WithTimeout(attempt.ctx, timeout)
		defer cancelDial()
		start := time.Now()
		conn, err := sshx.Dial(dialCtx, sshx.DialOptions{
			Host:            h,
			Password:        secret,
			Passphrase:      passphrase,
			Identity:        a.identityFor(h),
			Certificate:     certificate,
			HostKey:         a.hostKeyChecker(attempt.ctx, key),
			Prompt:          prompt,
			Agent:           true,
			AgentForwarding: h.AgentForwarding || a.settings().AgentForwarding,
			Timeout:         timeout,
			Keepalive:       time.Duration(a.settings().KeepaliveSecs) * time.Second,
			Cols:            cols,
			Rows:            rows,
		})
		if err != nil {
			// A failed attempt must not pin a bad password or passphrase in
			// memory: the retry path prompts again instead of immediately
			// replaying the same rejected secret.
			a.setSecret(key, "")
			a.setSecret(key+"#passphrase", "")
			log.Printf("event=connect.fail host_id=%s session_id=%s stage=dial category=%s address=%s err=%v",
				h.ID, key, errorCategory(err), h.Address(), err)
			mygo.RunOnMain(func() { a.finishAttempt(key, attempt, "failed", friendlySSHError(err)) })
			return
		}
		latency := int(time.Since(start).Milliseconds())
		mygo.RunOnMain(func() {
			if !a.ownsAttempt(key, attempt) {
				_ = conn.Close()
				return
			}
			a.mu.Lock()
			delete(a.attempts, key)
			a.conns[key] = conn
			a.mu.Unlock()
			cfg := a.settings()
			captured := terminalx.NewCommandCapture(conn, func(command string) {
				a.recordTerminalCommand(key, command)
			})
			t, err := terminal.New(terminalx.Options(terminalx.Policy{
				Settings:      cfg,
				Theme:         a.terminalTheme(),
				Font:          terminal.Font{Family: cfg.FontFamily, Size: cfg.FontSize},
				NoExitMessage: true,
				OnTitle: func(title string) {
					a.terminalTitleChanged(key, title)
				},
				OnPwd: func(dir string) {
					a.terminalDirectoryChanged(key, dir)
				},
				OnExit: func(code int) {
					mygo.RunOnMain(func() { a.terminalExited(key, code) })
				},
				OnFocus: func(on bool) {
					if on {
						a.setActivePane(key)
					}
				},
				OnCopy: func(text string, source terminal.CopySource) {
					mygo.RunOnMain(func() {
						if source == terminal.CopyProgram {
							ui.Current().Toast(uiT301)
						}
					})
				},
				OpenLink: func(link string) bool {
					return a.requestLink(link)
				},
				OnSearch: func(st terminal.SearchStatus) {
					a.searchRes.Set(st)
				},
				OnClipboardRequest: func(req terminal.ClipboardRequest) {
					if a.settings().OSC52Read == model.OSC52Ask {
						r := req
						a.clipPrompt.Set(&r)
					}
				},
				Conn: captured,
			}))
			if err != nil {
				_ = captured.Close()
				a.setPaneStatus(tabKey, key, "failed", err.Error())
				return
			}
			old := a.terms[key]
			a.terms[key] = t
			if old != nil && old != t {
				_ = old.Close()
			}
			a.setPaneStatus(tabKey, key, "connected", "")
			t.Focus()
			tabs := slices.Clone(a.tabs.Peek())
			if key == tabKey {
				for i := range tabs {
					if tabs[i].key == tabKey {
						tabs[i].latency = latency
					}
				}
			} else {
				state := a.paneStates[key]
				state.latency = latency
				a.paneStates[key] = state
			}
			a.tabs.Set(tabs)
			a.rev.Set(a.rev.Peek() + 1)
			a.noteConnected(key)
			if !a.isTransient(tabKey) && (h.LastConnectedAt.IsZero() || time.Since(h.LastConnectedAt) > time.Second) {
				h.LastConnectedAt = time.Now()
				if a.store != nil {
					_ = a.store.PutHost(h)
				}
				a.refreshStore()
			}
			go func() {
				<-t.Done()
				mygo.RunOnMain(func() { a.terminalEnded(key, t, h) })
			}()
			if key != tabKey {
				mygo.RunOnMain(func() { a.terminalTitleChanged(key, h.Label()) })
			}
		})
	}()
}

func (a *app) terminalEnded(key string, t *terminal.Terminal, h model.Host) {
	tabKey, paneIndex := pane.Parse(key)
	a.mu.Lock()
	delete(a.conns, key)
	a.mu.Unlock()
	a.closeFilePanel(key)
	message := a.exitMessage(t.ExitCode())
	a.setPaneStatus(tabKey, key, "disconnected", message)
	reconnect := a.settings().Reconnect && !a.isTransient(tabKey)
	if a.terms[key] == t && !reconnect {
		delete(a.terms, key)
	}
	if paneIndex == 0 {
		tabs := slices.Clone(a.tabs.Peek())
		for i := range tabs {
			if tabs[i].key == tabKey {
				tabs[i].exitCode = t.ExitCode()
			}
		}
		a.tabs.Set(tabs)
	} else {
		state := a.paneStates[key]
		state.exitCode = t.ExitCode()
		a.paneStates[key] = state
	}
	a.rev.Set(a.rev.Peek() + 1)
	a.scheduleReconnect(key)
}

func (a *app) recordTerminalCommand(key, command string) {
	if a.historyStore == nil || !a.settings().HistoryEnabled {
		return
	}
	tabKey, _ := pane.Parse(key)
	_ = a.historyStore.Add(model.HistoryEntry{HostID: tabKey, Command: command, Source: "terminal"}, false)
}

// scheduleReconnect implements the bounded exponential backoff for a tab
// whose established session ended. Canceling the tab or disabling the
// setting stops the timer; the maximum is shown as a manual retry state.
func (a *app) scheduleReconnect(key string) {
	cfg := a.settings()
	tabKey, _ := pane.Parse(key)
	if !cfg.Reconnect || a.isTransient(tabKey) {
		return
	}
	a.mu.Lock()
	tries := a.retryCount[key]
	if tries >= cfg.ReconnectMax {
		if t := a.terms[key]; t != nil {
			select {
			case <-t.Done():
				delete(a.terms, key)
			default:
			}
		}
		a.mu.Unlock()
		a.setPaneStatus(tabKey, key, "failed", uiT323)
		return
	}
	tries++
	a.retryCount[key] = tries
	gen := a.retryGen[key] + 1
	a.retryGen[key] = gen
	if t := a.retryTimers[key]; t != nil {
		t.Stop()
	}
	delay := time.Duration(cfg.ReconnectBaseSecs) * time.Second
	for i := 1; i < tries && delay < 30*time.Second; i++ {
		delay *= 2
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	a.setPaneStatus(tabKey, key, "connecting", fmt.Sprintf(uiT376, delay.Round(time.Second), tries))
	a.retryTimers[key] = time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			a.mu.Lock()
			current := a.retryGen[key] == gen
			if current {
				delete(a.retryTimers, key)
			}
			a.mu.Unlock()
			if !current {
				return
			}
			a.setPaneStatus(tabKey, key, "", "")
			a.startConnect(key)
		})
	})
	a.mu.Unlock()
}

func (a *app) noteConnected(key string) {
	a.mu.Lock()
	a.retryCount[key] = 0
	a.retryGen[key]++
	if t := a.retryTimers[key]; t != nil {
		t.Stop()
		delete(a.retryTimers, key)
	}
	a.mu.Unlock()
}

func (a *app) stopReconnect(key string) {
	a.mu.Lock()
	if t := a.retryTimers[key]; t != nil {
		t.Stop()
		delete(a.retryTimers, key)
	}
	a.retryGen[key]++
	delete(a.retryCount, key)
	a.mu.Unlock()
}

func (a *app) ownsAttempt(key string, attempt *connectAttempt) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.attempts[key] == attempt
}

func (a *app) finishAttempt(key string, attempt *connectAttempt, status, errText string) {
	if !a.ownsAttempt(key, attempt) {
		return
	}
	a.mu.Lock()
	if a.attempts[key] == attempt {
		delete(a.attempts, key)
	}
	a.mu.Unlock()
	attempt.cancel()
	a.setTabStatus(key, status, errText)
}

func (a *app) cancelAttempt(key string) {
	a.stopReconnect(key)
	a.mu.Lock()
	attempt := a.attempts[key]
	if attempt != nil {
		delete(a.attempts, key)
	}
	a.mu.Unlock()
	if attempt != nil {
		attempt.cancel()
	}
}

func (a *app) identityFor(h model.Host) string {
	path := h.KeyPath
	if path == "" {
		path = "~/.ssh/id_ed25519"
	}
	path, err := credential.ExpandPath(path)
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func (a *app) certificateFor(h model.Host) (string, error) {
	explicit := strings.TrimSpace(h.CertPath)
	path := explicit
	if path == "" {
		keyPath := strings.TrimSpace(h.KeyPath)
		if keyPath == "" {
			keyPath = "~/.ssh/id_ed25519"
		}
		path = keyPath + "-cert.pub"
	}
	path, err := credential.ExpandPath(path)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if explicit == "" && errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf(uiT398, err)
	}
	return string(b), nil
}

func (a *app) certificateForConnect(h model.Host) (string, error) {
	if h.Auth != model.AuthKey {
		return "", nil
	}
	return a.certificateFor(h)
}

func (a *app) getSecret(key string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.secrets[key]
}

func (a *app) setSecret(key, v string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.secrets[key] = v
}

func (a *app) sessionCredential(sessionKey, hostID, memorySuffix, keyringSuffix string) string {
	if v := a.getSecret(sessionKey + memorySuffix); v != "" {
		return v
	}
	if hostID != "" && hostID != sessionKey {
		if v := a.getSecret(hostID + memorySuffix); v != "" {
			return v
		}
	}
	if keyringSuffix == "" || a.keys == nil || !a.keys.Available() {
		return ""
	}
	accounts := []string{sessionKey + keyringSuffix}
	if hostID != "" && hostID != sessionKey {
		accounts = append(accounts, hostID+keyringSuffix)
	}
	for _, account := range accounts {
		if v, err := a.keys.Get("mterm", account); err == nil && v != "" {
			a.setSecret(sessionKey+memorySuffix, v)
			return v
		}
	}
	return ""
}

func (a *app) inheritSessionSecrets(from, hostID, to string) {
	for _, suffix := range []string{"", "#passphrase"} {
		v := a.getSecret(from + suffix)
		if v == "" && hostID != "" && hostID != from {
			v = a.getSecret(hostID + suffix)
		}
		if v != "" {
			a.setSecret(to+suffix, v)
		}
	}
}

func (a *app) hostKeyChecker(ctx context.Context, tabKey string) ssh.HostKeyCallback {
	return hostkey.NewCompatible(a.knownPath, a.knownCompat, func(host string, key ssh.PublicKey, known []ssh.PublicKey) (bool, error) {
		req := &hostKeyRequest{host: host, key: key, tabKey: tabKey, result: make(chan bool, 1)}
		a.mu.Lock()
		a.hostKeys[tabKey] = req
		a.mu.Unlock()
		refresh := func() {
			mygo.RunOnMain(func() { a.rev.Set(a.rev.Peek() + 1) })
		}
		refresh()
		remove := func() {
			a.mu.Lock()
			if a.hostKeys[tabKey] == req {
				delete(a.hostKeys, tabKey)
			}
			a.mu.Unlock()
			refresh()
		}
		select {
		case ok := <-req.result:
			remove()
			return ok, nil
		case <-ctx.Done():
			remove()
			return false, ctx.Err()
		case <-time.After(2 * time.Minute):
			remove()
			return false, errors.New(uiT309)
		}
	}).Callback
}

func (a *app) pendingHostKey(tabKey string) *hostKeyRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hostKeys[tabKey]
}

func (a *app) answerHostKey(req *hostKeyRequest, ok bool) {
	if req == nil {
		return
	}
	a.mu.Lock()
	if a.hostKeys[req.tabKey] == req {
		delete(a.hostKeys, req.tabKey)
	}
	a.mu.Unlock()
	select {
	case req.result <- ok:
	default:
	}
	a.rev.Set(a.rev.Peek() + 1)
}

func (a *app) askPrompt(ctx context.Context, tabKey, kind, message string) (string, error) {
	if !a.acquireDialog(ctx) {
		return "", ctx.Err()
	}
	defer a.releaseDialog()
	req := &promptRequest{kind: kind, title: uiT022, message: message, result: make(chan promptResult, 1)}
	mygo.RunOnMain(func() {
		a.promptVal.Set("")
		a.prompt.Set(req)
	})
	select {
	case r := <-req.result:
		mygo.RunOnMain(func() {
			if a.prompt.Peek() == req {
				a.prompt.Set(nil)
			}
		})
		if !r.ok {
			return "", errors.New(uiT275)
		}
		if kind == "passphrase" {
			a.setSecret(tabKey+"#passphrase", r.text)
		} else {
			a.setSecret(tabKey, r.text)
		}
		return r.text, nil
	case <-ctx.Done():
		mygo.RunOnMain(func() {
			if a.prompt.Peek() == req {
				a.prompt.Set(nil)
			}
		})
		return "", ctx.Err()
	case <-time.After(2 * time.Minute):
		mygo.RunOnMain(func() {
			if a.prompt.Peek() == req {
				a.prompt.Set(nil)
			}
		})
		return "", errors.New(uiT310)
	}
}

func (a *app) acquireDialog(ctx context.Context) bool {
	select {
	case a.dialogGate <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (a *app) releaseDialog() {
	<-a.dialogGate
}

func friendlySSHError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unable to authenticate"):
		return uiT326
	case strings.Contains(msg, "connection refused"):
		return uiT378
	case strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "deadline exceeded"):
		return uiT380
	case strings.Contains(msg, "no such host"):
		return uiT230
	case strings.Contains(msg, "host key"):
		return msg
	}
	return msg
}

func errorCategory(err error) string {
	if err == nil {
		return "none"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"):
		return "timeout"
	case strings.Contains(msg, "auth"):
		return "auth"
	case strings.Contains(msg, "host key"):
		return "hostkey"
	case strings.Contains(msg, "connection refused"):
		return "refused"
	case strings.Contains(msg, "no such host"):
		return "dns"
	default:
		return "network"
	}
}

func (a *app) settings() model.Settings {
	if a.store == nil {
		return model.DefaultSettings()
	}
	return a.store.Settings()
}

func (a *app) termSize() (int, int) {
	cfg := a.settings()
	cellW, cellH := terminalx.CellSize(cfg)
	w := int(a.winW.Peek()) - 1 - 2*cfg.PaddingX
	if !a.collapsed.Peek() {
		w -= int(a.sideW.Peek())
	}
	h := int(a.winH.Peek()) - 38 - 34 - 2*cfg.PaddingY
	if a.searchOpen.Peek() && a.searchKey != "" {
		h -= 36
	}
	if tab, ok := a.currentTab(); ok {
		if panel := a.filePanels[tab.activePane()]; panel != nil && panel.open {
			w -= int(a.filePanelW.Peek())
		}
		if len(tab.paneKeys()) > 1 {
			w = int((float32(w) - 1) * a.paneW.Peek() / 100)
			h -= 28
		}
	}
	return max(20, w/cellW), max(6, h/cellH)
}

// ---------------------------------------------------------------- styles

func (a *app) theme() *ui.Theme {
	return newYorkTheme(a.dark.Peek())
}

func (a *app) terminalTheme() *terminal.Theme {
	return newYorkTerminalTheme(a.dark.Peek())
}

func (a *app) applyTheme() {
	ctx := ui.Current()
	ctx.SetTheme(a.theme())
	if a.settings().ReduceMotion {
		ctx.SetMotion(ui.MotionReduced)
	} else {
		ctx.SetMotion(ui.MotionSystem)
	}
	th := a.terminalTheme()
	for _, t := range a.terms {
		t.SetTheme(th, nil)
	}
}

var (
	uiFont = s.Font("Noto Sans CJK SC, Noto Sans, Adwaita Sans, sans-serif")

	rootStyle = s.Of(uiFont, s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background), s.TextColor(s.Palette.Text))
	topStyle  = s.Of(s.Width(s.Fill), s.Height(38), s.Direction(s.Horizontal), s.Align(s.Stretch),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border))
	sideStyle = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(s.Palette.Border))
	muted   = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	muted12 = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	bold13  = s.Of(s.FontSize(13), s.FontWeight(s.Semibold))
	bold14  = s.Of(s.FontSize(14), s.FontWeight(s.Semibold))
	mono    = s.Font("JetBrains Mono, Noto Sans Mono CJK SC, DejaVu Sans Mono, monospace")
)

func newYorkDialogStyle(width float32) s.Attr {
	return s.Of(s.Width(width), s.Padding(20), s.Gap(14), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.14)}))
}

func dot(color s.Color) s.Attr {
	return s.Of(s.Width(7), s.Height(7), s.Radius(999), s.Background(color), s.NoShrink(true))
}

func iconStyle(size float32) s.Attr {
	return s.Of(s.Width(size), s.Height(size), s.NoShrink(true))
}

func (a *app) iconButton(icon *ui.SVG, label string, fn func()) {
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(
		s.Width(28), s.Height(26), s.Padding(0), s.NoShrink(true), s.Radius(3), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)).OnClick(fn).Children(func() {
		ui.Icon(icon).Style(iconStyle(15))
	})
}

func (a *app) topIconButton(icon *ui.SVG, label string, fn func()) {
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(
		s.Width(28), s.Height(28), s.Padding(0), s.NoShrink(true), s.Radius(3), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)).OnClick(fn).Children(func() { ui.Icon(icon).Style(iconStyle(15)) })
}

func (a *app) smallIconButton(icon *ui.SVG, label string, fn func()) {
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(
		s.Width(22), s.Height(22), s.Padding(0), s.NoShrink(true), s.Radius(3), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)).OnClick(fn).Children(func() { ui.Icon(icon).Style(iconStyle(13)) })
}

func (a *app) windowButton(icon *ui.SVG, label string, danger bool, fn func()) {
	attrs := []s.Attr{
		s.Width(44), s.Height(s.Fill), s.Padding(0), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	}
	if danger {
		attrs = append(attrs, s.Hover(s.Background(s.Palette.Danger), s.TextColor(s.Hex("#ffffff"))))
	}
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(attrs...)).OnClick(fn).Children(func() {
		ui.Icon(icon).Style(iconStyle(14))
	})
}

// ---------------------------------------------------------------- top bar

func (a *app) navButton(i int, icon *ui.SVG, label string) {
	ui.Button("").Label(label).Checked(func() bool { return a.nav.Get() == i }).Style(s.Of(
		s.Height(26), s.Padding(0, 9), s.Gap(6), s.Direction(s.Horizontal), s.Align(s.Center),
		s.Radius(3), s.Background(s.Transparent), s.BorderWidth(0, 0, 2, 0), s.BorderColor(s.Transparent), s.FontSize(11),
		s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Checked(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text), s.BorderColor(s.Palette.Accent), s.FontWeight(s.Medium)),
	)).OnClick(func() { a.nav.Set(i) }).Children(func() {
		ui.Icon(icon).Style(iconStyle(13))
		ui.Text(label).Style(listCellStyle(s.FontSize(11), s.MinWidth(0)))
	})
}

func (a *app) topBar(win *mygo.Window) {
	ui.Row().Style(topStyle, s.Dynamic(func() s.Attr {
		// The hairline separates the chrome from a non-terminal page. A
		// terminal already has its toolbar's own top border and quieter
		// canvas, so another full-width rule would only add noise.
		if a.nav.Get() != 0 {
			return s.BorderWidth(0)
		}
		return s.BorderWidth(0, 0, 1, 0)
	})).Children(func() {
		// Navigation region, aligned with the sidebar like mssh.
		ui.Row().Style(s.Of(
			s.Height(s.Fill), s.Padding(0, 4), s.Gap(2), s.Align(s.Center), s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				if a.collapsed.Get() {
					return s.Width(40)
				}
				return s.Width(s.Px(a.sideW.Get()))
			}),
		)).Children(func() {
			ui.Show(func() bool { return a.collapsed.Get() }, func() {
				a.iconButton(iconMenu, uiT157, func() { a.collapsed.Set(false) })
			}, func() {
				a.iconButton(iconMenu, uiT217, func() { a.collapsed.Set(true) })
			})
			ui.Show(func() bool { return !a.collapsed.Get() }, func() {
				ui.Row().Style(s.Of(s.Direction(s.Horizontal), s.Gap(1), s.Padding(1), s.Radius(4),
					s.Background(s.Palette.SurfaceHover))).Children(func() {
					a.navButton(0, iconDashboard, uiT188)
					a.navButton(1, iconTerminal, uiT044)
					a.navButton(2, iconMacro, uiT128)
				})
			})
		})

		a.tabStrip()

		ui.Row().Style(s.Height(s.Fill), s.Align(s.Center), s.Gap(0), s.NoShrink(true)).Children(func() {
			a.topIconButton(iconTerminal, uiT246, a.openLocalShellTab)
			ui.Row().Style(s.Height(s.Fill), s.Align(s.Center), s.Gap(2)).Children(func() {
				ui.Dynamic(func() {
					themeIcon, themeLabel := iconSun, uiT084
					if !a.dark.Get() {
						themeIcon, themeLabel = iconMoon, uiT085
					}
					a.topIconButton(themeIcon, themeLabel, func() { a.toggleTheme() })
				})
				a.topIconButton(iconSettings, uiT329, a.openSettings)
			})
			a.windowButton(iconMinus, uiT241, false, func() { win.Minimize() })
			a.windowButton(iconSquare, uiT239, false, func() { win.ToggleMaximize() })
			a.windowButton(iconX, uiT067, true, func() { win.Close() })
		})
	})
}

// sessionToolbar is scoped to the active terminal tab. It follows the tab's
// connection identity and only exists while there is an active session, like
// mssh's per-terminal toolbar, rather than being part of the window chrome.
func (a *app) sessionToolbar(tab tabItem) {
	ui.Row().Label(uiT442).Tooltip(uiT443).Style(s.Of(
		s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Gap(4), s.Direction(s.Horizontal), s.Align(s.Center),
		s.NoShrink(true), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
	)).Children(func() {
		icon := iconServer
		if tab.local {
			icon = iconTerminal
		}
		ui.Icon(icon).Style(iconStyle(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(a.sessionToolbarLabel(tab)).Style(listCellStyle(
			s.MinWidth(0), s.MaxWidth(360), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
		)).Tooltip(tab.title)
		ui.Box().Style(dot(func() s.Color {
			switch a.tabState(tab.activePane()).status {
			case "connected":
				return s.Palette.Success
			case "connecting":
				return s.Palette.Warning
			case "failed":
				return s.Palette.Danger
			}
			return s.Palette.TextMuted
		}()))
		ui.Spacer()
		ui.Show(func() bool { return a.winW.Get() >= a.sideW.Get()+760 }, func() {
			a.topIconButton(iconCopy, uiT124, a.copyTerminalSelection)
			a.topIconButton(iconPaste, uiT314, a.pasteIntoTerminal)
			a.topIconButton(iconClear, uiT264, a.clearActiveTerminal)
			a.topIconButton(iconSearch, uiT115, a.searchTerminal)
			a.topIconButton(iconHistory, uiT112, a.openHistory)
			a.topIconButton(iconFiles, uiT221, func() { a.openSFTP() })
			a.topIconButton(iconTunnel, uiT307, func() { a.openTunnel() })
			a.topIconButton(iconSplit, uiT104, a.splitCurrentTab)
		})
		ui.Button("").Label(uiT237).Tooltip(uiT237).Style(s.Of(
			s.Width(28), s.Height(28), s.Padding(0), s.NoShrink(true), s.Radius(3), s.Align(s.Center), s.Justify(s.Center),
			s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		)).PopoverMenuButton(func(m *ui.Menu) {
			m.Item(uiT123).OnClick(a.copyTerminalSelection)
			m.Item(uiT313).OnClick(a.pasteIntoTerminal)
			m.Item(uiT263).OnClick(a.clearActiveTerminal)
			m.Item(uiT114).OnClick(a.searchTerminal)
			m.Separator()
			m.Item(uiT112).OnClick(a.openHistory)
			m.Item(uiT021).OnClick(func() { a.openSFTP() })
			m.Item(uiT307).OnClick(func() { a.openTools("tunnel") })
			m.Separator()
			m.Item(uiT104).OnClick(a.splitCurrentTab)
			m.Item(uiT073).OnClick(a.closeCurrentPane)
		}).Children(func() { ui.Icon(iconMore).Style(iconStyle(15)) })
	})
}

func (a *app) sessionToolbarLabel(tab tabItem) string {
	if tab.local {
		return tab.title
	}
	if host, ok := a.hostByKey(tab.key); ok && host.User != "" && host.Addr != "" {
		return host.User + "@" + host.Address()
	}
	return tab.title
}

func (a *app) copyTerminalSelection() {
	term := a.currentPaneTerm()
	if term == nil {
		ui.Current().Toast(uiT337)
		return
	}
	if term.CopySelection() {
		ui.Current().Toast(uiT166)
		return
	}
	ui.Current().Toast(uiT316)
}

func (a *app) pasteIntoTerminal() {
	term := a.currentPaneTerm()
	if term == nil {
		ui.Current().Toast(uiT337)
		return
	}
	d, err := mygo.Clipboard.Read(mygotransfer.Text)
	if err != nil {
		ui.Current().Toast(uiT095)
		return
	}
	b, err := d.Read(mygotransfer.Text)
	if err != nil || len(b) == 0 {
		ui.Current().Toast(uiT095)
		return
	}
	term.Paste(string(b))
}

func (a *app) clearActiveTerminal() {
	if t := a.currentPaneTerm(); t != nil {
		t.ClearScreen()
	}
}

func (a *app) searchTerminal() {
	_, key, ok := a.currentPane()
	if !ok || a.termFor(key) == nil {
		ui.Current().Toast(uiT338)
		return
	}
	a.searchKey = key
	a.searchText.Set("")
	a.searchRes.Set(terminal.SearchStatus{})
	a.searchOpen.Set(true)
}

func (a *app) runSearch(text string) {
	a.searchText.Set(text)
	t := a.terms[a.searchKey]
	if t == nil {
		return
	}
	if strings.TrimSpace(text) == "" {
		t.EndSearch()
		a.searchRes.Set(terminal.SearchStatus{})
		return
	}
	if st := a.searchRes.Peek(); st.Text == text && st.Total > 0 {
		t.SearchNext()
		return
	}
	t.Search(text)
}

func (a *app) searchNext() {
	if t := a.terms[a.searchKey]; t != nil {
		t.SearchNext()
	}
}

func (a *app) searchPrevious() {
	if t := a.terms[a.searchKey]; t != nil {
		t.SearchPrevious()
	}
}

func (a *app) closeSearch() {
	key := a.searchKey
	if t := a.terms[a.searchKey]; t != nil {
		t.EndSearch()
	}
	a.searchRes.Set(terminal.SearchStatus{})
	a.searchOpen.Set(false)
	a.searchKey = ""
	if t := a.terms[key]; t != nil {
		t.Focus()
	}
}

func (a *app) toggleTheme() {
	a.dark.Set(!a.dark.Peek())
	a.applyTheme()
}

func (a *app) tabStrip() {
	ui.Row().Style(s.Of(s.Height(s.Fill), s.Align(s.End), s.Gap(0), s.Padding(4, 4, 0, 2),
		s.Grow(1), s.MinWidth(0))).Children(func() {
		ui.Show(func() bool { return a.tabScroll.X() > 1 }, func() {
			ui.Box().Style(s.Width(18), s.Height(24), s.NoShrink(true)).Children(func() {
				a.tabScrollButton(iconChevronLeft, -1, uiT107)
			})
		})
		ui.Row().TrackScroll(a.tabScroll).Style(s.Of(s.Direction(s.Horizontal), s.Gap(2), s.MaxWidth(s.Fill), s.MinWidth(0),
			s.Overflow(s.ScrollX), s.Align(s.End), s.NoWrap(true))).Children(func() {
			ui.For(a.tabs, func(t tabItem) string { return t.key }, func(t tabItem) { a.tabItem(t) })
		})
		a.topIconButton(iconPlus, uiT227, func() { a.openHostForm(nil) })
		ui.Show(func() bool { return a.tabScroll.X() < a.tabScroll.MaxX()-1 }, func() {
			ui.Box().Style(s.Width(18), s.Height(24), s.NoShrink(true)).Children(func() {
				a.tabScrollButton(iconChevronRight, 1, uiT106)
			})
		})
		ui.Show(func() bool { return a.tabScroll.MaxX() > tabStep }, func() {
			a.tabListButton()
		})
		// The free room after the tabs is the window's drag handle, as in
		// a browser's tab bar, so the whole blank area can move the window.
		ui.Box().Label(uiT210).Style(s.Grow(1), s.MinWidth(12), s.Height(s.Fill)).DragWindow()
	})
}

func (a *app) tabScrollButton(icon *ui.SVG, dir int, label string) {
	ui.Button("").Label(label).Tooltip(label).Style(s.Of(
		s.Width(18), s.Height(24), s.Padding(0), s.NoShrink(true), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)).OnClick(func() {
		a.tabScroll.ScrollTo(a.tabScroll.X()+float32(dir)*300, 0)
	}).Children(func() { ui.Icon(icon).Style(iconStyle(13)) })
}

func (a *app) tabListButton() {
	ui.Button("").Label(uiT064).Tooltip(uiT064).Style(s.Of(
		s.Width(26), s.Height(24), s.Padding(0), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)).PopoverMenuButton(func(m *ui.Menu) {
		tabs := a.tabs.Peek()
		if len(tabs) == 0 {
			m.Item(uiT236).Disabled(true)
			return
		}
		for i, t := range tabs {
			i, t := i, t
			m.Item(t.title).Checked(i == a.tabIdx.Peek()).OnClick(func() { a.tabIdx.Set(i) })
		}
		m.Separator()
		m.Item(uiT070).OnClick(func() { a.closeAllTabs() })
	}).Children(func() { ui.Icon(iconList).Style(iconStyle(15)) })
}

// tabItem draws one tab: a quiet chrome-colored strip at rest and a canvas
// colored, softly outlined tab while active, matching mssh's browser-like
// tab row. It grows to fit its label up to a cap so crowded strips scroll
// rather than collapsing names into single letters.
func (a *app) tabItem(t tabItem) {
	isActive := func() bool {
		tabs := a.tabs.Get()
		i := a.tabIdx.Get()
		return i >= 0 && i < len(tabs) && tabs[i].key == t.key
	}
	ui.Button("").Label(t.title).Checked(isActive).Style(s.Of(
		s.Width(140), s.Height(30), s.Padding(0, 8), s.Gap(5), s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Start),
		s.NoShrink(true), s.Radius(3), s.BorderWidth(0, 0, 2, 0), s.BorderColor(s.Transparent),
		s.Cursor(s.CursorPointer),
		s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Checked(s.Background(s.Palette.Background), s.TextColor(s.Palette.Text), s.BorderColor(s.Palette.Accent)),
	)).OnClick(func() { a.openHost(t.key) }).ContextMenu(func(m *ui.Menu) {
		m.Item(uiT122).OnClick(func() { a.duplicateTab(t.key) })
		m.Item(uiT104).OnClick(func() { a.splitTab(t.key) })
		m.Item(uiT384).OnClick(func() { a.beginRename(t.key, t.title) })
		m.Separator()
		m.Item(uiT067).OnClick(func() { a.closeTabByKey(t.key) })
		m.Item(uiT072).OnClick(func() { a.closeOtherTabs(t.key) })
		m.Item(uiT074).OnClick(func() { a.closeAllTabs() })
	}).Children(func() {
		icon := iconServer
		if t.local {
			icon = iconTerminal
		}
		ui.Icon(icon).Style(iconStyle(13), s.NoShrink(true))
		ui.Text(t.title).Style(listCellStyle(s.FontSize(12), s.MaxWidth(66))).Tooltip(t.title)
		ui.Spacer()
		ui.Box().Style(dot(func() s.Color {
			switch a.tabState(t.key).status {
			case "connected":
				return s.Palette.Success
			case "connecting":
				return s.Palette.Warning
			case "failed":
				return s.Palette.Danger
			}
			return s.Palette.TextMuted
		}()))
		a.tabCloseButton(t.key, t.title)
	})
}

func (a *app) duplicateTab(key string) {
	if tab, ok := a.tabByKey(key); ok && tab.local {
		a.openLocalShellTab()
		return
	}
	id, ok := a.duplicateHostForTab(key)
	if !ok {
		return
	}
	a.openHost(id)
}

func (a *app) duplicateHostForTab(key string) (string, bool) {
	h, ok := a.hostByKey(key)
	if !ok {
		return "", false
	}
	id := store.NewID("dup")
	h.Name = h.Label() + uiT001
	a.inheritSessionSecrets(key, h.ID, id)
	a.transientHosts[id] = h
	return id, true
}

func (a *app) beginRename(key, title string) {
	a.renameKey = key
	a.renameText.Set(title)
	a.renameOpen.Set(true)
}

func (a *app) submitRename() {
	title := strings.TrimSpace(a.renameText.Peek())
	if title == "" {
		return
	}
	tabs := slices.Clone(a.tabs.Peek())
	for i := range tabs {
		if tabs[i].key == a.renameKey {
			tabs[i].title = title
			tabs[i].manualTitle = true
		}
	}
	a.tabs.Set(tabs)
	a.rev.Set(a.rev.Peek() + 1)
	a.persistSessions()
	a.renameOpen.Set(false)
}

func (a *app) renameDialog() {
	ui.Dialog(a.renameOpen, func(panel ui.Element) {
		panel.Style(newYorkDialogStyle(420))
		ui.Text(uiT387).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.TextInput(a.renameText).Placeholder(uiT254).OnSubmit(a.submitRename).
			Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.renameOpen.Set(false) })
			ui.PrimaryButton(uiT050).OnClick(a.submitRename)
		})
	})
}

func (a *app) linkDialog() {
	ui.DialogFor(a.linkPrompt, func(link string, panel ui.Element) {
		panel.Style(newYorkDialogStyle(480))
		ui.Text(uiT196).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(link).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono,
			s.FontSize(11), s.TextColor(s.Palette.Text))).Tooltip(link)
		ui.Text(uiT101).Style(muted12)
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.linkPrompt.Set("") })
			ui.PrimaryButton(uiT192).OnClick(func() {
				target, err := security.HTTPURL(link)
				if err == nil {
					ui.Current().OpenURL(target)
				}
				a.linkPrompt.Set("")
			})
		})
	})
}

func (a *app) closeTabByKey(key string) {
	for i, t := range a.tabs.Peek() {
		if t.key == key {
			a.closeTab(i)
			return
		}
	}
}

func (a *app) closeOtherTabs(key string) {
	if a.searchOpen.Peek() && a.searchKey != key {
		a.closeSearch()
	}
	tabs := a.tabs.Peek()
	next := make([]tabItem, 0, len(tabs))
	for _, t := range tabs {
		if t.key == key {
			next = append(next, t)
			continue
		}
		for _, paneKey := range t.paneKeys() {
			a.cancelAttempt(paneKey)
			a.stopReconnect(paneKey)
			delete(a.paneStates, paneKey)
			delete(a.paneTitles, paneKey)
			if term := a.terms[paneKey]; term != nil {
				_ = term.Close()
				delete(a.terms, paneKey)
			}
			if conn := a.conns[paneKey]; conn != nil {
				_ = conn.Close()
				delete(a.conns, paneKey)
			}
			delete(a.secrets, paneKey)
			delete(a.secrets, paneKey+"#passphrase")
			a.stopTunnelsFor(paneKey)
			a.closeFilePanel(paneKey)
			delete(a.tunnelMgr, paneKey)
		}
	}
	a.tabs.Set(next)
	a.tabIdx.Set(0)
	a.selected.Set(next[0].key)
	a.persistSessions()
}

func (a *app) closeAllTabs() {
	if len(a.tabs.Peek()) == 0 {
		return
	}
	if a.settings().ConfirmCloseAll {
		a.closeAllOpen.Set(true)
		return
	}
	a.forceCloseAllTabs()
}

func (a *app) forceCloseAllTabs() {
	for i := len(a.tabs.Peek()) - 1; i >= 0; i-- {
		a.closeTab(i)
	}
}

func (a *app) closeAllDialog() {
	ui.AlertDialog(a.closeAllOpen, uiT071, uiT191,
		ui.AlertButton{Label: uiT098},
		ui.AlertButton{Label: uiT063, Destructive: true, OnClick: a.forceCloseAllTabs},
	)
}

func (a *app) tabCloseButton(key, title string) {
	ui.Button("").Label(uiT068 + title).Style(s.Of(
		s.Width(16), s.Height(16), s.Radius(4), s.Padding(0), s.Align(s.Center), s.Justify(s.Center),
		s.NoShrink(true), s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
	)).OnClick(func() {
		for i, t := range a.tabs.Peek() {
			if t.key == key {
				a.closeTab(i)
				return
			}
		}
	}).Children(func() { ui.Icon(iconX).Style(iconStyle(10)) })
}

// ---------------------------------------------------------------- sidebar

func (a *app) sidebar() {
	ui.Column().Style(sideStyle).Children(func() {
		ui.Show(func() bool { return a.nav.Get() == 0 }, func() {
			a.sidebarHeading(uiT188, uiT349)
			ui.Divider()
			ui.Column().Style(s.Padding(6), s.Grow(1)).Children(func() {
				a.overviewNav()
				ui.Spacer()
				ui.Divider()
				ui.Row().Style(s.Padding(4)).Children(func() {
					ui.Button("").Label(uiT359).Style(s.Of(
						s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(8), s.Direction(s.Horizontal),
						s.Justify(s.Start), s.Radius(6), s.Background(s.Transparent), s.BorderWidth(0),
						s.TextColor(s.Palette.TextMuted), s.FontSize(12), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
					)).OnClick(func() { a.nav.Set(1) }).Children(func() {
						ui.Icon(iconChevronLeft).Style(iconStyle(14))
						ui.Text(uiT359).Style(s.FontSize(12))
					})
				})
			})
		}, func() {
			ui.Show(func() bool { return a.nav.Get() == 2 }, func() {
				a.sidebarHeading(uiT128, uiT183)
				ui.Divider()
				ui.Column().Style(s.Padding(8), s.Grow(1)).Children(func() {
					a.macroPanel()
				})
			}, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Row().Style(
						s.Padding(4),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(s.Palette.Border),
					).Children(func() {
						ui.SearchField(a.query).Placeholder(uiT216).Label(uiT215).Style(s.Of(
							s.Width(s.Fill), s.Height(30), s.FontSize(12), s.Padding(4, 26, 4, 28),
							s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong), s.Radius(3)))
					})
					ui.Row().Style(
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Padding(2, 8),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(s.Palette.Border),
					).Children(func() {
						ui.Text(func() string {
							if strings.TrimSpace(a.query.Get()) == "" {
								return fmt.Sprintf(uiT066, a.sessionCount())
							}
							return fmt.Sprintf(uiT096, a.sessionCount())
						}).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
						ui.Spacer()
						ui.Show(func() bool { return strings.TrimSpace(a.query.Get()) != "" }, func() {
							ui.Text(uiT441).Style(s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
						})
					})
					ui.Column().Style(s.Padding(4), s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Row().Style(
							s.Direction(s.Horizontal),
							s.Align(s.Center),
							s.Padding(2, 4),
						).Children(func() {
							ui.Text(uiT045).Style(s.Of(
								s.FontSize(12),
								s.FontWeight(s.Medium),
								s.TextColor(s.Palette.TextMuted),
							))
						}).ContextMenu(func(m *ui.Menu) {
							m.Item(uiT311).OnClick(func() {
								a.groupEditID = ""
								a.groupNewName.Set("")
								a.groupOpen.Set(true)
							})
						})
						a.sessionTree()
					})
				})
			})
		})
	})
}

func (a *app) sidebarHeading(title, subtitle string) {
	ui.Column().Style(s.Padding(14, 12), s.Gap(3)).Children(func() {
		ui.Text(title).Style(s.Of(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text)))
		ui.Text(subtitle).Style(muted)
	})
}

func (a *app) sessionTree() {
	ui.Dynamic(func() {
		query := strings.TrimSpace(a.query.Get())
		roots := a.tree()
		if len(roots) == 0 {
			empty := uiT440
			if query != "" {
				empty = uiT259
			}
			ui.Column().Style(s.Padding(8, 4)).Children(func() {
				ui.Text(empty).Style(muted12)
			})
			return
		}
		expanded := a.expanded
		if query != "" {
			revealed := ui.NewSet[string]()
			for _, root := range roots {
				if root.folder {
					revealed.Add(root.key)
				}
			}
			expanded = revealed
		}
		tree := ui.Tree[treeNode, string, func() []treeNode](func() []treeNode { return roots },
			func(n treeNode) string { return n.key },
			func(n treeNode) []treeNode { return n.children() },
			func(n treeNode, r ui.TreeRow) {
				if n.folder {
					ui.Icon(iconFolder).Style(iconStyle(13), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
					ui.Text(n.name).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.TextColor(s.Palette.Text))).Tooltip(n.name)
					r.Element().OnDrop(func(id string, _ ui.Point) { a.moveHostToGroupKey(id, n.key) })
					r.Element().ContextMenu(func(m *ui.Menu) {
						m.Item(uiT227).OnClick(func() {
							a.openHostForm(nil)
							if n.key == "f:__loose" {
								a.form.group.Set("")
							} else {
								a.form.group.Set(n.name)
							}
						})
						if n.key != "f:__loose" {
							id := strings.TrimPrefix(n.key, "f:")
							m.Item(uiT319).OnClick(func() {
								a.groupEditID = id
								a.groupNewName.Set(n.name)
								a.groupOpen.Set(true)
							})
							m.Item(uiT088).Danger().OnClick(func() {
								a.groupDeleteID = id
								a.groupTarget.Set(uiT244)
								a.groupDeleteOpen.Set(true)
							})
						}
						m.Separator()
						m.Item(uiT311).OnClick(func() {
							a.groupEditID = ""
							a.groupNewName.Set("")
							a.groupOpen.Set(true)
						})
					})
					return
				}
				h := n.host
				port := h.Port
				if port == 0 {
					port = 22
				}
				tooltip := uiT039 + "：" + h.Addr + "\n" + uiT304 + "：" + fmt.Sprint(port) + "\n" + uiT276 + "：" + h.User
				r.Element().Tooltip(tooltip)
				ui.Icon(iconServer).Style(iconStyle(13), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
				ui.Text(h.Label()).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.TextColor(s.Palette.Text))).Tooltip(h.Label())
				r.Element().Drag(h.ID)
				r.Element().OnDrop(func(src string, _ ui.Point) { a.reorderHost(src, h.ID) })
				r.Element().OnClick(func() { a.openHost(h.ID) })
				r.Element().ContextMenu(func(m *ui.Menu) {
					m.Item(uiT195).OnClick(func() { a.openHost(h.ID) })
					m.Item(uiT120).OnClick(func() { a.duplicateHost(*h) })
					m.Item(uiT125).OnClick(func() {
						mygo.Clipboard.WriteText(h.User + "@" + h.Addr + ":" + fmt.Sprint(h.Port))
						ui.Current().Toast(uiT164 + h.User + "@" + h.Addr)
					})
					m.Separator()
					m.Item(uiT321).OnClick(func() { a.openHostForm(h) })
					m.Item(uiT090).OnClick(func() { a.deleteHost(h.ID) })
				})
			},
		)
		tree.Prefix(func(r ui.TreeRow) {
			if depth := r.Depth(); depth > 0 {
				ui.Box().Style(s.Width(float32(depth)*10), s.NoShrink(true))
			}
			if r.HasChildren() {
				r.Arrow().Style(
					s.Width(14),
					s.Height(14),
					s.NoShrink(true),
					s.TextColor(s.Palette.TextMuted),
				).Children(func() {
					ui.Dynamic(func() {
						if r.Expanded() {
							ui.Icon(iconChevronDown).Style(iconStyle(14))
						} else {
							ui.Icon(iconChevronRight).Style(iconStyle(14))
						}
					})
				})
			}
		})
		tree.Select(a.selected).Expanded(expanded).
			OnActivate(func(n treeNode) {
				if n.folder {
					if expanded.Has(n.key) {
						expanded.Delete(n.key)
					} else {
						expanded.Add(n.key)
					}
					return
				}
				if n.host != nil {
					a.openHost(n.host.ID)
				}
			}).
			RowHeight(24).
			RowLabel(func(n treeNode) string { return n.name }).
			Label(uiT045).Style(s.Width(s.Fill), s.Grow(1))
		tree.RowStyle(listRowStyle(s.Of(
			s.Direction(s.Horizontal),
			s.Align(s.Center),
			s.Gap(4),
			s.Padding(0, 4),
			s.Radius(3),
			s.BorderWidth(0),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		)))
		tree.SelectionColor(s.Palette.SurfacePressed)
	})
}

func (a *app) overviewNav() {
	items := []struct {
		icon  *ui.SVG
		label string
	}{
		{iconServer, uiT044},
		{iconKey, uiT139},
		{iconTunnel, uiT395},
		{iconShield, uiT159},
	}
	ui.Column().Style(s.Gap(2)).Children(func() {
		for i, it := range items {
			it := it
			i := i
			ui.Button("").Label(it.label).Checked(func() bool { return a.overview.Get() == i }).Style(s.Of(
				s.Width(s.Fill), s.Height(30), s.Padding(0, 10), s.Gap(8), s.Direction(s.Horizontal),
				s.Justify(s.Start), s.Radius(3), s.Background(s.Transparent), s.BorderWidth(0, 0, 0, 2), s.BorderColor(s.Transparent),
				s.TextColor(s.Palette.TextMuted), s.FontSize(12), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Checked(s.Background(s.Palette.Selection), s.TextColor(s.Palette.Text), s.BorderColor(s.Palette.Accent)),
			)).OnClick(func() {
				switch it.label {
				case uiT139:
					a.openKeyManagement()
				case uiT159:
					a.openTrustedHosts()
				default:
					a.overview.Set(i)
				}
			}).Children(func() {
				ui.Icon(it.icon).Style(iconStyle(14))
				ui.Text(it.label).Style(s.FontSize(12))
			})
		}
	})
}

func (a *app) macroPanel() {
	if a.macroMgr == nil {
		return
	}
	ui.Column().Style(s.Gap(2)).Children(func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(2, 4)).Children(func() {
			ui.Text(uiT182).Style(s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
			ui.Spacer()
			a.smallIconButton(iconPlus, uiT228, func() { a.openMacroForm("") })
		})
		for _, m := range a.macroMgr.List() {
			m := m
			ui.Button("").Label(m.Name).Style(listRowStyle(s.Of(
				s.Width(s.Fill), s.Height(34), s.Padding(0, 8), s.Gap(8), s.Direction(s.Horizontal),
				s.Align(s.Center), s.Justify(s.Start), s.Radius(6), s.Background(s.Transparent),
				s.BorderWidth(0), s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
			))).OnClick(func() { a.runMacro(m.Command) }).ContextMenu(func(menu *ui.Menu) {
				menu.Item(uiT358).OnClick(func() { a.runMacro(m.Command) })
				menu.Item(uiT319).OnClick(func() { a.openMacroForm(m.ID) })
				menu.Item(uiT088).OnClick(func() {
					a.macroMgr.Remove(m.ID)
					_ = a.store.SaveMacros(a.macroMgr.List())
				})
			}).Children(func() {
				ui.Icon(iconTerminal).Style(iconStyle(13), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
				ui.Text(m.Name).Style(listGrowCellStyle(1, 0, s.FontSize(12), s.TextColor(s.Palette.Text))).Tooltip(m.Name)
				if m.Dangerous {
					ui.Icon(iconShield).Style(iconStyle(11), s.NoShrink(true), s.TextColor(s.Palette.Warning))
				}
				if m.Shortcut != "" {
					ui.Badge(m.Shortcut).Style(s.Of(s.FontSize(9), s.Padding(0, 4), s.Background(s.Palette.Background),
						s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
				}
			})
		}
	})
}

// ---------------------------------------------------------------- workspace

func (a *app) workspace() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Show(func() bool { return a.nav.Get() != 0 }, func() {
			a.terminalWorkspace()
		}, func() {
			ui.Dynamic(func() {
				switch a.overview.Get() {
				case 1:
					a.keyManagementPage()
				case 3:
					a.trustedHostsPage()
				default:
					a.overviewPage()
				}
			})
		})
	})
}

func (a *app) terminalWorkspace() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Dynamic(func() {
			a.rev.Get()
			if tab, ok := a.currentTabReactive(); ok {
				a.sessionToolbar(tab)
			}
		})
		a.terminalBody()
	})
}

func (a *app) currentTabReactive() (tabItem, bool) {
	tabs := a.tabs.Get()
	i := a.tabIdx.Get()
	if i < 0 || i >= len(tabs) {
		return tabItem{}, false
	}
	return tabs[i], true
}

func (a *app) terminalBody() {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(s.Palette.Background)).Children(func() {
		ui.Show(func() bool { return a.searchOpen.Get() && a.searchKey != "" }, func() { a.findBar() })
		ui.Dynamic(func() {
			a.filePanelOpenRev.Get()
			a.tabIdx.Get()
			tab, ok := a.currentTabReactive()
			if !ok {
				a.terminalContent()
				return
			}
			if panel := a.filePanels[tab.activePane()]; panel != nil && panel.open {
				ui.Split(a.filePanelW, func() {
					a.terminalContent()
				}, func() {
					a.sftpPanel()
				}).Second().Limits(ui.SplitLimits{FirstMin: 320, SecondMin: 280, SecondMax: 720}).
					Reset(360).Gap(0).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
				return
			}
			a.terminalContent()
		})
	})
}

func (a *app) terminalContent() {
	ui.Dynamic(func() {
		a.rev.Get()
		tabs := a.tabs.Get()
		i := a.tabIdx.Get()
		if i < 0 || i >= len(tabs) {
			a.emptyState()
			return
		}
		tab := tabs[i]
		keys := tab.paneKeys()
		if len(keys) <= 1 {
			a.paneView(tab, keys[0], false)
			return
		}
		ui.SplitPercent(a.paneW, func() {
			a.paneView(tab, keys[0], true)
		}, func() {
			a.paneView(tab, keys[1], true)
		}).Limits(ui.SplitLimits{FirstMin: 240, SecondMin: 240}).Reset(50).
			Style(s.Width(s.Fill), s.Height(s.Fill))
	})
}

func (a *app) paneView(tab tabItem, key string, split bool) {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(s.Palette.Background))).Children(func() {
		if split {
			index := 0
			for i, candidate := range tab.paneKeys() {
				if candidate == key {
					index = i
					break
				}
			}
			active := tab.paneIdx == index
			tone := s.Palette.TextMuted
			if active {
				tone = s.Palette.Accent
			}
			border := s.Palette.Border
			if active {
				border = s.Palette.Accent
			}
			weight := s.Regular
			if active {
				weight = s.Medium
			}
			textColor := s.Palette.TextMuted
			if active {
				textColor = s.Palette.Text
			}
			paneTitle := tab.title
			if custom := a.paneTitles[key]; custom != "" {
				paneTitle = custom
			}
			ui.Row().Style(listRowStyle(s.Of(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(6),
				s.Direction(s.Horizontal), s.Align(s.Center), s.NoShrink(true), s.Background(s.Palette.Surface),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(border)))).Children(func() {
				ui.Box().Style(dot(tone))
				ui.Button("").Label(fmt.Sprintf(uiT266, func() string {
					if index == 0 {
						return uiT158
					}
					return uiT102
				}())).Tooltip(paneTitle).Style(s.Of(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 2), s.Direction(s.Horizontal),
					s.Align(s.Center), s.Background(s.Transparent), s.BorderWidth(0), s.Cursor(s.CursorPointer))).OnClick(func() {
					a.setActivePane(key)
				}).Children(func() {
					ui.Text(paneTitle).Style(listGrowCellStyle(1, 0, s.FontSize(11),
						s.FontWeight(weight), s.TextColor(textColor)))
				})
				side := uiT158
				if index > 0 {
					side = uiT102
				}
				a.smallIconButton(iconX, uiT067+side+uiT303, func() { a.closePane(key) })
			})
		}
		ui.Box().Style(s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))).Children(func() {
			if t := a.termFor(key); t != nil {
				terminal.View(t).Style(s.Width(s.Fill), s.Height(s.Fill))
				return
			}
			state := a.tabState(key)
			if state.status == "connecting" {
				a.connectingState(tab.title, key)
				return
			}
			if state.status == "failed" || state.status == "disconnected" {
				a.errorState(tab.title, state.err, key)
				return
			}
			a.emptyState()
		})
	})
}

func (a *app) findBar() {
	ui.Row().Style(s.Of(s.Width(s.Fill), s.Height(36), s.Padding(0, 12), s.Gap(6), s.Direction(s.Horizontal),
		s.Align(s.Center), s.NoShrink(true), s.Background(s.Palette.Surface), s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(s.Palette.Border))).Children(func() {
		ui.Icon(iconSearch).Style(iconStyle(13), s.TextColor(s.Palette.TextMuted))
		ui.TextInput(a.searchText).Placeholder(uiT116).OnSubmit(func() {
			a.searchKey = func() string {
				if _, key, ok := a.currentPane(); ok {
					return key
				}
				return a.searchKey
			}()
			a.runSearch(a.searchText.Peek())
		}).
			Style(s.Of(s.Width(240), s.Height(26), s.FontSize(12), s.Background(s.Palette.Background),
				s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong), s.Radius(3)))
		ui.Text(func() string {
			st := a.searchRes.Get()
			switch {
			case strings.TrimSpace(st.Text) == "":
				return uiT355
			case st.Total == 0 && st.Searching:
				return uiT214
			case st.Total == 0:
				return uiT012
			case st.Searching:
				return fmt.Sprintf("%d / %d…", st.Selected, st.Total)
			default:
				return fmt.Sprintf("%d / %d", st.Selected, st.Total)
			}
		}).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)))
		a.smallIconButton(iconChevronUp, uiT029, a.searchPrevious)
		a.smallIconButton(iconChevronDown, uiT033, a.searchNext)
		ui.Spacer()
		a.smallIconButton(iconX, uiT075, a.closeSearch)
	})
}

func (a *app) connectingState(name, key string) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
		ui.Icon(iconServer).Style(s.Width(34), s.Height(34), s.TextColor(s.Palette.Warning))
		ui.Text(uiT257 + name).Style(s.Of(s.FontSize(15), s.FontWeight(s.Medium)))
		ui.Text(uiT174).Style(muted12)
		if req := a.pendingHostKey(key); req != nil {
			ui.Column().Style(s.Width(500), s.Padding(14), s.Gap(8), s.Radius(8), s.Background(s.Palette.Surface),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Text(uiT285).Style(bold14)
				ui.Text(req.host).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono,
					s.FontSize(11), s.TextColor(s.Palette.Text))).Tooltip(req.host)
				fingerprint := req.key.Type() + "  " + ssh.FingerprintSHA256(req.key)
				ui.Text(fingerprint).Style(listCellStyle(s.Width(s.Fill), s.MinWidth(0), mono,
					s.FontSize(10), s.TextColor(s.Palette.TextMuted))).Tooltip(fingerprint)
				ui.Text(uiT336).Style(muted12)
				ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
					a.outlineButton(uiT209, func() { a.answerHostKey(req, false) })
					ui.PrimaryButton(uiT054).OnClick(func() { a.answerHostKey(req, true) })
				})
			})
		}
		a.outlineButton(uiT100, func() {
			a.cancelAttempt(key)
			a.setTabStatus(key, "failed", uiT162)
		})
	})
}

func (a *app) errorState(name, message, key string) {
	if message == "" {
		message = uiT375
	}
	heading := name + uiT002
	tabKey, _ := pane.Parse(key)
	if tab, ok := a.tabByKey(tabKey); ok && tab.local {
		heading = name
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		ui.Icon(iconServer).Style(s.Width(34), s.Height(34), s.TextColor(s.Palette.Danger))
		ui.Text(heading).Style(s.Of(s.FontSize(20), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text)))
		ui.Text(message).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.Danger), s.MaxWidth(420)))
		ui.PrimaryButton(uiT389).OnClick(func() {
			a.setTabStatus(key, "", "")
			a.startConnect(key)
		})
	})
}

func (a *app) emptyState() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		ui.Icon(iconTerminal).Style(s.Width(36), s.Height(36), s.TextColor(s.Palette.TextMuted))
		ui.Text(uiT156).Style(s.Of(s.FontSize(24), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text)))
		ui.Text(uiT043).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.MaxWidth(420)))
		ui.PrimaryButton(uiT226).OnClick(func() { a.openHostForm(nil) })
	})
}

func (a *app) outlineButton(label string, fn func()) {
	ui.Button(label).Style(s.Of(s.Height(30), s.Padding(0, 12), s.Radius(3), s.FontSize(11),
		s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Palette.BorderStrong),
		s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))).OnClick(fn)
}

// ---------------------------------------------------------------- host form

func (a *app) openHostForm(h *model.Host) {
	f := a.form
	f.err.Set("")
	f.keyWarn.Set("")
	if h == nil {
		f.id = ""
		f.name.Set("")
		f.addr.Set("")
		f.port.Set("22")
		f.user.Set("")
		f.group.Set("")
		f.auth.Set(string(model.AuthAgent))
		f.keyPath.Set("~/.ssh/id_ed25519")
		f.certPath.Set("")
		f.password.Set("")
		f.passphrase.Set("")
		f.startup.Set("")
		f.tags.Set("")
		f.environment.Set("")
		f.project.Set("")
		f.notes.Set("")
		f.proxyJump.Set("")
		f.agentForward.Set(false)
	} else {
		f.id = h.ID
		f.name.Set(h.Name)
		f.addr.Set(h.Addr)
		f.port.Set(fmt.Sprint(h.Port))
		f.user.Set(h.User)
		f.group.Set(a.groupName(h.GroupID))
		f.auth.Set(string(h.Auth))
		f.keyPath.Set(h.KeyPath)
		f.certPath.Set(h.CertPath)
		f.password.Set("")
		f.passphrase.Set("")
		f.startup.Set(h.Startup)
		f.tags.Set(strings.Join(h.Tags, ", "))
		f.environment.Set(h.Environment)
		f.project.Set(h.Project)
		f.notes.Set(h.Notes)
		f.proxyJump.Set(h.ProxyJump)
		f.agentForward.Set(h.AgentForwarding)
	}
	f.open.Set(true)
}

func (a *app) saveHostForm() {
	f := a.form
	addr := store.NormalizeAddress(f.addr.Peek())
	port := 22
	if v := strings.TrimSpace(f.port.Peek()); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			f.err.Set(uiT306)
			return
		}
		port = n
	}
	if addr == "" {
		f.err.Set(uiT341)
		return
	}
	user := strings.TrimSpace(f.user.Peek())
	if user == "" {
		f.err.Set(uiT342)
		return
	}
	name := strings.TrimSpace(f.name.Peek())
	if name == "" {
		name = addr
	}
	groupID := ""
	if name := strings.TrimSpace(f.group.Peek()); name != "" && a.store != nil {
		for _, g := range a.groups.Peek() {
			if strings.EqualFold(g.Name, name) {
				groupID = g.ID
				break
			}
		}
		if groupID == "" {
			groupID = store.NewID("g")
			if err := a.store.PutGroup(model.Group{ID: groupID, Name: name}); err != nil {
				f.err.Set(err.Error())
				return
			}
		}
	}
	auth := model.AuthMode(f.auth.Peek())
	keyPath := strings.TrimSpace(f.keyPath.Peek())
	certPath := strings.TrimSpace(f.certPath.Peek())
	if auth != model.AuthKey {
		certPath = ""
	} else if _, err := a.certificateFor(model.Host{KeyPath: keyPath, CertPath: certPath}); err != nil {
		f.err.Set(err.Error())
		return
	}
	f.keyWarn.Set("")
	if auth == model.AuthKey {
		info, err := credential.CheckKey(keyPath)
		if err != nil {
			f.err.Set(err.Error())
			return
		}
		if info.OpenPerm {
			f.keyWarn.Set(uiT296)
		}
	}
	proxyJump := strings.TrimSpace(f.proxyJump.Peek())
	if proxyJump != "" {
		if err := sshx.ValidateProxyJump(proxyJump); err != nil {
			f.err.Set(err.Error())
			return
		}
	}
	tags := splitTags(f.tags.Peek())
	h := model.Host{
		ID:              f.id,
		GroupID:         groupID,
		Name:            name,
		Addr:            addr,
		Port:            port,
		User:            user,
		Auth:            auth,
		KeyPath:         keyPath,
		CertPath:        certPath,
		Startup:         strings.TrimSpace(f.startup.Peek()),
		Tags:            tags,
		Environment:     strings.TrimSpace(f.environment.Peek()),
		Project:         strings.TrimSpace(f.project.Peek()),
		Notes:           strings.TrimSpace(f.notes.Peek()),
		ProxyJump:       proxyJump,
		AgentForwarding: f.agentForward.Peek(),
	}
	if h.ID == "" {
		if a.store == nil {
			f.err.Set(uiT218)
			return
		}
		saved, err := a.store.AddHost(h)
		if err != nil {
			f.err.Set(err.Error())
			return
		}
		h = saved
	} else {
		if old, ok := a.store.Host(h.ID); ok {
			h.CreatedAt = old.CreatedAt
		}
		if err := a.store.PutHost(h); err != nil {
			f.err.Set(err.Error())
			return
		}
	}
	if p := f.password.Peek(); p != "" {
		a.setSecret(h.ID, p)
		if err := a.saveSecretToKeyring(h.ID, p, ""); err != nil {
			ui.Current().Toast(uiT315)
		}
	}
	if p := f.passphrase.Peek(); p != "" {
		a.setSecret(h.ID+"#passphrase", p)
		_ = a.saveSecretToKeyring(h.ID, "", p)
	}
	a.refreshStore()
	f.open.Set(false)
	a.openHost(h.ID)
}

func (a *app) groupName(id string) string {
	if id == "" {
		return ""
	}
	for _, g := range a.groups.Peek() {
		if g.ID == id {
			return g.Name
		}
	}
	return id
}

func splitTags(v string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" || seen[strings.ToLower(part)] {
			continue
		}
		seen[strings.ToLower(part)] = true
		out = append(out, part)
	}
	return out
}

func (a *app) promptDialog() {
	ui.DialogFor(a.prompt, func(req *promptRequest, panel ui.Element) {
		panel.Style(s.Width(420), s.Padding(20), s.Gap(14), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.14)}))
		ui.Text(req.title).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(req.message).Style(muted12)
		ui.TextInput(a.promptVal).Password(true).Placeholder(uiT355).
			OnSubmit(func() { a.submitPrompt(true) }).
			Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT098, func() { a.submitPrompt(false) })
			ui.PrimaryButton(uiT284).OnClick(func() { a.submitPrompt(true) })
		})
	})
}

func (a *app) submitPrompt(ok bool) {
	req := a.prompt.Peek()
	if req == nil {
		return
	}
	req.result <- promptResult{text: a.promptVal.Peek(), ok: ok}
	a.prompt.Set(nil)
}

func (a *app) deleteHost(id string) {
	a.deleteID = id
	a.deleteOpen.Set(true)
}

func (a *app) confirmDeleteHost() {
	id := a.deleteID
	if a.store == nil || id == "" {
		return
	}
	if _, err := a.store.RemoveHost(id); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	for i, t := range a.tabs.Peek() {
		if t.key == id {
			a.closeTab(i)
			break
		}
	}
	a.deleteID = ""
	a.deleteOpen.Set(false)
	a.refreshStore()
}

func (a *app) deleteHostDialog() {
	host, _ := a.hostByKey(a.deleteID)
	title := uiT091
	message := uiT365
	if host.ID != "" {
		title = uiT089 + host.Label() + "”？"
		openTabs := 0
		for _, t := range a.tabs.Peek() {
			if t.key == host.ID {
				openTabs++
			}
		}
		message = fmt.Sprintf(uiT154, host.User, host.Address(), openTabs)
	}
	ui.AlertDialog(a.deleteOpen, title, message,
		ui.AlertButton{Label: uiT098, OnClick: func() { a.deleteID = "" }},
		ui.AlertButton{Label: uiT088, Destructive: true, OnClick: a.confirmDeleteHost},
	)
}

func (a *app) hostFormDialog() {
	f := a.form
	ui.Dialog(f.open, func(panel ui.Element) {
		panel.Style(s.Width(480), s.Padding(20), s.Gap(14), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.14)}))
		ui.Text(func() string {
			if f.id == "" {
				return uiT224
			}
			return uiT320
		}).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT051).Style(muted12)
		field := func(label string, makeInput func() *ui.TextInputElement) {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(label).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
				makeInput().Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT103).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.name).Placeholder("prod-web-01").Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT079).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.group).Placeholder(uiT049).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT040).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.addr).Placeholder(uiT013).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
			ui.Column().Style(s.Width(90), s.Gap(4)).Children(func() {
				ui.Text(uiT304).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.port).Placeholder("22").Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT276).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.user).Placeholder("deploy").Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT327).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.Select(f.auth, []string{string(model.AuthAgent), string(model.AuthKey), string(model.AuthPassword), string(model.AuthKeyboardExec)}).
					Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
		})
		ui.Show(func() bool { return f.auth.Get() == string(model.AuthKey) }, func() {
			field(uiT297, func() *ui.TextInputElement {
				return ui.TextInput(f.keyPath).Placeholder("~/.ssh/id_ed25519")
			})
			field(uiT023, func() *ui.TextInputElement {
				return ui.TextInput(f.certPath).Placeholder(uiT278)
			})
			field(uiT294, func() *ui.TextInputElement {
				return ui.TextInput(f.passphrase).Password(true).Placeholder(uiT260)
			})
		})
		ui.Show(func() bool { return f.auth.Get() == string(model.AuthPassword) }, func() {
			field(uiT134, func() *ui.TextInputElement {
				return ui.TextInput(f.password).Password(true).Placeholder(uiT377)
			})
		})
		field(uiT279, func() *ui.TextInputElement {
			return ui.TextInput(f.startup).Placeholder("tmux new -A -s main")
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT256).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.tags).Placeholder("prod, web").Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT269).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.environment).Placeholder(uiT270).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT396).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.project).Placeholder(uiT325).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
		})
		field(uiT119, func() *ui.TextInputElement {
			return ui.TextInput(f.notes).Placeholder(uiT277)
		})
		field(uiT020, func() *ui.TextInputElement {
			return ui.TextInput(f.proxyJump).Placeholder("ops@bastion.example.com:22")
		})
		ui.Switch(f.agentForward, uiT056)
		ui.Show(func() bool { return f.keyWarn.Get() != "" }, func() {
			ui.Text(f.keyWarn).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Warning)))
		})
		ui.Show(func() bool { return f.err.Get() != "" }, func() {
			ui.Text(f.err).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Danger)))
		})
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
			a.outlineButton(uiT098, func() { f.open.Set(false) })
			ui.PrimaryButton(func() string {
				if f.id == "" {
					return uiT053
				}
				return uiT052
			}).OnClick(a.saveHostForm)
		})
	})
}

func (a *app) overviewPage() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(20, 24, 10, 24)).Children(func() {
			ui.Column().Style(s.Gap(3)).Children(func() {
				ui.Text(uiT635).Style(s.Of(s.FontSize(20), s.FontWeight(s.Bold)))
				ui.Text(uiT636).Style(muted12)
			})
			ui.Spacer()
			a.outlineButton(uiT187, a.openQuickConnect)
			a.outlineButton(uiT142, a.openImportConfig)
			a.outlineButton(uiT637, a.openSessionCSVImport)
			a.outlineButton(uiT227, func() { a.openHostForm(nil) })
		})
		ui.Column().Style(s.Padding(4, 24, 24, 24), s.Grow(1), s.MinHeight(0)).Children(func() {
			a.sessionManagementList()
		})
	})
}

func (a *app) runMacro(command string) { a.confirmMacroRun(command) }

// ---------------------------------------------------------------- root

func (a *app) view(win *mygo.Window) {
	a.installTabShortcuts()
	ui.Shortcut(0, ui.KeyEscape, func() {
		if a.searchOpen.Peek() {
			a.closeSearch()
		}
	})
	// Window-level theming keeps native UI and the running terminals in
	// sync without taking the global app appearance lock from an event
	// handler, which stalls in the Tester and adds no value with a custom
	// title bar.
	ui.Dynamic(func() {
		a.dark.Get()
		a.applyTheme()
	})
	ui.Column().Style(rootStyle).Children(func() {
		a.topBar(win)
		ui.Show(func() bool { return a.collapsed.Get() }, func() {
			a.workspace()
		}, func() {
			ui.Split(a.sideW, a.sidebar, a.workspace).
				Limits(ui.SplitLimits{FirstMin: 200, FirstMax: 360}).
				Reset(240).
				Gap(1).
				Style(s.Width(s.Fill), s.Grow(1))
		})
	})
	a.hostFormDialog()
	a.promptDialog()
	a.deleteHostDialog()
	a.linkDialog()
	a.renameDialog()
	a.groupDialog()
	a.deleteGroupDialog()
	a.importConfigDialog()
	a.sessionCSVImportDialog()
	a.quickConnectDialog()
	a.keyDialog()
	a.deleteKeyDialog()
	a.trustedHostDeleteDialog()
	a.closeAllDialog()
	a.startupErrorDialog()
	a.clipboardDialog()
	a.macroDialog()
	a.macroConfirmDialog()
	a.historyDialog()
	a.toolsDialog()
	a.filePanelDialog()
}

func (a *app) clipboardDialog() {
	ui.DialogFor(a.clipPrompt, func(req *terminal.ClipboardRequest, panel ui.Element) {
		panel.Style(s.Width(430), s.Padding(20), s.Gap(14), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.14)}))
		ui.Text(uiT302).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
		ui.Text(uiT371).Style(muted12)
		if req.Text != "" {
			preview := req.Text
			if len(preview) > 200 {
				preview = preview[:200] + "…"
			}
			ui.Text(uiT177 + preview).Style(s.Of(mono, s.FontSize(10), s.TextColor(s.Palette.TextMuted)))
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
			a.outlineButton(uiT209, func() {
				req.Deny()
				a.clipPrompt.Set(nil)
			})
			ui.PrimaryButton(uiT055).OnClick(func() {
				req.Allow()
				a.clipPrompt.Set(nil)
			})
		})
	})
}

func (a *app) startupErrorDialog() {
	ui.AlertDialog(a.startupOpen, uiT028, a.startupErr,
		ui.AlertButton{Label: uiT067},
	)
}

func terminalUnavailableMessage(err error) string {
	return fmt.Sprintf(uiT317, err)
}

func main() {
	started := time.Now()
	a := newApp()
	for _, arg := range os.Args[1:] {
		if !strings.HasPrefix(arg, "-") {
			a.initialHost = arg
			break
		}
	}
	if strings.EqualFold(os.Getenv("MTERM_THEME"), "light") {
		a.dark.Set(false)
	}
	switch strings.ToLower(os.Getenv("MTERM_NAV")) {
	case "overview":
		a.nav.Set(0)
	case "macros":
		a.nav.Set(2)
	}
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.App.OnSecondInstance(func(args []string, wd string) {
		mygo.RunOnMain(func() {
			if a.win != nil {
				if a.win.IsMinimized() {
					a.win.Restore()
				}
				a.win.Show()
				a.win.Focus()
			}
			for _, arg := range args {
				if !strings.HasPrefix(arg, "-") {
					a.initialHost = arg
					a.openInitialHost()
					break
				}
			}
		})
	})
	mygo.App.WhenReady(func() {
		a.newSettingsWin = a.newNativeSettingsWindow
		if err := a.initData(); err != nil {
			log.Printf("init data: %v", err)
			a.startupErr.Set(err.Error())
			a.startupOpen.Set(true)
		}
		terminalReady := true
		if err := terminal.Load(); err != nil {
			terminalReady = false
			log.Printf("terminal unavailable: %v", err)
			a.startupErr.Set(terminalUnavailableMessage(err))
			a.startupOpen.Set(true)
		}
		var win *mygo.Window
		win = mygo.NewWindow(mygo.WindowOptions{
			Title:           "mterm — SSH Manager",
			Width:           1380,
			Height:          860,
			MinWidth:        820,
			MinHeight:       500,
			Frameless:       true,
			StateKey:        "mterm.main",
			BackgroundColor: "#F6F5F1",
			Content: ui.View(func() {
				a.view(win)
			}),
		})
		a.win = win
		syncWidth := func() {
			if w, h := win.ContentSize(); w > 0 && h > 0 {
				a.winW.Set(float32(w))
				a.winH.Set(float32(h))
			}
		}
		win.OnResize(syncWidth)
		syncWidth()
		if terminalReady {
			a.resumeRecoveredSessions()
		} else {
			a.recovered = nil
		}
		if path := os.Getenv("MTERM_STARTUP_REPORT"); path != "" {
			win.OnReadyToShow(func() {
				ms := time.Since(started).Milliseconds()
				if err := os.WriteFile(path, []byte(strconv.FormatInt(ms, 10)+"\n"), 0o600); err != nil {
					log.Printf("write startup report: %v", err)
				}
			})
		}
		if a.initialHost != "" {
			a.openInitialHost()
		}
		if path := os.Getenv("MTERM_CAPTURE"); path != "" {
			go func() {
				time.Sleep(3 * time.Second)
				b, err := win.CapturePage()
				if err != nil {
					log.Printf("capture: %v", err)
				} else if err := os.WriteFile(path, b, 0o644); err != nil {
					log.Printf("write capture: %v", err)
				}
				mygo.App.Quit()
			}()
		}
		win.OnClosed(func() {
			a.destroySettingsWindow()
			_ = a.saveSettings()
			a.finishSessionRun()
			a.closeTools()
			a.closeAllFilePanels()
			for key := range a.tunnelMgr {
				a.stopTunnelsFor(key)
			}
			a.mu.Lock()
			attempts := a.attempts
			a.attempts = map[string]*connectAttempt{}
			a.mu.Unlock()
			for _, attempt := range attempts {
				attempt.cancel()
			}
			for _, t := range a.terms {
				_ = t.Close()
			}
			for _, c := range a.conns {
				_ = c.Close()
			}
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
	if a.appLog != nil {
		_ = a.appLog.Close()
	}
}

func (a *app) initData() error {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return fmt.Errorf(uiT130, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf(uiT086, err)
	}
	st, err := store.Open(filepath.Join(dir, "mterm.json"))
	if err != nil {
		return err
	}
	a.store = st
	a.sessionMarker = filepath.Join(dir, sessionRunMarkerName)
	unclean, err := sessionRunWasUnclean(a.sessionMarker)
	if err != nil {
		log.Printf("read session marker: %v", err)
	}
	a.uncleanPrevious = unclean
	if err := markSessionRunning(a.sessionMarker); err != nil {
		log.Printf("write session marker: %v", err)
	}
	mygo.App.SetWindowStateStore(fileWindowStateStore{path: filepath.Join(dir, "window-state.json")})
	a.knownPath = filepath.Join(dir, "known_hosts")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		systemKnownHosts := filepath.Join(home, ".ssh", "known_hosts")
		if systemKnownHosts != a.knownPath {
			a.knownCompat = []string{systemKnownHosts}
		}
	}
	if _, err := os.Stat(a.knownPath); err == nil {
		_, _ = security.EnsurePrivateFile(a.knownPath, true)
	}
	a.historyStore = history.New(filepath.Join(dir, "history.json"), 2000)
	if lw, err := logx.New(filepath.Join(dir, "mterm.log"), 1<<20, 3); err != nil {
		log.Printf("open diagnostic log: %v", err)
	} else {
		a.appLog = lw
		log.SetOutput(lw)
	}
	if saved := st.Macros(); len(saved) > 0 {
		a.macroMgr = macro.New(saved)
	} else {
		a.macroMgr = macro.New(defaultMacros())
	}
	if warnings := st.Warnings(); len(warnings) > 0 {
		a.settingsWarn = uiT330 + strings.Join(warnings, "、")
	}
	s := st.Settings()
	a.dark.Set(s.Dark)
	a.sideW.Set(s.SideWidth)
	a.filePanelW.Set(s.FilePanelWidth)
	a.collapsed.Set(s.Collapsed)
	a.nav.Set(s.Nav)
	a.refreshStore()
	f := st.Snapshot()
	a.restoreSessions(f.Sessions, f.ActiveTab)
	if len(a.hosts.Peek()) == 0 {
		importSSHConfig(a)
	}
	if len(a.hosts.Peek()) == 0 {
		a.openHostForm(nil)
	}
	return nil
}

func defaultMacros() []model.Macro {
	out := make([]model.Macro, 0, len(macroItems))
	for i, m := range macroItems {
		out = append(out, model.Macro{ID: fmt.Sprintf("builtin-%d", i+1), Name: m.name, Command: m.command,
			Shortcut: m.shortcut, Scope: "session", Dangerous: macro.Dangerous(m.command)})
	}
	return out
}

type importedHost struct {
	Name      string
	Addr      string
	Port      int
	User      string
	KeyPath   string
	CertPath  string
	ProxyJump string
}

// parseSSHConfig reads the direct-connection subset of an OpenSSH config.
// Blocks that wildcard match or need ProxyJump are skipped: saving them as
// direct hosts would silently connect somewhere other than OpenSSH would.
func parseSSHConfig(data []byte, fallbackUser string) []importedHost {
	out, _ := parseSSHConfigDetailed(data, fallbackUser)
	return out
}

func parseSSHConfigDetailed(data []byte, fallbackUser string) ([]importedHost, []config.Diagnostic) {
	hosts, diags := config.Parse(data, fallbackUser)
	out := make([]importedHost, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, importedHost{Name: h.Name, Addr: h.Addr, Port: h.Port, User: h.User,
			KeyPath: h.KeyPath, CertPath: h.CertPath, ProxyJump: h.ProxyJump})
	}
	return out, diags
}

// importSSHConfig copies the common subset of ~/.ssh/config into mterm on
// first run, so an existing setup works without retyping hosts. Repeated
// clicks are idempotent.
func importSSHConfig(a *app) {
	if a.store == nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	b, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		return
	}
	blocks := parseSSHConfig(b, os.Getenv("USER"))
	if len(blocks) == 0 {
		return
	}
	gid := ""
	for _, g := range a.groups.Peek() {
		if g.Name == uiT024 {
			gid = g.ID
			break
		}
	}
	existing := a.hosts.Peek()
	seen := make(map[string]bool, len(blocks))
	for _, bl := range blocks {
		auth := model.AuthAgent
		if bl.KeyPath != "" {
			auth = model.AuthKey
		}
		key := strings.ToLower(fmt.Sprintf("%s|%s|%d|%s", bl.Name, bl.Addr, bl.Port, bl.User))
		if seen[key] {
			continue
		}
		seen[key] = true
		duplicate := false
		for _, h := range existing {
			if strings.EqualFold(h.Name, bl.Name) &&
				strings.EqualFold(h.Addr, bl.Addr) && h.Port == bl.Port && strings.EqualFold(h.User, bl.User) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		if gid == "" {
			gid = store.NewID("g")
			if err := a.store.PutGroup(model.Group{ID: gid, Name: uiT024, Sort: 999}); err != nil {
				return
			}
		}
		_, _ = a.store.AddHost(model.Host{
			GroupID:  gid,
			Name:     bl.Name,
			Addr:     bl.Addr,
			Port:     bl.Port,
			User:     bl.User,
			Auth:     auth,
			KeyPath:  bl.KeyPath,
			CertPath: bl.CertPath,
		})
	}
	a.refreshStore()
}

func (a *app) saveSettings() error {
	if a.store == nil {
		return nil
	}
	s := a.store.Settings()
	s.Dark = a.dark.Peek()
	s.SideWidth = a.sideW.Peek()
	s.FilePanelWidth = a.filePanelW.Peek()
	s.Collapsed = a.collapsed.Peek()
	s.Nav = a.nav.Peek()
	return a.store.SaveSettings(s)
}
