package claude

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/internal/transport/claudebridge"
)

type bridgeRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type bridgeResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type bridgeError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type bridgeErrorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   bridgeError     `json:"error"`
}

type bridgeNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type claudeStubSession struct {
	ID       string
	WorkDir  string
	Model    string
	Metadata map[string]string
	Turns    []claudebridge.HistoryTurn
}

type claudeStub struct {
	writer           *bufio.Writer
	sessions         map[string]*claudeStubSession
	order            []string
	pendingApprovals map[string]func(string)
	pendingQuestions map[string]func(map[string][]string)
	active           map[string]string
	nextID           int
	nextReq          int
	globalModel      string
	globalEffort     string
	closed           bool
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_CLAUDE_BRIDGE") != "1" {
		return
	}
	stub := &claudeStub{
		writer:           bufio.NewWriter(os.Stdout),
		sessions:         make(map[string]*claudeStubSession),
		pendingApprovals: make(map[string]func(string)),
		pendingQuestions: make(map[string]func(map[string][]string)),
		active:           make(map[string]string),
		globalModel:      "haiku",
		globalEffort:     "medium",
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request bridgeRequest
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			os.Exit(98)
		}
		stub.handle(request)
		if stub.closed {
			break
		}
	}
	os.Exit(0)
}

func (s *claudeStub) writeRaw(line string) {
	_, _ = s.writer.WriteString(line + "\n")
	_ = s.writer.Flush()
}

func (s *claudeStub) writeJSON(value any) {
	data, err := json.Marshal(value)
	if err != nil {
		os.Exit(97)
	}
	s.writeRaw(string(data))
}

func (s *claudeStub) respond(id json.RawMessage, result any) {
	s.writeJSON(bridgeResponse{JSONRPC: "2.0", ID: id, Result: result})
}

func (s *claudeStub) respondError(id json.RawMessage, code int, message string) {
	s.writeJSON(bridgeErrorResponse{JSONRPC: "2.0", ID: id, Error: bridgeError{Code: code, Message: message}})
}

func (s *claudeStub) notify(method string, params any) {
	s.writeJSON(bridgeNotification{JSONRPC: "2.0", Method: method, Params: params})
}

func decodeParams(raw json.RawMessage) map[string]any {
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func mapString(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return value
}

func mapInt(params map[string]any, key string) int {
	switch value := params[key].(type) {
	case float64:
		return int(value)
	case string:
		parsed, err := strconv.Atoi(value)
		if err == nil {
			return parsed
		}
	}
	return 0
}

func mapMap(params map[string]any, key string) map[string]any {
	value, _ := params[key].(map[string]any)
	return value
}

func (s *claudeStub) handle(request bridgeRequest) {
	params := decodeParams(request.Params)
	switch request.Method {
	case "initialize":
		if os.Getenv("GO_WANT_CLAUDE_STUB_INIT_FAIL") == "1" {
			s.respondError(request.ID, -32603, "simulated bridge initialize failure")
			return
		}
		s.respond(request.ID, map[string]any{"protocolVersion": 1})
	case "create_session":
		s.handleCreateSession(request.ID, params)
	case "resume_session":
		s.handleResumeSession(request.ID, params)
	case "send":
		s.handleSend(request.ID, params)
	case "cancel":
		s.handleCancel(request.ID, params)
	case "permission_decision":
		s.handlePermissionDecision(request.ID, params)
	case "question_answer":
		s.handleQuestionAnswer(request.ID, params)
	case "list_sessions":
		s.handleListSessions(request.ID, params)
	case "read_history":
		s.handleReadHistory(request.ID, params)
	case "list_models":
		s.handleListModels(request.ID)
	case "read_settings":
		s.handleReadSettings(request.ID, params)
	case "update_settings":
		s.handleUpdateSettings(request.ID, params)
	case "close":
		s.respond(request.ID, map[string]any{})
		s.closed = true
	default:
		s.respondError(request.ID, -32601, "method not found")
	}
}

func (s *claudeStub) sessionPayload(session *claudeStubSession) claudebridge.Session {
	return claudebridge.Session{
		SessionID: session.ID,
		WorkDir:   session.WorkDir,
		Model:     session.Model,
		Metadata:  session.Metadata,
	}
}

func (s *claudeStub) handleCreateSession(id json.RawMessage, params map[string]any) {
	s.nextID++
	session := &claudeStubSession{
		ID:       fmt.Sprintf("claude-session-%d", s.nextID),
		WorkDir:  mapString(params, "workDir"),
		Model:    mapString(params, "model"),
		Metadata: map[string]string{},
	}
	if session.Model == "" {
		session.Model = s.globalModel
	}
	s.sessions[session.ID] = session
	s.order = append(s.order, session.ID)
	s.respond(id, s.sessionPayload(session))
}

func (s *claudeStub) handleResumeSession(id json.RawMessage, params map[string]any) {
	session, ok := s.sessions[mapString(params, "sessionId")]
	if !ok {
		s.respondError(id, -32001, "session not found")
		return
	}
	if workDir := mapString(params, "workDir"); workDir != "" {
		session.WorkDir = workDir
	}
	s.respond(id, s.sessionPayload(session))
}

func (s *claudeStub) handleSend(id json.RawMessage, params map[string]any) {
	session, ok := s.sessions[mapString(params, "sessionId")]
	if !ok {
		s.respondError(id, -32001, "session not found")
		return
	}
	prompt := mapString(params, "prompt")
	turnID := mapString(params, "turnId")
	lower := strings.ToLower(prompt)
	switch {
	case strings.Contains(lower, "malformed"):
		s.writeRaw("{not valid claude bridge json")
		return
	case strings.Contains(lower, "crash"):
		_, _ = os.Stderr.WriteString("simulated claude bridge crash")
		os.Exit(3)
	}
	s.respond(id, map[string]any{"turnId": turnID})
	switch {
	case strings.Contains(lower, "approval"):
		s.startApproval(session, turnID, prompt)
	case strings.Contains(lower, "question"):
		s.startQuestion(session, turnID, prompt)
	case strings.Contains(lower, "slow") || strings.Contains(lower, "cancel"):
		s.active[session.ID+"|"+turnID] = prompt
	case strings.Contains(lower, "tool"):
		s.emitToolEvents(session, turnID, prompt)
	default:
		s.emitDefaultReply(session, turnID, prompt, params)
	}
}

func (s *claudeStub) startApproval(session *claudeStubSession, turnID, prompt string) {
	s.nextReq++
	requestID := fmt.Sprintf("approval-%d", s.nextReq)
	options := []string{"allow", "deny", "always"}
	if strings.Contains(strings.ToLower(prompt), "missing always") {
		options = []string{"allow", "deny"}
	}
	s.pendingApprovals[requestID] = func(decision string) {
		text := "approval " + decision
		s.notify("event/text_delta", map[string]any{"sessionId": session.ID, "turnId": turnID, "text": text})
		s.notify("event/turn_completed", map[string]any{"sessionId": session.ID, "turnId": turnID, "status": "completed", "text": text})
		s.recordTurn(session, turnID, prompt, "completed", text)
	}
	s.notify("event/approval_required", map[string]any{
		"sessionId":  session.ID,
		"turnId":     turnID,
		"requestId":  requestID,
		"toolCallId": "tool-1",
		"tool":       "shell",
		"command":    "echo approval",
		"options":    options,
	})
}

func (s *claudeStub) startQuestion(session *claudeStubSession, turnID, prompt string) {
	s.nextReq++
	requestID := fmt.Sprintf("question-%d", s.nextReq)
	s.pendingQuestions[requestID] = func(answers map[string][]string) {
		answer := ""
		if values := answers["q1"]; len(values) > 0 {
			answer = values[0]
		}
		text := "answer=" + answer
		s.notify("event/text_delta", map[string]any{"sessionId": session.ID, "turnId": turnID, "text": text})
		s.notify("event/turn_completed", map[string]any{"sessionId": session.ID, "turnId": turnID, "status": "completed", "text": text})
		s.recordTurn(session, turnID, prompt, "completed", text)
	}
	s.notify("event/question_required", map[string]any{
		"sessionId": session.ID,
		"turnId":    turnID,
		"requestId": requestID,
		"questions": []map[string]any{{
			"id":       "q1",
			"header":   "Choice",
			"question": "Pick one option",
			"options": []map[string]any{
				{"label": "First", "value": "opt-1"},
				{"label": "Second", "value": "opt-2"},
			},
		}},
	})
}

func (s *claudeStub) emitDefaultReply(session *claudeStubSession, turnID, prompt string, params map[string]any) {
	suffix := ""
	model := mapString(params, "model")
	effort := mapString(params, "effort")
	if model != "" || effort != "" {
		suffix = fmt.Sprintf(" [model=%s effort=%s]", model, effort)
	}
	first := "Hello "
	second := "world" + suffix
	s.notify("event/text_delta", map[string]any{"sessionId": session.ID, "turnId": turnID, "text": first})
	s.notify("event/text_delta", map[string]any{"sessionId": session.ID, "turnId": turnID, "text": second})
	s.notify("event/turn_completed", map[string]any{"sessionId": session.ID, "turnId": turnID, "status": "completed", "text": first + second})
	s.recordTurn(session, turnID, prompt, "completed", first+second)
}

func (s *claudeStub) emitToolEvents(session *claudeStubSession, turnID, prompt string) {
	s.notify("event/reasoning_delta", map[string]any{"sessionId": session.ID, "turnId": turnID, "reasoning": "thinking"})
	s.notify("event/tool_started", map[string]any{"sessionId": session.ID, "turnId": turnID, "toolCallId": "tool-1", "tool": "shell", "command": "echo", "status": "started"})
	s.notify("event/tool_progress", map[string]any{"sessionId": session.ID, "turnId": turnID, "toolCallId": "tool-1", "tool": "shell", "status": "running", "output": "partial"})
	s.notify("event/tool_completed", map[string]any{"sessionId": session.ID, "turnId": turnID, "toolCallId": "tool-1", "tool": "shell", "status": "completed", "output": "done"})
	s.notify("event/text_delta", map[string]any{"sessionId": session.ID, "turnId": turnID, "text": "tool done"})
	s.notify("event/turn_completed", map[string]any{"sessionId": session.ID, "turnId": turnID, "status": "completed", "text": "tool done"})
	s.recordTurn(session, turnID, prompt, "completed", "tool done")
}

func (s *claudeStub) handleCancel(id json.RawMessage, params map[string]any) {
	key := mapString(params, "sessionId") + "|" + mapString(params, "turnId")
	prompt, active := s.active[key]
	s.respond(id, map[string]any{})
	if !active {
		return
	}
	delete(s.active, key)
	sessionID := mapString(params, "sessionId")
	if session, ok := s.sessions[sessionID]; ok {
		s.notify("event/turn_completed", map[string]any{"sessionId": sessionID, "turnId": mapString(params, "turnId"), "status": "cancelled", "text": ""})
		s.recordTurn(session, mapString(params, "turnId"), prompt, "cancelled", "")
	}
}

func (s *claudeStub) handlePermissionDecision(id json.RawMessage, params map[string]any) {
	s.respond(id, map[string]any{})
	callback, ok := s.pendingApprovals[mapString(params, "requestId")]
	if !ok {
		return
	}
	delete(s.pendingApprovals, mapString(params, "requestId"))
	callback(mapString(params, "decision"))
}

func convertAnswers(raw map[string]any) map[string][]string {
	out := make(map[string][]string, len(raw))
	for key, value := range raw {
		values, ok := value.([]any)
		if !ok {
			continue
		}
		converted := make([]string, 0, len(values))
		for _, item := range values {
			if text, ok := item.(string); ok {
				converted = append(converted, text)
			}
		}
		out[key] = converted
	}
	return out
}

func (s *claudeStub) handleQuestionAnswer(id json.RawMessage, params map[string]any) {
	s.respond(id, map[string]any{})
	requestID := mapString(params, "requestId")
	callback, ok := s.pendingQuestions[requestID]
	if !ok {
		return
	}
	delete(s.pendingQuestions, requestID)
	callback(convertAnswers(mapMap(params, "answers")))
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

func (s *claudeStub) handleListSessions(id json.RawMessage, params map[string]any) {
	items := make([]claudebridge.SessionSummary, 0, len(s.order))
	for _, sessionID := range s.order {
		session := s.sessions[sessionID]
		items = append(items, claudebridge.SessionSummary{
			ID:       session.ID,
			WorkDir:  session.WorkDir,
			Model:    session.Model,
			Metadata: session.Metadata,
		})
	}
	page, next := paginate(items, mapInt(params, "cursor"), mapInt(params, "limit"))
	s.respond(id, claudebridge.SessionPage{Sessions: page, NextCursor: next})
}

func (s *claudeStub) handleReadHistory(id json.RawMessage, params map[string]any) {
	session, ok := s.sessions[mapString(params, "sessionId")]
	if !ok {
		s.respondError(id, -32001, "session not found")
		return
	}
	page, next := paginate(session.Turns, mapInt(params, "cursor"), mapInt(params, "limit"))
	s.respond(id, claudebridge.HistoryPage{Turns: page, NextCursor: next})
}

func (s *claudeStub) handleListModels(id json.RawMessage) {
	s.respond(id, map[string]any{"models": []claudebridge.ModelInfo{
		{ID: "haiku", Name: "Claude Haiku", Provider: "anthropic", Default: true, ContextWindow: 200000},
		{ID: "sonnet", Name: "Claude Sonnet", Provider: "anthropic", Reasoning: true, ContextWindow: 200000},
	}})
}

func (s *claudeStub) settingsPayload(scope string) claudebridge.Settings {
	return claudebridge.Settings{
		Scope: scope,
		Values: map[string]any{
			"driver": "claude",
			"model":  s.globalModel,
			"effort": s.globalEffort,
		},
	}
}

func (s *claudeStub) handleReadSettings(id json.RawMessage, params map[string]any) {
	s.respond(id, s.settingsPayload(mapString(params, "scope")))
}

func (s *claudeStub) handleUpdateSettings(id json.RawMessage, params map[string]any) {
	values := mapMap(params, "values")
	if fault := os.Getenv("GO_WANT_CLAUDE_STUB_UPDATE_FAULT"); fault != "" {
		switch fault {
		case "malformed":
			s.writeRaw("{not valid claude bridge json")
			return
		case "crash":
			_, _ = os.Stderr.WriteString("simulated claude update crash")
			os.Exit(3)
		}
	}
	if rejected := os.Getenv("GO_WANT_CLAUDE_STUB_REJECT_EFFORT"); rejected != "" && mapString(values, "effort") == rejected {
		s.respondError(id, -32602, "unsupported effort rejected by native: "+rejected)
		return
	}
	if model := mapString(values, "model"); model != "" {
		s.globalModel = model
	}
	if effort := mapString(values, "effort"); effort != "" {
		s.globalEffort = effort
	}
	s.respond(id, s.settingsPayload(mapString(params, "scope")))
}

func (s *claudeStub) recordTurn(session *claudeStubSession, turnID, prompt, status, text string) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	session.Turns = append(session.Turns, claudebridge.HistoryTurn{
		ID:          turnID,
		SessionID:   session.ID,
		Prompt:      prompt,
		Status:      status,
		StartedAt:   now,
		CompletedAt: now,
		Items: []claudebridge.HistoryItem{{
			ID:        fmt.Sprintf("item-%d", len(session.Turns)+1),
			Kind:      "message",
			Role:      "assistant",
			Text:      text,
			Status:    status,
			Timestamp: now,
		}},
	})
	session.Metadata["updatedAt"] = now
}
