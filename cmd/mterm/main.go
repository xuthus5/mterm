// Command mterm is the composition root for the mterm desktop application.
package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"

	"mterm/internal/application"
	"mterm/internal/infrastructure/configimport"
	"mterm/internal/infrastructure/credential"
	"mterm/internal/infrastructure/fileperm"
	"mterm/internal/infrastructure/hostkey"
	keyring "mterm/internal/infrastructure/keyring"
	"mterm/internal/infrastructure/localshell"
	"mterm/internal/infrastructure/logx"
	"mterm/internal/infrastructure/sessionimport"
	"mterm/internal/infrastructure/sessionmarker"
	sftpx "mterm/internal/infrastructure/sftp"
	sshx "mterm/internal/infrastructure/ssh"
	store "mterm/internal/infrastructure/store/bbolt"
	"mterm/internal/infrastructure/terminalx"
	"mterm/internal/infrastructure/transfer"
	"mterm/internal/infrastructure/tunnel"
	presentation "mterm/internal/presentation/app"
	"mterm/internal/presentation/theme"
)

func main() {
	var cleanup func() error
	err := presentation.Run(func() (presentation.Dependencies, error) {
		deps, closeFn, err := buildDependencies()
		cleanup = closeFn
		return deps, err
	})
	if cleanup != nil {
		if closeErr := cleanup(); closeErr != nil {
			log.Printf("close dependencies: %v", closeErr)
		}
	}
	if err != nil {
		log.Fatal(err)
	}
}

func buildDependencies() (presentation.Dependencies, func() error, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return presentation.Dependencies{}, nil, fmt.Errorf("定位用户数据目录: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return presentation.Dependencies{}, nil, fmt.Errorf("创建数据目录: %w", err)
	}
	st, err := store.Open(filepath.Join(dir, "mterm.db"))
	if err != nil {
		return presentation.Dependencies{}, nil, err
	}
	mygo.App.SetWindowStateStore(st)

	var logCloser func() error
	if lw, err := logx.New(filepath.Join(dir, "mterm.log"), 1<<20, 3); err != nil {
		log.Printf("open diagnostic log: %v", err)
	} else {
		logCloser = lw.Close
		log.SetOutput(lw)
	}
	cleanup := func() error {
		var closeErr error
		if logCloser != nil {
			closeErr = errors.Join(closeErr, logCloser())
		}
		closeErr = errors.Join(closeErr, st.Close())
		return closeErr
	}

	knownPath := filepath.Join(dir, "known_hosts")
	var knownCompat []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		systemKnownHosts := filepath.Join(home, ".ssh", "known_hosts")
		if systemKnownHosts != knownPath {
			knownCompat = []string{systemKnownHosts}
		}
	}
	if _, err := os.Stat(knownPath); err == nil {
		_, _ = fileperm.EnsurePrivateFile(knownPath, true)
	}

	services := application.NewServices(application.ServicesDeps{
		Hosts: st, Groups: st, Identities: st, Settings: st, Sessions: st,
		History: st, Macros: st, Tunnels: st, Credentials: st,
		WindowState: store.ModelWindowStateRepository{Store: st}, Imports: st,
		Keyring:      keyring.New(),
		KeyFiles:     credential.NewAdapter(),
		SSH:          sshx.NewAdapter(),
		SFTP:         sftpx.NewAdapter(),
		Transfer:     transfer.NewPortAdapter(),
		Tunnel:       tunnel.NewAdapter(),
		Shell:        localshell.NewAdapter(),
		HostKeyStore: hostkey.NewStore(knownPath, knownCompat),
		SSHConfig:    configimport.NewAdapter(),
		SessionCSV:   sessionimport.NewAdapter(),
	})
	if services == nil || services.Connections == nil {
		_ = cleanup()
		return presentation.Dependencies{}, nil, errors.New("初始化应用服务失败")
	}

	deps := presentation.Dependencies{
		Services: services,
		TerminalPortFactory: func(dark func() bool) application.TerminalPort {
			return terminalx.NewNativePort(func(bool) *terminal.Theme {
				return theme.NewYorkTerminal(dark())
			})
		},
		CommandCapture: func(conn io.ReadWriteCloser, on func(string)) io.ReadWriteCloser {
			return terminalx.NewCommandCapture(conn, on)
		},
		SessionMarker: sessionmarker.New(filepath.Join(dir, sessionmarker.FileName)),
	}
	return deps, cleanup, nil
}
