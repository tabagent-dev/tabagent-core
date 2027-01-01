package acp

import (
	"encoding/json"
	"strings"
)

const maxHistoryToolBindings = 256

type historySourceEnvelope struct {
	Method string `json:"method"`
	Params struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
		Meta      historyMeta     `json:"_meta"`
	} `json:"params"`
	SessionUpdate string `json:"sessionUpdate"`
}

type historyMeta struct {
	PromptID      string `json:"promptId"`
	PromptIDSnake string `json:"prompt_id"`
}

type historyStopFields struct {
	StopReason      string `json:"stopReason"`
	StopReasonSnake string `json:"stop_reason"`
	PromptID        string `json:"promptId"`
	PromptIDSnake   string `json:"prompt_id"`
}

func historyRecordsToPage(sessionID string, records []json.RawMessage) (HistoryPage, error) {
	builder := newHistoryTurnBuilder(sessionID)
	for _, raw := range records {
		update, promptID, stopReason, ok := decodeHistoryRecord(sessionID, raw)
		if !ok {
			continue
		}
		builder.accept(update, promptID, stopReason)
	}
	return HistoryPage{Turns: builder.turns}, nil
}

func decodeHistoryRecord(sessionID string, raw json.RawMessage) (Update, string, string, bool) {
	var envelope historySourceEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Update{}, "", "", false
	}
	method := strings.TrimSpace(envelope.Method)
	switch method {
	case MethodSessionUpdate, MethodSessionUpdateExt:
		return decodeHistoryUpdate(sessionID, envelope.Params.SessionID, envelope.Params.Update, envelope.Params.Meta)
	case "":
		if strings.TrimSpace(envelope.SessionUpdate) == "" {
			return Update{}, "", "", false
		}
		return decodeHistoryUpdate(sessionID, sessionID, raw, historyMeta{})
	default:
		return Update{}, "", "", false
	}
}

func decodeHistoryUpdate(sessionID, sourceSession string, raw json.RawMessage, meta historyMeta) (Update, string, string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return Update{}, "", "", false
	}
	sourceSession = strings.TrimSpace(sourceSession)
	if sourceSession != "" && sourceSession != sessionID {
		return Update{}, "", "", false
	}
	update := parseUpdate(sessionID, raw)
	var fields historyStopFields
	_ = json.Unmarshal(raw, &fields)
	promptID := firstNonEmpty(meta.PromptID, meta.PromptIDSnake, fields.PromptID, fields.PromptIDSnake)
	stopReason := firstNonEmpty(fields.StopReason, fields.StopReasonSnake)
	return update, promptID, stopReason, update.Kind != ""
}

type historyTurnBuilder struct {
	sessionID string
	turns     []HistoryTurn
	current   *HistoryTurn
	assistant bool
	tools     map[int]string
}

func newHistoryTurnBuilder(sessionID string) *historyTurnBuilder {
	return &historyTurnBuilder{sessionID: sessionID}
}

func (b *historyTurnBuilder) accept(update Update, promptID, stopReason string) {
	switch strings.ToLower(strings.TrimSpace(update.Kind)) {
	case "user_message_chunk":
		b.beginUser(promptID, update.Text)
	case "agent_message_chunk":
		b.ensure(promptID)
		b.assistant = true
		b.addText("assistant", "message", update.Text)
	case "agent_thought_chunk":
		b.ensure(promptID)
		b.assistant = true
		b.addText("assistant", "reasoning", update.Text)
	case "tool_call", "tool_call_delta_chunk", "tool_call_update":
		b.ensure(promptID)
		b.assistant = true
		b.bindTool(&update)
		b.addTool(update)
	case "turn_completed":
		b.finishTurn(promptID, stopReason)
	}
}

func (b *historyTurnBuilder) beginUser(promptID, text string) {
	if b.current == nil || b.assistant || (promptID != "" && b.current.ID != promptID) {
		b.start(promptID)
	} else if promptID != "" && strings.HasPrefix(b.current.ID, "turn-") {
		b.current.ID = promptID
	}
	if text == "" {
		return
	}
	b.current.Prompt += text
	b.addText("user", "message", text)
}

func (b *historyTurnBuilder) ensure(promptID string) {
	if b.current == nil {
		b.start(promptID)
		return
	}
	if promptID != "" && b.current.ID != promptID && (!strings.HasPrefix(b.current.ID, "turn-") || b.assistant) {
		b.start(promptID)
		return
	}
	if promptID != "" && strings.HasPrefix(b.current.ID, "turn-") {
		b.current.ID = promptID
	}
}

func (b *historyTurnBuilder) start(promptID string) {
	id := promptID
	if id == "" {
		id = fmtTurnID(len(b.turns) + 1)
	}
	b.turns = append(b.turns, HistoryTurn{
		ID:        id,
		SessionID: b.sessionID,
		Status:    "completed",
	})
	b.current = &b.turns[len(b.turns)-1]
	b.assistant = false
	b.tools = nil
}

func fmtTurnID(index int) string {
	return "turn-" + itoa(index)
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	pos := len(digits)
	for value > 0 {
		pos--
		digits[pos] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[pos:])
}

func (b *historyTurnBuilder) finishTurn(promptID, stopReason string) {
	b.ensure(promptID)
	if b.current == nil {
		return
	}
	b.current.Status = historyStopStatus(stopReason)
}

func historyStopStatus(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "", "end_turn", "completed", "complete", "success":
		return "completed"
	case "cancelled", "canceled", "interrupted":
		return "cancelled"
	case "failed", "failure", "error":
		return "failed"
	default:
		return "completed"
	}
}

func (b *historyTurnBuilder) addText(role, kind, text string) {
	if text == "" || b.current == nil {
		return
	}
	items := b.current.Items
	if n := len(items); n > 0 {
		last := &items[n-1]
		if last.Kind == kind && last.Role == role && last.ID == "" {
			last.Text += text
			b.current.Items = items
			return
		}
	}
	b.current.Items = append(items, HistoryItem{
		Kind: kind, Role: role, Text: text, Status: "completed",
	})
}

func (b *historyTurnBuilder) bindTool(update *Update) {
	if update.HasToolIndex && update.ToolCallID != "" {
		b.rememberTool(update.ToolIndex, update.ToolCallID)
		return
	}
	if update.ToolCallID == "" && update.HasToolIndex {
		if id, ok := b.tools[update.ToolIndex]; ok {
			update.ToolCallID = id
		}
	}
}

func (b *historyTurnBuilder) rememberTool(index int, id string) {
	if b.tools == nil {
		b.tools = map[int]string{}
	}
	if _, exists := b.tools[index]; !exists && len(b.tools) >= maxHistoryToolBindings {
		return
	}
	b.tools[index] = id
}

func (b *historyTurnBuilder) addTool(update Update) {
	if b.current == nil {
		return
	}
	name := firstNonEmpty(update.ToolName, "tool")
	for i := range b.current.Items {
		item := &b.current.Items[i]
		if item.Kind == "tool" && update.ToolCallID != "" && item.ID == update.ToolCallID {
			if update.ToolName != "" {
				item.Tool = update.ToolName
			}
			if update.Status != "" {
				item.Status = update.Status
			}
			item.Text += update.Text
			return
		}
	}
	status := update.Status
	if status == "" {
		status = "in_progress"
	}
	b.current.Items = append(b.current.Items, HistoryItem{
		ID: update.ToolCallID, Kind: "tool", Tool: name, Text: update.Text, Status: status,
	})
}
