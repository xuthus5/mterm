// Command mterm is the composition root for the mterm desktop application.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"

	"mterm/internal/application"
	"mterm/internal/buildinfo"
	"mterm/internal/domain/model"
	domainplugin "mterm/internal/domain/plugin"
	"mterm/internal/infrastructure/configimport"
	"mterm/internal/infrastructure/credential"
	"mterm/internal/infrastructure/fileperm"
	"mterm/internal/infrastructure/hostkey"
	keyring "mterm/internal/infrastructure/keyring"
	"mterm/internal/infrastructure/localshell"
	"mterm/internal/infrastructure/logx"
	"mterm/internal/infrastructure/modelapi"
	pluginmanager "mterm/internal/infrastructure/plugins"
	"mterm/internal/infrastructure/sessionimport"
	"mterm/internal/infrastructure/sessionmarker"
	sftpx "mterm/internal/infrastructure/sftp"
	sshx "mterm/internal/infrastructure/ssh"
	store "mterm/internal/infrastructure/store/bbolt"
	"mterm/internal/infrastructure/terminalx"
	"mterm/internal/infrastructure/transfer"
	"mterm/internal/infrastructure/tunnel"
	"mterm/internal/localipc"
	presentation "mterm/internal/presentation/app"
	mcppresentation "mterm/internal/presentation/mcp"
	"mterm/internal/presentation/theme"
)

var (
	version   = "dev"
	commit    = ""
	buildDate = ""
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
	build := buildinfo.Resolve(buildinfo.Input{
		Version: version, PackagedVersion: mygo.App.Version(), Commit: commit, BuildDate: buildDate,
	})
	mygo.App.SetVersion(build.Version)
	var dir string
	var err error
	if override := strings.TrimSpace(os.Getenv("MTERM_USER_DATA")); override != "" {
		dir = override
		mygo.App.SetPath(mygo.PathUserData, override)
	} else {
		dir, err = mygo.App.Path(mygo.PathUserData)
		if err != nil {
			return presentation.Dependencies{}, nil, fmt.Errorf("定位用户数据目录: %w", err)
		}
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
	var services *application.Services
	cleanup := func() error {
		var closeErr error
		if services != nil && services.Plugins != nil {
			closeErr = errors.Join(closeErr, services.Plugins.Close())
		}
		if services != nil && services.Assistant != nil {
			services.Assistant.Close()
		}
		if services != nil && services.AI != nil {
			services.AI.Close()
		}
		if services != nil && services.History != nil {
			services.History.Close()
		}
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

	sshAdapter := sshx.NewAdapter()
	services = application.NewServices(application.ServicesDeps{
		Hosts: st, Groups: st, Identities: st, Settings: st, Sessions: st,
		History: st, Macros: st, Tunnels: st, Credentials: st,
		WindowState: store.ModelWindowStateRepository{Store: st}, Imports: st,
		Audit:          st,
		Keyring:        keyring.New(),
		KeyFiles:       credential.NewAdapter(),
		SSH:            sshAdapter,
		RemoteExec:     sshAdapter,
		AssistantModel: modelapi.NewRouter(),
		SFTP:           sftpx.NewAdapter(),
		Transfer:       transfer.NewPortAdapter(),
		Tunnel:         tunnel.NewAdapter(),
		Shell:          localshell.NewAdapter(),
		HostKeyStore:   hostkey.NewStore(knownPath, knownCompat),
		SSHConfig:      configimport.NewAdapter(),
		SessionCSV:     sessionimport.NewAdapter(),
	})
	if services == nil || services.Connections == nil {
		_ = cleanup()
		return presentation.Dependencies{}, nil, errors.New("初始化应用服务失败")
	}
	ipcConfigPath := filepath.Join(dir, localipc.DefaultFileName)
	services.AI.SetIPCConfigPath(ipcConfigPath)
	mcpRuntime := mcppresentation.New(services.AI,
		mcppresentation.WithVersion(build.Version),
		mcppresentation.WithIPCConfigPath(ipcConfigPath),
	)
	services.AI.SetMCPServerRuntime(mcpRuntime)
	hostVersion := build.Version
	if _, parseErr := domainplugin.ParseVersion(hostVersion); parseErr != nil {
		hostVersion = "0.0.0"
	}
	bundledDir := strings.TrimSpace(os.Getenv("MTERM_PLUGIN_BUNDLED_DIR"))
	if bundledDir == "" {
		if resources, resErr := mygo.App.Path(mygo.PathResources); resErr == nil {
			bundledDir = filepath.Join(resources, "plugins", "official", runtime.GOOS+"-"+runtime.GOARCH)
		}
	}
	hostBridge := pluginmanager.NewHostBridge(services.AI, services.SessionRead, services.TerminalInsert)
	marketURL := strings.TrimSpace(os.Getenv("MTERM_PLUGIN_MARKET_URL"))
	if marketURL == "" {
		marketURL = pluginmanager.DefaultOfficialMarketURL
	}
	pluginManager, err := pluginmanager.NewManager(pluginmanager.Config{
		Root: dir, BundledDir: bundledDir, Target: runtime.GOOS + "-" + runtime.GOARCH,
		HostVersion: hostVersion, Locale: "zh-Hans", Repository: st, HostPort: hostBridge,
		Audit:             func(event application.PluginAuditEvent) { hostBridge.Audit(context.Background(), event) },
		OfficialMarketURL: marketURL,
	})
	if err != nil {
		_ = cleanup()
		return presentation.Dependencies{}, nil, err
	}
	services.Plugins = application.NewPluginService(pluginManager)

	deps := presentation.Dependencies{
		Services: services,
		TerminalPortFactory: func() application.TerminalPort {
			return terminalx.NewNativePort(func(s model.Settings) (light, dark *terminal.Theme, warnings []string) {
				res := theme.ResolveTerminalThemes(s)
				return res.Light, res.Dark, res.Warnings
			})
		},
		CommandCapture: func(conn io.ReadWriteCloser, token string, on func(string)) io.ReadWriteCloser {
			return terminalx.NewCommandCapture(conn, token, on)
		},
		SessionMarker: sessionmarker.New(filepath.Join(dir, sessionmarker.FileName)),
		BuildInfo:     build,
	}
	return deps, cleanup, nil
}
