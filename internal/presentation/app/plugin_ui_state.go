package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	pluginapi "mterm/pkg/pluginapi/v1"

	"mterm/internal/application"
	"mterm/internal/domain/plugin"
	"mterm/internal/domain/security"
)

type pluginDockKey struct {
	sessionKey string
	pluginID   string
}

type pluginFormControl struct {
	kind          string
	id            string
	text          *ui.Signal[string]
	boolean       *ui.Signal[bool]
	selectOptions []pluginapi.Option
}

type pluginDockState struct {
	key        pluginDockKey
	pluginID   string
	entryID    string
	pluginName string
	scope      string

	response      pluginapi.UIResponse
	hasResponse   bool
	loading       bool
	refreshing    bool
	paused        bool
	err           string
	notBefore     time.Time
	formControls  map[string]*pluginFormControl
	refreshTimer  *time.Timer
	refreshSeq    uint64
	cancelRequest context.CancelFunc
	scroll        *ui.ScrollState
	view          *ui.Signal[pluginapi.View]
	status        *ui.Signal[pluginDockStatus]
}

type pluginDockStatus struct {
	loading     bool
	refreshing  bool
	hasResponse bool
	err         string
}

func (s *pluginDockState) ensureReactiveState() {
	if s == nil {
		return
	}
	if s.scroll == nil {
		s.scroll = ui.NewScrollState()
	}
	if s.view == nil {
		s.view = ui.NewSignalFunc(s.response.View, func(a, b pluginapi.View) bool {
			return reflect.DeepEqual(a, b)
		})
	}
	if s.status == nil {
		s.status = ui.NewSignal(pluginDockStatus{
			loading: s.loading, refreshing: s.refreshing, hasResponse: s.hasResponse, err: s.err,
		})
	}
}

func (s *pluginDockState) syncReactiveState() {
	if s == nil {
		return
	}
	s.ensureReactiveState()
	s.view.Set(s.response.View)
	s.syncReactiveStatus()
}

func (s *pluginDockState) syncReactiveStatus() {
	if s == nil || s.status == nil {
		return
	}
	s.status.Set(pluginDockStatus{
		loading: s.loading, refreshing: s.refreshing, hasResponse: s.hasResponse, err: s.err,
	})
}

type pluginInstallConsent struct {
	pluginID         string
	name             string
	version          string
	publisher        string
	fingerprint      string
	publisherKey     string
	trust            plugin.TrustLevel
	platform         string
	size             int64
	sha256           string
	description      string
	manifest         plugin.Manifest
	permissions      []plugin.PermissionInfo
	checks           map[string]*ui.Signal[bool]
	confirmPublisher *ui.Signal[bool]
	mismatches       *ui.Signal[[]application.PluginInstallMismatch]
	forceMismatch    *ui.Signal[bool]
	err              *ui.Signal[string]
	bundled          bool
	catalog          *plugin.CatalogEntry
	path             string
	source           string
}

type pluginImportDialog struct {
	path *ui.Signal[string]
	err  *ui.Signal[string]
}

type pluginUpdateConsent struct {
	pluginID      string
	version       string
	added         []string
	addedBg       bool
	notes         string
	mismatches    *ui.Signal[[]application.PluginInstallMismatch]
	forceMismatch *ui.Signal[bool]
	busy          *ui.Signal[bool]
	err           *ui.Signal[string]
}

type pluginUninstallDialog struct {
	pluginID   string
	name       string
	removeData *ui.Signal[bool]
	err        *ui.Signal[string]
}

type pluginConfigDialog struct {
	pluginID  string
	schemaRaw []byte
	fields    []plugin.ConfigField
	values    map[string]*ui.Signal[string]
	bools     map[string]*ui.Signal[bool]
	err       *ui.Signal[string]
}

type pluginLogsDialog struct {
	pluginID string
	name     string
	logs     *ui.Signal[[]string]
}

type pluginSourceDialog struct {
	name *ui.Signal[string]
	url  *ui.Signal[string]
	key  *ui.Signal[string]
	err  *ui.Signal[string]
}

type pluginUIState struct {
	open   *ui.Signal[bool]
	win    settingsWindowHandle
	newWin func(func()) settingsWindowHandle

	tab      *ui.Signal[int]
	search   *ui.Signal[string]
	category *ui.Signal[string]
	source   *ui.Signal[string]

	statuses *ui.Signal[[]application.PluginStatus]
	catalog  *ui.Signal[application.PluginCatalog]
	updates  *ui.Signal[[]application.PluginUpdateStatus]
	toolbar  *ui.Signal[[]application.PluginContribution]
	selected *ui.Signal[string]
	busy     *ui.Signal[string]
	notice   *ui.Signal[string]
	err      *ui.Signal[string]
	revision *ui.Signal[int]
	dockRev  *ui.Signal[int]

	permissionChecks  map[string]map[string]*ui.Signal[bool]
	autoChecks        map[string]*ui.Signal[bool]
	autoInstall       map[string]*ui.Signal[bool]
	globalAutoChecks  *ui.Signal[bool]
	globalAutoInstall *ui.Signal[bool]
	centerSettings    *ui.Signal[application.PluginCenterSettings]
	proxyInput        *ui.Signal[string]
	proxyDirty        *ui.Signal[bool]
	docks             map[pluginDockKey]*pluginDockState
	laterVersions     map[string]string
	suspended         bool
	unsub             func()
	statusSeq         atomic.Uint64
	catalogSeq        atomic.Uint64

	installDialog   *ui.Signal[*pluginInstallConsent]
	importDialog    *ui.Signal[*pluginImportDialog]
	updateDialog    *ui.Signal[*pluginUpdateConsent]
	uninstallDialog *ui.Signal[*pluginUninstallDialog]
	configDialog    *ui.Signal[*pluginConfigDialog]
	logsDialog      *ui.Signal[*pluginLogsDialog]
	sourceDialog    *ui.Signal[*pluginSourceDialog]
}

func newPluginUIState() *pluginUIState {
	return &pluginUIState{
		open:              ui.NewSignal(false),
		tab:               ui.NewSignal(0),
		search:            ui.NewSignal(""),
		category:          ui.NewSignal(""),
		source:            ui.NewSignal(""),
		statuses:          ui.NewSignalFunc([]application.PluginStatus(nil), func(a, b []application.PluginStatus) bool { return reflect.DeepEqual(a, b) }),
		catalog:           ui.NewSignalFunc(application.PluginCatalog{}, func(a, b application.PluginCatalog) bool { return reflect.DeepEqual(a, b) }),
		updates:           ui.NewSignalFunc([]application.PluginUpdateStatus(nil), func(a, b []application.PluginUpdateStatus) bool { return reflect.DeepEqual(a, b) }),
		toolbar:           ui.NewSignalFunc([]application.PluginContribution(nil), func(a, b []application.PluginContribution) bool { return reflect.DeepEqual(a, b) }),
		selected:          ui.NewSignal(""),
		busy:              ui.NewSignal(""),
		notice:            ui.NewSignal(""),
		err:               ui.NewSignal(""),
		revision:          ui.NewSignal(0),
		dockRev:           ui.NewSignal(0),
		permissionChecks:  map[string]map[string]*ui.Signal[bool]{},
		autoChecks:        map[string]*ui.Signal[bool]{},
		autoInstall:       map[string]*ui.Signal[bool]{},
		globalAutoChecks:  ui.NewSignal(true),
		globalAutoInstall: ui.NewSignal(false),
		centerSettings:    ui.NewSignal(application.PluginCenterSettings{}),
		proxyInput:        ui.NewSignal(""),
		proxyDirty:        ui.NewSignal(false),
		docks:             map[pluginDockKey]*pluginDockState{},
		laterVersions:     map[string]string{},
		installDialog:     ui.NewSignal[*pluginInstallConsent](nil),
		importDialog:      ui.NewSignal[*pluginImportDialog](nil),
		updateDialog:      ui.NewSignal[*pluginUpdateConsent](nil),
		uninstallDialog:   ui.NewSignal[*pluginUninstallDialog](nil),
		configDialog:      ui.NewSignal[*pluginConfigDialog](nil),
		logsDialog:        ui.NewSignal[*pluginLogsDialog](nil),
		sourceDialog:      ui.NewSignal[*pluginSourceDialog](nil),
	}
}

func (a *app) bindPluginServices() {
	if a.plugins == nil {
		a.plugins = newPluginUIState()
	}
	if a.plugins.unsub != nil {
		a.plugins.unsub()
		a.plugins.unsub = nil
	}
	if a.services == nil || a.services.Plugins == nil {
		a.plugins.statuses.Set(nil)
		a.plugins.toolbar.Set(nil)
		a.plugins.centerSettings.Set(application.PluginCenterSettings{})
		a.plugins.proxyInput.Set("")
		a.plugins.proxyDirty.Set(false)
		return
	}
	service := a.services.Plugins
	settings := service.PluginCenterSettings()
	a.plugins.centerSettings.Set(settings)
	a.plugins.proxyInput.Set(settings.ProxyURL)
	a.plugins.proxyDirty.Set(false)
	service.BindUI(a.pluginHostNotify, a.pluginHostOpenURL, a.pluginHostWriteClipboard)
	a.plugins.unsub = service.SubscribeChanges(func() { a.refreshPluginStatuses() })
	a.refreshPlugins()
	go func() {
		if err := service.Restore(context.Background()); err != nil {
			a.onMain(func() { a.plugins.err.Set(uiPluginActionFailed + pluginErrorText("PLG-RESTORE", err)) })
		}
	}()
}

func (a *app) pluginHostNotify(pluginID, title, body, tone string) {
	a.onMain(func() {
		label := a.pluginDisplayName(pluginID)
		if label != pluginID {
			label += " (" + pluginID + ")"
		}
		text := uiPluginNotificationPrefix + label + " · " + title
		if strings.TrimSpace(body) != "" {
			text += " — " + body
		}
		a.pluginToast(text)
	})
}

func (a *app) pluginHostOpenURL(raw string) error {
	target, err := security.HTTPURL(raw)
	if err != nil {
		return errors.New(uiPluginLinkInvalid)
	}
	a.onMain(func() { a.openSafeExternalURL(target) })
	return nil
}

func (a *app) pluginHostWriteClipboard(pluginID, text string) error {
	a.onMain(func() { a.writeClipboard(text) })
	return nil
}

func (a *app) openSafeExternalURL(target string) {
	if a.openURL != nil {
		a.openURL(target)
		return
	}
	if c := ui.Current(); c != nil {
		c.OpenURL(target)
	}
}

func (a *app) refreshPlugins() {
	a.refreshPluginStatuses()
	a.refreshPluginCatalog()
}

func (a *app) refreshPluginStatuses() {
	if a == nil || a.services == nil || a.services.Plugins == nil || a.plugins == nil {
		return
	}
	seq := a.plugins.statusSeq.Add(1)
	service := a.services.Plugins
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		statuses, statusErr := service.List(ctx)
		contributions, contributionErr := service.ToolbarContributions(ctx)
		updates := service.UpdateStatuses()
		globalSettings := service.GlobalUpdateSettings()
		centerSettings := service.PluginCenterSettings()
		if statusErr == nil {
			statusErr = contributionErr
		}
		a.onMain(func() {
			if a.plugins == nil || seq != a.plugins.statusSeq.Load() {
				return
			}
			if statusErr != nil {
				a.plugins.err.Set(uiPluginUpdatesLoadFailed + pluginErrorText("PLG-RUNTIME", statusErr))
				return
			}
			a.plugins.globalAutoChecks.Set(globalSettings.AutomaticChecks)
			a.plugins.globalAutoInstall.Set(globalSettings.AutomaticInstall)
			a.applyPluginCenterSettings(centerSettings)
			a.applyPluginStatusSnapshot(statuses, contributions, updates)
		})
	}()
}

func (a *app) applyPluginCenterSettings(settings application.PluginCenterSettings) {
	if a == nil || a.plugins == nil {
		return
	}
	previous := a.plugins.centerSettings.Peek()
	a.plugins.centerSettings.Set(settings)
	if !a.plugins.proxyDirty.Peek() || a.plugins.proxyInput.Peek() == previous.ProxyURL {
		a.plugins.proxyInput.Set(settings.ProxyURL)
		a.plugins.proxyDirty.Set(false)
	}
}

func (a *app) refreshPluginCatalog() {
	if a == nil || a.services == nil || a.services.Plugins == nil || a.plugins == nil {
		return
	}
	seq := a.plugins.catalogSeq.Add(1)
	service := a.services.Plugins
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		catalog, err := service.Catalog(ctx)
		a.onMain(func() {
			if a.plugins == nil || seq != a.plugins.catalogSeq.Load() {
				return
			}
			if err != nil {
				a.plugins.err.Set(uiPluginMarketLoadFailed + pluginErrorText("PLG-MARKET", err))
				return
			}
			a.plugins.catalog.Set(catalog)
			a.prunePluginSelection()
		})
	}()
}

func (a *app) applyPluginStatusSnapshot(statuses []application.PluginStatus, contributions []application.PluginContribution, updates []application.PluginUpdateStatus) {
	a.plugins.statuses.Set(statuses)
	a.plugins.toolbar.Set(contributions)
	a.plugins.updates.Set(updates)
	for _, status := range statuses {
		a.ensurePluginPermissionSignals(status)
		a.ensurePluginUpdateSignals(status)
	}
	a.plugins.revision.Set(a.plugins.revision.Peek() + 1)
	a.prunePluginSelection()
	a.reconcilePluginDocks()
}

func (a *app) ensurePluginUpdateSignals(status application.PluginStatus) {
	id := status.Installation.ID
	if id == "" {
		return
	}
	if a.plugins.autoChecks[id] == nil {
		a.plugins.autoChecks[id] = ui.NewSignal(status.Installation.AutomaticChecks)
	} else {
		a.plugins.autoChecks[id].Set(status.Installation.AutomaticChecks)
	}
	if a.plugins.autoInstall[id] == nil {
		a.plugins.autoInstall[id] = ui.NewSignal(status.Installation.AutomaticInstall)
	} else {
		a.plugins.autoInstall[id].Set(status.Installation.AutomaticInstall)
	}
}

func (a *app) ensurePluginPermissionSignals(status application.PluginStatus) {
	id := status.Installation.ID
	if id == "" {
		return
	}
	set := a.plugins.permissionChecks[id]
	if set == nil {
		set = map[string]*ui.Signal[bool]{}
		a.plugins.permissionChecks[id] = set
	}
	for _, permission := range status.Installation.Permissions {
		if set[permission] == nil {
			set[permission] = ui.NewSignal(containsPermission(status.Installation.GrantedPermissions, permission))
		}
	}
}

func (a *app) syncPluginPermissionSignals(id string, granted []string) {
	for permission, signal := range a.plugins.permissionChecks[id] {
		signal.Set(containsPermission(granted, permission))
	}
}

func (a *app) prunePluginSelection() {
	selected := a.plugins.selected.Peek()
	if selected == "" {
		return
	}
	for _, status := range a.plugins.statuses.Peek() {
		if status.Installation.ID == selected {
			return
		}
	}
	for _, entry := range a.plugins.catalog.Peek().Entries {
		if entry.ID == selected {
			return
		}
	}
	a.plugins.selected.Set("")
}

func (a *app) pluginStatusByID(id string) (application.PluginStatus, bool) {
	if a == nil || a.plugins == nil {
		return application.PluginStatus{}, false
	}
	for _, status := range a.plugins.statuses.Peek() {
		if status.Installation.ID == id {
			return status, true
		}
	}
	return application.PluginStatus{}, false
}

func (a *app) pluginCatalogEntryByID(id string) (plugin.CatalogEntry, bool) {
	if a == nil || a.plugins == nil {
		return plugin.CatalogEntry{}, false
	}
	for _, entry := range a.plugins.catalog.Peek().Entries {
		if entry.ID == id {
			return entry, true
		}
	}
	return plugin.CatalogEntry{}, false
}

func (a *app) pluginDisplayName(id string) string {
	if status, ok := a.pluginStatusByID(id); ok && status.Installation.Name != "" {
		return status.Installation.Name
	}
	if entry, ok := a.pluginCatalogEntryByID(id); ok && entry.Name != "" {
		return entry.Name
	}
	return id
}

func (a *app) pluginHostCompatible(item plugin.Installation) bool {
	if item.Manifest.MinHostVersion == "" {
		return true
	}
	hostVersion := strings.TrimSpace(a.buildInfo.Version)
	if _, err := plugin.ParseVersion(hostVersion); err != nil {
		return true
	}
	return plugin.CompareVersions(hostVersion, item.Manifest.MinHostVersion) >= 0
}

func containsPermission(list []string, permission string) bool {
	for _, item := range list {
		if item == permission {
			return true
		}
	}
	return false
}

func pluginStateLabel(state string, status application.PluginStatus) string {
	if status.RolledBack && state != application.PluginStateError && state != application.PluginStateQuarantined {
		return uiPluginStateRolledBack
	}
	switch state {
	case application.PluginStateDisabled:
		return uiPluginStateDisabled
	case application.PluginStateStopped:
		return uiPluginStateStopped
	case application.PluginStateStarting:
		return uiPluginStateStarting
	case application.PluginStateRunning:
		return uiPluginStateRunning
	case application.PluginStateQuarantined:
		return uiPluginStateQuarantined
	case application.PluginStateError:
		return uiPluginStateError
	}
	if status.Installation.RolledBackVersion != "" {
		return uiPluginStateRolledBack
	}
	return uiPluginStateDisabled
}

func (a *app) pluginCenterTopBarButton() {
	ui.Dynamic(func() {
		badgeLabel, badgeColor := a.pluginCenterBadge()
		ui.Button("").Label(uiPluginCenter).Tooltip(uiPluginCenter).Style(s.Of(
			s.Width(28), s.Height(28), s.Padding(0), s.NoShrink(true), s.Radius(3),
			s.Align(s.Center), s.Justify(s.Center), s.Background(s.Transparent),
			s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		)).OnClick(a.openPluginCenter).Children(func() {
			ui.Icon(iconPlugins).Style(iconStyle(15))
			if badgeLabel != "" {
				ui.Box().Label(badgeLabel).Tooltip(badgeLabel).Style(s.Of(
					s.Width(6), s.Height(6), s.Radius(999), s.Background(badgeColor),
					s.NoShrink(true), s.Position(s.Absolute), s.Top(4), s.Right(4),
				))
			}
		})
	})
}

func (a *app) pluginCenterBadge() (string, s.Color) {
	if a == nil || a.plugins == nil {
		return "", s.Transparent
	}
	hasError := false
	hasUpdate := false
	for _, status := range a.plugins.statuses.Peek() {
		if status.State == application.PluginStateError || status.State == application.PluginStateQuarantined || status.ConfigError != "" || status.LastError != "" {
			hasError = true
		}
		if status.RolledBack {
			hasError = true
		}
		if status.Installation.AvailableVersion != "" {
			hasUpdate = true
		}
	}
	for _, update := range a.plugins.updates.Peek() {
		if update.Error != "" {
			hasError = true
		}
		if update.Available != "" {
			hasUpdate = true
		}
	}
	if hasError {
		return uiPluginBadgeError, s.Palette.Danger
	}
	if hasUpdate {
		return uiPluginBadgeUpdate, s.Palette.Accent
	}
	return "", s.Transparent
}

func (a *app) openPluginCenter() {
	if a == nil || a.plugins == nil {
		return
	}
	a.refreshPlugins()
	if a.plugins.win != nil {
		a.plugins.open.Set(true)
		if win, ok := a.plugins.win.(interface{ IsMinimized() bool }); ok && win.IsMinimized() {
			if restorer, ok := a.plugins.win.(interface{ Restore() }); ok {
				restorer.Restore()
			}
		}
		a.plugins.win.Show()
		a.plugins.win.Focus()
		return
	}
	if a.plugins.newWin == nil {
		a.plugins.open.Set(true)
		return
	}
	win := a.plugins.newWin(func() { a.pluginCenterWindowClosed(nil) })
	a.plugins.win = win
	a.plugins.open.Set(true)
	win.Show()
	win.Focus()
}

func (a *app) closePluginCenter() {
	if a == nil || a.plugins == nil {
		return
	}
	win := a.plugins.win
	a.plugins.win = nil
	a.plugins.open.Set(false)
	if win != nil {
		win.Close()
	}
}

func (a *app) pluginCenterWindowClosed(win settingsWindowHandle) {
	if a == nil || a.plugins == nil {
		return
	}
	if win != nil && a.plugins.win != win {
		return
	}
	a.plugins.win = nil
	a.plugins.open.Set(false)
	a.plugins.installDialog.Set(nil)
	a.plugins.importDialog.Set(nil)
	a.plugins.updateDialog.Set(nil)
	a.plugins.uninstallDialog.Set(nil)
	a.plugins.configDialog.Set(nil)
	a.plugins.logsDialog.Set(nil)
	a.plugins.sourceDialog.Set(nil)
}

func (a *app) newNativePluginCenterWindow(onClosed func()) settingsWindowHandle {
	var win *mygo.Window
	win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "mterm — " + uiPluginCenter,
		Width:           1060,
		Height:          760,
		MinWidth:        860,
		MinHeight:       600,
		Frameless:       true,
		StateKey:        "mterm.plugins",
		BackgroundColor: themeBackgroundHex(a.theme().Background),
		Content: ui.View(func() {
			a.pluginCenterWindowView()
		}),
	})
	win.OnClosed(onClosed)
	return nativeSettingsWindow{Window: win}
}

func (a *app) setPluginNotice(text string) {
	a.plugins.err.Set("")
	a.plugins.notice.Set(text)
}

func (a *app) setPluginError(text string) {
	a.plugins.notice.Set("")
	a.plugins.err.Set(text)
}

func (a *app) runPluginAsync(label string, fn func() error, done func()) {
	a.plugins.busy.Set(label)
	a.plugins.err.Set("")
	go func() {
		err := fn()
		a.onMain(func() {
			a.plugins.busy.Set("")
			if err != nil {
				a.setPluginError(pluginErrorText("PLG-ACTION", err))
			}
			if done != nil {
				done()
			}
			a.refreshPluginStatuses()
		})
	}()
}

func (a *app) openPluginLink(pluginID, raw string) bool {
	target, err := security.HTTPURL(raw)
	if err != nil {
		a.pluginToast(uiPluginLinkInvalid)
		return true
	}
	if parsed, parseErr := url.Parse(target); parseErr != nil || parsed.User != nil {
		a.pluginToast(uiPluginLinkInvalid)
		return true
	}
	if pluginID != "" {
		status, ok := a.pluginStatusByID(pluginID)
		if !ok || !containsPermission(status.Installation.GrantedPermissions, plugin.PermissionLinksOpen) {
			a.pluginToast(uiPluginLinkPermissionDenied)
			return true
		}
	}
	a.openSafeExternalURL(target)
	return true
}

func (a *app) pluginToast(text string) {
	if a != nil && a.showToast != nil {
		a.showToast(text)
		return
	}
	defer func() { _ = recover() }()
	ui.Current().Toast(text)
}

func (a *app) pluginDockKey(sessionKey, pluginID string) pluginDockKey {
	return pluginDockKey{sessionKey: sessionKey, pluginID: pluginID}
}

func (a *app) pluginDockState(sessionKey, pluginID string) *pluginDockState {
	return a.plugins.docks[a.pluginDockKey(sessionKey, pluginID)]
}

func (a *app) pluginDockStateVisible(state *pluginDockState) bool {
	if a == nil || state == nil || a.plugins == nil {
		return false
	}
	if a.plugins.suspended {
		return false
	}
	_, key, ok := a.currentPane()
	if !ok || key != state.key.sessionKey {
		return false
	}
	if a.nav.Peek() != 1 {
		return false
	}
	return a.sessionDockMode[key] == "plugin:"+state.pluginID
}

func (a *app) stopPluginDockRefresh(state *pluginDockState) {
	if state == nil {
		return
	}
	state.refreshSeq++
	if state.refreshTimer != nil {
		state.refreshTimer.Stop()
		state.refreshTimer = nil
	}
	if state.cancelRequest != nil {
		state.cancelRequest()
		state.cancelRequest = nil
	}
	state.loading = false
	state.refreshing = false
	state.syncReactiveStatus()
}

func (a *app) pluginDockApplyResponse(state *pluginDockState, response pluginapi.UIResponse) {
	if state == nil {
		return
	}
	state.response = response
	state.hasResponse = true
	state.loading = false
	state.refreshing = false
	state.err = ""
	state.paused = !a.pluginDockStateVisible(state)
	state.notBefore = time.Time{}
	a.prunePluginDockFormControls(state, response.View)
	state.syncReactiveState()
	if response.View.RefreshMs > 0 && a.pluginDockStateVisible(state) {
		a.schedulePluginDockRefresh(state, time.Duration(response.View.RefreshMs)*time.Millisecond)
	} else {
		a.stopPluginDockRefresh(state)
	}
}

func (a *app) prunePluginDockFormControls(state *pluginDockState, root pluginapi.View) {
	if state == nil || len(state.formControls) == 0 {
		return
	}
	seen := map[string]bool{}
	var walk func(view pluginapi.View, path string, depth int)
	walk = func(view pluginapi.View, path string, depth int) {
		if depth > pluginapi.MaxUIViewDepth {
			return
		}
		switch view.Type {
		case "text_input", "textarea", "select", "switch", "number":
			seen[path+":"+view.ID] = true
		}
		for i, child := range view.Children {
			walk(child, path+"/"+itoaPlugin(i), depth+1)
		}
	}
	walk(root, "v", 0)
	for key := range state.formControls {
		if !seen[key] {
			delete(state.formControls, key)
		}
	}
}

func itoaPlugin(value int) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for value > 0 {
		i--
		digits[i] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[i:])
}

func (a *app) schedulePluginDockRefresh(state *pluginDockState, delay time.Duration) {
	if state == nil {
		return
	}
	a.stopPluginDockRefresh(state)
	seq := state.refreshSeq
	state.notBefore = time.Now().Add(delay)
	state.refreshTimer = time.AfterFunc(delay, func() {
		a.onMain(func() {
			if state.refreshSeq != seq || !a.pluginDockStateVisible(state) || state.paused || state.refreshing {
				return
			}
			a.refreshPluginDock(state)
		})
	})
}

func (a *app) refreshPluginDock(state *pluginDockState) {
	if state == nil || state.refreshing || !a.pluginDockStateVisible(state) {
		return
	}
	if a.services == nil || a.services.Plugins == nil {
		return
	}
	seq := state.refreshSeq
	state.refreshing = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	state.cancelRequest = cancel
	service := a.services.Plugins
	pluginID, entryID := state.pluginID, state.entryID
	session := a.pluginSessionForDock(state)
	hook := pluginapi.UIEvent{Kind: "refresh"}
	go func() {
		response, err := service.Event(ctx, pluginID, entryID, session, hook)
		cancel()
		a.onMain(func() {
			if state.refreshSeq != seq || !a.pluginDockStateVisible(state) {
				return
			}
			state.refreshing = false
			state.cancelRequest = nil
			if err != nil {
				state.err = pluginErrorText("PLG-RPC", err)
				state.syncReactiveStatus()
				if state.response.View.RefreshMs > 0 {
					delay := time.Duration(state.response.View.RefreshMs) * time.Millisecond
					if delay < 2*time.Second {
						delay = 2 * time.Second
					}
					a.schedulePluginDockRefresh(state, delay)
				}
				return
			}
			a.pluginDockReceiveResponse(state, response)
		})
	}()
}

func (a *app) pluginSessionForDock(state *pluginDockState) application.PluginSession {
	if state == nil {
		return application.PluginSession{}
	}
	session := a.pluginSessionForPane(state.key.sessionKey)
	if state.scope == plugin.ScopeApplication {
		return application.PluginSession{Key: session.Key, TabKey: session.TabKey, PaneKey: session.PaneKey}
	}
	return session
}

func (a *app) pluginSessionForPane(key string) application.PluginSession {
	tabKey := tabOf(key)
	session := application.PluginSession{Key: key, TabKey: tabKey, PaneKey: key}
	if tab, ok := a.tabByKey(tabKey); ok {
		session.Title = tab.title
		session.Remote = !tab.local
	}
	if host, ok := a.hostByKey(tabKey); ok {
		session.HostID = host.ID
		session.HostName = host.Label()
		if host.ID != "" {
			session.Remote = true
		}
	}
	session.Connected = a.tabState(key).status == "connected"
	return session
}

func (a *app) pluginDockPanelTitle(state *pluginDockState) string {
	if state == nil {
		return uiPluginCenter
	}
	if state.pluginName != "" {
		return state.pluginName
	}
	return state.pluginID
}

func (a *app) reconcilePluginDocks() {
	if a == nil || a.plugins == nil {
		return
	}
	eligible := map[string]bool{}
	for _, contribution := range a.plugins.toolbar.Peek() {
		eligible[contribution.PluginID] = true
	}
	keys := map[string]bool{}
	for key := range a.dockStack {
		keys[key] = true
	}
	for key := range a.sessionDockMode {
		keys[key] = true
	}
	changed := false
	for key := range keys {
		modes := append([]string(nil), a.dockStack[key]...)
		if mode := a.sessionDockMode[key]; mode != "" && !slices.Contains(modes, mode) {
			modes = append(modes, mode)
		}
		for _, mode := range modes {
			if !strings.HasPrefix(mode, dockModePlugin) {
				continue
			}
			id := strings.TrimPrefix(mode, dockModePlugin)
			if eligible[id] {
				continue
			}
			if state := a.pluginDockState(key, id); state != nil {
				state.paused = true
				a.stopPluginDockRefresh(state)
			}
			a.removeDockMode(key, mode)
			if state := a.pluginDockState(key, id); state != nil {
				delete(a.plugins.docks, state.key)
			}
			changed = true
		}
	}
	if changed {
		a.setPluginNotice(uiPluginDockFallbackNotice)
		a.touchFilePanelLayout()
		a.syncPluginDockActivity()
	}
}

// suspendPluginDocks pauses all plugin refresh loops and cancels in-flight
// plugin requests when the main window is hidden or minimized.
func (a *app) suspendPluginDocks() {
	if a == nil || a.plugins == nil {
		return
	}
	a.plugins.suspended = true
	for _, state := range a.plugins.docks {
		if state == nil {
			continue
		}
		state.paused = true
		a.stopPluginDockRefresh(state)
	}
	a.pluginDockChanged()
}

// resumePluginDocks reenables the active visible plugin dock after the main
// window is restored.
func (a *app) resumePluginDocks() {
	if a == nil || a.plugins == nil {
		return
	}
	a.plugins.suspended = false
	a.syncPluginDockActivity()
}

// syncPluginDockActivity keeps refresh timers aligned with the currently
// visible pane and navigation page. Hidden plugin docks are paused and active
// ones are refreshed when they become visible again.
func (a *app) syncPluginDockActivity() {
	if a == nil || a.plugins == nil {
		return
	}
	_, activeKey, hasPane := a.currentPane()
	activePlugin := ""
	if a.nav.Peek() == 1 && hasPane {
		if mode := a.sessionDockMode[activeKey]; strings.HasPrefix(mode, "plugin:") {
			activePlugin = strings.TrimPrefix(mode, "plugin:")
		}
	}
	changed := false
	for _, state := range a.plugins.docks {
		if state == nil {
			continue
		}
		visible := !a.plugins.suspended && hasPane && state.key.sessionKey == activeKey &&
			activePlugin == state.pluginID && a.pluginContributionActive(state.pluginID)
		if !visible {
			if !state.paused {
				state.paused = true
				a.stopPluginDockRefresh(state)
				changed = true
			}
			continue
		}
		if state.paused {
			state.paused = false
			changed = true
			if state.hasResponse {
				a.refreshPluginDock(state)
			} else {
				a.loadPluginDock(state)
			}
			continue
		}
		if !state.loading && !state.refreshing && !state.hasResponse {
			a.loadPluginDock(state)
		} else if state.hasResponse && state.response.View.RefreshMs > 0 && state.refreshTimer == nil && !state.refreshing {
			a.schedulePluginDockRefresh(state, time.Duration(state.response.View.RefreshMs)*time.Millisecond)
		}
	}
	if changed {
		a.pluginDockChanged()
	}
}

func (a *app) pluginPauseDock(key string) {
	if a == nil || a.plugins == nil {
		return
	}
	mode := a.sessionDockMode[key]
	if !strings.HasPrefix(mode, "plugin:") {
		return
	}
	state := a.pluginDockState(key, strings.TrimPrefix(mode, "plugin:"))
	if state == nil {
		return
	}
	state.paused = true
	a.stopPluginDockRefresh(state)
}

func (a *app) clearPluginDockStates(pluginID string) {
	if a == nil || a.plugins == nil {
		return
	}
	for key, state := range a.plugins.docks {
		if state.pluginID == pluginID {
			a.stopPluginDockRefresh(state)
			delete(a.plugins.docks, key)
		}
	}
	delete(a.plugins.laterVersions, pluginID)
}

// UIEvent values are encoded as JSON; helpers keep this deterministic for tests.
func encodePluginEventValue(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return raw
}
