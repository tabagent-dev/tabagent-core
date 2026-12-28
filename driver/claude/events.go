package claude

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/claudebridge"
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
}

func newTurn(driver *Driver, turnID, sessionID string) *turn {
	return &turn{
		driver:    driver,
		id:        turnID,
		sessionID: sessionID,
		queue:     driverutil.NewEventQueue(),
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

func isTerminalEvent(eventType core.EventType) bool {
	switch eventType {
	case core.EventTurnCompleted, core.EventTurnCancelled, core.EventTurnFailed:
		return true
	default:
		return false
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

func (d *Driver) lookupTurn(sessionID, turnID string) *turn {
	d.mu.Lock()
	defer d.mu.Unlock()
	if turnID != "" {
		return d.active[turnID]
	}
	if sessionID != "" {
		return d.bySession[sessionID]
	}
	return nil
}

func (d *Driver) onEvent(event claudebridge.Event) {
	target := d.lookupTurn(event.SessionID, event.TurnID)
	if target == nil {
		return
	}
	target.gate.Lock()
	d.handleEventForTurn(target, event)
	target.gate.Unlock()
}

func (d *Driver) handleEventForTurn(target *turn, event claudebridge.Event) {
	switch strings.ToLower(strings.TrimSpace(event.Type)) {
	case "text_delta":
		target.emitText(firstNonEmpty(event.Text, event.Delta))
	case "reasoning_delta":
		target.emitReasoning(firstNonEmpty(event.Reasoning, event.Text))
	case "tool_started":
		d.emitToolEvent(target, event, core.EventToolStarted, "started")
	case "tool_progress":
		d.emitToolEvent(target, event, core.EventToolProgress, "running")
	case "tool_completed":
		d.emitToolEvent(target, event, core.EventToolCompleted, "completed")
	case "approval_required":
		d.emitApprovalRequest(target, event)
	case "question_required":
		d.emitQuestionRequest(target, event)
	case "turn_completed":
		d.handleTurnCompleted(target, event)
	}
}

func (d *Driver) emitToolEvent(target *turn, event claudebridge.Event, eventType core.EventType, defaultStatus string) {
	status := firstNonEmpty(event.Status, defaultStatus)
	tool := &core.ToolEvent{
		ID:       event.ToolCallID,
		Name:     firstNonEmpty(event.Tool, "tool"),
		Status:   status,
		Output:   firstNonEmpty(event.Output, event.Message),
		Message:  firstNonEmpty(event.Message, event.Output),
		ExitCode: event.ExitCode,
		IsError:  event.IsError || strings.EqualFold(status, "failed") || strings.EqualFold(status, "error"),
	}
	if event.Command != "" {
		tool.Input = map[string]any{"command": event.Command}
	}
	target.emitEvent(eventType, func(coreEvent *core.Event) {
		coreEvent.ItemID = event.ToolCallID
		coreEvent.Tool = tool
	})
}

func (d *Driver) handleTurnCompleted(target *turn, event claudebridge.Event) {
	switch strings.ToLower(strings.TrimSpace(event.Status)) {
	case "cancelled", "canceled", "interrupted":
		target.emitTerminal(core.EventTurnCancelled, event.Text, nil)
	case "failed", "error":
		message := firstNonEmpty(event.Error, event.Message, "turn failed")
		target.emitTerminal(core.EventTurnFailed, event.Text, errors.New(message))
	default:
		target.emitCompleted(event.Text)
	}
	d.detachTurn(target)
	target.queue.Finish(nil)
}

func (d *Driver) emitApprovalRequest(target *turn, event claudebridge.Event) {
	rawOptions := event.Options
	if len(rawOptions) == 0 {
		rawOptions = []string{"allow", "deny"}
	}
	available := make(map[core.ApprovalDecision]bool, len(rawOptions))
	options := make([]core.ApprovalDecision, 0, len(rawOptions))
	for _, raw := range rawOptions {
		decision, ok := decisionFromWire(raw)
		if !ok || available[decision] {
			continue
		}
		available[decision] = true
		options = append(options, decision)
	}
	d.mu.Lock()
	d.pendingApprovals[event.RequestID] = &pendingApproval{available: available, turnID: target.id}
	d.mu.Unlock()
	approval := &core.ApprovalRequest{
		ID:        event.RequestID,
		SessionID: target.sessionID,
		TurnID:    target.id,
		ItemID:    firstNonEmpty(event.ToolCallID, event.RequestID),
		Tool:      firstNonEmpty(event.Tool, "tool"),
		Command:   event.Command,
		Reason:    event.Reason,
		Options:   options,
	}
	emitted := target.emitEvent(core.EventApprovalRequired, func(coreEvent *core.Event) {
		coreEvent.ItemID = approval.ItemID
		coreEvent.Approval = approval
	})
	if !emitted {
		d.mu.Lock()
		delete(d.pendingApprovals, event.RequestID)
		d.mu.Unlock()
	}
}

func (d *Driver) emitQuestionRequest(target *turn, event claudebridge.Event) {
	d.mu.Lock()
	d.pendingQuestions[event.RequestID] = &pendingQuestion{turnID: target.id}
	d.mu.Unlock()
	items := make([]core.QuestionItem, 0, len(event.Questions))
	for _, raw := range event.Questions {
		options := make([]core.QuestionOption, 0, len(raw.Options))
		for _, option := range raw.Options {
			options = append(options, core.QuestionOption{
				Label:       option.Label,
				Value:       option.Value,
				Description: option.Description,
			})
		}
		items = append(items, core.QuestionItem{
			ID:          raw.ID,
			Header:      raw.Header,
			Question:    raw.Question,
			Options:     options,
			Multiple:    raw.Multiple,
			AllowCustom: raw.AllowCustom,
		})
	}
	question := &core.QuestionRequest{
		ID:        event.RequestID,
		SessionID: target.sessionID,
		TurnID:    target.id,
		Items:     items,
	}
	emitted := target.emitEvent(core.EventQuestionRequired, func(coreEvent *core.Event) {
		coreEvent.ItemID = event.RequestID
		coreEvent.Question = question
	})
	if !emitted {
		d.mu.Lock()
		delete(d.pendingQuestions, event.RequestID)
		d.mu.Unlock()
	}
}

func (d *Driver) onTerminal(err error) {
	wrapped := driverutil.TerminalError(driverName, "stream.Next", err)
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
