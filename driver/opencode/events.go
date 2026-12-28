package opencode

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/opencodehttp"
)

type turn struct {
	driver    *Driver
	id        string
	sessionID string
	queue     *driverutil.EventQueue

	gate     sync.Mutex
	mu       sync.Mutex
	seq      int64
	text     strings.Builder
	terminal bool
	closed   bool
	tools    map[string]string
}

func newTurn(driver *Driver, turnID, sessionID string) *turn {
	return &turn{
		driver:    driver,
		id:        turnID,
		sessionID: sessionID,
		queue:     driverutil.NewEventQueue(),
		tools:     make(map[string]string),
	}
}

func (t *turn) markClosed() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
}

func (t *turn) nextEventLocked(eventType core.EventType) core.Event {
	t.seq++
	return core.Event{
		Type:      eventType,
		SessionID: t.sessionID,
		TurnID:    t.id,
		Sequence:  t.seq,
		Timestamp: time.Now(),
	}
}

func (t *turn) emitEvent(eventType core.EventType, apply func(*core.Event)) bool {
	t.mu.Lock()
	if t.closed || t.terminal {
		t.mu.Unlock()
		return false
	}
	event := t.nextEventLocked(eventType)
	if apply != nil {
		apply(&event)
	}
	if isTerminalEvent(event.Type) {
		t.terminal = true
	}
	t.mu.Unlock()
	t.queue.Push(event)
	return true
}

func (t *turn) emitText(delta string) {
	if delta == "" {
		return
	}
	t.mu.Lock()
	if t.closed || t.terminal {
		t.mu.Unlock()
		return
	}
	t.text.WriteString(delta)
	event := t.nextEventLocked(core.EventTextDelta)
	event.Text = delta
	t.mu.Unlock()
	t.queue.Push(event)
}

func (t *turn) emitReasoning(delta string) {
	if delta == "" {
		return
	}
	t.mu.Lock()
	if t.closed || t.terminal {
		t.mu.Unlock()
		return
	}
	event := t.nextEventLocked(core.EventReasoningDelta)
	event.Reasoning = delta
	t.mu.Unlock()
	t.queue.Push(event)
}

func (t *turn) emitCompleted(fallbackText string) bool {
	t.mu.Lock()
	if t.closed || t.terminal {
		t.mu.Unlock()
		return false
	}
	text := t.text.String()
	if text == "" {
		text = fallbackText
	}
	event := t.nextEventLocked(core.EventTurnCompleted)
	event.Text = text
	t.terminal = true
	t.mu.Unlock()
	t.queue.Push(event)
	return true
}

func (t *turn) emitTerminal(eventType core.EventType, text string, cause error) bool {
	t.mu.Lock()
	if t.closed || t.terminal {
		t.mu.Unlock()
		return false
	}
	event := t.nextEventLocked(eventType)
	event.Text = text
	event.Err = cause
	t.terminal = true
	t.mu.Unlock()
	t.queue.Push(event)
	return true
}

func (t *turn) rememberTool(id, name string) {
	if id == "" || name == "" {
		return
	}
	t.mu.Lock()
	t.tools[id] = name
	t.mu.Unlock()
}

func (t *turn) toolName(id, fallback string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if name := t.tools[id]; name != "" {
		return name
	}
	if fallback != "" {
		return fallback
	}
	return "tool"
}

func isTerminalEvent(eventType core.EventType) bool {
	switch eventType {
	case core.EventTurnCompleted, core.EventTurnCancelled, core.EventTurnFailed:
		return true
	default:
		return false
	}
}

func decodeEventData[T any](raw json.RawMessage) (T, bool) {
	var out T
	if len(raw) == 0 {
		return out, false
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, false
	}
	return out, true
}

func (d *Driver) onEvent(event opencodehttp.Event) {
	switch event.Type {
	case "permission.asked":
		d.onPermissionAsked(event)
	case "form.created":
		d.onFormCreated(event)
	default:
		d.onSessionEvent(event)
	}
}

func (d *Driver) targetForSession(sessionID string) *turn {
	d.mu.Lock()
	defer d.mu.Unlock()
	if sessionID == "" {
		return nil
	}
	return d.bySession[sessionID]
}

func (d *Driver) onSessionEvent(event opencodehttp.Event) {
	switch event.Type {
	case "server.connected", "session.execution.started", "session.step.started",
		"session.step.first-token", "session.step.streamed", "session.instructions.updated",
		"session.inbox.enqueued", "session.inbox.delivered", "session.text.started",
		"session.text.ended", "session.reasoning.started", "session.reasoning.ended",
		"session.tool.input.ended", "session.tool.durable", "session.usage.updated":
		return
	case "session.text.delta":
		data, ok := decodeEventData[struct {
			SessionID string `json:"sessionID"`
			Delta     string `json:"delta"`
		}](event.Data)
		if !ok {
			return
		}
		if target := d.targetForSession(data.SessionID); target != nil {
			target.gate.Lock()
			target.emitText(data.Delta)
			target.gate.Unlock()
		}
	case "session.reasoning.delta":
		data, ok := decodeEventData[struct {
			SessionID string `json:"sessionID"`
			Delta     string `json:"delta"`
		}](event.Data)
		if !ok {
			return
		}
		if target := d.targetForSession(data.SessionID); target != nil {
			target.gate.Lock()
			target.emitReasoning(data.Delta)
			target.gate.Unlock()
		}
	case "session.tool.input.started":
		d.onToolStarted(event)
	case "session.tool.input.delta", "session.tool.called", "session.tool.progress":
		d.onToolProgress(event)
	case "session.tool.success":
		d.onToolCompleted(event, false)
	case "session.tool.failed":
		d.onToolCompleted(event, true)
	case "session.execution.succeeded":
		d.onExecutionTerminal(event, core.EventTurnCompleted)
	case "session.execution.failed":
		d.onExecutionFailed(event)
	case "session.execution.interrupted":
		d.onExecutionTerminal(event, core.EventTurnCancelled)
	}
}

func (d *Driver) onToolStarted(event opencodehttp.Event) {
	data, ok := decodeEventData[struct {
		SessionID string `json:"sessionID"`
		ID        string `json:"id"`
		Name      string `json:"name"`
	}](event.Data)
	if !ok {
		return
	}
	target := d.targetForSession(data.SessionID)
	if target == nil {
		return
	}
	target.gate.Lock()
	defer target.gate.Unlock()
	target.rememberTool(data.ID, data.Name)
	tool := &core.ToolEvent{ID: data.ID, Name: data.Name, Status: "started"}
	target.emitEvent(core.EventToolStarted, func(coreEvent *core.Event) {
		coreEvent.ItemID = data.ID
		coreEvent.Tool = tool
	})
}

func (d *Driver) onToolProgress(event opencodehttp.Event) {
	data, ok := decodeEventData[struct {
		SessionID string          `json:"sessionID"`
		ID        string          `json:"id"`
		Delta     string          `json:"delta"`
		Input     json.RawMessage `json:"input"`
		Executed  bool            `json:"executed"`
	}](event.Data)
	if !ok {
		return
	}
	target := d.targetForSession(data.SessionID)
	if target == nil {
		return
	}
	target.gate.Lock()
	defer target.gate.Unlock()
	tool := &core.ToolEvent{
		ID:      data.ID,
		Name:    target.toolName(data.ID, ""),
		Status:  "running",
		Output:  data.Delta,
		Message: data.Delta,
	}
	if len(data.Input) > 0 {
		var input map[string]any
		if err := json.Unmarshal(data.Input, &input); err == nil {
			tool.Input = input
		}
	}
	target.emitEvent(core.EventToolProgress, func(coreEvent *core.Event) {
		coreEvent.ItemID = data.ID
		coreEvent.Tool = tool
	})
}

func toolContentText(content []opencodehttp.ContentBlock) string {
	parts := make([]string, 0, len(content))
	for _, block := range content {
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "")
}

func (d *Driver) onToolCompleted(event opencodehttp.Event, isError bool) {
	data, ok := decodeEventData[struct {
		SessionID string                        `json:"sessionID"`
		ID        string                        `json:"id"`
		Content   []opencodehttp.ContentBlock   `json:"content"`
		Error     *opencodehttp.StructuredError `json:"error"`
	}](event.Data)
	if !ok {
		return
	}
	target := d.targetForSession(data.SessionID)
	if target == nil {
		return
	}
	target.gate.Lock()
	defer target.gate.Unlock()
	message := toolContentText(data.Content)
	if data.Error != nil && data.Error.Message != "" {
		message = data.Error.Message
	}
	tool := &core.ToolEvent{
		ID:      data.ID,
		Name:    target.toolName(data.ID, ""),
		Status:  "completed",
		Output:  message,
		Message: message,
		IsError: isError,
	}
	if isError {
		tool.Status = "failed"
	}
	target.emitEvent(core.EventToolCompleted, func(coreEvent *core.Event) {
		coreEvent.ItemID = data.ID
		coreEvent.Tool = tool
	})
}

func (d *Driver) onExecutionTerminal(event opencodehttp.Event, eventType core.EventType) {
	data, ok := decodeEventData[struct {
		SessionID string `json:"sessionID"`
	}](event.Data)
	if !ok {
		return
	}
	target := d.targetForSession(data.SessionID)
	if target == nil {
		return
	}
	target.gate.Lock()
	switch eventType {
	case core.EventTurnCancelled:
		target.emitTerminal(eventType, "", nil)
	default:
		target.emitCompleted("")
	}
	d.finishTurn(target)
	target.gate.Unlock()
}

func (d *Driver) onExecutionFailed(event opencodehttp.Event) {
	data, ok := decodeEventData[struct {
		SessionID string                        `json:"sessionID"`
		Error     *opencodehttp.StructuredError `json:"error"`
	}](event.Data)
	if !ok {
		return
	}
	target := d.targetForSession(data.SessionID)
	if target == nil {
		return
	}
	message := "execution failed"
	if data.Error != nil && data.Error.Message != "" {
		message = data.Error.Message
	}
	target.gate.Lock()
	target.emitTerminal(core.EventTurnFailed, "", errors.New(message))
	d.finishTurn(target)
	target.gate.Unlock()
}

func decisionSet(decisions ...core.ApprovalDecision) ([]core.ApprovalDecision, map[core.ApprovalDecision]bool) {
	available := make(map[core.ApprovalDecision]bool, len(decisions))
	for _, decision := range decisions {
		available[decision] = true
	}
	return decisions, available
}

func (d *Driver) onPermissionAsked(event opencodehttp.Event) {
	data, ok := decodeEventData[struct {
		ID        string          `json:"id"`
		SessionID string          `json:"sessionID"`
		Action    string          `json:"action"`
		Resources []string        `json:"resources"`
		Save      json.RawMessage `json:"save"`
		Message   string          `json:"message"`
		Source    struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"source"`
	}](event.Data)
	if !ok {
		return
	}
	target := d.targetForSession(data.SessionID)
	if target == nil {
		return
	}
	sessionID := data.SessionID
	if sessionID == "" {
		sessionID = target.sessionID
	}
	decisions := []core.ApprovalDecision{core.ApprovalAllow, core.ApprovalDeny}
	if alwaysAllowed := len(data.Save) == 0 || string(data.Save) == "null"; alwaysAllowed {
		decisions = append(decisions, core.ApprovalAlways)
	} else {
		var save []string
		if err := json.Unmarshal(data.Save, &save); err != nil || len(save) > 0 {
			decisions = append(decisions, core.ApprovalAlways)
		}
	}
	options, available := decisionSet(decisions...)
	d.mu.Lock()
	d.pendingApprovals[data.ID] = &pendingApproval{available: available, sessionID: sessionID, turnID: target.id}
	d.mu.Unlock()
	approval := &core.ApprovalRequest{
		ID:        data.ID,
		SessionID: sessionID,
		TurnID:    target.id,
		ItemID:    firstNonEmpty(data.Source.ID, data.ID),
		Tool:      firstNonEmpty(data.Action, "tool"),
		Command:   strings.Join(data.Resources, " "),
		Reason:    data.Message,
		Options:   options,
	}
	target.gate.Lock()
	emitted := target.emitEvent(core.EventApprovalRequired, func(coreEvent *core.Event) {
		coreEvent.ItemID = approval.ItemID
		coreEvent.Approval = approval
	})
	target.gate.Unlock()
	if !emitted {
		d.mu.Lock()
		delete(d.pendingApprovals, data.ID)
		d.mu.Unlock()
	}
}

func (d *Driver) onFormCreated(event opencodehttp.Event) {
	data, ok := decodeEventData[struct {
		Form struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionID"`
			Title     string `json:"title"`
			Fields    []struct {
				Key         string `json:"key"`
				Title       string `json:"title"`
				Description string `json:"description"`
				Type        string `json:"type"`
				Required    bool   `json:"required"`
				Custom      bool   `json:"custom"`
				Options     []struct {
					Value       string `json:"value"`
					Label       string `json:"label"`
					Description string `json:"description"`
				} `json:"options"`
			} `json:"fields"`
		} `json:"form"`
	}](event.Data)
	if !ok {
		return
	}
	sessionID := data.Form.SessionID
	target := d.targetForSession(sessionID)
	if target == nil {
		return
	}
	items := make([]core.QuestionItem, 0, len(data.Form.Fields))
	fieldTypes := make(map[string]string, len(data.Form.Fields))
	for _, field := range data.Form.Fields {
		options := make([]core.QuestionOption, 0, len(field.Options))
		for _, option := range field.Options {
			options = append(options, core.QuestionOption{
				Label:       option.Label,
				Value:       option.Value,
				Description: option.Description,
			})
		}
		fieldTypes[field.Key] = field.Type
		items = append(items, core.QuestionItem{
			ID:          field.Key,
			Header:      firstNonEmpty(field.Title, field.Key),
			Question:    firstNonEmpty(field.Title, field.Description, field.Key),
			Options:     options,
			Multiple:    field.Type == "multiselect",
			AllowCustom: field.Custom,
		})
	}
	d.mu.Lock()
	d.pendingQuestions[data.Form.ID] = &pendingQuestion{
		sessionID:  sessionID,
		formID:     data.Form.ID,
		turnID:     target.id,
		fieldTypes: fieldTypes,
	}
	d.mu.Unlock()
	question := &core.QuestionRequest{
		ID:        data.Form.ID,
		SessionID: sessionID,
		TurnID:    target.id,
		Items:     items,
	}
	target.gate.Lock()
	emitted := target.emitEvent(core.EventQuestionRequired, func(coreEvent *core.Event) {
		coreEvent.ItemID = data.Form.ID
		coreEvent.Question = question
	})
	target.gate.Unlock()
	if !emitted {
		d.mu.Lock()
		delete(d.pendingQuestions, data.Form.ID)
		d.mu.Unlock()
	}
}

func (d *Driver) failTurn(target *turn, err error) {
	target.mu.Lock()
	alreadyClosed := target.closed || target.terminal
	if !alreadyClosed {
		target.closed = true
	}
	target.mu.Unlock()
	d.detachTurn(target)
	if !alreadyClosed {
		target.queue.Finish(err)
	}
}

func (d *Driver) finishTurn(target *turn) {
	d.detachTurn(target)
	target.queue.Finish(nil)
}

func (d *Driver) detachTurn(target *turn) {
	d.mu.Lock()
	if d.active[target.id] == target {
		delete(d.active, target.id)
	}
	if d.bySession[target.sessionID] == target {
		delete(d.bySession, target.sessionID)
	}
	for id, pending := range d.pendingApprovals {
		if pending.turnID == target.id {
			delete(d.pendingApprovals, id)
		}
	}
	for id, pending := range d.pendingQuestions {
		if pending.turnID == target.id {
			delete(d.pendingQuestions, id)
		}
	}
	d.mu.Unlock()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func (d *Driver) onSSEError(err error) {
	kind := core.KindUnavailable
	var malformed *opencodehttp.MalformedEventError
	if errors.As(err, &malformed) {
		kind = core.KindNativeFailure
	}
	wrapped := driverutil.OperationError(driverName, "stream.Next", kind, err)
	d.mu.Lock()
	d.terminalErr = wrapped
	turns := make([]*turn, 0, len(d.active))
	for _, target := range d.active {
		turns = append(turns, target)
	}
	d.active = make(map[string]*turn)
	d.bySession = make(map[string]*turn)
	d.pendingApprovals = make(map[string]*pendingApproval)
	d.pendingQuestions = make(map[string]*pendingQuestion)
	d.mu.Unlock()
	for _, target := range turns {
		target.gate.Lock()
		target.markClosed()
		target.queue.Finish(wrapped)
		target.gate.Unlock()
	}
}
