package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/plugins/updater"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mterm/internal/domain/model"
	"mterm/internal/presentation/components/keymap"
)

type settingsForm struct {
	appTheme            *ui.Signal[string]
	appDark             *ui.Signal[bool]
	terminalThemeMode   *ui.Signal[string]
	terminalThemeLight  *ui.Signal[string]
	terminalThemeDark   *ui.Signal[string]
	terminalPicker      *terminalThemePickerState
	appFontFamily       *ui.Signal[string]
	appFontSize         *ui.Signal[string]
	fontFamily          *ui.Signal[string]
	fontSize            *ui.Signal[string]
	localShellOption    *ui.Signal[string]
	localShellPath      *ui.Signal[string]
	scrollback          *ui.Signal[string]
	keepalive           *ui.Signal[string]
	connectSecs         *ui.Signal[string]
	cursor              *ui.Signal[string]
	blink               *ui.Signal[bool]
	paddingX            *ui.Signal[string]
	paddingY            *ui.Signal[string]
	copyOnSelect        *ui.Signal[bool]
	rightClick          *ui.Signal[string]
	oscWrite            *ui.Signal[string]
	oscRead             *ui.Signal[string]
	reconnect           *ui.Signal[bool]
	reconnectMax        *ui.Signal[string]
	reconnectBase       *ui.Signal[string]
	reconnectContent    *ui.Signal[string]
	keepaliveFail       *ui.Signal[string]
	confirmAll          *ui.Signal[bool]
	reduceMotion        *ui.Signal[bool]
	closeBehavior       *ui.Signal[string]
	agentForward        *ui.Signal[bool]
	history             *ui.Signal[bool]
	historyMax          *ui.Signal[string]
	transferStall       *ui.Signal[string]
	transferRetries     *ui.Signal[string]
	transferRetryBase   *ui.Signal[string]
	transferResume      *ui.Signal[bool]
	transferRetention   *ui.Signal[string]
	transferPersistence *ui.Signal[string]
	transferAuto        *ui.Signal[bool]
	transferFiles       *ui.Signal[string]
	transferPerFile     *ui.Signal[string]
	transferGlobal      *ui.Signal[string]
	transferMemory      *ui.Signal[string]
	transferConnection  *ui.Signal[string]
	transferPacket      *ui.Signal[string]
	transferLocalBuffer *ui.Signal[string]
	transferCompat      *ui.Signal[string]
	shortcuts           map[string]*ui.Signal[ui.KeyShortcut]
}

func newSettingsForm() *settingsForm {
	f := &settingsForm{
		appTheme:            ui.NewSignal(model.ThemePresetNewYork),
		appDark:             ui.NewSignal(false),
		terminalThemeMode:   ui.NewSignal(model.TerminalThemeFollowApp),
		terminalThemeLight:  ui.NewSignal(""),
		terminalThemeDark:   ui.NewSignal(""),
		terminalPicker:      newTerminalThemePickerState(),
		appFontFamily:       ui.NewSignal(model.DefaultAppFontFamily),
		appFontSize:         ui.NewSignal(fmt.Sprint(model.DefaultAppFontSize)),
		fontFamily:          ui.NewSignal(""),
		fontSize:            ui.NewSignal(fmt.Sprint(model.DefaultSettings().FontSize)),
		localShellOption:    ui.NewSignal(uiT1170),
		localShellPath:      ui.NewSignal(""),
		scrollback:          ui.NewSignal("10485760"),
		keepalive:           ui.NewSignal("30"),
		connectSecs:         ui.NewSignal("15"),
		cursor:              ui.NewSignal("block"),
		blink:               ui.NewSignal(true),
		paddingX:            ui.NewSignal("6"),
		paddingY:            ui.NewSignal("4"),
		copyOnSelect:        ui.NewSignal(true),
		rightClick:          ui.NewSignal(uiT783),
		oscWrite:            ui.NewSignal(model.OSC52Deny),
		oscRead:             ui.NewSignal(model.OSC52Deny),
		reconnect:           ui.NewSignal(false),
		reconnectMax:        ui.NewSignal("5"),
		reconnectBase:       ui.NewSignal("1"),
		reconnectContent:    ui.NewSignal(reconnectContentLabel(model.ReconnectContentClear)),
		keepaliveFail:       ui.NewSignal("3"),
		confirmAll:          ui.NewSignal(true),
		reduceMotion:        ui.NewSignal(false),
		closeBehavior:       ui.NewSignal(closeBehaviorLabel(model.CloseBehaviorQuit)),
		agentForward:        ui.NewSignal(false),
		history:             ui.NewSignal(false),
		historyMax:          ui.NewSignal(fmt.Sprint(model.HistoryDefaultMaxEntries)),
		transferStall:       ui.NewSignal("300"),
		transferRetries:     ui.NewSignal("3"),
		transferRetryBase:   ui.NewSignal("2"),
		transferResume:      ui.NewSignal(true),
		transferRetention:   ui.NewSignal(transferRetentionLabel(7)),
		transferPersistence: ui.NewSignal(uiT746),
		transferAuto:        ui.NewSignal(true),
		transferFiles:       ui.NewSignal("4"),
		transferPerFile:     ui.NewSignal("64"),
		transferGlobal:      ui.NewSignal("256"),
		transferMemory:      ui.NewSignal("32"),
		transferConnection:  ui.NewSignal(uiT748),
		transferPacket:      ui.NewSignal(transferPacketLabel(32)),
		transferLocalBuffer: ui.NewSignal("1024"),
		transferCompat:      ui.NewSignal(uiT750),
		shortcuts:           make(map[string]*ui.Signal[ui.KeyShortcut]),
	}
	for _, b := range keymap.Defaults() {
		f.shortcuts[b.Action] = ui.NewSignal(ui.KeyShortcut{})
	}
	return f
}

func (a *app) loadSettingsForm() {
	s := a.settings()
	f := a.settingsForm
	a.loadThemeForm(s)
	f.appFontFamily.Set(s.AppFontFamily)
	f.appFontSize.Set(fmt.Sprint(s.AppFontSize))
	f.fontFamily.Set(s.FontFamily)
	f.fontSize.Set(fmt.Sprint(s.FontSize))
	a.loadLocalShellForm(s)
	f.scrollback.Set(fmt.Sprint(s.Scrollback))
	f.keepalive.Set(fmt.Sprint(s.KeepaliveSecs))
	f.connectSecs.Set(fmt.Sprint(s.ConnectSecs))
	f.cursor.Set(s.CursorStyle)
	f.blink.Set(s.CursorBlink)
	f.paddingX.Set(fmt.Sprint(s.PaddingX))
	f.paddingY.Set(fmt.Sprint(s.PaddingY))
	f.copyOnSelect.Set(s.CopyOnSelect)
	f.rightClick.Set(rightClickLabel(s.RightClickAction))
	f.oscWrite.Set(s.OSC52Write)
	f.oscRead.Set(s.OSC52Read)
	f.reconnect.Set(s.Reconnect)
	f.reconnectMax.Set(fmt.Sprint(s.ReconnectMax))
	f.reconnectBase.Set(fmt.Sprint(s.ReconnectBaseSecs))
	f.reconnectContent.Set(reconnectContentLabel(s.ReconnectContent))
	f.keepaliveFail.Set(fmt.Sprint(s.KeepaliveFails))
	f.confirmAll.Set(s.ConfirmCloseAll)
	f.agentForward.Set(s.AgentForwarding)
	f.history.Set(s.HistoryEnabled)
	f.historyMax.Set(fmt.Sprint(s.HistoryMaxEntries))
	f.reduceMotion.Set(s.ReduceMotion)
	f.closeBehavior.Set(closeBehaviorLabel(s.CloseBehavior))
	a.loadTransferForm(s.Transfer)
	km, _ := keymap.Resolve(s.Shortcuts, nil)
	for _, b := range keymap.Defaults() {
		f.shortcuts[b.Action].Set(km[b.Action])
	}
	a.loadAIForm()
	// Reduce motion is a UI preference; MyGo follows the desktop by
	// default, so the checkbox mirrors the current effective setting only
	// when the user has explicitly turned it on.
}

func (a *app) loadTransferForm(t model.TransferSettings) {
	f := a.settingsForm
	f.transferStall.Set(fmt.Sprint(t.NoProgressSecs))
	f.transferRetries.Set(fmt.Sprint(t.MaxRetries))
	f.transferRetryBase.Set(fmt.Sprint(t.RetryBaseSecs))
	f.transferResume.Set(t.Resume)
	f.transferRetention.Set(transferRetentionLabel(t.TempRetentionDays))
	if t.PersistenceMode == model.TransferPersistenceStrict {
		f.transferPersistence.Set(uiT747)
	} else {
		f.transferPersistence.Set(uiT746)
	}
	f.transferAuto.Set(t.AutoConcurrency)
	f.transferFiles.Set(fmt.Sprint(t.MaxConcurrentFiles))
	f.transferPerFile.Set(fmt.Sprint(t.MaxRequestsPerFile))
	f.transferGlobal.Set(fmt.Sprint(t.MaxGlobalRequests))
	f.transferMemory.Set(fmt.Sprint(t.MemoryBudgetMiB))
	if t.ConnectionMode == model.TransferConnectionDedicated {
		f.transferConnection.Set(uiT749)
	} else {
		f.transferConnection.Set(uiT748)
	}
	f.transferPacket.Set(transferPacketLabel(t.SFTPPacketKiB))
	f.transferLocalBuffer.Set(fmt.Sprint(t.LocalBufferKiB))
	if t.CompatibilityMode == model.TransferCompatibilityForce {
		f.transferCompat.Set(uiT751)
	} else {
		f.transferCompat.Set(uiT750)
	}
}

func transferRetentionLabel(days int) string {
	switch days {
	case 0:
		return uiT723
	case 1, 3, 7, 30:
		return fmt.Sprintf(uiT724, days)
	case -1:
		return uiT725
	default:
		return fmt.Sprintf(uiT724, model.DefaultTransferSettings().TempRetentionDays)
	}
}

func transferRetentionOptions() []string {
	return []string{
		transferRetentionLabel(0),
		transferRetentionLabel(1),
		transferRetentionLabel(3),
		transferRetentionLabel(7),
		transferRetentionLabel(30),
		transferRetentionLabel(-1),
	}
}

func parseTransferRetention(label string) int {
	switch label {
	case uiT723:
		return 0
	case uiT725:
		return -1
	case "0":
		return 0
	case "-1":
		return -1
	}
	if n, err := strconv.Atoi(strings.TrimSpace(label)); err == nil {
		switch n {
		case 0, 1, 3, 7, 30, -1:
			return n
		}
	}
	for _, days := range []int{1, 3, 7, 30} {
		if label == fmt.Sprintf(uiT724, days) {
			return days
		}
	}
	return model.DefaultTransferSettings().TempRetentionDays
}

func transferPacketLabel(kib int) string {
	switch kib {
	case 32, 64, 128:
		return fmt.Sprintf("%d KiB", kib)
	default:
		return "32 KiB"
	}
}

func transferPacketOptions() []string {
	return []string{"32 KiB", "64 KiB", "128 KiB"}
}

func parseTransferPacketKiB(label string) int {
	text := strings.ToLower(strings.TrimSpace(label))
	text = strings.TrimSpace(strings.TrimSuffix(text, "kib"))
	text = strings.TrimSpace(strings.TrimSuffix(text, "kb"))
	text = strings.TrimSpace(strings.TrimSuffix(text, "k"))
	n, err := strconv.Atoi(text)
	if err != nil {
		return model.DefaultTransferSettings().SFTPPacketKiB
	}
	switch n {
	case 32, 64, 128:
		return n
	default:
		return model.DefaultTransferSettings().SFTPPacketKiB
	}
}

func boundedIntValue(sig *ui.Signal[string], fallback, min, max int) int {
	n, err := strconv.Atoi(strings.TrimSpace(sig.Peek()))
	if err != nil || n < min || n > max {
		return fallback
	}
	return n
}

func stallTimeoutValue(sig *ui.Signal[string], fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(sig.Peek()))
	if err != nil || (n != 0 && (n < 30 || n > 3600)) {
		return fallback
	}
	return n
}

func transferPersistenceMode(label string) string {
	if label == uiT747 || label == model.TransferPersistenceStrict {
		return model.TransferPersistenceStrict
	}
	return model.TransferPersistencePerformance
}

func transferConnectionMode(label string) string {
	if label == uiT749 || label == model.TransferConnectionDedicated {
		return model.TransferConnectionDedicated
	}
	return model.TransferConnectionShared
}

func transferCompatibilityMode(label string) string {
	if label == uiT751 || label == model.TransferCompatibilityForce {
		return model.TransferCompatibilityForce
	}
	return model.TransferCompatibilityAuto
}

func transferEffectiveSummary(t model.TransferSettings) string {
	stall := uiT758
	if t.NoProgressSecs == 0 {
		stall = uiT758
	} else {
		stall = fmt.Sprintf("%d%s", t.NoProgressSecs, uiT759)
	}
	return fmt.Sprintf(uiT757, stall, t.MaxConcurrentFiles, t.MaxRequestsPerFile, t.MaxGlobalRequests, t.MemoryBudgetMiB)
}

func (a *app) openSettings() {
	if a.settingsWin != nil {
		if a.settingsWin.IsMinimized() {
			a.settingsWin.Restore()
		}
		a.settingsWin.Show()
		a.settingsWin.Focus()
		return
	}
	a.captureSettingsAppearance()
	a.loadSettingsForm()
	a.syncSettingsAppearanceDraft()
	a.settingsOpen.Set(true)
	if a.newSettingsWin == nil {
		return
	}
	var handle settingsWindowHandle
	var closed func()
	closed = func() { a.settingsWindowClosed(handle) }
	handle = a.newSettingsWin(closed)
	a.settingsWin = handle
	if handle != nil {
		if handle.IsMinimized() {
			handle.Restore()
		}
		handle.Show()
		handle.Focus()
	}
}

func intValue(sig *ui.Signal[string], fallback, min, max int) int {
	n, err := strconv.Atoi(strings.TrimSpace(sig.Peek()))
	if err != nil || n < min || n > max {
		return fallback
	}
	return n
}

func (a *app) saveSettingsForm() {
	if !a.terminalThemeDraftValid() {
		ui.Current().Toast(uiT1205)
		return
	}
	if a.aiForm != nil {
		old := a.settings().AI
		candidate := a.aiSettingsFromForm()
		if a.openAIConfirm(old, candidate) {
			return
		}
	}
	a.saveSettingsFormConfirmed(nil)
}

func (a *app) saveSettingsFormConfirmed(overrideAI *model.AISettings) {
	f := a.settingsForm
	s := a.settings()
	before := s
	s.SideWidth = a.sideW.Peek()
	s.FilePanelWidth = a.filePanelW.Peek()
	s.ThemePreset = f.appTheme.Peek()
	s.Dark = f.appDark.Peek()
	s.TerminalTheme = a.terminalThemeDraft()
	s.AppFontFamily = strings.TrimSpace(f.appFontFamily.Peek())
	if s.AppFontFamily == "" {
		s.AppFontFamily = model.DefaultSettings().AppFontFamily
	}
	s.AppFontSize = float32(intValue(f.appFontSize, model.DefaultAppFontSize, model.MinAppFontSize, model.MaxAppFontSize))
	s.FontFamily = strings.TrimSpace(f.fontFamily.Peek())
	if s.FontFamily == "" {
		s.FontFamily = model.DefaultSettings().FontFamily
	}
	s.FontSize = float32(intValue(f.fontSize, int(model.DefaultSettings().FontSize), 8, 40))
	localShell, ok := a.localShellFromForm()
	if !ok {
		a.toast(uiT1178)
		return
	}
	s.LocalShell = localShell
	s.Scrollback = intValue(f.scrollback, 10<<20, 1, 1<<30)
	s.KeepaliveSecs = intValue(f.keepalive, 30, 0, 600)
	s.ConnectSecs = intValue(f.connectSecs, 15, 3, 120)
	if v := f.cursor.Peek(); v == "block" || v == "bar" || v == "underline" {
		s.CursorStyle = v
	}
	s.CursorBlink = f.blink.Peek()
	s.PaddingX = intValue(f.paddingX, 6, -1, 64)
	s.PaddingY = intValue(f.paddingY, 4, -1, 64)
	s.CopyOnSelect = f.copyOnSelect.Peek()
	s.RightClickAction = parseRightClickAction(f.rightClick.Peek())
	s.TerminalConfigVersion = model.DefaultSettings().TerminalConfigVersion
	if v := f.oscWrite.Peek(); v == model.OSC52Allow || v == model.OSC52Deny {
		s.OSC52Write = v
	}
	if v := f.oscRead.Peek(); v == model.OSC52Allow || v == model.OSC52Ask || v == model.OSC52Deny {
		s.OSC52Read = v
	}
	s.Reconnect = f.reconnect.Peek()
	s.ReconnectMax = intValue(f.reconnectMax, 5, 1, 100)
	s.ReconnectBaseSecs = intValue(f.reconnectBase, 1, 1, 300)
	s.ReconnectContent = reconnectContentMode(f.reconnectContent.Peek())
	s.KeepaliveFails = intValue(f.keepaliveFail, 3, 1, 100)
	s.ConfirmCloseAll = f.confirmAll.Peek()
	s.AgentForwarding = f.agentForward.Peek()
	s.HistoryEnabled = f.history.Peek()
	s.HistoryMaxEntries = intValue(f.historyMax, model.HistoryDefaultMaxEntries, 1, model.HistoryMaxEntries)
	s.ReduceMotion = f.reduceMotion.Peek()
	s.CloseBehavior = closeBehaviorMode(f.closeBehavior.Peek())
	t := s.Transfer
	if t.ConfigVersion == 0 {
		t = model.DefaultTransferSettings()
	}
	t.ConfigVersion = model.DefaultTransferSettings().ConfigVersion
	t.NoProgressSecs = stallTimeoutValue(f.transferStall, t.NoProgressSecs)
	t.MaxRetries = boundedIntValue(f.transferRetries, t.MaxRetries, 0, 10)
	t.RetryBaseSecs = boundedIntValue(f.transferRetryBase, t.RetryBaseSecs, 1, 60)
	t.Resume = f.transferResume.Peek()
	t.TempRetentionDays = parseTransferRetention(f.transferRetention.Peek())
	t.PersistenceMode = transferPersistenceMode(f.transferPersistence.Peek())
	t.AutoConcurrency = f.transferAuto.Peek()
	t.MaxConcurrentFiles = boundedIntValue(f.transferFiles, t.MaxConcurrentFiles, 1, 16)
	t.MaxRequestsPerFile = boundedIntValue(f.transferPerFile, t.MaxRequestsPerFile, 1, 256)
	t.MaxGlobalRequests = boundedIntValue(f.transferGlobal, t.MaxGlobalRequests, 16, 1024)
	t.MemoryBudgetMiB = boundedIntValue(f.transferMemory, t.MemoryBudgetMiB, 8, 512)
	t.ConnectionMode = transferConnectionMode(f.transferConnection.Peek())
	t.SFTPPacketKiB = parseTransferPacketKiB(f.transferPacket.Peek())
	t.LocalBufferKiB = boundedIntValue(f.transferLocalBuffer, t.LocalBufferKiB, 64, 8192)
	t.CompatibilityMode = transferCompatibilityMode(f.transferCompat.Peek())
	if t.MaxRequestsPerFile > t.MaxGlobalRequests {
		t.MaxRequestsPerFile = t.MaxGlobalRequests
	}
	if t.CompatibilityMode == model.TransferCompatibilityForce {
		t.AutoConcurrency = false
		t.MaxRequestsPerFile = 1
		t.SFTPPacketKiB = 32
	}
	s.Transfer = t
	if overrideAI != nil {
		s.AI = *overrideAI
	} else if a.aiForm != nil {
		s.AI = a.aiSettingsFromForm()
	}
	assistant := s.Assistant
	if a.assistantForm != nil {
		assistant.BuiltinAssistantEnabled = a.assistantForm.enabled.Peek()
	}
	s.Assistant = assistant
	values := make(map[string]ui.KeyShortcut, len(f.shortcuts))
	for action, sig := range f.shortcuts {
		values[action] = sig.Peek()
	}
	resolved, warnings := keymap.Resolve(keymap.Overrides(values), nil)
	s.Shortcuts = keymap.Overrides(resolved)
	if err := a.services.Settings.Save(s); err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.syncTrayForCloseBehavior(s.CloseBehavior)
	a.commitSettingsAppearance(s.ThemePreset, s.Dark)
	a.appFontFamily.Set(s.AppFontFamily)
	a.appFontSize.Set(s.AppFontSize)
	a.terminalThemeSettings.Set(s.TerminalTheme)
	a.reduceMotion.Set(s.ReduceMotion)
	a.sideW.Set(s.SideWidth)
	a.filePanelW.Set(s.FilePanelWidth)
	a.collapsed.Set(s.Collapsed)
	a.nav.Set(s.Nav)
	a.syncPluginDockActivity()
	a.applyTheme()
	// Terminal options such as font, cursor, padding and OSC 52 apply to
	// new terminals; existing terminals receive the settings they expose.
	a.applyTerminalSettings(s)
	a.scheduleFileTransfers()
	if !s.Assistant.BuiltinAssistantEnabled {
		a.closeAIDocks()
	}
	a.refreshAIStatus()
	a.refreshAssistantStatus()
	a.refreshAIAuditRecords()
	if s.ReconnectContent == model.ReconnectContentClear && a.connections() != nil {
		a.connections().ClearReconnectContent()
	}
	if settingsNeedStructuralRefresh(before, s) {
		a.rev.Set(a.rev.Peek() + 1)
	}
	a.refreshVisibleHistory()
	if s.AI.Enabled && a.aiStatus.Peek().State == "error" {
		if ui.Current() != nil {
			ui.Current().Toast(a.aiStatus.Peek().Error)
		}
		return
	}
	a.closeSettingsWindow()
	if len(warnings) > 0 {
		ui.Current().Toast(uiT185 + strings.Join(warnings, "；"))
	}
}

func (a *app) saveSecretToKeyring(hostID, password, passphrase string) error {
	if a.services == nil {
		return nil
	}
	return a.services.Credentials.SaveKeyring(hostID, password, passphrase)
}

func terminalFont(s model.Settings) (f terminalFontAlias) {
	return terminalFontAlias{Family: s.FontFamily, Size: s.FontSize}
}

func copyOnSelect(s model.Settings) terminalCopyAlias {
	if s.CopyOnSelect {
		return terminalCopyClipboard
	}
	return terminalCopyNone
}

func rightClickLabel(action string) string {
	if action == model.RightClickPaste {
		return uiT784
	}
	return uiT783
}

func rightClickOptions() []string {
	return []string{uiT783, uiT784}
}

func parseRightClickAction(label string) string {
	if label == uiT784 || label == model.RightClickPaste {
		return model.RightClickPaste
	}
	return model.RightClickMenu
}

func closeBehaviorOptions() []string { return []string{uiT1165, uiT1166} }

func closeBehaviorLabel(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), model.CloseBehaviorTray) {
		return uiT1166
	}
	return uiT1165
}

func closeBehaviorMode(label string) string {
	if strings.TrimSpace(label) == uiT1166 || strings.EqualFold(strings.TrimSpace(label), model.CloseBehaviorTray) {
		return model.CloseBehaviorTray
	}
	return model.CloseBehaviorQuit
}

func reconnectContentOptions() []string { return []string{uiT1232, uiT1233} }

func reconnectContentLabel(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), model.ReconnectContentPreserve) || strings.TrimSpace(mode) == uiT1232 {
		return uiT1232
	}
	return uiT1233
}

func reconnectContentMode(label string) string {
	if strings.TrimSpace(label) == uiT1232 || strings.EqualFold(strings.TrimSpace(label), model.ReconnectContentPreserve) {
		return model.ReconnectContentPreserve
	}
	return model.ReconnectContentClear
}

func rightClickAction(s model.Settings) terminalRightClickAlias {
	if s.RightClickAction == model.RightClickPaste {
		return terminalRightClickPaste
	}
	return terminalRightClickMenu
}

func (a *app) applyTerminalSettings(s model.Settings) {
	if a.connections() == nil {
		return
	}
	for _, term := range a.connections().Terminals() {
		t, ok := term.(*terminal.Terminal)
		if !ok || t == nil {
			continue
		}
		t.SetFont(terminalFont(s))
		t.SetCopyOnSelect(copyOnSelect(s))
		t.SetRightClick(rightClickAction(s))
	}
}

// The aliases keep settings.go independent of the terminal package's
// concrete types; the values are assigned by the small wrappers below.
type terminalFontAlias = terminalFontImpl
type terminalCopyAlias = terminalCopyImpl
type terminalRightClickAlias = terminalRightClickImpl

type settingsWindowHandle interface {
	Show()
	Focus()
	Hide()
	Close()
	Destroy()
	IsMinimized() bool
	Restore()
	SetBackgroundColor(string) error
}

type nativeSettingsWindow struct{ *mygo.Window }

func (a *app) newNativeSettingsWindow(onClosed func()) settingsWindowHandle {
	var win *mygo.Window
	initialBackground := themeBackgroundHex(a.theme().Background)
	win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "mterm — " + uiT329,
		Width:           980,
		Height:          720,
		MinWidth:        820,
		MinHeight:       600,
		Frameless:       true,
		StateKey:        "mterm.settings",
		BackgroundColor: initialBackground,
		Content: ui.View(func() {
			a.settingsWindowView()
		}),
	})
	win.OnClosed(onClosed)
	return nativeSettingsWindow{Window: win}
}

func (a *app) cancelSettingsWindow() {
	a.restoreSettingsAppearance()
	a.closeSettingsWindow()
}

func (a *app) closeSettingsWindow() {
	win := a.settingsWin
	a.settingsWin = nil
	a.settingsOpen.Set(false)
	a.resetOpen.Set(false)
	if win != nil {
		win.Close()
	}
}

func (a *app) hideSettingsWindow() {
	if a != nil && a.settingsWin != nil {
		a.settingsWin.Hide()
	}
}

func (a *app) settingsWindowClosed(win settingsWindowHandle) {
	if a.settingsWin != nil && a.settingsWin == win {
		a.settingsWin = nil
	}
	a.restoreSettingsAppearance()
	if a.settingsForm != nil && a.settingsForm.terminalPicker != nil {
		a.settingsForm.terminalPicker.open.Set(false)
	}
	a.settingsOpen.Set(false)
	a.resetOpen.Set(false)
	a.aiConfirmOpen.Set(false)
	a.cancelDeleteAssistantProvider()
}

func (a *app) destroySettingsWindow() {
	a.discardSettingsPreview()
	win := a.settingsWin
	a.settingsWin = nil
	a.settingsOpen.Set(false)
	if win != nil {
		win.Destroy()
	}
}

func (a *app) settingsWindowView() {
	ui.Shortcut(0, ui.KeyEscape, func() {
		switch {
		case a.resetOpen.Peek():
			a.resetOpen.Set(false)
		default:
			a.cancelSettingsWindow()
		}
	})
	if f := a.settingsForm; f != nil {
		ui.Watch(func() settingsAppearanceValue {
			return settingsAppearanceValue{preset: f.appTheme.Get(), dark: f.appDark.Get()}
		}, func(value, _ settingsAppearanceValue) {
			if a.settingsOpen.Peek() {
				a.applyAppearancePreview(value.preset, value.dark)
			}
		})
		ui.Watch(f.terminalThemeMode.Get, func(mode, _ string) {
			a.ensureTerminalThemeModeDefaults(mode)
		})
	}
	ui.Dynamic(func() {
		a.appTheme.Get()
		a.dark.Get()
		a.appFontFamily.Get()
		a.appFontSize.Get()
		a.applyTheme()
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
		s.TextColor(s.Palette.Text), a.reactiveApplicationFontStyle()).Children(func() {
		a.settingsTitleBar()
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Grow(1), s.MinHeight(0),
			s.Padding(24), s.Gap(24)).Children(func() {
			a.settingsNavigation()
			a.settingsPages()
		})
		a.settingsFooter()
	})
	a.resetSettingsDialog()
	a.aiHighRiskConfirmDialog()
	a.aiProviderConfirmDialog()
	a.terminalThemePickerDialog()
}

func (a *app) settingsTitleBar() {
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(48), s.Width(s.Fill),
		s.Padding(0, 16), s.NoShrink(true), s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).DragWindow().Children(func() {
		ui.Text(uiT329).Style(s.Of(s.FontSize(16), s.FontWeight(s.Medium)))
		ui.Spacer()
		ui.Button("").Label(uiT444).Tooltip(uiT444).Style(s.Of(
			s.Width(28), s.Height(28), s.Padding(0), s.NoShrink(true), s.Radius(6),
			s.Align(s.Center), s.Justify(s.Center), s.Background(s.Transparent), s.BorderWidth(0),
			s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		)).OnClick(a.cancelSettingsWindow).Children(func() {
			ui.Icon(iconX).Style(iconStyle(15))
		})
	})
}

func (a *app) settingsNavigation() {
	items := []string{uiT445, uiT446, uiT706, uiT447, uiT1036, uiT1037, uiT448, uiT184, uiT1120}
	ui.Column().Style(s.Width(176), s.NoShrink(true), s.Gap(2), s.Padding(6), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(12),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: a.appTokens().ShadowPanel})).Children(func() {
		for i, label := range items {
			i, label := i, label
			ui.Button(label).Style(s.Of(s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.NoShrink(true),
				s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Start), s.Radius(7), s.FontSize(13),
				s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Checked(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text), s.FontWeight(s.Medium)))).
				Checked(func() bool { return a.settingsTab.Get() == i }).OnClick(func() { a.settingsTab.Set(i) })
		}
	})
}

func (a *app) settingsPages() {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Height(s.Fill)).Children(func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Scrollbars(false).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, 2, 20, 0), s.Gap(24)).Children(func() {
				ui.Dynamic(func() {
					switch a.settingsTab.Get() {
					case 0:
						a.settingsGeneralPage()
					case 1:
						a.settingsTerminalPage()
					case 2:
						a.settingsTransferPage()
					case 3:
						a.settingsSecurityPage()
					case 4:
						a.settingsMCPPage()
					case 5:
						a.settingsAIAssistantPage()
					case 6:
						a.settingsDataPage()
					case 7:
						a.settingsShortcutsPage()
					case settingsAboutTab:
						a.settingsAboutPage()
					}
				})
			})
		})
	})
}

func (a *app) settingsFooter() {
	ui.Dynamic(func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.End), s.Height(56),
			s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 24), s.Gap(8), s.Background(s.Palette.Surface),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			if a.settingsTab.Get() == settingsAboutTab {
				ui.PrimaryButton(uiT1044).OnClick(a.cancelSettingsWindow)
				return
			}
			a.outlineButton(uiT098, a.cancelSettingsWindow)
			ui.PrimaryButton(uiT050).OnClick(a.saveSettingsForm)
		})
	})
}

func settingsPageHeader(title, description string) func() {
	return func() {
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(title).Style(s.Of(s.FontSize(18), s.FontWeight(s.Semibold)))
			ui.Text(description).Style(s.Of(s.FontSize(13), s.TextColor(s.Palette.TextMuted)))
		})
	}
}

func (a *app) settingsSection(title, description string, rows ...settingsRowView) func() {
	return func() {
		ui.Column().Style(s.Gap(0)).Children(func() {
			ui.Column().Style(s.Gap(2), s.Padding(0, 0, 10, 0)).Children(func() {
				ui.Text(title).Style(s.Of(s.FontSize(13), s.FontWeight(s.Semibold)))
				if description != "" {
					ui.Text(description).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted)))
				}
			})
			ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.Surface), s.BorderWidth(1),
				s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: a.appTokens().ShadowSoft})).Children(func() {
				for i, row := range rows {
					if i > 0 {
						ui.Divider()
					}
					settingsRow(row)
				}
			})
		})
	}
}

type settingsRowView struct {
	label       string
	description string
	control     func()
	alignStart  bool
}

func settingsRow(row settingsRowView) {
	align := s.Center
	if row.alignStart {
		align = s.Start
	}
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(align), s.Gap(16), s.Padding(12, 16)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			if row.label != "" {
				ui.Text(row.label).Style(s.Of(s.FontSize(13), s.FontWeight(s.Medium)))
			}
			if row.description != "" {
				ui.Text(row.description).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
			}
		})
		if row.control != nil {
			ui.Box().Style(s.NoShrink(true)).Children(row.control)
		}
	})
}

func (a *app) settingsGeneralPage() {
	f := a.settingsForm
	settingsPageHeader(uiT449, uiT450)()
	if a.settingsWarn != "" {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(10, 12),
			s.Radius(10), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Warning)).Children(func() {
			ui.Icon(iconShield).Style(iconStyle(14), s.TextColor(s.Palette.Warning))
			ui.Text(a.settingsWarn).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.Warning), s.Grow(1)))
		})
	}
	a.settingsAppearanceSection()
	a.settingsSection(uiT461, uiT462,
		settingsRowView{label: uiT078, description: uiT499, control: func() { ui.Switch(f.reduceMotion, "") }},
		settingsRowView{label: uiT069, description: uiT498, control: func() { ui.Switch(f.confirmAll, "") }},
		settingsRowView{
			label:       uiT1164,
			description: uiT1167,
			control: func() {
				ui.Select(f.closeBehavior, closeBehaviorOptions()).Label(uiT1164).Style(s.Width(180), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT1264, uiT1265,
		settingsRowView{
			label:       uiT126,
			description: uiT1266,
			control: func() {
				ui.TextInput(f.appFontFamily).Label(uiT126).Style(s.Width(280), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT127,
			description: uiT1267,
			control: func() {
				ui.TextInput(f.appFontSize).Label(uiT127).Style(s.Width(110), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT1268, uiT1269,
		settingsRowView{
			label:       uiT1270,
			description: uiT1271,
			control: func() {
				a.outlineButton(uiT1272, updater.CheckForUpdates)
			},
		},
	)()
}

func (a *app) settingsTerminalPage() {
	f := a.settingsForm
	settingsPageHeader(uiT451, uiT452)()
	a.localShellSettingsSection()
	ui.Dynamic(func() {
		a.settingsTerminalThemeSection()
	})
	a.settingsSection(uiT463, uiT464,
		settingsRowView{
			label:       uiT126,
			description: uiT491,
			control: func() {
				ui.TextInput(f.fontFamily).Label(uiT126).Style(s.Width(280), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT127,
			description: uiT492,
			control: func() {
				ui.TextInput(f.fontSize).Label(uiT127).Style(s.Width(110), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT465, uiT466,
		settingsRowView{
			label:       uiT265,
			description: uiT493,
			control: func() {
				ui.TextInput(f.scrollback).Style(s.Width(180), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT058,
			description: uiT496,
			control: func() {
				ui.Select(f.cursor, []string{"block", "bar", "underline"}).Style(s.Width(180), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT076,
			description: uiT497,
			control: func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.TextInput(f.paddingX).Style(s.Width(76), s.Height(32))
					ui.TextInput(f.paddingY).Style(s.Width(76), s.Height(32))
				})
			},
		},
		settingsRowView{label: uiT059, control: func() { ui.Switch(f.blink, "") }},
		settingsRowView{label: uiT381, description: uiT785, control: func() { ui.Switch(f.copyOnSelect, "") }},
		settingsRowView{
			label:       uiT781,
			description: uiT782,
			control: func() {
				ui.Select(f.rightClick, rightClickOptions()).Style(s.Width(180), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT467, uiT468,
		settingsRowView{
			label:       uiT026,
			description: uiT494,
			control: func() {
				ui.TextInput(f.keepalive).Style(s.Width(140), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT379,
			description: uiT495,
			control: func() {
				ui.TextInput(f.connectSecs).Style(s.Width(140), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT469, uiT470,
		settingsRowView{label: uiT175, control: func() { ui.Switch(f.reconnect, "") }},
		settingsRowView{
			label:       uiT1231,
			description: uiT1234,
			control: func() {
				ui.Select(f.reconnectContent, reconnectContentOptions()).Label(uiT1231).Style(s.Width(180), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT240,
			description: uiT500,
			control: func() {
				ui.TextInput(f.reconnectMax).Style(s.Width(140), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT087,
			description: uiT501,
			control: func() {
				ui.TextInput(f.reconnectBase).Style(s.Width(140), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT025,
			description: uiT502,
			control: func() {
				ui.TextInput(f.keepaliveFail).Style(s.Width(140), s.Height(32))
			},
		},
	)()
}

func (a *app) resetTransferFormDefaults() {
	a.loadTransferForm(model.DefaultTransferSettings())
	if ui.Current() != nil {
		ui.Current().Toast(uiT762)
	}
}

func (a *app) settingsTransferPage() {
	f := a.settingsForm
	settingsPageHeader(uiT706, uiT707)()
	a.settingsSection(uiT711, uiT712,
		settingsRowView{
			label:       uiT708,
			description: uiT709,
			control:     func() { ui.Text(uiT710).Style(s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))) },
		},
		settingsRowView{
			label:       uiT713,
			description: uiT714,
			control: func() {
				ui.TextInput(f.transferStall).Style(s.Width(120), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT715,
			description: uiT716,
			control: func() {
				ui.TextInput(f.transferRetries).Style(s.Width(120), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT717,
			description: uiT718,
			control: func() {
				ui.TextInput(f.transferRetryBase).Style(s.Width(120), s.Height(32))
			},
		},
		settingsRowView{label: uiT719, description: uiT720, control: func() { ui.Switch(f.transferResume, "") }},
		settingsRowView{
			label:       uiT721,
			description: uiT722,
			control: func() {
				ui.Select(f.transferRetention, transferRetentionOptions()).Style(s.Width(180), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT726,
			description: uiT727,
			control: func() {
				ui.Select(f.transferPersistence, []string{uiT746, uiT747}).Style(s.Width(220), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT737, uiT738,
		settingsRowView{label: uiT739, description: uiT740, control: func() { ui.Switch(f.transferAuto, "") }},
		settingsRowView{
			label:       uiT729,
			description: uiT730,
			control: func() {
				ui.TextInput(f.transferFiles).Style(s.Width(110), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT731,
			description: uiT732,
			control: func() {
				ui.TextInput(f.transferPerFile).Style(s.Width(110), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT733,
			description: uiT734,
			control: func() {
				ui.TextInput(f.transferGlobal).Style(s.Width(110), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT735,
			description: uiT736,
			control: func() {
				ui.TextInput(f.transferMemory).Style(s.Width(110), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT743,
			description: uiT744,
			control: func() {
				ui.Select(f.transferPacket, transferPacketOptions()).Style(s.Width(140), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT745,
			description: uiT752,
			control: func() {
				ui.TextInput(f.transferLocalBuffer).Style(s.Width(110), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT753,
			description: uiT754,
			control: func() {
				ui.Select(f.transferCompat, []string{uiT750, uiT751}).Style(s.Width(250), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT741, "",
		settingsRowView{
			label:       uiT769,
			description: uiT742,
			control: func() {
				ui.Select(f.transferConnection, []string{uiT748, uiT749}).Style(s.Width(180), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT755, uiT763,
		settingsRowView{
			label:       uiT756,
			description: transferEffectiveSummary(a.settings().Transfer),
		},
		settingsRowView{
			label:       uiT768,
			description: uiT761,
			control: func() {
				a.outlineButton(uiT760, a.resetTransferFormDefaults)
			},
		},
	)()
}

func (a *app) settingsSecurityPage() {
	f := a.settingsForm
	settingsPageHeader(uiT453, uiT454)()
	a.settingsSection(uiT471, uiT472,
		settingsRowView{
			label:       uiT017,
			description: uiT503,
			control: func() {
				ui.Select(f.oscWrite, []string{model.OSC52Deny, model.OSC52Allow}).Style(s.Width(180), s.Height(32))
			},
		},
		settingsRowView{
			label:       uiT018,
			description: uiT504,
			control: func() {
				ui.Select(f.oscRead, []string{model.OSC52Deny, model.OSC52Ask, model.OSC52Allow}).Style(s.Width(180), s.Height(32))
			},
		},
	)()
	a.settingsSection(uiT473, "",
		settingsRowView{
			label:       uiT109,
			description: uiT014 + "\n" + uiT505,
			control:     func() { ui.Switch(f.agentForward, "") },
		},
		settingsRowView{
			label:       uiT328,
			description: uiT506,
			control:     func() { ui.Switch(f.history, "") },
		},
		settingsRowView{
			label:       uiT1255,
			description: uiT1256,
			control: func() {
				ui.TextInput(f.historyMax).Style(s.Width(110), s.Height(32))
			},
		},
	)()
}

func (a *app) settingsDataPage() {
	settingsPageHeader(uiT455, uiT456)()
	a.settingsSection(uiT475, uiT476,
		settingsRowView{
			label: uiT481,
			description: func() string {
				dir, err := mygo.App.Path(mygo.PathUserData)
				if err != nil {
					return uiT219 + err.Error()
				}
				return dir
			}(),
			alignStart: true,
			control: func() {
				a.outlineButton(uiT121, func() {
					dir, err := mygo.App.Path(mygo.PathUserData)
					if err == nil {
						mygo.Clipboard.WriteText(dir)
						ui.Current().Toast(uiT165)
					}
				})
			},
		},
	)()
	a.settingsSection(uiT477, uiT478,
		settingsRowView{
			label:       uiT139,
			description: uiT487,
			control: func() {
				a.outlineButton(uiT139, func() {
					a.cancelSettingsWindow()
					a.nav.Set(0)
					a.openKeyManagement()
				})
			},
		},
	)()
	a.settingsSection(uiT479, uiT480,
		settingsRowView{
			label:       uiT388,
			description: uiT480,
			control:     func() { a.outlineButton(uiT388, func() { a.resetOpen.Set(true) }) },
		},
	)()
}

func (a *app) settingsShortcutsPage() {
	f := a.settingsForm
	settingsPageHeader(uiT457, uiT458)()
	rows := make([]settingsRowView, 0)
	for _, b := range keymap.Defaults() {
		if sig := f.shortcuts[b.Action]; sig != nil && b.Recorder {
			b, sig := b, sig
			rows = append(rows, settingsRowView{
				label: b.Label,
				control: func() {
					ui.ShortcutRecorder(sig).Label(b.Label + uiT184).Style(s.Width(220))
				},
			})
		}
	}
	a.settingsSection(uiT489, uiT490, rows...)()
}

func (a *app) resetSettings() {
	if a.services == nil {
		return
	}
	s, err := a.services.Settings.Reset()
	if err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	a.commitSettingsAppearance(s.ThemePreset, s.Dark)
	a.appFontFamily.Set(s.AppFontFamily)
	a.appFontSize.Set(s.AppFontSize)
	a.terminalThemeSettings.Set(s.TerminalTheme)
	a.reduceMotion.Set(s.ReduceMotion)
	a.sideW.Set(s.SideWidth)
	a.filePanelW.Set(s.FilePanelWidth)
	a.collapsed.Set(s.Collapsed)
	a.nav.Set(s.Nav)
	a.syncPluginDockActivity()
	a.applyTheme()
	a.syncTrayForCloseBehavior(s.CloseBehavior)
	a.loadSettingsForm()
	a.applyTerminalSettings(s)
	a.refreshAIStatus()
	a.refreshAIAuditRecords()
	a.resetOpen.Set(false)
	ui.Current().Toast(uiT331)
}

func (a *app) resetSettingsDialog() {
	ui.AlertDialog(a.resetOpen, uiT190, uiT041,
		ui.AlertButton{Label: uiT098},
		ui.AlertButton{Label: uiT189, Destructive: true, OnClick: a.resetSettings},
	)
}
