package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"mterm/internal/domain"
	"mterm/internal/domain/ai"
	"mterm/internal/domain/model"
)

const defaultOpsSessionIdleTimeout = 2 * time.Minute

type opsPoolDial struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	waiters int
	client  SSHClient
	err     error
}

type opsPoolEntry struct {
	hostID     string
	generation uint64
	client     SSHClient
	dialing    *opsPoolDial
	leases     int
	idle       *time.Timer
	closing    bool
}

// OpsSessionPool owns independent background SSH clients keyed by host ID.
// It is shared by MCP remote exec, SFTP and background tunnels and never
// touches an interactive terminal's channel.
type OpsSessionPool struct {
	ssh         SSHPort
	credentials *CredentialService
	identities  *IdentityService
	hostKeys    *HostKeyService
	hosts       *HostService
	settings    *SettingsService
	idleTimeout time.Duration

	mu           sync.Mutex
	entries      map[string]*opsPoolEntry
	nextGen      uint64
	shuttingDown bool
	workers      sync.WaitGroup
	closing      sync.WaitGroup
}

func NewOpsSessionPool(
	ssh SSHPort,
	credentials *CredentialService,
	identities *IdentityService,
	hostKeys *HostKeyService,
	hosts *HostService,
	settings *SettingsService,
	idleTimeout time.Duration,
) *OpsSessionPool {
	if idleTimeout <= 0 {
		idleTimeout = defaultOpsSessionIdleTimeout
	}
	return &OpsSessionPool{
		ssh: ssh, credentials: credentials, identities: identities, hostKeys: hostKeys,
		hosts: hosts, settings: settings, idleTimeout: idleTimeout,
		entries: map[string]*opsPoolEntry{},
	}
}

func (s *OpsSessionPool) SetIdleTimeout(timeout time.Duration) {
	if s == nil {
		return
	}
	if timeout <= 0 {
		timeout = defaultOpsSessionIdleTimeout
	}
	s.mu.Lock()
	s.idleTimeout = timeout
	s.mu.Unlock()
}

func (s *OpsSessionPool) hostFor(hostID string) (model.Host, error) {
	if s == nil || s.hosts == nil {
		return model.Host{}, errors.New("主机服务未配置")
	}
	host, err := s.hosts.Get(hostID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return model.Host{}, &ToolCallError{
				Code: ai.ErrCodeHostNotFound, Message: "主机不存在: " + hostID, Cause: err,
			}
		}
		return model.Host{}, err
	}
	return host, nil
}

func waitForPoolDial(ctx context.Context, flight *opsPoolDial) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-flight.done:
		return flight.err
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// Acquire returns one leased background SSH client for hostID. Release must
// be called exactly once when the operation using it finishes.
func (s *OpsSessionPool) Acquire(ctx context.Context, hostID string) (SSHClient, func(), error) {
	if s == nil || s.ssh == nil {
		return nil, nil, errors.New("后台 SSH 适配器未配置")
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return nil, nil, NewToolCallError(ai.ErrCodeInvalidArgument, "主机 ID 为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, context.Cause(ctx)
		}
		host, err := s.hostFor(hostID)
		if err != nil {
			return nil, nil, err
		}

		s.mu.Lock()
		if s.shuttingDown {
			s.mu.Unlock()
			return nil, nil, errors.New("后台连接池已关闭")
		}
		entry := s.entries[hostID]
		if entry != nil && entry.client != nil {
			entry.leases++
			if entry.idle != nil {
				entry.idle.Stop()
				entry.idle = nil
			}
			gen := entry.generation
			client := entry.client
			s.mu.Unlock()
			return client, s.releaseFunc(hostID, gen, client), nil
		}
		if entry != nil && entry.dialing != nil {
			flight := entry.dialing
			flight.waiters++
			s.mu.Unlock()
			waitErr := waitForPoolDial(ctx, flight)
			s.mu.Lock()
			flight.waiters--
			if ctx.Err() != nil && flight.waiters == 0 && s.entries[hostID] == entry && entry.dialing == flight {
				delete(s.entries, hostID)
				entry.dialing = nil
				flight.cancel()
			}
			s.mu.Unlock()
			if ctx.Err() != nil {
				return nil, nil, context.Cause(ctx)
			}
			if waitErr != nil {
				return nil, nil, waitErr
			}
			continue
		}

		s.nextGen++
		gen := s.nextGen
		dialCtx, cancel := context.WithCancel(context.Background())
		flight := &opsPoolDial{ctx: dialCtx, cancel: cancel, done: make(chan struct{}), waiters: 1}
		entry = &opsPoolEntry{hostID: hostID, generation: gen, dialing: flight}
		s.entries[hostID] = entry
		s.workers.Add(1)
		s.mu.Unlock()

		go func(host model.Host, entry *opsPoolEntry, flight *opsPoolDial) {
			defer s.workers.Done()
			s.runDial(host, entry, flight)
		}(host, entry, flight)

		waitErr := waitForPoolDial(ctx, flight)
		s.mu.Lock()
		flight.waiters--
		if ctx.Err() != nil && flight.waiters == 0 && s.entries[hostID] == entry && entry.dialing == flight {
			delete(s.entries, hostID)
			entry.dialing = nil
			flight.cancel()
		}
		s.mu.Unlock()
		if ctx.Err() != nil {
			return nil, nil, context.Cause(ctx)
		}
		if waitErr != nil {
			return nil, nil, waitErr
		}
	}
}

func (s *OpsSessionPool) runDial(host model.Host, entry *opsPoolEntry, flight *opsPoolDial) {
	var client SSHClient
	var err error
	if flight.ctx.Err() == nil {
		client, err = s.dialClient(flight.ctx, host)
	} else {
		err = context.Cause(flight.ctx)
	}

	s.mu.Lock()
	flight.client = client
	flight.err = err
	keep := false
	if s.entries[entry.hostID] == entry && entry.dialing == flight && !s.shuttingDown {
		entry.dialing = nil
		if err == nil && client != nil {
			entry.client = client
			keep = true
			// No caller may have acquired the client yet (for example when a
			// waiter's context was cancelled concurrently with dial success).
			// Start the idle timer here so that such a client is still cleaned
			// up instead of remaining pooled forever.
			s.scheduleIdleLocked(entry)
		} else {
			delete(s.entries, entry.hostID)
		}
	}
	close(flight.done)
	s.mu.Unlock()
	if client != nil && !keep {
		_ = client.Close()
	}
}

func (s *OpsSessionPool) releaseFunc(hostID string, generation uint64, client SSHClient) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			entry := s.entries[hostID]
			if entry == nil || entry.generation != generation || !sameValue(entry.client, client) {
				s.mu.Unlock()
				return
			}
			if entry.leases > 0 {
				entry.leases--
			}
			if entry.leases == 0 && !s.shuttingDown {
				s.scheduleIdleLocked(entry)
			}
			s.mu.Unlock()
		})
	}
}

func (s *OpsSessionPool) scheduleIdleLocked(entry *opsPoolEntry) {
	if entry == nil || entry.client == nil || entry.leases != 0 || s.shuttingDown {
		return
	}
	if entry.idle != nil {
		entry.idle.Stop()
		entry.idle = nil
	}
	timeout := s.idleTimeout
	if timeout <= 0 {
		timeout = defaultOpsSessionIdleTimeout
	}
	hostID := entry.hostID
	generation := entry.generation
	client := entry.client
	entry.idle = time.AfterFunc(timeout, func() {
		s.expireIdle(hostID, generation, client)
	})
}

func (s *OpsSessionPool) expireIdle(hostID string, generation uint64, client SSHClient) {
	s.mu.Lock()
	entry := s.entries[hostID]
	if entry == nil || entry.generation != generation || entry.leases != 0 || entry.closing || !sameValue(entry.client, client) {
		s.mu.Unlock()
		return
	}
	// Keep the entry counted until Close finishes, so a zero EntryCount is a
	// real cleanup guarantee. New callers may replace the map entry while the
	// old client is closing; the generation/identity check below then leaves
	// the replacement untouched.
	entry.closing = true
	entry.client = nil
	entry.idle = nil
	s.closing.Add(1)
	s.mu.Unlock()
	_ = client.Close()
	s.closing.Done()
	s.mu.Lock()
	if s.entries[hostID] == entry {
		delete(s.entries, hostID)
	}
	s.mu.Unlock()
}

func (s *OpsSessionPool) drainEntriesLocked() ([]SSHClient, []*opsPoolDial) {
	var clients []SSHClient
	var dials []*opsPoolDial
	for hostID, entry := range s.entries {
		delete(s.entries, hostID)
		if entry.idle != nil {
			entry.idle.Stop()
			entry.idle = nil
		}
		if entry.dialing != nil {
			dials = append(dials, entry.dialing)
			entry.dialing = nil
		}
		if entry.client != nil {
			clients = append(clients, entry.client)
			entry.client = nil
		}
	}
	return clients, dials
}

// InvalidateHosts cancels and closes background clients for removed hosts.
func (s *OpsSessionPool) InvalidateHosts(ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	s.mu.Lock()
	var clients []SSHClient
	var dials []*opsPoolDial
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		entry := s.entries[id]
		if entry == nil {
			continue
		}
		delete(s.entries, id)
		if entry.idle != nil {
			entry.idle.Stop()
			entry.idle = nil
		}
		if entry.dialing != nil {
			dials = append(dials, entry.dialing)
			entry.dialing = nil
		}
		if entry.client != nil {
			clients = append(clients, entry.client)
			entry.client = nil
		}
	}
	s.mu.Unlock()
	for _, flight := range dials {
		flight.cancel()
	}
	for _, client := range clients {
		_ = client.Close()
	}
	s.closing.Wait()
}

// CloseAll releases every idle or leased background client while leaving the
// pool usable for a later MCP server start.
func (s *OpsSessionPool) CloseAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	clients, dials := s.drainEntriesLocked()
	s.mu.Unlock()
	for _, flight := range dials {
		flight.cancel()
	}
	for _, client := range clients {
		_ = client.Close()
	}
	s.closing.Wait()
}

// Shutdown releases everything and permanently rejects new acquisitions.
func (s *OpsSessionPool) Shutdown() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.shuttingDown = true
	clients, dials := s.drainEntriesLocked()
	s.mu.Unlock()
	for _, flight := range dials {
		flight.cancel()
	}
	for _, client := range clients {
		_ = client.Close()
	}
	s.workers.Wait()
	s.closing.Wait()
}

// EntryCount reports live background host entries (diagnostics/tests).
func (s *OpsSessionPool) EntryCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func (s *OpsSessionPool) dialClient(ctx context.Context, host model.Host) (SSHClient, error) {
	if strings.TrimSpace(host.Addr) == "" {
		return nil, errors.New("主机地址为空")
	}
	cfg := model.DefaultSettings()
	if s.settings != nil {
		if current, err := s.settings.Get(); err == nil {
			cfg = current
		}
	}
	connectSecs := cfg.ConnectSecs
	if connectSecs < 3 || connectSecs > 120 {
		connectSecs = model.DefaultSettings().ConnectSecs
	}
	keepaliveSecs := cfg.KeepaliveSecs
	if keepaliveSecs < 0 || keepaliveSecs > 600 {
		keepaliveSecs = model.DefaultSettings().KeepaliveSecs
	}
	keepaliveFails := cfg.KeepaliveFails
	if keepaliveFails < 1 || keepaliveFails > 100 {
		keepaliveFails = model.DefaultSettings().KeepaliveFails
	}
	sessionKey := "ai-bg:" + host.ID
	credentialID := host.ID
	password := ""
	passphrase := ""
	if s.credentials != nil {
		password = s.credentials.Resolve(sessionKey, credentialID, "", "#password")
	}
	if host.Auth == model.AuthPassword && password == "" {
		return nil, &ToolCallError{
			Code:    ai.ErrCodeInternalError,
			Message: fmt.Sprintf("主机 %s 没有已保存密码，无法自动执行；请在 mterm 中连接并保存凭据", host.Label()),
		}
	}
	if host.Auth == model.AuthKey && s.credentials != nil {
		passphrase = s.credentials.Resolve(sessionKey, credentialID, "#passphrase", "#passphrase")
	}
	identity := ""
	if s.identities != nil {
		identity = s.identities.IdentityFor(host)
	}
	certificate := ""
	if host.Auth == model.AuthKey && s.identities != nil {
		value, err := s.identities.CertificateFor(host)
		if err != nil {
			return nil, err
		}
		certificate = value
	}
	var verifier HostKeyVerifier
	if s.hostKeys != nil {
		verifier = s.hostKeys.StrictVerifier(sessionKey)
	}
	timeout := time.Duration(connectSecs) * time.Second
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := s.ssh.DialClient(dialCtx, SSHRequest{
		Host: host, Password: password, Passphrase: passphrase,
		Identity: identity, Certificate: certificate, HostKey: verifier,
		Agent: true, Timeout: timeout,
		Keepalive:      time.Duration(keepaliveSecs) * time.Second,
		KeepaliveFails: keepaliveFails,
	})
	if err != nil {
		if ClassifySSHError(err) == "auth" && s.credentials != nil {
			s.credentials.ClearSession(sessionKey)
			if host.ID != "" {
				s.credentials.ClearSession(host.ID)
				switch host.Auth {
				case model.AuthPassword:
					s.credentials.DeleteHostSuffix(host.ID, "#password")
				case model.AuthKey:
					s.credentials.DeleteHostSuffix(host.ID, "#passphrase")
				}
			}
		}
		return nil, err
	}
	return client, nil
}
