package batch

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func hosts(ids ...string) []Host {
	out := make([]Host, len(ids))
	for i, id := range ids {
		out[i] = Host{ID: id, Name: id}
	}
	return out
}

func TestRunUsesIndependentBoundedWorkers(t *testing.T) {
	var current, max atomic.Int64
	var calls atomic.Int64
	var seen sync.Map
	exec := func(ctx context.Context, host Host, command string) (Output, error) {
		if _, loaded := seen.LoadOrStore(host.ID, true); loaded {
			return Output{}, errors.New("host invoked twice in one call")
		}
		calls.Add(1)
		n := current.Add(1)
		for {
			old := max.Load()
			if n <= old || max.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		current.Add(-1)
		return Output{Stdout: host.ID}, nil
	}
	r, err := New(exec, nil)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := r.Run(context.Background(), Request{Hosts: hosts("a", "b", "c", "d", "e", "f"), Command: "uptime", Concurrency: 2})
	if err != nil || !sum.Success() {
		t.Fatalf("summary=%+v err=%v", sum, err)
	}
	if calls.Load() != 6 || max.Load() > 2 || max.Load() < 2 {
		t.Fatalf("calls=%d maxConcurrency=%d", calls.Load(), max.Load())
	}
	if len(sum.Results) != 6 {
		t.Fatalf("results=%d", len(sum.Results))
	}
}

func TestPartialFailureIsNotOverallSuccess(t *testing.T) {
	exec := func(ctx context.Context, host Host, command string) (Output, error) {
		switch host.ID {
		case "ok":
			return Output{Stdout: "fine"}, nil
		case "exit":
			return Output{Stderr: "bad", ExitCode: 2}, nil
		default:
			return Output{}, errors.New("dial failed")
		}
	}
	r, _ := New(exec, nil)
	sum, err := r.Run(context.Background(), Request{Hosts: hosts("ok", "exit", "network"), Command: "id", Concurrency: 3})
	if err == nil || !errors.Is(err, ErrPartialFailure) || sum.Success() {
		t.Fatalf("summary=%+v err=%v", sum, err)
	}
	counts := sum.Counts()
	if counts[StateSuccess] != 1 || counts[StateFailed] != 2 {
		t.Fatalf("counts=%v", counts)
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	exec := func(ctx context.Context, host Host, command string) (Output, error) {
		<-ctx.Done()
		return Output{}, ctx.Err()
	}
	r, _ := New(exec, nil)
	sum, err := r.Run(context.Background(), Request{Hosts: hosts("a", "b"), Command: "sleep", Concurrency: 2, PerHostTimeout: 20 * time.Millisecond})
	if err == nil || sum.Success() {
		t.Fatalf("summary=%+v err=%v", sum, err)
	}
	for _, res := range sum.Results {
		if res.State != StateFailed || !errors.Is(res.Err, context.DeadlineExceeded) {
			t.Fatalf("result=%+v", res)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sum, err = r.Run(ctx, Request{Hosts: hosts("c", "d"), Command: "sleep", Concurrency: 1})
	if err == nil || !sum.Canceled || sum.Counts()[StateCanceled] != 2 {
		t.Fatalf("summary=%+v err=%v", sum, err)
	}
}

func TestOverallTimeoutIsReportedAsCanceled(t *testing.T) {
	exec := func(ctx context.Context, host Host, command string) (Output, error) {
		<-ctx.Done()
		return Output{}, ctx.Err()
	}
	r, _ := New(exec, nil)
	sum, err := r.Run(context.Background(), Request{Hosts: hosts("a", "b", "c"), Command: "sleep", Concurrency: 2, Timeout: 20 * time.Millisecond})
	if err == nil || !sum.Canceled || sum.Success() {
		t.Fatalf("summary=%+v err=%v", sum, err)
	}
	if sum.Counts()[StateCanceled] != 3 {
		t.Fatalf("counts=%v", sum.Counts())
	}
}

func TestDangerousCommandRequiresExplicitConfirmation(t *testing.T) {
	var ran atomic.Int64
	exec := func(ctx context.Context, host Host, command string) (Output, error) {
		ran.Add(1)
		return Output{}, nil
	}
	r, _ := New(exec, nil)
	cmd := "sudo rm -rf /"
	sum, err := r.Run(context.Background(), Request{Hosts: hosts("a"), Command: cmd})
	if !errors.Is(err, ErrDangerousNotConfirmed) || ran.Load() != 0 || !sum.Canceled {
		t.Fatalf("summary=%+v err=%v ran=%d", sum, err, ran.Load())
	}
	sum, err = r.Run(context.Background(), Request{Hosts: hosts("a", "b"), Command: cmd, ConfirmDangerous: true})
	if err != nil || !sum.Success() || ran.Load() != 2 {
		t.Fatalf("summary=%+v err=%v ran=%d", sum, err, ran.Load())
	}
}

func TestValidationAndPanicRecovery(t *testing.T) {
	r, _ := New(func(context.Context, Host, string) (Output, error) { panic("boom") }, nil)
	if _, err := r.Run(context.Background(), Request{Hosts: hosts("a", "a"), Command: "id"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("duplicate err=%v", err)
	}
	sum, err := r.Run(context.Background(), Request{Hosts: hosts("a"), Command: "id"})
	if err == nil || sum.Results[0].State != StateFailed || sum.Success() {
		t.Fatalf("summary=%+v err=%v", sum, err)
	}
}

func TestDangerousCommandSamples(t *testing.T) {
	for _, cmd := range []string{"rm -rf /", "sudo rm -fr /", "mkfs.ext4 /dev/sda", "dd if=/dev/zero of=/dev/sda", "shutdown -h now", "chmod -R 777 /"} {
		if !DangerousCommand(cmd) {
			t.Errorf("not detected: %q", cmd)
		}
	}
	for _, cmd := range []string{"uptime", "rm -rf ./build", "grep reboot /var/log/syslog", "chmod 755 ./deploy.sh"} {
		if DangerousCommand(cmd) {
			t.Errorf("false positive: %q", cmd)
		}
	}
}
