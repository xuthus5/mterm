package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/plugins/updater"
	s "github.com/egoist/mygo/style"
	mygotransfer "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/buildinfo"
	"mterm/internal/domain/model"
	"mterm/internal/domain/security"
	"mterm/internal/domain/sshconfig"
	"mterm/internal/platform/pane"
	"mterm/internal/presentation/components"
	"mterm/internal/presentation/theme"
)

// ---------------------------------------------------------------- data

type treeNode struct {
	key       string
	name      string
	folder    bool
	isDefault bool
	host      *model.Host
	kids      []treeNode
}

type windowBackgroundSetter interface {
	SetBackgroundColor(string) error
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

var legacyDefaultMacros = map[string]string{
	"builtin-1": "docker compose ps",
	"builtin-2": "journalctl -u nginx -n 50 --no-pager",
	"builtin-3": "df -h",
	"builtin-4": "tail -f /var/log/app.log",
}

const defaultHostAuth model.AuthMode = model.AuthPassword

// ---------------------------------------------------------------- app

type app struct {
	services               *application.Services
	terminalPort           application.TerminalPort
	commandCapture         func(io.ReadWriteCloser, string, func(string)) io.ReadWriteCloser
	runOnMain              func(func())
	buildInfo              buildinfo.Info
	openURL                func(string)
	showToast              func(string)
	newTray                func(mygo.TrayOptions) (appTray, error)
	quitApp                func()
	trayMu                 sync.Mutex
	tray                   appTray
	quitting               bool
	localShells            []application.LocalShellCandidate
	localShellDefault      string
	sideW                  *ui.Signal[float32]
	collapsed              *ui.Signal[bool]
	nav                    *ui.Signal[int] // 0 overview, 1 sessions, 2 macros
	overview               *ui.Signal[int]
	query                  *ui.Signal[string]
	tabIdx                 *ui.Signal[int]
	tabs                   *ui.Signal[[]tabItem]
	selected               *ui.Signal[string]
	expanded               *ui.Set[string]
	dark                   *ui.Signal[bool]
	appTheme               *ui.Signal[string]
	appFontFamily          *ui.Signal[string]
	appFontSize            *ui.Signal[float32]
	terminalThemeSettings  *ui.Signal[model.TerminalThemeSettings]
	reduceMotion           *ui.Signal[bool]
	appearanceBefore       settingsAppearanceSnapshot
	windowBackground       string
	mainWindowBackground   windowBackgroundSetter
	appliedTerminalLight   *terminal.Theme
	appliedTerminalDark    *terminal.Theme
	winW                   *ui.Signal[float32]
	winH                   *ui.Signal[float32]
	hosts                  *ui.Signal[[]model.Host]
	groups                 *ui.Signal[[]model.Group]
	rev                    *ui.Signal[int]
	titleRev               *ui.Signal[int]
	paneStates             map[string]connState
	paneTitles             map[string]string
	paneW                  *ui.Signal[float32]
	transientHosts         map[string]model.Host
	tabScroll              *ui.ScrollState
	linkPrompt             *ui.Signal[string]
	clipPrompt             *ui.Signal[*application.OSC52Request]
	renameOpen             *ui.Signal[bool]
	renameKey              string
	renameText             *ui.Signal[string]
	groupOpen              *ui.Signal[bool]
	groupID                string
	groupNewName           *ui.Signal[string]
	groupMoveHost          *ui.Signal[string]
	groupMoveTarget        *ui.Signal[string]
	sessionAssetTab        *ui.Signal[int]
	sessionGroupFilter     *ui.Signal[string]
	groupFormOpen          *ui.Signal[bool]
	groupFormName          *ui.Signal[string]
	groupFormErr           *ui.Signal[string]
	settingsOpen           *ui.Signal[bool]
	settingsTab            *ui.Signal[int]
	settingsWin            settingsWindowHandle
	newSettingsWin         func(func()) settingsWindowHandle
	resetOpen              *ui.Signal[bool]
	aiForm                 *aiSettingsForm
	assistantForm          *aiAssistantForm
	assistantStatus        *ui.Signal[application.AssistantStatus]
	assistantProviderPick  *ui.Signal[string]
	aiStatus               *ui.Signal[application.AIStatus]
	aiAuditRecords         *ui.Signal[[]model.AIAuditRecord]
	aiAuditErr             *ui.Signal[string]
	aiProviderDeleteOpen   *ui.Signal[bool]
	aiProviderDeleteID     string
	aiProviderDeleteName   string
	aiPending              *ui.Signal[[]application.PendingApproval]
	aiSelected             *ui.Signal[string]
	aiCountdown            *ui.Signal[int]
	aiCountdownArmed       bool
	aiConfirmOpen          *ui.Signal[bool]
	aiConfirmKind          string
	aiConfirmTitle         string
	aiConfirmMessage       string
	aiConfirmSettings      model.AISettings
	aiConfirmOldAuth       string
	aiConfirmOldPolicy     string
	aiUnsubs               []func()
	copyText               func(string)
	aiDocks                map[string]*aiAssistantState
	aiDockOpen             map[string]bool
	quickOpen              *ui.Signal[bool]
	quickText              *ui.Signal[string]
	quickErr               *ui.Signal[string]
	keyOpen                *ui.Signal[bool]
	keyName                *ui.Signal[string]
	keyResult              *ui.Signal[string]
	importOpen             *ui.Signal[bool]
	importText             *ui.Signal[string]
	importDiag             *ui.Signal[string]
	importPreview          *ui.Signal[[]importedHost]
	importOverwrite        *ui.Signal[bool]
	sessionCSV             *sessionCSVImportState
	trustedEntries         *ui.Signal[[]model.TrustedHostEntry]
	trustedErr             *ui.Signal[string]
	trustedQuery           *ui.Signal[string]
	trustedDeleteOpen      *ui.Signal[bool]
	trustedDeleteHost      string
	closeAllOpen           *ui.Signal[bool]
	groupDeleteOpen        *ui.Signal[bool]
	groupDeleteMode        *ui.Signal[string]
	groupDeleteID          string
	groupEditID            string
	groupFormEditID        string
	form                   *hostForm
	settingsForm           *settingsForm
	termViews              map[string]ui.Element
	hkPrompt               *ui.Signal[*hostKeyRequest]
	hostKeys               map[string]*hostKeyRequest
	hostKeyQueue           []*hostKeyRequest
	prompt                 *ui.Signal[*promptRequest]
	promptVal              *ui.Signal[string]
	startupErr             *ui.Signal[string]
	startupOpen            *ui.Signal[bool]
	searchOpen             *ui.Signal[bool]
	searchText             *ui.Signal[string]
	searchRes              *ui.Signal[terminal.SearchStatus]
	searchKey              string
	settingsWarn           string
	macroOpen              *ui.Signal[bool]
	macroEditID            string
	macroName              *ui.Signal[string]
	macroCommand           *ui.Signal[string]
	macroCommandHeight     *ui.Signal[float32]
	macroGroup             *ui.Signal[string]
	macroShortcut          *ui.Signal[ui.KeyShortcut]
	macroErr               *ui.Signal[string]
	macroConfirm           *ui.Signal[bool]
	macroConfirmCmd        string
	macroList              *ui.Signal[[]model.Macro]
	macroGroups            *ui.Signal[[]model.Group]
	macroExpanded          *ui.Set[string]
	macroGroupsReady       bool
	macroGroupOpen         *ui.Signal[bool]
	macroGroupFormEditID   string
	macroGroupFormName     *ui.Signal[string]
	macroGroupFormErr      *ui.Signal[string]
	macroGroupDeleteOpen   *ui.Signal[bool]
	macroGroupDeleteID     string
	macroGroupDeleteMacros *ui.Signal[bool]
	macroKeys              map[ui.KeyShortcut]model.Macro
	historyQuery           *ui.Signal[string]
	historyEntries         *ui.Signal[[]model.HistoryEntry]
	historyHost            string
	historyDockOpen        map[string]bool
	keyVault               *keyVaultState
	filePanelW             *ui.Signal[float32]
	filePanels             map[string]*filePanel
	fileDialogOpen         *ui.Signal[bool]
	fileDialogMode         string
	fileDialogKey          string
	fileDialogTarget       string
	fileDialogTargets      []string
	fileDialogPlan         *fileTransferPlan
	fileDialogName         *ui.Signal[string]
	fileDialogErr          *ui.Signal[string]
	filePanelRev           *ui.Signal[int]
	filePanelOpenRev       *ui.Signal[int]
	fileTransferRev        *ui.Signal[int]
	fileTransferListRev    *ui.Signal[int]
	fileTransfers          []*fileTransfer
	fileTransferSeq        int
	sftpLocalDir           string
	tunnelProto            *ui.Signal[string]
	tunnelListen           *ui.Signal[string]
	tunnelTarget           *ui.Signal[string]
	tunnelConfirm          *ui.Signal[bool]
	tunnelMsg              *ui.Signal[string]
	tunnelVersion          *ui.Signal[int]
	tunnelFormPane         string
	sessionDockMode        map[string]string
	dockStack              map[string][]string
	tunnelDockOpen         map[string]bool
	tunnelProfiles         *ui.Signal[[]model.TunnelProfile]
	tunnelQuery            *ui.Signal[string]
	tunnelConfigErr        *ui.Signal[string]
	tunnelEditID           string
	tunnelCfgName          *ui.Signal[string]
	tunnelCfgHost          *ui.Signal[string]
	tunnelCfgProto         *ui.Signal[string]
	tunnelCfgListen        *ui.Signal[string]
	tunnelCfgTarget        *ui.Signal[string]
	tunnelDeleteOpen       *ui.Signal[bool]
	tunnelDeleteID         string
	tunnelDeleteName       string
	tunnelStartConfirmOpen *ui.Signal[bool]
	tunnelStartPane        string
	tunnelStartProfileID   string
	localShellSeq          int
	mu                     sync.Mutex
	dialogGate             chan struct{}
	deleteOpen             *ui.Signal[bool]
	deleteID               string
	initialHost            string
	win                    *mygo.Window
	marker                 application.SessionRunMarker
	uncleanPrevious        bool
	recovered              []string
	sessionClosed          bool
	sessionPersistTimer    *time.Timer
	sessionPersistGen      uint64
	plugins                *pluginUIState
}

type hostForm struct {
	open          *ui.Signal[bool]
	err           *ui.Signal[string]
	id            string
	name          *ui.Signal[string]
	addr          *ui.Signal[string]
	port          *ui.Signal[string]
	user          *ui.Signal[string]
	group         *ui.Signal[string]
	auth          *ui.Signal[string]
	keyPath       *ui.Signal[string]
	certPath      *ui.Signal[string]
	password      *ui.Signal[string]
	passphrase    *ui.Signal[string]
	startup       *ui.Signal[string]
	startupHeight *ui.Signal[float32]
	keyWarn       *ui.Signal[string]
	tags          *ui.Signal[string]
	environment   *ui.Signal[string]
	project       *ui.Signal[string]
	notes         *ui.Signal[string]
	proxyJump     *ui.Signal[string]
	agentForward  *ui.Signal[bool]
}

type hostKeyRequest struct {
	host     string
	key      model.HostKeyMaterial
	tabKey   string
	status   model.HostKeyStatus
	known    []model.TrustedHostEntry
	result   chan bool
	answered bool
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
const sessionPersistDelay = 200 * time.Millisecond

func newApp() *app {
	a := &app{
		buildInfo:              buildinfo.Resolve(buildinfo.Input{}),
		sideW:                  ui.NewSignal[float32](240),
		collapsed:              ui.NewSignal(false),
		nav:                    ui.NewSignal(1),
		overview:               ui.NewSignal(0),
		query:                  ui.NewSignal(""),
		tabIdx:                 ui.NewSignal(0),
		tabs:                   ui.NewSignalFunc([]tabItem(nil), func(a, b []tabItem) bool { return reflect.DeepEqual(a, b) }),
		selected:               ui.NewSignal(""),
		expanded:               ui.NewSet[string](),
		dark:                   ui.NewSignal(false),
		appTheme:               ui.NewSignal(model.ThemePresetNewYork),
		appFontFamily:          ui.NewSignal(model.DefaultAppFontFamily),
		appFontSize:            ui.NewSignal(float32(model.DefaultAppFontSize)),
		terminalThemeSettings:  ui.NewSignal(model.TerminalThemeSettings{Mode: model.TerminalThemeFollowApp}),
		reduceMotion:           ui.NewSignal(false),
		winW:                   ui.NewSignal[float32](1380),
		winH:                   ui.NewSignal[float32](860),
		paneStates:             map[string]connState{},
		paneTitles:             map[string]string{},
		paneW:                  ui.NewSignal[float32](50),
		transientHosts:         map[string]model.Host{},
		linkPrompt:             ui.NewSignal(""),
		clipPrompt:             ui.NewSignal[*application.OSC52Request](nil),
		renameOpen:             ui.NewSignal(false),
		renameText:             ui.NewSignal(""),
		groupOpen:              ui.NewSignal(false),
		groupNewName:           ui.NewSignal(""),
		groupMoveHost:          ui.NewSignal(""),
		groupMoveTarget:        ui.NewSignal(uiT244),
		sessionAssetTab:        ui.NewSignal(0),
		sessionGroupFilter:     ui.NewSignal(""),
		groupFormOpen:          ui.NewSignal(false),
		groupFormName:          ui.NewSignal(""),
		groupFormErr:           ui.NewSignal(""),
		settingsOpen:           ui.NewSignal(false),
		settingsTab:            ui.NewSignal(0),
		resetOpen:              ui.NewSignal(false),
		aiStatus:               ui.NewSignal(application.AIStatus{State: "stopped"}),
		assistantStatus:        ui.NewSignalFunc(application.AssistantStatus{}, func(a, b application.AssistantStatus) bool { return reflect.DeepEqual(a, b) }),
		assistantProviderPick:  ui.NewSignal(""),
		aiAuditRecords:         ui.NewSignalFunc([]model.AIAuditRecord(nil), func(a, b []model.AIAuditRecord) bool { return reflect.DeepEqual(a, b) }),
		aiAuditErr:             ui.NewSignal(""),
		aiProviderDeleteOpen:   ui.NewSignal(false),
		aiPending:              ui.NewSignalFunc([]application.PendingApproval(nil), func(a, b []application.PendingApproval) bool { return reflect.DeepEqual(a, b) }),
		aiSelected:             ui.NewSignal(""),
		aiCountdown:            ui.NewSignal(0),
		aiConfirmOpen:          ui.NewSignal(false),
		aiDocks:                map[string]*aiAssistantState{},
		aiDockOpen:             map[string]bool{},
		quickOpen:              ui.NewSignal(false),
		quickText:              ui.NewSignal(""),
		quickErr:               ui.NewSignal(""),
		keyOpen:                ui.NewSignal(false),
		keyName:                ui.NewSignal("id_ed25519"),
		keyResult:              ui.NewSignal(""),
		importOpen:             ui.NewSignal(false),
		importText:             ui.NewSignal(""),
		importDiag:             ui.NewSignal(""),
		importPreview:          ui.NewSignalFunc([]importedHost(nil), func(a, b []importedHost) bool { return reflect.DeepEqual(a, b) }),
		importOverwrite:        ui.NewSignal(false),
		sessionCSV:             newSessionCSVImportState(),
		trustedEntries:         ui.NewSignalFunc([]model.TrustedHostEntry(nil), func(a, b []model.TrustedHostEntry) bool { return reflect.DeepEqual(a, b) }),
		trustedErr:             ui.NewSignal(""),
		trustedQuery:           ui.NewSignal(""),
		trustedDeleteOpen:      ui.NewSignal(false),
		closeAllOpen:           ui.NewSignal(false),
		groupDeleteOpen:        ui.NewSignal(false),
		groupDeleteMode:        ui.NewSignal(uiT862),
		dialogGate:             make(chan struct{}, 1),
		tabScroll:              ui.NewScrollState(),
		hosts:                  ui.NewSignalFunc([]model.Host(nil), func(a, b []model.Host) bool { return reflect.DeepEqual(a, b) }),
		groups:                 ui.NewSignalFunc([]model.Group(nil), func(a, b []model.Group) bool { return reflect.DeepEqual(a, b) }),
		rev:                    ui.NewSignal(0),
		titleRev:               ui.NewSignal(0),
		hkPrompt:               ui.NewSignal[*hostKeyRequest](nil),
		hostKeys:               map[string]*hostKeyRequest{},
		prompt:                 ui.NewSignal[*promptRequest](nil),
		promptVal:              ui.NewSignal(""),
		startupErr:             ui.NewSignal(""),
		startupOpen:            ui.NewSignal(false),
		searchOpen:             ui.NewSignal(false),
		searchText:             ui.NewSignal(""),
		searchRes:              ui.NewSignal(terminal.SearchStatus{}),
		deleteOpen:             ui.NewSignal(false),
		termViews:              map[string]ui.Element{},
		macroOpen:              ui.NewSignal(false),
		macroName:              ui.NewSignal(""),
		macroCommand:           ui.NewSignal(""),
		macroCommandHeight:     components.NewResizableTextAreaHeight(),
		macroGroup:             ui.NewSignal(""),
		macroShortcut:          ui.NewSignal(ui.KeyShortcut{}),
		macroErr:               ui.NewSignal(""),
		macroConfirm:           ui.NewSignal(false),
		macroList:              ui.NewSignalFunc([]model.Macro(nil), func(a, b []model.Macro) bool { return reflect.DeepEqual(a, b) }),
		macroGroups:            ui.NewSignalFunc([]model.Group(nil), func(a, b []model.Group) bool { return reflect.DeepEqual(a, b) }),
		macroExpanded:          ui.NewSet[string](),
		macroGroupOpen:         ui.NewSignal(false),
		macroGroupFormName:     ui.NewSignal(""),
		macroGroupFormErr:      ui.NewSignal(""),
		macroGroupDeleteOpen:   ui.NewSignal(false),
		macroGroupDeleteMacros: ui.NewSignal(false),
		macroKeys:              map[ui.KeyShortcut]model.Macro{},
		historyQuery:           ui.NewSignal(""),
		historyEntries:         ui.NewSignalFunc([]model.HistoryEntry(nil), func(a, b []model.HistoryEntry) bool { return reflect.DeepEqual(a, b) }),
		historyDockOpen:        map[string]bool{},
		keyVault:               newKeyVaultState(),
		filePanelW:             ui.NewSignal[float32](360),
		filePanels:             map[string]*filePanel{},
		fileDialogOpen:         ui.NewSignal(false),
		fileDialogName:         ui.NewSignal(""),
		fileDialogErr:          ui.NewSignal(""),
		filePanelRev:           ui.NewSignal(0),
		filePanelOpenRev:       ui.NewSignal(0),
		fileTransferRev:        ui.NewSignal(0),
		fileTransferListRev:    ui.NewSignal(0),
		tunnelProto:            ui.NewSignal("local"),
		tunnelListen:           ui.NewSignal("127.0.0.1:8080"),
		tunnelTarget:           ui.NewSignal("127.0.0.1:80"),
		tunnelConfirm:          ui.NewSignal(false),
		tunnelMsg:              ui.NewSignal(""),
		tunnelVersion:          ui.NewSignal(0),
		sessionDockMode:        map[string]string{},
		dockStack:              map[string][]string{},
		tunnelDockOpen:         map[string]bool{},
		tunnelProfiles:         ui.NewSignalFunc([]model.TunnelProfile(nil), func(a, b []model.TunnelProfile) bool { return reflect.DeepEqual(a, b) }),
		tunnelQuery:            ui.NewSignal(""),
		tunnelConfigErr:        ui.NewSignal(""),
		tunnelCfgName:          ui.NewSignal(""),
		tunnelCfgHost:          ui.NewSignal(""),
		tunnelCfgProto:         ui.NewSignal(""),
		tunnelCfgListen:        ui.NewSignal("127.0.0.1:8080"),
		tunnelCfgTarget:        ui.NewSignal("127.0.0.1:80"),
		tunnelDeleteOpen:       ui.NewSignal(false),
		tunnelStartConfirmOpen: ui.NewSignal(false),
		plugins:                newPluginUIState(),
	}
	a.settingsForm = newSettingsForm()
	a.aiForm = newAISettingsForm()
	a.assistantForm = newAIAssistantForm()
	a.form = &hostForm{
		open:          ui.NewSignal(false),
		err:           ui.NewSignal(""),
		name:          ui.NewSignal(""),
		addr:          ui.NewSignal(""),
		port:          ui.NewSignal("22"),
		user:          ui.NewSignal(""),
		group:         ui.NewSignal(""),
		auth:          ui.NewSignal(string(defaultHostAuth)),
		keyPath:       ui.NewSignal("~/.ssh/id_ed25519"),
		certPath:      ui.NewSignal(""),
		password:      ui.NewSignal(""),
		passphrase:    ui.NewSignal(""),
		startup:       ui.NewSignal(""),
		startupHeight: components.NewResizableTextAreaHeight(),
		keyWarn:       ui.NewSignal(""),
		tags:          ui.NewSignal(""),
		environment:   ui.NewSignal(""),
		project:       ui.NewSignal(""),
		notes:         ui.NewSignal(""),
		proxyJump:     ui.NewSignal(""),
		agentForward:  ui.NewSignal(false),
	}
	return a
}

func (a *app) hostByKey(key string) (model.Host, bool) {
	if h, ok := a.transientHosts[key]; ok {
		return h, true
	}
	return a.hostByID(key)
}

func (a *app) hostByID(id string) (model.Host, bool) {
	if id == "" {
		return model.Host{}, false
	}
	for _, h := range a.hosts.Peek() {
		if h.ID == id {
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
	if parsed, err := sshconfig.QuickConnect(arg, os.Getenv("USER")); err == nil {
		id := model.NewID("quick")
		a.transientHosts[id] = model.Host{ID: id, Name: parsed.Name, Addr: parsed.Addr, Port: parsed.Port,
			User: parsed.User, Auth: model.AuthAgent}
		a.openHost(id)
	}
}

func (a *app) refreshStore() {
	if a.services == nil {
		return
	}
	hosts, err := a.services.Hosts.List()
	if err != nil {
		log.Printf("load hosts: %v", err)
		return
	}
	groups, err := a.services.Groups.List()
	if err != nil {
		log.Printf("load groups: %v", err)
		return
	}
	a.hosts.Set(hosts)
	a.groups.Set(groups)
	if a.refreshSessionTitles() {
		a.scheduleSessionPersist()
	}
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
	a.cancelScheduledSessionPersist()
	a.saveSessionRecords(true)
}

func (a *app) persistSessionsInactive() {
	a.cancelScheduledSessionPersist()
	a.saveSessionRecords(false)
}

func (a *app) scheduleSessionPersist() {
	if a == nil || a.services == nil || a.sessionClosed {
		return
	}
	if a.sessionPersistTimer != nil {
		a.sessionPersistTimer.Stop()
	}
	a.sessionPersistGen++
	gen := a.sessionPersistGen
	a.sessionPersistTimer = time.AfterFunc(sessionPersistDelay, func() {
		a.onMain(func() {
			a.runScheduledSessionPersist(gen)
		})
	})
}

func (a *app) runScheduledSessionPersist(gen uint64) {
	if a == nil || gen != a.sessionPersistGen {
		return
	}
	a.sessionPersistTimer = nil
	a.sessionPersistGen++
	a.saveSessionRecords(true)
}

func (a *app) cancelScheduledSessionPersist() {
	if a == nil {
		return
	}
	if a.sessionPersistTimer != nil {
		a.sessionPersistTimer.Stop()
		a.sessionPersistTimer = nil
	}
	a.sessionPersistGen++
}

func (a *app) saveSessionRecords(allowActive bool) {
	if a.services == nil {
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
	if err := a.services.Sessions.Save(records, activeIndex); err != nil {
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
	tabs, _ = a.normalizeSessionTitles(tabs)
	if active < 0 || active >= len(tabs) {
		active = 0
	}
	a.tabs.Set(tabs)
	a.tabIdx.Set(active)
	a.selected.Set(tabs[active].key)
	a.syncPluginDockActivity()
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
	if a.marker != nil {
		if err := a.marker.MarkClean(); err != nil {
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
	return a.termFor(key)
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
}

func sessionTitleWithOrdinal(base string, ordinal int) string {
	if ordinal <= 1 {
		return base
	}
	return fmt.Sprintf(uiT1254, base, ordinal)
}

func (a *app) sessionTitleBase(tab tabItem) (string, string, bool) {
	if tab.local {
		return uiT245, "local", true
	}
	h, ok := a.hostByKey(tab.key)
	if !ok {
		return "", "", false
	}
	identity := h.ID
	if identity == "" {
		identity = tab.key
	}
	if canonical, ok := a.hostByID(identity); ok {
		h = canonical
	}
	base := h.Label()
	if base == "" {
		base = tab.key
	}
	return base, "host:" + identity, true
}

func (a *app) syncPaneTitles(tab tabItem, base string) bool {
	if a.paneTitles == nil {
		a.paneTitles = map[string]string{}
	}
	keys := tab.paneKeys()
	if len(keys) <= 1 {
		if len(keys) == 1 {
			if _, ok := a.paneTitles[keys[0]]; ok {
				delete(a.paneTitles, keys[0])
				return true
			}
		}
		return false
	}
	changed := false
	for i, key := range keys {
		title := sessionTitleWithOrdinal(base, i+1)
		if a.paneTitles[key] != title {
			a.paneTitles[key] = title
			changed = true
		}
	}
	return changed
}

func (a *app) normalizeSessionTitles(tabs []tabItem) ([]tabItem, bool) {
	out := slices.Clone(tabs)
	counts := make(map[string]int, len(out))
	changed := false
	for i := range out {
		base, identity, ok := a.sessionTitleBase(out[i])
		if !ok {
			continue
		}
		counts[identity]++
		if !out[i].manualTitle {
			title := sessionTitleWithOrdinal(base, counts[identity])
			if out[i].title != title {
				out[i].title = title
				changed = true
			}
		}
		paneBase := base
		if out[i].manualTitle && out[i].title != "" {
			paneBase = out[i].title
		}
		if a.syncPaneTitles(out[i], paneBase) {
			changed = true
		}
	}
	return out, changed
}

func (a *app) refreshSessionTitles() bool {
	tabs, changed := a.normalizeSessionTitles(a.tabs.Peek())
	if !changed {
		return false
	}
	a.tabs.Set(tabs)
	a.titleRev.Set(a.titleRev.Peek() + 1)
	return true
}

func (a *app) sessionPaneDisplayTitle(tab tabItem, key string) string {
	base, _, ok := a.sessionTitleBase(tab)
	if !ok {
		return tab.title
	}
	if tab.manualTitle && tab.title != "" {
		base = tab.title
	}
	index := 0
	for i, candidate := range tab.paneKeys() {
		if candidate == key {
			index = i
			break
		}
	}
	return sessionTitleWithOrdinal(base, index+1)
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
	next, _ = a.normalizeSessionTitles(next)
	a.tabs.Set(next)
	a.tabIdx.Set(len(next) - 1)
	a.selected.Set(key)
	a.syncPluginDockActivity()
	a.tabScroll.ScrollTo(float32(len(next)-1)*tabStep, 0)
	a.startConnect(key)
}

func (a *app) startLocalShell(key string) {
	tabKey, _ := pane.Parse(key)
	if tab, ok := a.tabByKey(tabKey); !ok || !tab.local {
		return
	}
	if a.connections() == nil {
		a.setPaneStatus(tabKey, key, "failed", uiT434)
		return
	}
	if err := a.connections().OpenLocalShell(key, tabKey); err != nil {
		a.setPaneStatus(tabKey, key, "failed", uiT434+": "+err.Error())
	}
}

func (a *app) openHost(key string) {
	a.openHostKey(key, false)
}

func (a *app) openHostAndReconnect(key string) {
	a.openHostKey(key, true)
}

func (a *app) openHostKey(key string, reconnect bool) {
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
					a.refreshVisibleHistory()
					a.syncPluginDockActivity()
					if reconnect {
						a.reconnectDisconnectedPane(paneKey)
					}
					if term := a.terminal(paneKey); term != nil {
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
			a.refreshVisibleHistory()
			active := t.activePane()
			if reconnect {
				a.reconnectDisconnectedPane(active)
			}
			if term := a.terminal(active); term != nil {
				term.Focus()
			}
			a.syncPluginDockActivity()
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
	next, _ = a.normalizeSessionTitles(next)
	a.tabs.Set(next)
	a.titleRev.Set(a.titleRev.Peek() + 1)
	a.tabIdx.Set(len(next) - 1)
	a.tabScroll.ScrollTo(float32(len(next)-1)*tabStep, 0)
	a.refreshVisibleHistory()
	a.startConnect(key)
}

// reconnectDisconnectedPane resumes a terminal pane when its sidebar item is
// activated again. Connected tabs stay a no-op; a waiting auto-reconnect timer
// is accelerated into an immediate manual attempt.
func (a *app) reconnectDisconnectedPane(key string) {
	tabKey, _ := pane.Parse(key)
	if tab, ok := a.tabByKey(tabKey); ok && tab.local {
		return
	}
	state := a.tabState(key)
	c := a.connections()
	need := state.status == "disconnected" || state.status == "failed"
	if state.status == "connecting" {
		need = c != nil && !c.Attempting(key)
	}
	if !need {
		return
	}
	a.stopReconnect(key)
	a.setPaneStatus(tabKey, key, "", "")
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
		if c := a.connections(); c != nil {
			c.Close(paneKey)
		}
		delete(a.paneStates, paneKey)
		delete(a.paneTitles, paneKey)
		a.stopTunnelsFor(paneKey)
		a.closeFilePanel(paneKey)
		a.discardAIAssistantPane(paneKey)
		a.pluginPauseDock(paneKey)
	}
	delete(a.transientHosts, tabs[i].key)
	next := slices.Delete(slices.Clone(tabs), i, i+1)
	var titlesChanged bool
	next, titlesChanged = a.normalizeSessionTitles(next)
	a.tabs.Set(next)
	if titlesChanged {
		a.titleRev.Set(a.titleRev.Peek() + 1)
	}
	switch {
	case len(next) == 0:
		a.tabIdx.Set(0)
	case i < a.tabIdx.Peek():
		a.tabIdx.Set(a.tabIdx.Peek() - 1)
	case a.tabIdx.Peek() >= len(next):
		a.tabIdx.Set(len(next) - 1)
	}
	a.persistSessions()
	a.refreshVisibleHistory()
	a.syncPluginDockActivity()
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
		tabs, _ = a.normalizeSessionTitles(tabs)
		a.tabs.Set(tabs)
		a.titleRev.Set(a.titleRev.Peek() + 1)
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
		a.refreshVisibleHistory()
		if term := a.terminal(key); term != nil {
			term.Focus()
		}
		a.syncPluginDockActivity()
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
		if c := a.connections(); c != nil {
			c.Close(key)
		}
		delete(a.paneStates, key)
		delete(a.paneTitles, key)
		a.stopTunnelsFor(key)
		a.closeFilePanel(key)
		a.discardAIAssistantPane(key)
		a.pluginPauseDock(key)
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
		tabs, _ = a.normalizeSessionTitles(tabs)
		a.tabs.Set(tabs)
		a.titleRev.Set(a.titleRev.Peek() + 1)
		a.rev.Set(a.rev.Peek() + 1)
		a.refreshVisibleHistory()
		if term := a.terminal(tabs[i].activePane()); term != nil {
			term.Focus()
		}
		a.syncPluginDockActivity()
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
		n := treeNode{key: "f:" + g.ID, name: g.Name, folder: true, isDefault: g.IsDefault}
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
		roots = append(roots, treeNode{key: ungroupedTreeKey, name: uiT244, folder: true, kids: loose})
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

func (a *app) currentPaneTerm() *terminal.Terminal {
	_, key, ok := a.currentPane()
	if !ok {
		return nil
	}
	return a.termFor(key)
}

func (a *app) startConnect(key string) {
	tabKey, _ := pane.Parse(key)
	if tab, ok := a.tabByKey(tabKey); ok && tab.local {
		a.startLocalShell(key)
		return
	}
	h, ok := a.hostByKey(tabKey)
	if !ok {
		return
	}
	if c := a.connections(); c != nil {
		c.Open(key, tabKey, h, a.isTransient(tabKey))
	}
}

func (a *app) terminalEnded(key string, t application.Terminal, h model.Host) {
	if c := a.connections(); c != nil {
		c.NotifyTerminalEnded(key, t)
	}
	_ = h
}

func (a *app) recordTerminalCommand(key, command string) {
	if a.services == nil {
		return
	}
	tabKey, _ := pane.Parse(key)
	a.services.History.Enqueue(model.HistoryEntry{HostID: tabKey, Command: command, Source: "terminal"})
}

func (a *app) scheduleReconnect(key string) {
	if c := a.connections(); c != nil {
		c.ScheduleReconnect(key)
	}
}

func (a *app) stopReconnect(key string) {
	if c := a.connections(); c != nil {
		c.StopReconnect(key)
	}
}

func (a *app) cancelAttempt(key string) {
	if c := a.connections(); c != nil {
		c.CancelAttempt(key)
	}
}
func (a *app) identityFor(h model.Host) string {
	if a.services == nil {
		return ""
	}
	return a.services.Identities.IdentityFor(h)
}

func (a *app) certificateFor(h model.Host) (string, error) {
	if a.services == nil {
		return "", errors.New(uiT787)
	}
	return a.services.Identities.CertificateFor(h)
}

func (a *app) certificateForConnect(h model.Host) (string, error) {
	if h.Auth != model.AuthKey {
		return "", nil
	}
	return a.certificateFor(h)
}

func (a *app) getSecret(key string) string {
	if a.services == nil {
		return ""
	}
	return a.services.Credentials.MemoryGet(key)
}

func (a *app) setSecret(key, v string) {
	if a.services != nil {
		a.services.Credentials.MemorySet(key, v)
	}
}

func (a *app) sessionCredential(sessionKey, hostID, memorySuffix, keyringSuffix string) string {
	if a.services == nil {
		return ""
	}
	return a.services.Credentials.Resolve(sessionKey, hostID, memorySuffix, keyringSuffix)
}

func (a *app) storedHostCredential(hostID, suffix string) string {
	if a.services == nil {
		return ""
	}
	return a.services.Credentials.StoredHost(hostID, suffix)
}

func (a *app) saveHostCredential(hostID, suffix, value string) error {
	if a.services == nil {
		return nil
	}
	return a.services.Credentials.SaveHost(hostID, suffix, value)
}

func (a *app) deleteHostCredential(hostID, suffix string) {
	if a.services != nil {
		a.services.Credentials.DeleteHostSuffix(hostID, suffix)
	}
}

func (a *app) rememberPromptedPassword(h model.Host, kind, message, value string) {
	if a.services != nil {
		a.services.Credentials.RememberPrompted(h, kind, message, value)
	}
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

func (a *app) pendingHostKey(tabKey string) *hostKeyRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hostKeys[tabKey]
}

func (a *app) enqueueHostKeyRequest(req *hostKeyRequest) {
	if req == nil {
		return
	}
	a.mu.Lock()
	a.hostKeys[req.tabKey] = req
	a.hostKeyQueue = append(a.hostKeyQueue, req)
	a.mu.Unlock()
	a.onMain(func() {
		a.showNextHostKeyPrompt()
		a.rev.Set(a.rev.Peek() + 1)
	})
}

func (a *app) removeHostKeyRequest(req *hostKeyRequest) {
	if req == nil {
		return
	}
	a.mu.Lock()
	if a.hostKeys[req.tabKey] == req {
		delete(a.hostKeys, req.tabKey)
	}
	if len(a.hostKeyQueue) > 0 {
		kept := a.hostKeyQueue[:0]
		for _, item := range a.hostKeyQueue {
			if item != req {
				kept = append(kept, item)
			}
		}
		a.hostKeyQueue = kept
	}
	a.mu.Unlock()
}

func (a *app) showNextHostKeyPrompt() {
	if a == nil || a.hkPrompt == nil {
		return
	}
	a.mu.Lock()
	if a.hkPrompt.Peek() != nil || len(a.hostKeyQueue) == 0 {
		a.mu.Unlock()
		return
	}
	next := a.hostKeyQueue[0]
	a.mu.Unlock()
	a.hkPrompt.Set(next)
	if a.win != nil {
		if a.win.IsMinimized() {
			a.win.Restore()
		}
		a.win.Show()
		a.win.Focus()
	}
}

func (a *app) answerHostKey(req *hostKeyRequest, ok bool) {
	if req == nil {
		return
	}
	a.mu.Lock()
	if req.answered {
		a.mu.Unlock()
		return
	}
	req.answered = true
	a.mu.Unlock()
	a.removeHostKeyRequest(req)
	select {
	case req.result <- ok:
	default:
	}
	if a.hkPrompt != nil && a.hkPrompt.Peek() == req {
		a.hkPrompt.Set(nil)
	}
	a.rev.Set(a.rev.Peek() + 1)
}

func (a *app) askPrompt(ctx context.Context, tabKey, kind, message string) (string, error) {
	if !a.acquireDialog(ctx) {
		return "", ctx.Err()
	}
	defer a.releaseDialog()
	req := &promptRequest{kind: kind, title: uiT022, message: message, result: make(chan promptResult, 1)}
	a.onMain(func() {
		a.promptVal.Set("")
		a.prompt.Set(req)
	})
	select {
	case r := <-req.result:
		a.onMain(func() {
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
		a.onMain(func() {
			if a.prompt.Peek() == req {
				a.prompt.Set(nil)
			}
		})
		return "", ctx.Err()
	case <-time.After(2 * time.Minute):
		a.onMain(func() {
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
	if a.services == nil {
		return model.DefaultSettings()
	}
	cfg, err := a.services.Settings.Get()
	if err != nil {
		log.Printf("load settings: %v", err)
		return model.DefaultSettings()
	}
	return cfg
}

func (a *app) termSize() (int, int) {
	cfg := a.settings()
	cellW, cellH := terminalCellSize(cfg)
	w := int(a.winW.Peek()) - 1 - 2*cfg.PaddingX
	if !a.collapsed.Peek() {
		w -= int(a.sideW.Peek())
	}
	h := int(a.winH.Peek()) - 38 - 34 - 2*cfg.PaddingY
	if a.searchOpen.Peek() && a.searchKey != "" {
		h -= 36
	}
	if tab, ok := a.currentTab(); ok {
		if a.sessionDockOpenForKey(tab.activePane()) {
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
	return a.appThemeResolution().Theme
}

func (a *app) applicationFont() (string, float32) {
	family := model.DefaultAppFontFamily
	if a.appFontFamily != nil {
		if configured := strings.TrimSpace(a.appFontFamily.Peek()); configured != "" {
			family = configured
		}
	}
	size := float32(model.DefaultAppFontSize)
	if a.appFontSize != nil {
		if configured := a.appFontSize.Peek(); configured >= model.MinAppFontSize && configured <= model.MaxAppFontSize {
			size = configured
		}
	}
	return family, size
}

func (a *app) reactiveApplicationFontStyle() s.Attr {
	return s.Dynamic(func() s.Attr {
		a.appFontFamily.Get()
		a.appFontSize.Get()
		family, size := a.applicationFont()
		return s.Of(s.Font(family), s.FontSize(size))
	})
}

func (a *app) terminalTheme() *terminal.Theme {
	resolved := a.resolvedTerminalThemes()
	if a.dark.Peek() && resolved.Dark != nil {
		return resolved.Dark
	}
	if resolved.Light != nil {
		return resolved.Light
	}
	return theme.NewYorkTerminal(a.dark.Peek())
}

func (a *app) appThemeResolution() theme.AppThemeResolution {
	resolved := theme.ResolveAppTheme(a.appTheme.Peek(), a.dark.Peek())
	th := *resolved.Theme
	family, size := a.applicationFont()
	if family != model.DefaultAppFontFamily {
		th.Font = family
	}
	th.FontSize = size
	resolved.Theme = &th
	return resolved
}

func (a *app) appTokens() theme.AppTokens {
	return a.appThemeResolution().Tokens
}

func (a *app) resolvedTerminalThemes() theme.TerminalThemeResolution {
	return theme.ResolveTerminalThemes(model.Settings{
		ThemePreset:   a.appTheme.Peek(),
		Dark:          a.dark.Peek(),
		TerminalTheme: a.terminalThemeSettings.Peek(),
	})
}

func (a *app) applyTheme() {
	resolved := a.appThemeResolution()
	if ctx := activeUIContext(); ctx != nil {
		ctx.SetTheme(resolved.Theme)
		motion := a.reduceMotion.Peek()
		if !motion {
			motion = a.settings().ReduceMotion
		}
		if motion {
			ctx.SetMotion(ui.MotionReduced)
		} else {
			ctx.SetMotion(ui.MotionSystem)
		}
	}
	a.syncWindowBackgrounds(themeBackgroundHex(resolved.Theme.Background))
	a.applyResolvedTerminalThemes(a.resolvedTerminalThemes())
}

func activeUIContext() (ctx *ui.Context) {
	// Window lifecycle callbacks and standalone tests may update theme state
	// outside a view; only an active window context receives SetTheme.
	defer func() {
		if recover() != nil {
			ctx = nil
		}
	}()
	return ui.Current()
}

func (a *app) focusTerminalAfterAction(key string) {
	if a == nil {
		return
	}
	if term := a.terminal(key); term != nil {
		term.Focus()
	}
	if ctx := activeUIContext(); ctx != nil {
		ctx.Post(func() {
			_, current, ok := a.currentPane()
			if !ok || current != key {
				return
			}
			if term := a.terminal(key); term != nil {
				term.Focus()
			}
		})
	}
}

func (a *app) syncWindowBackgrounds(color string) {
	a.windowBackground = color
	if a.mainWindowBackground != nil {
		_ = a.mainWindowBackground.SetBackgroundColor(color)
	} else if a.win != nil {
		_ = a.win.SetBackgroundColor(color)
	}
	if a.settingsWin != nil {
		_ = a.settingsWin.SetBackgroundColor(color)
	}
}

func (a *app) applyResolvedTerminalThemes(resolved theme.TerminalThemeResolution) {
	if resolved.Light == nil {
		resolved.Light = theme.NewYorkTerminal(false)
	}
	if resolved.Dark == nil && a.terminalThemeSettings.Peek().Mode != model.TerminalThemeSingle {
		resolved.Dark = theme.NewYorkTerminal(true)
	}
	if a.appliedTerminalLight == resolved.Light && a.appliedTerminalDark == resolved.Dark {
		return
	}
	a.appliedTerminalLight, a.appliedTerminalDark = resolved.Light, resolved.Dark
	if a.connections() == nil {
		return
	}
	for _, term := range a.connections().Terminals() {
		if t, ok := term.(interface {
			SetTheme(*terminal.Theme, *terminal.Theme)
		}); ok && t != nil {
			t.SetTheme(resolved.Light, resolved.Dark)
		}
	}
}

func themeBackgroundHex(c s.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

const monoFontFamily = "JetBrains Mono, Noto Sans Mono CJK SC, DejaVu Sans Mono, monospace"

var (
	rootStyle = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background), s.TextColor(s.Palette.Text))
	topStyle  = s.Of(s.Width(s.Fill), s.Height(38), s.Direction(s.Horizontal), s.Align(s.Stretch),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border))
	sideStyle = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(s.Palette.Border))
	muted   = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	muted12 = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	bold13  = s.Of(s.FontSize(13), s.FontWeight(s.Semibold))
	bold14  = s.Of(s.FontSize(14), s.FontWeight(s.Semibold))
	mono    = s.Font(monoFontFamily)
)

func (a *app) dialogStyle(width float32) s.Attr {
	return s.Of(s.Width(width), s.Padding(20), s.Gap(14), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6),
		s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: a.appTokens().Shadow}))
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
		attrs = append(attrs, s.Hover(s.Background(s.Palette.Danger), s.TextColor(a.appTokens().OnDanger)))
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
	)).OnClick(func() { a.nav.Set(i); a.syncPluginDockActivity() }).Children(func() {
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
				a.pluginCenterTopBarButton()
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
		a.topIconButton(iconCopy, uiT124, a.copyTerminalSelection)
		a.topIconButton(iconPaste, uiT314, a.pasteIntoTerminal)
		a.topIconButton(iconClear, uiT264, a.clearActiveTerminal)
		a.topIconButton(iconSearch, uiT115, a.searchTerminal)
		a.topIconButton(iconHistory, uiT112, a.openHistory)
		a.topIconButton(iconFiles, uiT221, func() { a.openSFTP() })
		a.topIconButton(iconTunnel, uiT307, func() { a.openTunnel() })
		if a.aiAssistantEnabled() {
			a.topIconButton(iconAI, uiT974, a.openAIAssistant)
		}
		a.topIconButton(iconSplit, uiT104, a.splitCurrentTab)
		a.sessionPluginToolbar(tab)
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
			if a.aiAssistantEnabled() {
				m.Item(uiT974).OnClick(a.openAIAssistant)
			}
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
	selection := term.Selection()
	if selection.Text == "" {
		ui.Current().Toast(uiT316)
		return
	}
	ui.Current().Clipboard().SetText(selection.Text)
	ui.Current().Toast(uiT166)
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
	_, key, ok := a.currentPane()
	if c := a.connections(); ok && c != nil {
		c.DiscardReconnectContent(key)
	}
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
	t := a.terminal(a.searchKey)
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
	if t := a.terminal(a.searchKey); t != nil {
		t.SearchNext()
	}
}

func (a *app) searchPrevious() {
	if t := a.terminal(a.searchKey); t != nil {
		t.SearchPrevious()
	}
}

func (a *app) closeSearch() {
	key := a.searchKey
	if t := a.terminal(a.searchKey); t != nil {
		t.EndSearch()
	}
	a.searchRes.Set(terminal.SearchStatus{})
	a.searchOpen.Set(false)
	a.searchKey = ""
	if t := a.terminal(key); t != nil {
		t.Focus()
	}
}

func (a *app) toggleTheme() {
	next := !a.dark.Peek()
	if a.settingsOpen.Peek() && a.settingsForm != nil {
		a.settingsForm.appDark.Set(next)
	}
	a.dark.Set(next)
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
			m.Item(t.title).Checked(i == a.tabIdx.Peek()).OnClick(func() { a.selectTab(i) })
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
	id := model.NewID("dup")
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
	tabs, _ = a.normalizeSessionTitles(tabs)
	a.tabs.Set(tabs)
	a.titleRev.Set(a.titleRev.Peek() + 1)
	a.persistSessions()
	a.renameOpen.Set(false)
}

func (a *app) renameDialog() {
	ui.Dialog(a.renameOpen, func(panel ui.Element) {
		panel.Style(a.dialogStyle(420))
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
		panel.Style(a.dialogStyle(480))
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
			if c := a.connections(); c != nil {
				c.Close(paneKey)
			}
			delete(a.paneStates, paneKey)
			delete(a.paneTitles, paneKey)
			a.stopTunnelsFor(paneKey)
			a.closeFilePanel(paneKey)
			a.discardAIAssistantPane(paneKey)
			a.pluginPauseDock(paneKey)
		}
	}
	next, changed := a.normalizeSessionTitles(next)
	a.tabs.Set(next)
	if changed {
		a.titleRev.Set(a.titleRev.Peek() + 1)
	}
	a.tabIdx.Set(0)
	a.selected.Set(next[0].key)
	a.persistSessions()
	a.refreshVisibleHistory()
	a.syncPluginDockActivity()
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
					)).OnClick(func() { a.nav.Set(1); a.syncPluginDockActivity() }).Children(func() {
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
							if n.key == ungroupedTreeKey {
								a.form.group.Set(uiT244)
							} else {
								a.form.group.Set(n.name)
							}
						})
						if n.key != ungroupedTreeKey {
							id := strings.TrimPrefix(n.key, "f:")
							if !n.isDefault {
								m.Item(uiT855).OnClick(func() { a.setDefaultGroup(id) })
							}
							m.Item(uiT319).OnClick(func() {
								a.groupEditID = id
								a.groupNewName.Set(n.name)
								a.groupOpen.Set(true)
							})
							m.Item(uiT088).Danger().Disabled(n.isDefault).OnClick(func() {
								a.openGroupDeleteDialog(id)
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
				r.Element().ContextMenu(func(m *ui.Menu) {
					m.Item(uiT195).OnClick(func() { a.openHostAndReconnect(h.ID) })
					m.Item(uiT120).OnClick(func() { a.duplicateHost(*h) })
					m.Item(uiT125).OnClick(func() {
						mygo.Clipboard.WriteText(h.User + "@" + h.Addr + ":" + fmt.Sprint(h.Port))
						ui.Current().Toast(uiT164 + h.User + "@" + h.Addr)
					})
					m.Item(uiT1248).OnClick(func() { a.copySessionDetails(*h) })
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
					a.openHostAndReconnect(n.host.ID)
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

func (a *app) copySessionDetails(h model.Host) {
	port := h.Port
	if port == 0 {
		port = 22
	}
	password := a.sessionCredential(h.ID, h.ID, "", "#password")
	details := strings.Join([]string{
		uiT1250 + h.Addr,
		uiT1251 + strconv.Itoa(port),
		uiT1252 + h.User,
		uiT1253 + password,
	}, "\n")
	a.writeSensitiveClipboard(details)
	a.toast(uiT1249)
}

func (a *app) writeSensitiveClipboard(text string) {
	if a != nil && a.copyText != nil {
		a.copyText(text)
		return
	}
	_ = mygo.Clipboard.Write(mygotransfer.TextData(text), mygo.ClipboardOptions{Concealed: true})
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
				case uiT395:
					a.openTunnelConfig()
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
	if a.services == nil {
		return
	}
	ui.Dynamic(func() {
		macros := a.macroList.Get()
		views := macroGroupViews(a.macroGroups.Get(), macros)
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(2, 4)).ContextMenu(func(menu *ui.Menu) {
				menu.Item(uiT311).OnClick(a.openMacroGroupManager)
			}).Children(func() {
				ui.Text(uiT182).Style(s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted)))
				ui.Spacer()
				a.smallIconButton(iconFolder, uiT311, a.openMacroGroupManager)
				a.smallIconButton(iconPlus, uiT228, func() { a.openMacroForm("") })
			})
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					for _, view := range views {
						key := "mf:" + view.group.ID
						expanded := a.macroExpanded.Has(key)
						a.macroGroupSidebarRow(view.group, expanded)
						if !expanded {
							continue
						}
						for _, macro := range view.macros {
							a.macroSidebarRow(macro)
						}
					}
				})
			})
		})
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
				case 2:
					a.tunnelConfigPage()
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
			a.titleRev.Get()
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

type terminalStructure struct {
	tabIndex  int
	tabKey    string
	paneKeys  [2]string
	paneCount int
	paneIndex int
}

type terminalBodyViewKey struct {
	filePanelRev int
	structure    terminalStructure
	dockOpen     bool
}

type terminalContentViewKey struct {
	structure terminalStructure
	rev       int
}

func (a *app) terminalStructure() terminalStructure {
	tabs := a.tabs.Get()
	index := a.tabIdx.Get()
	key := terminalStructure{tabIndex: index, paneIndex: -1}
	if index < 0 || index >= len(tabs) {
		return key
	}
	tab := tabs[index]
	keys := tab.paneKeys()
	key.tabKey = tab.key
	key.paneIndex = tab.paneIdx
	key.paneCount = min(len(keys), len(key.paneKeys))
	for i := 0; i < key.paneCount; i++ {
		key.paneKeys[i] = keys[i]
	}
	return key
}

func (a *app) terminalBodyKey() terminalBodyViewKey {
	structure := a.terminalStructure()
	key := terminalBodyViewKey{filePanelRev: a.filePanelOpenRev.Get(), structure: structure}
	tabs := a.tabs.Peek()
	if structure.tabIndex >= 0 && structure.tabIndex < len(tabs) {
		key.dockOpen = a.sessionDockOpenForKey(tabs[structure.tabIndex].activePane())
	}
	return key
}

func (a *app) terminalContentKey() terminalContentViewKey {
	return terminalContentViewKey{structure: a.terminalStructure(), rev: a.rev.Get()}
}

func (a *app) reactiveTabTitle(tab tabItem) func() string {
	return func() string {
		a.titleRev.Get()
		if current, ok := a.tabByKey(tab.key); ok && current.title != "" {
			return current.title
		}
		if tab.title != "" {
			return tab.title
		}
		return tab.key
	}
}

func (a *app) reactivePaneTitle(tab tabItem, key string) func() string {
	return func() string {
		a.titleRev.Get()
		current := tab
		if found, ok := a.tabByKey(tab.key); ok {
			current = found
		}
		return a.sessionPaneDisplayTitle(current, key)
	}
}

func (a *app) terminalBody() {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(s.Palette.Background)).Children(func() {
		ui.Show(func() bool { return a.searchOpen.Get() && a.searchKey != "" }, func() { a.findBar() })
		ui.DynamicOn(a.terminalBodyKey, func(terminalBodyViewKey) {
			tab, ok := a.currentTab()
			if !ok {
				a.terminalContent()
				return
			}
			if a.sessionDockOpenForKey(tab.activePane()) {
				ui.Split(a.filePanelW, func() {
					a.terminalContent()
				}, func() {
					a.sessionDock()
				}).Second().Limits(ui.SplitLimits{FirstMin: 320, SecondMin: 280, SecondMax: 720}).
					Reset(360).Gap(0).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
				return
			}
			a.terminalContent()
		})
	})
}

func (a *app) terminalContent() {
	ui.DynamicOn(a.terminalContentKey, func(terminalContentViewKey) {
		tabs := a.tabs.Peek()
		i := a.tabIdx.Peek()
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
	tabTitle := a.reactiveTabTitle(tab)
	paneTitle := a.reactivePaneTitle(tab, key)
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
				a.connectingState(tabTitle, key)
				return
			}
			if state.status == "failed" || state.status == "disconnected" {
				a.errorState(tabTitle, state.err, key)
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

func (a *app) connectingState(name func() string, key string) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
		ui.Icon(iconServer).Style(s.Width(34), s.Height(34), s.TextColor(s.Palette.Warning))
		ui.Text(func() string { return uiT257 + name() }).Style(s.Of(s.FontSize(15), s.FontWeight(s.Medium)))
		ui.Text(uiT174).Style(muted12)
		a.outlineButton(uiT100, func() {
			a.cancelAttempt(key)
			a.setTabStatus(key, "failed", uiT162)
		})
	})
}

func (a *app) errorState(name func() string, message, key string) {
	if message == "" {
		message = uiT375
	}
	tabKey, _ := pane.Parse(key)
	local := false
	if tab, ok := a.tabByKey(tabKey); ok && tab.local {
		local = true
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		ui.Icon(iconServer).Style(s.Width(34), s.Height(34), s.TextColor(s.Palette.Danger))
		ui.Text(func() string {
			heading := name()
			if !local {
				heading += uiT002
			}
			return heading
		}).Style(s.Of(s.FontSize(20), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text)))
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
		if group, ok := a.defaultGroup(); ok {
			f.group.Set(group.Name)
		} else {
			f.group.Set(uiT244)
		}
		f.auth.Set(string(defaultHostAuth))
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
		if h.GroupID == "" {
			f.group.Set(uiT244)
		} else {
			f.group.Set(a.groupName(h.GroupID))
		}
		f.auth.Set(string(h.Auth))
		f.keyPath.Set(h.KeyPath)
		f.certPath.Set(h.CertPath)
		f.password.Set("")
		f.passphrase.Set("")
		if h.Auth == model.AuthPassword {
			if v := a.storedHostCredential(h.ID, "#password"); v != "" {
				f.password.Set(v)
			} else if v := a.sessionCredential(h.ID, h.ID, "", "#password"); v != "" {
				f.password.Set(v)
			}
		}
		if h.Auth == model.AuthKey {
			if v := a.storedHostCredential(h.ID, "#passphrase"); v != "" {
				f.passphrase.Set(v)
			} else if v := a.sessionCredential(h.ID, h.ID, "#passphrase", "#passphrase"); v != "" {
				f.passphrase.Set(v)
			}
		}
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
	addr := model.NormalizeAddress(f.addr.Peek())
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
	if a.services != nil {
		selected := strings.TrimSpace(f.group.Peek())
		switch selected {
		case "":
			group, ok, err := a.services.Groups.Default()
			if err != nil {
				f.err.Set(err.Error())
				return
			}
			if ok {
				groupID = group.ID
			}
		case uiT244:
			groupID = ""
		default:
			group, ok, err := a.services.Groups.FindByName(selected)
			if err != nil {
				f.err.Set(err.Error())
				return
			}
			if !ok {
				f.err.Set(uiT282)
				return
			}
			groupID = group.ID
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
		if a.services == nil {
			f.err.Set(uiT218)
			return
		}
		info, err := a.services.Identities.CheckKey(keyPath)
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
		if err := application.ValidateProxyJump(proxyJump); err != nil {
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
	if a.services == nil {
		f.err.Set(uiT218)
		return
	}
	saved, err := a.services.Hosts.Save(h)
	if err != nil {
		f.err.Set(err.Error())
		return
	}
	h = saved
	if auth == model.AuthPassword {
		if p := f.password.Peek(); p != "" {
			a.setSecret(h.ID, p)
			if err := a.saveHostCredential(h.ID, "#password", p); err != nil {
				f.err.Set(err.Error())
				return
			}
			_ = a.saveSecretToKeyring(h.ID, p, "")
		} else {
			a.setSecret(h.ID, "")
			a.deleteHostCredential(h.ID, "#password")
		}
	}
	if auth == model.AuthKey {
		if p := f.passphrase.Peek(); p != "" {
			a.setSecret(h.ID+"#passphrase", p)
			if err := a.saveHostCredential(h.ID, "#passphrase", p); err != nil {
				f.err.Set(err.Error())
				return
			}
			_ = a.saveSecretToKeyring(h.ID, "", p)
		} else {
			a.setSecret(h.ID+"#passphrase", "")
			a.deleteHostCredential(h.ID, "#passphrase")
		}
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
	// Credential prompts must not dismiss on an outside click or Escape:
	// the connection attempt is waiting for an answer, and closing only the
	// visual dialog would leave it stuck in "connecting" until timeout.
	// A modal overlay without layerOutside/layerEscape keeps the prompt open
	// until the user explicitly confirms or cancels it.
	ui.Show(func() bool { return a.prompt.Get() != nil }, func() {
		ui.Overlay(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center),
				s.Padding(24), s.Background(a.appTokens().Scrim)).Modal().Children(func() {
				ui.Dynamic(func() {
					req := a.prompt.Get()
					if req == nil {
						return
					}
					ui.Column().Role(ui.RoleDialog).Style(s.Width(420), s.Padding(20), s.Gap(14), s.Background(s.Palette.Surface),
						s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6),
						s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: a.appTokens().Shadow})).Children(func() {
						ui.Text(req.title).Style(s.Of(s.FontSize(16), s.FontWeight(s.Semibold)))
						ui.Text(req.message).Style(muted12)
						ui.TextInput(a.promptVal).Password(true).Placeholder(uiT355).
							OnSubmit(func() { a.submitPrompt(true) }).
							Style(s.Width(s.Fill), s.Height(30), s.FontSize(12)).AutoFocus()
						ui.Row().Style(s.Direction(s.Horizontal), s.Justify(s.End), s.Gap(8)).Children(func() {
							a.outlineButton(uiT098, func() { a.submitPrompt(false) })
							ui.PrimaryButton(uiT284).OnClick(func() { a.submitPrompt(true) })
						})
					})
				})
			})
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
	if a.services == nil || id == "" {
		return
	}
	if err := a.services.Hosts.Delete(id); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	_ = a.services.Credentials.DeleteHost(id)
	for i, t := range a.tabs.Peek() {
		if t.key == id {
			a.closeTab(i)
			break
		}
	}
	a.deleteID = ""
	a.deleteOpen.Set(false)
	a.refreshStore()
	a.refreshTunnelProfiles()
}

func (a *app) deleteHostDialog() {
	title := func() string {
		a.deleteOpen.Get()
		a.hosts.Get()
		host, _ := a.hostByKey(a.deleteID)
		if host.ID == "" {
			return uiT091
		}
		return uiT089 + host.Label() + "”？"
	}
	message := func() string {
		a.deleteOpen.Get()
		a.hosts.Get()
		host, _ := a.hostByKey(a.deleteID)
		if host.ID == "" {
			return uiT365
		}
		openTabs := 0
		for _, t := range a.tabs.Get() {
			if t.key == host.ID {
				openTabs++
			}
		}
		text := fmt.Sprintf(uiT154, host.User, host.Address(), openTabs)
		if a.services != nil && a.services.TunnelProfiles != nil {
			if profiles, err := a.services.TunnelProfiles.ListForHost(host.ID); err == nil && len(profiles) > 0 {
				text += "\n" + fmt.Sprintf(uiT820, len(profiles))
			}
		}
		return text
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
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: a.appTokens().Shadow}))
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
		areaField := func(label, placeholder string, value *ui.Signal[string], height *ui.Signal[float32]) {
			ui.Column().Style(s.Gap(4)).Children(func() {
				ui.Text(label).Style(s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted)))
				components.ResizableTextArea(value, height, label, placeholder, uiT1236)
			})
		}
		ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT103).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.TextInput(f.name).Placeholder(uiT1235).Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
			})
			ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
				ui.Text(uiT079).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted)))
				ui.Select(f.group, func() []string { return a.hostGroupOptions() }).Label(uiT079).
					Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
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
				ui.TextInput(f.user).Placeholder("root").Style(s.Width(s.Fill), s.Height(30), s.FontSize(12))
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
		areaField(uiT279, "tmux new -A -s main", f.startup, f.startupHeight)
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
			a.sessionCreateMenuButton()
		})
		ui.Column().Style(s.Padding(4, 24, 24, 24), s.Grow(1), s.MinHeight(0), s.Gap(10)).Children(func() {
			a.sessionAssetTabs()
			ui.Dynamic(func() {
				if a.sessionAssetTab.Get() == 1 {
					a.sessionGroupList()
				} else {
					a.sessionManagementList()
				}
			})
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
	ui.Watch(func() *hostKeyRequest { return a.hkPrompt.Get() }, func(cur, prev *hostKeyRequest) {
		if prev != nil && cur == nil {
			a.answerHostKey(prev, false)
		}
	})
	// Window-level theming keeps native UI and the running terminals in
	// sync without taking the global app appearance lock from an event
	// handler, which stalls in the Tester and adds no value with a custom
	// title bar.
	ui.Dynamic(func() {
		a.appTheme.Get()
		a.dark.Get()
		a.appFontFamily.Get()
		a.appFontSize.Get()
		a.applyTheme()
	})
	ui.Column().Style(rootStyle, a.reactiveApplicationFontStyle()).Children(func() {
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
	a.groupFormDialog()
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
	a.macroGroupManagerDialog()
	a.macroGroupDeleteDialog()
	a.macroConfirmDialog()
	a.tunnelDeleteDialog()
	a.tunnelStartConfirmDialog()
	a.filePanelDialog()
	a.aiApprovalDialog()
	a.hostKeyDialog()
}

func (a *app) clipboardDialog() {
	ui.DialogFor(a.clipPrompt, func(req *application.OSC52Request, panel ui.Element) {
		panel.Style(s.Width(430), s.Padding(20), s.Gap(14), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: a.appTokens().Shadow}))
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

// Dependencies is assembled by cmd/mterm and passed to the presentation layer.
type Dependencies struct {
	Services            *application.Services
	TerminalPort        application.TerminalPort
	TerminalPortFactory func() application.TerminalPort
	CommandCapture      func(io.ReadWriteCloser, string, func(string)) io.ReadWriteCloser
	SessionMarker       application.SessionRunMarker
	BuildInfo           buildinfo.Info
}

// DependencyFactory builds dependencies once the MyGo runtime is ready.
type DependencyFactory func() (Dependencies, error)

// Run starts the native MyGo desktop application. The composition root owns
// storage/log/adapters inside factory; presentation owns window lifecycle and
// view state.
func Run(factory DependencyFactory) error {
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
		return nil
	}
	configureUpdater()
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		a.onMain(func() {
			a.showMainWindow()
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
		mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { a.setQuitting(true) })
		mygo.App.OnQuitCanceled(func() { a.setQuitting(false) })
		mygo.App.OnActivate(func(hasVisibleWindows bool) {
			if !hasVisibleWindows {
				a.onMain(a.showMainWindow)
			}
		})
		a.newSettingsWin = a.newNativeSettingsWindow
		if a.plugins != nil {
			a.plugins.newWin = a.newNativePluginCenterWindow
		}
		deps, err := factory()
		if err != nil {
			log.Printf("initialize dependencies: %v", err)
			a.startupErr.Set(err.Error())
			a.startupOpen.Set(true)
		} else {
			a.applyDependencies(deps)
			if err := a.initState(); err != nil {
				log.Printf("init state: %v", err)
				a.startupErr.Set(err.Error())
				a.startupOpen.Set(true)
			}
		}
		terminalReady := true
		if err := terminal.Load(); err != nil {
			terminalReady = false
			log.Printf("terminal unavailable: %v", err)
			a.startupErr.Set(terminalUnavailableMessage(err))
			a.startupOpen.Set(true)
		}
		var win *mygo.Window
		initialBackground := themeBackgroundHex(a.theme().Background)
		win = mygo.NewWindow(mygo.WindowOptions{
			Title:           "mterm — SSH Manager",
			Width:           1380,
			Height:          860,
			MinWidth:        820,
			MinHeight:       500,
			Frameless:       true,
			StateKey:        "mterm.main",
			BackgroundColor: initialBackground,
			Content: ui.View(func() {
				a.view(win)
			}),
		})
		a.win = win
		a.mainWindowBackground = win
		a.windowBackground = initialBackground
		win.OnClose(func(e *mygo.CloseEvent) {
			a.handleMainWindowClose(e.PreventDefault, func() { win.Hide() })
		})
		win.OnHide(a.suspendPluginDocks)
		win.OnMinimize(a.suspendPluginDocks)
		win.OnShow(a.resumePluginDocks)
		win.OnRestore(a.resumePluginDocks)
		a.syncTrayForCloseBehavior(a.settings().CloseBehavior)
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
		win.OnReadyToShow(func() {
			if a.services != nil && a.services.AI != nil {
				if err := a.services.AI.AutoStart(context.Background()); err != nil {
					log.Printf("start MCP server: %v", err)
				}
			}
		})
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
			a.discardSettingsPreview()
			a.destroyTray()
			a.destroySettingsWindow()
			_ = a.saveSettings()
			a.finishSessionRun()
			a.closeAllFilePanels()
			if a.services != nil && a.services.Assistant != nil {
				a.services.Assistant.Close()
			}
			if a.services != nil && a.services.AI != nil {
				a.services.AI.Close()
			}
			if a.services != nil && a.services.Tunnels != nil {
				a.services.Tunnels.CloseAll()
			}
			if c := a.connections(); c != nil {
				c.CloseAll()
			}
			if a.services != nil && a.services.History != nil {
				a.services.History.Close()
			}
		})
	})
	return mygo.App.Run()
}

func configureUpdater() {
	mygo.Use(updater.New(updater.Options{Language: "zh-Hans"}))
	if runtime.GOOS != "darwin" {
		return
	}
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: "mterm", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updater.MenuItem(),
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleFileMenu},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu},
		{Role: mygo.RoleWindowMenu},
	}))
}

func (a *app) applyDependencies(deps Dependencies) {
	a.services = deps.Services
	if deps.BuildInfo != (buildinfo.Info{}) {
		a.buildInfo = deps.BuildInfo
	}
	a.terminalPort = deps.TerminalPort
	if a.terminalPort == nil && deps.TerminalPortFactory != nil {
		a.terminalPort = deps.TerminalPortFactory()
	}
	a.commandCapture = deps.CommandCapture
	a.marker = deps.SessionMarker
	if a.services == nil {
		return
	}
	if a.services.HostKeys != nil {
		a.services.HostKeys.SetConfirmer(a)
	}
	if a.services.Connections != nil {
		if a.terminalPort != nil {
			a.services.Connections.SetTerminalPort(a.terminalPort)
		}
		if a.commandCapture != nil {
			a.services.Connections.SetCommandCapture(a.commandCapture)
		}
		a.services.Connections.SetPrompter(a)
		a.services.Connections.SetHooks(a.connectionHooks())
	}
	a.bindAIServices()
	a.bindPluginServices()
}

// initState loads persisted view state after dependencies are attached.
func (a *app) initState() error {
	if a.marker != nil {
		unclean, err := a.marker.WasUnclean()
		if err != nil {
			log.Printf("read session marker: %v", err)
		}
		a.uncleanPrevious = unclean
		if err := a.marker.MarkRunning(); err != nil {
			log.Printf("write session marker: %v", err)
		}
	}
	if a.services == nil || a.services.Connections == nil {
		return errors.New(uiT788)
	}
	if a.services.Macros != nil {
		a.purgeLegacyDefaultMacros()
		a.refreshMacroBindings()
	}
	if a.services.TunnelProfiles != nil {
		a.refreshTunnelProfiles()
	}
	if warnings := a.services.Settings.Warnings(); len(warnings) > 0 {
		a.settingsWarn = uiT330 + strings.Join(warnings, "、")
	}
	s, err := a.services.Settings.Get()
	if err != nil {
		return err
	}
	a.appTheme.Set(s.ThemePreset)
	a.dark.Set(s.Dark)
	a.appFontFamily.Set(s.AppFontFamily)
	a.appFontSize.Set(s.AppFontSize)
	a.terminalThemeSettings.Set(s.TerminalTheme)
	a.reduceMotion.Set(s.ReduceMotion)
	if resolved := a.appThemeResolution(); len(resolved.Warnings) > 0 {
		log.Printf("settings: application theme %q unavailable; using %s", s.ThemePreset, theme.AppThemeNewYork)
	}
	if resolved := a.resolvedTerminalThemes(); len(resolved.Warnings) > 0 {
		log.Printf("settings: terminal theme fallback active for mode %q", s.TerminalTheme.Mode)
	}
	a.sideW.Set(s.SideWidth)
	a.filePanelW.Set(s.FilePanelWidth)
	a.collapsed.Set(s.Collapsed)
	a.nav.Set(s.Nav)
	a.refreshStore()
	records, active, err := a.services.Sessions.Restore()
	if err != nil {
		log.Printf("restore sessions: %v", err)
	} else {
		a.restoreSessions(records, active)
	}
	if len(a.hosts.Peek()) == 0 {
		importSSHConfig(a)
	}
	if len(a.hosts.Peek()) == 0 {
		a.openHostForm(nil)
	}
	return nil
}

// purgeLegacyDefaultMacros removes the four macros that older builds
// inserted automatically. User-created macros and edited entries stay.
func (a *app) purgeLegacyDefaultMacros() {
	if a == nil || a.services == nil || a.services.Macros == nil {
		return
	}
	items, err := a.services.Macros.List()
	if err != nil {
		log.Printf("list macros: %v", err)
		return
	}
	kept := make([]model.Macro, 0, len(items))
	removed := 0
	for _, item := range items {
		if command, ok := legacyDefaultMacros[item.ID]; ok && item.Command == command {
			removed++
			continue
		}
		kept = append(kept, item)
	}
	if removed == 0 {
		return
	}
	if err := a.services.Macros.Replace(kept); err != nil {
		log.Printf("remove legacy default macros: %v", err)
	}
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

func parseSSHConfigDetailed(data []byte, fallbackUser string) ([]importedHost, []sshconfig.Diagnostic) {
	hosts, diags := sshconfig.Parse(data, fallbackUser)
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
	if a.services == nil || a.services.Imports == nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	preview, err := a.services.Imports.PreviewSSHConfig(filepath.Join(home, ".ssh", "config"), os.Getenv("USER"))
	if err != nil || len(preview.Hosts) == 0 {
		return
	}
	if _, err := a.services.Imports.ImportSSHConfig(preview.Hosts, false, uiT024); err != nil {
		log.Printf("import SSH config: %v", err)
		return
	}
	a.refreshStore()
}
func (a *app) saveSettings() error {
	if a.services == nil {
		return nil
	}
	s, err := a.services.Settings.Get()
	if err != nil {
		return err
	}
	s.ThemePreset = a.appTheme.Peek()
	s.Dark = a.dark.Peek()
	s.TerminalTheme = a.terminalThemeSettings.Peek()
	s.SideWidth = a.sideW.Peek()
	s.FilePanelWidth = a.filePanelW.Peek()
	s.Collapsed = a.collapsed.Peek()
	s.Nav = a.nav.Peek()
	return a.services.Settings.Save(s)
}
