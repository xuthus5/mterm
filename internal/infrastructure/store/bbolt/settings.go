package store

import (
	"errors"
	"fmt"

	bolt "go.etcd.io/bbolt"

	"mterm/internal/domain/model"
)

const (
	settingsUI          = "ui"
	settingsTerminal    = "terminal"
	settingsConnection  = "connection"
	settingsSecurity    = "security"
	settingsTransfer    = "transfer"
	settingsShortcuts   = "shortcuts"
	settingsMCP         = "mcp"
	settingsAIAssistant = "ai-assistant"
	settingsLegacyAI    = "ai"
)

type legacyAISettingsDTO struct {
	model.AISettings
	BuiltinAssistantEnabled bool `json:"builtinAssistantEnabled,omitempty"`
}

type settingsUIDTO struct {
	ThemePreset    string  `json:"themePreset"`
	Dark           bool    `json:"dark"`
	SideWidth      float32 `json:"sideWidth"`
	FilePanelWidth float32 `json:"filePanelWidth"`
	Collapsed      bool    `json:"collapsed"`
	Nav            int     `json:"nav"`
	AppFontFamily  string  `json:"appFontFamily"`
	AppFontSize    float32 `json:"appFontSize"`
	ReduceMotion   bool    `json:"reduceMotion"`
	CloseBehavior  string  `json:"closeBehavior"`
}

type settingsTerminalDTO struct {
	FontFamily            string                      `json:"fontFamily"`
	FontSize              float32                     `json:"fontSize"`
	LocalShell            string                      `json:"localShell,omitempty"`
	Scrollback            int                         `json:"scrollback"`
	CursorStyle           string                      `json:"cursorStyle"`
	CursorBlink           bool                        `json:"cursorBlink"`
	PaddingX              int                         `json:"paddingX"`
	PaddingY              int                         `json:"paddingY"`
	CopyOnSelect          bool                        `json:"copyOnSelect"`
	RightClickAction      string                      `json:"rightClickAction"`
	TerminalConfigVersion int                         `json:"terminalConfigVersion"`
	Theme                 model.TerminalThemeSettings `json:"theme,omitempty"`
}

type settingsConnectionDTO struct {
	KeepaliveSecs     int    `json:"keepaliveSecs"`
	Reconnect         bool   `json:"reconnect"`
	ConnectSecs       int    `json:"connectSecs"`
	ReconnectMax      int    `json:"reconnectMax"`
	ReconnectBaseSecs int    `json:"reconnectBaseSecs"`
	ReconnectContent  string `json:"reconnectContent"`
	KeepaliveFails    int    `json:"keepaliveFails"`
	AgentForwarding   bool   `json:"agentForwarding"`
	HistoryEnabled    bool   `json:"historyEnabled"`
	HistoryMaxEntries int    `json:"historyMaxEntries"`
	ConfirmCloseAll   bool   `json:"confirmCloseAll"`
}

type settingsSecurityDTO struct {
	OSC52Write string `json:"osc52Write"`
	OSC52Read  string `json:"osc52Read"`
}

type settingsShortcutsDTO struct {
	Shortcuts map[string]string `json:"shortcuts"`
}

func defaultSettingsGroups() map[string]any {
	s := model.DefaultSettings()
	return map[string]any{
		settingsUI: settingsUIDTO{
			ThemePreset: s.ThemePreset, Dark: s.Dark, SideWidth: s.SideWidth,
			FilePanelWidth: s.FilePanelWidth, Collapsed: s.Collapsed, Nav: s.Nav,
			AppFontFamily: s.AppFontFamily, AppFontSize: s.AppFontSize,
			ReduceMotion: s.ReduceMotion, CloseBehavior: s.CloseBehavior,
		},
		settingsTerminal: settingsTerminalDTO{
			FontFamily: s.FontFamily, FontSize: s.FontSize, Scrollback: s.Scrollback,
			LocalShell:  s.LocalShell,
			CursorStyle: s.CursorStyle, CursorBlink: s.CursorBlink, PaddingX: s.PaddingX,
			PaddingY: s.PaddingY, CopyOnSelect: s.CopyOnSelect, RightClickAction: s.RightClickAction,
			TerminalConfigVersion: s.TerminalConfigVersion, Theme: s.TerminalTheme,
		},
		settingsConnection: settingsConnectionDTO{
			KeepaliveSecs: s.KeepaliveSecs, Reconnect: s.Reconnect, ConnectSecs: s.ConnectSecs,
			ReconnectMax: s.ReconnectMax, ReconnectBaseSecs: s.ReconnectBaseSecs, ReconnectContent: s.ReconnectContent,
			KeepaliveFails: s.KeepaliveFails, AgentForwarding: s.AgentForwarding,
			HistoryEnabled: s.HistoryEnabled, HistoryMaxEntries: s.HistoryMaxEntries,
			ConfirmCloseAll: s.ConfirmCloseAll,
		},
		settingsSecurity:    settingsSecurityDTO{OSC52Write: s.OSC52Write, OSC52Read: s.OSC52Read},
		settingsTransfer:    s.Transfer,
		settingsShortcuts:   settingsShortcutsDTO{Shortcuts: cloneShortcuts(s.Shortcuts)},
		settingsMCP:         s.AI,
		settingsAIAssistant: s.Assistant,
	}
}

func cloneShortcuts(in map[string]string) map[string]string {
	if in == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func encodeSettingsGroups(v model.Settings) (map[string][]byte, error) {
	dto := defaultSettingsGroups()
	dto[settingsUI] = settingsUIDTO{
		ThemePreset: v.ThemePreset, Dark: v.Dark, SideWidth: v.SideWidth,
		FilePanelWidth: v.FilePanelWidth, Collapsed: v.Collapsed, Nav: v.Nav,
		AppFontFamily: v.AppFontFamily, AppFontSize: v.AppFontSize,
		ReduceMotion: v.ReduceMotion, CloseBehavior: v.CloseBehavior,
	}
	dto[settingsTerminal] = settingsTerminalDTO{
		FontFamily: v.FontFamily, FontSize: v.FontSize, Scrollback: v.Scrollback,
		LocalShell:  v.LocalShell,
		CursorStyle: v.CursorStyle, CursorBlink: v.CursorBlink, PaddingX: v.PaddingX,
		PaddingY: v.PaddingY, CopyOnSelect: v.CopyOnSelect, RightClickAction: v.RightClickAction,
		TerminalConfigVersion: v.TerminalConfigVersion, Theme: v.TerminalTheme,
	}
	dto[settingsConnection] = settingsConnectionDTO{
		KeepaliveSecs: v.KeepaliveSecs, Reconnect: v.Reconnect, ConnectSecs: v.ConnectSecs,
		ReconnectMax: v.ReconnectMax, ReconnectBaseSecs: v.ReconnectBaseSecs, ReconnectContent: v.ReconnectContent,
		KeepaliveFails: v.KeepaliveFails, AgentForwarding: v.AgentForwarding,
		HistoryEnabled: v.HistoryEnabled, HistoryMaxEntries: v.HistoryMaxEntries,
		ConfirmCloseAll: v.ConfirmCloseAll,
	}
	dto[settingsSecurity] = settingsSecurityDTO{OSC52Write: v.OSC52Write, OSC52Read: v.OSC52Read}
	dto[settingsTransfer] = v.Transfer
	dto[settingsShortcuts] = settingsShortcutsDTO{Shortcuts: cloneShortcuts(v.Shortcuts)}
	dto[settingsMCP] = v.AI
	dto[settingsAIAssistant] = v.Assistant

	out := make(map[string][]byte, len(dto))
	for key, value := range dto {
		data, err := encode(value)
		if err != nil {
			return nil, err
		}
		out[key] = data
	}
	return out, nil
}

func ensureDefaultSettings(tx *bolt.Tx) error {
	b, err := requireBucket(tx, bucketSettings)
	if err != nil {
		return err
	}
	groups, err := encodeSettingsGroups(model.DefaultSettings())
	if err != nil {
		return err
	}
	for key, value := range groups {
		if b.Get([]byte(key)) != nil {
			continue
		}
		if err := b.Put([]byte(key), value); err != nil {
			return err
		}
	}
	return nil
}

func migrateLegacyAISettingsTx(tx *bolt.Tx) error {
	b, err := requireBucket(tx, bucketSettings)
	if err != nil {
		return err
	}
	raw := b.Get([]byte(settingsLegacyAI))
	if raw == nil {
		return nil
	}
	var legacy legacyAISettingsDTO
	if err := decode(raw, &legacy); err != nil {
		return fmt.Errorf("读取旧 AI 设置: %w", err)
	}
	if b.Get([]byte(settingsMCP)) == nil {
		data, err := encode(legacy.AISettings)
		if err != nil {
			return err
		}
		if err := b.Put([]byte(settingsMCP), data); err != nil {
			return err
		}
	}
	if b.Get([]byte(settingsAIAssistant)) == nil {
		assistant := model.DefaultAssistantSettings()
		assistant.BuiltinAssistantEnabled = legacy.BuiltinAssistantEnabled
		data, err := encode(assistant)
		if err != nil {
			return err
		}
		if err := b.Put([]byte(settingsAIAssistant), data); err != nil {
			return err
		}
	}
	if err := b.Delete([]byte(settingsLegacyAI)); err != nil {
		return err
	}
	return nil
}

func settingsFromTx(tx *bolt.Tx) (model.Settings, []string, error) {
	b, err := requireBucket(tx, bucketSettings)
	if err != nil {
		return model.Settings{}, nil, err
	}
	s := model.DefaultSettings()
	ui := settingsUIDTO{
		ThemePreset: s.ThemePreset, Dark: s.Dark, SideWidth: s.SideWidth,
		FilePanelWidth: s.FilePanelWidth, Collapsed: s.Collapsed, Nav: s.Nav,
		AppFontFamily: s.AppFontFamily, AppFontSize: s.AppFontSize,
		ReduceMotion: s.ReduceMotion, CloseBehavior: s.CloseBehavior,
	}
	terminal := settingsTerminalDTO{
		FontFamily: s.FontFamily, FontSize: s.FontSize, Scrollback: s.Scrollback,
		LocalShell:  s.LocalShell,
		CursorStyle: s.CursorStyle, CursorBlink: s.CursorBlink, PaddingX: s.PaddingX,
		PaddingY: s.PaddingY, CopyOnSelect: s.CopyOnSelect, RightClickAction: s.RightClickAction,
		TerminalConfigVersion: s.TerminalConfigVersion, Theme: s.TerminalTheme,
	}
	connection := settingsConnectionDTO{
		KeepaliveSecs: s.KeepaliveSecs, Reconnect: s.Reconnect, ConnectSecs: s.ConnectSecs,
		ReconnectMax: s.ReconnectMax, ReconnectBaseSecs: s.ReconnectBaseSecs, ReconnectContent: s.ReconnectContent,
		KeepaliveFails: s.KeepaliveFails, AgentForwarding: s.AgentForwarding,
		HistoryEnabled: s.HistoryEnabled, HistoryMaxEntries: s.HistoryMaxEntries,
		ConfirmCloseAll: s.ConfirmCloseAll,
	}
	securitySettings := settingsSecurityDTO{OSC52Write: s.OSC52Write, OSC52Read: s.OSC52Read}
	transferSettings := s.Transfer
	shortcuts := settingsShortcutsDTO{Shortcuts: cloneShortcuts(s.Shortcuts)}
	mcpSettings := s.AI
	assistantSettings := s.Assistant

	read := func(key string, target any) error {
		raw := b.Get([]byte(key))
		if raw == nil {
			return nil
		}
		return decode(raw, target)
	}
	if err := read(settingsUI, &ui); err != nil {
		return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsUI, err)
	}
	if err := read(settingsTerminal, &terminal); err != nil {
		return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsTerminal, err)
	}
	if err := read(settingsConnection, &connection); err != nil {
		return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsConnection, err)
	}
	if err := read(settingsSecurity, &securitySettings); err != nil {
		return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsSecurity, err)
	}
	if err := read(settingsTransfer, &transferSettings); err != nil {
		return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsTransfer, err)
	}
	if err := read(settingsShortcuts, &shortcuts); err != nil {
		return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsShortcuts, err)
	}
	var legacy legacyAISettingsDTO
	hasLegacy := false
	if legacyRaw := b.Get([]byte(settingsLegacyAI)); legacyRaw != nil {
		if err := decode(legacyRaw, &legacy); err != nil {
			return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsLegacyAI, err)
		}
		hasLegacy = true
	}
	if b.Get([]byte(settingsMCP)) != nil {
		if err := read(settingsMCP, &mcpSettings); err != nil {
			return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsMCP, err)
		}
	} else if hasLegacy {
		mcpSettings = legacy.AISettings
	}
	if b.Get([]byte(settingsAIAssistant)) != nil {
		if err := read(settingsAIAssistant, &assistantSettings); err != nil {
			return model.Settings{}, nil, fmt.Errorf("读取设置 %s: %w", settingsAIAssistant, err)
		}
	} else if hasLegacy {
		assistantSettings.BuiltinAssistantEnabled = legacy.BuiltinAssistantEnabled
	}

	out := model.Settings{
		ThemePreset: ui.ThemePreset, Dark: ui.Dark, SideWidth: ui.SideWidth,
		FilePanelWidth: ui.FilePanelWidth, Collapsed: ui.Collapsed, Nav: ui.Nav,
		AppFontFamily: ui.AppFontFamily, AppFontSize: ui.AppFontSize,
		ReduceMotion: ui.ReduceMotion, CloseBehavior: ui.CloseBehavior,
		FontFamily: terminal.FontFamily, FontSize: terminal.FontSize, LocalShell: terminal.LocalShell,
		Scrollback: terminal.Scrollback, CursorStyle: terminal.CursorStyle,
		CursorBlink: terminal.CursorBlink, PaddingX: terminal.PaddingX, PaddingY: terminal.PaddingY,
		CopyOnSelect: terminal.CopyOnSelect, RightClickAction: terminal.RightClickAction,
		TerminalConfigVersion: terminal.TerminalConfigVersion,
		TerminalTheme:         terminal.Theme,
		KeepaliveSecs:         connection.KeepaliveSecs, Reconnect: connection.Reconnect,
		ConnectSecs: connection.ConnectSecs, ReconnectMax: connection.ReconnectMax,
		ReconnectBaseSecs: connection.ReconnectBaseSecs, ReconnectContent: connection.ReconnectContent,
		KeepaliveFails:  connection.KeepaliveFails,
		AgentForwarding: connection.AgentForwarding, HistoryEnabled: connection.HistoryEnabled,
		HistoryMaxEntries: connection.HistoryMaxEntries,
		ConfirmCloseAll:   connection.ConfirmCloseAll,
		OSC52Write:        securitySettings.OSC52Write, OSC52Read: securitySettings.OSC52Read,
		Transfer: transferSettings, Shortcuts: cloneShortcuts(shortcuts.Shortcuts),
		AI:        mcpSettings,
		Assistant: assistantSettings,
	}
	out, warnings := model.NormalizeSettings(out)
	return out, warnings, nil
}

// Settings returns the complete settings aggregate.
func (s *Store) Settings() (model.Settings, error) {
	var out model.Settings
	err := s.view(func(tx *bolt.Tx) error {
		settings, _, err := settingsFromTx(tx)
		out = settings
		return err
	})
	return out, err
}

// SaveSettings atomically writes all settings groups in one transaction.
func (s *Store) SaveSettings(v model.Settings) error {
	normalized, warnings := model.NormalizeSettings(v)
	if err := s.writeSettings(normalized); err != nil {
		return err
	}
	s.setWarnings(warnings)
	return nil
}

func (s *Store) writeSettings(v model.Settings) error {
	groups, err := encodeSettingsGroups(v)
	if err != nil {
		return err
	}
	return s.update(func(tx *bolt.Tx) error {
		b, err := requireBucket(tx, bucketSettings)
		if err != nil {
			return err
		}
		for key, value := range groups {
			if err := b.Put([]byte(key), value); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) readSettings() (model.Settings, []string, error) {
	var out model.Settings
	var warnings []string
	err := s.view(func(tx *bolt.Tx) error {
		settings, w, err := settingsFromTx(tx)
		if err != nil {
			return err
		}
		out, warnings = settings, w
		return nil
	})
	if errors.Is(err, ErrClosed) {
		return model.Settings{}, nil, err
	}
	return out, warnings, err
}
