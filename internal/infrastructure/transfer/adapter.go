package transfer

import (
	"context"
	"fmt"
	"sync"

	"mterm/internal/application"
)

// PortAdapter implements application.TransferPort and owns the bounded
// request limiter shared by every engine created by the application.
type PortAdapter struct {
	mu         sync.Mutex
	limiter    *Limiter
	limiterKey string
}

var _ application.TransferPort = (*PortAdapter)(nil)

func NewPortAdapter() *PortAdapter { return &PortAdapter{} }

func (p *PortAdapter) NewEngine(root string, remote application.RemoteFS) (application.TransferEngine, error) {
	engine, err := New(root, remote)
	if err != nil {
		return nil, err
	}
	return &engineAdapter{engine: engine, port: p}, nil
}

type engineAdapter struct {
	engine *Engine
	port   *PortAdapter
}

func (e *engineAdapter) Root() string { return e.engine.Root() }

func (e *engineAdapter) LocalPath(rel string) (string, error) { return e.engine.LocalPath(rel) }

func (e *engineAdapter) NewTask(req application.TransferRequest) (application.TransferTask, error) {
	options := convertOptions(req.Options)
	if e.port != nil {
		options.Limiter = e.port.limiterFor(options)
	}
	task, err := e.engine.NewTask(Request{
		ID: req.ID, Direction: Direction(req.Direction), LocalPath: req.LocalPath, RemotePath: req.RemotePath,
		MaxRetries: req.MaxRetries, RetryDelay: req.RetryDelay, Overwrite: req.Overwrite, Options: options,
		OnCompatibilityFallback: req.OnCompatibilityFallback,
		OnProgress: func(progress Progress) {
			if req.OnProgress != nil {
				req.OnProgress(application.TransferProgress{
					TaskID: progress.TaskID, Direction: application.TransferDirection(progress.Direction),
					Bytes: progress.Bytes, Total: progress.Total,
				})
			}
		},
	})
	if err != nil {
		return nil, err
	}
	return &taskAdapter{task: task}, nil
}

func (e *engineAdapter) Delete(ctx context.Context, remotePath string, recursive bool) error {
	return e.engine.Delete(ctx, remotePath, DeleteOptions{Confirm: true, Recursive: recursive})
}

func (p *PortAdapter) limiterFor(raw Options) *Limiter {
	opts := normalizeOptions(raw)
	capacity := limiterCapacityFor(opts)
	key := fmt.Sprintf("%d:%d:%d", opts.MaxGlobalRequests, opts.MemoryBudgetBytes, opts.PacketSize)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.limiter == nil || p.limiterKey != key {
		p.limiter = NewLimiter(capacity)
		p.limiterKey = key
	}
	return p.limiter
}

func convertOptions(v application.TransferOptions) Options {
	return Options{
		NoProgressTimeout:  v.NoProgressTimeout,
		Resume:             v.Resume,
		TempRetentionDays:  v.TempRetentionDays,
		PersistenceMode:    v.PersistenceMode,
		AutoConcurrency:    v.AutoConcurrency,
		PerFileConcurrency: v.PerFileConcurrency,
		PacketSize:         v.PacketSize,
		LocalBufferSize:    v.LocalBufferSize,
		MemoryBudgetBytes:  v.MemoryBudgetBytes,
		MaxGlobalRequests:  v.MaxGlobalRequests,
		CompatibilityMode:  v.CompatibilityMode,
	}
}

type taskAdapter struct {
	task *Task
}

func (t *taskAdapter) Start(ctx context.Context) error { return t.task.Start(ctx) }
func (t *taskAdapter) Retry(ctx context.Context) error { return t.task.Retry(ctx) }
func (t *taskAdapter) Cancel()                         { t.task.Cancel() }

func (t *taskAdapter) Wait(ctx context.Context) (application.TransferSnapshot, error) {
	snapshot, err := t.task.Wait(ctx)
	return convertSnapshot(snapshot), err
}

func (t *taskAdapter) Snapshot() application.TransferSnapshot {
	return convertSnapshot(t.task.Snapshot())
}

func (t *taskAdapter) Error() error { return t.task.Error() }

func convertSnapshot(v Snapshot) application.TransferSnapshot {
	return application.TransferSnapshot{
		ID: v.ID, Direction: application.TransferDirection(v.Direction), State: application.TransferState(v.State),
		Bytes: v.Bytes, Total: v.Total, Attempts: v.Attempts, Error: v.Error, Notice: v.Notice,
		Resumable: v.Resumable, TempPath: v.TempPath, ResumeOffset: v.ResumeOffset,
	}
}
