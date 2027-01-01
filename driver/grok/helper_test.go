package grok

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

type stubRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type stubMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
}

type stubResult struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type stubErrorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   stubRPCError    `json:"error"`
}

type stubRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  any             `json:"params,omitempty"`
}

type stubNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type stubHistoryItem struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Role      string         `json:"role,omitempty"`
	Text      string         `json:"text,omitempty"`
	Status    string         `json:"status,omitempty"`
	Timestamp string         `json:"timestamp,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

type stubTurn struct {
	ID          string            `json:"id"`
	SessionID   string            `json:"sessionId"`
	Prompt      string            `json:"prompt"`
	Status      string            `json:"status"`
	StartedAt   string            `json:"startedAt"`
	CompletedAt string            `json:"completedAt"`
	Items       []stubHistoryItem `json:"items"`
	Error       string            `json:"error,omitempty"`
}

type stubSession struct {
	ID        string
	Title     string
	Cwd       string
	UpdatedAt string
	Archived  bool
	Turns     []stubTurn
}

type grokStub struct {
	writer         *bufio.Writer
	sessions       map[string]*stubSession
	order          []string
	settings       map[string]map[string]any
	pending        map[string]func(json.RawMessage)
	pendingCancels map[string]func()
	nextID         int
	nextReqID      int
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_GROK_STUB") != "1" {
		return
	}
	stub := &grokStub{
		writer:         bufio.NewWriter(os.Stdout),
		sessions:       make(map[string]*stubSession),
		settings:       make(map[string]map[string]any),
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
		var msg stubMessage
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			os.Exit(98)
		}
		stub.handle(msg)
	}
	os.Exit(0)
}

func (s *grokStub) writeRaw(line string) {
	_, _ = s.writer.WriteString(line + "\n")
	_ = s.writer.Flush()
}

func (s *grokStub) writeMessage(value any) {
	data, err := json.Marshal(value)
	if err != nil {
		os.Exit(97)
	}
	s.writeRaw(string(data))
}

func (s *grokStub) respond(id json.RawMessage, result any) {
	s.writeMessage(stubResult{JSONRPC: "2.0", ID: id, Result: result})
}

func (s *grokStub) respondError(id json.RawMessage, code int, message string) {
	s.writeMessage(stubErrorResponse{JSONRPC: "2.0", ID: id, Error: stubRPCError{Code: code, Message: message}})
}

func (s *grokStub) notify(method string, params any) {
	s.writeMessage(stubNotification{JSONRPC: "2.0", Method: method, Params: params})
}

func (s *grokStub) requireAuth(msg stubMessage) bool {
	mode := strings.TrimSpace(os.Getenv("GO_WANT_ACP_STUB_AUTH_REQUIRED"))
	if mode == "" || (mode != "all" && mode != msg.Method) {
		return false
	}
	s.respondError(msg.ID, -32000, "Authentication required: please sign in or configure a model first.")
	return true
}

func (s *grokStub) requestID() json.RawMessage {
	s.nextReqID++
	return json.RawMessage(strconv.Itoa(7000 + s.nextReqID))
}

func (s *grokStub) handle(msg stubMessage) {
	if msg.Method == "" {
		key := strings.TrimSpace(string(msg.ID))
		if callback, ok := s.pending[key]; ok {
			delete(s.pending, key)
			callback(msg.Result)
		}
		return
	}
	if msg.Method == "session/cancel" {
		params := decodeObj(msg.Params)
		sessionID := stringField(params, "sessionId")
		if cancel, ok := s.pendingCancels[sessionID]; ok {
			delete(s.pendingCancels, sessionID)
			cancel()
		}
		return
	}
	if s.requireAuth(msg) {
		return
	}
	switch msg.Method {
	case "initialize":
		s.respond(msg.ID, map[string]any{
			"protocolVersion": 1,
			"agentInfo":       map[string]string{"name": "grok-stub", "version": "1.0"},
			"models": []map[string]any{{
				"id": "grok-test", "name": "Grok Test", "provider": "xai",
				"description": "stub model", "default": true, "reasoning": true, "contextWindow": 131072,
			}},
			"currentModelId": "grok-test",
		})
	case "session/new":
		s.handleSessionNew(msg)
	case "session/load":
		s.handleSessionLoad(msg)
	case "session/list":
		s.handleSessionList(msg)
	case "session/prompt":
		s.handleSessionPrompt(msg)
	case "_x.ai/skills/list":
		s.respond(msg.ID, map[string]any{"skills": []map[string]any{
			{"id": "skill-1", "name": "Skill One", "description": "stub skill", "source": "bundled", "enabled": true},
		}})
	case "_x.ai/config/update":
		s.handleConfigUpdate(msg)
	case "_x.ai/session/updates":
		s.handleSessionUpdates(msg)
	default:
		s.respondError(msg.ID, -32601, "method not found")
	}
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

func (s *grokStub) newSession(cwd string) *stubSession {
	s.nextID++
	id := fmt.Sprintf("grok-session-%d", s.nextID)
	session := &stubSession{
		ID:        id,
		Cwd:       cwd,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	s.sessions[id] = session
	s.order = append(s.order, id)
	return session
}

func (s *grokStub) handleSessionNew(msg stubMessage) {
	params := decodeObj(msg.Params)
	session := s.newSession(stringField(params, "cwd"))
	s.respond(msg.ID, map[string]any{"sessionId": session.ID, "cwd": session.Cwd, "currentModelId": "grok-test"})
}

func (s *grokStub) handleSessionLoad(msg stubMessage) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	session, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	s.respond(msg.ID, map[string]any{"sessionId": session.ID, "cwd": session.Cwd, "turns": session.Turns})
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

func (s *grokStub) handleSessionPrompt(msg stubMessage) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	session, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	prompt := promptText(msg.Params)
	lower := strings.ToLower(prompt)
	switch {
	case strings.Contains(lower, "malformed"):
		s.writeRaw("{not valid acp json")
	case strings.Contains(lower, "crash"):
		_, _ = os.Stderr.WriteString("simulated grok crash")
		os.Exit(3)
	case strings.Contains(lower, "approval"):
		s.sendPermissionRequest(msg.ID, sessionID, prompt)
	case strings.Contains(lower, "slow") || strings.Contains(lower, "cancel"):
		sessionIDCopy := sessionID
		promptCopy := prompt
		s.pendingCancels[sessionID] = func() {
			s.respond(msg.ID, map[string]any{"stopReason": "cancelled"})
			s.recordTurn(sessionIDCopy, promptCopy, "cancelled", "")
		}
	case strings.Contains(lower, "tool"):
		s.emitToolUpdates(sessionID)
		s.respond(msg.ID, map[string]any{"stopReason": "end_turn"})
		s.recordTurn(sessionID, prompt, "completed", "tool done")
	default:
		s.emitMessageUpdate(sessionID, "Hello ")
		s.emitMessageUpdate(sessionID, "world")
		s.respond(msg.ID, map[string]any{"stopReason": "end_turn"})
		s.recordTurn(sessionID, prompt, "completed", "Hello world")
	}
	_ = session
}

func (s *grokStub) emitUpdate(sessionID string, update map[string]any) {
	s.notify("session/update", map[string]any{"sessionId": sessionID, "update": update})
}

func (s *grokStub) emitMessageUpdate(sessionID, text string) {
	s.emitUpdate(sessionID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": text},
	})
}

func (s *grokStub) emitToolUpdates(sessionID string) {
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "thinking"}})
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool-1", "title": "shell", "kind": "execute", "status": "pending"})
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "tool_call_delta_chunk", "toolCallId": "tool-1", "delta": "partial"})
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool-1", "status": "completed", "content": map[string]any{"type": "text", "text": "done"}})
	s.emitUpdate(sessionID, map[string]any{"sessionUpdate": "plan", "entries": []map[string]any{{"content": "Plan step", "status": "completed"}}})
	s.emitMessageUpdate(sessionID, "tool done")
}

func (s *grokStub) sendPermissionRequest(promptMsgID json.RawMessage, sessionID, prompt string) {
	reqID := s.requestID()
	options := []map[string]any{
		{"optionId": "opt-allow", "name": "Allow", "kind": "allow_once"},
		{"optionId": "opt-deny", "name": "Deny", "kind": "reject_once"},
	}
	if !strings.Contains(strings.ToLower(prompt), "missing always") {
		options = append(options, map[string]any{"optionId": "opt-always", "name": "Always", "kind": "allow_always"})
	}
	s.writeMessage(stubRequest{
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

func (s *grokStub) recordTurn(sessionID, prompt, status, text string) {
	session, ok := s.sessions[sessionID]
	if !ok {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	turn := stubTurn{
		ID:          fmt.Sprintf("grok-turn-%d", len(session.Turns)+1),
		SessionID:   sessionID,
		Prompt:      prompt,
		Status:      status,
		StartedAt:   now,
		CompletedAt: now,
		Items: []stubHistoryItem{{
			ID:        fmt.Sprintf("item-%d", len(session.Turns)+1),
			Kind:      "message",
			Role:      "assistant",
			Text:      text,
			Status:    status,
			Timestamp: now,
		}},
	}
	session.Turns = append(session.Turns, turn)
	session.UpdatedAt = now
}

func (s *grokStub) handleSessionList(msg stubMessage) {
	params := decodeObj(msg.Params)
	cursor := intField(params, "cursor", 0)
	limit := intField(params, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	var items []map[string]any
	for _, id := range s.order {
		session := s.sessions[id]
		items = append(items, map[string]any{
			"sessionId": session.ID,
			"cwd":       session.Cwd,
			"title":     session.Title,
			"updatedAt": session.UpdatedAt,
			"archived":  session.Archived,
		})
	}
	if cursor > len(items) {
		cursor = len(items)
	}
	end := cursor + limit
	if end > len(items) {
		end = len(items)
	}
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	s.respond(msg.ID, map[string]any{"sessions": items[cursor:end], "nextCursor": next})
}

func boolField(obj map[string]any, key string) bool {
	value, _ := obj[key].(bool)
	return value
}

func (s *grokStub) handleSessionUpdates(msg stubMessage) {
	params := decodeObj(msg.Params)
	sessionID := stringField(params, "sessionId")
	switch os.Getenv("GO_WANT_GROK_HISTORY_MODE") {
	case "missing":
		s.respondError(msg.ID, -32601, "method not found")
		return
	case "resource-not-found":
		s.respondError(msg.ID, -32002, "session not found")
		return
	case "chunks":
		s.handleHistoryChunks(msg, params, sessionID)
		return
	}
	session, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	cursor := intField(params, "cursor", 0)
	limit := intField(params, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	turns := session.Turns
	if cursor > len(turns) {
		cursor = len(turns)
	}
	end := cursor + limit
	if end > len(turns) {
		end = len(turns)
	}
	next := ""
	if end < len(turns) {
		next = strconv.Itoa(end)
	}
	s.respond(msg.ID, map[string]any{"turns": turns[cursor:end], "nextCursor": next})
}

func (s *grokStub) handleHistoryChunks(msg stubMessage, params map[string]any, sessionID string) {
	session, ok := s.sessions[sessionID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if stringField(params, "cwd") != session.Cwd || !boolField(params, "stream") {
		s.respondError(msg.ID, -32602, "Invalid params")
		return
	}
	updates := []any{
		historyEnvelope(sessionID, "session/update", "prompt-1", map[string]any{
			"sessionUpdate": "user_message_chunk",
			"content":       map[string]any{"type": "text", "text": "hello"},
		}),
		historyEnvelope(sessionID, "session/update", "", map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "world"},
		}),
		historyEnvelope(sessionID, "_x.ai/session/update", "", map[string]any{
			"sessionUpdate": "turn_completed",
			"promptId":      "prompt-1",
			"stopReason":    "end_turn",
		}),
	}
	s.notify("_x.ai/session/updates/chunk", map[string]any{
		"sessionId": sessionID,
		"index":     0,
		"done":      true,
		"updates":   updates,
	})
	s.respond(msg.ID, map[string]any{"totalCount": len(updates), "chunkCount": 1})
}

func historyEnvelope(sessionID, method, promptID string, update map[string]any) map[string]any {
	params := map[string]any{"sessionId": sessionID, "update": update}
	if promptID != "" {
		params["_meta"] = map[string]any{"promptId": promptID}
	}
	return map[string]any{"method": method, "params": params}
}

func (s *grokStub) scopeValues(scope string) map[string]any {
	values, ok := s.settings[scope]
	if !ok {
		values = map[string]any{}
		s.settings[scope] = values
	}
	return values
}

func (s *grokStub) handleConfigUpdate(msg stubMessage) {
	params := decodeObj(msg.Params)
	if fault := os.Getenv("GO_WANT_GROK_STUB_UPDATE_FAULT"); fault != "" {
		switch fault {
		case "malformed":
			s.writeRaw("{not valid grok json")
			return
		case "crash":
			_, _ = os.Stderr.WriteString("simulated grok update crash")
			os.Exit(3)
		}
	}
	scope := stringField(params, "scope")
	if scope == "" {
		scope = "global"
	}
	values := s.scopeValues(scope)
	if incoming, ok := params["values"].(map[string]any); ok {
		if rejected := os.Getenv("GO_WANT_GROK_STUB_REJECT_EFFORT"); rejected != "" && stringField(incoming, "effort") == rejected {
			s.respondError(msg.ID, -32602, "unsupported effort rejected by native: "+rejected)
			return
		}
		for key, value := range incoming {
			values[key] = value
		}
		if logPath := os.Getenv("GO_WANT_GROK_STUB_CONFIG_LOG"); logPath != "" {
			if data, err := json.Marshal(values); err == nil {
				_ = os.WriteFile(logPath, data, 0o600)
			}
		}
	}
	s.respond(msg.ID, map[string]any{"values": values})
}
