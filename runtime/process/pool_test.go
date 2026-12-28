//go:build unix

package process

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
)

func goroutineCount() int {
	runtime.GC()
	return runtime.NumGoroutine()
}

func readFileIfExists(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func waitForExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if !processAlive(pid) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still alive", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPoolConcurrencyCapAndReuse(t *testing.T) {
	baseline := goroutineCount()
	pool := NewPool(PoolConfig{MaxSize: 2, IdleTimeout: 5 * time.Second})
	defer func() { _ = pool.Close(context.Background()) }()

	spec := helperSpec("sleep")
	p1, err := pool.Acquire(context.Background(), "a", spec)
	if err != nil {
		t.Fatalf("acquire a: %v", err)
	}
	p2, err := pool.Acquire(context.Background(), "b", spec)
	if err != nil {
		t.Fatalf("acquire b: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := pool.Acquire(ctx, "c", spec); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded at cap, got %v", err)
	}
	if err := pool.Release("a", p1); err != nil {
		t.Fatalf("release a: %v", err)
	}
	reused, err := pool.Acquire(context.Background(), "a", spec)
	if err != nil {
		t.Fatalf("reacquire a: %v", err)
	}
	if reused.PID() != p1.PID() {
		t.Fatalf("expected reused pid %d, got %d", p1.PID(), reused.PID())
	}
	if err := pool.Release("a", reused); err != nil {
		t.Fatalf("release reused a: %v", err)
	}
	if err := pool.Release("b", p2); err != nil {
		t.Fatalf("release b: %v", err)
	}
	if err := pool.Close(context.Background()); err != nil {
		t.Fatalf("close pool: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func TestPoolIdleReclamation(t *testing.T) {
	baseline := goroutineCount()
	pool := NewPool(PoolConfig{MaxSize: 1, IdleTimeout: 60 * time.Millisecond})
	defer func() { _ = pool.Close(context.Background()) }()

	spec := helperSpec("sleep")
	p1, err := pool.Acquire(context.Background(), "idle", spec)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := pool.Release("idle", p1); err != nil {
		t.Fatalf("release: %v", err)
	}
	select {
	case <-p1.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("idle process was not reclaimed")
	}
	if err := pool.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func TestPoolCloseStopsActiveAndRejectsNewAcquire(t *testing.T) {
	baseline := goroutineCount()
	pool := NewPool(PoolConfig{MaxSize: 2, IdleTimeout: 5 * time.Second})

	spec := helperSpec("sleep")
	p1, err := pool.Acquire(context.Background(), "active-1", spec)
	if err != nil {
		t.Fatalf("acquire 1: %v", err)
	}
	p2, err := pool.Acquire(context.Background(), "active-2", spec)
	if err != nil {
		t.Fatalf("acquire 2: %v", err)
	}
	if err := pool.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-p1.Done():
	default:
		t.Fatal("active process 1 was not stopped by Close")
	}
	select {
	case <-p2.Done():
	default:
		t.Fatal("active process 2 was not stopped by Close")
	}
	if _, err := pool.Acquire(context.Background(), "after-close", spec); !errors.Is(err, core.ErrDriverClosed) {
		t.Fatalf("expected ErrDriverClosed, got %v", err)
	}
	if err := pool.Close(context.Background()); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if err := pool.Release("active-1", p1); err != nil {
		t.Fatalf("release after close: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func TestPoolAcquireContextDoesNotOwnProcessLifetime(t *testing.T) {
	baseline := goroutineCount()
	pool := NewPool(PoolConfig{MaxSize: 1, IdleTimeout: 5 * time.Second})
	defer func() { _ = pool.Close(context.Background()) }()

	acquireCtx, cancelAcquire := context.WithCancel(context.Background())
	spec := helperSpec("sleep")
	p1, err := pool.Acquire(acquireCtx, "key", spec)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := pool.Release("key", p1); err != nil {
		t.Fatalf("release: %v", err)
	}
	cancelAcquire()
	time.Sleep(50 * time.Millisecond)
	select {
	case <-p1.Done():
		t.Fatal("cancelling the Acquire context killed the pooled process")
	default:
	}
	if !processAlive(p1.PID()) {
		t.Fatalf("pooled process %d is not alive", p1.PID())
	}

	p2, err := pool.Acquire(context.Background(), "key", spec)
	if err != nil {
		t.Fatalf("reacquire: %v", err)
	}
	if p2.PID() != p1.PID() {
		t.Fatalf("expected reused pid %d, got %d", p1.PID(), p2.PID())
	}
	if !processAlive(p2.PID()) {
		t.Fatalf("reused process %d is not alive", p2.PID())
	}
	if err := pool.Release("key", p2); err != nil {
		t.Fatalf("release reused: %v", err)
	}
	if err := pool.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func ownedProcessCount(pool *Pool) int {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	return len(pool.owned)
}

func aliveProcessCount(procs []*ManagedProcess) int {
	alive := 0
	for _, candidate := range procs {
		if processAlive(candidate.PID()) {
			alive++
		}
	}
	return alive
}

func remainingOwnedPIDs(pool *Pool) map[int]bool {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	remaining := make(map[int]bool, len(pool.owned))
	for proc := range pool.owned {
		remaining[proc.PID()] = true
	}
	return remaining
}

func assertEvictedProcessesDone(t *testing.T, remaining map[int]bool, created []*ManagedProcess) {
	t.Helper()
	for _, proc := range created {
		if remaining[proc.PID()] {
			continue
		}
		select {
		case <-proc.Done():
		case <-time.After(3 * time.Second):
			t.Fatalf("evicted process %d did not terminate", proc.PID())
		}
		if err := proc.Wait(); err != nil {
			t.Fatalf("evicted process %d exited uncleanly: %v", proc.PID(), err)
		}
		if proc.Crash() != nil {
			t.Fatalf("evicted process %d reported crash: %v", proc.PID(), proc.Crash())
		}
	}
}

func TestPoolMaxSizeCapsOwnedProcesses(t *testing.T) {
	baseline := goroutineCount()
	pool := NewPool(PoolConfig{MaxSize: 2, IdleTimeout: 5 * time.Second})
	defer func() { _ = pool.Close(context.Background()) }()

	spec := helperSpec("sleep")
	var created []*ManagedProcess
	for i := 0; i < 5; i++ {
		key := fmt.Sprintf("key-%d", i)
		proc, err := pool.Acquire(context.Background(), key, spec)
		if err != nil {
			t.Fatalf("acquire %s: %v", key, err)
		}
		created = append(created, proc)
		if owned := ownedProcessCount(pool); owned > 2 {
			t.Fatalf("owned processes=%d exceeded MaxSize 2", owned)
		}
		if alive := aliveProcessCount(created); alive > 2 {
			t.Fatalf("live owned processes=%d exceeded MaxSize 2", alive)
		}
		if err := pool.Release(key, proc); err != nil {
			t.Fatalf("release %s: %v", key, err)
		}
	}

	remaining := remainingOwnedPIDs(pool)
	if len(remaining) > 2 {
		t.Fatalf("remaining owned processes=%d exceeded MaxSize 2", len(remaining))
	}
	assertEvictedProcessesDone(t, remaining, created)
	if err := pool.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func TestPoolReleaseUnknownProcess(t *testing.T) {
	pool := NewPool(PoolConfig{MaxSize: 1, IdleTimeout: time.Second})
	defer func() { _ = pool.Close(context.Background()) }()
	if err := pool.Release("x", &ManagedProcess{}); err == nil {
		t.Fatal("expected error releasing unowned process")
	}
	if err := pool.Release("x", nil); err != nil {
		t.Fatalf("nil release should be a no-op: %v", err)
	}
}
