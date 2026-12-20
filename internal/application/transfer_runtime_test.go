package application

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mterm/internal/domain/model"
)

type trackableRemoteFS struct {
	packet int
	closed atomic.Int32
}

func (r *trackableRemoteFS) Lstat(string) (fs.FileInfo, error) { return nil, os.ErrNotExist }
func (r *trackableRemoteFS) Open(string) (io.ReadCloser, error) {
	return nil, errors.New("not used")
}
func (r *trackableRemoteFS) Create(string) (io.WriteCloser, error) {
	return nil, errors.New("not used")
}
func (r *trackableRemoteFS) Rename(string, string) error     { return errors.New("not used") }
func (r *trackableRemoteFS) Remove(string) error             { return errors.New("not used") }
func (r *trackableRemoteFS) Mkdir(string, fs.FileMode) error { return errors.New("not used") }
func (r *trackableRemoteFS) ReadDir(string) ([]fs.DirEntry, error) {
	return nil, errors.New("not used")
}
func (r *trackableRemoteFS) Getwd() (string, error) { return "/", nil }
func (r *trackableRemoteFS) CreateExclusive(string) (io.WriteCloser, error) {
	return nil, errors.New("not used")
}
func (r *trackableRemoteFS) OpenFile(string, int) (io.ReadWriteCloser, error) {
	return nil, errors.New("not used")
}
func (r *trackableRemoteFS) PosixRename(string, string) error { return errors.New("not used") }
func (r *trackableRemoteFS) Chmod(string, fs.FileMode) error  { return errors.New("not used") }
func (r *trackableRemoteFS) Abort()                           {}
func (r *trackableRemoteFS) Close() error {
	r.closed.Add(1)
	return nil
}

type fakeTransferTransport struct {
	closes atomic.Int32
}

func (t *fakeTransferTransport) Close() error {
	t.closes.Add(1)
	return nil
}

type fakeTransferClient struct {
	transport *fakeTransferTransport
	closes    atomic.Int32
}

func (c *fakeTransferClient) Close() error {
	c.closes.Add(1)
	return c.transport.Close()
}
func (c *fakeTransferClient) Transport() SSHTransport { return c.transport }

type fakeSFTPPort struct {
	mu      sync.Mutex
	packets []int
	leases  []*trackableRemoteFS
	openErr error
	logical func(error) bool
}

func (p *fakeSFTPPort) Open(_ context.Context, _ SSHTransport, packet int) (SFTPClient, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.packets = append(p.packets, packet)
	if p.openErr != nil {
		return nil, p.openErr
	}
	lease := &trackableRemoteFS{packet: packet}
	p.leases = append(p.leases, lease)
	return lease, nil
}
func (p *fakeSFTPPort) IsLogicalError(err error) bool {
	if p.logical != nil {
		return p.logical(err)
	}
	return false
}
func (p *fakeSFTPPort) Owner(fs.FileInfo) string { return "" }

func TestTransferRemotePoolDedicatedDialOnceAndPlanRelease(t *testing.T) {
	var dials atomic.Int32
	var clients []*fakeTransferClient
	var mu sync.Mutex
	dial := func(context.Context) (SSHClient, error) {
		dials.Add(1)
		client := &fakeTransferClient{transport: &fakeTransferTransport{}}
		mu.Lock()
		clients = append(clients, client)
		mu.Unlock()
		return client, nil
	}
	pool := newTransferRemotePool(&fakeSFTPPort{}, TransferRemoteRequest{Dedicated: true}, dial, nil)
	first := pool.newRemote(32 * 1024)
	second := pool.newRemote(32 * 1024)

	const callers = 6
	got := make([]SSHClient, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], _, errs[i] = pool.dedicatedClient(context.Background())
		}()
	}
	wg.Wait()
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d error = %v", i, errs[i])
		}
		if got[i] != got[0] {
			t.Fatalf("caller %d received a different SSH client", i)
		}
	}
	if dials.Load() != 1 {
		t.Fatalf("dedicated dials = %d, want 1", dials.Load())
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	pool.mu.Lock()
	refsAfterClose := pool.refs
	dedicatedAfterClose := pool.dedicated
	pool.mu.Unlock()
	if refsAfterClose != 2 || dedicatedAfterClose == nil {
		t.Fatalf("Close released pool state: refs=%d dedicated=%v", refsAfterClose, dedicatedAfterClose != nil)
	}
	if err := first.Dispose(); err != nil {
		t.Fatal(err)
	}
	pool.mu.Lock()
	dedicatedAfterOneDispose := pool.dedicated
	pool.mu.Unlock()
	if dedicatedAfterOneDispose == nil {
		t.Fatal("first Dispose closed the dedicated transport while another task still referenced it")
	}
	if err := second.Dispose(); err != nil {
		t.Fatal(err)
	}
	pool.mu.Lock()
	refs := pool.refs
	dedicated := pool.dedicated
	pool.mu.Unlock()
	if refs != 0 || dedicated != nil {
		t.Fatalf("final Dispose left refs=%d dedicated=%v", refs, dedicated != nil)
	}
	mu.Lock()
	client := clients[0]
	mu.Unlock()
	if client.closes.Load() != 1 || client.transport.closes.Load() != 1 {
		t.Fatalf("dedicated client closes = client:%d transport:%d, want 1/1", client.closes.Load(), client.transport.closes.Load())
	}
}

func TestTransferRemotePoolCancelsDialOnlyWhenLastWaiterLeaves(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	var startOnce, cancelOnce sync.Once
	dial := func(ctx context.Context) (SSHClient, error) {
		startOnce.Do(func() { close(started) })
		<-ctx.Done()
		cancelOnce.Do(func() { close(canceled) })
		return nil, context.Cause(ctx)
	}
	pool := newTransferRemotePool(&fakeSFTPPort{}, TransferRemoteRequest{Dedicated: true}, dial, nil)
	remote := pool.newRemote(32 * 1024)
	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel1()
	defer cancel2()
	errs := make(chan error, 2)
	for _, ctx := range []context.Context{ctx1, ctx2} {
		ctx := ctx
		go func() {
			_, _, err := pool.dedicatedClient(ctx)
			errs <- err
		}()
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("dedicated dial did not start")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		pool.mu.Lock()
		waiters := 0
		if pool.dialing != nil {
			waiters = pool.dialing.waiters
		}
		pool.mu.Unlock()
		if waiters == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dial waiters = %d, want 2", waiters)
		}
		time.Sleep(time.Millisecond)
	}
	cancel1()
	select {
	case <-canceled:
		t.Fatal("dial was canceled while another waiter still needed it")
	case <-time.After(80 * time.Millisecond):
	}
	cancel2()
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("waiter error = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("dial waiter did not return after cancellation")
		}
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("dial context was not canceled after the last waiter left")
	}
	_ = remote.Dispose()
}

func TestLazyRemoteForceCompatibleRebuildsAt32KiB(t *testing.T) {
	sftp := &fakeSFTPPort{logical: func(err error) bool {
		return errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission)
	}}
	var packets []int
	var leases []*trackableRemoteFS
	var mu sync.Mutex
	pool := newTransferRemotePool(sftp, TransferRemoteRequest{}, nil, func(_ context.Context, req TransferRemoteRequest) (RemoteFS, error) {
		lease := &trackableRemoteFS{packet: req.PacketSize}
		mu.Lock()
		packets = append(packets, req.PacketSize)
		leases = append(leases, lease)
		mu.Unlock()
		return lease, nil
	})
	remote := pool.newRemote(64 * 1024)
	remote.SetContext(context.Background())
	if _, err := remote.Lstat("/probe"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("initial Lstat error = %v, want not exist", err)
	}
	remote.ForceCompatible()
	if _, err := remote.Lstat("/probe"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("post-fallback Lstat error = %v, want not exist", err)
	}
	mu.Lock()
	gotPackets := append([]int(nil), packets...)
	first := leases[0]
	second := leases[1]
	mu.Unlock()
	if len(gotPackets) != 2 || gotPackets[0] != 64*1024 || gotPackets[1] != 32*1024 {
		t.Fatalf("opened packet sizes = %v, want [65536 32768]", gotPackets)
	}
	if first.closed.Load() != 1 || second.closed.Load() != 0 {
		t.Fatalf("lease closes = first:%d second:%d, want 1/0", first.closed.Load(), second.closed.Load())
	}
	_ = remote.Dispose()
	if second.closed.Load() != 1 {
		t.Fatalf("second lease close count = %d, want 1", second.closed.Load())
	}
}

func TestLazyRemoteInvalidatesDedicatedTransportOnConnectionLoss(t *testing.T) {
	connLost := errors.New("connection lost sentinel")
	client := &fakeTransferClient{transport: &fakeTransferTransport{}}
	pool := newTransferRemotePool(&fakeSFTPPort{logical: func(err error) bool {
		return errors.Is(err, os.ErrPermission)
	}}, TransferRemoteRequest{Dedicated: true}, nil, nil)
	pool.mu.Lock()
	pool.dedicated = client
	pool.mu.Unlock()
	remote := pool.newRemote(32 * 1024)
	lease := &trackableRemoteFS{packet: 32 * 1024}
	remote.mu.Lock()
	remote.lease = lease
	remote.transport = client.Transport()
	remote.mu.Unlock()

	remote.invalidate(lease, os.ErrPermission)
	if lease.closed.Load() != 0 {
		t.Fatal("logical SFTP error closed the lease")
	}
	remote.mu.Lock()
	stillLeased := remote.lease == lease
	remote.mu.Unlock()
	pool.mu.Lock()
	stillDedicated := pool.dedicated == client
	pool.mu.Unlock()
	if !stillLeased || !stillDedicated {
		t.Fatalf("logical error invalidated transport: leased=%v dedicated=%v", stillLeased, stillDedicated)
	}

	remote.invalidate(lease, connLost)
	if lease.closed.Load() != 1 {
		t.Fatalf("connection-loss close count = %d, want 1", lease.closed.Load())
	}
	remote.mu.Lock()
	clearedLease := remote.lease == nil && remote.transport == nil
	remote.mu.Unlock()
	pool.mu.Lock()
	clearedDedicated := pool.dedicated == nil
	pool.mu.Unlock()
	if !clearedLease || !clearedDedicated {
		t.Fatalf("connection loss left stale state: leaseCleared=%v dedicatedCleared=%v", clearedLease, clearedDedicated)
	}
	if client.closes.Load() != 1 || client.transport.closes.Load() != 1 {
		t.Fatalf("invalidated client closes = %d, transport = %d", client.closes.Load(), client.transport.closes.Load())
	}
	if err := remote.Dispose(); err != nil {
		t.Fatal(err)
	}
}

func TestTransferRemotePoolDedicatedOpenUsesIndependentTransport(t *testing.T) {
	client := &fakeTransferClient{transport: &fakeTransferTransport{}}
	sftp := &fakeSFTPPort{}
	pool := newTransferRemotePool(sftp, TransferRemoteRequest{Dedicated: true, PacketSize: 64 * 1024}, func(context.Context) (SSHClient, error) {
		return client, nil
	}, nil)
	remote := pool.newRemote(64 * 1024)
	if _, err := remote.Lstat("/probe"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat error = %v", err)
	}
	if len(sftp.leases) != 1 || sftp.packets[0] != 64*1024 {
		t.Fatalf("opens = %v packets = %v", sftp.leases, sftp.packets)
	}
	_ = remote.Dispose()
	if client.closes.Load() != 1 {
		t.Fatalf("dedicated client closes = %d, want 1", client.closes.Load())
	}
}

func TestTransferOptionsFromSettings(t *testing.T) {
	settings := model.DefaultSettings()
	settings.Transfer = model.TransferSettings{
		ConfigVersion: 1, NoProgressSecs: 0, MaxRetries: 6, RetryBaseSecs: 9, Resume: false,
		TempRetentionDays: -1, PersistenceMode: model.TransferPersistenceStrict, AutoConcurrency: false,
		MaxConcurrentFiles: 9, MaxRequestsPerFile: 37, MaxGlobalRequests: 300, MemoryBudgetMiB: 96,
		ConnectionMode: model.TransferConnectionDedicated, SFTPPacketKiB: 64, LocalBufferKiB: 2048,
		CompatibilityMode: model.TransferCompatibilityAuto,
	}
	opts := TransferOptionsFromSettings(settings.Transfer)
	if opts.NoProgressTimeout != 0 || opts.Resume || opts.PerFileConcurrency != 37 || opts.PacketSize != 64*1024 ||
		opts.LocalBufferSize != 2048*1024 || opts.MemoryBudgetBytes != 96<<20 || opts.MaxGlobalRequests != 300 ||
		opts.MaxConcurrentFiles != 9 || opts.ConnectionMode != model.TransferConnectionDedicated {
		t.Fatalf("options = %+v", opts)
	}
	settings.Transfer.CompatibilityMode = model.TransferCompatibilityForce
	opts = TransferOptionsFromSettings(settings.Transfer)
	if opts.CompatibilityMode != model.TransferCompatibilityForce || opts.AutoConcurrency || opts.PerFileConcurrency != 1 || opts.PacketSize != 32*1024 {
		t.Fatalf("force options = %+v", opts)
	}
}
