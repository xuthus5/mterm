// Package model holds the data mterm saves: hosts, groups, identities and
// the settings the UI reads.
package model

import (
	"net"
	"strconv"
	"time"
)

// AuthMode is how a host authenticates.
type AuthMode string

const (
	AuthAgent        AuthMode = "agent"
	AuthPassword     AuthMode = "password"
	AuthKey          AuthMode = "key"
	AuthKeyboardExec AuthMode = "keyboard-interactive"
)

// Host is one saved SSH destination.
type Host struct {
	ID              string    `json:"id"`
	GroupID         string    `json:"groupId"`
	Name            string    `json:"name"`
	Addr            string    `json:"addr"`
	Port            int       `json:"port"`
	User            string    `json:"user"`
	Auth            AuthMode  `json:"auth"`
	IdentityID      string    `json:"identityId,omitempty"`
	KeyPath         string    `json:"keyPath,omitempty"`
	CertPath        string    `json:"certPath,omitempty"`
	Startup         string    `json:"startup,omitempty"`
	Tags            []string  `json:"tags,omitempty"`
	Notes           string    `json:"notes,omitempty"`
	Environment     string    `json:"environment,omitempty"`
	Project         string    `json:"project,omitempty"`
	LastConnectedAt time.Time `json:"lastConnectedAt,omitempty"`
	Sort            int       `json:"sort"`
	ProxyJump       string    `json:"proxyJump,omitempty"`
	AgentForwarding bool      `json:"agentForwarding,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// Address returns host:port with IPv6 literals in brackets.
func (h Host) Address() string {
	port := h.Port
	if port == 0 {
		port = 22
	}
	return net.JoinHostPort(h.Addr, strconv.Itoa(port))
}

// Label is what the UI shows when a host has no name.
func (h Host) Label() string {
	if h.Name != "" {
		return h.Name
	}
	if h.Addr != "" {
		return h.Addr
	}
	return "未命名主机"
}

// Group is a folder in the session tree or macro sidebar.
type Group struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Sort      int    `json:"sort"`
	Expanded  bool   `json:"expanded"`
	IsDefault bool   `json:"isDefault,omitempty"`
}

const (
	DefaultGroupID   = "default"
	DefaultGroupName = "默认分组"
)

// Identity is a saved private key. Secret holds the passphrase when the
// user asks mterm to remember it; it never reaches the database.
type Identity struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	PublicKey string    `json:"publicKey,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// TunnelProfile is one saved local, remote or SOCKS5 forwarding definition.
// Runtime connections and status deliberately stay in memory.
type TunnelProfile struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	HostID     string    `json:"hostId"`
	Protocol   string    `json:"protocol"`
	ListenHost string    `json:"listenHost"`
	ListenPort int       `json:"listenPort"`
	TargetHost string    `json:"targetHost,omitempty"`
	TargetPort int       `json:"targetPort,omitempty"`
	Sort       int       `json:"sort"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Settings are the parts of the UI state mterm keeps between runs.
type Settings struct {
	ThemePreset      string  `json:"themePreset,omitempty"`
	Dark             bool    `json:"dark"`
	SideWidth        float32 `json:"sideWidth"`
	FilePanelWidth   float32 `json:"filePanelWidth,omitempty"`
	Collapsed        bool    `json:"collapsed"`
	Nav              int     `json:"nav"`
	AppFontFamily    string  `json:"appFontFamily"`
	AppFontSize      float32 `json:"appFontSize"`
	FontFamily       string  `json:"fontFamily"`
	FontSize         float32 `json:"fontSize"`
	LocalShell       string  `json:"localShell,omitempty"`
	Scrollback       int     `json:"scrollback"`
	KeepaliveSecs    int     `json:"keepaliveSecs"`
	Reconnect        bool    `json:"reconnect"`
	ConnectSecs      int     `json:"connectSecs"`
	CursorStyle      string  `json:"cursorStyle"`
	CursorBlink      bool    `json:"cursorBlink"`
	PaddingX         int     `json:"paddingX"`
	PaddingY         int     `json:"paddingY"`
	CopyOnSelect     bool    `json:"copyOnSelect"`
	RightClickAction string  `json:"rightClickAction,omitempty"`
	// TerminalConfigVersion distinguishes terminal defaults saved by this
	// version from older files that need a one-time default migration.
	TerminalConfigVersion int                   `json:"terminalConfigVersion,omitempty"`
	OSC52Write            string                `json:"osc52Write"`
	OSC52Read             string                `json:"osc52Read"`
	ConfirmCloseAll       bool                  `json:"confirmCloseAll"`
	ReconnectMax          int                   `json:"reconnectMax"`
	ReconnectBaseSecs     int                   `json:"reconnectBaseSecs"`
	ReconnectContent      string                `json:"reconnectContent,omitempty"`
	KeepaliveFails        int                   `json:"keepaliveFails"`
	AgentForwarding       bool                  `json:"agentForwarding"`
	HistoryEnabled        bool                  `json:"historyEnabled"`
	HistoryMaxEntries     int                   `json:"historyMaxEntries"`
	ReduceMotion          bool                  `json:"reduceMotion"`
	CloseBehavior         string                `json:"closeBehavior"`
	TerminalTheme         TerminalThemeSettings `json:"terminalTheme,omitempty"`
	Shortcuts             map[string]string     `json:"shortcuts,omitempty"`
	Transfer              TransferSettings      `json:"transfer"`
	AI                    AISettings            `json:"ai"`
	Assistant             AssistantSettings     `json:"assistant"`
}

// TerminalThemeSettings selects the terminal palette. The terminal theme is
// independent from the application framework preset; follow_app explicitly
// opts into the active application preset's paired terminal palette.
type TerminalThemeSettings struct {
	Mode  string `json:"mode,omitempty"`
	Light string `json:"light,omitempty"`
	Dark  string `json:"dark,omitempty"`
}

const (
	TerminalThemeFollowApp = "follow_app"
	TerminalThemeSingle    = "single"
	TerminalThemeDual      = "dual"
)

// ThemePresetNewYork is the default application framework theme ID.
const ThemePresetNewYork = "new_york"

// TransferSettings controls SFTP transfer scheduling, durability and
// compatibility. ConfigVersion distinguishes an intentionally saved zero
// (for example NoProgressSecs=0, which disables stall detection) from a
// setting object written by an older mterm version.
type TransferSettings struct {
	ConfigVersion      int    `json:"configVersion"`
	NoProgressSecs     int    `json:"noProgressSecs"`
	MaxRetries         int    `json:"maxRetries"`
	RetryBaseSecs      int    `json:"retryBaseSecs"`
	Resume             bool   `json:"resume"`
	TempRetentionDays  int    `json:"tempRetentionDays"`
	PersistenceMode    string `json:"persistenceMode"`
	AutoConcurrency    bool   `json:"autoConcurrency"`
	MaxConcurrentFiles int    `json:"maxConcurrentFiles"`
	MaxRequestsPerFile int    `json:"maxRequestsPerFile"`
	MaxGlobalRequests  int    `json:"maxGlobalRequests"`
	MemoryBudgetMiB    int    `json:"memoryBudgetMiB"`
	ConnectionMode     string `json:"connectionMode"`
	SFTPPacketKiB      int    `json:"sftpPacketKiB"`
	LocalBufferKiB     int    `json:"localBufferKiB"`
	CompatibilityMode  string `json:"compatibilityMode"`
}

const (
	TransferPersistencePerformance = "performance"
	TransferPersistenceStrict      = "strict"
	TransferConnectionShared       = "shared"
	TransferConnectionDedicated    = "dedicated"
	TransferCompatibilityAuto      = "auto"
	TransferCompatibilityForce     = "force"
)

// DefaultTransferSettings returns safe, throughput-oriented defaults. It is
// also used to repair incomplete settings loaded from older versions.
func DefaultTransferSettings() TransferSettings {
	return TransferSettings{
		ConfigVersion:      1,
		NoProgressSecs:     300,
		MaxRetries:         3,
		RetryBaseSecs:      2,
		Resume:             true,
		TempRetentionDays:  7,
		PersistenceMode:    TransferPersistencePerformance,
		AutoConcurrency:    true,
		MaxConcurrentFiles: 4,
		MaxRequestsPerFile: 64,
		MaxGlobalRequests:  256,
		MemoryBudgetMiB:    32,
		ConnectionMode:     TransferConnectionShared,
		SFTPPacketKiB:      32,
		LocalBufferKiB:     1024,
		CompatibilityMode:  TransferCompatibilityAuto,
	}
}

const (
	OSC52Deny  = "deny"
	OSC52Ask   = "ask"
	OSC52Allow = "allow"
)

const (
	// RightClickMenu shows the terminal context menu on secondary click.
	RightClickMenu = "menu"
	// RightClickPaste pastes the clipboard on secondary click.
	RightClickPaste = "paste"
)

const (
	// CloseBehaviorQuit closes the main window and exits the application.
	CloseBehaviorQuit = "quit"
	// CloseBehaviorTray hides the main window and keeps the app running in
	// the system tray.
	CloseBehaviorTray = "tray"
)

const (
	// ReconnectContentPreserve keeps the previous terminal screen and
	// scrollback when a new connection replaces the disconnected terminal.
	ReconnectContentPreserve = "preserve"
	// ReconnectContentClear starts the reconnected terminal with an empty
	// screen and scrollback.
	ReconnectContentClear = "clear"
)

const (
	// DefaultAppFontFamily is the default application UI font stack.
	DefaultAppFontFamily = "Noto Sans CJK SC, Noto Sans, Adwaita Sans, sans-serif"
	// DefaultAppFontSize is the default application UI font size in DIPs.
	DefaultAppFontSize = 14
	// MinAppFontSize is the smallest supported application UI font size.
	MinAppFontSize = 8
	// MaxAppFontSize is the largest supported application UI font size.
	MaxAppFontSize = 32

	// DefaultTerminalFontFamily is the default font stack used by terminals
	// for new installations and reset settings.
	DefaultTerminalFontFamily = "Consolas,'Courier New','Droid Sans Mono', monospace"
	// DefaultTerminalFontSize is the default terminal font size in DIPs.
	DefaultTerminalFontSize = 16

	terminalConfigVersion    = 2
	legacyTerminalFontFamily = "JetBrains Mono"
	legacyTerminalFontSize   = 13
)

const (
	// HistoryDefaultMaxEntries is the default number of commands kept.
	HistoryDefaultMaxEntries = 1000
	// HistoryMaxEntries is the hard upper bound for the history setting.
	HistoryMaxEntries = 10000
)

// DefaultSettings returns the settings a new install starts with.
func DefaultSettings() Settings {
	return Settings{
		ThemePreset:           ThemePresetNewYork,
		Dark:                  false,
		SideWidth:             240,
		FilePanelWidth:        360,
		Nav:                   1,
		AppFontFamily:         DefaultAppFontFamily,
		AppFontSize:           DefaultAppFontSize,
		FontFamily:            DefaultTerminalFontFamily,
		FontSize:              DefaultTerminalFontSize,
		LocalShell:            "",
		Scrollback:            10 << 20,
		KeepaliveSecs:         30,
		Reconnect:             false,
		ConnectSecs:           15,
		CursorStyle:           "block",
		CursorBlink:           true,
		PaddingX:              6,
		PaddingY:              4,
		CopyOnSelect:          true,
		RightClickAction:      RightClickMenu,
		TerminalConfigVersion: terminalConfigVersion,
		OSC52Write:            OSC52Deny,
		OSC52Read:             OSC52Deny,
		ConfirmCloseAll:       true,
		ReconnectMax:          5,
		ReconnectBaseSecs:     1,
		ReconnectContent:      ReconnectContentClear,
		KeepaliveFails:        3,
		AgentForwarding:       false,
		HistoryEnabled:        false,
		HistoryMaxEntries:     HistoryDefaultMaxEntries,
		ReduceMotion:          false,
		CloseBehavior:         CloseBehaviorQuit,
		TerminalTheme:         TerminalThemeSettings{Mode: TerminalThemeFollowApp},
		Shortcuts:             map[string]string{},
		Transfer:              DefaultTransferSettings(),
		AI:                    DefaultAISettings(),
		Assistant:             DefaultAssistantSettings(),
	}
}

// SessionRecord is the non-secret state mterm restores for a tab. Active
// records reconnect only when the previous process exited abnormally.
type SessionRecord struct {
	ID          string    `json:"id"`
	HostID      string    `json:"hostId"`
	Title       string    `json:"title"`
	Status      string    `json:"status"`
	Active      bool      `json:"active,omitempty"`
	ExitCode    int       `json:"exitCode,omitempty"`
	OpenedAt    time.Time `json:"openedAt,omitempty"`
	ClosedAt    time.Time `json:"closedAt,omitempty"`
	ManualTitle bool      `json:"manualTitle,omitempty"`
}

// Macro is a saved command shortcut.
type Macro struct {
	ID        string `json:"id"`
	GroupID   string `json:"groupId,omitempty"`
	Name      string `json:"name"`
	Command   string `json:"command"`
	Shortcut  string `json:"shortcut,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Dangerous bool   `json:"dangerous,omitempty"`
}

// HistoryEntry is one optionally recorded command.
type HistoryEntry struct {
	ID      string    `json:"id"`
	HostID  string    `json:"hostId"`
	Command string    `json:"command"`
	Source  string    `json:"source"`
	At      time.Time `json:"at"`
}
