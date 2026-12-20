package store

import (
	"github.com/egoist/mygo"

	"mterm/internal/application"
)

var (
	_ application.HostRepository        = (*Store)(nil)
	_ application.GroupRepository       = (*Store)(nil)
	_ application.IdentityRepository    = (*Store)(nil)
	_ application.SettingsRepository    = (*Store)(nil)
	_ application.SessionRepository     = (*Store)(nil)
	_ application.MacroRepository       = (*Store)(nil)
	_ application.HistoryRepository     = (*Store)(nil)
	_ application.CredentialRepository  = (*Store)(nil)
	_ application.ImportRepository      = (*Store)(nil)
	_ application.TunnelRepository      = (*Store)(nil)
	_ application.WindowStateRepository = ModelWindowStateRepository{}
	_ mygo.WindowStateStore             = (*Store)(nil)
)
