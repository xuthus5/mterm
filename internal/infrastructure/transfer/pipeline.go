package transfer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync"
	"time"
)

const pipelineFailureDrainGrace = 250 * time.Millisecond

type remoteFileOpener interface {
	OpenFile(path string, flag int) (io.ReadWriteCloser, error)
}

type remoteExclusiveCreator interface {
	CreateExclusive(path string) (io.WriteCloser, error)
}

type rangeReader interface {
	io.ReaderAt
	io.Closer
}

type rangeWriter interface {
	io.WriterAt
	io.Closer
	Truncate(int64) error
}

type readChunkResult struct {
	off int64
	buf []byte
	n   int
	err error
	ok  bool
}

type writeChunkResult struct {
	off int64
	buf []byte
	n   int
	err error
	ok  bool
}

func canCompatibilityFallback(opts Options, err error) bool {
	if err == nil || opts.CompatibilityMode != CompatibilityAuto {
		return false
	}
	if opts.PerFileConcurrency <= 1 && opts.PacketSize <= defaultPacketSize {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrNoProgress) || errors.Is(err, os.ErrPermission) ||
		errors.Is(err, os.ErrExist) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, ErrInvalidPath) || errors.Is(err, ErrUnsafeLocalPath) || errors.Is(err, ErrRemoteSymlink) {
		return false
	}
	return true
}

func readAtFull(r io.ReaderAt, b []byte, off int64) (int, error) {
	read := 0
	for read < len(b) {
		n, err := r.ReadAt(b[read:], off+int64(read))
		read += n
		if err != nil {
			if err == io.EOF && read == len(b) {
				return read, nil
			}
			return read, err
		}
		if n == 0 {
			return read, io.ErrNoProgress
		}
	}
	return read, nil
}

func sequentialCopy(ctx context.Context, dst io.Writer, src io.Reader, offset, total int64, opts Options, activity *activityClock, progress func(int64)) error {
	chunk := opts.PacketSize
	if chunk <= 0 {
		chunk = defaultPacketSize
	}
	// One limiter token and one remote request correspond to one packet.
	// Callers buffer the local side at LocalBufferSize so local syscalls stay
	// batched without hiding concurrent remote requests from the scheduler.
	buf := make([]byte, chunk)
	written := offset
	for {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		if err := opts.Limiter.acquire(ctx); err != nil {
			return err
		}
		nr, readErr := src.Read(buf)
		if nr > 0 {
			nw, writeErr := dst.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
				activity.touch()
				if progress != nil {
					progress(written)
				}
			}
			if writeErr != nil {
				opts.Limiter.release()
				return fmt.Errorf("写入传输数据: %w", writeErr)
			}
			if nw != nr {
				opts.Limiter.release()
				return io.ErrShortWrite
			}
			if total >= 0 && written > total {
				opts.Limiter.release()
				return fmt.Errorf("传输数据超过预期大小 %d", total)
			}
		}
		opts.Limiter.release()
		if readErr == io.EOF {
			if total >= 0 && written != total {
				return fmt.Errorf("传输数据不完整：已写入 %d / %d 字节", written-offset, total-offset)
			}
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("读取传输数据: %w", readErr)
		}
	}
}

func pipelineRead(ctx context.Context, src io.ReaderAt, dst io.Writer, offset, total int64, opts Options, gate *adaptiveGate, limiter *Limiter, activity *activityClock, progress func(int64), abort func()) error {
	if offset >= total {
		return nil
	}
	chunk := int64(opts.PacketSize)
	workers := opts.PerFileConcurrency
	if workers < 1 {
		workers = 1
	}
	workCtx, cancelWork := context.WithCancelCause(ctx)
	defer cancelWork(nil)
	dispatchCtx, stopDispatch := context.WithCancel(workCtx)
	defer stopDispatch()

	jobs := make(chan int64)
	results := make(chan readChunkResult, workers)
	var pool sync.Pool
	pool.New = func() any { return make([]byte, chunk) }

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for off := range jobs {
				if workCtx.Err() != nil {
					limiter.release()
					gate.release(false)
					return
				}
				buf := pool.Get().([]byte)
				size := chunk
				if remain := total - off; remain < size {
					size = remain
				}
				n, err := readAtFull(src, buf[:size], off)
				if err != nil {
					limiter.release()
					gate.release(false)
					pool.Put(buf)
					select {
					case results <- readChunkResult{off: off, err: err}:
					case <-workCtx.Done():
					}
					return
				}
				res := readChunkResult{off: off, buf: buf, n: n, ok: true}
				select {
				case results <- res:
				case <-workCtx.Done():
					limiter.release()
					gate.release(false)
					pool.Put(buf)
					return
				}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for off := offset; off < total; off += chunk {
			if dispatchCtx.Err() != nil {
				return
			}
			// Acquire admission tokens in ascending offset order. Results are
			// committed in that same order, so every task that holds a token
			// can finish its earliest pending chunk and release the budget.
			// Acquiring inside unordered workers can deadlock across files.
			if err := gate.acquire(dispatchCtx); err != nil {
				return
			}
			if err := limiter.acquire(dispatchCtx); err != nil {
				gate.release(false)
				return
			}
			select {
			case jobs <- off:
			case <-dispatchCtx.Done():
				limiter.release()
				gate.release(false)
				return
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	expected := offset
	pending := make(map[int64]readChunkResult)
	failures := make(map[int64]error)
	var firstErr error
	stopped := false
	var failureDrain *time.Timer
	var failureDrainC <-chan time.Time
	stop := func(err error) {
		if stopped || err == nil {
			return
		}
		stopped = true
		firstErr = err
		stopDispatch()
		cancelWork(err)
		if abort != nil {
			abort()
		}
	}
	releaseChunk := func(res readChunkResult) {
		if !res.ok {
			return
		}
		limiter.release()
		gate.release(false)
		pool.Put(res.buf)
	}
	lowestFailure := func() error {
		var lowest int64
		var failure error
		for off, err := range failures {
			if failure == nil || off < lowest {
				lowest = off
				failure = err
			}
		}
		return failure
	}
	recordFailure := func(off int64, err error) {
		if _, exists := failures[off]; !exists {
			failures[off] = err
		}
		// No more chunks should be dispatched after a failure. Give chunks
		// that were already in flight a short window to finish so their
		// contiguous prefix remains resumable, then abort stalled requests.
		stopDispatch()
		if off == expected {
			stop(err)
			return
		}
		if failureDrain == nil {
			failureDrain = time.NewTimer(pipelineFailureDrainGrace)
			failureDrainC = failureDrain.C
		}
	}
	for results != nil {
		select {
		case res, ok := <-results:
			if !ok {
				results = nil
				if failureDrain != nil {
					failureDrain.Stop()
					failureDrain, failureDrainC = nil, nil
				}
				break
			}
			if !res.ok {
				if !stopped {
					recordFailure(res.off, res.err)
				}
			} else if stopped {
				releaseChunk(res)
				continue
			} else {
				pending[res.off] = res
			}
			for !stopped {
				if failure, failed := failures[expected]; failed {
					stop(failure)
					break
				}
				next, ok := pending[expected]
				if !ok {
					break
				}
				delete(pending, expected)
				nw, err := dst.Write(next.buf[:next.n])
				if nw > 0 {
					expected += int64(nw)
					activity.touch()
					if progress != nil {
						progress(expected)
					}
				}
				okWrite := err == nil && nw == next.n
				if err != nil {
					stop(fmt.Errorf("写入传输数据: %w", err))
				} else if !okWrite {
					stop(io.ErrShortWrite)
				}
				limiter.release()
				gate.release(okWrite)
				pool.Put(next.buf)
			}
		case <-failureDrainC:
			failureDrainC = nil
			if !stopped {
				stop(lowestFailure())
			}
		}
	}
	if failureDrain != nil {
		failureDrain.Stop()
	}
	if !stopped {
		if failure := lowestFailure(); failure != nil {
			stop(failure)
		}
	}
	for _, res := range pending {
		releaseChunk(res)
	}
	if !stopped {
		if cause := context.Cause(workCtx); cause != nil {
			firstErr = cause
		}
	}
	if firstErr != nil {
		return firstErr
	}
	if expected != total {
		return fmt.Errorf("下载数据不完整：已写入 %d / %d 字节", expected-offset, total-offset)
	}
	return nil
}

func pipelineWrite(ctx context.Context, src io.ReaderAt, dst io.WriterAt, offset, total int64, opts Options, gate *adaptiveGate, limiter *Limiter, activity *activityClock, progress func(int64), abort func()) (int64, error) {
	if offset >= total {
		return offset, nil
	}
	chunk := int64(opts.PacketSize)
	workers := opts.PerFileConcurrency
	if workers < 1 {
		workers = 1
	}
	workCtx, cancelWork := context.WithCancelCause(ctx)
	defer cancelWork(nil)
	dispatchCtx, stopDispatch := context.WithCancel(workCtx)
	defer stopDispatch()

	jobs := make(chan int64)
	results := make(chan writeChunkResult, workers)
	var pool sync.Pool
	pool.New = func() any { return make([]byte, chunk) }

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for off := range jobs {
				if workCtx.Err() != nil {
					limiter.release()
					gate.release(false)
					return
				}
				buf := pool.Get().([]byte)
				size := chunk
				if remain := total - off; remain < size {
					size = remain
				}
				n, err := readAtFull(src, buf[:size], off)
				if err != nil {
					limiter.release()
					gate.release(false)
					pool.Put(buf)
					select {
					case results <- writeChunkResult{off: off, err: err}:
					case <-workCtx.Done():
					}
					return
				}
				nw, err := dst.WriteAt(buf[:n], off)
				if err == nil && nw != n {
					err = io.ErrShortWrite
				}
				if err != nil {
					limiter.release()
					gate.release(false)
					pool.Put(buf)
					select {
					case results <- writeChunkResult{off: off, err: err}:
					case <-workCtx.Done():
					}
					return
				}
				res := writeChunkResult{off: off, buf: buf, n: nw, ok: true}
				select {
				case results <- res:
				case <-workCtx.Done():
					limiter.release()
					gate.release(false)
					pool.Put(buf)
					return
				}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for off := offset; off < total; off += chunk {
			if dispatchCtx.Err() != nil {
				return
			}
			if err := gate.acquire(dispatchCtx); err != nil {
				return
			}
			if err := limiter.acquire(dispatchCtx); err != nil {
				gate.release(false)
				return
			}
			select {
			case jobs <- off:
			case <-dispatchCtx.Done():
				limiter.release()
				gate.release(false)
				return
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	expected := offset
	pending := make(map[int64]writeChunkResult)
	failures := make(map[int64]error)
	var firstErr error
	stopped := false
	var failureDrain *time.Timer
	var failureDrainC <-chan time.Time
	stop := func(err error) {
		if stopped || err == nil {
			return
		}
		stopped = true
		firstErr = err
		stopDispatch()
		cancelWork(err)
		if abort != nil {
			abort()
		}
	}
	releaseChunk := func(res writeChunkResult) {
		if !res.ok {
			return
		}
		limiter.release()
		gate.release(false)
		pool.Put(res.buf)
	}
	lowestFailure := func() error {
		var lowest int64
		var failure error
		for off, err := range failures {
			if failure == nil || off < lowest {
				lowest = off
				failure = err
			}
		}
		return failure
	}
	recordFailure := func(off int64, err error) {
		if _, exists := failures[off]; !exists {
			failures[off] = err
		}
		stopDispatch()
		if off == expected {
			stop(err)
			return
		}
		if failureDrain == nil {
			failureDrain = time.NewTimer(pipelineFailureDrainGrace)
			failureDrainC = failureDrain.C
		}
	}
	for results != nil {
		select {
		case res, ok := <-results:
			if !ok {
				results = nil
				if failureDrain != nil {
					failureDrain.Stop()
					failureDrain, failureDrainC = nil, nil
				}
				break
			}
			if !res.ok {
				if !stopped {
					recordFailure(res.off, res.err)
				}
			} else if stopped {
				releaseChunk(res)
				continue
			} else {
				pending[res.off] = res
			}
			for !stopped {
				if failure, failed := failures[expected]; failed {
					stop(failure)
					break
				}
				next, ok := pending[expected]
				if !ok {
					break
				}
				delete(pending, expected)
				expected += int64(next.n)
				activity.touch()
				if progress != nil {
					progress(expected)
				}
				limiter.release()
				gate.release(true)
				pool.Put(next.buf)
			}
		case <-failureDrainC:
			failureDrainC = nil
			if !stopped {
				stop(lowestFailure())
			}
		}
	}
	if failureDrain != nil {
		failureDrain.Stop()
	}
	if !stopped {
		if failure := lowestFailure(); failure != nil {
			stop(failure)
		}
	}
	for _, res := range pending {
		releaseChunk(res)
	}
	if !stopped {
		if cause := context.Cause(workCtx); cause != nil {
			firstErr = cause
		}
	}
	if firstErr != nil {
		return expected, firstErr
	}
	if expected != total {
		return expected, fmt.Errorf("上传数据不完整：已写入 %d / %d 字节", expected-offset, total-offset)
	}
	return expected, nil
}

func bufferedPipelineRead(ctx context.Context, src io.ReaderAt, dst *os.File, offset, total int64, opts Options, gate *adaptiveGate, limiter *Limiter, activity *activityClock, progress func(int64), abort func()) error {
	bw := bufio.NewWriterSize(dst, opts.LocalBufferSize)
	err := pipelineRead(ctx, src, bw, offset, total, opts, gate, limiter, activity, progress, abort)
	if err == nil {
		if flushErr := bw.Flush(); flushErr != nil {
			return fmt.Errorf("刷新本地文件缓冲: %w", flushErr)
		}
		return nil
	}
	// A failed transfer must preserve only bytes that were actually written.
	// Flushing an ordered prefix keeps the temporary file safe to resume;
	// context cancellation deliberately does not flush uncommitted buffers.
	if ctx.Err() == nil {
		_ = bw.Flush()
	}
	return err
}
