package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

type appTestMCPRuntime struct {
	mu       sync.Mutex
	running  bool
	endpoint string
	lastErr  string
	ipcReady bool
	startErr error
}

func (r *appTestMCPRuntime) Start(_ context.Context, cfg application.MCPServerConfig) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.startErr != nil {
		r.running = false
		r.lastErr = r.startErr.Error()
		r.ipcReady = false
		return "", r.startErr
	}
	r.running = true
	r.endpoint = model.AIEndpointURL(cfg.Host, cfg.Port)
	r.lastErr = ""
	r.ipcReady = cfg.IPCConfigPath != ""
	return r.endpoint, nil
}

func (r *appTestMCPRuntime) Stop(context.Context) error {
	r.mu.Lock()
	r.running = false
	r.endpoint = ""
	r.ipcReady = false
	r.mu.Unlock()
	return nil
}

func (r *appTestMCPRuntime) Status() application.MCPServerStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return application.MCPServerStatus{
		Running: r.running, Endpoint: r.endpoint, Error: r.lastErr, IPCReady: r.ipcReady,
	}
}

func (r *appTestMCPRuntime) SetStartError(err error) {
	r.mu.Lock()
	r.startErr = err
	r.mu.Unlock()
}

func newAIUIApp(t *testing.T) (*app, *appTestMCPRuntime) {
	t.Helper()
	a := uiAppFixture(t)
	runtime := &appTestMCPRuntime{}
	a.services.AI.SetMCPServerRuntime(runtime)
	return a, runtime
}

func saveAIUI(t *testing.T, a *app, mutate func(*model.AISettings)) {
	t.Helper()
	cfg := a.settings()
	if mutate != nil {
		mutate(&cfg.AI)
	}
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
}

func saveAssistantUI(t *testing.T, a *app, mutate func(*model.AssistantSettings)) {
	t.Helper()
	cfg := a.settings()
	if mutate != nil {
		mutate(&cfg.Assistant)
	}
	if err := a.services.Settings.Save(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestAISettingsPageLayoutAndAccessibility(t *testing.T) {
	a, _ := newAIUIApp(t)
	a.loadSettingsForm()
	a.settingsTab.Set(4)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()

	security := accessInfo(t, tt, uiT447)
	mcpNav := accessInfo(t, tt, uiT1036)
	assistantNav := accessInfo(t, tt, uiT1037)
	dataNav := accessInfo(t, tt, uiT448)
	if !(security.Bounds.Y < mcpNav.Bounds.Y && mcpNav.Bounds.Y < assistantNav.Bounds.Y && assistantNav.Bounds.Y < dataNav.Bounds.Y) {
		t.Fatalf("MCP/AI nav order is wrong: security=%+v mcp=%+v ai=%+v data=%+v", security.Bounds, mcpNav.Bounds, assistantNav.Bounds, dataNav.Bounds)
	}
	if security.Bounds.X != mcpNav.Bounds.X || mcpNav.Bounds.X != assistantNav.Bounds.X || assistantNav.Bounds.X != dataNav.Bounds.X {
		t.Fatalf("MCP/AI nav is not in the same navigation column: security=%+v mcp=%+v ai=%+v data=%+v", security.Bounds, mcpNav.Bounds, assistantNav.Bounds, dataNav.Bounds)
	}

	for _, text := range []string{uiT1038, uiT870, uiT882, uiT894, uiT905, uiT912} {
		if !tt.HasExactText(text) {
			t.Errorf("MCP settings page is missing section/header %q", text)
		}
	}
	for _, label := range []string{uiT871, uiT875, uiT877, uiT883, uiT895, uiT898, uiT906, uiT907} {
		if _, ok := tt.AccessNamed(label); !ok {
			t.Errorf("MCP settings control %q has no accessible label", label)
		}
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.TrimSpace(info.Name) == "" {
			t.Errorf("MCP settings page has an unnamed button at %+v", info.Bounds)
		}
	}
	if tt.HasExactText(uiT1048) {
		t.Fatal("MCP settings page still embeds the built-in assistant switch")
	}

	if err := tt.Click(uiT1037); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsTab.Peek() != 5 {
		t.Fatalf("assistant settings tab = %d, want 5", a.settingsTab.Peek())
	}
	for _, text := range []string{uiT1045, uiT1047, uiT1040, uiT1050, uiT1089} {
		if !tt.HasExactText(text) {
			t.Errorf("assistant settings page is missing section/header %q", text)
		}
	}
	for _, label := range []string{uiT1048, uiT1059, uiT1060, uiT1061, uiT1062, uiT1063, uiT1064, uiT1065, uiT1066} {
		if _, ok := tt.AccessNamed(label); !ok {
			t.Errorf("assistant settings control %q has no accessible label", label)
		}
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.TrimSpace(info.Name) == "" {
			t.Errorf("assistant settings page has an unnamed button at %+v", info.Bounds)
		}
	}

	// The MCP service must not add a top-level navigation entry. The built-in
	// assistant entry is session-scoped and remains hidden until enabled.
	mainTT := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	mainTT.Frame()
	defer mainTT.Close()
	if _, ok := mainTT.Find(uiT1038); ok {
		t.Fatal("MCP service entry was added to the main window")
	}
	if _, ok := mainTT.Find(uiT974); ok {
		t.Fatal("AI assistant entry is visible while the built-in assistant is disabled")
	}
}

func TestAIServerStatusView(t *testing.T) {
	a, runtime := newAIUIApp(t)
	saveAIUI(t, a, func(cfg *model.AISettings) {
		cfg.Enabled = true
		cfg.Port = 8765
		cfg.AuthMode = model.AIAuthBearer
		cfg.PolicyMode = model.AIPolicyApproval
	})
	a.loadSettingsForm()
	a.settingsTab.Set(4)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	if !tt.HasExactText(uiT921) || !tt.HasExactText("http://127.0.0.1:8765/mcp") {
		t.Fatalf("running status is missing: %v", tt.Texts())
	}

	saveAIUI(t, a, func(cfg *model.AISettings) { cfg.Enabled = false })
	tt.Frame()
	if tt.HasExactText(uiT921) || !tt.HasExactText(uiT920) {
		t.Fatalf("disabled status still renders as running: %v", tt.Texts())
	}

	runtime.SetStartError(errors.New("listen tcp 127.0.0.1:8765: bind: address already in use"))
	saveAIUI(t, a, func(cfg *model.AISettings) { cfg.Enabled = true })
	tt.Frame()
	if tt.HasExactText(uiT921) || !tt.HasExactText(uiT922) {
		t.Fatalf("port conflict is not shown as error: %v", tt.Texts())
	}
	foundError := false
	for _, text := range tt.Texts() {
		if strings.Contains(text, "address already in use") {
			foundError = true
			break
		}
	}
	if !foundError {
		t.Fatalf("port conflict detail missing from AI settings page: %v", tt.Texts())
	}
}

func seedAILongAudit(t *testing.T, a *app) model.AIAuditRecord {
	t.Helper()
	record := model.AIAuditRecord{
		ID: "aud-layout-long", At: time.Date(2026, 12, 18, 10, 20, 30, 0, time.Local),
		Client: "bearer:extremely-long-client-fingerprint-0123456789abcdef",
		Tool:   "run_remote_command_with_an_extremely_long_tool_name",
		Risk:   string(ai.RiskL2), TargetType: "host", TargetID: "production-web-server-with-a-very-long-id-0123456789",
		ArgumentsSummary: `{"command":"systemctl restart very-long-production-service-name-with-many-words"}`,
		Status:           model.AuditStatusSuccess, DurationMS: 1234,
	}
	if err := a.services.AI.Audit().Put(record, model.DefaultAIAuditRetentionDays); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestAIAuditListLayout(t *testing.T) {
	a, _ := newAIUIApp(t)
	record := seedAILongAudit(t, a)
	a.loadSettingsForm()
	a.settingsTab.Set(4)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	scrollToAIAudit(t, tt)

	headers := []ui.AccessInfo{
		textAccessInfo(t, tt, uiT1006), textAccessInfo(t, tt, uiT1011), textAccessInfo(t, tt, uiT1007),
		textAccessInfo(t, tt, uiT1010), textAccessInfo(t, tt, uiT1008), textAccessInfo(t, tt, uiT1009),
	}
	target := record.TargetType + ":" + record.TargetID + " " + record.ArgumentsSummary
	row := []ui.AccessInfo{
		textAccessInfo(t, tt, "10:20:30"), textAccessInfo(t, tt, record.Client),
		textAccessInfo(t, tt, record.Tool), textAccessInfo(t, tt, target),
		textAccessInfo(t, tt, uiT1013), textAccessInfo(t, tt, "1234ms"),
	}
	for i := 1; i < len(headers); i++ {
		assertColumnsOrdered(t, headers[i-1].Name, headers[i-1].Bounds, headers[i].Name, headers[i].Bounds)
		assertColumnsOrdered(t, row[i-1].Name, row[i-1].Bounds, row[i].Name, row[i].Bounds)
	}
	for i := range headers {
		if headers[i].Bounds.X+headers[i].Bounds.W > 980.01 || row[i].Bounds.X+row[i].Bounds.W > 980.01 {
			t.Fatalf("audit column %q escapes the settings viewport: header=%+v row=%+v", headers[i].Name, headers[i].Bounds, row[i].Bounds)
		}
		if headers[i].Bounds.X != row[i].Bounds.X || headers[i].Bounds.W != row[i].Bounds.W {
			t.Fatalf("audit header and row are misaligned for %q: header=%+v row=%+v", headers[i].Name, headers[i].Bounds, row[i].Bounds)
		}
	}
}

func TestAIListLayoutNoOverlap(t *testing.T) {
	a, _ := newAIUIApp(t)
	record := seedAILongAudit(t, a)
	saveAIUI(t, a, func(cfg *model.AISettings) { cfg.Enabled = true })
	a.loadSettingsForm()
	a.settingsTab.Set(4)
	tt := ui.NewTesterWith(a.settingsWindowView, 820, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	scrollToAIAudit(t, tt)

	target := record.TargetType + ":" + record.TargetID + " " + record.ArgumentsSummary
	cells := []ui.AccessInfo{
		textAccessInfo(t, tt, uiT1006), textAccessInfo(t, tt, uiT1011), textAccessInfo(t, tt, uiT1007),
		textAccessInfo(t, tt, uiT1010), textAccessInfo(t, tt, uiT1008), textAccessInfo(t, tt, uiT1009),
		textAccessInfo(t, tt, target),
	}
	for i := 1; i < len(cells)-1; i++ {
		assertColumnsOrdered(t, cells[i-1].Name, cells[i-1].Bounds, cells[i].Name, cells[i].Bounds)
	}
	for _, cell := range cells {
		if cell.Bounds.X+cell.Bounds.W > 820.01 {
			t.Fatalf("AI list cell %q overflows the 820px viewport: %+v", cell.Name, cell.Bounds)
		}
	}
	for _, label := range []string{uiT871, uiT875, uiT877, uiT883, uiT895, uiT898, uiT906, uiT907} {
		if _, ok := tt.AccessNamed(label); !ok {
			t.Errorf("control %q lost its accessible label at compact width", label)
		}
	}
}

func scrollToAIAudit(t *testing.T, tt *ui.Tester) {
	t.Helper()
	scroll, ok := tt.AccessByRole(ui.RoleScroll, "")
	if !ok {
		t.Fatal("settings page has no scroll container")
	}
	tt.Scroll(scroll.Bounds.Center(), 0, 900)
}

func TestCopyMCPClientConfigDoesNotLogToken(t *testing.T) {
	a, _ := newAIUIApp(t)
	saveAIUI(t, a, func(cfg *model.AISettings) {
		cfg.Enabled = true
		cfg.Port = 8765
		cfg.AuthMode = model.AIAuthBearer
	})
	token, err := a.services.AI.EnsureToken()
	if err != nil {
		t.Fatal(err)
	}
	var copied string
	a.copyText = func(text string) { copied = text }

	var logs bytes.Buffer
	previousWriter := log.Writer()
	previousFlags := log.Flags()
	log.SetOutput(&logs)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(previousWriter)
		log.SetFlags(previousFlags)
	}()

	a.loadSettingsForm()
	a.settingsTab.Set(4)
	tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
	tt.Frame()
	defer tt.Close()
	if err := tt.Click(uiT880); err != nil {
		t.Fatalf("click copy client config: %v", err)
	}
	if !strings.Contains(copied, "http://127.0.0.1:8765/mcp") || !strings.Contains(copied, "Bearer "+token) {
		t.Fatalf("clipboard client config = %q", copied)
	}

	settingsJSON, _ := json.Marshal(a.services.AI.CurrentConfig())
	if bytes.Contains(settingsJSON, []byte(token)) {
		t.Fatalf("settings JSON leaked token: %s", settingsJSON)
	}
	records, err := a.services.AI.AuditRecords(200)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		raw, _ := json.Marshal(record)
		if bytes.Contains(raw, []byte(token)) {
			t.Fatalf("audit record leaked token: %s", raw)
		}
	}
	if strings.Contains(logs.String(), token) {
		t.Fatalf("client config copy leaked token to log: %s", logs.String())
	}
}

func TestAIHighRiskConfirmations(t *testing.T) {
	cases := []struct {
		name    string
		auth    string
		policy  string
		kind    string
		title   string
		message string
		banner  string
	}{
		{"anonymous", model.AIAuthAnonymous, model.AIPolicyApproval, "anonymous", uiT929, uiT930, uiT930},
		{"yolo", model.AIAuthBearer, model.AIPolicyYOLO, "yolo", uiT931, uiT932, uiT902},
		{"anonymous-yolo", model.AIAuthAnonymous, model.AIPolicyYOLO, "anonymous_yolo", uiT933, uiT934, uiT903},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := newAIUIApp(t)
			a.loadSettingsForm()
			a.aiForm.auth.Set(aiAuthLabel(tc.auth))
			a.aiForm.policy.Set(aiPolicyLabel(tc.policy))
			if tc.policy == model.AIPolicyYOLO {
				a.aiForm.approvalTimeout.Set("45")
			}
			a.saveSettingsForm()
			if !a.aiConfirmOpen.Peek() || a.aiConfirmKind != tc.kind {
				t.Fatalf("confirmation not opened: open=%t kind=%q", a.aiConfirmOpen.Peek(), a.aiConfirmKind)
			}
			tt := ui.NewTesterWith(a.settingsWindowView, 980, 720, ui.TesterOptions{Dark: false})
			tt.Frame()
			defer tt.Close()
			if !tt.HasExactText(tc.title) || !tt.HasExactText(tc.message) {
				t.Fatalf("confirmation dialog text missing: %v", tt.Texts())
			}
			if err := tt.Click(uiT936); err != nil {
				t.Fatalf("click keep-original: %v", err)
			}
			tt.Frame()
			if a.aiConfirmOpen.Peek() {
				t.Fatal("confirmation dialog stayed open after cancel")
			}
			if a.aiForm.auth.Peek() != aiAuthLabel(model.AIAuthBearer) || a.aiForm.policy.Peek() != aiPolicyLabel(model.AIPolicyApproval) {
				t.Fatalf("cancel did not restore form: auth=%q policy=%q", a.aiForm.auth.Peek(), a.aiForm.policy.Peek())
			}
			if got := a.settings().AI; got != model.DefaultAISettings() {
				t.Fatalf("cancel changed persisted AI settings: %+v", got)
			}
			assertAIConfirmAudit(t, a, tc.kind, "cancelled")

			a.aiForm.auth.Set(aiAuthLabel(tc.auth))
			a.aiForm.policy.Set(aiPolicyLabel(tc.policy))
			if tc.policy == model.AIPolicyYOLO {
				a.aiForm.approvalTimeout.Set("45")
			}
			a.saveSettingsForm()
			tt.Frame()
			if !tt.HasExactText(tc.title) {
				t.Fatalf("second confirmation dialog missing: %v", tt.Texts())
			}
			if err := tt.Click(uiT935); err != nil {
				t.Fatalf("click confirm: %v", err)
			}
			tt.Frame()
			got := a.settings().AI
			if got.AuthMode != tc.auth || got.PolicyMode != tc.policy {
				t.Fatalf("confirmed settings = %+v, want auth=%s policy=%s", got, tc.auth, tc.policy)
			}
			if tc.policy == model.AIPolicyYOLO && got.ApprovalTimeoutSecs != 45 {
				t.Fatalf("approval timeout did not persist: %+v", got)
			}
			assertAIConfirmAudit(t, a, tc.kind, "confirmed")

			a.loadSettingsForm()
			a.settingsTab.Set(4)
			tt.Frame()
			if !tt.HasExactText(tc.banner) {
				t.Fatalf("persistent risk banner %q missing after confirm: %v", tc.banner, tt.Texts())
			}
		})
	}
}

func assertAIConfirmAudit(t *testing.T, a *app, kind, result string) {
	t.Helper()
	records, err := a.services.AI.AuditRecords(200)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if record.Tool == "settings.ai.confirm" &&
			strings.Contains(record.ArgumentsSummary, "kind="+kind) &&
			strings.Contains(record.ArgumentsSummary, "result="+result) {
			return
		}
	}
	t.Fatalf("confirmation audit kind=%s result=%s missing: %+v", kind, result, records)
}

func TestGlobalAIApprovalDialog(t *testing.T) {
	a, h := uiAppHarnessFixture(t)
	a.services.AI.SetMCPServerRuntime(&appTestMCPRuntime{})
	a.services.AI.SetUIAvailable(true)
	now := time.Now()
	request := application.PendingApproval{
		ID: "apr_ui", RequestID: "req_ui", Client: "bearer:ui-client", AuthMode: model.AIAuthBearer,
		Tool: ai.ToolRunRemoteCommand, Risk: ai.RiskL2, TargetType: "host", TargetID: "h1",
		Arguments: "{\n  \"host_id\": \"h1\",\n  \"command\": \"systemctl restart very-long-production-service\"\n}",
		CreatedAt: now, Deadline: now.Add(45 * time.Second),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	decisionCh := make(chan ai.ApprovalDecision, 1)
	errCh := make(chan error, 1)
	go func() {
		decision, err := a.services.AI.Approval().Request(ctx, request, time.Minute)
		decisionCh <- decision
		errCh <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(a.aiPending.Peek()) == 0 {
		h.main.pump()
		if time.Now().After(deadline) {
			t.Fatal("approval did not reach the UI queue")
		}
		time.Sleep(time.Millisecond)
	}

	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		uiT950, "apr_ui", "req_ui", "bearer:ui-client", ai.ToolRunRemoteCommand,
		string(ai.RiskL2), "host:h1", "systemctl restart very-long-production-service",
		"超时倒计时：", uiT209, uiT959, uiT960,
	} {
		if !strings.Contains(texts, want) {
			t.Errorf("global approval dialog is missing %q: %s", want, texts)
		}
	}
	if err := tt.Click(uiT959); err != nil {
		t.Fatalf("click allow once: %v", err)
	}
	select {
	case decision := <-decisionCh:
		if decision != ai.ApprovalAllowOnce {
			t.Fatalf("approval decision = %q, want allow_once", decision)
		}
		if err := <-errCh; err != nil {
			t.Fatalf("approval request error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("approval decision was not delivered")
	}
	if len(a.aiPending.Peek()) != 0 {
		t.Fatalf("pending approvals left after resolve: %+v", a.aiPending.Peek())
	}
	tt.Frame()
	if _, ok := tt.Find(uiT950); ok {
		t.Fatal("approval dialog remained visible after resolution")
	}
}

func TestAIAssistantToolbarAndDock(t *testing.T) {
	a, _ := newAIUIApp(t)
	saveAssistantUI(t, a, func(cfg *model.AssistantSettings) {
		cfg.BuiltinAssistantEnabled = true
	})
	saveAIUI(t, a, func(cfg *model.AISettings) { cfg.Enabled = false })
	a.aiStatus.Set(a.services.AI.Status())
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1"}})
	a.tabIdx.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	files := accessInfo(t, tt, uiT221)
	tunnel := accessInfo(t, tt, uiT307)
	assistant := accessInfo(t, tt, uiT974)
	if !(files.Bounds.X < tunnel.Bounds.X && tunnel.Bounds.X < assistant.Bounds.X) {
		t.Fatalf("AI toolbar entry is not after files/tunnel: files=%+v tunnel=%+v ai=%+v",
			files.Bounds, tunnel.Bounds, assistant.Bounds)
	}
	if err := tt.Click(uiT974); err != nil {
		t.Fatalf("click AI toolbar entry: %v", err)
	}
	if !a.aiDockOpen["h1"] || a.sessionDockMode["h1"] != "ai" {
		t.Fatalf("AI dock state = open:%t mode:%q", a.aiDockOpen["h1"], a.sessionDockMode["h1"])
	}
	tt.Frame()
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{uiT973, uiT995, "web-1", fmt.Sprintf(uiT997, "web-1"), uiT1001} {
		if !strings.Contains(texts, want) {
			t.Errorf("AI dock missing %q: %s", want, texts)
		}
	}
	if _, ok := tt.AccessNamed(uiT978); !ok {
		t.Error("AI target host selector has no accessible label")
	}
	a.aiStatus.Set(application.AIStatus{
		State: "stopped", AuthMode: model.AIAuthAnonymous, PolicyMode: model.AIPolicyYOLO,
		BuiltinAssistantEnabled: true,
	})
	tt.Frame()
	if !tt.HasExactText(uiT903) {
		t.Fatalf("AI dock did not persistently show anonymous+YOLO risk banner: %v", tt.Texts())
	}
	if err := tt.Click(uiT974); err != nil {
		t.Fatalf("close AI dock: %v", err)
	}
	if a.aiDockOpen["h1"] || a.sessionDockMode["h1"] == "ai" {
		t.Fatalf("AI dock did not close: open=%t mode=%q", a.aiDockOpen["h1"], a.sessionDockMode["h1"])
	}
}

func TestAIAssistantDockHeaderCloseButton(t *testing.T) {
	a, _ := newAIUIApp(t)
	saveAssistantUI(t, a, func(cfg *model.AssistantSettings) {
		cfg.BuiltinAssistantEnabled = true
	})
	saveAIUI(t, a, func(cfg *model.AISettings) { cfg.Enabled = false })
	a.aiStatus.Set(a.services.AI.Status())
	a.tabs.Set([]tabItem{{key: "h1", title: "web-1"}})
	a.tabIdx.Set(0)
	tt := ui.NewTester(func() { a.view(nil) }, 1280, 800)
	tt.Frame()
	defer tt.Close()

	if err := tt.Click(uiT974); err != nil {
		t.Fatalf("open AI dock: %v", err)
	}
	tt.Frame()
	if !a.aiDockOpen["h1"] || a.sessionDockMode["h1"] != "ai" {
		t.Fatalf("AI dock state = open:%t mode:%q", a.aiDockOpen["h1"], a.sessionDockMode["h1"])
	}
	closeInfo := accessInfo(t, tt, uiT1274)
	if closeInfo.Role != ui.RoleButton {
		t.Fatalf("dock close control role = %v", closeInfo.Role)
	}
	if err := tt.Click(uiT1274); err != nil {
		t.Fatalf("click dock close button: %v", err)
	}
	tt.Frame()
	if a.aiDockOpen["h1"] || a.sessionDockMode["h1"] == "ai" {
		t.Fatalf("AI dock did not close via header button: open=%t mode=%q", a.aiDockOpen["h1"], a.sessionDockMode["h1"])
	}
}

func TestAIAssistantContextAndPrivacy(t *testing.T) {
	a, _ := newAIUIApp(t)
	state := a.aiContextForPane("h1")
	if state.selection.Peek() != "" || len(state.history.Peek()) != 0 {
		t.Fatal("terminal content was attached before explicit user action")
	}

	otherPane := fakes.NewTerminal()
	otherPane.Selection = "other-pane-secret"
	a.services.Connections.SetTerminal("h1", nil)
	a.services.Connections.SetTerminal("h2", otherPane)
	a.tabIdx.Set(1)
	a.captureAIAssistantSelection("h1", state)
	if state.selection.Peek() != "" || otherPane.SelectionCalls != 0 {
		t.Fatalf("capture leaked selection across panes: state=%q calls=%d", state.selection.Peek(), otherPane.SelectionCalls)
	}

	term := fakes.NewTerminal()
	term.Selection = "explicit-selection-payload"
	a.services.Connections.SetTerminal("h1", term)
	a.tabIdx.Set(0)
	a.captureAIAssistantSelection("h1", state)
	if state.selection.Peek() != term.Selection || term.SelectionCalls != 1 {
		t.Fatalf("explicit capture = %q calls=%d", state.selection.Peek(), term.SelectionCalls)
	}

	if _, err := a.services.History.Append(model.HistoryEntry{
		HostID: "h1", Command: "systemctl status nginx", Source: "user",
	}, true); err != nil {
		t.Fatal(err)
	}
	state.targetID = "h1"
	state.targetOption.Set(aiHostOption(model.Host{ID: "h1", Name: "web-1"}))
	a.referenceAIAssistantHistory(state)
	if history := state.history.Peek(); len(history) != 1 || history[0] != "systemctl status nginx" {
		t.Fatalf("referenced history = %+v", history)
	}
	state.prompt.Set("summarize this")
	a.paneTitles["h1"] = "pane-1"
	document, ok := a.aiContextDocument("h1", tabItem{}, state)
	if !ok {
		t.Fatal("context document could not be encoded")
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(document), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["explicit_context_only"] != true {
		t.Fatalf("explicit_context_only = %#v", decoded["explicit_context_only"])
	}
	session, _ := decoded["session"].(map[string]any)
	explicit, _ := decoded["explicit_context"].(map[string]any)
	if session["tab"] != "web-1" || session["pane"] != "pane-1" || session["target_host_id"] != "h1" ||
		session["target_host_name"] != "web-1" {
		t.Fatalf("session context = %#v", session)
	}
	if explicit["terminal_selection"] != term.Selection || explicit["user_prompt"] != "summarize this" {
		t.Fatalf("explicit context = %#v", explicit)
	}
	commands, _ := explicit["recent_commands"].([]any)
	if len(commands) != 1 || commands[0] != "systemctl status nginx" {
		t.Fatalf("recent commands = %#v", commands)
	}
	if strings.Contains(document, "other-pane-secret") {
		t.Fatal("context document leaked another pane's selection")
	}

	var secondHost model.Host
	for _, host := range a.hosts.Peek() {
		if host.ID == "h2" {
			secondHost = host
			break
		}
	}
	state.targetID = secondHost.ID
	state.targetOption.Set(aiHostOption(secondHost))
	tt := ui.NewTester(func() { a.aiAssistantPanel("h1") }, 360, 700)
	tt.Frame()
	defer tt.Close()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), fmt.Sprintf(uiT997, secondHost.Label())) {
		t.Fatalf("AI dock did not show switched target %q: %v", secondHost.Label(), tt.Texts())
	}
}
