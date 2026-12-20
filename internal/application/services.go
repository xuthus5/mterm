package application

import "io"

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

	Keyring          Keyring
	KeyFiles         KeyFilePort
	SSH              SSHPort
	SFTP             SFTPPort
	Transfer         TransferPort
	Terminal         TerminalPort
	Shell            ShellPort
	HostKeyStore     HostKeyStore
	HostKeyConfirmer HostKeyConfirmer
	SecretPrompter   SecretPrompter
	SSHConfig        SSHConfigPort
	SessionCSV       SessionCSVPort
	Tunnel           TunnelPort
	CommandCapture   func(io.ReadWriteCloser, func(string)) io.ReadWriteCloser
	ConnectionHooks  ConnectionHooks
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
	Credentials    *CredentialService
	HostKeys       *HostKeyService
	Connections    *ConnectionManager
	SFTP           SFTPPort
	Transfer       *TransferService
	TunnelProfiles *TunnelProfileService
	Tunnels        *TunnelService
	Shell          ShellPort
	Imports        *ImportService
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
	macros := NewMacroService(deps.Macros)
	connections := NewConnectionManager(ConnectionManagerDeps{
		SSH: deps.SSH, Terminals: deps.Terminal, Credentials: credentials, Settings: settings,
		HostKeys: hostKeys, Hosts: hosts, Identities: identities, Prompter: deps.SecretPrompter,
		Shell: deps.Shell, CommandCapture: deps.CommandCapture, Hooks: deps.ConnectionHooks,
	})
	tunnels := NewTunnelService(deps.Tunnel, connections)
	tunnelProfiles := NewTunnelProfileService(deps.Tunnels, hosts)
	imports := NewImportService(deps.Imports, deps.SSHConfig, deps.SessionCSV, hosts, groups, identities, credentials)
	transfers := NewTransferService(settings, connections, credentials, hosts, identities, hostKeys, deps.SSH, deps.SFTP, deps.Transfer, deps.SecretPrompter)
	return &Services{
		Hosts: hosts, Groups: groups, Identities: identities, Settings: settings,
		Sessions: sessions, History: history, Macros: macros, Credentials: credentials,
		HostKeys: hostKeys, Connections: connections,
		SFTP: deps.SFTP, Transfer: transfers, TunnelProfiles: tunnelProfiles, Tunnels: tunnels,
		Shell: deps.Shell, Imports: imports,
	}
}
