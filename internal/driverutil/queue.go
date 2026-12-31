// Package driverutil provides small shared helpers for driver implementations.
package driverutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

// EventQueue is a mutex-protected event stream with deterministic shutdown.
type EventQueue struct {
	mu          sync.Mutex
	events      []core.Event
	terminalErr error
	finished    bool
	closed      bool
	wake        chan struct{}
	closeCh     chan struct{}
	closeOnce   sync.Once
}

// NewEventQueue creates an empty event queue.
func NewEventQueue() *EventQueue {
	return &EventQueue{
		wake:    make(chan struct{}, 1),
		closeCh: make(chan struct{}),
	}
}

func (q *EventQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// Push appends one event unless the queue is finished or closed.
func (q *EventQueue) Push(event core.Event) {
	q.mu.Lock()
	if q.finished || q.closed {
		q.mu.Unlock()
		return
	}
	q.events = append(q.events, event)
	q.mu.Unlock()
	q.signal()
}

// Finish terminates the stream with err, or with io.EOF when err is nil.
func (q *EventQueue) Finish(err error) {
	q.mu.Lock()
	if q.finished || q.closed {
		q.mu.Unlock()
		return
	}
	q.finished = true
	q.terminalErr = err
	q.mu.Unlock()
	q.signal()
}

// Close closes the queue and wakes blocked readers.
func (q *EventQueue) Close() error {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.closeOnce.Do(func() { close(q.closeCh) })
	q.signal()
	return nil
}

// Next returns the next queued event, terminal error, or io.EOF.
func (q *EventQueue) Next(ctx context.Context) (core.Event, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		q.mu.Lock()
		if len(q.events) > 0 {
			event := q.events[0]
			q.events = q.events[1:]
			q.mu.Unlock()
			return event, nil
		}
		if q.terminalErr != nil {
			err := q.terminalErr
			q.mu.Unlock()
			return core.Event{}, err
		}
		if q.finished || q.closed {
			q.mu.Unlock()
			return core.Event{}, io.EOF
		}
		q.mu.Unlock()

		select {
		case <-q.wake:
		case <-q.closeCh:
			return core.Event{}, io.EOF
		case <-ctx.Done():
			return core.Event{}, ctx.Err()
		}
	}
}

// StateError returns the standard pre-start or post-close error.
func StateError(driver, operation string, started, closed bool) error {
	if closed {
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driver, operation)
	}
	if !started {
		return core.WrapError(core.ErrDriverNotStarted, core.KindUnavailable, driver, operation)
	}
	return nil
}

// TerminalError wraps a transport failure as a structured SDK error.
func TerminalError(driver, operation string, err error) error {
	if err == nil {
		err = errors.New("transport terminated")
	}
	kind := core.KindUnavailable
	var malformed *jsonrpc.MalformedFrameError
	if errors.As(err, &malformed) {
		kind = core.KindNativeFailure
	}
	return core.WrapError(err, kind, driver, operation)
}

// OperationError wraps a non-terminal operation failure.
func OperationError(driver, operation string, kind core.ErrorKind, err error) error {
	if err == nil {
		err = errors.New("operation failed")
	}
	return core.WrapError(err, kind, driver, operation)
}

// NotFoundError wraps a missing-resource failure with a sentinel.
func NotFoundError(driver, operation string, sentinel error, cause error) error {
	if sentinel == nil {
		sentinel = core.ErrSessionNotFound
	}
	if cause == nil {
		return core.WrapError(sentinel, core.KindNativeRejection, driver, operation)
	}
	return core.WrapError(fmt.Errorf("%w: %w", sentinel, cause), core.KindNativeRejection, driver, operation)
}

// LinkContext returns a context canceled when either primary or secondary is
// canceled. The returned cancel function stops the link and releases resources.
func LinkContext(primary, secondary context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(primary)
	var stop func() bool
	if secondary != nil {
		stop = context.AfterFunc(secondary, cancel)
	}
	return ctx, func() {
		if stop != nil {
			stop()
		}
		cancel()
	}
}
