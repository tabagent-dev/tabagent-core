// Package codexrpc implements the raw JSON-RPC wire client used by the Codex
// app-server driver.
package codexrpc

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

const (
	MethodInitialize           = "initialize"
	MethodThreadStart          = "thread/start"
	MethodThreadResume         = "thread/resume"
	MethodThreadList           = "thread/list"
	MethodThreadRead           = "thread/read"
	MethodThreadTurnsList      = "thread/turns/list"
	MethodThreadNameSet        = "thread/name/set"
	MethodThreadArchive        = "thread/archive"
	MethodThreadUnarchive      = "thread/unarchive"
	MethodThreadSettingsUpdate = "thread/settings/update"
	MethodTurnStart            = "turn/start"
	MethodTurnInterrupt        = "turn/interrupt"
	MethodModelList            = "model/list"
	MethodSkillsList           = "skills/list"
	MethodConfigRead           = "config/read"

	MethodTurnStarted     = "turn/started"
	MethodTurnCompleted   = "turn/completed"
	MethodTurnPlanUpdated = "turn/plan/updated"
	MethodItemStarted     = "item/started"
	MethodItemCompleted   = "item/completed"
	MethodAgentDelta      = "item/agentMessage/delta"
	MethodReasoningDelta  = "item/reasoning/summaryTextDelta"
	MethodCommandOutput   = "item/commandExecution/outputDelta"
	MethodToolProgress    = "item/mcpToolCall/progress"

	MethodApprovalCommand     = "item/commandExecution/requestApproval"
	MethodApprovalFileChange  = "item/fileChange/requestApproval"
	MethodApprovalPermissions = "item/permissions/requestApproval"
	MethodRequestUserInput    = "item/tool/requestUserInput"
)

// Notification is a normalized server notification.
type Notification struct {
	Method   string
	ThreadID string
	TurnID   string
	ItemID   string
	Delta    string
	Text     string
	Status   string
	Error    string
	Item     *Item
	Plan     []PlanStep
}

// Item is a normalized item payload from item/started or item/completed.
type Item struct {
	ID       string
	Type     string
	Name     string
	Text     string
	Command  string
	Status   string
	Output   string
	Message  string
	Error    string
	ExitCode *int
}

// PlanStep is one Codex plan entry.
type PlanStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// ApprovalRequest is an inbound approval request from the Codex runtime.
type ApprovalRequest struct {
	RequestID          string
	RawID              json.RawMessage
	Method             string
	ThreadID           string
	TurnID             string
	ItemID             string
	Tool               string
	Command            string
	Reason             string
	AvailableDecisions []string
	Details            map[string]string
}

// QuestionOption is one option for a requestUserInput question.
type QuestionOption struct {
	Label       string `json:"label"`
	Value       string `json:"value"`
	Description string `json:"description"`
}

// Question is one question in a requestUserInput request.
type Question struct {
	ID          string           `json:"id"`
	Header      string           `json:"header"`
	Question    string           `json:"question"`
	Multiple    bool             `json:"multiple"`
	Options     []QuestionOption `json:"options"`
	AllowCustom bool             `json:"allowCustom"`
}

// QuestionRequest is an inbound requestUserInput request.
type QuestionRequest struct {
	RequestID string
	RawID     json.RawMessage
	ThreadID  string
	TurnID    string
	ItemID    string
	Questions []Question
}

// SessionRecord is a thread/list entry.
type SessionRecord struct {
	ID        string            `json:"id"`
	Title     string            `json:"title"`
	WorkDir   string            `json:"workDir"`
	Model     string            `json:"model"`
	CreatedAt string            `json:"createdAt"`
	UpdatedAt string            `json:"updatedAt"`
	Archived  bool              `json:"archived"`
	Metadata  map[string]string `json:"metadata"`
}

// ThreadPage is a cursor-paginated thread listing.
type ThreadPage struct {
	Sessions   []SessionRecord `json:"sessions"`
	NextCursor string          `json:"nextCursor"`
}

// HistoryItem is a persisted item inside a history turn.
type HistoryItem struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Role      string         `json:"role"`
	Tool      string         `json:"tool"`
	Text      string         `json:"text"`
	Status    string         `json:"status"`
	Timestamp string         `json:"timestamp"`
	Data      map[string]any `json:"data"`
}

// HistoryTurn is a persisted turn from thread/turns/list or thread/read.
type HistoryTurn struct {
	ID          string        `json:"id"`
	SessionID   string        `json:"sessionId"`
	Prompt      string        `json:"prompt"`
	Status      string        `json:"status"`
	StartedAt   string        `json:"startedAt"`
	CompletedAt string        `json:"completedAt"`
	Items       []HistoryItem `json:"items"`
	Error       string        `json:"error"`
}

// HistoryPage is a cursor-paginated history response.
type HistoryPage struct {
	Turns      []HistoryTurn `json:"turns"`
	NextCursor string        `json:"nextCursor"`
}

// ModelRecord is a model/list entry, supporting both legacy flat fields and
// the current app-server data array fields.
type ModelRecord struct {
	ID                        string                 `json:"id"`
	Model                     string                 `json:"model"`
	Name                      string                 `json:"name"`
	DisplayName               string                 `json:"displayName"`
	Provider                  string                 `json:"provider"`
	Description               string                 `json:"description"`
	Default                   bool                   `json:"default"`
	IsDefault                 bool                   `json:"isDefault"`
	Reasoning                 bool                   `json:"reasoning"`
	ContextWindow             int                    `json:"contextWindow"`
	SupportedReasoningEfforts []ReasoningEffortEntry `json:"supportedReasoningEfforts"`
	Metadata                  map[string]string      `json:"metadata"`
}

// ReasoningEffortEntry describes one supported reasoning effort value.
type ReasoningEffortEntry struct {
	ReasoningEffort string `json:"reasoningEffort"`
	Description     string `json:"description"`
}

// SkillRecord is a skills/list entry.
type SkillRecord struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Enabled     bool   `json:"enabled"`
}

// Client is the low-level Codex app-server wire client.
type Client struct {
	tr *jsonrpc.Transport

	mu               sync.Mutex
	notificationFunc func(Notification)
	approvalFunc     func(ApprovalRequest)
	questionFunc     func(QuestionRequest)
}

// NewClient creates a Codex wire client over tr.
func NewClient(tr *jsonrpc.Transport) *Client {
	client := &Client{tr: tr}
	tr.SetNotificationHandler(client.handleNotification)
	tr.SetRequestHandler(client.handleRequest)
	return client
}

// SetNotificationHandler installs the notification callback.
func (c *Client) SetNotificationHandler(handler func(Notification)) {
	c.mu.Lock()
	c.notificationFunc = handler
	c.mu.Unlock()
}

// SetApprovalHandler installs the approval request callback.
func (c *Client) SetApprovalHandler(handler func(ApprovalRequest)) {
	c.mu.Lock()
	c.approvalFunc = handler
	c.mu.Unlock()
}

// SetQuestionHandler installs the question request callback.
func (c *Client) SetQuestionHandler(handler func(QuestionRequest)) {
	c.mu.Lock()
	c.questionFunc = handler
	c.mu.Unlock()
}

// Respond replies to an inbound server request.
func (c *Client) Respond(rawID json.RawMessage, result any) error {
	return c.tr.Respond(rawID, result)
}

func (c *Client) handleNotification(method string, params json.RawMessage) {
	notification := parseNotification(method, params)
	c.mu.Lock()
	handler := c.notificationFunc
	c.mu.Unlock()
	if handler != nil {
		handler(notification)
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func parseNotification(method string, params json.RawMessage) Notification {
	var payload struct {
		ThreadID  string          `json:"threadId"`
		SessionID string          `json:"sessionId"`
		TurnID    string          `json:"turnId"`
		ItemID    string          `json:"itemId"`
		Delta     string          `json:"delta"`
		Text      string          `json:"text"`
		Message   string          `json:"message"`
		Progress  string          `json:"progress"`
		Status    string          `json:"status"`
		Error     string          `json:"error"`
		Item      json.RawMessage `json:"item"`
		Turn      json.RawMessage `json:"turn"`
		Plan      json.RawMessage `json:"plan"`
		Steps     json.RawMessage `json:"steps"`
	}
	_ = json.Unmarshal(params, &payload)
	notification := Notification{
		Method:   method,
		ThreadID: firstNonEmpty(payload.ThreadID, payload.SessionID),
		TurnID:   payload.TurnID,
		ItemID:   payload.ItemID,
		Delta:    firstNonEmpty(payload.Delta, payload.Text, payload.Message, payload.Progress),
		Text:     firstNonEmpty(payload.Text, payload.Message),
		Status:   payload.Status,
		Error:    payload.Error,
	}
	if len(payload.Turn) > 0 {
		var rawTurn struct {
			ID     string          `json:"id"`
			Status string          `json:"status"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(payload.Turn, &rawTurn); err == nil {
			notification.TurnID = firstNonEmpty(notification.TurnID, rawTurn.ID)
			notification.Status = firstNonEmpty(notification.Status, rawTurn.Status)
			notification.Error = firstNonEmpty(notification.Error, rawErrorMessage(rawTurn.Error))
		}
	}
	if len(payload.Item) > 0 {
		var rawItem struct {
			ID       string `json:"id"`
			Type     string `json:"type"`
			Name     string `json:"name"`
			Text     string `json:"text"`
			Command  string `json:"command"`
			Status   string `json:"status"`
			Output   string `json:"output"`
			Message  string `json:"message"`
			Error    string `json:"error"`
			ExitCode *int   `json:"exitCode"`
		}
		if err := json.Unmarshal(payload.Item, &rawItem); err == nil {
			notification.Item = &Item{
				ID:       rawItem.ID,
				Type:     rawItem.Type,
				Name:     rawItem.Name,
				Text:     rawItem.Text,
				Command:  rawItem.Command,
				Status:   rawItem.Status,
				Output:   rawItem.Output,
				Message:  rawItem.Message,
				Error:    rawItem.Error,
				ExitCode: rawItem.ExitCode,
			}
			if notification.ItemID == "" {
				notification.ItemID = rawItem.ID
			}
		}
	}
	planRaw := payload.Plan
	if len(planRaw) == 0 {
		planRaw = payload.Steps
	}
	if len(planRaw) > 0 {
		var rawSteps []struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Content string `json:"content"`
			Status  string `json:"status"`
		}
		if err := json.Unmarshal(planRaw, &rawSteps); err == nil {
			for _, rawStep := range rawSteps {
				notification.Plan = append(notification.Plan, PlanStep{
					ID:     rawStep.ID,
					Title:  firstNonEmpty(rawStep.Title, rawStep.Content),
					Status: rawStep.Status,
				})
			}
		}
	}
	return notification
}

func (c *Client) handleRequest(req jsonrpc.Request) {
	switch req.Method {
	case MethodApprovalCommand, MethodApprovalFileChange, MethodApprovalPermissions:
		c.handleApprovalRequest(req)
	case MethodRequestUserInput:
		c.handleQuestionRequest(req)
	default:
		_ = c.tr.RespondError(req.ID, -32601, "method not found")
	}
}

func (c *Client) handleApprovalRequest(req jsonrpc.Request) {
	var params struct {
		ThreadID           string   `json:"threadId"`
		SessionID          string   `json:"sessionId"`
		TurnID             string   `json:"turnId"`
		ItemID             string   `json:"itemId"`
		Command            string   `json:"command"`
		Path               string   `json:"path"`
		Reason             string   `json:"reason"`
		AvailableDecisions []string `json:"availableDecisions"`
		Options            []struct {
			Decision string `json:"decision"`
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		_ = c.tr.RespondError(req.ID, -32602, "invalid approval params")
		return
	}
	decisions := append([]string(nil), params.AvailableDecisions...)
	if len(decisions) == 0 {
		for _, option := range params.Options {
			decision := firstNonEmpty(option.Decision, option.OptionID, option.Kind)
			if decision != "" {
				decisions = append(decisions, decision)
			}
		}
	}
	if len(decisions) == 0 {
		decisions = []string{"accept", "decline"}
	}
	tool := "commandExecution"
	switch req.Method {
	case MethodApprovalFileChange:
		tool = "fileChange"
	case MethodApprovalPermissions:
		tool = "permissions"
	}
	details := map[string]string{}
	if params.Path != "" {
		details["path"] = params.Path
	}
	request := ApprovalRequest{
		RequestID:          req.IDString(),
		RawID:              req.ID,
		Method:             req.Method,
		ThreadID:           firstNonEmpty(params.ThreadID, params.SessionID),
		TurnID:             params.TurnID,
		ItemID:             params.ItemID,
		Tool:               tool,
		Command:            params.Command,
		Reason:             params.Reason,
		AvailableDecisions: decisions,
		Details:            details,
	}
	c.mu.Lock()
	handler := c.approvalFunc
	c.mu.Unlock()
	if handler == nil {
		_ = c.tr.RespondError(req.ID, -32601, "approval handler not configured")
		return
	}
	handler(request)
}

func (c *Client) handleQuestionRequest(req jsonrpc.Request) {
	var params struct {
		ThreadID  string     `json:"threadId"`
		SessionID string     `json:"sessionId"`
		TurnID    string     `json:"turnId"`
		ItemID    string     `json:"itemId"`
		Questions []Question `json:"questions"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		_ = c.tr.RespondError(req.ID, -32602, "invalid question params")
		return
	}
	request := QuestionRequest{
		RequestID: req.IDString(),
		RawID:     req.ID,
		ThreadID:  firstNonEmpty(params.ThreadID, params.SessionID),
		TurnID:    params.TurnID,
		ItemID:    params.ItemID,
		Questions: params.Questions,
	}
	c.mu.Lock()
	handler := c.questionFunc
	c.mu.Unlock()
	if handler == nil {
		_ = c.tr.RespondError(req.ID, -32601, "question handler not configured")
		return
	}
	handler(request)
}

// Initialize performs the Codex app-server handshake.
func (c *Client) Initialize(ctx context.Context) error {
	params := map[string]any{
		"clientInfo": map[string]string{"name": "tabagent-core", "version": "0.1.0"},
	}
	return c.tr.Call(ctx, MethodInitialize, params, nil)
}

// ThreadStart creates a new Codex thread.
func (c *Client) ThreadStart(ctx context.Context, workDir, model string, options map[string]any) (string, error) {
	params := map[string]any{"cwd": workDir}
	if model != "" {
		params["model"] = model
	}
	if len(options) > 0 {
		params["options"] = options
	}
	var result struct {
		ThreadID  string `json:"threadId"`
		SessionID string `json:"sessionId"`
		Thread    struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := c.tr.Call(ctx, MethodThreadStart, params, &result); err != nil {
		return "", err
	}
	id := firstNonEmpty(result.ThreadID, result.SessionID, result.Thread.ID)
	return id, nil
}

// ThreadResume resumes an existing Codex thread.
func (c *Client) ThreadResume(ctx context.Context, threadID, workDir string) (string, error) {
	params := map[string]any{"threadId": threadID}
	if workDir != "" {
		params["cwd"] = workDir
	}
	var result struct {
		ThreadID  string `json:"threadId"`
		SessionID string `json:"sessionId"`
		Thread    struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := c.tr.Call(ctx, MethodThreadResume, params, &result); err != nil {
		return "", err
	}
	return firstNonEmpty(result.ThreadID, result.SessionID, result.Thread.ID, threadID), nil
}

// TurnStart starts a turn and returns the native turn ID.
func (c *Client) TurnStart(ctx context.Context, threadID, prompt, model, effort string) (string, error) {
	params := map[string]any{
		"threadId": threadID,
		"input":    []map[string]string{{"type": "text", "text": prompt}},
	}
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort
	}
	var result struct {
		TurnID string `json:"turnId"`
		Turn   struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := c.tr.Call(ctx, MethodTurnStart, params, &result); err != nil {
		return "", err
	}
	return firstNonEmpty(result.TurnID, result.Turn.ID), nil
}

// TurnInterrupt requests cancellation of an active turn.
func (c *Client) TurnInterrupt(ctx context.Context, threadID, turnID string) error {
	params := map[string]any{"threadId": threadID, "turnId": turnID}
	return c.tr.Call(ctx, MethodTurnInterrupt, params, nil)
}

// ThreadList returns a cursor-paginated session catalog page.
func (c *Client) ThreadList(ctx context.Context, cursor string, limit int, includeArchived bool, workDir string) (ThreadPage, error) {
	params := map[string]any{}
	if cursor != "" {
		params["cursor"] = cursor
	}
	if limit > 0 {
		params["limit"] = limit
	}
	if includeArchived {
		params["includeArchived"] = true
	}
	if workDir != "" {
		params["workdir"] = workDir
	}
	var raw struct {
		Data []struct {
			ID        string            `json:"id"`
			Title     string            `json:"title"`
			Name      string            `json:"name"`
			Preview   string            `json:"preview"`
			WorkDir   string            `json:"workDir"`
			Cwd       string            `json:"cwd"`
			Model     string            `json:"model"`
			CreatedAt json.RawMessage   `json:"createdAt"`
			UpdatedAt json.RawMessage   `json:"updatedAt"`
			Archived  bool              `json:"archived"`
			Metadata  map[string]string `json:"metadata"`
		} `json:"data"`
		Sessions []struct {
			ID        string            `json:"id"`
			Title     string            `json:"title"`
			Name      string            `json:"name"`
			Preview   string            `json:"preview"`
			WorkDir   string            `json:"workDir"`
			Cwd       string            `json:"cwd"`
			Model     string            `json:"model"`
			CreatedAt json.RawMessage   `json:"createdAt"`
			UpdatedAt json.RawMessage   `json:"updatedAt"`
			Archived  bool              `json:"archived"`
			Metadata  map[string]string `json:"metadata"`
		} `json:"sessions"`
		NextCursor string `json:"nextCursor"`
	}
	if err := c.tr.Call(ctx, MethodThreadList, params, &raw); err != nil {
		return ThreadPage{}, err
	}
	page := ThreadPage{NextCursor: raw.NextCursor}
	appendRecord := func(id, title, name, preview, workDir, cwd, model string, createdAt, updatedAt json.RawMessage, archived bool, metadata map[string]string) {
		page.Sessions = append(page.Sessions, SessionRecord{
			ID:        id,
			Title:     firstNonEmpty(title, name, preview),
			WorkDir:   firstNonEmpty(workDir, cwd),
			Model:     model,
			CreatedAt: rawTimestampString(createdAt),
			UpdatedAt: rawTimestampString(updatedAt),
			Archived:  archived,
			Metadata:  metadata,
		})
	}
	for _, item := range raw.Data {
		appendRecord(item.ID, item.Title, item.Name, item.Preview, item.WorkDir, item.Cwd, item.Model, item.CreatedAt, item.UpdatedAt, item.Archived, item.Metadata)
	}
	for _, item := range raw.Sessions {
		appendRecord(item.ID, item.Title, item.Name, item.Preview, item.WorkDir, item.Cwd, item.Model, item.CreatedAt, item.UpdatedAt, item.Archived, item.Metadata)
	}
	return page, nil
}

// ThreadNameSet renames a thread.
func (c *Client) ThreadNameSet(ctx context.Context, threadID, title string) error {
	return c.tr.Call(ctx, MethodThreadNameSet, map[string]any{"threadId": threadID, "title": title}, nil)
}

// ThreadArchive archives or unarchives a thread.
func (c *Client) ThreadArchive(ctx context.Context, threadID string, archived bool) error {
	method := MethodThreadUnarchive
	if archived {
		method = MethodThreadArchive
	}
	return c.tr.Call(ctx, method, map[string]any{"threadId": threadID}, nil)
}

type wireTurn struct {
	ID          string          `json:"id"`
	SessionID   string          `json:"sessionId"`
	Prompt      string          `json:"prompt"`
	Status      string          `json:"status"`
	StartedAt   json.RawMessage `json:"startedAt"`
	CompletedAt json.RawMessage `json:"completedAt"`
	Error       json.RawMessage `json:"error"`
	Items       []wireTurnItem  `json:"items"`
}

type wireTurnItem struct {
	ID               string          `json:"id"`
	Type             string          `json:"type"`
	Kind             string          `json:"kind"`
	Role             string          `json:"role"`
	Tool             string          `json:"tool"`
	Name             string          `json:"name"`
	Text             string          `json:"text"`
	Content          json.RawMessage `json:"content"`
	Command          string          `json:"command"`
	Status           string          `json:"status"`
	Output           string          `json:"output"`
	AggregatedOutput string          `json:"aggregatedOutput"`
	Message          string          `json:"message"`
	Timestamp        string          `json:"timestamp"`
	StartedAtMs      json.RawMessage `json:"startedAtMs"`
	CompletedAtMs    json.RawMessage `json:"completedAtMs"`
}

func rawErrorMessage(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var object struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &object); err == nil {
		return object.Message
	}
	return ""
}

func rawTimestampString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		if value, err := number.Int64(); err == nil && value > 0 {
			if value > 100000000000 {
				return time.UnixMilli(value).UTC().Format(time.RFC3339Nano)
			}
			return time.Unix(value, 0).UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func rawMillisTimestamp(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		if millis, err := number.Int64(); err == nil && millis > 0 {
			return time.UnixMilli(millis).UTC().Format(time.RFC3339Nano)
		}
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	return ""
}

func wireContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return ""
	}
	var texts []string
	for _, block := range blocks {
		if block.Text != "" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "")
}

func wireItemRole(kind, role string) string {
	if role != "" {
		return role
	}
	switch kind {
	case "userMessage":
		return "user"
	case "agentMessage":
		return "assistant"
	default:
		return ""
	}
}

func wireItemText(raw wireTurnItem) string {
	if raw.Text != "" {
		return raw.Text
	}
	if text := wireContentText(raw.Content); text != "" {
		return text
	}
	return firstNonEmpty(raw.AggregatedOutput, raw.Output, raw.Message)
}

func wireItemTool(raw wireTurnItem, kind string) string {
	if tool := firstNonEmpty(raw.Tool, raw.Name); tool != "" {
		return tool
	}
	switch kind {
	case "", "userMessage", "agentMessage", "message":
		return ""
	default:
		return kind
	}
}

func wireItemData(raw wireTurnItem, kind string) map[string]any {
	data := map[string]any{}
	if kind != "" {
		data["type"] = kind
	}
	if raw.Command != "" {
		data["command"] = raw.Command
	}
	return data
}

func convertWireTurn(raw wireTurn) HistoryTurn {
	turn := HistoryTurn{
		ID:          raw.ID,
		SessionID:   raw.SessionID,
		Prompt:      raw.Prompt,
		Status:      raw.Status,
		StartedAt:   rawTimestampString(raw.StartedAt),
		CompletedAt: rawTimestampString(raw.CompletedAt),
		Error:       rawErrorMessage(raw.Error),
	}
	for _, rawItem := range raw.Items {
		kind := firstNonEmpty(rawItem.Kind, rawItem.Type)
		text := wireItemText(rawItem)
		if turn.Prompt == "" && kind == "userMessage" {
			turn.Prompt = text
		}
		timestamp := rawItem.Timestamp
		if timestamp == "" {
			timestamp = rawMillisTimestamp(rawItem.StartedAtMs)
		}
		turn.Items = append(turn.Items, HistoryItem{
			ID:        rawItem.ID,
			Kind:      kind,
			Role:      wireItemRole(kind, rawItem.Role),
			Tool:      wireItemTool(rawItem, kind),
			Text:      text,
			Status:    rawItem.Status,
			Timestamp: timestamp,
			Data:      wireItemData(rawItem, kind),
		})
	}
	return turn
}

// ThreadTurnsList returns paginated history turns for a thread.
func (c *Client) ThreadTurnsList(ctx context.Context, sessionID, cursor string, limit int) (HistoryPage, error) {
	params := map[string]any{"threadId": sessionID}
	if cursor != "" {
		params["cursor"] = cursor
	}
	if limit > 0 {
		params["limit"] = limit
	}
	var raw struct {
		Data       []wireTurn `json:"data"`
		Turns      []wireTurn `json:"turns"`
		NextCursor string     `json:"nextCursor"`
	}
	if err := c.tr.Call(ctx, MethodThreadTurnsList, params, &raw); err != nil {
		return HistoryPage{}, err
	}
	source := raw.Data
	if len(source) == 0 {
		source = raw.Turns
	}
	page := HistoryPage{NextCursor: raw.NextCursor}
	for _, item := range source {
		page.Turns = append(page.Turns, convertWireTurn(item))
	}
	return page, nil
}

// ThreadRead reads a full thread, used as history fallback.
func (c *Client) ThreadRead(ctx context.Context, sessionID string) (HistoryPage, error) {
	var result struct {
		Turns  []wireTurn `json:"turns"`
		Thread struct {
			ID    string     `json:"id"`
			Turns []wireTurn `json:"turns"`
		} `json:"thread"`
	}
	if err := c.tr.Call(ctx, MethodThreadRead, map[string]any{"threadId": sessionID, "includeTurns": true}, &result); err != nil {
		return HistoryPage{}, err
	}
	source := result.Thread.Turns
	if len(source) == 0 {
		source = result.Turns
	}
	page := HistoryPage{}
	for _, item := range source {
		page.Turns = append(page.Turns, convertWireTurn(item))
	}
	return page, nil
}

// ModelList returns available models.
func (c *Client) ModelList(ctx context.Context) ([]ModelRecord, error) {
	var result struct {
		Data   []ModelRecord `json:"data"`
		Models []ModelRecord `json:"models"`
	}
	if err := c.tr.Call(ctx, MethodModelList, map[string]any{}, &result); err != nil {
		return nil, err
	}
	records := result.Data
	if len(records) == 0 {
		records = result.Models
	}
	for i := range records {
		if records[i].Name == "" {
			records[i].Name = records[i].DisplayName
		}
		if records[i].ID == "" {
			records[i].ID = records[i].Model
		}
		if records[i].Name == "" {
			records[i].Name = records[i].ID
		}
		records[i].Default = records[i].Default || records[i].IsDefault
		if len(records[i].SupportedReasoningEfforts) > 0 {
			records[i].Reasoning = true
		}
	}
	return records, nil
}

// SkillsList returns available skills.
func (c *Client) SkillsList(ctx context.Context) ([]SkillRecord, error) {
	var result struct {
		Skills []SkillRecord `json:"skills"`
	}
	if err := c.tr.Call(ctx, MethodSkillsList, map[string]any{}, &result); err != nil {
		return nil, err
	}
	return result.Skills, nil
}

// ConfigRead reads runtime configuration values.
func (c *Client) ConfigRead(ctx context.Context, scope string) (map[string]any, error) {
	var result struct {
		Values map[string]any `json:"values"`
	}
	if err := c.tr.Call(ctx, MethodConfigRead, map[string]any{"scope": scope}, &result); err != nil {
		return nil, err
	}
	return result.Values, nil
}

// ThreadSettingsUpdate updates runtime settings values.
func (c *Client) ThreadSettingsUpdate(ctx context.Context, scope string, values map[string]any) (map[string]any, error) {
	var result struct {
		Values map[string]any `json:"values"`
	}
	params := map[string]any{"scope": scope, "values": values}
	if err := c.tr.Call(ctx, MethodThreadSettingsUpdate, params, &result); err != nil {
		return nil, err
	}
	if result.Values == nil {
		result.Values = values
	}
	return result.Values, nil
}
