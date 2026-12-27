package app

import (
	"context"
	"encoding/csv"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mterm/internal/application"
	"mterm/internal/application/fakes"
	"mterm/internal/domain/model"
	"mterm/internal/domain/sessionimport"
	"mterm/internal/domain/sshconfig"
	infratransfer "mterm/internal/infrastructure/transfer"
	"mterm/internal/presentation/theme"
)

type appHarness struct {
	store          *fakes.Store
	ssh            *fakes.SSH
	terminals      *fakes.TerminalPort
	keyFiles       *fakes.KeyFiles
	keyring        *fakes.Keyring
	hostKeys       *fakes.HostKeyStore
	assistantModel *fakes.AssistantModel
	main           *testMainQueue
}

// testMainQueue simulates MyGo's main-thread dispatch without a native event
// loop. Calls made on the test goroutine run inline; calls from connection
// goroutines block until the test drains them with pump. That keeps UI
// signals single-threaded and avoids races in -race runs.
type testMainQueue struct {
	mu     sync.Mutex
	queue  []func()
	mainID uint64
}

func newTestMainQueue() *testMainQueue {
	return &testMainQueue{mainID: testGoroutineID()}
}

func testGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	text := string(buf[:n])
	text = strings.TrimPrefix(text, "goroutine ")
	if i := strings.IndexByte(text, ' '); i >= 0 {
		text = text[:i]
	}
	id, _ := strconv.ParseUint(text, 10, 64)
	return id
}

func (q *testMainQueue) run(fn func()) {
	if testGoroutineID() == q.mainID {
		fn()
		return
	}
	done := make(chan struct{})
	q.mu.Lock()
	q.queue = append(q.queue, func() {
		defer close(done)
		fn()
	})
	q.mu.Unlock()
	<-done
}

func (q *testMainQueue) pump() {
	for {
		q.mu.Lock()
		if len(q.queue) == 0 {
			q.mu.Unlock()
			return
		}
		fn := q.queue[0]
		q.queue = q.queue[1:]
		q.mu.Unlock()
		fn()
	}
}

func (q *testMainQueue) wait(done <-chan struct{}) {
	for {
		q.pump()
		select {
		case <-done:
			q.pump()
			return
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

func newHarnessApp(t *testing.T) (*app, *appHarness) {
	t.Helper()
	return newHarnessAppWithTerminalPort(t, testTerminalPort{})
}

func newHarnessAppWithTerminalPort(t *testing.T, terminalPort application.TerminalPort) (*app, *appHarness) {
	t.Helper()
	if terminalPort == nil {
		terminalPort = testTerminalPort{}
	}
	store := fakes.NewStore()
	mainQueue := newTestMainQueue()
	h := &appHarness{
		store: store, ssh: &fakes.SSH{}, terminals: &fakes.TerminalPort{},
		keyFiles: fakes.NewKeyFiles(), keyring: fakes.NewKeyring(),
		hostKeys:       &fakes.HostKeyStore{Status: model.HostKeyMatch},
		assistantModel: fakes.NewAssistantModel(),
		main:           mainQueue,
	}
	h.ssh.DialFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHConn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	h.ssh.DialClientFunc = func(ctx context.Context, req application.SSHRequest) (application.SSHClient, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	a := newApp()
	a.runOnMain = mainQueue.run
	a.configureServices(application.ServicesDeps{
		Hosts: store, Groups: store, Identities: store, Settings: store, Tunnels: store,
		Sessions: store, History: store, Macros: store, Credentials: store,
		Imports: store, Keyring: h.keyring, KeyFiles: h.keyFiles,
		Audit: store,
		SSH:   h.ssh, Terminal: terminalPort, Shell: fakes.Shell{}, HostKeyStore: h.hostKeys,
		AssistantModel: h.assistantModel,
		SSHConfig:      testSSHConfigPort{}, SessionCSV: testSessionCSVPort{},
		Transfer: infratransfer.NewPortAdapter(),
	})
	a.winW.Set(1280)
	a.winH.Set(800)
	t.Cleanup(func() {
		a.cancelScheduledSessionPersist()
		if a.services != nil && a.services.AI != nil {
			a.services.AI.Close()
		}
		if c := a.connections(); c != nil {
			c.CloseAll()
			done := make(chan struct{})
			go func() {
				c.Wait()
				close(done)
			}()
			mainQueue.wait(done)
		}
		if a.services != nil && a.services.History != nil {
			a.services.History.Close()
		}
		mainQueue.pump()
	})
	return a, h
}

type testTerminalPort struct{}

func (testTerminalPort) Create(spec application.TerminalSpec) (application.Terminal, error) {
	s := spec.Settings
	resolved := theme.ResolveTerminalThemes(s)
	opts := terminal.Options{
		Theme:         resolved.Light,
		DarkTheme:     resolved.Dark,
		Font:          terminal.Font{Family: s.FontFamily, Size: s.FontSize},
		Scrollback:    s.Scrollback,
		NoBlink:       !s.CursorBlink,
		Padding:       terminal.Padding{X: float32(s.PaddingX), Y: float32(s.PaddingY)},
		CopyOnSelect:  terminal.CopyOnSelectNone,
		NoExitMessage: spec.NoExitMessage,
		Conn:          spec.Conn,
		Command:       spec.Command,
		OnTitle:       spec.OnTitle,
		OnDirChange:   spec.OnDirChange,
		OnExit:        spec.OnExit,
		OnFocus:       spec.OnFocus,
		OpenLink:      spec.OpenLink,
	}
	if spec.OnKey != nil {
		opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
			return spec.OnKey(application.TerminalKeyEvent{Modifiers: uint32(mods), Key: uint32(key)})
		}
	}
	if s.CopyOnSelect {
		opts.CopyOnSelect = terminal.CopyOnSelectClipboard
	}
	if s.RightClickAction == model.RightClickPaste {
		opts.RightClick = terminal.RightClickPaste
	} else {
		opts.RightClick = terminal.RightClickContextMenu
	}
	switch s.OSC52Read {
	case model.OSC52Allow:
		opts.ClipboardRead = terminal.ClipboardAllow
	case model.OSC52Ask:
		opts.ClipboardRead = terminal.ClipboardAsk
	default:
		opts.ClipboardRead = terminal.ClipboardDeny
	}
	opts.NoClipboardWrite = s.OSC52Write != model.OSC52Allow
	if spec.OnCopy != nil {
		opts.OnCopy = func(_ string, source terminal.CopySource) {
			spec.OnCopy(source == terminal.CopyProgram)
		}
	}
	if spec.OnSearch != nil {
		opts.OnSearch = func(status terminal.SearchStatus) {
			spec.OnSearch(application.TerminalSearchStatus{
				Text: status.Text, Total: status.Total, Selected: status.Selected, Searching: status.Searching,
			})
		}
	}
	opts.OnClipboardRequest = func(req terminal.ClipboardRequest) {
		if spec.OnOSC52Read == nil {
			req.Deny()
			return
		}
		spec.OnOSC52Read(application.OSC52Request{
			Mimes: append([]string(nil), req.Mimes...), List: req.List, Primary: req.Primary, Text: req.Text,
			Allow: req.Allow, Deny: req.Deny,
		})
	}
	return terminal.New(opts)
}

type testSSHConfigPort struct{}

func (testSSHConfigPort) ParseFile(path, fallbackUser string) (application.SSHConfigPreview, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return application.SSHConfigPreview{}, err
	}
	hosts, diagnostics := sshconfig.Parse(data, fallbackUser)
	return application.SSHConfigPreview{Data: data, Hosts: hosts, Diagnostics: diagnostics}, nil
}

type testSessionCSVPort struct{}

func (testSessionCSVPort) PreviewFile(path string) (sessionimport.Preview, error) {
	records, err := testReadSessionCSV(path)
	if err != nil {
		return sessionimport.Preview{}, err
	}
	return sessionimport.PreviewRecords(records), nil
}

func (testSessionCSVPort) ParseFile(path string, mapping, defaults map[sessionimport.Field]string) ([]sessionimport.ParsedRow, error) {
	records, err := testReadSessionCSV(path)
	if err != nil {
		return nil, err
	}
	return sessionimport.ParseRecords(records, mapping, defaults)
}

func testReadSessionCSV(path string) ([][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(data), "\ufeff")))
	reader.ReuseRecord = false
	records, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, errors.New("CSV 为空")
	}
	for i, header := range records[0] {
		records[0][i] = strings.TrimSpace(strings.TrimPrefix(header, "\ufeff"))
	}
	return records, nil
}

func appCredential(a *app, account string) string {
	if a == nil || a.services == nil {
		return ""
	}
	value, _ := a.services.Credentials.Get(account)
	return value
}

func appHosts(a *app) []model.Host {
	if a == nil || a.services == nil {
		return nil
	}
	hosts, _ := a.services.Hosts.List()
	return hosts
}

func appGroups(a *app) []model.Group {
	if a == nil || a.services == nil {
		return nil
	}
	groups, _ := a.services.Groups.List()
	return groups
}

func appSettings(a *app) model.Settings {
	if a == nil || a.services == nil {
		return model.DefaultSettings()
	}
	cfg, _ := a.services.Settings.Get()
	return cfg
}
