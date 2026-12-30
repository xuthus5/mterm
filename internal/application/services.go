package application

import (
	"io"
	"time"

	"mterm/internal/domain/model"
)

// ServicesDeps is the complete dependency set assembled by the composition
// root. Every implementation is supplied from outside the application layer.
type ServicesDeps struct {
	Hosts       HostRepository
	Groups      GroupRepository
	Identities  IdentityRepository
	Settings    SettingsRepository
	Sessions    SessionRepository
	History     HistoryRepository
	Macros      MacroRepository
	Tunnels     TunnelRepository
	Credentials CredentialRepository
	WindowState WindowStateRepository
	Imports     ImportRepository
	Audit       AIAuditRepository

	Keyring              Keyring
	KeyFiles             KeyFilePort
	SSH                  SSHPort
	SFTP                 SFTPPort
	Transfer             TransferPort
	Terminal             TerminalPort
	Shell                ShellPort
	HostKeyStore         HostKeyStore
	HostKeyConfirmer     HostKeyConfirmer
	SecretPrompter       SecretPrompter
	SSHConfig            SSHConfigPort
	SessionCSV           SessionCSVPort
	Tunnel               TunnelPort
	RemoteExec           RemoteExecPort
	MCPServer            MCPServerPort
	AssistantModel       AssistantModelPort
	AISessionIdleTimeout time.Duration
	CommandCapture       func(io.ReadWriteCloser, string, func(string)) io.ReadWriteCloser
	ConnectionHooks      ConnectionHooks
	PluginManager        PluginManagerPort
}

// Services groups the application use cases used by the presentation layer.
type Services struct {
	Hosts          *HostService
	Groups         *GroupService
	Identities     *IdentityService
	Settings       *SettingsService
	Sessions       *SessionService
	History        *HistoryService
	Macros         *MacroService
	MacroGroups    *MacroGroupService
	Credentials    *CredentialService
	HostKeys       *HostKeyService
	Connections    *ConnectionManager
	SFTP           SFTPPort
	Transfer       *TransferService
	TunnelProfiles *TunnelProfileService
	Tunnels        *TunnelService
	Shell          ShellPort
	Imports        *ImportService
	AI             *AIService
	Policy         *PolicyService
	Approval       *ApprovalService
	Audit          *AuditService
	Ops            *OpsService
	Assistant      *AssistantService
	Plugins        *PluginService
	SessionRead    *SessionReadService
	TerminalInsert *SessionTerminalService
}

func NewServices(deps ServicesDeps) *Services {
	settings := NewSettingsService(deps.Settings)
	credentials := NewCredentialService(deps.Credentials, deps.Keyring)
	identities := NewIdentityService(deps.Identities, deps.KeyFiles)
	groups := NewGroupService(deps.Groups, deps.Hosts)
	hosts := NewHostService(deps.Hosts, deps.Groups, deps.Identities, deps.Credentials)
	hostKeys := NewHostKeyService(deps.HostKeyStore, deps.HostKeyConfirmer)
	sessions := NewSessionService(deps.Sessions)
	history := NewHistoryService(deps.History, settings)
	settings.AddSaveListener(func(old, new model.Settings) {
		if old.HistoryMaxEntries != new.HistoryMaxEntries {
			_ = history.Trim()
		}
	})
	macroGroups := NewMacroGroupService(deps.Macros)
	macros := NewMacroService(deps.Macros, macroGroups)
	connections := NewConnectionManager(ConnectionManagerDeps{
		SSH: deps.SSH, Terminals: deps.Terminal, Credentials: credentials, Settings: settings,
		HostKeys: hostKeys, Hosts: hosts, Identities: identities, Prompter: deps.SecretPrompter,
		Shell: deps.Shell, CommandCapture: deps.CommandCapture, Hooks: deps.ConnectionHooks,
	})
	tunnels := NewTunnelService(deps.Tunnel, connections)
	tunnelProfiles := NewTunnelProfileService(deps.Tunnels, hosts)
	imports := NewImportService(deps.Imports, deps.SSHConfig, deps.SessionCSV, hosts, groups, identities, credentials)
	transfers := NewTransferService(settings, connections, credentials, hosts, identities, hostKeys, deps.SSH, deps.SFTP, deps.Transfer, deps.SecretPrompter)
	aiService := NewAIService(AIServiceDeps{
		Settings: settings, Credentials: credentials,
		Hosts: hosts, Groups: groups, Identities: identities, Sessions: connections,
		History: history, HostKeys: hostKeys, TunnelProfiles: tunnelProfiles, Tunnels: tunnels,
		AuditRepo: deps.Audit, SSH: deps.SSH, SFTP: deps.SFTP, Tunnel: deps.Tunnel,
		RemoteExec: deps.RemoteExec, IdleTimeout: deps.AISessionIdleTimeout,
	})
	assistant := NewAssistantService(aiService, settings, credentials, deps.AssistantModel)
	sessionRead := NewSessionReadService(connections, deps.RemoteExec)
	terminalInsert := NewSessionTerminalService(connections)
	pluginsService := NewPluginService(deps.PluginManager)
	if deps.MCPServer != nil {
		aiService.SetMCPServerRuntime(deps.MCPServer)
	}
	settings.AddSaveListener(aiService.HandleSettingsSaved)
	hosts.AddRemovalListener(aiService.Ops().InvalidateHosts)
	groups.AddHostRemovalListener(aiService.Ops().InvalidateHosts)
	return &Services{
		Hosts: hosts, Groups: groups, Identities: identities, Settings: settings,
		Sessions: sessions, History: history, Macros: macros, MacroGroups: macroGroups, Credentials: credentials,
		HostKeys: hostKeys, Connections: connections,
		SFTP: deps.SFTP, Transfer: transfers, TunnelProfiles: tunnelProfiles, Tunnels: tunnels,
		Shell: deps.Shell, Imports: imports,
		AI: aiService, Policy: aiService.Policy(), Approval: aiService.Approval(),
		Audit: aiService.Audit(), Ops: aiService.Ops(),
		Assistant: assistant, Plugins: pluginsService, SessionRead: sessionRead, TerminalInsert: terminalInsert,
	}
}
