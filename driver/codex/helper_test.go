package codex

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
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
	Error   *stubRPCError   `json:"error,omitempty"`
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
	WorkDir   string
	Model     string
	CreatedAt string
	UpdatedAt string
	Archived  bool
	Turns     []stubTurn
}

type codexStub struct {
	writer     *bufio.Writer
	sessions   map[string]*stubSession
	order      []string
	settings   map[string]map[string]any
	pending    map[string]func(json.RawMessage)
	turnPrompt map[string]string
	nextID     int
	nextReqID  int
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_CODEX_STUB") != "1" {
		return
	}
	stub := &codexStub{
		writer:     bufio.NewWriter(os.Stdout),
		sessions:   make(map[string]*stubSession),
		settings:   make(map[string]map[string]any),
		pending:    make(map[string]func(json.RawMessage)),
		turnPrompt: make(map[string]string),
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

func (s *codexStub) writeRaw(line string) {
	_, _ = s.writer.WriteString(line + "\n")
	_ = s.writer.Flush()
}

func (s *codexStub) writeMessage(value any) {
	data, err := json.Marshal(value)
	if err != nil {
		os.Exit(97)
	}
	s.writeRaw(string(data))
}

func (s *codexStub) respond(id json.RawMessage, result any) {
	s.writeMessage(stubResult{JSONRPC: "2.0", ID: id, Result: result})
}

func (s *codexStub) respondError(id json.RawMessage, code int, message string) {
	s.writeMessage(stubErrorResponse{JSONRPC: "2.0", ID: id, Error: stubRPCError{Code: code, Message: message}})
}

func (s *codexStub) respondArchived(id json.RawMessage, threadID string) {
	s.respondError(id, -32600, "session "+threadID+" is archived. Run `codex unarchive "+threadID+"` to unarchive it first.")
}

func (s *codexStub) notify(method string, params any) {
	s.writeMessage(stubNotification{JSONRPC: "2.0", Method: method, Params: params})
}

func (s *codexStub) requestID() json.RawMessage {
	s.nextReqID++
	return json.RawMessage(strconv.Itoa(9000 + s.nextReqID))
}

func (s *codexStub) handle(msg stubMessage) {
	if msg.Method == "" {
		key := strings.TrimSpace(string(msg.ID))
		if callback, ok := s.pending[key]; ok {
			delete(s.pending, key)
			callback(msg.Result)
		}
		return
	}
	switch msg.Method {
	case "initialize":
		s.respond(msg.ID, map[string]any{"serverInfo": map[string]string{"name": "codex-stub", "version": "1.0"}})
	case "thread/start", "thread/resume":
		s.handleThreadLifecycle(msg)
	case "turn/start", "turn/interrupt":
		s.handleTurnMethod(msg)
	case "thread/list", "thread/name/set", "thread/archive", "thread/unarchive", "thread/turns/list", "thread/read":
		s.handleThreadData(msg)
	case "model/list", "skills/list":
		s.handleCatalogMethod(msg)
	case "config/read", "thread/settings/update":
		s.handleConfigMethod(msg)
	default:
		s.respondError(msg.ID, -32601, "method not found")
	}
}

func (s *codexStub) handleThreadLifecycle(msg stubMessage) {
	if msg.Method == "thread/start" {
		s.handleThreadStart(msg)
		return
	}
	s.handleThreadResume(msg)
}

func (s *codexStub) handleTurnMethod(msg stubMessage) {
	if msg.Method == "turn/start" {
		s.handleTurnStart(msg)
		return
	}
	s.handleTurnInterrupt(msg)
}

func (s *codexStub) handleThreadData(msg stubMessage) {
	switch msg.Method {
	case "thread/list":
		s.handleThreadList(msg)
	case "thread/name/set":
		s.handleThreadNameSet(msg)
	case "thread/archive", "thread/unarchive":
		s.handleThreadArchive(msg)
	case "thread/turns/list":
		s.handleTurnsList(msg)
	case "thread/read":
		s.handleThreadRead(msg)
	}
}

func (s *codexStub) handleCatalogMethod(msg stubMessage) {
	if msg.Method == "model/list" {
		s.respond(msg.ID, map[string]any{"models": []map[string]any{
			{"id": "codex-test", "name": "Codex Test", "provider": "openai", "description": "stub model", "default": true, "reasoning": true, "contextWindow": 128000},
		}})
		return
	}
	s.respond(msg.ID, map[string]any{"skills": []map[string]any{
		{"id": "skill-1", "name": "Skill One", "description": "stub skill", "source": "bundled", "enabled": true},
	}})
}

func (s *codexStub) handleConfigMethod(msg stubMessage) {
	if msg.Method == "config/read" {
		s.handleConfigRead(msg)
		return
	}
	s.handleSettingsUpdate(msg)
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

func (s *codexStub) newSession(workDir, model string) *stubSession {
	s.nextID++
	id := fmt.Sprintf("thread-%d", s.nextID)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	session := &stubSession{
		ID:        id,
		WorkDir:   workDir,
		Model:     model,
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.sessions[id] = session
	s.order = append(s.order, id)
	return session
}

func (s *codexStub) handleThreadStart(msg stubMessage) {
	params := decodeObj(msg.Params)
	session := s.newSession(stringField(params, "cwd"), stringField(params, "model"))
	s.respond(msg.ID, map[string]any{"threadId": session.ID})
}

func (s *codexStub) handleThreadResume(msg stubMessage) {
	params := decodeObj(msg.Params)
	threadID := stringField(params, "threadId")
	session, ok := s.sessions[threadID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if session.Archived {
		s.respondArchived(msg.ID, session.ID)
		return
	}
	if cwd := stringField(params, "cwd"); cwd != "" {
		session.WorkDir = cwd
	}
	s.respond(msg.ID, map[string]any{"threadId": session.ID})
}

func promptFromTurnStart(raw json.RawMessage) (string, string) {
	params := decodeObj(raw)
	threadID := stringField(params, "threadId")
	prompt := stringField(params, "prompt")
	if inputs, ok := params["input"].([]any); ok && len(inputs) > 0 {
		if first, ok := inputs[0].(map[string]any); ok {
			if text := stringField(first, "text"); text != "" && prompt == "" {
				prompt = text
			}
		}
	}
	return threadID, prompt
}

func (s *codexStub) handleTurnStart(msg stubMessage) {
	threadID, prompt := promptFromTurnStart(msg.Params)
	session, ok := s.sessions[threadID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if session.Archived {
		s.respondArchived(msg.ID, session.ID)
		return
	}
	s.nextID++
	turnID := fmt.Sprintf("turn-%d", s.nextID)
	s.turnPrompt[turnID] = prompt
	s.respond(msg.ID, map[string]any{"turnId": turnID})
	lower := strings.ToLower(prompt)
	switch {
	case strings.Contains(lower, "malformed"):
		s.writeRaw("{this is not valid json")
	case strings.Contains(lower, "crash"):
		_, _ = os.Stderr.WriteString("simulated codex crash")
		os.Exit(3)
	case strings.Contains(lower, "approval"):
		s.sendApprovalRequest(threadID, turnID, prompt)
	case strings.Contains(lower, "question"):
		s.sendQuestionRequest(threadID, turnID)
	case strings.Contains(lower, "slow") || strings.Contains(lower, "cancel"):
		// Wait for turn/interrupt.
	case strings.Contains(lower, "tool"):
		s.emitToolEvents(threadID, turnID)
		s.completeTurn(threadID, turnID, prompt, "completed", "tool done")
	default:
		s.emitSimpleTurn(threadID, turnID, prompt)
	}
}

func (s *codexStub) emitSimpleTurn(threadID, turnID, prompt string) {
	s.notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "item-1", "delta": "Hello "})
	s.notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "item-1", "delta": "world"})
	s.completeTurn(threadID, turnID, prompt, "completed", "Hello world")
}

func (s *codexStub) emitToolEvents(threadID, turnID string) {
	s.notify("item/reasoning/summaryTextDelta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "reason-1", "delta": "thinking"})
	s.notify("item/started", map[string]any{"threadId": threadID, "turnId": turnID, "item": map[string]any{"id": "cmd-1", "type": "commandExecution", "name": "shell", "command": "echo hi", "status": "in_progress"}})
	s.notify("item/commandExecution/outputDelta", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "cmd-1", "delta": "partial"})
	s.notify("item/mcpToolCall/progress", map[string]any{"threadId": threadID, "turnId": turnID, "itemId": "mcp-1", "message": "step"})
	s.notify("item/completed", map[string]any{"threadId": threadID, "turnId": turnID, "item": map[string]any{"id": "cmd-1", "type": "commandExecution", "name": "shell", "status": "completed", "output": "hi"}})
	s.notify("turn/plan/updated", map[string]any{"threadId": threadID, "turnId": turnID, "plan": []map[string]any{{"id": "p1", "title": "Plan step", "status": "completed"}}})
	s.notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "delta": "tool done"})
}

func (s *codexStub) completeTurn(threadID, turnID, prompt, status, text string) {
	s.notify("turn/completed", map[string]any{"threadId": threadID, "turnId": turnID, "status": status})
	s.recordTurn(threadID, turnID, prompt, status, text)
}

func (s *codexStub) recordTurn(threadID, turnID, prompt, status, text string) {
	session, ok := s.sessions[threadID]
	if !ok {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	turn := stubTurn{
		ID:          turnID,
		SessionID:   threadID,
		Prompt:      prompt,
		Status:      status,
		StartedAt:   now,
		CompletedAt: now,
		Items: []stubHistoryItem{{
			ID:        turnID + "-item",
			Kind:      "message",
			Role:      "assistant",
			Text:      text,
			Status:    status,
			Timestamp: now,
		}},
	}
	for i := range session.Turns {
		if session.Turns[i].ID == turnID {
			session.Turns[i] = turn
			return
		}
	}
	session.Turns = append(session.Turns, turn)
}

func (s *codexStub) sendApprovalRequest(threadID, turnID, prompt string) {
	reqID := s.requestID()
	decisions := []string{"accept", "decline"}
	if !strings.Contains(strings.ToLower(prompt), "missing always") {
		decisions = append(decisions, "acceptForSession")
	}
	s.writeMessage(stubRequest{
		JSONRPC: "2.0",
		ID:      reqID,
		Method:  "item/commandExecution/requestApproval",
		Params: map[string]any{
			"threadId":           threadID,
			"turnId":             turnID,
			"itemId":             "item-approval",
			"command":            "echo approval",
			"reason":             "stub approval",
			"availableDecisions": decisions,
		},
	})
	key := strings.TrimSpace(string(reqID))
	s.pending[key] = func(result json.RawMessage) {
		decoded := decodeObj(result)
		decision := stringField(decoded, "decision")
		if decision == "" {
			decision = "decline"
		}
		text := "approval " + decision
		s.notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "delta": text})
		s.completeTurn(threadID, turnID, prompt, "completed", text)
	}
}

func (s *codexStub) sendQuestionRequest(threadID, turnID string) {
	reqID := s.requestID()
	s.writeMessage(stubRequest{
		JSONRPC: "2.0",
		ID:      reqID,
		Method:  "item/tool/requestUserInput",
		Params: map[string]any{
			"threadId": threadID,
			"turnId":   turnID,
			"itemId":   "item-question",
			"questions": []map[string]any{{
				"id":       "choice",
				"header":   "Choice",
				"question": "Pick one",
				"options": []map[string]any{
					{"label": "Alpha", "value": "alpha"},
					{"label": "Beta", "value": "beta"},
				},
			}},
		},
	})
	key := strings.TrimSpace(string(reqID))
	s.pending[key] = func(result json.RawMessage) {
		decoded := decodeObj(result)
		var answers struct {
			Answers map[string][]string `json:"answers"`
		}
		_ = json.Unmarshal(result, &answers)
		if len(answers.Answers) == 0 {
			if rawAnswers, ok := decoded["answers"].(map[string]any); ok {
				for key, value := range rawAnswers {
					if list, ok := value.([]any); ok && len(list) > 0 {
						answers.Answers = map[string][]string{key: {fmt.Sprint(list[0])}}
					}
				}
			}
		}
		value := ""
		keys := make([]string, 0, len(answers.Answers))
		for key := range answers.Answers {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if len(keys) > 0 && len(answers.Answers[keys[0]]) > 0 {
			value = answers.Answers[keys[0]][0]
		}
		text := "answers " + value
		s.notify("item/agentMessage/delta", map[string]any{"threadId": threadID, "turnId": turnID, "delta": text})
		s.completeTurn(threadID, turnID, "question", "completed", text)
	}
}

func (s *codexStub) handleTurnInterrupt(msg stubMessage) {
	params := decodeObj(msg.Params)
	threadID := stringField(params, "threadId")
	turnID := stringField(params, "turnId")
	s.respond(msg.ID, map[string]any{"ok": true})
	s.notify("turn/completed", map[string]any{"threadId": threadID, "turnId": turnID, "status": "cancelled"})
	prompt := s.turnPrompt[turnID]
	s.recordTurn(threadID, turnID, prompt, "cancelled", "")
}

func (s *codexStub) handleThreadList(msg stubMessage) {
	params := decodeObj(msg.Params)
	cursor := intField(params, "cursor", 0)
	limit := intField(params, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	includeArchived, _ := params["includeArchived"].(bool)
	workdir := stringField(params, "workdir")
	var records []map[string]any
	for _, id := range s.order {
		session := s.sessions[id]
		if session.Archived && !includeArchived {
			continue
		}
		if workdir != "" && session.WorkDir != workdir {
			continue
		}
		records = append(records, map[string]any{
			"id":        session.ID,
			"title":     session.Title,
			"workDir":   session.WorkDir,
			"model":     session.Model,
			"createdAt": session.CreatedAt,
			"updatedAt": session.UpdatedAt,
			"archived":  session.Archived,
		})
	}
	if cursor > len(records) {
		cursor = len(records)
	}
	end := cursor + limit
	if end > len(records) {
		end = len(records)
	}
	next := ""
	if end < len(records) {
		next = strconv.Itoa(end)
	}
	s.respond(msg.ID, map[string]any{"sessions": records[cursor:end], "nextCursor": next})
}

func (s *codexStub) handleThreadNameSet(msg stubMessage) {
	params := decodeObj(msg.Params)
	threadID := stringField(params, "threadId")
	session, ok := s.sessions[threadID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if session.Archived {
		s.respondArchived(msg.ID, session.ID)
		return
	}
	session.Title = stringField(params, "title")
	session.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.respond(msg.ID, map[string]any{})
}

func (s *codexStub) handleThreadArchive(msg stubMessage) {
	params := decodeObj(msg.Params)
	threadID := stringField(params, "threadId")
	session, ok := s.sessions[threadID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	if msg.Method == "thread/unarchive" && os.Getenv("GO_WANT_CODEX_STUB_UNARCHIVE_ARCHIVED_ERROR") == "1" {
		s.respondArchived(msg.ID, session.ID)
		return
	}
	session.Archived = msg.Method == "thread/archive"
	session.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	s.respond(msg.ID, map[string]any{})
}

func (s *codexStub) handleTurnsList(msg stubMessage) {
	params := decodeObj(msg.Params)
	threadID := stringField(params, "threadId")
	session, ok := s.sessions[threadID]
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

func (s *codexStub) handleThreadRead(msg stubMessage) {
	params := decodeObj(msg.Params)
	threadID := stringField(params, "threadId")
	session, ok := s.sessions[threadID]
	if !ok {
		s.respondError(msg.ID, -32001, "session not found")
		return
	}
	s.respond(msg.ID, map[string]any{"thread": map[string]any{"turns": session.Turns}})
}

func (s *codexStub) scopeValues(scope string) map[string]any {
	values, ok := s.settings[scope]
	if !ok {
		values = map[string]any{"model": "codex-test", "approvalPolicy": "on-request"}
		s.settings[scope] = values
	}
	return values
}

func (s *codexStub) handleConfigRead(msg stubMessage) {
	params := decodeObj(msg.Params)
	scope := stringField(params, "scope")
	if scope == "" {
		scope = "global"
	}
	s.respond(msg.ID, map[string]any{"values": s.scopeValues(scope)})
}

func (s *codexStub) handleSettingsUpdate(msg stubMessage) {
	params := decodeObj(msg.Params)
	if fault := os.Getenv("GO_WANT_CODEX_STUB_UPDATE_FAULT"); fault != "" {
		switch fault {
		case "malformed":
			s.writeRaw("{not valid codex json")
			return
		case "crash":
			_, _ = os.Stderr.WriteString("simulated codex update crash")
			os.Exit(3)
		}
	}
	scope := stringField(params, "scope")
	if scope == "" {
		scope = "global"
	}
	values := s.scopeValues(scope)
	if incoming, ok := params["values"].(map[string]any); ok {
		if rejected := os.Getenv("GO_WANT_CODEX_STUB_REJECT_EFFORT"); rejected != "" && stringField(incoming, "effort") == rejected {
			s.respondError(msg.ID, -32602, "unsupported effort rejected by native: "+rejected)
			return
		}
		for key, value := range incoming {
			values[key] = value
		}
	}
	s.respond(msg.ID, map[string]any{"values": values})
}
