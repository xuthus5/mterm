package transfer

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrNoProgress means a transfer made no byte progress within the
	// configured stall threshold. It is distinct from a user cancellation.
	ErrNoProgress = errors.New("传输长时间没有进展")
)

// Persistence modes control whether transfer completion also requests a
// storage durability barrier. Performance mode keeps atomic commit semantics
// but skips fsync, matching normal scp/sftp behavior.
const (
	PersistencePerformance = "performance"
	PersistenceStrict      = "strict"

	CompatibilityAuto  = "auto"
	CompatibilityForce = "force"
)

const (
	defaultPacketSize = 32 * 1024
	defaultLocalIO    = 64 * 1024
)

// Options is the immutable per-task transfer configuration snapshot. Zero
// values retain the conservative behavior used by direct API callers.
type Options struct {
	NoProgressTimeout time.Duration
	Resume            bool
	// TempRetentionDays is 0 for immediate deletion on interruption, a positive
	// number for stale temporary retention, and -1 for policy-managed cleanup.
	TempRetentionDays  int
	PersistenceMode    string
	AutoConcurrency    bool
	PerFileConcurrency int
	PacketSize         int
	LocalBufferSize    int
	MemoryBudgetBytes  int64
	MaxGlobalRequests  int
	CompatibilityMode  string
	// Limiter is shared by all transfer engines in one application instance.
	// When nil, a per-task budget is created from the fields above.
	Limiter *Limiter
}

func normalizeOptions(v Options) Options {
	if v.PerFileConcurrency <= 0 {
		v.PerFileConcurrency = 1
	}
	if v.PerFileConcurrency > 256 {
		v.PerFileConcurrency = 256
	}
	if v.PacketSize <= 0 {
		v.PacketSize = defaultPacketSize
	}
	if v.PacketSize < 8*1024 {
		v.PacketSize = 8 * 1024
	}
	if v.PacketSize > 256*1024 {
		v.PacketSize = 256 * 1024
	}
	if v.LocalBufferSize <= 0 {
		v.LocalBufferSize = defaultLocalIO
	}
	if v.LocalBufferSize < 32*1024 {
		v.LocalBufferSize = 32 * 1024
	}
	if v.LocalBufferSize > 8*1024*1024 {
		v.LocalBufferSize = 8 * 1024 * 1024
	}
	switch v.PersistenceMode {
	case PersistencePerformance, PersistenceStrict:
	default:
		v.PersistenceMode = PersistencePerformance
	}
	if v.CompatibilityMode != CompatibilityAuto {
		v.CompatibilityMode = CompatibilityForce
	}
	if v.MaxGlobalRequests <= 0 {
		v.MaxGlobalRequests = 256
	}
	if v.MemoryBudgetBytes <= 0 {
		v.MemoryBudgetBytes = 32 << 20
	}
	if v.TempRetentionDays < -1 {
		v.TempRetentionDays = 0
	}
	return applyCompatibilityMode(v)
}

func applyCompatibilityMode(v Options) Options {
	if v.CompatibilityMode == CompatibilityForce {
		v.AutoConcurrency = false
		v.PerFileConcurrency = 1
		v.PacketSize = defaultPacketSize
	}
	return v
}

func preserveTemporaryFile(v Options) bool {
	return v.Resume && v.TempRetentionDays != 0
}

// Limiter is a bounded, context-aware global request budget. One token
// represents one in-flight data request/buffer, so request concurrency and
// total buffer memory stay bounded together across every active file.
type Limiter struct {
	slots chan struct{}
}

// NewLimiter creates a shared request limiter with max in-flight requests.
func NewLimiter(max int) *Limiter {
	if max < 1 {
		max = 1
	}
	return &Limiter{slots: make(chan struct{}, max)}
}

func (l *Limiter) acquire(ctx context.Context) error {
	if l == nil {
		return nil
	}
	select {
	case l.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func (l *Limiter) release() {
	if l == nil {
		return
	}
	select {
	case <-l.slots:
	default:
	}
}

func limiterCapacityFor(opts Options) int {
	byRequests := opts.MaxGlobalRequests
	if byRequests < 1 {
		byRequests = 256
	}
	byMemory := int(opts.MemoryBudgetBytes / int64(opts.PacketSize))
	if byMemory < 1 {
		byMemory = 1
	}
	if byMemory < byRequests {
		byRequests = byMemory
	}
	if byRequests < 1 {
		byRequests = 1
	}
	return byRequests
}

type activityClock struct {
	last atomic.Int64
}

func newActivityClock() *activityClock {
	c := &activityClock{}
	c.touch()
	return c
}

func (c *activityClock) touch() {
	if c != nil {
		c.last.Store(time.Now().UnixNano())
	}
}

func (c *activityClock) stallCause() error {
	return ErrNoProgress
}

func armProgressWatchdog(parent context.Context, activity *activityClock, timeout time.Duration) (context.Context, context.CancelCauseFunc, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	if timeout <= 0 {
		return ctx, cancel, func() { cancel(nil) }
	}
	stopped := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(stopped)
		interval := timeout / 4
		if interval > time.Second {
			interval = time.Second
		}
		if interval < 50*time.Millisecond {
			interval = 50 * time.Millisecond
		}
		timer := time.NewTicker(interval)
		defer timer.Stop()
		for {
			select {
			case <-done:
				return
			case <-parent.Done():
				cancel(context.Cause(parent))
				return
			case <-timer.C:
				last := time.Unix(0, activity.last.Load())
				if time.Since(last) >= timeout {
					cancel(activity.stallCause())
					return
				}
			}
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(done)
			<-stopped
		})
	}
	return ctx, cancel, stop
}

// adaptiveGate starts with a small request window and grows it after useful
// progress while backing off after failures. Manual mode uses an exact limit.
type adaptiveGate struct {
	mu      sync.Mutex
	limit   int
	max     int
	active  int
	success int
	auto    bool
	notify  chan struct{}
}

func newAdaptiveGate(max int, auto bool) *adaptiveGate {
	if max < 1 {
		max = 1
	}
	limit := max
	if auto && limit > 8 {
		limit = 8
	}
	return &adaptiveGate{limit: limit, max: max, auto: auto, notify: make(chan struct{})}
}

func (g *adaptiveGate) acquire(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		g.mu.Lock()
		if g.active < g.limit {
			g.active++
			g.mu.Unlock()
			return nil
		}
		wait := g.notify
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-wait:
		}
	}
}

func (g *adaptiveGate) release(success bool) {
	g.mu.Lock()
	g.active--
	if g.auto {
		if success {
			g.success++
			threshold := g.limit
			if threshold < 4 {
				threshold = 4
			}
			if g.success >= threshold && g.limit < g.max {
				g.limit++
				g.success = 0
			}
		} else {
			g.limit /= 2
			if g.limit < 1 {
				g.limit = 1
			}
			g.success = 0
		}
	}
	close(g.notify)
	g.notify = make(chan struct{})
	g.mu.Unlock()
}
