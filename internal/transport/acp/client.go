// Package acp implements a reusable, driver-neutral Agent Client Protocol
// client over the NDJSON JSON-RPC transport.
package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

const (
	clientName      = "tabagent-core"
	clientVersion   = "0.1.0"
	protocolVersion = 1
)

const (
	MethodInitialize          = "initialize"
	MethodSessionNew          = "session/new"
	MethodSessionLoad         = "session/load"
	MethodSessionList         = "session/list"
	MethodSessionPrompt       = "session/prompt"
	MethodSessionCancel       = "session/cancel"
	MethodSessionSetConfig    = "session/set_config_option"
	MethodSessionSetMode      = "session/set_mode"
	MethodSessionSetModel     = "session/set_model"
	MethodSessionUpdate       = "session/update"
	MethodSessionUpdateExt    = "_x.ai/session/update"
	MethodSessionUpdatesChunk = "_x.ai/session/updates/chunk"
	MethodRequestPermission   = "session/request_permission"
	MethodSkillsList          = "_x.ai/skills/list"
	MethodConfigUpdate        = "_x.ai/config/update"
	MethodSessionUpdates      = "_x.ai/session/updates"
)

// Error codes used by the ACP layer.
const (
	CodeInvalidParams        = -32602
	CodeMethodNotFound       = -32601
	CodeSessionNotFound      = -32001
	CodeResourceNotFound     = -32002
	CodeAuthenticationFailed = -32000
)

// ClientOptions configures the ACP client.
type ClientOptions struct {
	Driver string
}

// ClientInfo identifies this SDK to the agent runtime.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ModelDescriptor is the wire model metadata exposed by ACP runtimes.
type ModelDescriptor struct {
	ID            string            `json:"id"`
	ModelID       string            `json:"modelId,omitempty"`
	Name          string            `json:"name,omitempty"`
	Provider      string            `json:"provider,omitempty"`
	Description   string            `json:"description,omitempty"`
	Default       bool              `json:"default,omitempty"`
	Reasoning     bool              `json:"reasoning,omitempty"`
	ContextWindow int               `json:"contextWindow,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	Meta          struct {
		TotalContextTokens      int  `json:"totalContextTokens,omitempty"`
		SupportsReasoningEffort bool `json:"supportsReasoningEffort,omitempty"`
	} `json:"_meta,omitempty"`
}

func (m *ModelDescriptor) normalize() {
	if m.ID == "" {
		m.ID = m.ModelID
	}
	if m.ModelID == "" {
		m.ModelID = m.ID
	}
	if m.Name == "" {
		m.Name = m.ID
	}
	if m.ContextWindow == 0 && m.Meta.TotalContextTokens > 0 {
		m.ContextWindow = m.Meta.TotalContextTokens
	}
	if m.Meta.SupportsReasoningEffort {
		m.Reasoning = true
	}
}

// SkillDescriptor is the wire skill metadata exposed by ACP extensions.
type SkillDescriptor struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
	Enabled     bool   `json:"enabled,omitempty"`
}

// InitializeResult is returned by the initialize handshake.
type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentInfo         ClientInfo        `json:"agentInfo"`
	AgentCapabilities map[string]any    `json:"agentCapabilities,omitempty"`
	Models            []ModelDescriptor `json:"-"`
	CurrentModelID    string            `json:"-"`
}

// UnmarshalJSON accepts both top-level model lists and runtime-specific
// _meta.modelState catalogs.
func (r *InitializeResult) UnmarshalJSON(data []byte) error {
	var raw struct {
		ProtocolVersion   int             `json:"protocolVersion"`
		AgentInfo         ClientInfo      `json:"agentInfo"`
		AgentCapabilities map[string]any  `json:"agentCapabilities,omitempty"`
		Models            json.RawMessage `json:"models,omitempty"`
		CurrentModelID    string          `json:"currentModelId,omitempty"`
		Meta              struct {
			ModelState struct {
				CurrentModelID  string          `json:"currentModelId,omitempty"`
				AvailableModels json.RawMessage `json:"availableModels,omitempty"`
			} `json:"modelState,omitempty"`
		} `json:"_meta,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	r.ProtocolVersion = raw.ProtocolVersion
	r.AgentInfo = raw.AgentInfo
	r.AgentCapabilities = raw.AgentCapabilities
	models, current, err := decodeModelCatalog(raw.Models)
	if err != nil {
		return err
	}
	if len(models) == 0 && len(raw.Meta.ModelState.AvailableModels) > 0 {
		models, _, err = decodeModelCatalog(raw.Meta.ModelState.AvailableModels)
		if err != nil {
			return err
		}
	}
	if current == "" {
		current = firstNonEmpty(raw.CurrentModelID, raw.Meta.ModelState.CurrentModelID)
	}
	r.Models = models
	r.CurrentModelID = current
	return nil
}

func decodeModelCatalog(raw json.RawMessage) ([]ModelDescriptor, string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, "", nil
	}
	var list []ModelDescriptor
	if err := json.Unmarshal(raw, &list); err == nil {
		for i := range list {
			list[i].normalize()
		}
		return list, "", nil
	}
	var object struct {
		CurrentModelID  string            `json:"currentModelId,omitempty"`
		AvailableModels []ModelDescriptor `json:"availableModels,omitempty"`
		Models          []ModelDescriptor `json:"models,omitempty"`
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, "", err
	}
	list = object.AvailableModels
	if len(list) == 0 {
		list = object.Models
	}
	for i := range list {
		list[i].normalize()
	}
	return list, object.CurrentModelID, nil
}

// ConfigOption is one native ACP session configuration option.
type ConfigOption struct {
	ID           string `json:"id"`
	Category     string `json:"category,omitempty"`
	CurrentValue string `json:"currentValue,omitempty"`
}

// SessionResult describes a created or loaded ACP session.
type SessionResult struct {
	SessionID      string            `json:"sessionId"`
	Cwd            string            `json:"cwd,omitempty"`
	Title          string            `json:"title,omitempty"`
	Models         []ModelDescriptor `json:"-"`
	CurrentModelID string            `json:"-"`
	ConfigOptions  []ConfigOption    `json:"configOptions,omitempty"`
	Turns          []HistoryTurn     `json:"turns,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// UnmarshalJSON decodes both flat model arrays and object catalogs.
func (s *SessionResult) UnmarshalJSON(data []byte) error {
	var raw struct {
		SessionID      string            `json:"sessionId"`
		Cwd            string            `json:"cwd,omitempty"`
		Title          string            `json:"title,omitempty"`
		Models         json.RawMessage   `json:"models,omitempty"`
		CurrentModelID string            `json:"currentModelId,omitempty"`
		ConfigOptions  []ConfigOption    `json:"configOptions,omitempty"`
		Turns          []HistoryTurn     `json:"turns,omitempty"`
		Metadata       map[string]string `json:"metadata,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	models, current, err := decodeModelCatalog(raw.Models)
	if err != nil {
		return err
	}
	s.SessionID = raw.SessionID
	s.Cwd = raw.Cwd
	s.Title = raw.Title
	s.Models = models
	s.CurrentModelID = firstNonEmpty(current, raw.CurrentModelID)
	s.ConfigOptions = raw.ConfigOptions
	s.Turns = raw.Turns
	s.Metadata = raw.Metadata
	return nil
}

// SessionListItem is one entry in a session/list page.
type SessionListItem struct {
	SessionID string            `json:"sessionId"`
	Cwd       string            `json:"cwd,omitempty"`
	Title     string            `json:"title,omitempty"`
	UpdatedAt string            `json:"updatedAt,omitempty"`
	Archived  bool              `json:"archived,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// ListSessionsResult is a cursor-paginated session listing.
type ListSessionsResult struct {
	Sessions   []SessionListItem `json:"sessions"`
	NextCursor string            `json:"nextCursor,omitempty"`
}

// ContentBlock is a single prompt content block.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// PromptResult is returned when a session prompt finishes.
type PromptResult struct {
	StopReason string      `json:"stopReason"`
	Error      string      `json:"error,omitempty"`
	Usage      *TokenUsage `json:"usage,omitempty"`
}

// TokenUsage mirrors ACP token accounting fields.
type TokenUsage struct {
	InputTokens  int64 `json:"inputTokens,omitempty"`
	OutputTokens int64 `json:"outputTokens,omitempty"`
}

// PlanEntry is one entry in an ACP plan update.
type PlanEntry struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// Update is a normalized session/update notification.
type Update struct {
	SessionID  string
	Kind       string
	Text       string
	ToolCallID string
	ToolName   string
	Status     string
	Plan       []PlanEntry
	// ToolIndex is the optional zero-based tool slot from a delta chunk.
	// HasToolIndex distinguishes a real zero from an omitted index.
	ToolIndex    int
	HasToolIndex bool
	// Synthetic reports runtime-marked synthetic user chunks. It lets drivers
	// filter runtime-injected reminders during cold session replay.
	Synthetic bool
	// Raw preserves the original update payload for driver-specific decoding.
	Raw json.RawMessage
}

// ToolCallRef identifies a tool call in a permission request.
type ToolCallRef struct {
	ToolCallID string `json:"toolCallId"`
	Title      string `json:"title,omitempty"`
	Kind       string `json:"kind,omitempty"`
}

// PermissionOption is one offered permission choice.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// PermissionRequest is a normalized session/request_permission request.
type PermissionRequest struct {
	ID         string
	RawID      json.RawMessage
	SessionID  string
	ToolCallID string
	ToolName   string
	Kind       string
	Command    string
	Options    []PermissionOption
}

// Decisions returns the core approval decisions offered by this request.
func (p PermissionRequest) Decisions() []core.ApprovalDecision {
	seen := make(map[core.ApprovalDecision]bool)
	var decisions []core.ApprovalDecision
	for _, option := range p.Options {
		decision, ok := ApprovalDecisionForKind(option.Kind)
		if !ok || seen[decision] {
			continue
		}
		seen[decision] = true
		decisions = append(decisions, decision)
	}
	return decisions
}

// ApprovalDecisionForKind maps an ACP option kind to a core decision.
func ApprovalDecisionForKind(kind string) (core.ApprovalDecision, bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "allow_once":
		return core.ApprovalAllow, true
	case "reject_once":
		return core.ApprovalDeny, true
	case "allow_always":
		return core.ApprovalAlways, true
	default:
		return "", false
	}
}

func optionKindForDecision(decision core.ApprovalDecision) string {
	switch decision {
	case core.ApprovalAllow:
		return "allow_once"
	case core.ApprovalDeny:
		return "reject_once"
	case core.ApprovalAlways:
		return "allow_always"
	default:
		return ""
	}
}

// HistoryItem is a persisted work item in an ACP history turn.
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

// HistoryTurn is a persisted ACP turn.
type HistoryTurn struct {
	ID          string        `json:"id"`
	SessionID   string        `json:"sessionId,omitempty"`
	Prompt      string        `json:"prompt,omitempty"`
	Status      string        `json:"status,omitempty"`
	StartedAt   string        `json:"startedAt,omitempty"`
	CompletedAt string        `json:"completedAt,omitempty"`
	Items       []HistoryItem `json:"items,omitempty"`
	Usage       *TokenUsage   `json:"usage,omitempty"`
	Error       string        `json:"error,omitempty"`
}

// HistoryPage is a cursor-paginated history response.
type HistoryPage struct {
	Turns      []HistoryTurn `json:"turns"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type pendingPermission struct {
	rawID     json.RawMessage
	sessionID string
	options   []PermissionOption
}

// Client is a reusable ACP protocol client.
type Client struct {
	tr     *jsonrpc.Transport
	driver string

	mu                 sync.Mutex
	updateHandler      func(Update)
	permissionHandler  func(PermissionRequest)
	pendingPermissions map[string]*pendingPermission
	historySink        *historyChunkSink
}

// NewClient creates an ACP client and wires its inbound handlers.
func NewClient(tr *jsonrpc.Transport, opts ClientOptions) *Client {
	driver := opts.Driver
	if driver == "" {
		driver = "acp"
	}
	client := &Client{
		tr:                 tr,
		driver:             driver,
		pendingPermissions: make(map[string]*pendingPermission),
	}
	tr.SetNotificationHandler(client.handleNotification)
	tr.SetRequestHandler(client.handleRequest)
	return client
}

// SetUpdateHandler installs the session/update callback.
func (c *Client) SetUpdateHandler(handler func(Update)) {
	c.mu.Lock()
	c.updateHandler = handler
	c.mu.Unlock()
}

// SetPermissionHandler installs the permission request callback.
func (c *Client) SetPermissionHandler(handler func(PermissionRequest)) {
	c.mu.Lock()
	c.permissionHandler = handler
	c.mu.Unlock()
}

// ClearPendingPermissions answers pending permission requests for sessionID
// with a cancelled outcome so runtime requests never stay stuck. An empty
// sessionID clears every pending permission request.
func (c *Client) ClearPendingPermissions(sessionID string) {
	c.mu.Lock()
	rawIDs := make([]json.RawMessage, 0)
	for requestID, pending := range c.pendingPermissions {
		if sessionID != "" && pending.sessionID != sessionID {
			continue
		}
		rawIDs = append(rawIDs, pending.rawID)
		delete(c.pendingPermissions, requestID)
	}
	c.mu.Unlock()
	for _, rawID := range rawIDs {
		_ = c.tr.Respond(rawID, map[string]any{
			"outcome": map[string]string{"outcome": "cancelled"},
		})
	}
}

// ClearAllPendingPermissions answers every pending permission request with a
// cancelled outcome.
func (c *Client) ClearAllPendingPermissions() {
	c.ClearPendingPermissions("")
}

func (c *Client) handleNotification(method string, params json.RawMessage) {
	if method == MethodSessionUpdatesChunk {
		c.acceptHistoryChunk(params)
		return
	}
	if method != MethodSessionUpdate {
		return
	}
	var envelope struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if err := json.Unmarshal(params, &envelope); err != nil {
		return
	}
	update := parseUpdate(envelope.SessionID, envelope.Update)
	c.mu.Lock()
	handler := c.updateHandler
	c.mu.Unlock()
	if handler != nil {
		handler(update)
	}
}

type sessionUpdatePayload struct {
	SessionUpdate       string          `json:"sessionUpdate"`
	Content             json.RawMessage `json:"content"`
	Text                string          `json:"text"`
	Delta               string          `json:"delta"`
	ArgumentsDelta      string          `json:"argumentsDelta"`
	ArgumentsDeltaSnake string          `json:"arguments_delta"`
	ToolCallID          string          `json:"toolCallId"`
	ToolCallIDSnake     string          `json:"tool_call_id"`
	ToolIndex           json.RawMessage `json:"toolIndex"`
	ToolIndexSnake      json.RawMessage `json:"tool_index"`
	Title               string          `json:"title"`
	Name                string          `json:"name"`
	Kind                string          `json:"kind"`
	Status              string          `json:"status"`
	Entries             []PlanEntry     `json:"entries"`
	Synthetic           bool            `json:"synthetic"`
	Meta                struct {
		Synthetic bool `json:"synthetic"`
		OpenCode  struct {
			Synthetic bool `json:"synthetic"`
		} `json:"opencode"`
	} `json:"_meta"`
}

func parseUpdate(sessionID string, raw json.RawMessage) Update {
	var payload sessionUpdatePayload
	_ = json.Unmarshal(raw, &payload)
	toolIndex, hasToolIndex := resolveToolIndex(payload.ToolIndex, payload.ToolIndexSnake)
	update := Update{
		SessionID:    sessionID,
		Kind:         payload.SessionUpdate,
		Text:         payload.fallbackText(),
		ToolCallID:   firstNonEmpty(payload.ToolCallID, payload.ToolCallIDSnake),
		ToolName:     firstNonEmpty(payload.Name, payload.Title),
		Status:       payload.Status,
		Plan:         payload.Entries,
		ToolIndex:    toolIndex,
		HasToolIndex: hasToolIndex,
		Synthetic:    payload.synthetic(),
		Raw:          append(json.RawMessage(nil), raw...),
	}
	if text := extractContentBlockText(payload.Content); text != "" {
		update.Text = text
	}
	if update.ToolName == "" && payload.Kind != "" {
		update.ToolName = payload.Kind
	}
	return update
}

func (p sessionUpdatePayload) fallbackText() string {
	return firstNonEmpty(p.Delta, p.Text, p.ArgumentsDeltaSnake, p.ArgumentsDelta)
}

func (p sessionUpdatePayload) synthetic() bool {
	return p.Synthetic || p.Meta.Synthetic || p.Meta.OpenCode.Synthetic
}

// resolveToolIndex accepts a non-negative integer from the camelCase field,
// then the snake_case field. Floats, negatives, and other JSON types are ignored.
func resolveToolIndex(camel, snake json.RawMessage) (int, bool) {
	if index, ok := nonNegativeInt(camel); ok {
		return index, true
	}
	return nonNegativeInt(snake)
}

const maxIntValue = int(^uint(0) >> 1)

func nonNegativeInt(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var number json.Number
	if err := decoder.Decode(&number); err != nil {
		return 0, false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return 0, false
	}
	value, err := number.Int64()
	if err != nil || value < 0 || value > int64(maxIntValue) {
		return 0, false
	}
	return int(value), true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func (c *Client) handleRequest(req jsonrpc.Request) {
	if req.Method != MethodRequestPermission {
		_ = c.tr.RespondError(req.ID, CodeMethodNotFound, "method not found")
		return
	}
	var params struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string `json:"toolCallId"`
			Title      string `json:"title"`
			Kind       string `json:"kind"`
		} `json:"toolCall"`
		Command string             `json:"command"`
		Options []PermissionOption `json:"options"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		_ = c.tr.RespondError(req.ID, CodeInvalidParams, "invalid permission params")
		return
	}
	requestID := req.IDString()
	permission := PermissionRequest{
		ID:         requestID,
		RawID:      req.ID,
		SessionID:  params.SessionID,
		ToolCallID: params.ToolCall.ToolCallID,
		ToolName:   params.ToolCall.Title,
		Kind:       params.ToolCall.Kind,
		Command:    params.Command,
		Options:    params.Options,
	}
	c.mu.Lock()
	c.pendingPermissions[requestID] = &pendingPermission{rawID: req.ID, sessionID: params.SessionID, options: params.Options}
	handler := c.permissionHandler
	c.mu.Unlock()
	if handler == nil {
		_ = c.tr.RespondError(req.ID, CodeMethodNotFound, "permission handler not configured")
		return
	}
	handler(permission)
}

// ResolvePermission replies to a pending permission request strictly using the
// offered option kinds. Unsupported decisions never downgrade to another kind.
func (c *Client) ResolvePermission(requestID string, decision core.ApprovalDecision) error {
	kind := optionKindForDecision(decision)
	if kind == "" {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, c.driver, "AnswerApproval")
	}
	c.mu.Lock()
	pending, ok := c.pendingPermissions[requestID]
	c.mu.Unlock()
	if !ok {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, c.driver, "AnswerApproval")
	}
	option, found := findOption(pending.options, kind)
	if !found {
		return core.Unsupported(c.driver, "AnswerApproval")
	}
	result := map[string]any{
		"outcome": map[string]any{
			"optionId": option.OptionID,
			"kind":     option.Kind,
		},
	}
	if err := c.tr.Respond(pending.rawID, result); err != nil {
		return core.WrapError(err, core.KindUnavailable, c.driver, "AnswerApproval")
	}
	c.mu.Lock()
	delete(c.pendingPermissions, requestID)
	c.mu.Unlock()
	return nil
}

func findOption(options []PermissionOption, kind string) (PermissionOption, bool) {
	for _, option := range options {
		if strings.EqualFold(option.Kind, kind) {
			return option, true
		}
	}
	return PermissionOption{}, false
}

// Initialize performs the ACP initialize handshake.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	params := map[string]any{
		"protocolVersion": protocolVersion,
		"clientCapabilities": map[string]any{
			"fs": map[string]bool{"readTextFile": false, "writeTextFile": false},
		},
		"clientInfo": ClientInfo{Name: clientName, Version: clientVersion},
	}
	var result InitializeResult
	if err := c.tr.Call(ctx, MethodInitialize, params, &result); err != nil {
		return InitializeResult{}, err
	}
	return result, nil
}

// NewSession creates a new ACP session.
func (c *Client) NewSession(ctx context.Context, workDir string) (SessionResult, error) {
	return c.NewSessionWithOptions(ctx, workDir, nil)
}

// NewSessionWithOptions creates a new ACP session merged with extra options
// such as model, effort, fast, or context parameters.
func (c *Client) NewSessionWithOptions(ctx context.Context, workDir string, options map[string]any) (SessionResult, error) {
	params := map[string]any{"cwd": workDir, "mcpServers": []any{}}
	mergeOptions(params, options)
	var result SessionResult
	if err := c.tr.Call(ctx, MethodSessionNew, params, &result); err != nil {
		return SessionResult{}, err
	}
	return result, nil
}

func mergeOptions(params, options map[string]any) {
	for key, value := range options {
		if value == nil {
			continue
		}
		params[key] = value
	}
}

// LoadSession loads an existing ACP session.
func (c *Client) LoadSession(ctx context.Context, sessionID, workDir string) (SessionResult, error) {
	params := map[string]any{"sessionId": sessionID, "cwd": workDir, "mcpServers": []any{}}
	var result SessionResult
	if err := c.tr.Call(ctx, MethodSessionLoad, params, &result); err != nil {
		return SessionResult{}, err
	}
	if result.SessionID == "" {
		result.SessionID = sessionID
	}
	return result, nil
}

// ListSessions returns a cursor-paginated session catalog page.
func (c *Client) ListSessions(ctx context.Context, cursor string, limit int) (ListSessionsResult, error) {
	params := map[string]any{}
	if cursor != "" {
		params["cursor"] = cursor
	}
	if limit > 0 {
		params["limit"] = limit
	}
	var result ListSessionsResult
	if err := c.tr.Call(ctx, MethodSessionList, params, &result); err != nil {
		return ListSessionsResult{}, err
	}
	return result, nil
}

// Prompt sends a text prompt and waits for the turn to finish. Streaming
// updates are delivered through the update handler during the call.
func (c *Client) Prompt(ctx context.Context, sessionID, prompt string) (PromptResult, error) {
	return c.PromptWithOptions(ctx, sessionID, prompt, nil, nil)
}

// PromptWithSent is like Prompt but invokes onSent after the prompt frame is
// written to the transport.
func (c *Client) PromptWithSent(ctx context.Context, sessionID, prompt string, onSent func()) (PromptResult, error) {
	return c.PromptWithOptions(ctx, sessionID, prompt, nil, onSent)
}

// PromptWithOptions sends a text prompt with extra per-turn options such as
// model, effort, fast, or context parameters.
func (c *Client) PromptWithOptions(ctx context.Context, sessionID, prompt string, options map[string]any, onSent func()) (PromptResult, error) {
	params := map[string]any{
		"sessionId": sessionID,
		"prompt":    []ContentBlock{{Type: "text", Text: prompt}},
	}
	mergeOptions(params, options)
	var result PromptResult
	if err := c.tr.CallWithSent(ctx, MethodSessionPrompt, params, &result, onSent); err != nil {
		return PromptResult{}, err
	}
	return result, nil
}

// Cancel notifies the runtime to cancel the active prompt for sessionID.
func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	return c.tr.Notify(ctx, MethodSessionCancel, map[string]any{"sessionId": sessionID})
}

// SetConfigOption updates one native session configuration option and returns
// any configuration options echoed by the runtime.
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID, value string) ([]ConfigOption, error) {
	params := map[string]any{"sessionId": sessionID, "configId": configID, "value": value}
	var result struct {
		ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
	}
	if err := c.tr.Call(ctx, MethodSessionSetConfig, params, &result); err != nil {
		return nil, err
	}
	return result.ConfigOptions, nil
}

// SetMode switches the native session permission mode.
func (c *Client) SetMode(ctx context.Context, sessionID, modeID string) error {
	return c.tr.Call(ctx, MethodSessionSetMode, map[string]any{"sessionId": sessionID, "modeId": modeID}, nil)
}

// SetModel selects an explicit native session model via session/set_model.
func (c *Client) SetModel(ctx context.Context, sessionID, modelID string) error {
	return c.tr.Call(ctx, MethodSessionSetModel, map[string]any{"sessionId": sessionID, "modelId": modelID}, nil)
}

// Call invokes an extension JSON-RPC method and decodes the response into out.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	return c.tr.Call(ctx, method, params, out)
}

// ListSkills queries ACP runtime skills through the xAI extension namespace.
func (c *Client) ListSkills(ctx context.Context) ([]SkillDescriptor, error) {
	var result struct {
		Skills []SkillDescriptor `json:"skills"`
	}
	if err := c.tr.Call(ctx, MethodSkillsList, map[string]any{}, &result); err != nil {
		return nil, err
	}
	return result.Skills, nil
}

// UpdateConfig updates runtime configuration values.
func (c *Client) UpdateConfig(ctx context.Context, scope string, values map[string]any) (map[string]any, error) {
	var result struct {
		Values map[string]any `json:"values"`
	}
	params := map[string]any{"scope": scope, "values": values}
	if err := c.tr.Call(ctx, MethodConfigUpdate, params, &result); err != nil {
		return nil, err
	}
	if result.Values == nil {
		result.Values = values
	}
	return result.Values, nil
}

// SessionUpdates reads persisted update history for a session.
func (c *Client) SessionUpdates(ctx context.Context, sessionID, cursor string, limit int) (HistoryPage, error) {
	params := map[string]any{"sessionId": sessionID}
	if cursor != "" {
		params["cursor"] = cursor
	}
	if limit > 0 {
		params["limit"] = limit
	}
	var page HistoryPage
	if err := c.tr.Call(ctx, MethodSessionUpdates, params, &page); err != nil {
		return HistoryPage{}, err
	}
	return page, nil
}

// IsAuthenticationRequired reports whether err is an ACP authentication-required rejection.
func IsAuthenticationRequired(err error) bool {
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	return rpcErr.Code == CodeAuthenticationFailed &&
		strings.Contains(strings.ToLower(rpcErr.Message), "authentication required")
}

// IsSessionNotFound reports whether err is an ACP session-not-found error.
func IsSessionNotFound(err error) bool {
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	if rpcErr.Code == CodeSessionNotFound {
		return true
	}
	lower := strings.ToLower(rpcErr.Message)
	if rpcErr.Code == CodeResourceNotFound && strings.Contains(lower, "not found") {
		return true
	}
	return strings.Contains(lower, "session not found")
}

// FormatUpdateError formats an update parsing failure for diagnostics.
func FormatUpdateError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("acp: update failed: %w", err)
}

// ParseTimestamp parses an ISO-8601 timestamp, returning zero time on failure.
func ParseTimestamp(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed
	}
	return time.Time{}
}
