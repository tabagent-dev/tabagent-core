// Package acpstub provides a deterministic offline ACP agent stub for driver
// tests. It runs as a helper subprocess inside Go test binaries.
package acpstub

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
}

type resultFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type errorFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   rpcError        `json:"error"`
}

type requestFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  any             `json:"params,omitempty"`
}

type notificationFrame struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// Model describes one model advertised during initialize.
type Model struct {
	ID            string
	Name          string
	Provider      string
	Description   string
	Default       bool
	Reasoning     bool
	ContextWindow int
	Metadata      map[string]string
}

// ConfigOption describes one native session configuration option.
type ConfigOption struct {
	ID           string
	Category     string
	CurrentValue string
}

// Options configures the offline ACP stub.
type Options struct {
	ServerName       string
	Models           []Model
	CurrentModelID   string
	StrictSessionCwd bool
	ConfigOptions    []ConfigOption
}

type historyItem struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Role      string         `json:"role,omitempty"`
	Text      string         `json:"text,omitempty"`
	Status    string         `json:"status,omitempty"`
	Timestamp string         `json:"timestamp,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

type historyTurn struct {
	ID          string        `json:"id"`
	SessionID   string        `json:"sessionId"`
	Prompt      string        `json:"prompt"`
	Status      string        `json:"status"`
	StartedAt   string        `json:"startedAt"`
	CompletedAt string        `json:"completedAt"`
	Items       []historyItem `json:"items"`
	Error       string        `json:"error,omitempty"`
}

type session struct {
	ID            string
	Title         string
	Cwd           string
	UpdatedAt     string
	Archived      bool
	Metadata      map[string]string
	ConfigOptions []map[string]any
	Turns         []historyTurn
}

type stub struct {
	opts           Options
	writer         *bufio.Writer
	sessions       map[string]*session
	order          []string
	pending        map[string]func(json.RawMessage)
	pendingCancels map[string]func()
	nextID         int
	nextReqID      int
}

// RunIfEnv runs the stub loop when envName is set to "1" and exits the process.
func RunIfEnv(envName string, opts Options) {
	if os.Getenv(envName) != "1" {
		return
	}
	s := &stub{
		opts:           opts,
		writer:         bufio.NewWriter(os.Stdout),
		sessions:       make(map[string]*session),
		pending:        make(map[string]func(json.RawMessage)),
		pendingCancels: make(map[string]func()),
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg message
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			os.Exit(98)
		}
		s.handle(msg)
	}
	os.Exit(0)
}

func (s *stub) writeRaw(line string) {
	_, _ = s.writer.WriteString(line + "\n")
	_ = s.writer.Flush()
}

func (s *stub) writeMessage(value any) {
	data, err := json.Marshal(value)
	if err != nil {
		os.Exit(97)
	}
	s.writeRaw(string(data))
}

func (s *stub) respond(id json.RawMessage, value any) {
	s.writeMessage(resultFrame{JSONRPC: "2.0", ID: id, Result: value})
}

func (s *stub) respondError(id json.RawMessage, code int, text string) {
	s.writeMessage(errorFrame{JSONRPC: "2.0", ID: id, Error: rpcError{Code: code, Message: text}})
}

func (s *stub) respondErrorData(id json.RawMessage, code int, text string, data any) {
	s.writeMessage(errorFrame{JSONRPC: "2.0", ID: id, Error: rpcError{Code: code, Message: text, Data: data}})
}

func (s *stub) notify(method string, params any) {
	s.writeMessage(notificationFrame{JSONRPC: "2.0", Method: method, Params: params})
}

func (s *stub) logCall(method string, details map[string]any) {
	path := strings.TrimSpace(os.Getenv("GO_WANT_ACP_STUB_CALL_LOG"))
	if path == "" {
		return
	}
	entry := map[string]any{"method": method}
	for key, value := range details {
		entry[key] = value
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.Write(append(encoded, '\n'))
}

func (s *stub) requestID() json.RawMessage {
	s.nextReqID++
	return json.RawMessage(strconv.Itoa(7000 + s.nextReqID))
}

func (s *stub) handle(msg message) {
	if msg.Method == "" {
		s.handleResponse(msg)
		return
	}
	if msg.Method == "session/cancel" {
		s.handleCancel(msg)
		return
	}
	s.handleMethod(msg)
}

func (s *stub) handleResponse(msg message) {
	key := strings.TrimSpace(string(msg.ID))
	callback, ok := s.pending[key]
	if !ok {
		return
	}
	delete(s.pending, key)
	callback(msg.Result)
}

func (s *stub) handleCancel(msg message) {
	if os.Getenv("GO_WANT_ACP_STUB_IGNORE_CANCEL") == "1" {
		return
	}
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	cancel, ok := s.pendingCancels[sessionID]
	if !ok {
		return
	}
	delete(s.pendingCancels, sessionID)
	cancel()
}

func (s *stub) requireAuthentication(msg message) bool {
	if mode := strings.TrimSpace(os.Getenv("GO_WANT_ACP_STUB_CONFIG_MISSING")); mode != "" && (mode == "all" || mode == msg.Method) {
		text := "Configuration value not found: OPENCODE_API_KEY"
		s.respondErrorData(msg.ID, -32603, text, text)
		return true
	}
	if mode := strings.TrimSpace(os.Getenv("GO_WANT_ACP_STUB_CONFIG_MISSING_MODEL")); mode != "" && (mode == "all" || mode == msg.Method) {
		text := "Configuration value not found: GOOSE_MODEL"
		s.respondErrorData(msg.ID, -32603, text, text)
		return true
	}
	mode := strings.TrimSpace(os.Getenv("GO_WANT_ACP_STUB_AUTH_REQUIRED"))
	if mode == "" {
		return false
	}
	if mode != "all" && mode != msg.Method {
		return false
	}
	s.respondError(msg.ID, -32000, "Authentication required: please sign in or configure a model first.")
	return true
}

func (s *stub) handleMethod(msg message) {
	if s.requireAuthentication(msg) {
		return
	}
	switch msg.Method {
	case "initialize":
		s.handleInitialize(msg)
	case "session/new":
		s.handleSessionNew(msg)
	case "session/load":
		s.handleSessionLoad(msg)
	case "session/list":
		s.handleSessionList(msg)
	case "session/prompt":
		s.handleSessionPrompt(msg)
	case "session/set_config_option":
		s.handleSetConfigOption(msg)
	case "session/set_model":
		s.handleSetModel(msg)
	case "session/set_mode":
		s.handleSetMode(msg)
	case "_goose/unstable/session/rename":
		s.handleGooseRename(msg)
	case "_goose/unstable/session/archive":
		s.handleGooseArchive(msg, true)
	case "_goose/unstable/session/unarchive":
		s.handleGooseArchive(msg, false)
	case "_x.ai/session/updates":
		if os.Getenv("GO_WANT_ACP_STUB_NO_SESSION_UPDATES") == "1" {
			s.respondError(msg.ID, -32601, "method not found")
			return
		}
		s.handleSessionUpdates(msg)
	default:
		s.respondError(msg.ID, -32601, "method not found")
	}
}

func (s *stub) modelPayload() []map[string]any {
	models := make([]map[string]any, 0, len(s.opts.Models))
	for _, model := range s.opts.Models {
		entry := map[string]any{
			"id":            model.ID,
			"name":          model.Name,
			"provider":      model.Provider,
			"description":   model.Description,
			"default":       model.Default,
			"reasoning":     model.Reasoning,
			"contextWindow": model.ContextWindow,
		}
		if len(model.Metadata) > 0 {
			entry["metadata"] = model.Metadata
		}
		models = append(models, entry)
	}
	return models
}

func (s *stub) handleInitialize(msg message) {
	name := s.opts.ServerName
	if name == "" {
		name = "acp-stub"
	}
	s.respond(msg.ID, map[string]any{
		"protocolVersion": 1,
		"agentInfo":       map[string]string{"name": name, "version": "1.0"},
		"models":          s.modelPayload(),
		"currentModelId":  s.opts.CurrentModelID,
	})
}

func decodeObj(raw json.RawMessage) map[string]any {
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func stringField(obj map[string]any, key string) string {
	value, _ := obj[key].(string)
	return value
}

func intField(obj map[string]any, key string, fallback int) int {
	switch value := obj[key].(type) {
	case float64:
		return int(value)
	case string:
		parsed, err := strconv.Atoi(value)
		if err == nil {
			return parsed
		}
	}
	return fallback
}

func stringifyOption(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func (s *stub) newSession(cwd string, params map[string]any) *session {
	s.nextID++
	id := fmt.Sprintf("acp-session-%d", s.nextID)
	metadata := map[string]string{}
	for _, key := range []string{"model", "effort", "fast", "context"} {
		if value := stringifyOption(params[key]); value != "" {
			metadata[key] = value
		}
	}
	entry := &session{
		ID:            id,
		Cwd:           cwd,
		UpdatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		Metadata:      metadata,
		ConfigOptions: s.sessionConfigOptions(params),
	}
	s.sessions[id] = entry
	s.order = append(s.order, id)
	return entry
}

func (s *stub) sessionConfigOptions(params map[string]any) []map[string]any {
	if len(s.opts.ConfigOptions) == 0 {
		return nil
	}
	options := make([]map[string]any, 0, len(s.opts.ConfigOptions))
	for _, option := range s.opts.ConfigOptions {
		options = append(options, map[string]any{
			"id": option.ID, "category": option.Category, "currentValue": option.CurrentValue,
		})
	}
	if model := stringField(params, "model"); model != "" {
		applyConfigValue(options, "model", "model", model)
	}
	if effort := stringField(params, "effort"); effort != "" {
		applyConfigValue(options, "reasoning_effort", "thought_level", effort)
	}
	return options
}

func applyConfigValue(options []map[string]any, id, category, value string) {
	for _, option := range options {
		optionID, _ := option["id"].(string)
		optionCategory, _ := option["category"].(string)
		if optionID == id || (category != "" && optionCategory == category) {
			option["currentValue"] = value
		}
	}
}

func (s *stub) handleSessionNew(msg message) {
	params := decodeObj(msg.Params)
	entry := s.newSession(stringField(params, "cwd"), params)
	modelID := stringField(params, "model")
	if modelID == "" {
		modelID = s.opts.CurrentModelID
	}
	s.logCall("session/new", map[string]any{"sessionId": entry.ID, "model": stringField(params, "model"), "effort": stringField(params, "effort")})
	result := map[string]any{
		"sessionId":      entry.ID,
		"cwd":            entry.Cwd,
		"currentModelId": modelID,
		"metadata":       entry.Metadata,
	}
	if len(entry.ConfigOptions) > 0 {
		result["configOptions"] = entry.ConfigOptions
	}
	s.respond(msg.ID, result)
}

func (s *stub) handleSessionLoad(msg message) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	entry, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if s.opts.StrictSessionCwd && entry.Cwd != "" {
		cwd := stringField(params, "cwd")
		if cwd != entry.Cwd {
			s.respondError(msg.ID, -32602, "Requested cwd does not match the persisted session workspace: "+cwd)
			return
		}
	}
	s.logCall("session/load", map[string]any{"sessionId": entry.ID})
	result := map[string]any{
		"sessionId":      entry.ID,
		"cwd":            entry.Cwd,
		"currentModelId": entry.Metadata["model"],
		"turns":          entry.Turns,
	}
	if len(entry.ConfigOptions) > 0 {
		result["configOptions"] = entry.ConfigOptions
	}
	if os.Getenv("GO_WANT_ACP_STUB_LOAD_UPDATES") == "1" {
		s.emitUpdate(entry.ID, map[string]any{
			"sessionUpdate": "user_message_chunk",
			"content":       map[string]any{"type": "text", "text": "<system-reminder>injected</system-reminder>"},
			"synthetic":     true,
		})
		s.emitMessageUpdate(entry.ID, "replayed")
	}
	s.respond(msg.ID, result)
}

func (s *stub) handleSetConfigOption(msg message) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	configID := stringField(params, "configId")
	value := stringField(params, "value")
	s.logCall("session/set_config_option", map[string]any{"sessionId": sessionID, "configId": configID, "value": value})
	switch os.Getenv("GO_WANT_ACP_STUB_CONFIG_FAULT") {
	case "malformed":
		s.writeRaw("{not valid acp config json")
		return
	case "crash":
		_, _ = os.Stderr.WriteString("simulated acp config crash")
		os.Exit(3)
	}
	entry, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if rejected := strings.TrimSpace(os.Getenv("GO_WANT_ACP_STUB_REJECT_CONFIG")); rejected != "" && value == rejected {
		s.respondError(msg.ID, -32602, "unsupported config value: "+rejected)
		return
	}
	applyConfigValue(entry.ConfigOptions, configID, "", value)
	result := map[string]any{}
	if len(entry.ConfigOptions) > 0 {
		result["configOptions"] = entry.ConfigOptions
	}
	s.respond(msg.ID, result)
}

func (s *stub) handleSetMode(msg message) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	modeID := stringField(params, "modeId")
	s.logCall("session/set_mode", map[string]any{"sessionId": sessionID, "modeId": modeID})
	entry, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if entry.Metadata == nil {
		entry.Metadata = map[string]string{}
	}
	entry.Metadata["mode"] = modeID
	s.respond(msg.ID, map[string]any{})
}

func (s *stub) handleSetModel(msg message) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	modelID := stringField(params, "modelId")
	s.logCall("session/set_model", map[string]any{"sessionId": sessionID, "modelId": modelID})
	entry, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if entry.Metadata == nil {
		entry.Metadata = map[string]string{}
	}
	entry.Metadata["model"] = modelID
	s.respond(msg.ID, map[string]any{})
}

func (s *stub) handleGooseRename(msg message) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	title := stringField(params, "title")
	s.logCall("_goose/unstable/session/rename", map[string]any{"sessionId": sessionID, "title": title})
	entry, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32002, "session not found")
		return
	}
	entry.Title = title
	entry.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.respond(msg.ID, map[string]any{})
}

func (s *stub) handleGooseArchive(msg message, archived bool) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	s.logCall(msg.Method, map[string]any{"sessionId": sessionID})
	entry, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32002, "session not found")
		return
	}
	entry.Archived = archived
	entry.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.respond(msg.ID, map[string]any{})
}

func promptText(raw json.RawMessage) string {
	params := decodeObj(raw)
	if prompt, ok := params["prompt"].(string); ok {
		return prompt
	}
	if blocks, ok := params["prompt"].([]any); ok {
		for _, block := range blocks {
			if item, ok := block.(map[string]any); ok {
				if text := stringField(item, "text"); text != "" {
					return text
				}
			}
		}
	}
	return ""
}

func optionSuffix(params map[string]any) string {
	parts := make([]string, 0, 4)
	for _, key := range []string{"model", "effort", "fast", "context"} {
		if value := stringifyOption(params[key]); value != "" {
			parts = append(parts, key+"="+value)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " [" + strings.Join(parts, " ") + "]"
}

func (s *stub) handleSessionPrompt(msg message) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	if delay := intField(map[string]any{"v": os.Getenv("GO_WANT_ACP_STUB_PROMPT_DELAY_MS")}, "v", 0); delay > 0 {
		time.Sleep(time.Duration(delay) * time.Millisecond)
	}
	entry, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	s.logCall("session/prompt", map[string]any{"sessionId": sessionID, "model": stringField(params, "model"), "effort": stringField(params, "effort")})
	prompt := promptText(msg.Params)
	lower := strings.ToLower(prompt)
	switch {
	case strings.Contains(lower, "malformed"):
		s.writeRaw("{not valid acp json")
	case strings.Contains(lower, "crash"):
		_, _ = os.Stderr.WriteString("simulated acp crash")
		os.Exit(3)
	case strings.Contains(lower, "approval"):
		s.sendPermissionRequest(msg.ID, sessionID, prompt)
	case strings.Contains(lower, "slow") || strings.Contains(lower, "cancel"):
		s.pendingCancels[sessionID] = func() {
			s.respond(msg.ID, map[string]any{"stopReason": "cancelled"})
			s.recordTurn(sessionID, prompt, "cancelled", "")
		}
	case strings.Contains(lower, "unfinished tool"):
		s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool-open", "title": "shell", "kind": "execute", "status": "pending"})
		s.respond(msg.ID, map[string]any{"stopReason": "end_turn"})
		s.recordTurn(sessionID, prompt, "completed", "unfinished tool done")
	case strings.Contains(lower, "tool"):
		s.emitToolUpdates(sessionID)
		s.respond(msg.ID, map[string]any{"stopReason": "end_turn"})
		s.recordTurn(sessionID, prompt, "completed", "tool done")
	default:
		text := "Hello world" + optionSuffix(params)
		s.emitMessageUpdate(sessionID, "Hello ")
		s.emitMessageUpdate(sessionID, "world"+optionSuffix(params))
		s.respond(msg.ID, map[string]any{"stopReason": "end_turn"})
		s.recordTurn(sessionID, prompt, "completed", text)
	}
	_ = entry
}

func (s *stub) emitUpdate(sessionID string, update map[string]any) {
	s.notify("session/update", map[string]any{"sessionId": sessionID, "update": update})
}

func (s *stub) emitMessageUpdate(sessionID, text string) {
	s.emitUpdate(sessionID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": text},
	})
}

func (s *stub) emitToolUpdates(sessionID string) {
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "thinking"}})
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool-1", "title": "shell", "kind": "execute", "status": "pending"})
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "tool_call_delta_chunk", "toolCallId": "tool-1", "delta": "partial"})
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool-1", "status": "completed", "content": map[string]any{"type": "text", "text": "done"}})
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "plan", "entries": []map[string]any{{"content": "Plan step", "status": "completed"}}})
	s.emitMessageUpdate(sessionID, "tool done")
}

func (s *stub) sendPermissionRequest(promptMsgID json.RawMessage, sessionID, prompt string) {
	reqID := s.requestID()
	options := []map[string]any{
		{"optionId": "opt-allow", "name": "Allow", "kind": "allow_once"},
		{"optionId": "opt-deny", "name": "Deny", "kind": "reject_once"},
	}
	if !strings.Contains(strings.ToLower(prompt), "missing always") {
		options = append(options, map[string]any{"optionId": "opt-always", "name": "Always", "kind": "allow_always"})
	}
	s.writeMessage(requestFrame{
		JSONRPC: "2.0",
		ID:      reqID,
		Method:  "session/request_permission",
		Params: map[string]any{
			"sessionId": sessionID,
			"toolCall":  map[string]any{"toolCallId": "tool-1", "title": "commandExecution", "kind": "execute"},
			"command":   "echo approval",
			"options":   options,
		},
	})
	key := strings.TrimSpace(string(reqID))
	s.pending[key] = func(result json.RawMessage) {
		decoded := decodeObj(result)
		outcome, _ := decoded["outcome"].(map[string]any)
		kind := stringField(outcome, "kind")
		if kind == "" {
			optionID := stringField(outcome, "optionId")
			switch optionID {
			case "opt-always":
				kind = "allow_always"
			case "opt-deny":
				kind = "reject_once"
			default:
				kind = "allow_once"
			}
		}
		text := "approval " + kind
		s.emitMessageUpdate(sessionID, text)
		s.respond(promptMsgID, map[string]any{"stopReason": "end_turn"})
		s.recordTurn(sessionID, prompt, "completed", text)
	}
}

func (s *stub) recordTurn(sessionID, prompt, status, text string) {
	entry, ok := s.sessions[sessionID]
	if !ok {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	turn := historyTurn{
		ID:          fmt.Sprintf("acp-turn-%d", len(entry.Turns)+1),
		SessionID:   sessionID,
		Prompt:      prompt,
		Status:      status,
		StartedAt:   now,
		CompletedAt: now,
		Items: []historyItem{{
			ID:        fmt.Sprintf("item-%d", len(entry.Turns)+1),
			Kind:      "message",
			Role:      "assistant",
			Text:      text,
			Status:    status,
			Timestamp: now,
		}},
	}
	entry.Turns = append(entry.Turns, turn)
	entry.UpdatedAt = now
}

func paginate[T any](items []T, cursor, limit int) ([]T, string) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(items) {
		cursor = len(items)
	}
	if limit <= 0 {
		limit = 20
	}
	end := cursor + limit
	if end > len(items) {
		end = len(items)
	}
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	return items[cursor:end], next
}

func (s *stub) handleSessionList(msg message) {
	params := decodeObj(msg.Params)
	cursor := intField(params, "cursor", 0)
	limit := intField(params, "limit", 20)
	items := make([]map[string]any, 0, len(s.order))
	for _, id := range s.order {
		entry := s.sessions[id]
		items = append(items, map[string]any{
			"sessionId": entry.ID,
			"cwd":       entry.Cwd,
			"title":     entry.Title,
			"updatedAt": entry.UpdatedAt,
			"archived":  entry.Archived,
			"metadata":  entry.Metadata,
		})
	}
	if maxPage := intField(map[string]any{"v": os.Getenv("GO_WANT_ACP_STUB_MAX_LIST_PAGE")}, "v", 0); maxPage > 0 && limit > maxPage {
		limit = maxPage
	}
	page, next := paginate(items, cursor, limit)
	s.respond(msg.ID, map[string]any{"sessions": page, "nextCursor": next})
}

func (s *stub) handleSessionUpdates(msg message) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	entry, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	cursor := intField(params, "cursor", 0)
	limit := intField(params, "limit", 20)
	page, next := paginate(entry.Turns, cursor, limit)
	s.respond(msg.ID, map[string]any{"turns": page, "nextCursor": next})
}
