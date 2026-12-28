package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"mterm/internal/application"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
	"mterm/internal/platform/pane"
)

const maxAISelectSelectionBytes = 32 << 10

type aiAssistantState struct {
	targetOption *ui.Signal[string]
	prompt       *ui.Signal[string]
	selection    *ui.Signal[string]
	history      *ui.Signal[[]string]
	notice       *ui.Signal[string]
	targetID     string

	conversationID string
	messages       *ui.Signal[[]application.AssistantMessage]
	running        *ui.Signal[bool]
	streamText     *ui.Signal[string]
	status         *ui.Signal[string]
	errMsg         *ui.Signal[string]
	scroll         *ui.ScrollState
	turn           uint64
}

func newAIAssistantState(key string) *aiAssistantState {
	return &aiAssistantState{
		targetOption:   ui.NewSignal(uiT1004),
		prompt:         ui.NewSignal(""),
		selection:      ui.NewSignal(""),
		history:        ui.NewSignalFunc([]string(nil), func(a, b []string) bool { return reflect.DeepEqual(a, b) }),
		notice:         ui.NewSignal(""),
		conversationID: key,
		messages: ui.NewSignalFunc([]application.AssistantMessage(nil), func(a, b []application.AssistantMessage) bool {
			return reflect.DeepEqual(a, b)
		}),
		running:    ui.NewSignal(false),
		streamText: ui.NewSignal(""),
		status:     ui.NewSignal(""),
		errMsg:     ui.NewSignal(""),
		scroll:     ui.NewScrollState(),
	}
}

func (a *app) aiAssistantEnabled() bool {
	return a != nil && a.aiStatus != nil && a.aiStatus.Peek().BuiltinAssistantEnabled
}

func aiHostOption(h model.Host) string {
	return fmt.Sprintf("%s (%s)", h.Label(), h.ID)
}

func (a *app) aiHostForPane(key string) (model.Host, bool) {
	if a == nil {
		return model.Host{}, false
	}
	if c := a.connections(); c != nil {
		if host, ok := c.HostForKey(key); ok && host.ID != "" {
			return host, true
		}
	}
	tabKey, _ := pane.Parse(key)
	if host, ok := a.hostByKey(tabKey); ok && host.ID != "" {
		return host, true
	}
	return model.Host{}, false
}

func (a *app) aiContextForPane(key string) *aiAssistantState {
	if a.aiDocks == nil {
		a.aiDocks = map[string]*aiAssistantState{}
	}
	if state := a.aiDocks[key]; state != nil {
		return state
	}
	state := newAIAssistantState(key)
	if current, ok := a.aiHostForPane(key); ok {
		for _, host := range a.hosts.Peek() {
			if host.ID == current.ID {
				state.targetID = current.ID
				state.targetOption.Set(aiHostOption(host))
				break
			}
		}
	}
	if a.services != nil && a.services.Assistant != nil {
		conv := a.services.Assistant.Conversation(key)
		state.messages.Set(conv.Messages)
		state.running.Set(conv.Running)
	}
	a.aiDocks[key] = state
	a.refreshAssistantStatus()
	return state
}

func (a *app) openAIAssistant() {
	if !a.aiAssistantEnabled() {
		ui.Current().Toast(uiT1034)
		return
	}
	if _, key, ok := a.currentPane(); ok {
		a.openAIAssistantForPane(key)
		return
	}
	ui.Current().Toast(uiT338)
}

func (a *app) openAIAssistantForPane(key string) {
	if !a.aiAssistantEnabled() {
		ui.Current().Toast(uiT1034)
		return
	}
	if a.aiDockOpen[key] {
		a.closeAIDock(key)
		return
	}
	a.aiContextForPane(key)
	a.aiDockOpen[key] = true
	a.sessionDockMode[key] = "ai"
	a.touchFilePanelLayout()
}

func (a *app) showAIAssistantDock(key string) {
	if !a.aiAssistantEnabled() {
		return
	}
	a.pluginPauseDock(key)
	if a.aiDockOpen[key] && a.sessionDockMode[key] == "ai" {
		return
	}
	a.aiContextForPane(key)
	a.aiDockOpen[key] = true
	a.sessionDockMode[key] = "ai"
	a.touchFilePanelLayout()
}

func (a *app) closeAIDock(key string) {
	delete(a.aiDockOpen, key)
	if a.sessionDockMode[key] == "ai" {
		switch {
		case a.tunnelDockOpen[key]:
			a.sessionDockMode[key] = "tunnel"
		case a.filePanelOpenForKey(key):
			a.sessionDockMode[key] = "files"
		case a.historyDockOpen[key]:
			a.sessionDockMode[key] = "history"
		default:
			delete(a.sessionDockMode, key)
		}
	}
	a.touchFilePanelLayout()
}

func (a *app) closeAIDocks() {
	if a == nil {
		return
	}
	changed := false
	for key := range a.aiDockOpen {
		delete(a.aiDockOpen, key)
		if a.sessionDockMode[key] == "ai" {
			switch {
			case a.tunnelDockOpen[key]:
				a.sessionDockMode[key] = "tunnel"
			case a.filePanelOpenForKey(key):
				a.sessionDockMode[key] = "files"
			case a.historyDockOpen[key]:
				a.sessionDockMode[key] = "history"
			default:
				delete(a.sessionDockMode, key)
			}
		}
		changed = true
	}
	if changed {
		a.touchFilePanelLayout()
	}
}

// discardAIAssistantPane clears the in-memory chat and dock state for a
// closed pane so long-lived sessions do not accumulate conversations.
func (a *app) discardAIAssistantPane(key string) {
	if a == nil || key == "" {
		return
	}
	a.closeAIDock(key)
	delete(a.aiDocks, key)
	delete(a.historyDockOpen, key)
	delete(a.sessionDockMode, key)
	if a.services != nil && a.services.Assistant != nil {
		a.services.Assistant.ResetConversation(key)
	}
}

func truncateUTF8Bytes(text string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut], true
}

func (a *app) captureAIAssistantSelection(key string, state *aiAssistantState) {
	if state == nil {
		return
	}
	term := a.terminal(key)
	if term == nil {
		state.notice.Set(uiT993)
		return
	}
	text, ok := terminalSelectionText(term)
	if !ok || strings.TrimSpace(text) == "" {
		state.notice.Set(uiT987)
		return
	}
	text, truncated := truncateUTF8Bytes(text, maxAISelectSelectionBytes)
	state.selection.Set(text)
	if truncated {
		state.notice.Set(uiT1031)
	} else {
		state.notice.Set(fmt.Sprintf(uiT985, utf8.RuneCountInString(text)))
	}
}

func (a *app) referenceAIAssistantHistory(state *aiAssistantState) {
	if state == nil || a.services == nil || a.services.History == nil {
		return
	}
	if state.targetID == "" {
		state.notice.Set(uiT1004)
		return
	}
	found := false
	for _, host := range a.hosts.Peek() {
		if host.ID == state.targetID {
			found = true
			break
		}
	}
	if !found {
		state.notice.Set(uiT1032)
		return
	}
	entries, err := a.services.History.Search(state.targetID, "", 20)
	if err != nil {
		state.notice.Set(err.Error())
		return
	}
	commands := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.Command) != "" {
			commands = append(commands, entry.Command)
		}
	}
	if len(commands) == 0 {
		state.notice.Set(uiT988)
		return
	}
	state.history.Set(commands)
	state.notice.Set(fmt.Sprintf(uiT986, len(commands)))
}

func (a *app) clearAIAssistantContext(state *aiAssistantState) {
	if state == nil {
		return
	}
	state.selection.Set("")
	state.history.Set(nil)
	state.notice.Set(uiT984)
}

func (a *app) aiContextDocument(key string, tab tabItem, state *aiAssistantState) (string, bool) {
	selection := ""
	history := []string{}
	prompt := ""
	if state != nil {
		selection = state.selection.Peek()
		history = append([]string(nil), state.history.Peek()...)
		prompt = strings.TrimSpace(state.prompt.Peek())
	}
	tabKey, _ := pane.Parse(key)
	if tab.title == "" {
		if found, ok := a.tabByKey(tabKey); ok {
			tab = found
		}
	}
	paneTitle := a.paneTitles[key]
	if paneTitle == "" {
		paneTitle = tab.title
	}
	if paneTitle == "" {
		paneTitle = key
	}
	targetID := ""
	targetLabel := ""
	if state != nil {
		targetID = state.targetID
	}
	if targetID != "" {
		for _, host := range a.hosts.Peek() {
			if host.ID == targetID {
				targetLabel = host.Label()
				break
			}
		}
	}
	note := uiT1001
	if selection != "" || len(history) > 0 {
		note = uiT1033
	}
	document := map[string]any{
		"session": map[string]any{
			"tab":              tab.title,
			"tab_key":          tabKey,
			"pane":             paneTitle,
			"pane_key":         key,
			"target_host_id":   targetID,
			"target_host_name": targetLabel,
		},
		"explicit_context": map[string]any{
			"terminal_selection": selection,
			"recent_commands":    history,
			"user_prompt":        prompt,
		},
		"explicit_context_only": true,
		"note":                  note,
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func (a *app) copyAIAssistantContext(key string, state *aiAssistantState) {
	document, ok := a.aiContextDocument(key, tabItem{}, state)
	if !ok {
		ui.Current().Toast(uiT991 + uiT789)
		return
	}
	a.writeClipboard(document)
	ui.Current().Toast(uiT990)
}

func (a *app) scrollAIAssistantToEnd(state *aiAssistantState) {
	if state != nil && state.scroll != nil {
		state.scroll.ScrollTo(0, math.MaxFloat32)
	}
}

func (a *app) applyAssistantChatEvent(state *aiAssistantState, event application.AssistantChatEvent) {
	if state == nil {
		return
	}
	switch event.Type {
	case application.AssistantEventDelta:
		if event.Delta != "" {
			state.streamText.Set(state.streamText.Peek() + event.Delta)
			a.scrollAIAssistantToEnd(state)
		}
	case application.AssistantEventSync:
		state.messages.Set(append([]application.AssistantMessage(nil), event.Messages...))
		state.streamText.Set("")
		a.scrollAIAssistantToEnd(state)
	case application.AssistantEventStatus:
		state.status.Set(event.Status)
	}
}

func (a *app) finishAssistantChat(state *aiAssistantState, err error) {
	if state == nil {
		return
	}
	state.running.Set(false)
	state.status.Set("")
	state.streamText.Set("")
	if a.services != nil && a.services.Assistant != nil {
		conv := a.services.Assistant.Conversation(state.conversationID)
		state.messages.Set(conv.Messages)
		state.running.Set(conv.Running)
	}
	if err != nil {
		var callErr *application.ToolCallError
		if errors.As(err, &callErr) && callErr.Code == ai.ErrCodeCancelled {
			state.errMsg.Set("")
		} else {
			state.errMsg.Set(err.Error())
		}
	}
	a.refreshAssistantStatus()
	a.scrollAIAssistantToEnd(state)
}

func (a *app) sendAIAssistantMessage(key string, state *aiAssistantState) {
	if state == nil || state.running.Peek() {
		return
	}
	if a.services == nil || a.services.Assistant == nil {
		state.errMsg.Set(uiT1073)
		return
	}
	status := a.assistantStatus.Peek()
	if status.ActiveProviderID == "" {
		state.notice.Set(uiT1073)
		return
	}
	prompt := strings.TrimSpace(state.prompt.Peek())
	selection := state.selection.Peek()
	history := append([]string(nil), state.history.Peek()...)
	if prompt == "" && selection == "" && len(history) == 0 {
		state.notice.Set(uiT1116)
		return
	}
	if a.services.Assistant.Conversation(state.conversationID).Running {
		state.notice.Set(uiT1099)
		return
	}

	tab, _ := a.currentTabReactive()
	tabKey, _ := pane.Parse(key)
	if tab.title == "" {
		if found, ok := a.tabByKey(tabKey); ok {
			tab = found
		}
	}
	paneTitle := a.paneTitles[key]
	if paneTitle == "" {
		paneTitle = tab.title
	}
	if paneTitle == "" {
		paneTitle = key
	}
	targetLabel := ""
	if state.targetID != "" {
		for _, host := range a.hosts.Peek() {
			if host.ID == state.targetID {
				targetLabel = host.Label()
				break
			}
		}
	}
	req := application.AssistantChatRequest{
		ConversationID: state.conversationID,
		SessionKey:     key,
		Prompt:         prompt,
		Context: application.AssistantChatContext{
			TabTitle: tab.title, TabKey: tabKey, PaneTitle: paneTitle, PaneKey: key,
			TargetHostID: state.targetID, TargetHostLabel: targetLabel,
			Selection: selection, RecentCommands: history,
		},
	}

	state.turn++
	turn := state.turn
	state.prompt.Set("")
	state.notice.Set("")
	state.errMsg.Set("")
	state.streamText.Set("")
	state.status.Set(uiT1099)
	state.running.Set(true)
	a.scrollAIAssistantToEnd(state)

	go func() {
		err := a.services.Assistant.Chat(context.Background(), req, func(event application.AssistantChatEvent) {
			a.onMain(func() {
				if state.turn != turn {
					return
				}
				a.applyAssistantChatEvent(state, event)
			})
		})
		a.onMain(func() {
			if state.turn != turn {
				return
			}
			a.finishAssistantChat(state, err)
		})
	}()
}

func (a *app) stopAIAssistantChat(state *aiAssistantState) {
	if state == nil || !state.running.Peek() {
		return
	}
	state.notice.Set(uiT1100)
	if a.services != nil && a.services.Assistant != nil {
		a.services.Assistant.CancelConversation(state.conversationID)
	}
}

func (a *app) resetAIAssistantConversation(state *aiAssistantState) {
	if state == nil {
		return
	}
	state.turn++
	state.running.Set(false)
	state.status.Set("")
	state.streamText.Set("")
	state.errMsg.Set("")
	state.notice.Set("")
	state.messages.Set(nil)
	if a.services != nil && a.services.Assistant != nil {
		a.services.Assistant.ResetConversation(state.conversationID)
	}
}

func (a *app) selectAssistantProviderFromDock(option string, state *aiAssistantState) {
	if state == nil {
		return
	}
	if a.services == nil || a.services.Assistant == nil {
		return
	}
	if state.running.Peek() {
		state.notice.Set(uiT1106)
		return
	}
	status := a.assistantStatus.Peek()
	_, byOption := assistantProviderOptions(status.Providers)
	id, ok := byOption[option]
	if !ok || id == status.ActiveProviderID {
		return
	}
	if err := a.services.Assistant.SetActiveProvider(id); err != nil {
		state.errMsg.Set(uiT1101 + err.Error())
		return
	}
	a.refreshAssistantStatus()
	state.errMsg.Set("")
	state.notice.Set(uiT1107)
}

type aiDockTypography struct {
	family                     string
	title, body, control, meta float32
}

func (a *app) aiDockTypography() aiDockTypography {
	family, appSize := a.applicationFont()
	body := max(float32(8), float32(12)*(appSize/model.DefaultAppFontSize))
	body = float32(math.Round(float64(body)))
	return aiDockTypography{
		family:  family,
		title:   body + 1,
		body:    body,
		control: body,
		meta:    max(body-1, float32(8)),
	}
}

func (typ aiDockTypography) style(size float32, attrs ...s.Attr) s.Attr {
	all := make([]s.Attr, 0, len(attrs)+2)
	all = append(all, s.Font(typ.family), s.FontSize(size))
	all = append(all, attrs...)
	return s.Of(all...)
}

func (typ aiDockTypography) buttonHeight() float32      { return max(float32(30), typ.control+16) }
func (typ aiDockTypography) smallButtonHeight() float32 { return max(float32(24), typ.meta+12) }
func (typ aiDockTypography) compactControlHeight() float32 {
	return max(float32(28), typ.meta+14)
}
func (typ aiDockTypography) promptMinHeight() float32 { return max(float32(44), typ.control*2+16) }
func (typ aiDockTypography) promptMaxHeight() float32 { return max(float32(130), typ.control*6) }
func (typ aiDockTypography) compactScrollHeight() float32 {
	return max(float32(54), typ.meta*3+18)
}

func (a *app) aiMarkdownOptions(typography aiDockTypography) *markdown.Options {
	th := markdown.DefaultTheme(a.theme())
	th.Font = typography.family
	th.FontSize = typography.body
	th.CodeFont = monoFontFamily
	headingSizes := [6]float32{1.25, 1.15, 1.05, 1, 0.95, 0.9}
	for index := range th.Headings {
		th.Headings[index].Size = headingSizes[index]
	}
	return &markdown.Options{
		Theme: th, PreserveLineBreaks: true,
		Reveal: &markdown.Reveal{Unit: markdown.AtOnce},
		CodeBlock: func(b *markdown.CodeBlockView) {
			a.aiDockCodeBlock(b, typography)
		},
	}
}

func aiDockButton(label string, typography aiDockTypography, fn func()) ui.Element {
	return ui.Button(label).Label(label).Tooltip(label).Style(s.Of(s.Height(typography.buttonHeight()), s.Padding(0, 10), s.Radius(4),
		s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.TextColor(s.Palette.TextMuted), typography.style(typography.control), s.NoShrink(true), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))).OnClick(fn)
}

func aiDockSmallButton(label string, typography aiDockTypography, fn func()) ui.Element {
	return ui.Button(label).Label(label).Tooltip(label).Style(s.Of(s.Height(typography.smallButtonHeight()), s.Padding(0, 6), s.Radius(4),
		s.Background(s.Transparent), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.TextColor(s.Palette.TextMuted), typography.style(typography.meta), s.NoShrink(true), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))).OnClick(fn)
}

func aiDockBanner(text string, color s.Color, icon *ui.SVG, typography aiDockTypography) {
	if text == "" {
		return
	}
	ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(10, 12),
		s.Radius(8), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(color)).Children(func() {
		ui.Icon(icon).Style(iconStyle(14), s.TextColor(color))
		ui.Text(text).Style(typography.style(typography.meta, s.TextColor(color), s.Grow(1), s.Wrap(true)))
	})
}

func (a *app) aiDockCodeBlock(block *markdown.CodeBlockView, typography aiDockTypography) {
	ui.Column().Style(s.Background(s.Palette.Text.Alpha(0.04)), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Radius(6), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Padding(5, 8, 0, 8)).Children(func() {
			if block.Language != "" {
				ui.Text(block.Language).Unselectable().Style(typography.style(typography.meta, mono,
					s.TextColor(s.Palette.TextMuted)))
			}
			ui.Spacer()
			a.smallIconButton(iconCopy, uiT1262, func() {
				a.writeClipboard(block.Code())
				a.toast(uiT1263)
			})
		})
		block.Body()
	})
}

func aiChatRoleLabel(role string) string {
	switch role {
	case application.AssistantRoleAssistant:
		return uiT1104
	case application.AssistantRoleTool:
		return uiT1007
	default:
		return uiT1103
	}
}

func aiChatRoleColor(role string) s.Color {
	switch role {
	case application.AssistantRoleAssistant:
		return s.Palette.Accent
	case application.AssistantRoleTool:
		return s.Palette.Warning
	default:
		return s.Palette.TextMuted
	}
}

func (a *app) copyAIAssistantReply(content string) {
	a.writeClipboard(content)
	a.toast(uiT1261)
}

func (a *app) aiChatMessageCard(message application.AssistantMessage, typography aiDockTypography, md *markdown.Options) {
	role := message.Role
	if role == "" {
		role = application.AssistantRoleAssistant
	}
	roleLabel := aiChatRoleLabel(role)
	border := s.Palette.Border
	if message.IsError {
		border = s.Palette.Danger
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(8), s.Gap(3),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(border), s.Radius(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(roleLabel).Style(typography.style(typography.control,
					s.FontWeight(s.Semibold), s.TextColor(aiChatRoleColor(role))))
				if role == application.AssistantRoleAssistant && (message.ProviderName != "" || message.Model != "") {
					meta := message.ProviderName
					if meta == "" {
						meta = message.ProviderID
					}
					if message.Model != "" {
						meta = fmt.Sprintf(uiT1097, meta, message.Model)
					}
					ui.Text(meta).Tooltip(meta).Style(listGrowCellStyle(1, 0,
						typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
				} else if role == application.AssistantRoleTool && message.Name != "" {
					ui.Text(message.Name).Tooltip(message.Name).Style(listGrowCellStyle(1, 0,
						typography.style(typography.meta, mono, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
				}
			})
			if role == application.AssistantRoleAssistant && message.Content != "" {
				a.smallIconButton(iconCopy, uiT1260, func() { a.copyAIAssistantReply(message.Content) })
			}
		})
		for _, call := range message.ToolCalls {
			callLabel := fmt.Sprintf(uiT1105, call.Name)
			args := call.Arguments
			if len(args) > 400 {
				args = args[:400] + "…"
			}
			ui.Text(callLabel + " " + args).Tooltip(call.Arguments).Style(typography.style(typography.meta, mono,
				s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
		}
		if message.Content != "" {
			if role == application.AssistantRoleTool {
				preview, truncated := truncateUTF8Bytes(message.Content, 2000)
				ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(110), s.Padding(6),
					s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
					s.Radius(4)).Children(func() {
					ui.Text(preview).Style(typography.style(typography.meta, mono,
						s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
				})
				if truncated {
					ui.Text(uiT1001).Style(typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))
				}
			} else if role == application.AssistantRoleAssistant {
				markdown.View(message.Content, md)
			} else {
				ui.Text(message.Content).Style(typography.style(typography.body,
					s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
			}
		}
	})
}

func (a *app) aiStreamingMessageCard(state *aiAssistantState, typography aiDockTypography, md *markdown.Options) {
	message := application.AssistantMessage{Role: application.AssistantRoleAssistant}
	providerStatus := a.assistantStatus.Peek()
	if provider, ok := aiAssistantProviderStatusByID(providerStatus, providerStatus.ActiveProviderID); ok {
		message.ProviderID = provider.ID
		message.ProviderName = provider.Name
		message.Model = provider.Model
	}
	meta := message.ProviderName
	if meta == "" {
		meta = message.ProviderID
	}
	if message.Model != "" {
		meta = fmt.Sprintf(uiT1097, meta, message.Model)
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(8), s.Gap(3),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
			ui.Text(aiChatRoleLabel(application.AssistantRoleAssistant)).Style(typography.style(typography.control,
				s.FontWeight(s.Semibold), s.TextColor(aiChatRoleColor(application.AssistantRoleAssistant))))
			if meta != "" {
				ui.Text(meta).Tooltip(meta).Style(listGrowCellStyle(1, 0,
					typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
			}
		})
		markdown.Stream(state.streamText, func() bool { return !state.running.Get() }, md)
		ui.Show(func() bool { return state.running.Get() }, func() {
			ui.Text("▍").Style(typography.style(typography.body, s.TextColor(s.Palette.Text)))
		})
	})
}

func (a *app) aiAssistantMessagesView(state *aiAssistantState, typography aiDockTypography, md *markdown.Options) {
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(96), s.Width(s.Fill), s.Padding(6),
		s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Radius(6)).TrackScroll(state.scroll).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
			ui.Show(func() bool {
				return len(state.messages.Get()) == 0 && state.streamText.Get() == "" && !state.running.Get()
			}, func() {
				ui.Text(uiT1102).Style(typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))
			})
			ui.Dynamic(func() {
				for _, message := range state.messages.Get() {
					a.aiChatMessageCard(message, typography, md)
				}
			})
			ui.Show(func() bool {
				return state.streamText.Get() != "" || state.running.Get()
			}, func() {
				a.aiStreamingMessageCard(state, typography, md)
			})
			ui.Dynamic(func() {
				running := state.running.Get()
				status := state.status.Get()
				if running && status != "" {
					ui.Text(status).Tooltip(status).Style(typography.style(typography.meta,
						s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.MinWidth(0)))
				}
			})
		})
	})
}

func (a *app) aiAssistantProviderBar(state *aiAssistantState, typography aiDockTypography) {
	ui.Dynamic(func() {
		status := a.assistantStatus.Get()
		options, _ := assistantProviderOptions(status.Providers)
		if len(options) == 0 {
			ui.Text(uiT1098).Style(typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))
			return
		}
		ui.Column().Style(s.Gap(3)).Children(func() {
			ui.Select(a.assistantProviderPick, options).Label(uiT1096).
				Disabled(func() bool { return state.running.Get() }).
				Tooltip(func() string {
					if state.running.Get() {
						return uiT1106
					}
					return uiT1107
				}).
				OnChange(func() {
					a.selectAssistantProviderFromDock(a.assistantProviderPick.Peek(), state)
				}).Style(typography.style(typography.control, s.Width(s.Fill), s.Height(typography.buttonHeight())))
		})
	})
}

func (a *app) aiAssistantContextCard(key string, tab tabItem, state *aiAssistantState, typography aiDockTypography) {
	hosts := a.hosts.Get()
	tabKey, _ := pane.Parse(key)
	if tab.title == "" {
		tab, _ = a.tabByKey(tabKey)
	}
	paneTitle := a.paneTitles[key]
	if paneTitle == "" {
		paneTitle = tab.title
	}
	if paneTitle == "" {
		paneTitle = key
	}
	options := []string{uiT1004}
	byOption := map[string]model.Host{}
	for _, host := range hosts {
		option := aiHostOption(host)
		options = append(options, option)
		byOption[option] = host
	}
	targetOption := state.targetOption.Get()
	if _, ok := byOption[targetOption]; !ok && targetOption != uiT1004 {
		options = append(options, targetOption)
	}
	targetLabel := uiT1004
	if host, ok := byOption[targetOption]; ok {
		targetLabel = host.Label()
	} else if state.targetID != "" {
		for _, host := range hosts {
			if host.ID == state.targetID {
				targetLabel = host.Label()
				break
			}
		}
	}
	selection := state.selection.Get()
	history := state.history.Get()
	notice := state.notice.Get()
	ui.Column().Style(s.Width(s.Fill), s.Padding(8), s.Gap(6), s.Background(s.Palette.Background),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(6)).Children(func() {
		ui.Text(uiT995).Style(typography.style(typography.control, s.FontWeight(s.Semibold)))
		ui.Text(fmt.Sprintf(uiT999, tab.title)).Tooltip(tab.title).Style(
			listCellStyle(s.Width(s.Fill), typography.style(typography.meta, s.TextColor(s.Palette.Text)))).TooltipTruncated()
		ui.Text(fmt.Sprintf(uiT998, paneTitle)).Tooltip(paneTitle).Style(
			listCellStyle(s.Width(s.Fill), typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
		ui.Text(fmt.Sprintf(uiT997, targetLabel)).Tooltip(targetLabel).Style(
			listCellStyle(s.Width(s.Fill), typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
		ui.Column().Style(s.Gap(3)).Children(func() {
			ui.Text(uiT977).Style(typography.style(typography.meta, s.FontWeight(s.Medium)))
			ui.Select(state.targetOption, options).Label(uiT978).OnChange(func() {
				selected := state.targetOption.Peek()
				if host, ok := byOption[selected]; ok {
					state.targetID = host.ID
					state.notice.Set("")
				} else {
					state.targetID = ""
				}
			}).Style(typography.style(typography.meta, s.Width(s.Fill), s.Height(typography.compactControlHeight())))
		})
		ui.Text(uiT980).Style(typography.style(typography.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			aiDockSmallButton(uiT981, typography, func() { a.captureAIAssistantSelection(key, state) })
			aiDockSmallButton(uiT982, typography, func() { a.referenceAIAssistantHistory(state) })
			aiDockSmallButton(uiT983, typography, func() { a.clearAIAssistantContext(state) })
			aiDockSmallButton(uiT989, typography, func() { a.copyAIAssistantContext(key, state) })
		})
		if selection == "" && len(history) == 0 {
			ui.Text(uiT984).Style(typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))
		} else {
			if selection != "" {
				ui.Text(fmt.Sprintf(uiT1002, utf8.RuneCountInString(selection))).Style(
					typography.style(typography.meta, mono, s.TextColor(s.Palette.TextMuted)))
				ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(typography.compactScrollHeight()), s.Padding(4), s.Background(s.Palette.Surface),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(4)).Children(func() {
					ui.Text(selection).Style(typography.style(typography.meta, mono,
						s.TextColor(s.Palette.Text), s.Wrap(true), s.MinWidth(0)))
				})
			}
			if len(history) > 0 {
				ui.Text(fmt.Sprintf(uiT1003, len(history))).Style(
					typography.style(typography.meta, mono, s.TextColor(s.Palette.TextMuted)))
				ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(typography.compactScrollHeight()), s.Padding(4), s.Background(s.Palette.Surface),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(4)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2)).Children(func() {
						for _, command := range history {
							ui.Text(command).Tooltip(command).Style(listCellStyle(s.Width(s.Fill),
								s.MinWidth(0), typography.style(typography.meta, mono, s.TextColor(s.Palette.Text)))).TooltipTruncated()
						}
					})
				})
			}
		}
		if notice != "" {
			ui.Text(notice).Tooltip(notice).Style(listCellStyle(s.Width(s.Fill),
				typography.style(typography.meta, s.TextColor(s.Palette.TextMuted)))).TooltipTruncated()
		}
	})
}

func (a *app) aiAssistantPanel(key string) {
	state := a.aiContextForPane(key)
	ui.Dynamic(func() {
		tab, _ := a.currentTabReactive()
		status := a.aiStatus.Get()
		errMsg := state.errMsg.Get()
		a.appFontFamily.Get()
		a.appFontSize.Get()
		typography := a.aiDockTypography()
		md := a.aiMarkdownOptions(typography)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Padding(8), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(iconAI).Style(iconStyle(13), s.TextColor(s.Palette.Accent))
				ui.Text(uiT973).Style(typography.style(typography.title, s.FontWeight(s.Semibold)))
				ui.Spacer()
				if state.running.Get() {
					ui.Text(uiT1099).Style(typography.style(typography.meta, s.TextColor(s.Palette.Accent)))
				}
			})
			a.aiAssistantProviderBar(state, typography)
			switch {
			case status.PolicyMode == model.AIPolicyYOLO && status.AuthMode == model.AIAuthAnonymous:
				aiDockBanner(uiT903, s.Palette.Danger, iconShield, typography)
			case status.PolicyMode == model.AIPolicyYOLO:
				aiDockBanner(uiT902, s.Palette.Warning, iconShield, typography)
			case status.AuthMode == model.AIAuthAnonymous:
				aiDockBanner(uiT930, s.Palette.Warning, iconShield, typography)
			}
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(232)).Children(func() {
				a.aiAssistantContextCard(key, tab, state, typography)
			})
			a.aiAssistantMessagesView(state, typography, md)
			if errMsg != "" {
				aiDockBanner(uiT1101+errMsg, s.Palette.Danger, iconShield, typography)
			}
			ui.TextArea(state.prompt).Lines(2, 6).Placeholder(uiT1095).
				OnSubmit(func() { a.sendAIAssistantMessage(key, state) }).
				Label(uiT1095).
				Style(typography.style(typography.control, s.Width(s.Fill),
					s.MinHeight(typography.promptMinHeight()), s.MaxHeight(typography.promptMaxHeight())))
			ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.PrimaryButton(uiT1092).Disabled(func() bool { return state.running.Get() }).
					Style(typography.style(typography.control, s.Height(typography.buttonHeight()), s.Padding(0, 12))).
					OnClick(func() { a.sendAIAssistantMessage(key, state) })
				aiDockButton(uiT1093, typography, func() { a.stopAIAssistantChat(state) }).
					Disabled(func() bool { return !state.running.Get() })
				aiDockButton(uiT1094, typography, func() { a.resetAIAssistantConversation(state) }).Tooltip(uiT1108)
			})
			ui.Text(uiT1001).Style(typography.style(typography.meta, s.TextColor(s.Palette.TextMuted), s.Wrap(true)))
		})
	})
}
