// Package pirpc implements a reusable NDJSON stdio RPC client for the Pi CLI
// native RPC mode. It supports command responses, flat session events, and
// extension UI interactions with process crash attribution.
package pirpc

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
var ErrClosed = errors.New("pirpc: transport closed")

// MalformedFrameError reports an invalid JSONL frame received from Pi.
type MalformedFrameError struct {
	Line int
	Err  error
}

func (e *MalformedFrameError) Error() string {
	if e == nil {
		return "pirpc: malformed frame"
	}
	return fmt.Sprintf("pirpc: malformed frame at line %d: %v", e.Line, e.Err)
}

func (e *MalformedFrameError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// CommandError reports a Pi command rejection.
type CommandError struct {
	Command string
	Message string
}

func (e *CommandError) Error() string {
	if e == nil {
		return "pirpc: command failed"
	}
	return fmt.Sprintf("pirpc: %s failed: %s", e.Command, e.Message)
}

// IsNotFound reports whether err indicates a missing session or resource.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	var cmdErr *CommandError
	if errors.As(err, &cmdErr) {
		return strings.Contains(strings.ToLower(cmdErr.Message), "not found")
	}
	return false
}

// ModelInfo is one configured Pi model object.
type ModelInfo struct {
	ID            string   `json:"id"`
	Name          string   `json:"name,omitempty"`
	Provider      string   `json:"provider,omitempty"`
	API           string   `json:"api,omitempty"`
	BaseURL       string   `json:"baseUrl,omitempty"`
	Reasoning     bool     `json:"reasoning,omitempty"`
	ContextWindow int      `json:"contextWindow,omitempty"`
	MaxTokens     int      `json:"maxTokens,omitempty"`
	Input         []string `json:"input,omitempty"`
}

// SessionState mirrors the get_state response data.
type SessionState struct {
	Model         *ModelInfo `json:"model,omitempty"`
	ThinkingLevel string     `json:"thinkingLevel,omitempty"`
	IsStreaming   bool       `json:"isStreaming,omitempty"`
	SessionFile   string     `json:"sessionFile,omitempty"`
	SessionID     string     `json:"sessionId,omitempty"`
	SessionName   string     `json:"sessionName,omitempty"`
	MessageCount  int        `json:"messageCount,omitempty"`
}

// AgentMessage is one Pi message object.
type AgentMessage struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content,omitempty"`
	Timestamp    float64         `json:"timestamp,omitempty"`
	StopReason   string          `json:"stopReason,omitempty"`
	ErrorMessage string          `json:"errorMessage,omitempty"`
	ToolCallID   string          `json:"toolCallId,omitempty"`
	ToolName     string          `json:"toolName,omitempty"`
	IsError      bool            `json:"isError,omitempty"`
	Provider     string          `json:"provider,omitempty"`
	Model        string          `json:"model,omitempty"`
}

// ToolCall is a completed tool call embedded in an assistant message event.
type ToolCall struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// AssistantMessageEvent is the nested streaming update object.
type AssistantMessageEvent struct {
	Type     string    `json:"type"`
	Delta    string    `json:"delta,omitempty"`
	Content  string    `json:"content,omitempty"`
	ToolCall *ToolCall `json:"toolCall,omitempty"`
	ToolName string    `json:"toolName,omitempty"`
	ID       string    `json:"id,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// Event is one flat Pi session event record.
type Event struct {
	Type                  string                 `json:"type"`
	Message               *AgentMessage          `json:"message,omitempty"`
	AssistantMessageEvent *AssistantMessageEvent `json:"assistantMessageEvent,omitempty"`
	ToolCallID            string                 `json:"toolCallId,omitempty"`
	ToolName              string                 `json:"toolName,omitempty"`
	Args                  map[string]any         `json:"args,omitempty"`
	PartialResult         json.RawMessage        `json:"partialResult,omitempty"`
	Result                json.RawMessage        `json:"result,omitempty"`
	IsError               bool                   `json:"isError,omitempty"`
	Aborted               bool                   `json:"aborted,omitempty"`
	WillRetry             bool                   `json:"willRetry,omitempty"`
	Attempt               int                    `json:"attempt,omitempty"`
	MaxAttempts           int                    `json:"maxAttempts,omitempty"`
	DelayMS               int                    `json:"delayMs,omitempty"`
	ErrorMessage          string                 `json:"errorMessage,omitempty"`
	Success               bool                   `json:"success,omitempty"`
	FinalError            string                 `json:"finalError,omitempty"`
	Error                 string                 `json:"error,omitempty"`
	Reason                string                 `json:"reason,omitempty"`
}

// UIRequest is an extension UI dialog request from Pi.
type UIRequest struct {
	Type        string   `json:"type"`
	ID          string   `json:"id"`
	Method      string   `json:"method"`
	Title       string   `json:"title,omitempty"`
	Message     string   `json:"message,omitempty"`
	Options     []string `json:"options,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Prefill     string   `json:"prefill,omitempty"`
	Timeout     float64  `json:"timeout,omitempty"`
}

// PromptAck is the prompt command response data.
type PromptAck struct {
	Disposition string `json:"disposition,omitempty"`
}

// CommandInfo is one discoverable Pi command.
type CommandInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
}

// EventHandler receives session events.
type EventHandler func(Event)

// UIRequestHandler receives extension UI dialog requests.
type UIRequestHandler func(UIRequest)

// TerminalHandler is invoked once when the transport terminates.
type TerminalHandler func(error)

type callResult struct {
	data json.RawMessage
	err  error
}

type wireLine struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Command string          `json:"command,omitempty"`
	Success *bool           `json:"success,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// Client is a Pi native RPC client bound to a managed process.
type Client struct {
	proc   *process.ManagedProcess
	reader io.Reader
	writer io.Writer

	writerMu sync.Mutex
	nextID   atomic.Int64

	mu          sync.Mutex
	pending     map[string]chan callResult
	onEvent     EventHandler
	onUI        UIRequestHandler
	onTerminal  TerminalHandler
	terminalErr error

	done     chan struct{}
	readDone chan struct{}

	failOnce  sync.Once
	closeOnce sync.Once
	closing   atomic.Bool
	closeErr  error
}

// NewClient creates a client and starts its JSONL read loop.
func NewClient(proc *process.ManagedProcess) *Client {
	var reader io.Reader
	var writer io.Writer
	if proc != nil {
		reader = proc.Stdout()
		writer = proc.Stdin()
	} else {
		reader = strings.NewReader("")
		writer = io.Discard
	}
	c := &Client{
		proc:     proc,
		reader:   reader,
		writer:   writer,
		pending:  make(map[string]chan callResult),
		done:     make(chan struct{}),
		readDone: make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// SetEventHandler installs the streaming event callback.
func (c *Client) SetEventHandler(handler EventHandler) {
	c.mu.Lock()
	c.onEvent = handler
	c.mu.Unlock()
}

// SetUIRequestHandler installs the extension UI request callback.
func (c *Client) SetUIRequestHandler(handler UIRequestHandler) {
	c.mu.Lock()
	c.onUI = handler
	c.mu.Unlock()
}

// SetTerminalHandler installs the terminal failure callback.
func (c *Client) SetTerminalHandler(handler TerminalHandler) {
	c.mu.Lock()
	c.onTerminal = handler
	c.mu.Unlock()
}

// Done closes when the transport terminates.
func (c *Client) Done() <-chan struct{} {
	return c.done
}

// Err returns the terminal transport error, or nil while alive.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.terminalErr
}

func (c *Client) readLoop() {
	defer close(c.readDone)
	defer func() {
		if recovered := recover(); recovered != nil {
			c.fail(fmt.Errorf("pirpc: reader panic: %v", recovered))
		}
	}()
	scanner := bufio.NewScanner(c.reader)
	scanner.Buffer(make([]byte, initialBufBytes), maxFrameBytes)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		if err := c.handleLine(lineNo, []byte(raw)); err != nil {
			c.fail(err)
			return
		}
	}
	if err := scanner.Err(); err != nil {
		if c.closing.Load() {
			c.fail(ErrClosed)
		} else {
			c.fail(fmt.Errorf("pirpc: read failed: %w", err))
		}
		return
	}
	c.failOnEOF()
}

func (c *Client) failOnEOF() {
	if c.closing.Load() {
		c.fail(ErrClosed)
		return
	}
	if c.proc != nil {
		<-c.proc.Done()
		if crash := c.proc.Crash(); crash != nil {
			c.fail(fmt.Errorf("pirpc: process exited: %w", crash))
			return
		}
	}
	c.fail(ErrClosed)
}

func (c *Client) handleLine(lineNo int, raw []byte) error {
	var line wireLine
	if err := json.Unmarshal(raw, &line); err != nil {
		return &MalformedFrameError{Line: lineNo, Err: err}
	}
	switch line.Type {
	case "":
		var event Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return &MalformedFrameError{Line: lineNo, Err: err}
		}
		return nil
	case "response":
		c.handleResponse(line)
	case "extension_ui_request":
		c.handleUIRequest(raw)
	default:
		c.handleEvent(raw)
	}
	return nil
}

func (c *Client) handleResponse(line wireLine) {
	ch, ok := c.takePending(line.ID)
	if !ok {
		return
	}
	if line.Success != nil && !*line.Success {
		message := line.Error
		if message == "" {
			message = "command failed"
		}
		ch <- callResult{err: &CommandError{Command: line.Command, Message: message}}
		return
	}
	ch <- callResult{data: line.Data}
}

func (c *Client) handleEvent(raw []byte) {
	var event Event
	if err := json.Unmarshal(raw, &event); err != nil {
		return
	}
	c.mu.Lock()
	handler := c.onEvent
	c.mu.Unlock()
	if handler != nil {
		handler(event)
	}
}

func (c *Client) handleUIRequest(raw []byte) {
	var request UIRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return
	}
	c.mu.Lock()
	handler := c.onUI
	c.mu.Unlock()
	if handler != nil {
		handler(request)
	}
}

func (c *Client) takePending(id string) (chan callResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	return ch, ok
}

func (c *Client) fail(err error) {
	c.failOnce.Do(func() {
		c.mu.Lock()
		c.terminalErr = err
		pending := c.pending
		c.pending = make(map[string]chan callResult)
		terminal := c.onTerminal
		c.mu.Unlock()
		for _, ch := range pending {
			select {
			case ch <- callResult{err: err}:
			default:
			}
		}
		close(c.done)
		if terminal != nil {
			terminal(err)
		}
	})
}

func (c *Client) call(ctx context.Context, commandType string, payload map[string]any, onSent func()) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	body := make(map[string]any, len(payload)+2)
	for key, value := range payload {
		body[key] = value
	}
	id := strconv.FormatInt(c.nextID.Add(1), 10)
	body["type"] = commandType
	body["id"] = id
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("pirpc: encode %s: %w", commandType, err)
	}
	encoded = append(encoded, '\n')
	ch := make(chan callResult, 1)
	if err := c.registerPending(id, ch); err != nil {
		return nil, err
	}
	if err := c.writeLine(encoded); err != nil {
		c.removePending(id)
		return nil, err
	}
	if onSent != nil {
		onSent()
	}
	return c.waitCall(ctx, id, ch)
}

func (c *Client) registerPending(id string, ch chan callResult) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.terminalErr != nil {
		return c.terminalErr
	}
	c.pending[id] = ch
	return nil
}

func (c *Client) removePending(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *Client) writeLine(encoded []byte) error {
	c.writerMu.Lock()
	_, err := c.writer.Write(encoded)
	c.writerMu.Unlock()
	if err != nil {
		wrapped := fmt.Errorf("pirpc: write failed: %w", err)
		c.fail(wrapped)
		return wrapped
	}
	return nil
}

func (c *Client) waitCall(ctx context.Context, id string, ch chan callResult) (json.RawMessage, error) {
	select {
	case response := <-ch:
		if response.err != nil {
			return nil, response.err
		}
		return response.data, nil
	case <-ctx.Done():
		c.removePending(id)
		return nil, ctx.Err()
	case <-c.done:
		return c.callDone(ch)
	}
}

func (c *Client) callDone(ch chan callResult) (json.RawMessage, error) {
	select {
	case response := <-ch:
		if response.err != nil {
			return nil, response.err
		}
		return response.data, nil
	default:
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	return nil, ErrClosed
}

func decodeData[T any](raw json.RawMessage) (T, error) {
	var out T
	if len(raw) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

// NewSession starts a fresh Pi session.
func (c *Client) NewSession(ctx context.Context) error {
	raw, err := c.call(ctx, "new_session", map[string]any{}, nil)
	if err != nil {
		return err
	}
	result, err := decodeData[struct {
		Cancelled bool `json:"cancelled"`
	}](raw)
	if err != nil {
		return err
	}
	if result.Cancelled {
		return &CommandError{Command: "new_session", Message: "session switch cancelled"}
	}
	return nil
}

// SwitchSession loads an existing session file.
func (c *Client) SwitchSession(ctx context.Context, sessionPath string) error {
	raw, err := c.call(ctx, "switch_session", map[string]any{"sessionPath": sessionPath}, nil)
	if err != nil {
		return err
	}
	result, err := decodeData[struct {
		Cancelled bool `json:"cancelled"`
	}](raw)
	if err != nil {
		return err
	}
	if result.Cancelled {
		return &CommandError{Command: "switch_session", Message: "session switch cancelled"}
	}
	return nil
}

// SetSessionName updates the current session name.
func (c *Client) SetSessionName(ctx context.Context, name string) error {
	_, err := c.call(ctx, "set_session_name", map[string]any{"name": name}, nil)
	return err
}

// GetState returns the current session state.
func (c *Client) GetState(ctx context.Context) (SessionState, error) {
	raw, err := c.call(ctx, "get_state", map[string]any{}, nil)
	if err != nil {
		return SessionState{}, err
	}
	return decodeData[SessionState](raw)
}

// GetMessages returns the current session messages.
func (c *Client) GetMessages(ctx context.Context) ([]AgentMessage, error) {
	raw, err := c.call(ctx, "get_messages", map[string]any{}, nil)
	if err != nil {
		return nil, err
	}
	result, err := decodeData[struct {
		Messages []AgentMessage `json:"messages"`
	}](raw)
	if err != nil {
		return nil, err
	}
	return result.Messages, nil
}

// GetCommands returns discoverable Pi commands, including skills.
func (c *Client) GetCommands(ctx context.Context) ([]CommandInfo, error) {
	raw, err := c.call(ctx, "get_commands", map[string]any{}, nil)
	if err != nil {
		return nil, err
	}
	result, err := decodeData[struct {
		Commands []CommandInfo `json:"commands"`
	}](raw)
	if err != nil {
		return nil, err
	}
	return result.Commands, nil
}

// Prompt submits a prompt for asynchronous streaming.
func (c *Client) Prompt(ctx context.Context, message string, onSent func()) (PromptAck, error) {
	raw, err := c.call(ctx, "prompt", map[string]any{"message": message}, onSent)
	if err != nil {
		return PromptAck{}, err
	}
	return decodeData[PromptAck](raw)
}

// Abort aborts the active operation and waits for Pi to become idle.
func (c *Client) Abort(ctx context.Context) error {
	_, err := c.call(ctx, "abort", map[string]any{}, nil)
	return err
}

// AbortRetry cancels an active auto-retry backoff or retry attempt.
func (c *Client) AbortRetry(ctx context.Context) error {
	_, err := c.call(ctx, "abort_retry", map[string]any{}, nil)
	return err
}

// GetAvailableModels returns configured models.
func (c *Client) GetAvailableModels(ctx context.Context) ([]ModelInfo, error) {
	raw, err := c.call(ctx, "get_available_models", map[string]any{}, nil)
	if err != nil {
		return nil, err
	}
	result, err := decodeData[struct {
		Models []ModelInfo `json:"models"`
	}](raw)
	if err != nil {
		return nil, err
	}
	return result.Models, nil
}

// SetModel switches the current session model.
func (c *Client) SetModel(ctx context.Context, provider, modelID string) error {
	_, err := c.call(ctx, "set_model", map[string]any{"provider": provider, "modelId": modelID}, nil)
	return err
}

// SetThinkingLevel updates the current session thinking level.
func (c *Client) SetThinkingLevel(ctx context.Context, level string) error {
	_, err := c.call(ctx, "set_thinking_level", map[string]any{"level": level}, nil)
	return err
}

// RespondUI sends an extension_ui_response record. Pi does not send a command
// response for extension UI replies.
func (c *Client) RespondUI(ctx context.Context, requestID string, fields map[string]any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.Err(); err != nil {
		return err
	}
	body := make(map[string]any, len(fields)+2)
	for key, value := range fields {
		body[key] = value
	}
	body["type"] = "extension_ui_response"
	body["id"] = requestID
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("pirpc: encode extension_ui_response: %w", err)
	}
	encoded = append(encoded, '\n')
	return c.writeLine(encoded)
}

// Close terminates the client and stops the underlying managed process.
func (c *Client) Close() error {
	return c.CloseWithContext(context.Background())
}

// CloseWithContext terminates the client and stops the managed process using
// the supplied context for graceful shutdown.
func (c *Client) CloseWithContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c.closing.Store(true)
	c.fail(ErrClosed)
	c.closeOnce.Do(func() {
		if c.proc != nil {
			c.closeErr = c.proc.Stop(ctx)
		}
	})
	<-c.readDone
	return c.closeErr
}
