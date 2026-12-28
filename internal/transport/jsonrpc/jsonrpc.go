// Package jsonrpc implements a reusable bidirectional NDJSON JSON-RPC 2.0
// transport over arbitrary reader/writer streams or a managed process.
package jsonrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

const (
	maxFrameBytes   = 4 * 1024 * 1024
	initialBufBytes = 64 * 1024
)

// ErrClosed is returned when the transport is intentionally closed.
var ErrClosed = errors.New("jsonrpc: transport closed")

// RPCError is a JSON-RPC error object returned by the peer.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return "<nil rpc error>"
	}
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// IsMethodNotFound reports whether err is a JSON-RPC method-not-found error.
func IsMethodNotFound(err error) bool {
	var rpcErr *RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == -32601
}

// MalformedFrameError reports an invalid NDJSON frame received from the peer.
type MalformedFrameError struct {
	Line int
	Err  error
}

func (e *MalformedFrameError) Error() string {
	if e == nil {
		return "jsonrpc: malformed frame"
	}
	return fmt.Sprintf("jsonrpc: malformed frame at line %d: %v", e.Line, e.Err)
}

func (e *MalformedFrameError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Message is the wire representation of a JSON-RPC 2.0 frame.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// IDString returns a stable string key for the message ID.
func (m Message) IDString() string {
	return RawIDString(m.ID)
}

// Request is an inbound server-to-client request.
type Request struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// IDString returns a stable string key for the request ID.
func (r Request) IDString() string {
	return RawIDString(r.ID)
}

// RawIDString converts a raw JSON ID token to a string key.
func RawIDString(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) >= 2 && trimmed[0] == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
	}
	return trimmed
}

// NotificationHandler receives inbound server notifications.
type NotificationHandler func(method string, params json.RawMessage)

// RequestHandler receives inbound server-to-client requests. The handler should
// return quickly and may call Respond/RespondError later.
type RequestHandler func(req Request)

// TerminalHandler is invoked once when the transport terminates.
type TerminalHandler func(err error)

type callResult struct {
	result json.RawMessage
	err    error
}

// Transport is a bidirectional NDJSON JSON-RPC 2.0 connection.
type Transport struct {
	reader  io.Reader
	writer  io.Writer
	closeIO func() error
	proc    *process.ManagedProcess

	writerMu sync.Mutex
	nextID   atomic.Int64

	mu          sync.Mutex
	pending     map[string]chan callResult
	notify      NotificationHandler
	request     RequestHandler
	onTerminal  TerminalHandler
	terminalErr error

	done     chan struct{}
	readDone chan struct{}

	failOnce  sync.Once
	closeOnce sync.Once
	closing   atomic.Bool
	closeErr  error
}

// New creates a transport over reader and writer and starts its read loop.
func New(reader io.Reader, writer io.Writer) *Transport {
	var closers []io.Closer
	if closer, ok := reader.(io.Closer); ok {
		closers = append(closers, closer)
	}
	if closer, ok := writer.(io.Closer); ok {
		closers = append(closers, closer)
	}
	closeIO := func() error {
		var firstErr error
		for _, closer := range closers {
			if err := closer.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}
	return newTransport(reader, writer, closeIO, nil)
}

// NewProcess creates a transport bound to a managed child process.
func NewProcess(proc *process.ManagedProcess) *Transport {
	if proc == nil {
		return newTransport(strings.NewReader(""), io.Discard, nil, nil)
	}
	return newTransport(proc.Stdout(), proc.Stdin(), func() error {
		return proc.Stop(context.Background())
	}, proc)
}

func newTransport(reader io.Reader, writer io.Writer, closeIO func() error, proc *process.ManagedProcess) *Transport {
	t := &Transport{
		reader:   reader,
		writer:   writer,
		closeIO:  closeIO,
		proc:     proc,
		pending:  make(map[string]chan callResult),
		done:     make(chan struct{}),
		readDone: make(chan struct{}),
	}
	go t.readLoop()
	return t
}

// SetNotificationHandler installs the inbound notification callback.
func (t *Transport) SetNotificationHandler(handler NotificationHandler) {
	t.mu.Lock()
	t.notify = handler
	t.mu.Unlock()
}

// SetRequestHandler installs the inbound server request callback.
func (t *Transport) SetRequestHandler(handler RequestHandler) {
	t.mu.Lock()
	t.request = handler
	t.mu.Unlock()
}

// SetTerminalHandler installs a callback invoked once on terminal failure.
func (t *Transport) SetTerminalHandler(handler TerminalHandler) {
	t.mu.Lock()
	t.onTerminal = handler
	t.mu.Unlock()
}

// Done closes when the transport terminates.
func (t *Transport) Done() <-chan struct{} {
	return t.done
}

// Err returns the terminal transport error, or nil while alive.
func (t *Transport) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.terminalErr
}

func (t *Transport) readLoop() {
	defer close(t.readDone)
	defer func() {
		if recovered := recover(); recovered != nil {
			t.fail(fmt.Errorf("jsonrpc: reader panic: %v", recovered))
		}
	}()

	scanner := bufio.NewScanner(t.reader)
	scanner.Buffer(make([]byte, initialBufBytes), maxFrameBytes)
	line := 0
	for scanner.Scan() {
		line++
		text := strings.TrimSpace(scanner.Text())
		if text == "" {
			continue
		}
		var msg Message
		if err := json.Unmarshal([]byte(text), &msg); err != nil {
			t.fail(&MalformedFrameError{Line: line, Err: err})
			return
		}
		t.handleMessage(msg)
	}
	if err := scanner.Err(); err != nil {
		if t.closing.Load() {
			t.fail(ErrClosed)
		} else {
			t.fail(fmt.Errorf("jsonrpc: read failed: %w", err))
		}
		return
	}
	if t.proc != nil {
		<-t.proc.Done()
		if crash := t.proc.Crash(); crash != nil {
			t.fail(fmt.Errorf("jsonrpc: process exited: %w", crash))
			return
		}
	}
	t.fail(ErrClosed)
}

func (t *Transport) handleMessage(msg Message) {
	if msg.Method != "" {
		if len(msg.ID) > 0 && string(msg.ID) != "null" {
			req := Request{ID: msg.ID, Method: msg.Method, Params: msg.Params}
			t.mu.Lock()
			handler := t.request
			t.mu.Unlock()
			if handler != nil {
				handler(req)
			} else {
				_ = t.RespondError(req.ID, -32601, "method not found")
			}
			return
		}
		t.mu.Lock()
		handler := t.notify
		t.mu.Unlock()
		if handler != nil {
			handler(msg.Method, msg.Params)
		}
		return
	}
	if len(msg.ID) == 0 {
		return
	}
	key := string(msg.ID)
	t.mu.Lock()
	ch, ok := t.pending[key]
	if ok {
		delete(t.pending, key)
	}
	t.mu.Unlock()
	if !ok {
		return
	}
	if msg.Error != nil {
		ch <- callResult{err: msg.Error}
		return
	}
	ch <- callResult{result: msg.Result}
}

func (t *Transport) fail(err error) {
	t.failOnce.Do(func() {
		t.mu.Lock()
		t.terminalErr = err
		pending := t.pending
		t.pending = make(map[string]chan callResult)
		terminal := t.onTerminal
		t.mu.Unlock()
		for _, ch := range pending {
			select {
			case ch <- callResult{err: err}:
			default:
			}
		}
		close(t.done)
		if terminal != nil {
			terminal(err)
		}
	})
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	data, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("jsonrpc: encode params: %w", err)
	}
	return json.RawMessage(data), nil
}

func marshalResult(result any) (json.RawMessage, error) {
	if result == nil {
		return json.RawMessage("null"), nil
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("jsonrpc: encode result: %w", err)
	}
	return json.RawMessage(data), nil
}

func (t *Transport) writeMessage(msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("jsonrpc: encode message: %w", err)
	}
	data = append(data, '\n')
	t.writerMu.Lock()
	_, writeErr := t.writer.Write(data)
	t.writerMu.Unlock()
	if writeErr != nil {
		err = fmt.Errorf("jsonrpc: write failed: %w", writeErr)
		t.fail(err)
		return err
	}
	return nil
}

// Call invokes method and decodes the response into result when non-nil.
func (t *Transport) Call(ctx context.Context, method string, params any, result any) error {
	return t.call(ctx, method, params, result, nil)
}

// CallWithSent invokes method and calls onSent after the request frame has
// been written to the transport.
func (t *Transport) CallWithSent(ctx context.Context, method string, params any, result any, onSent func()) error {
	return t.call(ctx, method, params, result, onSent)
}

func (t *Transport) call(ctx context.Context, method string, params any, result any, onSent func()) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.Err(); err != nil {
		return err
	}
	paramsRaw, err := marshalParams(params)
	if err != nil {
		return err
	}
	id := t.nextID.Add(1)
	rawID := json.RawMessage(strconv.FormatInt(id, 10))
	key := string(rawID)
	ch := make(chan callResult, 1)
	if err := t.registerPending(key, ch); err != nil {
		return err
	}
	msg := Message{JSONRPC: "2.0", ID: rawID, Method: method, Params: paramsRaw}
	if err := t.writeMessage(msg); err != nil {
		t.removePending(key)
		return err
	}
	if onSent != nil {
		onSent()
	}
	return t.waitCall(ctx, method, result, key, ch)
}

func (t *Transport) registerPending(key string, ch chan callResult) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.terminalErr != nil {
		return t.terminalErr
	}
	t.pending[key] = ch
	return nil
}

func (t *Transport) removePending(key string) {
	t.mu.Lock()
	delete(t.pending, key)
	t.mu.Unlock()
}

func (t *Transport) waitCall(ctx context.Context, method string, result any, key string, ch chan callResult) error {
	select {
	case response := <-ch:
		if response.err != nil {
			return response.err
		}
		return decodeCallResult(method, response.result, result)
	case <-ctx.Done():
		t.removePending(key)
		return ctx.Err()
	case <-t.done:
		return t.callDone(ch)
	}
}

func decodeCallResult(method string, raw json.RawMessage, result any) error {
	if result == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, result); err != nil {
		return fmt.Errorf("jsonrpc: decode %s result: %w", method, err)
	}
	return nil
}

func (t *Transport) callDone(ch chan callResult) error {
	select {
	case response := <-ch:
		if response.err != nil {
			return response.err
		}
		return nil
	default:
	}
	if err := t.Err(); err != nil {
		return err
	}
	return ErrClosed
}

// Notify sends a JSON-RPC notification without an ID.
func (t *Transport) Notify(ctx context.Context, method string, params any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.Err(); err != nil {
		return err
	}
	paramsRaw, err := marshalParams(params)
	if err != nil {
		return err
	}
	return t.writeMessage(Message{JSONRPC: "2.0", Method: method, Params: paramsRaw})
}

// Respond sends a successful reply to an inbound server request.
func (t *Transport) Respond(id json.RawMessage, result any) error {
	resultRaw, err := marshalResult(result)
	if err != nil {
		return err
	}
	return t.writeMessage(Message{JSONRPC: "2.0", ID: id, Result: resultRaw})
}

// RespondError sends an error reply to an inbound server request.
func (t *Transport) RespondError(id json.RawMessage, code int, message string) error {
	return t.writeMessage(Message{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &RPCError{Code: code, Message: message},
	})
}

// Close terminates the transport, fails pending calls, and waits for the read
// loop to exit.
func (t *Transport) Close() error {
	t.closing.Store(true)
	t.fail(ErrClosed)
	t.closeOnce.Do(func() {
		if t.closeIO != nil {
			t.closeErr = t.closeIO()
		}
	})
	<-t.readDone
	return t.closeErr
}
