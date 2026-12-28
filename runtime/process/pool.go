package process

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
)

const defaultPoolIdleTimeout = 30 * time.Second

// PoolConfig bounds a Pool's concurrency and idle lifetime.
type PoolConfig struct {
	MaxSize     int
	IdleTimeout time.Duration
}

type poolEntry struct {
	key       string
	proc      *ManagedProcess
	idleSince time.Time
	idle      bool
}

// Pool manages reusable managed processes with bounded concurrency and idle
// reclamation.
type Pool struct {
	maxSize     int
	idleTimeout time.Duration
	ctx         context.Context
	cancel      context.CancelFunc

	slots      chan struct{}
	closeCh    chan struct{}
	reaperDone chan struct{}

	allocMu sync.Mutex

	mu     sync.Mutex
	closed bool
	idle   map[string][]*poolEntry
	owned  map[*ManagedProcess]*poolEntry

	starts sync.WaitGroup
}

// NewPool constructs a pooled process manager.
func NewPool(cfg PoolConfig) *Pool {
	maxSize := cfg.MaxSize
	if maxSize <= 0 {
		maxSize = 1
	}
	idleTimeout := cfg.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultPoolIdleTimeout
	}
	poolCtx, cancel := context.WithCancel(context.Background())
	p := &Pool{
		maxSize:     maxSize,
		idleTimeout: idleTimeout,
		ctx:         poolCtx,
		cancel:      cancel,
		slots:       make(chan struct{}, maxSize),
		closeCh:     make(chan struct{}),
		reaperDone:  make(chan struct{}),
		idle:        make(map[string][]*poolEntry),
		owned:       make(map[*ManagedProcess]*poolEntry),
	}
	go p.reapLoop()
	return p
}

func (p *Pool) acquireSlot(ctx context.Context) error {
	select {
	case p.slots <- struct{}{}:
	case <-p.closeCh:
		return core.ErrDriverClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-p.closeCh:
		<-p.slots
		return core.ErrDriverClosed
	default:
		return nil
	}
}

func (p *Pool) releaseSlot() {
	select {
	case <-p.slots:
	default:
	}
}

func (p *Pool) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// Acquire reuses an idle process for key or starts a new one. Process lifetime
// is bound to the pool, while ctx only bounds slot waiting and startup.
func (p *Pool) Acquire(ctx context.Context, key string, spec Spec) (*ManagedProcess, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := p.acquireSlot(ctx); err != nil {
		return nil, err
	}
	acquired := true
	defer func() {
		if acquired {
			p.releaseSlot()
		}
	}()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, core.ErrDriverClosed
	}
	if proc := p.takeIdleLocked(key); proc != nil {
		p.mu.Unlock()
		acquired = false
		return proc, nil
	}
	p.starts.Add(1)
	p.mu.Unlock()
	defer p.starts.Done()

	proc, err := p.acquireNew(ctx, key, spec)
	if err != nil {
		return nil, err
	}
	acquired = false
	return proc, nil
}

func (p *Pool) acquireNew(ctx context.Context, key string, spec Spec) (*ManagedProcess, error) {
	p.allocMu.Lock()
	defer p.allocMu.Unlock()

	p.mu.Lock()
	if err := p.recheckSlowPathLocked(ctx); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	if proc := p.takeIdleLocked(key); proc != nil {
		p.mu.Unlock()
		return proc, nil
	}
	evicted, capacityErr := p.reserveCapacityLocked()
	p.mu.Unlock()

	for _, old := range evicted {
		_ = old.Stop(context.Background())
	}
	if capacityErr != nil {
		return nil, capacityErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	proc, err := Start(p.ctx, spec)
	if err != nil {
		if p.isClosed() {
			return nil, core.ErrDriverClosed
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = proc.Stop(context.Background())
		return nil, err
	}
	if err := p.registerProcess(proc, key); err != nil {
		_ = proc.Stop(context.Background())
		return nil, err
	}
	return proc, nil
}

func (p *Pool) recheckSlowPathLocked(ctx context.Context) error {
	if p.closed {
		return core.ErrDriverClosed
	}
	return ctx.Err()
}

func (p *Pool) registerProcess(proc *ManagedProcess, key string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return core.ErrDriverClosed
	}
	p.owned[proc] = &poolEntry{key: key, proc: proc}
	return nil
}

func (p *Pool) reserveCapacityLocked() ([]*ManagedProcess, error) {
	var evicted []*ManagedProcess
	for len(p.owned) >= p.maxSize {
		oldest := p.oldestIdleLocked()
		if oldest == nil {
			return evicted, fmt.Errorf("process: pool capacity exhausted with no idle process")
		}
		p.removeIdleEntryLocked(oldest)
		evicted = append(evicted, oldest.proc)
	}
	return evicted, nil
}

func (p *Pool) oldestIdleLocked() *poolEntry {
	var oldest *poolEntry
	for _, list := range p.idle {
		for _, entry := range list {
			if oldest == nil || entry.idleSince.Before(oldest.idleSince) {
				oldest = entry
			}
		}
	}
	return oldest
}

func (p *Pool) removeIdleEntryLocked(entry *poolEntry) {
	list := p.idle[entry.key]
	for i, candidate := range list {
		if candidate == entry {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(p.idle, entry.key)
	} else {
		p.idle[entry.key] = list
	}
	delete(p.owned, entry.proc)
	entry.idle = false
}

func (p *Pool) takeIdleLocked(key string) *ManagedProcess {
	list := p.idle[key]
	for len(list) > 0 {
		entry := list[len(list)-1]
		list = list[:len(list)-1]
		if len(list) == 0 {
			delete(p.idle, key)
		} else {
			p.idle[key] = list
		}
		entry.idle = false
		if entry.proc.isDone() {
			delete(p.owned, entry.proc)
			entry.proc.closePipes()
			continue
		}
		return entry.proc
	}
	return nil
}

// Release returns a process to the idle set or disposes of it if the pool is
// closed or the process has already exited.
func (p *Pool) Release(key string, proc *ManagedProcess) error {
	if proc == nil {
		return nil
	}

	p.mu.Lock()
	entry, ok := p.owned[proc]
	if !ok {
		closed := p.closed
		p.mu.Unlock()
		if closed {
			p.releaseSlot()
			return nil
		}
		return fmt.Errorf("process: released process is not owned by pool")
	}
	if entry.idle {
		p.mu.Unlock()
		return fmt.Errorf("process: process %d was already released", proc.PID())
	}
	if entry.key != key {
		delete(p.owned, proc)
		p.mu.Unlock()
		p.releaseSlot()
		_ = proc.Stop(context.Background())
		return fmt.Errorf("process: release key %q does not match acquired key %q", key, entry.key)
	}
	if p.closed || proc.isDone() {
		delete(p.owned, proc)
		p.mu.Unlock()
		p.releaseSlot()
		_ = proc.Stop(context.Background())
		return nil
	}
	entry.idle = true
	entry.idleSince = time.Now()
	p.idle[key] = append(p.idle[key], entry)
	p.mu.Unlock()
	p.releaseSlot()
	return nil
}

// Close rejects new acquisitions and deterministically stops all owned
// idle and active processes.
func (p *Pool) Close(ctx context.Context) error {
	p.mu.Lock()
	firstClose := !p.closed
	if firstClose {
		p.closed = true
		close(p.closeCh)
	}
	procs := make([]*ManagedProcess, 0, len(p.owned))
	for proc := range p.owned {
		procs = append(procs, proc)
	}
	p.idle = make(map[string][]*poolEntry)
	p.owned = make(map[*ManagedProcess]*poolEntry)
	p.mu.Unlock()
	if firstClose {
		p.cancel()
	}

	var firstErr error
	for _, proc := range procs {
		if err := proc.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	p.starts.Wait()
	<-p.reaperDone
	return firstErr
}

func (p *Pool) reapLoop() {
	defer close(p.reaperDone)
	interval := p.idleTimeout / 2
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	if interval > time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.closeCh:
			return
		case now := <-ticker.C:
			for _, proc := range p.reapExpired(now) {
				_ = proc.Stop(context.Background())
			}
		}
	}
}

func (p *Pool) reapExpired(now time.Time) []*ManagedProcess {
	var toStop []*ManagedProcess
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	for key, list := range p.idle {
		kept := list[:0]
		for _, entry := range list {
			if entry.proc.isDone() || now.Sub(entry.idleSince) >= p.idleTimeout {
				delete(p.owned, entry.proc)
				toStop = append(toStop, entry.proc)
				continue
			}
			kept = append(kept, entry)
		}
		if len(kept) == 0 {
			delete(p.idle, key)
		} else {
			p.idle[key] = kept
		}
	}
	return toStop
}
