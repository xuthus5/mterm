package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/domain/model"
	"mterm/internal/platform/pane"
)

func (a *app) configureServices(deps application.ServicesDeps) {
	deps.HostKeyConfirmer = a
	deps.SecretPrompter = a
	deps.ConnectionHooks = a.connectionHooks()
	if deps.Terminal == nil {
		deps.Terminal = a.terminalPort
	}
	if deps.CommandCapture == nil {
		deps.CommandCapture = a.commandCapture
	}
	a.services = application.NewServices(deps)
	a.bindAIServices()
	a.bindPluginServices()
}

func (a *app) onMain(fn func()) {
	if a != nil && a.runOnMain != nil {
		a.runOnMain(fn)
		return
	}
	mygo.RunOnMain(fn)
}

func (a *app) connections() *application.ConnectionManager {
	if a == nil || a.services == nil {
		return nil
	}
	return a.services.Connections
}

func (a *app) terminal(key string) application.Terminal {
	if c := a.connections(); c != nil {
		return c.Terminal(key)
	}
	return nil
}

func (a *app) termFor(key string) *terminal.Terminal {
	t, _ := a.terminal(key).(*terminal.Terminal)
	return t
}

func terminalSelectionText(t application.Terminal) (string, bool) {
	if t == nil {
		return "", false
	}
	if native, ok := t.(*terminal.Terminal); ok {
		selection := native.Selection()
		return selection.Text, selection.Selected
	}
	if reader, ok := t.(interface{ SelectionText() (string, bool) }); ok {
		return reader.SelectionText()
	}
	return "", false
}

func (a *app) setTerminal(key string, t application.Terminal) {
	if c := a.connections(); c != nil {
		c.SetTerminal(key, t)
	}
}

func (a *app) connectionHooks() application.ConnectionHooks {
	return application.ConnectionHooks{
		RunOnMain: a.onMain,
		OnState: func(state application.ConnectionState) {
			a.onMain(func() { a.applyConnectionState(state) })
		},
		OnTerminal: func(key string, host model.Host, term application.Terminal) {
			a.onMain(func() {
				tabKey, _ := pane.Parse(key)
				if key != tabKey {
					a.terminalTitleChanged(key, host.Label())
				}
				a.rev.Set(a.rev.Peek() + 1)
				if _, active, ok := a.currentPane(); ok && active == key {
					a.focusTerminalAfterAction(key)
				}
			})
		},
		OnTerminalGone: func(key string, host model.Host, term application.Terminal) {
			a.onMain(func() { a.rev.Set(a.rev.Peek() + 1) })
		},
		OnHostConnected: func(key string, host model.Host) {
			a.onMain(func() { a.refreshStore() })
		},
		OnTitle:     func(key, title string) { a.terminalTitleChanged(key, title) },
		OnDirChange: func(key, dir string) { a.terminalDirectoryChanged(key, dir) },
		OnFocus:     func(key string) { a.setActivePane(key) },
		OnCopyProgram: func() {
			a.onMain(func() { ui.Current().Toast(uiT301) })
		},
		OpenLink: a.requestLink,
		OnSearch: func(key string, status application.TerminalSearchStatus) {
			a.onMain(func() {
				a.searchRes.Set(terminal.SearchStatus{
					Text: status.Text, Total: status.Total, Selected: status.Selected, Searching: status.Searching,
				})
			})
		},
		OnOSC52Read: func(key string, req application.OSC52Request) {
			a.onMain(func() {
				if a.settings().OSC52Read == model.OSC52Ask {
					r := req
					a.clipPrompt.Set(&r)
				}
			})
		},
		OnTerminalKey: a.handleMacroTerminalKey,
		OnCommand:     a.recordTerminalCommand,
		TerminalSize: func() (int, int) {
			cols, rows := 80, 24
			a.onMain(func() { cols, rows = a.termSize() })
			return cols, rows
		},
		FormatError: friendlySSHError,
		ExitMessage: a.exitMessage,
		LocalExitMessage: func(code int) string {
			if code > 0 {
				return fmt.Sprintf(uiT436, code)
			}
			return uiT435
		},
		PasswordPrompt: func(host model.Host) string {
			return fmt.Sprintf(uiT011, host.User, host.Addr)
		},
		ReconnectWait: func(delay time.Duration, attempt int) string {
			return fmt.Sprintf(uiT376, delay.Round(time.Second), attempt)
		},
		ReconnectStopped: func() string { return uiT323 },
	}
}

func (a *app) applyConnectionState(state application.ConnectionState) {
	tabKey := state.TabKey
	if tabKey == "" {
		tabKey, _ = pane.Parse(state.Key)
	}
	_, paneIndex := pane.Parse(state.Key)
	if paneIndex > 0 {
		previous := a.paneStates[state.Key].status
		a.paneStates[state.Key] = connState{
			status: state.Status, err: state.Err, latency: state.Latency, exitCode: state.ExitCode,
		}
		a.rev.Set(a.rev.Peek() + 1)
		a.handlePluginDockConnectionState(state.Key, previous, state.Status)
		return
	}
	tabs := slices.Clone(a.tabs.Peek())
	found := false
	previousStatus := ""
	for i := range tabs {
		if tabs[i].key != tabKey {
			continue
		}
		found = true
		previousStatus = tabs[i].status
		if state.Status != "" || tabs[i].status == "connecting" {
			tabs[i].status = state.Status
			tabs[i].err = state.Err
		}
		if state.Status == "connecting" || state.Status == "connected" {
			tabs[i].exitCode = 0
		}
		if state.Status == "disconnected" || state.Status == "failed" {
			tabs[i].exitCode = state.ExitCode
		}
		tabs[i].latency = state.Latency
		break
	}
	if !found {
		previous := a.paneStates[state.Key].status
		a.paneStates[state.Key] = connState{
			status: state.Status, err: state.Err, latency: state.Latency, exitCode: state.ExitCode,
		}
		a.rev.Set(a.rev.Peek() + 1)
		a.handlePluginDockConnectionState(state.Key, previous, state.Status)
		return
	}
	a.tabs.Set(tabs)
	a.rev.Set(a.rev.Peek() + 1)
	a.persistSessions()
	a.handlePluginDockConnectionState(state.Key, previousStatus, state.Status)
}

func (a *app) handlePluginDockConnectionState(key, previous, next string) {
	if key == "" || next == "" {
		return
	}
	if next == "connected" {
		a.refreshActivePluginDockOnReconnect(key)
		return
	}
	if previous == "connected" {
		a.pausePluginDockForDisconnectedSession(key)
	}
}

func (a *app) pausePluginDockForDisconnectedSession(key string) {
	if a == nil || a.plugins == nil || key == "" {
		return
	}
	for _, state := range a.plugins.docks {
		if state != nil && state.key.sessionKey == key {
			a.stopPluginDockRefresh(state)
		}
	}
	if _, activeKey, ok := a.currentPane(); !ok || activeKey != key {
		return
	}
	mode := a.sessionDockMode[key]
	if !strings.HasPrefix(mode, "plugin:") {
		return
	}
	state := a.pluginDockState(key, strings.TrimPrefix(mode, "plugin:"))
	if state == nil || state.paused {
		return
	}
	if state.hasResponse {
		a.refreshPluginDock(state)
	} else {
		a.loadPluginDock(state)
	}
}

func (a *app) refreshActivePluginDockOnReconnect(key string) {
	if a == nil || a.plugins == nil || key == "" {
		return
	}
	_, activeKey, ok := a.currentPane()
	if !ok || activeKey != key {
		return
	}
	mode := a.sessionDockMode[key]
	if !strings.HasPrefix(mode, "plugin:") {
		return
	}
	state := a.pluginDockState(key, strings.TrimPrefix(mode, "plugin:"))
	if state == nil || state.paused {
		return
	}
	a.stopPluginDockRefresh(state)
	if state.hasResponse {
		a.refreshPluginDock(state)
	} else {
		a.loadPluginDock(state)
	}
}

// PromptSecret implements application.SecretPrompter using the modal UI.
func (a *app) PromptSecret(ctx context.Context, sessionKey, kind, message string) (string, error) {
	return a.askPrompt(ctx, sessionKey, kind, message)
}

// ConfirmHostKey implements application.HostKeyConfirmer using the global
// modal confirmation dialog. Multiple concurrent requests are queued so one
// prompt is shown at a time and each answer remains isolated per session.
func (a *app) ConfirmHostKey(ctx context.Context, prompt application.HostKeyPrompt) (bool, error) {
	req := &hostKeyRequest{
		host:   prompt.Host,
		key:    model.HostKeyMaterial{Type: prompt.Type, Fingerprint: prompt.Fingerprint},
		tabKey: prompt.SessionKey,
		status: prompt.Status,
		known:  append([]model.TrustedHostEntry(nil), prompt.Known...),
		result: make(chan bool, 1),
	}
	a.enqueueHostKeyRequest(req)
	defer func() {
		a.removeHostKeyRequest(req)
		a.onMain(func() {
			if a.hkPrompt.Peek() == req {
				a.hkPrompt.Set(nil)
			}
			a.showNextHostKeyPrompt()
			a.rev.Set(a.rev.Peek() + 1)
		})
	}()
	select {
	case ok := <-req.result:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	case <-time.After(2 * time.Minute):
		return false, errors.New(uiT309)
	}
}

func (a *app) connectionSettings() model.Settings {
	if a.services == nil {
		return model.DefaultSettings()
	}
	settings, err := a.services.Settings.Get()
	if err != nil {
		log.Printf("load settings: %v", err)
		return model.DefaultSettings()
	}
	return settings
}
