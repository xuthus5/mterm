package app

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
)

type fakeSettingsWindow struct {
	visible    bool
	focused    bool
	minimized  bool
	show       int
	focus      int
	restore    int
	close      int
	destroy    int
	background string
	onClosed   func()
}

func saveSettingsInTest(t *testing.T, a *app) {
	t.Helper()
	saved := false
	tt := ui.NewTester(func() {
		if !saved {
			saved = true
			a.saveSettingsForm()
		}
	}, 320, 200)
	tt.Frame()
	if !saved {
		t.Fatal("settings save callback did not run")
	}
}

func (w *fakeSettingsWindow) Show() {
	w.visible = true
	w.show++
}

func (w *fakeSettingsWindow) Focus() {
	w.focused = true
	w.focus++
}

func (w *fakeSettingsWindow) Hide() {
	w.visible = false
}

func (w *fakeSettingsWindow) Close() {
	w.close++
	w.visible = false
	if w.onClosed != nil {
		onClosed := w.onClosed
		w.onClosed = nil
		onClosed()
	}
}

func (w *fakeSettingsWindow) Destroy() {
	w.destroy++
	w.visible = false
	w.onClosed = nil
}

func (w *fakeSettingsWindow) IsMinimized() bool { return w.minimized }

func (w *fakeSettingsWindow) Restore() {
	w.minimized = false
	w.restore++
}

func (w *fakeSettingsWindow) SetBackgroundColor(color string) error {
	w.background = color
	return nil
}

func TestSettingsWindowLifecycle(t *testing.T) {
	a := uiAppFixture(t)
	created := 0
	win := &fakeSettingsWindow{}
	a.newSettingsWin = func(onClosed func()) settingsWindowHandle {
		created++
		win.onClosed = onClosed
		return win
	}

	a.openSettings()
	if created != 1 || a.settingsWin == nil || !win.visible || !win.focused {
		t.Fatalf("first open created=%d visible=%t focused=%t", created, win.visible, win.focused)
	}
	a.settingsForm.fontSize.Set("18")
	a.openSettings()
	if created != 1 || win.show != 2 || win.focus != 2 {
		t.Fatalf("reopen created=%d show=%d focus=%d, want existing window focused", created, win.show, win.focus)
	}
	if got := a.settingsForm.fontSize.Peek(); got != "18" {
		t.Fatalf("reopen overwrote draft font size with %q", got)
	}
	win.minimized = true
	a.openSettings()
	if win.minimized || win.restore != 1 {
		t.Fatalf("minimized settings window was not restored")
	}

	win.Close()
	if a.settingsWin != nil || a.settingsOpen.Peek() {
		t.Fatal("closed settings window left stale state")
	}
	a.openSettings()
	if created != 2 {
		t.Fatalf("reopen created=%d, want 2", created)
	}
	if got := a.settingsForm.fontSize.Peek(); got != "16" {
		t.Fatalf("recreated form font size = %q, want 16", got)
	}
	a.destroySettingsWindow()
	if win.destroy != 1 || a.settingsWin != nil {
		t.Fatalf("destroy count=%d settingsWin=%v", win.destroy, a.settingsWin)
	}
}

func TestSettingsWindowUsesMSSHLayoutAndNavigation(t *testing.T) {
	a := uiAppFixture(t)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})

	general, ok := tt.Find(uiT445)
	if !ok {
		t.Fatal("general navigation item is missing")
	}
	terminal, ok := tt.Find(uiT446)
	if !ok {
		t.Fatal("terminal navigation item is missing")
	}
	if general.X >= 210 || terminal.X != general.X || terminal.Y <= general.Y+20 {
		t.Fatalf("navigation layout general=%+v terminal=%+v", general, terminal)
	}
	page, ok := tt.Find(uiT449)
	if !ok || page.X <= general.X+176 {
		t.Fatalf("settings page header=%+v ok=%t", page, ok)
	}
	save, ok := tt.Find(uiT050)
	if !ok || save.Y < 650 {
		t.Fatalf("footer save button=%+v ok=%t", save, ok)
	}

	if err := tt.Click(uiT446); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsTab.Peek() != 1 {
		t.Fatalf("terminal tab = %d", a.settingsTab.Peek())
	}
	if _, ok := tt.Find(uiT451); !ok {
		t.Fatal("terminal page did not render after navigation")
	}

	for i, label := range []string{uiT706, uiT447, uiT1036, uiT1037, uiT448, uiT184, uiT1120} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if a.settingsTab.Peek() != i+2 {
			t.Fatalf("tab %q = %d, want %d", label, a.settingsTab.Peek(), i+2)
		}
	}
	if a.settingsTab.Peek() != settingsAboutTab {
		t.Fatalf("about tab = %d, want %d", a.settingsTab.Peek(), settingsAboutTab)
	}
	if _, ok := tt.Find(uiT050); ok {
		t.Fatal("about tab still shows the settings save button")
	}
	if _, ok := tt.Find(uiT1044); !ok {
		t.Fatal("about tab is missing the close button")
	}
	if err := tt.Click(uiT184); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find(uiT457); !ok {
		t.Fatal("shortcuts page did not render")
	}
	if err := tt.Click(uiT445); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find(uiT050); !ok {
		t.Fatal("general tab did not restore the settings save button")
	}
}

func TestSettingsDataPageOnlyKeepsDataKeyAndReset(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsTab.Set(6)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()

	for _, label := range []string{uiT475, uiT481, uiT477, uiT139, uiT479, uiT388} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("data settings page is missing %q", label)
		}
	}
	for _, legacy := range []string{"导出", "导出资产", "导入资产", "备份", "恢复备份", "导出含密钥路径"} {
		if _, ok := tt.Find(legacy); ok {
			t.Errorf("data settings page still exposes removed action %q", legacy)
		}
	}
}

func TestSettingsTransferPageRendersAllConfigurableFields(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsTab.Set(2)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})

	labels := []string{
		uiT706, uiT707, uiT708, uiT710,
		uiT713, uiT715, uiT717, uiT719, uiT721, uiT726,
		uiT739, uiT729, uiT731, uiT733, uiT735, uiT743, uiT745, uiT753,
		uiT741, uiT769, uiT756, uiT760,
	}
	for _, label := range labels {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("transfer settings page is missing %q", label)
		}
	}
	tt.Frame()
	if a.settingsTab.Peek() != 2 {
		t.Fatalf("active settings tab = %d, want transfer tab", a.settingsTab.Peek())
	}
}

func TestSettingsTerminalMouseAndCopyOnSelect(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	if !a.settingsForm.copyOnSelect.Peek() {
		t.Fatal("copy-on-select should be enabled by default")
	}
	if got := a.settingsForm.rightClick.Peek(); got != uiT783 {
		t.Fatalf("default right-click = %q, want %q", got, uiT783)
	}

	a.settingsTab.Set(1)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	for _, label := range []string{uiT381, uiT781, uiT782, uiT785, uiT783} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("terminal settings page is missing %q", label)
		}
	}

	a.settingsForm.rightClick.Set(uiT784)
	a.settingsForm.copyOnSelect.Set(false)
	saveSettingsInTest(t, a)
	got := appSettings(a)
	if got.RightClickAction != model.RightClickPaste || got.CopyOnSelect {
		t.Fatalf("saved terminal mouse settings = right-click:%q copy-on-select:%v", got.RightClickAction, got.CopyOnSelect)
	}
	a.loadSettingsForm()
	if a.settingsForm.rightClick.Peek() != uiT784 || a.settingsForm.copyOnSelect.Peek() {
		t.Fatalf("reloaded terminal mouse settings = right-click:%q copy-on-select:%v", a.settingsForm.rightClick.Peek(), a.settingsForm.copyOnSelect.Peek())
	}
}

func TestSettingsHistoryLimitPersistsAndTrims(t *testing.T) {
	a := uiAppFixture(t)
	cfg := appSettings(a)
	cfg.HistoryEnabled = true
	cfg.HistoryMaxEntries = model.HistoryMaxEntries
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := a.services.History.Append(model.HistoryEntry{
			HostID: "h1", Command: "cmd-" + string(rune('a'+i)), Source: "terminal",
		}, false); err != nil {
			t.Fatal(err)
		}
	}

	a.loadSettingsForm()
	if got := a.settingsForm.history.Peek(); !got {
		t.Fatal("history toggle did not load")
	}
	a.settingsTab.Set(3)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{})
	tt.Frame()
	for _, label := range []string{uiT328, uiT1255, uiT1256} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("security settings page is missing %q", label)
		}
	}
	tt.Close()
	if got := a.settingsForm.historyMax.Peek(); got != "10000" {
		t.Fatalf("history max form value = %q, want 10000", got)
	}
	a.settingsForm.historyMax.Set("2")
	saveSettingsInTest(t, a)
	got := appSettings(a)
	if !got.HistoryEnabled || got.HistoryMaxEntries != 2 {
		t.Fatalf("saved history settings = enabled:%v max:%d", got.HistoryEnabled, got.HistoryMaxEntries)
	}
	entries, err := a.services.History.Search("h1", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Command != "cmd-e" || entries[1].Command != "cmd-d" {
		t.Fatalf("trimmed history = %+v", entries)
	}
	a.loadSettingsForm()
	if got := a.settingsForm.historyMax.Peek(); got != "2" {
		t.Fatalf("reloaded history max = %q, want 2", got)
	}
}

func TestSettingsReconnectContentOption(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	if got := a.settingsForm.reconnectContent.Peek(); got != uiT1233 {
		t.Fatalf("default reconnect content label = %q, want %q", got, uiT1233)
	}
	if got := appSettings(a).ReconnectContent; got != model.ReconnectContentClear {
		t.Fatalf("default reconnect content = %q", got)
	}
	a.settingsTab.Set(1)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	scrollAssistantSettings(t, tt, 2000)
	if _, ok := tt.Find(uiT1231); !ok {
		t.Fatalf("terminal settings page is missing reconnect content row: %v", tt.Texts())
	}
	if _, ok := tt.Find(uiT1234); !ok {
		t.Fatalf("terminal settings page is missing reconnect content description: %v", tt.Texts())
	}
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT1231)
	if !ok {
		t.Fatal("reconnect content selector has no accessible label")
	}
	tt.ClickAt(trigger.Bounds.Center())
	tt.Frame()
	if err := tt.Click(uiT1232); err != nil {
		t.Fatalf("choose preserve reconnect content: %v", err)
	}
	tt.Frame()
	if got := a.settingsForm.reconnectContent.Peek(); got != uiT1232 {
		t.Fatalf("selected reconnect content label = %q", got)
	}
	saveSettingsInTest(t, a)
	if got := appSettings(a).ReconnectContent; got != model.ReconnectContentPreserve {
		t.Fatalf("saved reconnect content = %q, want %q", got, model.ReconnectContentPreserve)
	}
	a.loadSettingsForm()
	if got := a.settingsForm.reconnectContent.Peek(); got != uiT1232 {
		t.Fatalf("reloaded reconnect content label = %q, want %q", got, uiT1232)
	}
}

func TestTransferSettingsFormLoadsSavesAllFields(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	want := model.TransferSettings{
		ConfigVersion:      model.DefaultTransferSettings().ConfigVersion,
		NoProgressSecs:     420,
		MaxRetries:         5,
		RetryBaseSecs:      4,
		Resume:             false,
		TempRetentionDays:  30,
		PersistenceMode:    model.TransferPersistenceStrict,
		AutoConcurrency:    true,
		MaxConcurrentFiles: 7,
		MaxRequestsPerFile: 33,
		MaxGlobalRequests:  200,
		MemoryBudgetMiB:    64,
		ConnectionMode:     model.TransferConnectionDedicated,
		SFTPPacketKiB:      128,
		LocalBufferKiB:     512,
		CompatibilityMode:  model.TransferCompatibilityAuto,
	}
	a.loadTransferForm(want)
	f := a.settingsForm
	if f.transferStall.Peek() != "420" || f.transferRetries.Peek() != "5" || f.transferRetryBase.Peek() != "4" ||
		f.transferResume.Peek() || f.transferRetention.Peek() != transferRetentionLabel(30) ||
		f.transferPersistence.Peek() != uiT747 || !f.transferAuto.Peek() ||
		f.transferFiles.Peek() != "7" || f.transferPerFile.Peek() != "33" || f.transferGlobal.Peek() != "200" ||
		f.transferMemory.Peek() != "64" || f.transferConnection.Peek() != uiT749 ||
		f.transferPacket.Peek() != "128 KiB" || f.transferLocalBuffer.Peek() != "512" ||
		f.transferCompat.Peek() != uiT750 {
		t.Fatalf("transfer form did not load saved values: %+v", f)
	}

	saveSettingsInTest(t, a)
	got := appSettings(a).Transfer
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("saved transfer settings = %+v, want %+v", got, want)
	}
	opts := application.TransferOptionsFromSettings(got)
	if opts.NoProgressTimeout.Seconds() != 420 || opts.Resume != want.Resume || opts.TempRetentionDays != 30 ||
		opts.PersistenceMode != "strict" || !opts.AutoConcurrency || opts.PerFileConcurrency != 33 ||
		opts.PacketSize != 128*1024 || opts.LocalBufferSize != 512*1024 ||
		opts.MemoryBudgetBytes != 64<<20 || opts.MaxGlobalRequests != 200 ||
		opts.CompatibilityMode != "auto" {
		t.Fatalf("transfer options = %+v", opts)
	}
}

func TestTransferSettingsSaveNormalizesLimitsAndCompatibility(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	f := a.settingsForm
	f.transferStall.Set("0")
	f.transferFiles.Set("99")
	f.transferPerFile.Set("128")
	f.transferGlobal.Set("8")
	f.transferMemory.Set("1024")
	f.transferLocalBuffer.Set("16")
	f.transferRetention.Set(uiT725)
	f.transferPersistence.Set(uiT747)
	f.transferConnection.Set(uiT749)
	f.transferPacket.Set("128 KiB")
	f.transferCompat.Set(uiT751)
	saveSettingsInTest(t, a)

	got := appSettings(a).Transfer
	if got.NoProgressSecs != 0 {
		t.Fatalf("zero no-progress was not preserved: %+v", got)
	}
	if got.MaxConcurrentFiles != model.DefaultTransferSettings().MaxConcurrentFiles ||
		got.MaxGlobalRequests != model.DefaultTransferSettings().MaxGlobalRequests ||
		got.MemoryBudgetMiB != model.DefaultTransferSettings().MemoryBudgetMiB ||
		got.LocalBufferKiB != model.DefaultTransferSettings().LocalBufferKiB {
		t.Fatalf("invalid numeric settings were not normalized: %+v", got)
	}
	if got.CompatibilityMode != model.TransferCompatibilityForce || got.AutoConcurrency ||
		got.MaxRequestsPerFile != 1 || got.SFTPPacketKiB != 32 {
		t.Fatalf("force compatibility constraints not applied: %+v", got)
	}
	if got.TempRetentionDays != -1 || got.PersistenceMode != model.TransferPersistenceStrict ||
		got.ConnectionMode != model.TransferConnectionDedicated {
		t.Fatalf("select settings not saved: %+v", got)
	}

	opts := application.TransferOptionsFromSettings(got)
	if opts.NoProgressTimeout != 0 || opts.PerFileConcurrency != 1 || opts.PacketSize != 32*1024 ||
		opts.AutoConcurrency || opts.CompatibilityMode != "force" {
		t.Fatalf("zero/force transfer options = %+v", opts)
	}
}

func TestTransferSettingsClampPerFileRequestsToGlobalLimit(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	f := a.settingsForm
	f.transferAuto.Set(true)
	f.transferCompat.Set(uiT750)
	f.transferPerFile.Set("128")
	f.transferGlobal.Set("64")
	f.transferPacket.Set("64 KiB")
	saveSettingsInTest(t, a)

	got := appSettings(a).Transfer
	if got.MaxGlobalRequests != 64 || got.MaxRequestsPerFile != 64 || got.SFTPPacketKiB != 64 {
		t.Fatalf("per-file request limit = %+v, want 64/64 at 64 KiB", got)
	}
}

func TestTransferSettingsResetRestoresDefaultsInDraft(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	f := a.settingsForm
	f.transferStall.Set("0")
	f.transferFiles.Set("16")
	f.transferPacket.Set("128 KiB")
	f.transferCompat.Set(uiT751)

	reset := false
	tt := ui.NewTester(func() {
		if !reset {
			reset = true
			a.resetTransferFormDefaults()
		}
	}, 320, 200)
	tt.Frame()
	if !reset {
		t.Fatal("transfer defaults reset callback did not run")
	}
	def := model.DefaultTransferSettings()
	if f.transferStall.Peek() != "300" || f.transferFiles.Peek() != "4" ||
		f.transferPacket.Peek() != "32 KiB" || f.transferCompat.Peek() != uiT750 ||
		!f.transferResume.Peek() || f.transferRetention.Peek() != transferRetentionLabel(def.TempRetentionDays) {
		t.Fatalf("reset transfer draft did not restore defaults: %+v", f)
	}
}

func TestSettingsPageHidesScrollbarOnHover(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	defer tt.Close()
	tt.Frame()
	tt.MoveTo(ui.Point{X: 700, Y: 300})
	tt.Frame()
	img := tt.Image()
	bg := img.At(10, 100)
	// The scroll viewport's right gutter is x≈945..952. In the header area
	// above the first card, it must remain the plain window background even
	// while the pointer hovers over the settings content.
	for x := 945; x <= 952; x++ {
		for _, y := range []int{80, 90, 100, 110} {
			if got := img.At(x, y); got != bg {
				t.Fatalf("settings scrollbar painted at (%d,%d): got %v, want background %v", x, y, got, bg)
			}
		}
	}
}

func TestSettingsGeneralCloseBehavior(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	if got := a.settingsForm.closeBehavior.Peek(); got != uiT1165 {
		t.Fatalf("default close behavior label = %q, want %q", got, uiT1165)
	}
	if got := appSettings(a).CloseBehavior; got != model.CloseBehaviorQuit {
		t.Fatalf("default close behavior = %q, want %q", got, model.CloseBehaviorQuit)
	}

	a.settingsTab.Set(0)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	if _, ok := tt.Find(uiT1164); !ok {
		t.Fatalf("general settings page is missing close-behavior row: %v", tt.Texts())
	}
	if _, ok := tt.Find(uiT1167); !ok {
		t.Fatalf("general settings page is missing close-behavior description: %v", tt.Texts())
	}
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT1164)
	if !ok {
		t.Fatal("close-behavior selector has no accessible label")
	}
	tt.ClickAt(trigger.Bounds.Center())
	tt.Frame()
	if err := tt.Click(uiT1166); err != nil {
		t.Fatalf("choose minimize-to-tray: %v", err)
	}
	tt.Frame()
	if got := a.settingsForm.closeBehavior.Peek(); got != uiT1166 {
		t.Fatalf("selected close behavior label = %q", got)
	}
	saveSettingsInTest(t, a)
	if got := appSettings(a).CloseBehavior; got != model.CloseBehaviorTray {
		t.Fatalf("saved close behavior = %q, want %q", got, model.CloseBehaviorTray)
	}
	a.loadSettingsForm()
	if got := a.settingsForm.closeBehavior.Peek(); got != uiT1166 {
		t.Fatalf("reloaded close behavior label = %q, want %q", got, uiT1166)
	}
}

func TestSettingsDefaultTerminalFont(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	if got := a.settingsForm.appFontFamily.Peek(); got != model.DefaultAppFontFamily {
		t.Fatalf("default application font family = %q, want %q", got, model.DefaultAppFontFamily)
	}
	if got := a.settingsForm.appFontSize.Peek(); got != "14" {
		t.Fatalf("default application font size = %q, want 14", got)
	}
	if got := a.settingsForm.fontFamily.Peek(); got != model.DefaultTerminalFontFamily {
		t.Fatalf("default terminal font family = %q, want %q", got, model.DefaultTerminalFontFamily)
	}
	if got := a.settingsForm.fontSize.Peek(); got != "16" {
		t.Fatalf("default terminal font size = %q, want 16", got)
	}
	a.settingsForm.appFontFamily.Set("Noto Serif CJK SC, serif")
	a.settingsForm.appFontSize.Set("14")
	a.settingsForm.fontFamily.Set("Fira Code")
	a.settingsForm.fontSize.Set("18")
	saveSettingsInTest(t, a)
	got := appSettings(a)
	if got.AppFontFamily != "Noto Serif CJK SC, serif" || got.AppFontSize != 14 ||
		got.FontFamily != "Fira Code" || got.FontSize != 18 {
		t.Fatalf("saved independent fonts = app %q/%v terminal %q/%v",
			got.AppFontFamily, got.AppFontSize, got.FontFamily, got.FontSize)
	}
	if th := a.theme(); th.Font != got.AppFontFamily || th.FontSize != got.AppFontSize {
		t.Fatalf("application theme font = %q/%v, want %q/%v", th.Font, th.FontSize, got.AppFontFamily, got.AppFontSize)
	}
	if tf := terminalFont(got); tf.Family != "Fira Code" || tf.Size != 18 {
		t.Fatalf("terminal font = %+v", tf)
	}
	if dock := a.aiDockTypography(); dock.family != got.AppFontFamily || dock.body != 12 {
		t.Fatalf("AI dock did not isolate application font from terminal font: %+v", dock)
	}
	a.loadSettingsForm()
	if a.settingsForm.appFontFamily.Peek() != got.AppFontFamily || a.settingsForm.appFontSize.Peek() != "14" ||
		a.settingsForm.fontFamily.Peek() != got.FontFamily || a.settingsForm.fontSize.Peek() != "18" {
		t.Fatalf("reloaded fonts = app %q/%q terminal %q/%q",
			a.settingsForm.appFontFamily.Peek(), a.settingsForm.appFontSize.Peek(),
			a.settingsForm.fontFamily.Peek(), a.settingsForm.fontSize.Peek())
	}
}

func TestSettingsApplicationAndTerminalFontSectionsAreSeparated(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsTab.Set(0)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()

	if !tt.HasExactText(uiT1264) || tt.HasExactText(uiT463) {
		t.Fatalf("general page font sections = %v", tt.Texts())
	}
	scrollAssistantSettings(t, tt, 2000)
	if _, ok := tt.AccessByRole(ui.RoleTextField, uiT126); !ok {
		t.Fatalf("application font family control missing: %v", tt.AccessAll())
	}
	if err := tt.Click(uiT446); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(uiT463) || tt.HasExactText(uiT1264) {
		t.Fatalf("terminal page font sections = %v", tt.Texts())
	}
	scrollAssistantSettings(t, tt, 2000)
	if _, ok := tt.AccessByRole(ui.RoleTextField, uiT126); !ok {
		t.Fatalf("terminal font family control missing: %v", tt.AccessAll())
	}
}

func TestSettingsShowsSoftwareUpdateSection(t *testing.T) {
	a := uiAppFixture(t)
	a.loadSettingsForm()
	a.settingsTab.Set(0)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	scrollAssistantSettings(t, tt, 2000)

	if !tt.HasExactText(uiT1268) || !tt.HasExactText(uiT1270) {
		t.Fatalf("software update section is missing: %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, uiT1272); !ok {
		t.Fatalf("check-for-updates button is missing: %v", tt.AccessAll())
	}
}
