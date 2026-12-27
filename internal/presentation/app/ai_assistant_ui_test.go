package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

func uiAssistantProvider(id, name, protocol, baseURL, modelName string, streaming bool) model.AssistantProviderProfile {
	return model.AssistantProviderProfile{
		ID: id, Name: name, Protocol: protocol, BaseURL: baseURL, Model: modelName,
		Streaming: model.AssistantBoolPtr(streaming), TimeoutSecs: 30,
		MaxOutput: 1024, MaxToolRounds: 3,
	}
}

func enableAssistantUI(t *testing.T, a *app, providers ...model.AssistantProviderProfile) {
	t.Helper()
	if len(providers) == 0 {
		providers = []model.AssistantProviderProfile{
			uiAssistantProvider("p1", "Primary", model.AssistantProtocolOpenAIChat,
				"https://models.example/v1", "gpt-test", true),
		}
	}
	cfg := a.settings()
	cfg.AI = model.DefaultAISettings()
	cfg.AI.Enabled = false
	cfg.Assistant = model.AssistantSettings{
		BuiltinAssistantEnabled: true,
		ActiveProviderID:        providers[0].ID,
		Providers:               providers,
	}
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatalf("save assistant UI settings: %v", err)
	}
	a.aiStatus.Set(a.services.AI.Status())
	a.refreshAssistantStatus()
}

func waitForApp(t *testing.T, h *appHarness, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		h.main.pump()
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for UI state")
		}
		time.Sleep(time.Millisecond)
	}
}

func scrollAssistantSettings(t *testing.T, tt *ui.Tester, dy float32) {
	t.Helper()
	scroll, ok := tt.AccessByRole(ui.RoleScroll, "")
	if !ok {
		t.Fatal("settings window has no scroll container")
	}
	tt.Scroll(scroll.Bounds.Center(), 0, dy)
	tt.Frame()
}

func TestAIAssistantSettingsProviderCRUDAndKeyStorage(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	a.loadSettingsForm()
	a.settingsTab.Set(5)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()

	if !tt.HasExactText(uiT1072) {
		t.Fatalf("empty provider state missing: %v", tt.Texts())
	}
	f := a.assistantForm
	f.name.Set("Primary Provider")
	f.protocol.Set(uiT1083)
	f.baseURL.Set("https://models.example/v1")
	f.model.Set("gpt-5")
	f.streaming.Set(false)
	f.timeout.Set("45")
	f.maxOutput.Set("4096")
	f.maxToolRounds.Set("4")
	tt.Frame()
	scrollAssistantSettings(t, tt, 900)
	if err := tt.Click(uiT1057); err != nil {
		t.Fatalf("click save provider: %v", err)
	}
	tt.Frame()

	got := a.settings().Assistant
	if len(got.Providers) != 1 {
		t.Fatalf("saved providers = %+v", got.Providers)
	}
	first := got.Providers[0]
	if first.Name != "Primary Provider" || first.Protocol != model.AssistantProtocolOpenAIResponses ||
		first.BaseURL != "https://models.example/v1" || first.Model != "gpt-5" ||
		model.AssistantStreamingEnabled(first) || first.TimeoutSecs != 45 || first.MaxOutput != 4096 || first.MaxToolRounds != 4 {
		t.Fatalf("saved provider = %+v", first)
	}
	if got.ActiveProviderID != first.ID || a.assistantStatus.Peek().ProviderCount != 1 {
		t.Fatalf("active provider = %q status=%+v", got.ActiveProviderID, a.assistantStatus.Peek())
	}
	if f.editingID.Peek() != first.ID {
		t.Fatalf("editor did not switch to saved provider: %q", f.editingID.Peek())
	}

	keyInput, ok := tt.AccessByRole(ui.RoleTextField, uiT1067)
	if !ok || !keyInput.Password {
		t.Fatalf("API key field is not a password input: %+v ok=%t", keyInput, ok)
	}
	const apiKey = "sk-ui-provider-secret-0123456789"
	f.apiKey.Set(apiKey)
	tt.Frame()
	if err := tt.Click(uiT1068); err != nil {
		t.Fatalf("click save API key: %v", err)
	}
	tt.Frame()
	if stored, err := a.services.Credentials.Get("assistant#provider#" + first.ID + "#api_key"); err != nil || stored != apiKey {
		t.Fatalf("bbolt provider key = %q, %v", stored, err)
	}
	for account := range h.keyring.Values {
		if strings.Contains(account, "assistant") || strings.Contains(account, "mcp") {
			t.Fatalf("AI secret was written to OS keyring: %s", account)
		}
	}
	if !tt.HasExactText(uiT1070) {
		t.Fatalf("configured API key state missing: %v", tt.Texts())
	}
	keyInput, _ = tt.AccessByRole(ui.RoleTextField, uiT1067)
	if keyInput.Value != "" {
		t.Fatalf("password field retained visible key value: %q", keyInput.Value)
	}
	settingsJSON, _ := json.Marshal(a.settings())
	if strings.Contains(string(settingsJSON), apiKey) || strings.Contains(strings.ToLower(string(settingsJSON)), "apikey") {
		t.Fatalf("settings JSON leaked API key: %s", settingsJSON)
	}

	// Add a second provider through the add button and editor.
	scrollAssistantSettings(t, tt, -2000)
	if err := tt.Click(uiT1054); err != nil {
		t.Fatalf("click add provider: %v", err)
	}
	tt.Frame()
	if f.editingID.Peek() != "" {
		t.Fatalf("add provider did not clear editing id: %q", f.editingID.Peek())
	}
	f.name.Set("Anthropic Backup")
	scrollAssistantSettings(t, tt, 900)
	protocolTrigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT1060)
	if !ok {
		t.Fatal("provider protocol dropdown missing")
	}
	tt.ClickAt(protocolTrigger.Bounds.Center())
	tt.Frame()
	if err := tt.Click(uiT1084); err != nil {
		t.Fatalf("choose anthropic protocol: %v", err)
	}
	tt.Frame()
	if f.baseURL.Peek() != model.DefaultAssistantBaseURLAnthropic {
		t.Fatalf("protocol change did not update default base URL: %q", f.baseURL.Peek())
	}
	f.model.Set("claude-test")
	tt.Frame()
	scrollAssistantSettings(t, tt, 900)
	if err := tt.Click(uiT1057); err != nil {
		t.Fatalf("click save second provider: %v", err)
	}
	tt.Frame()
	got = a.settings().Assistant
	if len(got.Providers) != 2 {
		t.Fatalf("second provider not saved: %+v", got.Providers)
	}
	second := got.Providers[1]

	// Switch active provider through the visible dropdown.
	scrollAssistantSettings(t, tt, -2000)
	status := a.assistantStatus.Peek()
	options, byOption := assistantProviderOptions(status.Providers)
	secondOption := ""
	for option, id := range byOption {
		if id == second.ID {
			secondOption = option
		}
	}
	if secondOption == "" || len(options) != 2 {
		t.Fatalf("provider options = %v map=%v", options, byOption)
	}
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT1053)
	if !ok {
		t.Fatal("active provider dropdown missing")
	}
	tt.ClickAt(trigger.Bounds.Center())
	tt.Frame()
	if err := tt.Click(secondOption); err != nil {
		t.Fatalf("choose second provider: %v", err)
	}
	tt.Frame()
	if active := a.settings().Assistant.ActiveProviderID; active != second.ID {
		t.Fatalf("active provider = %q, want %q", active, second.ID)
	}
	if !tt.HasExactText(uiT1077) {
		t.Fatalf("provider switch confirmation missing: %v", tt.Texts())
	}

	// Editing a row loads that provider into the editor.
	scrollAssistantSettings(t, tt, 300)
	if err := tt.Click(uiT1055); err != nil {
		t.Fatalf("click edit provider: %v", err)
	}
	tt.Frame()
	if f.editingID.Peek() == "" {
		t.Fatal("edit button did not load a provider")
	}

	// Deleting the second provider requires confirmation and clears its key.
	a.editAssistantProvider(second.ID)
	tt.Frame()
	scrollAssistantSettings(t, tt, 900)
	if err := tt.Click(uiT088); err != nil {
		t.Fatalf("click delete provider: %v", err)
	}
	tt.Frame()
	if !a.aiProviderDeleteOpen.Peek() || !tt.HasExactText(uiT1087) || !tt.HasExactText(uiT1117) {
		t.Fatalf("delete confirmation missing: open=%t texts=%v", a.aiProviderDeleteOpen.Peek(), tt.Texts())
	}
	if err := tt.Click(uiT1117); err != nil {
		t.Fatalf("confirm delete provider: %v", err)
	}
	tt.Frame()
	if got := a.settings().Assistant; len(got.Providers) != 1 || got.Providers[0].ID != first.ID {
		t.Fatalf("providers after delete = %+v", got.Providers)
	}
	if value, _ := a.services.Credentials.Get("assistant#provider#" + second.ID + "#api_key"); value != "" {
		t.Fatalf("deleted provider key remained: %q", value)
	}
	if !tt.HasExactText(uiT1076) {
		t.Fatalf("delete confirmation notice missing: %v", tt.Texts())
	}
}

func TestAIAssistantSettingsInsecureHTTPToggleAndPersistence(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	a.loadSettingsForm()
	a.settingsTab.Set(5)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()

	f := a.assistantForm
	if f.allowInsecureHTTP.Peek() {
		t.Fatal("new provider allowed insecure HTTP by default")
	}
	scrollAssistantSettings(t, tt, 900)
	toggle, ok := tt.AccessByRole(ui.RoleSwitch, uiT1258)
	if !ok {
		t.Fatal("insecure HTTP switch missing")
	}
	if toggle.Checked {
		t.Fatalf("insecure HTTP switch started enabled: %+v", toggle)
	}
	tt.ClickAt(toggle.Bounds.Center())
	if !f.allowInsecureHTTP.Peek() {
		t.Fatal("insecure HTTP switch did not update the provider form")
	}
	toggle, ok = tt.AccessByRole(ui.RoleSwitch, uiT1258)
	if !ok || !toggle.Checked || !tt.HasExactText(uiT1259) {
		t.Fatalf("insecure HTTP warning/state missing: ok=%t toggle=%+v texts=%v", ok, toggle, tt.Texts())
	}

	f.name.Set("LAN Gateway")
	f.baseURL.Set("http://models.example:11434/v1")
	f.model.Set("local-model")
	tt.Frame()
	scrollAssistantSettings(t, tt, 900)
	if err := tt.Click(uiT1057); err != nil {
		t.Fatalf("click save insecure provider: %v", err)
	}
	tt.Frame()
	providers := a.settings().Assistant.Providers
	if len(providers) != 1 || !providers[0].AllowInsecureHTTP ||
		providers[0].BaseURL != "http://models.example:11434/v1" {
		t.Fatalf("persisted provider = %+v", providers)
	}
	saved := providers[0]
	status := a.assistantStatus.Peek()
	if len(status.Providers) != 1 || !status.Providers[0].AllowInsecureHTTP || status.ActiveConfigError != "" {
		t.Fatalf("saved provider status = %+v", status)
	}

	f.allowInsecureHTTP.Set(false)
	a.editAssistantProvider(saved.ID)
	if !f.allowInsecureHTTP.Peek() {
		t.Fatal("editing a saved provider did not restore the insecure HTTP switch")
	}
	a.newAssistantProvider()
	if f.allowInsecureHTTP.Peek() {
		t.Fatal("adding a provider inherited insecure HTTP")
	}
}

func TestAIAssistantDockTypographyUsesConfiguredFamilyAndUINormalizedSizes(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	cfg := a.settings()
	cfg.AppFontFamily = `"Fira Code", sans-serif`
	cfg.AppFontSize = 14
	cfg.FontFamily = "Terminal Only Mono"
	cfg.FontSize = 30
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	a.appFontFamily.Set(cfg.AppFontFamily)
	a.appFontSize.Set(cfg.AppFontSize)

	typography := a.aiDockTypography()
	if typography.family != `"Fira Code", sans-serif` || typography.title != 13 || typography.body != 12 ||
		typography.control != 12 || typography.meta != 11 {
		t.Fatalf("dock typography = %+v", typography)
	}
	options := a.aiMarkdownOptions(typography)
	if options.Theme == nil || options.Theme.Font != typography.family || options.Theme.FontSize != 12 ||
		options.Theme.CodeFont != monoFontFamily || !options.PreserveLineBreaks || options.Reveal == nil ||
		options.Reveal.Unit != markdown.AtOnce || options.Theme.Headings[0].Size != 1.25 {
		t.Fatalf("dock markdown options = %+v", options)
	}
	a.appFontSize.Set(16)
	typography = a.aiDockTypography()
	if typography.title != 15 || typography.body != 14 || typography.meta != 13 {
		t.Fatalf("application font size did not scale dock typography: %+v", typography)
	}
}

func TestAIAssistantRendersMarkdownAndCopiesOriginalSource(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	enableAssistantUI(t, a)
	const source = "## 发布摘要\n\n**已恢复服务**，详情见 [状态页](https://status.example.com)。\n\n- 第一项\n- 第二项\n\n```go\nfmt.Println(\"ok\")\n```"
	state := a.aiContextForPane("h1")
	state.messages.Set([]application.AssistantMessage{{
		Role: application.AssistantRoleAssistant, ProviderID: "p1", ProviderName: "Primary",
		Model: "gpt-test", Content: source,
	}})
	var copied string
	a.copyText = func(text string) { copied = text }
	var toasts []string
	a.showToast = func(text string) { toasts = append(toasts, text) }
	tt := ui.NewTester(func() { a.aiAssistantPanel("h1") }, 380, 760)
	tt.Frame()
	defer tt.Close()

	visible := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"发布摘要", "已恢复服务", "状态页", "第一项", "第二项", "fmt.Println"} {
		if !strings.Contains(visible, want) {
			t.Errorf("rendered Markdown is missing %q: %s", want, visible)
		}
	}
	for _, raw := range []string{"## 发布摘要", "**已恢复服务**", "[状态页](", "```go"} {
		if strings.Contains(visible, raw) {
			t.Errorf("Markdown source marker %q remained visible: %s", raw, visible)
		}
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, uiT1262); !ok {
		t.Fatalf("localized code-block copy button missing: %v", tt.AccessAll())
	}
	if tt.HasExactText("Copy") {
		t.Fatalf("Markdown code block exposed the untranslated built-in copy label: %v", tt.Texts())
	}
	copyButton, ok := tt.AccessByRole(ui.RoleButton, uiT1260)
	if !ok {
		t.Fatalf("assistant reply copy button missing: %v", tt.AccessAll())
	}
	if copyButton.Bounds.X < 250 || copyButton.Bounds.X+copyButton.Bounds.W > 380.01 {
		t.Fatalf("assistant reply copy button is not at the top-right: %+v", copyButton.Bounds)
	}
	tt.ClickAt(copyButton.Bounds.Center())
	if copied != source {
		t.Fatalf("copied Markdown = %q, want original source %q", copied, source)
	}
	if len(toasts) != 1 || toasts[0] != uiT1261 {
		t.Fatalf("copy toast = %v", toasts)
	}
}

func TestAIAssistantStreamingMarkdownRendersAsItArrives(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	enableAssistantUI(t, a)
	state := a.aiContextForPane("h1")
	state.running.Set(true)
	state.streamText.Set("## 实时标题\n\n**已渲染**")
	tt := ui.NewTester(func() { a.aiAssistantPanel("h1") }, 380, 760)
	tt.Frame()
	defer tt.Close()

	visible := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(visible, "实时标题") || !strings.Contains(visible, "已渲染") {
		t.Fatalf("streaming Markdown was not rendered: %s", visible)
	}
	if strings.Contains(visible, "## 实时标题") || strings.Contains(visible, "**已渲染**") {
		t.Fatalf("streaming Markdown exposed source markers: %s", visible)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, uiT1260); ok {
		t.Fatal("incomplete streaming reply exposed the final-reply copy button")
	}
}

func rowTextAccessInfo(t *testing.T, tt *ui.Tester, name string, rowY float32) ui.AccessInfo {
	t.Helper()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleText && info.Name == name && info.Bounds.Y >= rowY-10 && info.Bounds.Y <= rowY+18 {
			return info
		}
	}
	t.Fatalf("missing row text %q at y=%v", name, rowY)
	return ui.AccessInfo{}
}

func TestAIProviderListNoOverlap(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	longName := "Production Primary Provider With A Very Long Name 0123456789"
	longModel := "very-long-model-identifier-for-production-workloads-0123456789"
	enableAssistantUI(t, a,
		uiAssistantProvider("p1", longName, model.AssistantProtocolOpenAIResponses,
			"https://models.example/v1", longModel, true),
		uiAssistantProvider("p2", "Backup Provider", model.AssistantProtocolAnthropic,
			model.DefaultAssistantBaseURLAnthropic, "claude-test", false),
	)
	if err := a.services.Assistant.SetProviderAPIKey("p1", "sk-provider-list-secret"); err != nil {
		t.Fatal(err)
	}
	a.refreshAssistantStatus()
	a.loadSettingsForm()
	a.settingsTab.Set(5)
	tt := ui.NewTesterWith(a.settingsWindowView, 820, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	scrollAssistantSettings(t, tt, 300)

	rowY := textAccessInfo(t, tt, longName).Bounds.Y
	headers := []ui.AccessInfo{
		textAccessInfo(t, tt, uiT103),
		textAccessInfo(t, tt, uiT1060),
		textAccessInfo(t, tt, uiT1090),
		textAccessInfo(t, tt, uiT1091),
		textAccessInfo(t, tt, uiT698),
	}
	row := []ui.AccessInfo{
		rowTextAccessInfo(t, tt, longName, rowY),
		rowTextAccessInfo(t, tt, "openai-responses", rowY),
		rowTextAccessInfo(t, tt, longModel, rowY),
		rowTextAccessInfo(t, tt, uiT1043, rowY),
		rowTextAccessInfo(t, tt, uiT1081, rowY),
	}
	for i := 1; i < len(headers); i++ {
		assertColumnsOrdered(t, headers[i-1].Name, headers[i-1].Bounds, headers[i].Name, headers[i].Bounds)
		assertColumnsOrdered(t, row[i-1].Name, row[i-1].Bounds, row[i].Name, row[i].Bounds)
	}
	for i := range headers {
		if headers[i].Bounds.X+headers[i].Bounds.W > 820.01 || row[i].Bounds.X+row[i].Bounds.W > 820.01 {
			t.Fatalf("provider column %q escapes viewport: header=%+v row=%+v", headers[i].Name, headers[i].Bounds, row[i].Bounds)
		}
		if headers[i].Bounds.X != row[i].Bounds.X || headers[i].Bounds.W != row[i].Bounds.W {
			t.Fatalf("provider header/row misaligned for %q: header=%+v row=%+v", headers[i].Name, headers[i].Bounds, row[i].Bounds)
		}
	}
	editButtons := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == uiT1055 && info.Bounds.Y >= rowY-10 && info.Bounds.Y <= rowY+18 {
			editButtons++
			if info.Bounds.X+info.Bounds.W > 820.01 {
				t.Fatalf("provider edit button escapes viewport: %+v", info.Bounds)
			}
		}
	}
	if editButtons != 1 {
		t.Fatalf("provider row edit button count = %d", editButtons)
	}
}

func TestAIAssistantChatDockStreamingStopResetAndErrors(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	enableAssistantUI(t, a)
	term := fakes.NewTerminal()
	term.Selection = "TOP-SECRET-TERMINAL"
	a.services.Connections.SetTerminal("h1", term)
	a.openAIAssistantForPane("h1")
	state := a.aiContextForPane("h1")

	started := make(chan struct{})
	release := make(chan struct{})
	var firstRequest application.AssistantModelRequest
	h.assistantModel.ChatFunc = func(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
		firstRequest = req
		onText("第一段")
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return application.AssistantModelResponse{}, ctx.Err()
		}
		onText("第二段")
		return application.AssistantModelResponse{Message: application.AssistantMessage{
			Role: application.AssistantRoleAssistant, Content: "第一段第二段",
		}}, nil
	}

	tt := ui.NewTester(func() { a.aiAssistantPanel("h1") }, 380, 760)
	tt.Frame()
	defer tt.Close()
	state.prompt.Set("请总结")
	tt.Frame()
	if err := tt.Click(uiT1092); err != nil {
		t.Fatalf("click send: %v", err)
	}
	waitForApp(t, h, func() bool { return state.running.Peek() && state.streamText.Peek() == "第一段" })
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "第一段") {
		t.Fatalf("streaming delta missing: %v", tt.Texts())
	}
	if firstRequest.ProviderID != "p1" || !firstRequest.Streaming || len(firstRequest.Messages) < 2 {
		t.Fatalf("streaming request = %+v", firstRequest)
	}
	if strings.Contains(firstRequest.Messages[1].Content, "TOP-SECRET-TERMINAL") {
		t.Fatalf("terminal selection was sent without explicit capture: %q", firstRequest.Messages[1].Content)
	}
	selectInfo, ok := tt.AccessNamed(uiT1096)
	if !ok || !selectInfo.Disabled {
		t.Fatalf("provider selector was not disabled while running: %+v ok=%t", selectInfo, ok)
	}
	if err := tt.Click(uiT1093); err != nil {
		t.Fatalf("click stop: %v", err)
	}
	waitForApp(t, h, func() bool { return !state.running.Peek() })
	tt.Frame()
	if state.streamText.Peek() != "" {
		t.Fatalf("stream text survived stop: %q", state.streamText.Peek())
	}
	messages := state.messages.Peek()
	if len(messages) != 2 || messages[1].Role != application.AssistantRoleAssistant ||
		messages[1].Content != "第一段" || !messages[1].IsError {
		t.Fatalf("partial assistant message after stop = %+v", messages)
	}
	if !tt.HasExactText(uiT1100) {
		t.Fatalf("stopped notice missing: %v", tt.Texts())
	}

	if err := tt.Click(uiT1094); err != nil {
		t.Fatalf("click reset: %v", err)
	}
	tt.Frame()
	if len(state.messages.Peek()) != 0 || len(a.services.Assistant.Conversation("h1").Messages) != 0 {
		t.Fatalf("reset did not clear messages: state=%+v service=%+v", state.messages.Peek(), a.services.Assistant.Conversation("h1").Messages)
	}

	// Successful streaming turn keeps full content and clears transient state.
	h.assistantModel.ChatFunc = func(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
		onText("Hello ")
		onText("world")
		return application.AssistantModelResponse{Message: application.AssistantMessage{
			Role: application.AssistantRoleAssistant, Content: "Hello world",
		}}, nil
	}
	state.prompt.Set("say hello")
	tt.Frame()
	if err := tt.Click(uiT1092); err != nil {
		t.Fatalf("click send success: %v", err)
	}
	waitForApp(t, h, func() bool { return !state.running.Peek() && len(state.messages.Peek()) == 2 })
	tt.Frame()
	if !tt.HasExactText("Hello world") || !tt.HasExactText("Primary / gpt-test") {
		t.Fatalf("completed chat missing content/metadata: %v", tt.Texts())
	}
	if state.prompt.Peek() != "" || state.streamText.Peek() != "" || state.status.Peek() != "" || state.errMsg.Peek() != "" {
		t.Fatalf("completed chat left transient state: prompt=%q stream=%q status=%q err=%q",
			state.prompt.Peek(), state.streamText.Peek(), state.status.Peek(), state.errMsg.Peek())
	}

	// Model errors render in the dock without corrupting conversation history.
	h.assistantModel.ChatFunc = func(context.Context, application.AssistantModelRequest, func(string)) (application.AssistantModelResponse, error) {
		return application.AssistantModelResponse{}, &application.ToolCallError{
			Code: ai.ErrCodeModelAuthFailed, Message: "模型服务认证失败",
		}
	}
	state.prompt.Set("fail")
	tt.Frame()
	if err := tt.Click(uiT1092); err != nil {
		t.Fatalf("click send failure: %v", err)
	}
	waitForApp(t, h, func() bool { return !state.running.Peek() && state.errMsg.Peek() != "" })
	tt.Frame()
	if !strings.Contains(state.errMsg.Peek(), "模型服务认证失败") || !tt.HasExactText(uiT1101+"模型服务认证失败") {
		t.Fatalf("model error not displayed: err=%q texts=%v", state.errMsg.Peek(), tt.Texts())
	}

	// Non-streaming provider choice is forwarded to the model adapter.
	if _, err := a.services.Assistant.SaveProvider(uiAssistantProvider(
		"p1", "Primary", model.AssistantProtocolOpenAIChat,
		"https://models.example/v1", "gpt-test", false)); err != nil {
		t.Fatal(err)
	}
	a.refreshAssistantStatus()
	var nonStreamReq application.AssistantModelRequest
	h.assistantModel.ChatFunc = func(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
		nonStreamReq = req
		onText("non-stream reply")
		return application.AssistantModelResponse{Message: application.AssistantMessage{
			Role: application.AssistantRoleAssistant, Content: "non-stream reply",
		}}, nil
	}
	state.prompt.Set("non-stream")
	tt.Frame()
	if err := tt.Click(uiT1092); err != nil {
		t.Fatalf("click send non-stream: %v", err)
	}
	waitForApp(t, h, func() bool {
		return !state.running.Peek() && strings.Contains(strings.Join(tt.Texts(), "\n"), "non-stream reply")
	})
	if nonStreamReq.Streaming {
		t.Fatalf("non-streaming choice was not forwarded: %+v", nonStreamReq)
	}
}

func TestAIAssistantDockToolCallsAndQuickProviderSwitch(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	enableAssistantUI(t, a,
		uiAssistantProvider("p1", "Primary", model.AssistantProtocolOpenAIChat,
			"https://models.example/v1", "gpt-test", true),
		uiAssistantProvider("p2", "Anthropic Backup", model.AssistantProtocolAnthropic,
			model.DefaultAssistantBaseURLAnthropic, "claude-test", true),
	)
	cfg := a.settings()
	cfg.AI.PolicyMode = model.AIPolicyYOLO
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
	a.aiStatus.Set(a.services.AI.Status())
	a.openAIAssistantForPane("h1")
	state := a.aiContextForPane("h1")
	tt := ui.NewTester(func() { a.aiAssistantPanel("h1") }, 380, 760)
	tt.Frame()
	defer tt.Close()

	status := a.assistantStatus.Peek()
	_, byOption := assistantProviderOptions(status.Providers)
	secondOption := ""
	for option, id := range byOption {
		if id == "p2" {
			secondOption = option
		}
	}
	trigger, ok := tt.AccessByRole(ui.RolePopUpButton, uiT1096)
	if !ok {
		t.Fatal("dock provider selector missing")
	}
	tt.ClickAt(trigger.Bounds.Center())
	tt.Frame()
	if err := tt.Click(secondOption); err != nil {
		t.Fatalf("choose dock provider: %v", err)
	}
	tt.Frame()
	if a.assistantStatus.Peek().ActiveProviderID != "p2" || state.notice.Peek() != uiT1107 {
		t.Fatalf("dock provider switch = active:%q notice:%q", a.assistantStatus.Peek().ActiveProviderID, state.notice.Peek())
	}

	calls := 0
	h.assistantModel.ChatFunc = func(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
		calls++
		if req.ProviderID != "p2" || req.Protocol != model.AssistantProtocolAnthropic {
			t.Errorf("model request provider = %s/%s", req.ProviderID, req.Protocol)
		}
		if calls == 1 {
			return application.AssistantModelResponse{Message: application.AssistantMessage{
				Role: application.AssistantRoleAssistant,
				ToolCalls: []application.AssistantToolCall{{
					ID: "call_ui_1", Name: ai.ToolListHosts, Arguments: `{"limit":10}`,
				}},
			}}, nil
		}
		onText("共 1 台主机")
		return application.AssistantModelResponse{Message: application.AssistantMessage{
			Role: application.AssistantRoleAssistant, Content: "共 1 台主机",
		}}, nil
	}
	state.prompt.Set("列出主机")
	tt.Frame()
	if err := tt.Click(uiT1092); err != nil {
		t.Fatalf("click send tool turn: %v", err)
	}
	waitForApp(t, h, func() bool { return !state.running.Peek() && calls == 2 && len(state.messages.Peek()) == 4 })
	tt.Frame()
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"工具调用：list_hosts", uiT1007, "共 1 台主机", `"ok":true`} {
		if !strings.Contains(texts, want) {
			t.Errorf("tool chat missing %q: %s", want, texts)
		}
	}

	// A running turn blocks provider switching in the dock.
	started := make(chan struct{})
	h.assistantModel.ChatFunc = func(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
		close(started)
		<-ctx.Done()
		return application.AssistantModelResponse{}, ctx.Err()
	}
	state.prompt.Set("block")
	tt.Frame()
	if err := tt.Click(uiT1092); err != nil {
		t.Fatalf("click send blocking: %v", err)
	}
	waitForApp(t, h, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	})
	info, ok := tt.AccessNamed(uiT1096)
	if !ok || !info.Disabled {
		t.Fatalf("provider selector not disabled during running turn: %+v ok=%t", info, ok)
	}
	a.selectAssistantProviderFromDock(secondOption, state)
	if a.assistantStatus.Peek().ActiveProviderID != "p2" || state.notice.Peek() != uiT1106 {
		t.Fatalf("running provider switch guard failed: active=%q notice=%q", a.assistantStatus.Peek().ActiveProviderID, state.notice.Peek())
	}
	a.services.Assistant.CancelConversation("h1")
	waitForApp(t, h, func() bool { return !state.running.Peek() })
}

func TestAIAssistantChatLayoutAtNarrowWidth(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	enableAssistantUI(t, a)
	state := a.aiContextForPane("h1")
	long := strings.Repeat("LONG_UNBROKEN_TOKEN_", 60)
	state.messages.Set([]application.AssistantMessage{
		{Role: application.AssistantRoleUser, Content: long},
		{Role: application.AssistantRoleAssistant, ProviderID: "p1", ProviderName: "Primary", Model: "gpt-test",
			ToolCalls: []application.AssistantToolCall{{ID: "call_1", Name: "list_hosts", Arguments: `{"limit":10}`}}},
		{Role: application.AssistantRoleTool, Name: "list_hosts", ToolCallID: "call_1", Content: strings.Repeat(`{"host":"production-0123456789"}`, 80)},
		{Role: application.AssistantRoleAssistant, ProviderID: "p1", ProviderName: "Primary", Model: "gpt-test", Content: "已读取主机列表"},
	})
	tt := ui.NewTester(func() { a.aiAssistantPanel("h1") }, 360, 700)
	tt.Frame()
	defer tt.Close()

	for _, name := range []string{uiT973, uiT1096, uiT1095, uiT1092, uiT1093, uiT1094, uiT1260} {
		info, ok := tt.AccessNamed(name)
		if !ok {
			t.Errorf("dock is missing accessible control %q", name)
			continue
		}
		if info.Bounds.X+info.Bounds.W > 360.01 {
			t.Errorf("dock control %q escapes 360px viewport: %+v", name, info.Bounds)
		}
	}
	foundLong := false
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleText {
			continue
		}
		if strings.Contains(info.Name, "LONG_UNBROKEN_TOKEN_") {
			foundLong = true
		}
		if info.Bounds.X+info.Bounds.W > 360.01 {
			t.Errorf("dock text %q escapes 360px viewport: %+v", info.Name, info.Bounds)
		}
	}
	if !foundLong {
		t.Fatal("long chat message was not rendered")
	}
}

func TestAIAssistantSettingsPageSharedPolicySummary(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	enableAssistantUI(t, a)
	saveAIUI(t, a, func(cfg *model.AISettings) {
		cfg.PolicyMode = model.AIPolicyYOLO
		cfg.ApprovalTimeoutSecs = 75
		cfg.AuditEnabled = false
	})
	a.loadSettingsForm()
	a.settingsTab.Set(5)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	want := "当前策略：YOLO · 审批超时：75 秒 · 审计：关闭"
	if !tt.HasExactText(want) {
		t.Fatalf("shared policy summary missing %q: %v", want, tt.Texts())
	}
}

func TestAIAssistantChatKeyboardSend(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	enableAssistantUI(t, a)
	a.openAIAssistantForPane("h1")
	state := a.aiContextForPane("h1")
	var got application.AssistantModelRequest
	h.assistantModel.ChatFunc = func(ctx context.Context, req application.AssistantModelRequest, onText func(string)) (application.AssistantModelResponse, error) {
		got = req
		onText("keyboard ok")
		return application.AssistantModelResponse{Message: application.AssistantMessage{
			Role: application.AssistantRoleAssistant, Content: "keyboard ok",
		}}, nil
	}
	tt := ui.NewTester(func() { a.aiAssistantPanel("h1") }, 380, 760)
	tt.Frame()
	defer tt.Close()
	if err := tt.Focus(uiT1095); err != nil {
		t.Fatalf("focus chat input: %v", err)
	}
	tt.Type("keyboard prompt")
	tt.Frame()
	if state.prompt.Peek() != "keyboard prompt" {
		t.Fatalf("typed chat prompt = %q", state.prompt.Peek())
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	waitForApp(t, h, func() bool { return !state.running.Peek() && len(state.messages.Peek()) == 2 })
	tt.Frame()
	userPrompt := ""
	if len(got.Messages) > 0 {
		userPrompt = got.Messages[len(got.Messages)-1].Content
	}
	if !strings.Contains(userPrompt, "keyboard prompt") || !tt.HasExactText("keyboard ok") {
		t.Fatalf("keyboard send request=%+v texts=%v", got, tt.Texts())
	}
	if state.prompt.Peek() != "" {
		t.Fatalf("chat prompt was not cleared after keyboard send: %q", state.prompt.Peek())
	}
}

func TestAIAssistantTogglePersistsAndClosesDocks(t *testing.T) {
	a, _ := uiAppHarnessFixture(t)
	enableAssistantUI(t, a)
	a.openAIAssistantForPane("h1")
	if !a.aiDockOpen["h1"] {
		t.Fatal("assistant dock did not open")
	}
	a.loadSettingsForm()
	a.assistantForm.enabled.Set(false)
	saveSettingsInTest(t, a)
	if got := a.settings().Assistant.BuiltinAssistantEnabled; got {
		t.Fatal("assistant disable was not persisted")
	}
	if a.aiDockOpen["h1"] {
		t.Fatal("disabling assistant left the dock open")
	}
	if a.aiAssistantEnabled() {
		t.Fatal("assistant enabled state was not refreshed")
	}

	// Re-enable and persist through the form.
	a.loadSettingsForm()
	a.assistantForm.enabled.Set(true)
	saveSettingsInTest(t, a)
	if got := a.settings().Assistant.BuiltinAssistantEnabled; !got {
		t.Fatal("assistant enable was not persisted")
	}
	if !a.aiAssistantEnabled() {
		t.Fatal("assistant enable state was not refreshed")
	}
}

func TestAIAssistantPaneCleanupOnTabClose(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	enableAssistantUI(t, a)
	a.openAIAssistantForPane("h1")
	state := a.aiContextForPane("h1")
	h.assistantModel.ChatFunc = func(context.Context, application.AssistantModelRequest, func(string)) (application.AssistantModelResponse, error) {
		return application.AssistantModelResponse{Message: application.AssistantMessage{
			Role: application.AssistantRoleAssistant, Content: "temporary chat",
		}}, nil
	}
	state.prompt.Set("hello")
	a.sendAIAssistantMessage("h1", state)
	waitForApp(t, h, func() bool { return !state.running.Peek() && len(state.messages.Peek()) == 2 })
	if len(a.services.Assistant.Conversation("h1").Messages) != 2 {
		t.Fatalf("service conversation not populated: %+v", a.services.Assistant.Conversation("h1"))
	}
	a.closeTabByKey("h1")
	if a.aiDockOpen["h1"] {
		t.Fatal("closing tab left assistant dock open")
	}
	if a.aiDocks["h1"] != nil {
		t.Fatal("closing tab left assistant dock state")
	}
	if msgs := a.services.Assistant.Conversation("h1").Messages; len(msgs) != 0 {
		t.Fatalf("closing tab left conversation messages: %+v", msgs)
	}
}
