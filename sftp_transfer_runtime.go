package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync"
	"time"

	pkgSftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"mterm/internal/model"
	"mterm/internal/pane"
	"mterm/internal/sftpx"
	"mterm/internal/sshx"
	"mterm/internal/transfer"
)

type transferRuntime struct {
	mu         sync.Mutex
	limiter    *transfer.Limiter
	limiterKey string
	openRemote func(context.Context, transferRemoteRequest) (fileRemoteFS, error)
}

type transferRemoteRequest struct {
	sessionKey string
	tabKey     string
	dedicated  bool
	packetSize int
	shared     *ssh.Client
	target     *dedicatedTransferTarget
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
	client  *sshx.Client
	err     error
}

// transferRemotePool owns the transport shared by all files in one transfer
// plan. Shared mode borrows the interactive SSH transport; dedicated mode owns
// one independent SSH client. Every task still opens its own SFTP subsystem so
// cancellation or a stalled request can be torn down without disturbing other
// files or the user's terminal channel.
type transferRemotePool struct {
	mu         sync.Mutex
	request    transferRemoteRequest
	refs       int
	dedicated  *sshx.Client
	dialing    *transferPoolDial
	dial       func(context.Context) (*sshx.Client, error)
	openRemote func(context.Context, transferRemoteRequest) (fileRemoteFS, error)
}

func newTransferRemotePool(request transferRemoteRequest, dial func(context.Context) (*sshx.Client, error), openRemote func(context.Context, transferRemoteRequest) (fileRemoteFS, error)) *transferRemotePool {
	return &transferRemotePool{request: request, dial: dial, openRemote: openRemote}
}

func (p *transferRemotePool) retain() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.refs++
	p.mu.Unlock()
}

func (p *transferRemotePool) release() {
	if p == nil {
		return
	}
	var client *sshx.Client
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

func (p *transferRemotePool) newRemote(packetSize int) *lazyTaskRemote {
	if p == nil {
		return nil
	}
	p.retain()
	return &lazyTaskRemote{pool: p, packetSize: packetSize}
}

func (p *transferRemotePool) runDedicatedDial(flight *transferPoolDial, dial func(context.Context) (*sshx.Client, error)) {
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

// dedicatedClient dials the plan's independent SSH transport at most once at
// a time. Waiting tasks keep their own cancellation semantics while a shared
// dial remains useful for the rest of the plan.
func (p *transferRemotePool) dedicatedClient(ctx context.Context) (*sshx.Client, bool, error) {
	if p == nil {
		return nil, false, errors.New(uiT767)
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
			return nil, false, errors.New(uiT767)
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

func (p *transferRemotePool) invalidateDedicated(client *sshx.Client) {
	if p == nil || client == nil {
		return
	}
	p.mu.Lock()
	if p.dedicated != client {
		p.mu.Unlock()
		return
	}
	p.dedicated = nil
	p.mu.Unlock()
	_ = client.Close()
}

func (p *transferRemotePool) invalidateDedicatedByClient(client *ssh.Client) {
	if p == nil || client == nil {
		return
	}
	p.mu.Lock()
	if p.request.dedicated && p.dedicated != nil && p.dedicated.Client() == client {
		owned := p.dedicated
		p.dedicated = nil
		p.mu.Unlock()
		_ = owned.Close()
		return
	}
	p.mu.Unlock()
}

func (p *transferRemotePool) open(ctx context.Context, packetSize int) (fileRemoteFS, *ssh.Client, error) {
	if p == nil {
		return nil, nil, errors.New(uiT767)
	}
	p.mu.Lock()
	req := p.request
	openRemote := p.openRemote
	p.mu.Unlock()
	req.packetSize = packetSize
	if openRemote != nil {
		remote, err := openRemote(ctx, req)
		return remote, req.shared, err
	}
	if req.dedicated {
		var lastErr error
		for attempt := 0; attempt < 2; attempt++ {
			client, reused, err := p.dedicatedClient(ctx)
			if err != nil {
				if lastErr != nil {
					return nil, nil, errors.Join(lastErr, err)
				}
				return nil, nil, err
			}
			remote, err := sftpx.NewWithOptionsContext(ctx, client.Client(), sftpx.Options{PacketSize: packetSize})
			if err == nil {
				return remote, client.Client(), nil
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
	if req.shared == nil {
		return nil, nil, errors.New(uiT766)
	}
	remote, err := sftpx.NewWithOptionsContext(ctx, req.shared, sftpx.Options{PacketSize: packetSize})
	if err != nil {
		return nil, nil, err
	}
	return remote, req.shared, nil
}

type remoteOpenCall struct {
	done   chan struct{}
	cancel context.CancelFunc
}

type lazyTaskRemote struct {
	mu         sync.Mutex
	pool       *transferRemotePool
	ctx        context.Context
	generation uint64
	packetSize int
	lease      fileRemoteFS
	sshClient  *ssh.Client
	opening    *remoteOpenCall
	disposed   bool
}

func (r *lazyTaskRemote) SetContext(ctx context.Context) {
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

func (r *lazyTaskRemote) ForceCompatible() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.packetSize > 32*1024 {
		r.packetSize = 32 * 1024
	}
	lease := r.lease
	r.lease = nil
	r.sshClient = nil
	opening := r.opening
	r.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
	closeRemoteLease(lease)
}

func closeRemoteLease(lease fileRemoteFS) error {
	if lease == nil {
		return nil
	}
	if aborter, ok := lease.(interface{ Abort() }); ok {
		aborter.Abort()
	}
	return lease.Close()
}

func (r *lazyTaskRemote) get() (fileRemoteFS, error) {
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
			return nil, errors.New(uiT767)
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

		next, sshClient, err := r.pool.open(openCtx, packetSize)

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
			r.sshClient = sshClient
			r.mu.Unlock()
			return next, nil
		}
	}
}

func (r *lazyTaskRemote) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	lease := r.lease
	r.lease = nil
	r.sshClient = nil
	opening := r.opening
	r.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
	return closeRemoteLease(lease)
}

// Dispose permanently releases this task's pool reference. Close keeps the
// pool alive so a failed or canceled task can retry and resume.
func (r *lazyTaskRemote) Dispose() error {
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
	r.sshClient = nil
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

// AbortTransfer closes the task's current SFTP subsystem to unblock a stalled
// read/write. The next attempt can lazily open a fresh subsystem on the same
// shared transport.
func (r *lazyTaskRemote) AbortTransfer() {
	if r == nil {
		return
	}
	r.mu.Lock()
	lease := r.lease
	r.lease = nil
	r.sshClient = nil
	opening := r.opening
	r.mu.Unlock()
	if opening != nil {
		opening.cancel()
	}
	closeRemoteLease(lease)
}

func (r *lazyTaskRemote) invalidate(failed fileRemoteFS, err error) {
	if r == nil || err == nil || isRemoteLogicalError(err) {
		return
	}
	r.mu.Lock()
	if r.lease != failed {
		r.mu.Unlock()
		return
	}
	lease := r.lease
	sshClient := r.sshClient
	r.lease = nil
	r.sshClient = nil
	r.mu.Unlock()
	closeRemoteLease(lease)
	if sshClient != nil && r.pool != nil {
		r.pool.invalidateDedicatedByClient(sshClient)
	}
}

func isRemoteLogicalError(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, pkgSftp.ErrSSHFxNoConnection) || errors.Is(err, pkgSftp.ErrSSHFxConnectionLost) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, fs.ErrPermission) || errors.Is(err, os.ErrPermission) ||
		errors.Is(err, fs.ErrExist) || errors.Is(err, os.ErrExist) ||
		errors.Is(err, pkgSftp.ErrSSHFxOpUnsupported) {
		return true
	}
	var status *pkgSftp.StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case 6, 7:
			return false
		default:
			return true
		}
	}
	return false
}

func (r *lazyTaskRemote) Lstat(name string) (fs.FileInfo, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	info, err := remote.Lstat(name)
	r.invalidate(remote, err)
	return info, err
}

func (r *lazyTaskRemote) Open(name string) (io.ReadCloser, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	f, err := remote.Open(name)
	r.invalidate(remote, err)
	return f, err
}

func (r *lazyTaskRemote) Create(name string) (io.WriteCloser, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	f, err := remote.Create(name)
	r.invalidate(remote, err)
	return f, err
}

func (r *lazyTaskRemote) CreateExclusive(name string) (io.WriteCloser, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	creator, ok := remote.(interface {
		CreateExclusive(string) (io.WriteCloser, error)
	})
	if !ok {
		return nil, pkgSftp.ErrSSHFxOpUnsupported
	}
	f, err := creator.CreateExclusive(name)
	r.invalidate(remote, err)
	return f, err
}

func (r *lazyTaskRemote) Rename(oldPath, newPath string) error {
	remote, err := r.get()
	if err != nil {
		return err
	}
	err = remote.Rename(oldPath, newPath)
	r.invalidate(remote, err)
	return err
}

func (r *lazyTaskRemote) Remove(name string) error {
	remote, err := r.get()
	if err != nil {
		return err
	}
	err = remote.Remove(name)
	r.invalidate(remote, err)
	return err
}

func (r *lazyTaskRemote) Mkdir(name string, perm fs.FileMode) error {
	remote, err := r.get()
	if err != nil {
		return err
	}
	err = remote.Mkdir(name, perm)
	r.invalidate(remote, err)
	return err
}

func (r *lazyTaskRemote) ReadDir(name string) ([]fs.DirEntry, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	entries, err := remote.ReadDir(name)
	r.invalidate(remote, err)
	return entries, err
}

func (r *lazyTaskRemote) OpenFile(name string, flag int) (io.ReadWriteCloser, error) {
	remote, err := r.get()
	if err != nil {
		return nil, err
	}
	opener, ok := remote.(interface {
		OpenFile(string, int) (io.ReadWriteCloser, error)
	})
	if !ok {
		return nil, pkgSftp.ErrSSHFxOpUnsupported
	}
	f, err := opener.OpenFile(name, flag)
	r.invalidate(remote, err)
	return f, err
}

func (r *lazyTaskRemote) PosixRename(oldPath, newPath string) error {
	remote, err := r.get()
	if err != nil {
		return err
	}
	renamer, ok := remote.(interface{ PosixRename(string, string) error })
	if !ok {
		return pkgSftp.ErrSSHFxOpUnsupported
	}
	err = renamer.PosixRename(oldPath, newPath)
	r.invalidate(remote, err)
	return err
}

func transferOptionsFromSettings(t model.TransferSettings) transfer.Options {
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
		compat = transfer.CompatibilityAuto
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
	return transfer.Options{
		NoProgressTimeout:  noProgress,
		Resume:             t.Resume,
		TempRetentionDays:  retention,
		PersistenceMode:    persistence,
		AutoConcurrency:    auto,
		PerFileConcurrency: perFile,
		PacketSize:         packetKiB * 1024,
		LocalBufferSize:    localKiB * 1024,
		MemoryBudgetBytes:  int64(memoryMiB) << 20,
		MaxGlobalRequests:  global,
		CompatibilityMode:  compat,
	}
}

type transferPlanSnapshot struct {
	settings model.Settings
	options  transfer.Options
	pool     *transferRemotePool
}

func (a *app) newTransferPlanSnapshot(panel *filePanel) (*transferPlanSnapshot, error) {
	settings := a.settings()
	opts := transferOptionsFromSettings(settings.Transfer)
	opts.Limiter = a.transferLimiterFor(settings.Transfer, opts.PacketSize)
	pool, err := a.newTransferRemotePoolWithSettings(panel, opts, settings)
	if err != nil {
		return nil, err
	}
	return &transferPlanSnapshot{settings: settings, options: opts, pool: pool}, nil
}

func (s *transferPlanSnapshot) newRemote() *lazyTaskRemote {
	if s == nil || s.pool == nil {
		return nil
	}
	return s.pool.newRemote(s.options.PacketSize)
}

func (a *app) transferLimiterFor(t model.TransferSettings, packetSize int) *transfer.Limiter {
	opts := transferOptionsFromSettings(t)
	if packetSize >= 8*1024 && packetSize <= 256*1024 {
		opts.PacketSize = packetSize
	}
	capacity := opts.MaxGlobalRequests
	if byMemory := int(opts.MemoryBudgetBytes / int64(opts.PacketSize)); byMemory < capacity {
		capacity = byMemory
	}
	if capacity < 1 {
		capacity = 1
	}
	key := fmt.Sprintf("%d:%d:%d", opts.MaxGlobalRequests, opts.MemoryBudgetBytes, opts.PacketSize)
	a.transferRuntime.mu.Lock()
	defer a.transferRuntime.mu.Unlock()
	if a.transferRuntime.limiter == nil || a.transferRuntime.limiterKey != key {
		a.transferRuntime.limiter = transfer.NewLimiter(capacity)
		a.transferRuntime.limiterKey = key
	}
	return a.transferRuntime.limiter
}

// newTransferRemotePool captures one immutable transport decision for all
// files in a transfer plan. A single dedicated SSH transport is reused by the
// whole batch, while shared mode borrows the pane's existing SSH transport.
func (a *app) newTransferRemotePool(panel *filePanel, opts transfer.Options) (*transferRemotePool, error) {
	return a.newTransferRemotePoolWithSettings(panel, opts, a.settings())
}

func (a *app) newTransferRemotePoolWithSettings(panel *filePanel, opts transfer.Options, settings model.Settings) (*transferRemotePool, error) {
	if panel == nil {
		return nil, nil
	}
	var shared *ssh.Client
	if conn := a.conns[panel.key]; conn != nil {
		shared = conn.Client()
	}
	dedicated := settings.Transfer.ConnectionMode == model.TransferConnectionDedicated
	a.transferRuntime.mu.Lock()
	openRemote := a.transferRuntime.openRemote
	a.transferRuntime.mu.Unlock()
	if !dedicated && shared == nil && openRemote == nil {
		return nil, nil
	}
	tabKey, _ := pane.Parse(panel.key)
	request := transferRemoteRequest{
		sessionKey: panel.key,
		tabKey:     tabKey,
		dedicated:  dedicated,
		packetSize: opts.PacketSize,
		shared:     shared,
	}
	var dial func(context.Context) (*sshx.Client, error)
	if dedicated && openRemote == nil {
		host, ok := a.hostByKey(tabKey)
		if !ok {
			return nil, errors.New(uiT765)
		}
		credentialID := host.ID
		if credentialID == "" {
			credentialID = tabKey
		}
		certificate, err := a.certificateForConnect(host)
		if err != nil {
			return nil, err
		}
		passphraseSuffix := ""
		if host.Auth == model.AuthKey {
			passphraseSuffix = "#passphrase"
		}
		target := &dedicatedTransferTarget{
			sessionKey:     panel.key,
			tabKey:         tabKey,
			host:           host,
			password:       a.sessionCredential(panel.key, credentialID, "", "#password"),
			passphrase:     a.sessionCredential(panel.key, credentialID, "#passphrase", passphraseSuffix),
			identity:       a.identityFor(host),
			certificate:    certificate,
			connectTimeout: time.Duration(settings.ConnectSecs) * time.Second,
			keepalive:      time.Duration(settings.KeepaliveSecs) * time.Second,
			keepaliveFails: settings.KeepaliveFails,
		}
		request.target = target
		dial = func(ctx context.Context) (*sshx.Client, error) {
			return a.dialDedicatedClient(ctx, target)
		}
	}
	return newTransferRemotePool(request, dial, openRemote), nil
}

func (a *app) dialDedicatedClient(ctx context.Context, target *dedicatedTransferTarget) (*sshx.Client, error) {
	if target == nil {
		return nil, errors.New(uiT767)
	}
	timeout := target.connectTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	password := target.password
	if target.host.Auth == model.AuthPassword && password == "" {
		value, err := a.askPrompt(dialCtx, target.sessionKey, "password", fmt.Sprintf(uiT011, target.host.User, target.host.Addr))
		if err != nil {
			return nil, err
		}
		password = value
	}
	prompt := func(kind, message string) (string, error) {
		return a.askPrompt(dialCtx, target.sessionKey, kind, message)
	}
	client, err := sshx.DialClient(dialCtx, sshx.DialOptions{
		Host:           target.host,
		Password:       password,
		Passphrase:     target.passphrase,
		Identity:       target.identity,
		Certificate:    target.certificate,
		HostKey:        a.hostKeyChecker(dialCtx, target.tabKey),
		Prompt:         prompt,
		Agent:          true,
		Timeout:        timeout,
		Keepalive:      target.keepalive,
		KeepaliveFails: target.keepaliveFails,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", uiT749, err)
	}
	return client, nil
}

func (a *app) maxConcurrentFileTransfers() int {
	limit := a.settings().Transfer.MaxConcurrentFiles
	if limit < 1 || limit > 16 {
		limit = model.DefaultTransferSettings().MaxConcurrentFiles
	}
	return limit
}

func (a *app) scheduleFileTransfers() {
	if len(a.fileTransfers) == 0 {
		return
	}
	limit := a.maxConcurrentFileTransfers()
	for {
		running := 0
		var next *fileTransfer
		for _, tr := range a.fileTransfers {
			if tr == nil || !tr.endedAt.IsZero() {
				continue
			}
			if tr.state == transfer.StateRunning || tr.state == transfer.StateRetrying {
				running++
				continue
			}
			if next == nil && tr.state == transfer.StatePending && tr.task != nil {
				next = tr
			}
		}
		if running >= limit || next == nil {
			return
		}
		a.startFileTransfer(next)
	}
}
