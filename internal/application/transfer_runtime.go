package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"mterm/internal/domain/model"
	domaintransfer "mterm/internal/domain/transfer"
)

// TransferRemoteRequest describes one transfer plan's shared transport
// decision. Shared borrows the interactive SSH transport; Dedicated owns an
// independent SSH client.
type TransferRemoteRequest struct {
	SessionKey string
	TabKey     string
	Dedicated  bool
	PacketSize int
	Shared     SSHTransport
	Target     *dedicatedTransferTarget
}

type dedicatedTransferTarget struct {
	sessionKey     string
	tabKey         string
	host           model.Host
	password       string
	passphrase     string
	identity       string
	certificate    string
	connectTimeout time.Duration
	keepalive      time.Duration
	keepaliveFails int
}

type transferPoolDial struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	waiters int
	client  SSHClient
	err     error
}

// RemoteOpenFunc optionally replaces the SFTP-opening transport for tests or
// embedding.
type RemoteOpenFunc func(context.Context, TransferRemoteRequest) (RemoteFS, error)

// TransferRemotePool owns the transport shared by all files in one transfer
// plan. Every task still opens its own SFTP subsystem so cancellation or a
// stalled request can be torn down without disturbing other files or the
// user's terminal channel.
type TransferRemotePool struct {
	mu         sync.Mutex
	request    TransferRemoteRequest
	refs       int
	dedicated  SSHClient
	dialing    *transferPoolDial
	dial       func(context.Context) (SSHClient, error)
	openRemote RemoteOpenFunc
	sftp       SFTPPort
}

func newTransferRemotePool(sftp SFTPPort, request TransferRemoteRequest, dial func(context.Context) (SSHClient, error), openRemote RemoteOpenFunc) *TransferRemotePool {
	return &TransferRemotePool{sftp: sftp, request: request, dial: dial, openRemote: openRemote}
}

func (p *TransferRemotePool) retain() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.refs++
	p.mu.Unlock()
}

func (p *TransferRemotePool) release() {
	if p == nil {
		return
	}
	var client SSHClient
	p.mu.Lock()
	if p.refs > 0 {
		p.refs--
	}
	if p.refs == 0 {
		client = p.dedicated
		p.dedicated = nil
		if p.dialing != nil {
			flight := p.dialing
			p.dialing = nil
			flight.cancel()
		}
	}
	p.mu.Unlock()
	if client != nil {
		_ = client.Close()
	}
}

func (p *TransferRemotePool) newRemote(packetSize int) *LazyRemote {
	if p == nil {
		return nil
	}
	p.retain()
	return &LazyRemote{pool: p, packetSize: packetSize}
}

func (p *TransferRemotePool) runDedicatedDial(flight *transferPoolDial, dial func(context.Context) (SSHClient, error)) {
	client, err := dial(flight.ctx)
	flight.cancel()
	p.mu.Lock()
	activated := p.dialing == flight
	if activated {
		p.dialing = nil
	}
	flight.client = client
	flight.err = err
	keep := false
	if activated && err == nil && client != nil && p.refs > 0 && p.dedicated == nil {
		p.dedicated = client
		keep = true
	}
	close(flight.done)
	p.mu.Unlock()
	if err == nil && !keep && client != nil {
		_ = client.Close()
	}
}

func (p *TransferRemotePool) dedicatedClient(ctx context.Context) (SSHClient, bool, error) {
	if p == nil {
		return nil, false, errors.New("缺少传输连接池")
	}
	for {
		p.mu.Lock()
		if p.dedicated != nil {
			client := p.dedicated
			p.mu.Unlock()
			return client, true, nil
		}
		if p.dial == nil {
			p.mu.Unlock()
			return nil, false, errors.New("缺少传输连接池")
		}
		flight := p.dialing
		if flight == nil {
			dialCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
			flight = &transferPoolDial{ctx: dialCtx, cancel: cancel, done: make(chan struct{})}
			p.dialing = flight
			dial := p.dial
			go p.runDedicatedDial(flight, dial)
		}
		flight.waiters++
		p.mu.Unlock()

		select {
		case <-ctx.Done():
			cause := context.Cause(ctx)
			p.mu.Lock()
			flight.waiters--
			if flight.waiters == 0 && p.dialing == flight {
				p.dialing = nil
				flight.cancel()
			}
			p.mu.Unlock()
			return nil, false, cause
		case <-flight.done:
			p.mu.Lock()
			flight.waiters--
			client := p.dedicated
			err := flight.err
			refs := p.refs
			p.mu.Unlock()
			if client != nil {
				return client, false, nil
			}
			if err != nil {
				return nil, false, err
			}
			if ctx.Err() != nil {
				return nil, false, context.Cause(ctx)
			}
			if refs == 0 {
				return nil, false, context.Canceled
			}
		}
	}
}

func (p *TransferRemotePool) invalidateDedicated(client SSHClient) {
	if p == nil || client == nil {
		return
	}
	p.mu.Lock()
	if !sameValue(p.dedicated, client) {
		p.mu.Unlock()
		return
	}
	p.dedicated = nil
	p.mu.Unlock()
	_ = client.Close()
}

func (p *TransferRemotePool) invalidateDedicatedByTransport(transport SSHTransport) {
	if p == nil || transport == nil {
		return
	}
	p.mu.Lock()
	if p.request.Dedicated && p.dedicated != nil && sameValue(p.dedicated.Transport(), transport) {
		owned := p.dedicated
		p.dedicated = nil
		p.mu.Unlock()
		_ = owned.Close()
		return
	}
	p.mu.Unlock()
}

func (p *TransferRemotePool) open(ctx context.Context, packetSize int) (RemoteFS, SSHTransport, error) {
	if p == nil {
		return nil, nil, errors.New("缺少传输连接池")
	}
	p.mu.Lock()
	req := p.request
	openRemote := p.openRemote
	sftp := p.sftp
	p.mu.Unlock()
	req.PacketSize = packetSize
	if openRemote != nil {
		remote, err := openRemote(ctx, req)
		return remote, req.Shared, err
	}
	if req.Dedicated {
		var lastErr error
		for attempt := 0; attempt < 2; attempt++ {
			client, reused, err := p.dedicatedClient(ctx)
			if err != nil {
				if lastErr != nil {
					return nil, nil, errors.Join(lastErr, err)
				}
				return nil, nil, err
			}
			if sftp == nil {
				return nil, nil, errors.New("SFTP 适配器未配置")
			}
			remote, err := sftp.Open(ctx, client.Transport(), packetSize)
			if err == nil {
				return remote, client.Transport(), nil
			}
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			p.invalidateDedicated(client)
			if !reused || ctx.Err() != nil {
				break
			}
		}
		return nil, nil, lastErr
	}
	if req.Shared == nil {
		return nil, nil, errors.New("缺少共享 SSH 传输")
	}
	if sftp == nil {
		return nil, nil, errors.New("SFTP 适配器未配置")
	}
	remote, err := sftp.Open(ctx, req.Shared, packetSize)
	if err != nil {
		return nil, nil, err
	}
	return remote, req.Shared, nil
}

type remoteOpenCall struct {
	done   chan struct{}
	cancel context.CancelFunc
}

// LazyRemote opens a task-scoped SFTP subsystem on first use and can rebuild
// it after a transport failure while preserving the task's retry lifecycle.
type LazyRemote struct {
	mu         sync.Mutex
	pool       *TransferRemotePool
	ctx        context.Context
	generation uint64
	packetSize int
	lease      RemoteFS
	transport  SSHTransport
	opening    *remoteOpenCall
	disposed   bool
}

func (r *LazyRemote) SetContext(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.ctx = ctx
	r.generation++
	opening := r.opening
	r.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
}

func (r *LazyRemote) ForceCompatible() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.packetSize > 32*1024 {
		r.packetSize = 32 * 1024
	}
	lease := r.lease
	r.lease = nil
	r.transport = nil
	opening := r.opening
	r.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
	closeRemoteLease(lease)
}

func closeRemoteLease(lease RemoteFS) error {
	if lease == nil {
		return nil
	}
	if aborter, ok := lease.(interface{ Abort() }); ok {
		aborter.Abort()
	}
	if closer, ok := lease.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}

func (r *LazyRemote) get() (RemoteFS, error) {
	if r == nil {
		return nil, os.ErrClosed
	}
	for {
		r.mu.Lock()
		if r.disposed {
			r.mu.Unlock()
			return nil, os.ErrClosed
		}
		if r.lease != nil {
			lease := r.lease
			r.mu.Unlock()
			return lease, nil
		}
		if r.pool == nil {
			r.mu.Unlock()
			return nil, errors.New("缺少传输连接池")
		}
		base := r.ctx
		if base == nil {
			base = context.Background()
		}
		generation := r.generation
		if r.opening != nil {
			call := r.opening
			r.mu.Unlock()
			select {
			case <-call.done:
				continue
			case <-base.Done():
				return nil, context.Cause(base)
			}
		}
		openCtx, cancel := context.WithCancel(base)
		call := &remoteOpenCall{done: make(chan struct{}), cancel: cancel}
		r.opening = call
		packetSize := r.packetSize
		r.mu.Unlock()

		next, transport, err := r.pool.open(openCtx, packetSize)

		r.mu.Lock()
		if r.opening == call {
			r.opening = nil
		}
		aborted := openCtx.Err() != nil
		close(call.done)
		cancel()
		switch {
		case err != nil:
			r.mu.Unlock()
			return nil, err
		case r.disposed:
			r.mu.Unlock()
			closeRemoteLease(next)
			return nil, os.ErrClosed
		case r.packetSize != packetSize:
			r.mu.Unlock()
			closeRemoteLease(next)
			continue
		case aborted:
			r.mu.Unlock()
			closeRemoteLease(next)
			return nil, context.Cause(openCtx)
		case r.generation != generation:
			r.mu.Unlock()
			closeRemoteLease(next)
			continue
		default:
			r.lease = next
			r.transport = transport
			r.mu.Unlock()
			return next, nil
		}
	}
}

func (r *LazyRemote) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	lease := r.lease
	r.lease = nil
	r.transport = nil
	opening := r.opening
	r.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
	return closeRemoteLease(lease)
}

func (r *LazyRemote) Dispose() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.disposed {
		r.mu.Unlock()
		return nil
	}
	r.disposed = true
	lease := r.lease
	r.lease = nil
	r.transport = nil
	opening := r.opening
	pool := r.pool
	r.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
	err := closeRemoteLease(lease)
	if pool != nil {
		pool.release()
	}
	return err
}

func (r *LazyRemote) AbortTransfer() {
	if r == nil {
		return
	}
	r.mu.Lock()
	lease := r.lease
	r.lease = nil
	r.transport = nil
	opening := r.opening
	r.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
	closeRemoteLease(lease)
}

func (r *LazyRemote) invalidate(failed RemoteFS, err error) {
	if r == nil || err == nil || r.pool == nil || r.pool.sftp == nil || r.pool.sftp.IsLogicalError(err) {
		return
	}
	r.mu.Lock()
	if !sameValue(r.lease, failed) {
		r.mu.Unlock()
		return
	}
	lease := r.lease
	transport := r.transport
	r.lease = nil
	r.transport = nil
	r.mu.Unlock()
	closeRemoteLease(lease)
	if transport != nil && r.pool != nil {
		r.pool.invalidateDedicatedByTransport(transport)
	}
}

func (r *LazyRemote) Lstat(name string) (fs.FileInfo, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	info, err := remote.Lstat(name)
	r.invalidate(remote, err)
	return info, err
}

func (r *LazyRemote) Open(name string) (io.ReadCloser, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	f, err := remote.Open(name)
	r.invalidate(remote, err)
	return f, err
}

func (r *LazyRemote) Create(name string) (io.WriteCloser, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	f, err := remote.Create(name)
	r.invalidate(remote, err)
	return f, err
}

func (r *LazyRemote) CreateExclusive(name string) (io.WriteCloser, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	creator, ok := remote.(interface {
		CreateExclusive(string) (io.WriteCloser, error)
	})
	if !ok {
		return nil, errors.New("远端文件系统不支持独占创建")
	}
	f, err := creator.CreateExclusive(name)
	r.invalidate(remote, err)
	return f, err
}

func (r *LazyRemote) Rename(oldPath, newPath string) error {
	remote, err := r.get()
	if err != nil {
		return err
	}
	err = remote.Rename(oldPath, newPath)
	r.invalidate(remote, err)
	return err
}

func (r *LazyRemote) Remove(name string) error {
	remote, err := r.get()
	if err != nil {
		return err
	}
	err = remote.Remove(name)
	r.invalidate(remote, err)
	return err
}

func (r *LazyRemote) Mkdir(name string, perm fs.FileMode) error {
	remote, err := r.get()
	if err != nil {
		return err
	}
	err = remote.Mkdir(name, perm)
	r.invalidate(remote, err)
	return err
}

func (r *LazyRemote) ReadDir(name string) ([]fs.DirEntry, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	entries, err := remote.ReadDir(name)
	r.invalidate(remote, err)
	return entries, err
}

func (r *LazyRemote) OpenFile(name string, flag int) (io.ReadWriteCloser, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	opener, ok := remote.(interface {
		OpenFile(string, int) (io.ReadWriteCloser, error)
	})
	if !ok {
		return nil, errors.New("远端文件系统不支持 OpenFile")
	}
	f, err := opener.OpenFile(name, flag)
	r.invalidate(remote, err)
	return f, err
}

func (r *LazyRemote) PosixRename(oldPath, newPath string) error {
	remote, err := r.get()
	if err != nil {
		return err
	}
	renamer, ok := remote.(interface{ PosixRename(string, string) error })
	if !ok {
		return errors.New("远端文件系统不支持原子重命名")
	}
	err = renamer.PosixRename(oldPath, newPath)
	r.invalidate(remote, err)
	return err
}

// TransferOptionsFromSettings maps persisted transfer settings to a transfer
// engine options snapshot.
func TransferOptionsFromSettings(t model.TransferSettings) TransferOptions {
	packetKiB := t.SFTPPacketKiB
	if packetKiB != 32 && packetKiB != 64 && packetKiB != 128 {
		packetKiB = 32
	}
	global := t.MaxGlobalRequests
	if global < 16 || global > 1024 {
		global = 256
	}
	perFile := t.MaxRequestsPerFile
	if perFile < 1 || perFile > 256 {
		perFile = 64
	}
	if perFile > global {
		perFile = global
	}
	auto := t.AutoConcurrency
	compat := t.CompatibilityMode
	if compat != model.TransferCompatibilityForce {
		compat = model.TransferCompatibilityAuto
	} else {
		auto = false
		perFile = 1
		packetKiB = 32
	}
	localKiB := t.LocalBufferKiB
	if localKiB < 64 || localKiB > 8192 {
		localKiB = 1024
	}
	memoryMiB := t.MemoryBudgetMiB
	if memoryMiB < 8 || memoryMiB > 512 {
		memoryMiB = 32
	}
	persistence := t.PersistenceMode
	if persistence != model.TransferPersistenceStrict {
		persistence = model.TransferPersistencePerformance
	}
	retention := t.TempRetentionDays
	switch retention {
	case -1, 0, 1, 3, 7, 30:
	default:
		retention = 7
	}
	noProgress := time.Duration(t.NoProgressSecs) * time.Second
	if t.NoProgressSecs < 0 || (t.NoProgressSecs > 0 && t.NoProgressSecs < 30) {
		noProgress = 300 * time.Second
	}
	if t.NoProgressSecs > 3600 {
		noProgress = 300 * time.Second
	}
	maxConcurrent := t.MaxConcurrentFiles
	if maxConcurrent < 1 || maxConcurrent > 16 {
		maxConcurrent = model.DefaultTransferSettings().MaxConcurrentFiles
	}
	return TransferOptions{
		NoProgressTimeout: noProgress, Resume: t.Resume, TempRetentionDays: retention,
		PersistenceMode: persistence, AutoConcurrency: auto, PerFileConcurrency: perFile,
		PacketSize: packetKiB * 1024, LocalBufferSize: localKiB * 1024,
		MemoryBudgetBytes: int64(memoryMiB) << 20, MaxGlobalRequests: global,
		CompatibilityMode:  compat,
		MaxConcurrentFiles: maxConcurrent, ConnectionMode: t.ConnectionMode,
	}
}

// TransferPlanSnapshot captures one immutable plan configuration.
type TransferPlanSnapshot struct {
	Settings model.Settings
	Options  TransferOptions
	Pool     *TransferRemotePool
}

func (s *TransferPlanSnapshot) NewRemote() *LazyRemote {
	if s == nil || s.Pool == nil {
		return nil
	}
	return s.Pool.newRemote(s.Options.PacketSize)
}

// TransferService owns SFTP transfer policy, transport pools, credentials and
// task/engine construction for the application layer.
type TransferService struct {
	settings    *SettingsService
	connections *ConnectionManager
	credentials *CredentialService
	hosts       *HostService
	identities  *IdentityService
	hostKeys    *HostKeyService
	ssh         SSHPort
	sftp        SFTPPort
	transfer    TransferPort
	prompter    SecretPrompter

	mu         sync.Mutex
	openRemote RemoteOpenFunc
}

func NewTransferService(settings *SettingsService, connections *ConnectionManager, credentials *CredentialService, hosts *HostService, identities *IdentityService, hostKeys *HostKeyService, ssh SSHPort, sftp SFTPPort, transfer TransferPort, prompter SecretPrompter) *TransferService {
	return &TransferService{
		settings: settings, connections: connections, credentials: credentials, hosts: hosts,
		identities: identities, hostKeys: hostKeys, ssh: ssh, sftp: sftp, transfer: transfer, prompter: prompter,
	}
}

func (s *TransferService) SetRemoteOpener(fn RemoteOpenFunc) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.openRemote = fn
	s.mu.Unlock()
}

func (s *TransferService) NewEngine(root string, remote RemoteFS) (TransferEngine, error) {
	if s == nil || s.transfer == nil {
		return nil, errors.New("文件传输适配器未配置")
	}
	return s.transfer.NewEngine(root, remote)
}

func (s *TransferService) MaxConcurrentFiles() int {
	if s == nil || s.settings == nil {
		return model.DefaultTransferSettings().MaxConcurrentFiles
	}
	cfg, err := s.settings.Get()
	if err != nil {
		return model.DefaultTransferSettings().MaxConcurrentFiles
	}
	limit := cfg.Transfer.MaxConcurrentFiles
	if limit < 1 || limit > 16 {
		limit = model.DefaultTransferSettings().MaxConcurrentFiles
	}
	return limit
}

// TransferScheduleItem is the scheduling input for one queued file transfer.
type TransferScheduleItem struct {
	ID      string
	State   domaintransfer.State
	Ended   bool
	HasTask bool
}

// PendingStarts applies the bounded file-concurrency policy and returns the
// IDs of pending transfers that should start now.
func (s *TransferService) PendingStarts(items []TransferScheduleItem, limit int) []string {
	if limit <= 0 {
		limit = s.MaxConcurrentFiles()
	}
	running := 0
	for _, item := range items {
		if item.Ended {
			continue
		}
		if item.State == domaintransfer.StateRunning || item.State == domaintransfer.StateRetrying {
			running++
		}
	}
	if running >= limit {
		return nil
	}
	var starts []string
	for _, item := range items {
		if running >= limit {
			break
		}
		if item.Ended || item.State != domaintransfer.StatePending || !item.HasTask {
			continue
		}
		starts = append(starts, item.ID)
		running++
	}
	return starts
}

func (s *TransferService) NewPlanSnapshot(sessionKey, tabKey string, host model.Host) (*TransferPlanSnapshot, error) {
	if s == nil || s.settings == nil {
		return nil, errors.New("文件传输服务未配置")
	}
	settings, err := s.settings.Get()
	if err != nil {
		return nil, err
	}
	options := TransferOptionsFromSettings(settings.Transfer)
	dedicated := settings.Transfer.ConnectionMode == model.TransferConnectionDedicated
	var shared SSHTransport
	if !dedicated && s.connections != nil {
		shared = s.connections.Transport(sessionKey)
	}
	s.mu.Lock()
	openRemote := s.openRemote
	s.mu.Unlock()
	if !dedicated && shared == nil && openRemote == nil {
		return &TransferPlanSnapshot{Settings: settings, Options: options}, nil
	}
	request := TransferRemoteRequest{
		SessionKey: sessionKey, TabKey: tabKey, Dedicated: dedicated,
		PacketSize: options.PacketSize, Shared: shared,
	}
	var dial func(context.Context) (SSHClient, error)
	if dedicated && openRemote == nil {
		if strings.TrimSpace(host.Addr) == "" {
			return nil, errors.New("专用传输目标主机地址为空")
		}
		credentialID := host.ID
		if credentialID == "" {
			credentialID = tabKey
		}
		passphraseSuffix := ""
		if host.Auth == model.AuthKey {
			passphraseSuffix = "#passphrase"
		}
		password := ""
		passphrase := ""
		if s.credentials != nil {
			password = s.credentials.Resolve(sessionKey, credentialID, "", "#password")
			passphrase = s.credentials.Resolve(sessionKey, credentialID, "#passphrase", passphraseSuffix)
		}
		certificate := ""
		if host.Auth == model.AuthKey && s.identities != nil {
			certificate, err = s.identities.CertificateFor(host)
			if err != nil {
				return nil, err
			}
		}
		identity := ""
		if s.identities != nil {
			identity = s.identities.IdentityFor(host)
		}
		connectSecs := settings.ConnectSecs
		if connectSecs < 3 || connectSecs > 120 {
			connectSecs = model.DefaultSettings().ConnectSecs
		}
		keepaliveSecs := settings.KeepaliveSecs
		if keepaliveSecs < 0 || keepaliveSecs > 600 {
			keepaliveSecs = model.DefaultSettings().KeepaliveSecs
		}
		target := &dedicatedTransferTarget{
			sessionKey: sessionKey, tabKey: tabKey, host: host,
			password: password, passphrase: passphrase, identity: identity, certificate: certificate,
			connectTimeout: time.Duration(connectSecs) * time.Second,
			keepalive:      time.Duration(keepaliveSecs) * time.Second,
			keepaliveFails: settings.KeepaliveFails,
		}
		request.Target = target
		dial = func(ctx context.Context) (SSHClient, error) { return s.dialDedicatedClient(ctx, target) }
	}
	return &TransferPlanSnapshot{
		Settings: settings, Options: options,
		Pool: newTransferRemotePool(s.sftp, request, dial, openRemote),
	}, nil
}

func (s *TransferService) dialDedicatedClient(ctx context.Context, target *dedicatedTransferTarget) (SSHClient, error) {
	if target == nil {
		return nil, errors.New("缺少专用传输目标")
	}
	if s == nil || s.ssh == nil {
		return nil, errors.New("SSH 适配器未配置")
	}
	timeout := target.connectTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	prompt := func(kind, message string) (string, error) {
		if s.prompter == nil {
			return "", errors.New("缺少交互式密钥输入适配器")
		}
		value, err := s.prompter.PromptSecret(dialCtx, target.sessionKey, kind, message)
		if err != nil {
			return "", err
		}
		if s.credentials != nil {
			if kind == "passphrase" {
				s.credentials.MemorySet(target.sessionKey+"#passphrase", value)
			} else {
				s.credentials.MemorySet(target.sessionKey, value)
			}
			s.credentials.RememberPrompted(target.host, kind, message, value)
		}
		return value, nil
	}
	password := target.password
	if target.host.Auth == model.AuthPassword && password == "" {
		value, err := prompt("password", fmt.Sprintf("%s@%s 的密码", target.host.User, target.host.Addr))
		if err != nil {
			return nil, err
		}
		password = value
	}
	var verifier HostKeyVerifier
	if s.hostKeys != nil {
		verifier = s.hostKeys.Verifier(target.tabKey)
	}
	client, err := s.ssh.DialClient(dialCtx, SSHRequest{
		Host: target.host, Password: password, Passphrase: target.passphrase,
		Identity: target.identity, Certificate: target.certificate, HostKey: verifier,
		Prompt: prompt, Agent: true, Timeout: timeout,
		Keepalive: target.keepalive, KeepaliveFails: target.keepaliveFails,
	})
	if err != nil {
		if ClassifySSHError(err) == "auth" && s.credentials != nil {
			s.credentials.ClearSession(target.sessionKey)
			if target.host.ID != "" && target.host.ID != target.sessionKey {
				s.credentials.ClearSession(target.host.ID)
			}
			if target.host.ID != "" {
				switch target.host.Auth {
				case model.AuthPassword:
					s.credentials.DeleteHostSuffix(target.host.ID, "#password")
				case model.AuthKey:
					s.credentials.DeleteHostSuffix(target.host.ID, "#passphrase")
				}
			}
		}
		return nil, fmt.Errorf("建立专用传输连接: %w", err)
	}
	return client, nil
}

func sameValue(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return a == b
}
