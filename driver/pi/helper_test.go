package pi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

type piStubModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Provider      string `json:"provider"`
	API           string `json:"api"`
	Reasoning     bool   `json:"reasoning"`
	ContextWindow int    `json:"contextWindow"`
}

type piStubSession struct {
	ID            string
	File          string
	Name          string
	Model         piStubModel
	ThinkingLevel string
	Messages      []map[string]any
}

type piStub struct {
	writer         *bufio.Writer
	sessions       map[string]*piStubSession
	byPath         map[string]*piStubSession
	active         *piStubSession
	nextSession    int
	nextUI         int
	pendingConfirm map[string]func(map[string]any)
	pendingSelect  map[string]func(map[string]any)
	pendingAbort   func()
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_PI_STUB") != "1" {
		return
	}
	stub := &piStub{
		writer:         bufio.NewWriter(os.Stdout),
		sessions:       make(map[string]*piStubSession),
		byPath:         make(map[string]*piStubSession),
		pendingConfirm: make(map[string]func(map[string]any)),
		pendingSelect:  make(map[string]func(map[string]any)),
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			os.Exit(98)
		}
		stub.handle(record)
	}
	os.Exit(0)
}

func (s *piStub) writeRaw(line string) {
	_, _ = s.writer.WriteString(line + "\n")
	_ = s.writer.Flush()
}

func (s *piStub) writeMessage(value any) {
	data, err := json.Marshal(value)
	if err != nil {
		os.Exit(97)
	}
	s.writeRaw(string(data))
}

func (s *piStub) respond(id any, command string, data any) {
	record := map[string]any{
		"type":    "response",
		"command": command,
		"success": true,
	}
	if id != nil {
		record["id"] = id
	}
	if data != nil {
		record["data"] = data
	}
	s.writeMessage(record)
}

func (s *piStub) respondError(id any, command, message string) {
	record := map[string]any{
		"type":    "response",
		"command": command,
		"success": false,
		"error":   message,
	}
	if id != nil {
		record["id"] = id
	}
	s.writeMessage(record)
}

func (s *piStub) event(eventType string, fields map[string]any) {
	record := map[string]any{"type": eventType}
	for key, value := range fields {
		record[key] = value
	}
	s.writeMessage(record)
}

func stringValue(record map[string]any, key string) string {
	value, _ := record[key].(string)
	return value
}

func (s *piStub) handle(record map[string]any) {
	recordType := stringValue(record, "type")
	switch recordType {
	case "extension_ui_response":
		s.handleUIResponse(record)
		return
	case "new_session":
		s.handleNewSession(record)
	case "switch_session":
		s.handleSwitchSession(record)
	case "get_state":
		s.respond(record["id"], "get_state", s.statePayload())
	case "get_available_models":
		s.handleModels(record)
	case "get_messages":
		s.handleMessages(record)
	case "get_commands":
		s.handleCommands(record)
	case "set_model":
		s.handleSetModel(record)
	case "set_thinking_level":
		s.handleSetThinking(record)
	case "set_session_name":
		s.handleSetSessionName(record)
	case "prompt":
		s.handlePrompt(record)
	case "abort":
		s.handleAbort(record)
	case "abort_retry":
		s.handleAbortRetry(record)
	default:
		s.respondError(record["id"], recordType, "unknown command")
	}
}

func (s *piStub) defaultModel() piStubModel {
	return piStubModel{
		ID:            "pi-test",
		Name:          "Pi Test",
		Provider:      "test-provider",
		API:           "openai-completions",
		Reasoning:     true,
		ContextWindow: 131072,
	}
}

func (s *piStub) newSession() *piStubSession {
	s.nextSession++
	id := fmt.Sprintf("pi-session-%d", s.nextSession)
	session := &piStubSession{
		ID:            id,
		File:          fmt.Sprintf("/run/sessions/%s.jsonl", id),
		Model:         s.defaultModel(),
		ThinkingLevel: "medium",
	}
	s.sessions[id] = session
	s.byPath[session.File] = session
	s.active = session
	return session
}

func (s *piStub) statePayload() map[string]any {
	if s.active == nil {
		return map[string]any{}
	}
	payload := map[string]any{
		"sessionId":     s.active.ID,
		"sessionFile":   s.active.File,
		"model":         s.active.Model,
		"thinkingLevel": s.active.ThinkingLevel,
		"messageCount":  len(s.active.Messages),
	}
	if s.active.Name != "" {
		payload["sessionName"] = s.active.Name
	}
	return payload
}

func (s *piStub) handleNewSession(record map[string]any) {
	s.newSession()
	s.respond(record["id"], "new_session", map[string]any{"cancelled": false})
}

func (s *piStub) handleSwitchSession(record map[string]any) {
	path := stringValue(record, "sessionPath")
	session, ok := s.byPath[path]
	if !ok {
		s.respondError(record["id"], "switch_session", "session not found")
		return
	}
	s.active = session
	s.respond(record["id"], "switch_session", map[string]any{"cancelled": false})
}

func (s *piStub) handleModels(record map[string]any) {
	s.respond(record["id"], "get_available_models", map[string]any{
		"models": []piStubModel{s.defaultModel()},
	})
}

func (s *piStub) handleMessages(record map[string]any) {
	messages := []map[string]any{}
	if s.active != nil {
		messages = append(messages, s.active.Messages...)
	}
	s.respond(record["id"], "get_messages", map[string]any{"messages": messages})
}

func (s *piStub) handleCommands(record map[string]any) {
	s.respond(record["id"], "get_commands", map[string]any{
		"commands": []map[string]any{
			{"name": "skill-1", "description": "stub skill", "source": "skill"},
			{"name": "prompt-1", "description": "stub prompt", "source": "prompt"},
		},
	})
}

func (s *piStub) handleSetModel(record map[string]any) {
	if s.handleUpdateFault(record) {
		return
	}
	if s.active == nil {
		s.respondError(record["id"], "set_model", "no active session")
		return
	}
	provider := stringValue(record, "provider")
	modelID := stringValue(record, "modelId")
	if modelID == "" {
		s.respondError(record["id"], "set_model", "Model not found")
		return
	}
	s.active.Model = piStubModel{
		ID:            modelID,
		Name:          modelID,
		Provider:      provider,
		API:           "openai-completions",
		Reasoning:     true,
		ContextWindow: 131072,
	}
	s.respond(record["id"], "set_model", s.active.Model)
}

func (s *piStub) handleUpdateFault(record map[string]any) bool {
	fault := os.Getenv("GO_WANT_PI_STUB_UPDATE_FAULT")
	switch fault {
	case "malformed":
		s.writeRaw("{not valid pi json")
		return true
	case "crash":
		_, _ = os.Stderr.WriteString("simulated pi update crash")
		os.Exit(3)
		return true
	}
	return false
}

func (s *piStub) handleSetThinking(record map[string]any) {
	if s.handleUpdateFault(record) {
		return
	}
	if s.active == nil {
		s.respondError(record["id"], "set_thinking_level", "no active session")
		return
	}
	level := stringValue(record, "level")
	if rejected := os.Getenv("GO_WANT_PI_STUB_REJECT_THINKING"); rejected != "" && level == rejected {
		s.respondError(record["id"], "set_thinking_level", "unsupported effort rejected by native: "+rejected)
		return
	}
	if level == "" {
		s.respondError(record["id"], "set_thinking_level", "invalid level")
		return
	}
	s.active.ThinkingLevel = level
	s.respond(record["id"], "set_thinking_level", nil)
}

func (s *piStub) handleSetSessionName(record map[string]any) {
	if s.active == nil {
		s.respondError(record["id"], "set_session_name", "no active session")
		return
	}
	s.active.Name = stringValue(record, "name")
	s.respond(record["id"], "set_session_name", nil)
}

func (s *piStub) appendUser(text string) {
	if s.active == nil {
		return
	}
	s.active.Messages = append(s.active.Messages, map[string]any{
		"role":      "user",
		"content":   text,
		"timestamp": float64(time.Now().UnixMilli()),
	})
}

func (s *piStub) appendAssistant(text, stopReason string) {
	s.appendAssistantWithReason(text, stopReason, "")
}

func (s *piStub) appendAssistantWithReason(text, stopReason, errorMessage string) {
	if s.active == nil {
		return
	}
	content := []map[string]any{}
	if text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	message := map[string]any{
		"role":       "assistant",
		"content":    content,
		"stopReason": stopReason,
		"timestamp":  float64(time.Now().UnixMilli()),
	}
	if errorMessage != "" {
		message["errorMessage"] = errorMessage
	}
	s.active.Messages = append(s.active.Messages, message)
}

func (s *piStub) emitAssistantMessageEnd(text, stopReason, errorMessage string) {
	content := []map[string]any{}
	if text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	message := map[string]any{
		"role":       "assistant",
		"content":    content,
		"stopReason": stopReason,
		"timestamp":  float64(time.Now().UnixMilli()),
	}
	if errorMessage != "" {
		message["errorMessage"] = errorMessage
	}
	s.event("message_end", map[string]any{"message": message})
}

func (s *piStub) emitRetryRecoverTurn() {
	const errMsg = "Connection error.: ECONNRESET: socket closed"
	s.appendAssistantWithReason("", "error", errMsg)
	s.emitAssistantMessageEnd("", "error", errMsg)
	s.event("agent_end", map[string]any{"messages": []any{}, "willRetry": true})
	s.event("auto_retry_start", map[string]any{"attempt": 1, "maxAttempts": 3, "delayMs": 50, "errorMessage": errMsg})
	s.event("agent_start", map[string]any{})
	s.event("auto_retry_end", map[string]any{"success": true, "attempt": 1})
	s.event("message_update", map[string]any{"assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 0, "delta": "Recovered after retry"}})
	s.appendAssistant("Recovered after retry", "stop")
	s.emitAssistantMessageEnd("Recovered after retry", "stop", "")
	s.event("agent_end", map[string]any{"messages": []any{}, "willRetry": false})
	s.event("agent_settled", map[string]any{"aborted": false})
}

func (s *piStub) emitRetryExhaustedTurn() {
	const errMsg = "Connection error.: ECONNRESET: retries exhausted"
	s.appendAssistantWithReason("", "error", errMsg)
	s.emitAssistantMessageEnd("", "error", errMsg)
	s.event("agent_end", map[string]any{"messages": []any{}, "willRetry": true})
	s.event("auto_retry_start", map[string]any{"attempt": 1, "maxAttempts": 2, "delayMs": 10, "errorMessage": errMsg})
	s.appendAssistantWithReason("", "error", errMsg)
	s.emitAssistantMessageEnd("", "error", errMsg)
	s.event("auto_retry_end", map[string]any{"success": false, "attempt": 2, "finalError": errMsg})
	s.event("agent_end", map[string]any{"messages": []any{}, "willRetry": false})
	s.event("agent_settled", map[string]any{"aborted": false})
}

func (s *piStub) startRetryCancel() {
	const errMsg = "Connection error.: ECONNRESET: waiting for retry"
	s.appendAssistantWithReason("", "error", errMsg)
	s.emitAssistantMessageEnd("", "error", errMsg)
	s.event("agent_end", map[string]any{"messages": []any{}, "willRetry": true})
	s.event("auto_retry_start", map[string]any{"attempt": 1, "maxAttempts": 3, "delayMs": 500, "errorMessage": errMsg})
	s.pendingAbort = func() {
		s.event("message_end", map[string]any{
			"message": map[string]any{
				"role":       "assistant",
				"content":    []any{},
				"stopReason": "aborted",
				"timestamp":  float64(time.Now().UnixMilli()),
			},
		})
		s.event("agent_end", map[string]any{"messages": []any{}, "willRetry": false})
		s.event("agent_settled", map[string]any{"aborted": true})
		s.appendAssistant("", "aborted")
	}
}

func (s *piStub) emitCompletedTurn(text string) {
	s.event("message_update", map[string]any{
		"assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 0, "delta": text},
	})
	s.event("message_end", map[string]any{
		"message": map[string]any{
			"role":       "assistant",
			"content":    []map[string]any{{"type": "text", "text": text}},
			"stopReason": "stop",
			"timestamp":  float64(time.Now().UnixMilli()),
		},
	})
	s.event("turn_end", map[string]any{"toolResults": []any{}})
	s.event("agent_settled", map[string]any{"aborted": false})
}

func (s *piStub) handlePrompt(record map[string]any) {
	if s.active == nil {
		s.respondError(record["id"], "prompt", "no active session")
		return
	}
	message := stringValue(record, "message")
	lower := strings.ToLower(message)
	if strings.Contains(lower, "malformed") {
		s.writeRaw("{not valid pi json")
		return
	}
	if strings.Contains(lower, "crash") {
		_, _ = os.Stderr.WriteString("simulated pi crash")
		os.Exit(3)
	}
	s.respond(record["id"], "prompt", map[string]any{"disposition": "started"})
	s.appendUser(message)
	switch {
	case strings.Contains(lower, "retry recover"):
		s.emitRetryRecoverTurn()
	case strings.Contains(lower, "retry exhausted"):
		s.emitRetryExhaustedTurn()
	case strings.Contains(lower, "retry cancel"):
		s.startRetryCancel()
	case strings.Contains(lower, "approval"):
		s.startConfirm()
	case strings.Contains(lower, "question"):
		s.startSelect()
	case strings.Contains(lower, "slow") || strings.Contains(lower, "cancel"):
		s.startAbortable()
	case strings.Contains(lower, "tool"):
		s.emitToolTurn()
	default:
		s.emitDefaultTurn()
	}
}

func (s *piStub) nextUIID() string {
	s.nextUI++
	return fmt.Sprintf("ui-%d", s.nextUI)
}

func (s *piStub) startConfirm() {
	id := s.nextUIID()
	s.pendingConfirm[id] = func(fields map[string]any) {
		confirmed, _ := fields["confirmed"].(bool)
		text := "approval denied"
		if confirmed {
			text = "approval confirmed"
		}
		s.emitCompletedTurn(text)
		s.appendAssistant(text, "stop")
	}
	s.writeMessage(map[string]any{
		"type":    "extension_ui_request",
		"id":      id,
		"method":  "confirm",
		"title":   "Allow command?",
		"message": "echo approval",
	})
}

func (s *piStub) startSelect() {
	id := s.nextUIID()
	s.pendingSelect[id] = func(fields map[string]any) {
		value := stringValue(fields, "value")
		text := "answer=" + value
		s.emitCompletedTurn(text)
		s.appendAssistant(text, "stop")
	}
	s.writeMessage(map[string]any{
		"type":    "extension_ui_request",
		"id":      id,
		"method":  "select",
		"title":   "Choose one",
		"options": []string{"First", "Second"},
	})
}

func (s *piStub) startAbortable() {
	s.pendingAbort = func() {
		s.event("message_end", map[string]any{
			"message": map[string]any{
				"role":       "assistant",
				"content":    []any{},
				"stopReason": "aborted",
				"timestamp":  float64(time.Now().UnixMilli()),
			},
		})
		s.event("agent_end", map[string]any{"messages": []any{}, "willRetry": false})
		s.event("agent_settled", map[string]any{"aborted": true})
		s.appendAssistant("", "aborted")
	}
}

func (s *piStub) emitToolTurn() {
	s.event("message_update", map[string]any{
		"assistantMessageEvent": map[string]any{"type": "thinking_delta", "contentIndex": 0, "delta": "thinking"},
	})
	s.event("tool_execution_start", map[string]any{
		"toolCallId": "tool-1",
		"toolName":   "bash",
		"args":       map[string]any{"command": "echo hi"},
	})
	s.event("tool_execution_update", map[string]any{
		"toolCallId":    "tool-1",
		"toolName":      "bash",
		"args":          map[string]any{"command": "echo hi"},
		"partialResult": map[string]any{"content": []map[string]any{{"type": "text", "text": "partial"}}},
	})
	s.event("tool_execution_end", map[string]any{
		"toolCallId": "tool-1",
		"toolName":   "bash",
		"result":     map[string]any{"content": []map[string]any{{"type": "text", "text": "done"}}},
		"isError":    false,
	})
	s.emitCompletedTurn("tool done")
	s.appendAssistant("tool done", "stop")
}

func (s *piStub) emitDefaultTurn() {
	s.event("message_update", map[string]any{
		"assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 0, "delta": "Hello "},
	})
	s.event("message_update", map[string]any{
		"assistantMessageEvent": map[string]any{"type": "text_delta", "contentIndex": 0, "delta": "world"},
	})
	s.event("message_end", map[string]any{
		"message": map[string]any{
			"role":       "assistant",
			"content":    []map[string]any{{"type": "text", "text": "Hello world"}},
			"stopReason": "stop",
			"timestamp":  float64(time.Now().UnixMilli()),
		},
	})
	s.event("turn_end", map[string]any{"toolResults": []any{}})
	s.event("agent_settled", map[string]any{"aborted": false})
	s.appendAssistant("Hello world", "stop")
}

func (s *piStub) recordCommandLog(command string) {
	path := os.Getenv("GO_WANT_PI_STUB_COMMAND_LOG")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.WriteString(command + "\n")
}

func (s *piStub) handleAbortRetry(record map[string]any) {
	s.recordCommandLog("abort_retry")
	s.respond(record["id"], "abort_retry", map[string]any{"status": "ok"})
}

func (s *piStub) handleAbort(record map[string]any) {
	s.recordCommandLog("abort")
	callback := s.pendingAbort
	s.pendingAbort = nil
	if callback != nil {
		callback()
	}
	s.respond(record["id"], "abort", nil)
}

func (s *piStub) handleUIResponse(record map[string]any) {
	requestID := stringValue(record, "id")
	fields := map[string]any{}
	for key, value := range record {
		if key == "type" || key == "id" {
			continue
		}
		fields[key] = value
	}
	if callback, ok := s.pendingConfirm[requestID]; ok {
		delete(s.pendingConfirm, requestID)
		callback(fields)
		return
	}
	if callback, ok := s.pendingSelect[requestID]; ok {
		delete(s.pendingSelect, requestID)
		callback(fields)
	}
}
