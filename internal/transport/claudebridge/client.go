// Package claudebridge provides the NDJSON JSON-RPC client and embedded
// Node.js bridge script that isolates the Claude Agent SDK runtime.
package claudebridge

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

//go:embed bridge.mjs
var bridgeScript []byte

// Script returns the embedded ESM bridge source.
func Script() []byte {
	script := make([]byte, len(bridgeScript))
	copy(script, bridgeScript)
	return script
}

// ErrorCodeSessionNotFound is returned by the bridge for missing sessions.
const ErrorCodeSessionNotFound = -32001

// InitializeResult is returned by the bridge handshake.
type InitializeResult struct {
	ProtocolVersion int `json:"protocolVersion"`
}

// ModelInfo describes a model exposed by the SDK.
type ModelInfo struct {
	ID            string            `json:"id"`
	Name          string            `json:"name,omitempty"`
	Provider      string            `json:"provider,omitempty"`
	Description   string            `json:"description,omitempty"`
	Default       bool              `json:"default,omitempty"`
	Reasoning     bool              `json:"reasoning,omitempty"`
	ContextWindow int               `json:"contextWindow,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// Session describes a created or resumed bridge session.
type Session struct {
	SessionID string            `json:"sessionId"`
	WorkDir   string            `json:"workDir,omitempty"`
	Model     string            `json:"model,omitempty"`
	Effort    string            `json:"effort,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// SessionSummary is one entry in the session catalog.
type SessionSummary struct {
	ID        string            `json:"id"`
	Title     string            `json:"title,omitempty"`
	WorkDir   string            `json:"workDir,omitempty"`
	Model     string            `json:"model,omitempty"`
	UpdatedAt string            `json:"updatedAt,omitempty"`
	Archived  bool              `json:"archived,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// SessionPage is a cursor-paginated session listing.
type SessionPage struct {
	Sessions   []SessionSummary `json:"sessions"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

// HistoryItem is one persisted work item in a historical turn.
type HistoryItem struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind,omitempty"`
	Role      string         `json:"role,omitempty"`
	Tool      string         `json:"tool,omitempty"`
	Text      string         `json:"text,omitempty"`
	Status    string         `json:"status,omitempty"`
	Timestamp string         `json:"timestamp,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

// HistoryTurn is one persisted turn.
type HistoryTurn struct {
	ID          string        `json:"id"`
	SessionID   string        `json:"sessionId,omitempty"`
	Prompt      string        `json:"prompt,omitempty"`
	Status      string        `json:"status,omitempty"`
	StartedAt   string        `json:"startedAt,omitempty"`
	CompletedAt string        `json:"completedAt,omitempty"`
	Items       []HistoryItem `json:"items,omitempty"`
	Error       string        `json:"error,omitempty"`
}

// HistoryPage is a cursor-paginated history response.
type HistoryPage struct {
	Turns      []HistoryTurn `json:"turns"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

// Settings is a scope-keyed runtime configuration snapshot.
type Settings struct {
	Scope  string         `json:"scope"`
	Values map[string]any `json:"values"`
}

// QuestionOption is one selectable question choice.
type QuestionOption struct {
	Label       string `json:"label"`
	Value       string `json:"value,omitempty"`
	Description string `json:"description,omitempty"`
}

// Question is one question inside a question request event.
type Question struct {
	ID          string           `json:"id"`
	Header      string           `json:"header,omitempty"`
	Question    string           `json:"question"`
	Options     []QuestionOption `json:"options,omitempty"`
	Multiple    bool             `json:"multiple,omitempty"`
	AllowCustom bool             `json:"allowCustom,omitempty"`
}

// Event is a normalized bridge notification event.
type Event struct {
	Type       string     `json:"type"`
	SessionID  string     `json:"sessionId,omitempty"`
	TurnID     string     `json:"turnId,omitempty"`
	RequestID  string     `json:"requestId,omitempty"`
	Text       string     `json:"text,omitempty"`
	Reasoning  string     `json:"reasoning,omitempty"`
	Delta      string     `json:"delta,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
	Tool       string     `json:"tool,omitempty"`
	Command    string     `json:"command,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	Status     string     `json:"status,omitempty"`
	Output     string     `json:"output,omitempty"`
	Message    string     `json:"message,omitempty"`
	Error      string     `json:"error,omitempty"`
	Options    []string   `json:"options,omitempty"`
	Questions  []Question `json:"questions,omitempty"`
	IsError    bool       `json:"isError,omitempty"`
	ExitCode   *int       `json:"exitCode,omitempty"`
}

// SendParams submits an asynchronous streaming turn to the bridge.
type SendParams struct {
	SessionID string            `json:"sessionId"`
	TurnID    string            `json:"turnId"`
	Prompt    string            `json:"prompt"`
	Model     string            `json:"model,omitempty"`
	Effort    string            `json:"effort,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// SendResult acknowledges a submitted turn.
type SendResult struct {
	TurnID string `json:"turnId"`
}

// ListSessionsRequest filters a session catalog query.
type ListSessionsRequest struct {
	Cursor          string `json:"cursor,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	IncludeArchived bool   `json:"includeArchived,omitempty"`
	WorkDir         string `json:"workDir,omitempty"`
}

// EventHandler receives normalized bridge event notifications.
type EventHandler func(Event)

// Client is a JSON-RPC client for the Claude SDK bridge process.
type Client struct {
	tr *jsonrpc.Transport

	mu       sync.Mutex
	onEvent  EventHandler
	onNotify func(method string, params json.RawMessage)
}

// NewClient creates a bridge client bound to tr.
func NewClient(tr *jsonrpc.Transport) *Client {
	client := &Client{tr: tr}
	tr.SetNotificationHandler(client.handleNotification)
	return client
}

// SetEventHandler installs the event notification handler.
func (c *Client) SetEventHandler(handler EventHandler) {
	c.mu.Lock()
	c.onEvent = handler
	c.mu.Unlock()
}

// SetRawNotificationHandler installs a fallback handler for unknown methods.
func (c *Client) SetRawNotificationHandler(handler func(method string, params json.RawMessage)) {
	c.mu.Lock()
	c.onNotify = handler
	c.mu.Unlock()
}

func (c *Client) handleNotification(method string, params json.RawMessage) {
	if !strings.HasPrefix(method, "event/") {
		c.mu.Lock()
		fallback := c.onNotify
		c.mu.Unlock()
		if fallback != nil {
			fallback(method, params)
		}
		return
	}
	var event Event
	if len(params) > 0 {
		if err := json.Unmarshal(params, &event); err != nil {
			return
		}
	}
	event.Type = strings.TrimPrefix(method, "event/")
	c.mu.Lock()
	handler := c.onEvent
	c.mu.Unlock()
	if handler != nil {
		handler(event)
	}
}

// Initialize performs the bridge handshake and loads the SDK module.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	params := map[string]any{
		"clientInfo": map[string]string{"name": "tabagent-core", "version": "0.1.0"},
	}
	var result InitializeResult
	if err := c.tr.Call(ctx, "initialize", params, &result); err != nil {
		return InitializeResult{}, err
	}
	return result, nil
}

// CreateSession creates a new bridge session.
func (c *Client) CreateSession(ctx context.Context, workDir, model string, options map[string]any) (Session, error) {
	params := map[string]any{"workDir": workDir, "model": model}
	if len(options) > 0 {
		params["options"] = options
	}
	var result Session
	if err := c.tr.Call(ctx, "create_session", params, &result); err != nil {
		return Session{}, err
	}
	return result, nil
}

// ResumeSession resumes or attaches to an existing bridge session.
func (c *Client) ResumeSession(ctx context.Context, sessionID, workDir string) (Session, error) {
	params := map[string]any{"sessionId": sessionID, "workDir": workDir}
	var result Session
	if err := c.tr.Call(ctx, "resume_session", params, &result); err != nil {
		return Session{}, err
	}
	return result, nil
}

// Send submits a turn and returns its acknowledgement.
func (c *Client) Send(ctx context.Context, params SendParams) (SendResult, error) {
	var result SendResult
	if err := c.tr.Call(ctx, "send", params, &result); err != nil {
		return SendResult{}, err
	}
	return result, nil
}

// Cancel aborts an active turn.
func (c *Client) Cancel(ctx context.Context, sessionID, turnID string) error {
	return c.tr.Call(ctx, "cancel", map[string]any{"sessionId": sessionID, "turnId": turnID}, nil)
}

// PermissionDecision resolves a pending approval request.
func (c *Client) PermissionDecision(ctx context.Context, requestID, decision string) error {
	return c.tr.Call(ctx, "permission_decision", map[string]any{"requestId": requestID, "decision": decision}, nil)
}

// QuestionAnswer resolves a pending question request.
func (c *Client) QuestionAnswer(ctx context.Context, requestID string, answers map[string][]string) error {
	return c.tr.Call(ctx, "question_answer", map[string]any{"requestId": requestID, "answers": answers}, nil)
}

// ListSessions returns a page of persisted sessions.
func (c *Client) ListSessions(ctx context.Context, req ListSessionsRequest) (SessionPage, error) {
	var page SessionPage
	if err := c.tr.Call(ctx, "list_sessions", req, &page); err != nil {
		return SessionPage{}, err
	}
	return page, nil
}

// ReadHistory returns a page of persisted turns.
func (c *Client) ReadHistory(ctx context.Context, sessionID, cursor string, limit int) (HistoryPage, error) {
	params := map[string]any{"sessionId": sessionID}
	if cursor != "" {
		params["cursor"] = cursor
	}
	if limit > 0 {
		params["limit"] = limit
	}
	var page HistoryPage
	if err := c.tr.Call(ctx, "read_history", params, &page); err != nil {
		return HistoryPage{}, err
	}
	return page, nil
}

// ListModels returns models exposed by the SDK bridge.
func (c *Client) ListModels(ctx context.Context) ([]ModelInfo, error) {
	var result struct {
		Models []ModelInfo `json:"models"`
	}
	if err := c.tr.Call(ctx, "list_models", map[string]any{}, &result); err != nil {
		return nil, err
	}
	return result.Models, nil
}

// ReadSettings reads settings for a scope.
func (c *Client) ReadSettings(ctx context.Context, scope string) (Settings, error) {
	var settings Settings
	if err := c.tr.Call(ctx, "read_settings", map[string]any{"scope": scope}, &settings); err != nil {
		return Settings{}, err
	}
	return settings, nil
}

// UpdateSettings updates settings for a scope.
func (c *Client) UpdateSettings(ctx context.Context, scope string, values map[string]any) (Settings, error) {
	params := map[string]any{"scope": scope, "values": values}
	var settings Settings
	if err := c.tr.Call(ctx, "update_settings", params, &settings); err != nil {
		return Settings{}, err
	}
	return settings, nil
}

// Close asks the bridge to shut down gracefully.
func (c *Client) Close(ctx context.Context) error {
	return c.tr.Call(ctx, "close", map[string]any{}, nil)
}

// IsSessionNotFound reports whether err is a bridge session-not-found error.
func IsSessionNotFound(err error) bool {
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	if rpcErr.Code == ErrorCodeSessionNotFound {
		return true
	}
	return strings.Contains(strings.ToLower(rpcErr.Message), "session not found")
}
