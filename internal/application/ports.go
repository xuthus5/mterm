// Package application contains mterm's use cases and ports. It depends only
// on the domain layer and Go's standard library; storage, SSH/SFTP and UI
// frameworks are injected by the composition root.
package application

import (
	"context"
	"io"
	"io/fs"
	"time"

	"mterm/internal/domain/model"
	"mterm/internal/domain/sessionimport"
	"mterm/internal/domain/sshconfig"
	domaintransfer "mterm/internal/domain/transfer"
)

// HostRepository persists hosts.
type HostRepository interface {
	Hosts() ([]model.Host, error)
	Host(id string) (model.Host, error)
	AddHost(h model.Host) (model.Host, error)
	PutHost(h model.Host) error
	RemoveHost(id string) error
	RemoveHosts(ids []string) (int, error)
	MoveHosts(ids []string, groupID string) error
	SortHosts(ids []string) error
}

// GroupRepository persists host groups.
type GroupRepository interface {
	Groups() ([]model.Group, error)
	PutGroup(g model.Group) error
	RemoveGroup(id string) error
	RemoveGroupWithMove(id, targetID string) error
	SortGroups(ids []string) error
}

// IdentityRepository persists the local-key inventory and path index.
type IdentityRepository interface {
	Identities() ([]model.Identity, error)
	FindIdentityByPath(path string) (model.Identity, error)
	PutIdentity(v model.Identity) (model.Identity, error)
	RemoveIdentity(id string) error
}

// TunnelRepository persists saved tunnel forwarding profiles.
type TunnelRepository interface {
	Tunnels() ([]model.TunnelProfile, error)
	PutTunnel(v model.TunnelProfile) (model.TunnelProfile, error)
	RemoveTunnel(id string) error
}

// SettingsRepository atomically stores the grouped settings aggregate.
type SettingsRepository interface {
	Settings() (model.Settings, error)
	SaveSettings(v model.Settings) error
	Warnings() []string
}

// SessionRepository persists tab order and the active tab index.
type SessionRepository interface {
	Sessions() ([]model.SessionRecord, error)
	ActiveTab() (int, error)
	SaveSessions(records []model.SessionRecord, active int) error
}

// SessionRunMarker records whether the previous process exited cleanly.
type SessionRunMarker interface {
	WasUnclean() (bool, error)
	MarkRunning() error
	MarkClean() error
}

// MacroRepository persists ordered macros and their groups.
type MacroRepository interface {
	Macros() ([]model.Macro, error)
	SaveMacros(macros []model.Macro) error
	MacroGroups() ([]model.Group, error)
	PutMacroGroup(g model.Group) error
	SetDefaultMacroGroup(id string) error
	RemoveMacroGroupWithMove(id, targetID string) error
	RemoveMacroGroupWithDelete(id string) error
}

// HistoryRepository persists bounded, ordered command history.
type HistoryRepository interface {
	AppendHistory(entry model.HistoryEntry) (model.HistoryEntry, error)
	TrimHistory(max int) error
	SearchHistory(host, prefix string, limit int) ([]model.HistoryEntry, error)
	History() ([]model.HistoryEntry, error)
}

// CredentialRepository stores per-host plaintext credentials.
type CredentialRepository interface {
	Credential(account string) (string, error)
	SetCredential(account, value string) error
	DeleteCredential(account string) error
	DeleteHostCredentials(hostID string) error
}

// WindowStateRepository persists window geometries keyed by StateKey.
type WindowStateRepository interface {
	WindowStates() (map[string]model.WindowState, error)
	SaveWindowStates(states map[string]model.WindowState) error
}

// ImportBatch is one transactional host/group/credential/identity import.
type ImportBatch struct {
	Hosts       []model.Host
	Groups      []model.Group
	Credentials map[string]string
	Identities  []model.Identity
}

// ImportRepository applies an import atomically.
type ImportRepository interface {
	ApplyImport(batch ImportBatch) error
}

// SSHConfigPreview is the parsed content of an OpenSSH config file.
type SSHConfigPreview struct {
	Data        []byte
	Hosts       []sshconfig.Host
	Diagnostics []sshconfig.Diagnostic
}

// SSHConfigPort reads and parses an OpenSSH client config file.
type SSHConfigPort interface {
	ParseFile(path, fallbackUser string) (SSHConfigPreview, error)
}

// SessionCSVPort reads and parses session CSV files.
type SessionCSVPort interface {
	PreviewFile(path string) (sessionimport.Preview, error)
	ParseFile(path string, mapping, defaults map[sessionimport.Field]string) ([]sessionimport.ParsedRow, error)
}

// Keyring is the optional OS keychain port.
type Keyring interface {
	Available() bool
	Get(service, account string) (string, error)
	Set(service, account, secret string) error
	Delete(service, account string) error
}

// KeyFilePort inspects and generates local private-key files.
type KeyFilePort interface {
	ExpandPath(path string) (string, error)
	CheckKey(path string) (model.KeyFileInfo, error)
	ScanDir(dir string) ([]model.LocalKeyInfo, error)
	GenerateEd25519(dir, name, comment string) (privatePath, publicPath, publicKey string, err error)
	ReadFile(path string) (string, error)
}

// RemoteFS is the protocol-neutral file operations port used by transfer
// engines. SFTPClient adds the capabilities needed by the file manager.
type RemoteFS = domaintransfer.RemoteFS

// SFTPClient is the richer file-browser subsystem port.
type SFTPClient interface {
	RemoteFS
	Getwd() (string, error)
	CreateExclusive(path string) (io.WriteCloser, error)
	OpenFile(path string, flag int) (io.ReadWriteCloser, error)
	PosixRename(oldPath, newPath string) error
	Chmod(path string, mode fs.FileMode) error
	Abort()
	Close() error
}

// SSHTransport is an opaque authenticated transport used by SFTP, tunnels
// and other subsystems. It must keep the same identity for the lifetime of
// the connection that produced it.
type SSHTransport interface {
	Close() error
}

// SSHConn is a shell-capable connection.
type SSHConn interface {
	io.ReadWriteCloser
	// Transport must return the same identity for this connection on every call.
	Transport() SSHTransport
}

// SSHClient is an independent non-shell transport.
type SSHClient interface {
	Close() error
	// Transport must return the same identity for this connection on every call.
	Transport() SSHTransport
}

// HostKeyVerifier verifies or prompts for one host key during a dial.
type HostKeyVerifier interface {
	Verify(ctx context.Context, hostname string, key model.HostKeyMaterial) error
}

// SSHRequest is everything needed for one SSH dial.
type SSHRequest struct {
	Host            model.Host
	Password        string
	Passphrase      string
	Identity        string
	Certificate     string
	HostKey         HostKeyVerifier
	Prompt          func(kind, message string) (string, error)
	Agent           bool
	AgentForwarding bool
	Timeout         time.Duration
	Keepalive       time.Duration
	KeepaliveFails  int
	Cols            int
	Rows            int
}

// SSHPort opens interactive shells and independent transports.
type SSHPort interface {
	Dial(ctx context.Context, req SSHRequest) (SSHConn, error)
	DialClient(ctx context.Context, req SSHRequest) (SSHClient, error)
}

// SFTPPort opens SFTP subsystems on an existing SSH transport.
type SFTPPort interface {
	Open(ctx context.Context, transport SSHTransport, packetSize int) (SFTPClient, error)
	IsLogicalError(err error) bool
	Owner(info fs.FileInfo) string
}

// Terminal is the application-facing terminal handle. *terminal.Terminal
// satisfies it directly.
type Terminal interface {
	Close() error
	Done() <-chan struct{}
	ExitCode() int
	Focus()
	Send(data []byte)
	Dir() string
	ClearScreen() bool
	Snapshot() []byte
	Feed(data []byte)
	CopySelection() bool
	SelectionText() (string, bool)
	Paste(text string)
	Search(text string)
	SearchNext()
	SearchPrevious()
	EndSearch()
}

// TerminalSpec describes one terminal to create. A non-empty Command starts
// a local command/shell; otherwise Conn supplies the SSH byte stream.
type TerminalSpec struct {
	Key            string
	Host           model.Host
	Conn           io.ReadWriteCloser
	Command        []string
	Settings       model.Settings
	NoExitMessage  bool
	OnTitle        func(string)
	OnPwd          func(string)
	OnExit         func(int)
	OnFocus        func(bool)
	OnCopy         func(program bool)
	OpenLink       func(string) bool
	OnSearch       func(TerminalSearchStatus)
	OnOSC52Read    func(OSC52Request)
	OnKey          func(TerminalKeyEvent) bool
	CommandCapture func(io.ReadWriteCloser, func(string)) io.ReadWriteCloser
}

// TerminalKeyEvent is a UI-neutral key press passed to a terminal's app-level
// key handler before terminal keybinds and the remote program see it.
type TerminalKeyEvent struct {
	Modifiers uint32
	Key       uint32
}

// TerminalSearchStatus is a neutral terminal search summary.
type TerminalSearchStatus struct {
	Text      string
	Total     int
	Selected  int
	Searching bool
}

// OSC52Request asks the UI whether a remote program may read the clipboard.
type OSC52Request struct {
	Mimes   []string
	List    bool
	Primary bool
	Text    string
	Allow   func()
	Deny    func()
}

// TerminalPort creates and configures native terminals.
type TerminalPort interface {
	Create(spec TerminalSpec) (Terminal, error)
}

// LocalShellCandidate is one shell executable discovered on the local system.
type LocalShellCandidate struct {
	Name string
	Path string
}

// ShellPort supplies local-shell execution details and discovers available
// shells on the current operating system.
type ShellPort interface {
	DefaultShell() string
	DetectShells() []LocalShellCandidate
}

// HostKeyStore is the known_hosts file adapter.
type HostKeyStore interface {
	List() ([]model.TrustedHostEntry, error)
	RemoveHost(host string) (int, error)
	Verify(hostname string, key model.HostKeyMaterial) (model.HostKeyStatus, error)
	Add(hostname string, key model.HostKeyMaterial) error
}

// HostKeyPrompt is shown when a host key is not yet trusted or has changed.
type HostKeyPrompt struct {
	SessionKey  string
	Host        string
	Type        string
	Fingerprint string
	// Status is HostKeyUnknown for first use or HostKeyChanged when an
	// existing trusted key differs. Known lists the saved primary-known_hosts
	// entries for the changed host so the user can compare fingerprints.
	Status model.HostKeyStatus
	Known  []model.TrustedHostEntry
}

// HostKeyConfirmer asks the user about an unknown or changed host key.
type HostKeyConfirmer interface {
	ConfirmHostKey(ctx context.Context, prompt HostKeyPrompt) (bool, error)
}

// SecretPrompter asks the user for a password or passphrase.
type SecretPrompter interface {
	PromptSecret(ctx context.Context, sessionKey, kind, message string) (string, error)
}

// Transfer types alias the protocol-neutral domain types so application and
// presentation share one vocabulary without exposing an adapter package.
type TransferDirection = domaintransfer.Direction
type TransferState = domaintransfer.State
type TransferProgress = domaintransfer.Progress
type TransferSnapshot = domaintransfer.Snapshot

const (
	TransferDownload  = domaintransfer.Download
	TransferUpload    = domaintransfer.Upload
	TransferPending   = domaintransfer.StatePending
	TransferRunning   = domaintransfer.StateRunning
	TransferRetrying  = domaintransfer.StateRetrying
	TransferSucceeded = domaintransfer.StateSucceeded
	TransferFailed    = domaintransfer.StateFailed
	TransferCanceled  = domaintransfer.StateCanceled
)

// TransferOptions carries the normalized transfer settings snapshot.
type TransferOptions struct {
	NoProgressTimeout  time.Duration
	Resume             bool
	TempRetentionDays  int
	PersistenceMode    string
	AutoConcurrency    bool
	PerFileConcurrency int
	PacketSize         int
	LocalBufferSize    int
	MemoryBudgetBytes  int64
	MaxGlobalRequests  int
	CompatibilityMode  string
	MaxConcurrentFiles int
	ConnectionMode     string
}

// TransferRequest describes one upload or download task.
type TransferRequest struct {
	ID                      string
	Direction               TransferDirection
	LocalPath               string
	RemotePath              string
	MaxRetries              int
	RetryDelay              time.Duration
	Overwrite               bool
	Options                 TransferOptions
	OnProgress              func(TransferProgress)
	OnCompatibilityFallback func()
}

// TransferTask is one running transfer state machine.
type TransferTask interface {
	Start(ctx context.Context) error
	Retry(ctx context.Context) error
	Cancel()
	Wait(ctx context.Context) (TransferSnapshot, error)
	Snapshot() TransferSnapshot
	Error() error
}

// TransferEngine creates tasks for one local root and remote filesystem.
type TransferEngine interface {
	Root() string
	LocalPath(rel string) (string, error)
	NewTask(req TransferRequest) (TransferTask, error)
	Delete(ctx context.Context, remotePath string, recursive bool) error
}

// TransferPort creates transfer engines over a protocol-neutral RemoteFS.
type TransferPort interface {
	NewEngine(root string, remote RemoteFS) (TransferEngine, error)
}

// TunnelSnapshot is a view-model-friendly tunnel observation.
type TunnelSnapshot struct {
	ID        string
	ProfileID string
	Name      string
	Protocol  string
	Listen    string
	Target    string
	State     string
	Error     string
	Conns     int
}

// TunnelConfig describes one local, remote or SOCKS5 tunnel.
type TunnelConfig struct {
	ID             string
	ProfileID      string
	Name           string
	Protocol       string
	ListenHost     string
	ListenPort     int
	TargetHost     string
	TargetPort     int
	ConfirmExposed bool
}

// TunnelManager owns tunnels on one SSH transport.
type TunnelManager interface {
	Start(ctx context.Context, cfg TunnelConfig) (TunnelSnapshot, error)
	Stop(id string) error
	Close() error
	Snapshots() []TunnelSnapshot
}

// TunnelPort creates tunnel managers on an SSH transport.
type TunnelPort interface {
	NewManager(transport SSHTransport) (TunnelManager, error)
}
