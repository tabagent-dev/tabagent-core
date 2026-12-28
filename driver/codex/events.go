package codex

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/codexrpc"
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

func (t *turn) emitText(delta, itemID string) {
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
	event.ItemID = itemID
	event.Text = delta
	t.mu.Unlock()
	t.queue.Push(event)
}

func (t *turn) emitReasoning(delta, itemID string) {
	if delta == "" {
		return
	}
	t.mu.Lock()
	if t.closed || t.terminal {
		t.mu.Unlock()
		return
	}
	event := t.nextEventLocked(core.EventReasoningDelta)
	event.ItemID = itemID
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

func (d *Driver) onNotification(notification codexrpc.Notification) {
	d.mu.Lock()
	turn := d.active[notification.TurnID]
	if turn == nil && notification.ThreadID != "" {
		turn = d.bySession[notification.ThreadID]
	}
	if turn == nil {
		if d.pendingStarts > 0 && notification.TurnID != "" {
			d.early[notification.TurnID] = append(d.early[notification.TurnID], notification)
		}
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	turn.gate.Lock()
	d.handleNotificationForTurn(turn, notification)
	turn.gate.Unlock()
}

func (d *Driver) handleNotificationForTurn(t *turn, notification codexrpc.Notification) {
	switch notification.Method {
	case codexrpc.MethodAgentDelta:
		t.emitText(notification.Delta, notification.ItemID)
	case codexrpc.MethodReasoningDelta:
		t.emitReasoning(notification.Delta, notification.ItemID)
	case codexrpc.MethodItemStarted:
		d.handleItemStarted(t, notification)
	case codexrpc.MethodItemCompleted:
		d.handleItemCompleted(t, notification)
	case codexrpc.MethodCommandOutput:
		d.emitToolProgress(t, notification, notification.ItemID, "commandExecution", "running")
	case codexrpc.MethodToolProgress:
		d.emitToolProgress(t, notification, notification.ItemID, "mcpToolCall", "running")
	case codexrpc.MethodTurnPlanUpdated:
		d.handlePlanUpdated(t, notification)
	case codexrpc.MethodTurnCompleted:
		d.handleTurnCompleted(t, notification)
	case codexrpc.MethodTurnStarted:
		// TurnStarted is synthesized synchronously by Send.
	}
}

func (d *Driver) handleItemStarted(t *turn, notification codexrpc.Notification) {
	item := notification.Item
	if item == nil {
		return
	}
	lowerType := lowerDecision(item.Type)
	if lowerType == "agentmessage" || lowerType == "reasoning" || lowerType == "usermessage" {
		return
	}
	toolID := item.ID
	if toolID == "" {
		toolID = notification.ItemID
	}
	name := item.Name
	if name == "" {
		name = item.Type
	}
	status := item.Status
	if status == "" {
		status = "started"
	}
	tool := &core.ToolEvent{
		ID:       toolID,
		Name:     name,
		Status:   status,
		Output:   firstNonEmpty(item.Output, item.Text),
		Message:  item.Message,
		ExitCode: item.ExitCode,
	}
	if item.Command != "" {
		tool.Input = map[string]any{"command": item.Command}
	}
	t.emitEvent(core.EventToolStarted, func(event *core.Event) {
		event.ItemID = toolID
		event.Tool = tool
	})
}

func (d *Driver) handleItemCompleted(t *turn, notification codexrpc.Notification) {
	item := notification.Item
	if item == nil {
		return
	}
	lowerType := lowerDecision(item.Type)
	if lowerType == "agentmessage" || lowerType == "reasoning" || lowerType == "usermessage" {
		return
	}
	toolID := item.ID
	if toolID == "" {
		toolID = notification.ItemID
	}
	name := item.Name
	if name == "" {
		name = item.Type
	}
	status := item.Status
	if status == "" {
		status = "completed"
	}
	isError := lowerDecision(status) == "failed" || lowerDecision(status) == "error" || item.Error != ""
	tool := &core.ToolEvent{
		ID:       toolID,
		Name:     name,
		Status:   status,
		Output:   firstNonEmpty(item.Output, item.Text),
		Message:  firstNonEmpty(item.Error, item.Message),
		ExitCode: item.ExitCode,
		IsError:  isError,
	}
	t.emitEvent(core.EventToolCompleted, func(event *core.Event) {
		event.ItemID = toolID
		event.Tool = tool
	})
}

func (d *Driver) emitToolProgress(t *turn, notification codexrpc.Notification, itemID, name, status string) {
	text := firstNonEmpty(notification.Delta, notification.Text)
	tool := &core.ToolEvent{
		ID:      itemID,
		Name:    name,
		Status:  status,
		Output:  text,
		Message: text,
	}
	t.emitEvent(core.EventToolProgress, func(event *core.Event) {
		event.ItemID = itemID
		event.Tool = tool
	})
}

func (d *Driver) handlePlanUpdated(t *turn, notification codexrpc.Notification) {
	steps := make([]core.PlanStep, 0, len(notification.Plan))
	for _, step := range notification.Plan {
		steps = append(steps, core.PlanStep{ID: step.ID, Title: step.Title, Status: step.Status})
	}
	t.emitEvent(core.EventPlanUpdated, func(event *core.Event) {
		event.Plan = &core.PlanEvent{Steps: steps}
	})
}

func (d *Driver) handleTurnCompleted(t *turn, notification codexrpc.Notification) {
	switch lowerDecision(notification.Status) {
	case "cancelled", "canceled", "interrupted":
		t.emitTerminal(core.EventTurnCancelled, notification.Text, nil)
	case "failed", "error":
		cause := errors.New(notification.Error)
		if notification.Error == "" {
			cause = errors.New("turn failed")
		}
		t.emitTerminal(core.EventTurnFailed, notification.Text, cause)
	default:
		t.emitCompleted(notification.Text)
	}
	d.finishTurn(t)
}

func (d *Driver) onApprovalRequest(request codexrpc.ApprovalRequest) {
	d.mu.Lock()
	turn := d.active[request.TurnID]
	if turn == nil && request.ThreadID != "" {
		turn = d.bySession[request.ThreadID]
	}
	if turn == nil {
		if d.pendingStarts > 0 {
			d.earlyApprovals = append(d.earlyApprovals, request)
		}
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	turn.gate.Lock()
	d.storeAndEmitApproval(turn, request)
	turn.gate.Unlock()
}

func (d *Driver) storeAndEmitApproval(turn *turn, request codexrpc.ApprovalRequest) {
	available := make(map[string]bool, len(request.AvailableDecisions))
	options := make([]core.ApprovalDecision, 0, len(request.AvailableDecisions))
	seen := make(map[core.ApprovalDecision]bool)
	for _, native := range request.AvailableDecisions {
		lower := lowerDecision(strings.TrimSpace(native))
		available[lower] = true
		if decision, ok := approvalDecisionFromNative(lower); ok && !seen[decision] {
			seen[decision] = true
			options = append(options, decision)
		}
	}
	d.mu.Lock()
	client := d.client
	d.pendingApprovals[request.RequestID] = &pendingApproval{
		rawID:     request.RawID,
		available: available,
		turnID:    turn.id,
	}
	d.mu.Unlock()

	approval := &core.ApprovalRequest{
		ID:        request.RequestID,
		SessionID: turn.sessionID,
		TurnID:    turn.id,
		ItemID:    request.ItemID,
		Tool:      request.Tool,
		Command:   request.Command,
		Reason:    request.Reason,
		Options:   options,
		Details:   request.Details,
	}
	emitted := turn.emitEvent(core.EventApprovalRequired, func(event *core.Event) {
		event.ItemID = request.ItemID
		event.Approval = approval
	})
	if !emitted {
		d.mu.Lock()
		delete(d.pendingApprovals, request.RequestID)
		d.mu.Unlock()
		_ = client.Respond(request.RawID, map[string]any{"decision": "decline"})
	}
}

func approvalDecisionFromNative(native string) (core.ApprovalDecision, bool) {
	switch lowerDecision(native) {
	case "accept":
		return core.ApprovalAllow, true
	case "decline":
		return core.ApprovalDeny, true
	case "acceptforsession":
		return core.ApprovalAlways, true
	default:
		return "", false
	}
}

func takeEarlyApprovals(d *Driver, turn *turn) []codexrpc.ApprovalRequest {
	var matched []codexrpc.ApprovalRequest
	kept := d.earlyApprovals[:0]
	for _, request := range d.earlyApprovals {
		if request.TurnID == turn.id || (request.TurnID == "" && request.ThreadID == turn.sessionID) {
			matched = append(matched, request)
			continue
		}
		kept = append(kept, request)
	}
	d.earlyApprovals = kept
	return matched
}

func (d *Driver) onQuestionRequest(request codexrpc.QuestionRequest) {
	d.mu.Lock()
	turn := d.active[request.TurnID]
	if turn == nil && request.ThreadID != "" {
		turn = d.bySession[request.ThreadID]
	}
	if turn == nil {
		if d.pendingStarts > 0 {
			d.earlyQuestions = append(d.earlyQuestions, request)
		}
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()
	turn.gate.Lock()
	d.storeAndEmitQuestion(turn, request)
	turn.gate.Unlock()
}

func (d *Driver) storeAndEmitQuestion(turn *turn, request codexrpc.QuestionRequest) {
	d.mu.Lock()
	client := d.client
	d.pendingQuestions[request.RequestID] = &pendingQuestion{
		rawID:  request.RawID,
		turnID: turn.id,
	}
	d.mu.Unlock()

	items := make([]core.QuestionItem, 0, len(request.Questions))
	for _, question := range request.Questions {
		options := make([]core.QuestionOption, 0, len(question.Options))
		for _, option := range question.Options {
			options = append(options, core.QuestionOption{
				Label:       option.Label,
				Value:       option.Value,
				Description: option.Description,
			})
		}
		items = append(items, core.QuestionItem{
			ID:          question.ID,
			Header:      question.Header,
			Question:    question.Question,
			Options:     options,
			Multiple:    question.Multiple,
			AllowCustom: question.AllowCustom,
		})
	}
	coreRequest := &core.QuestionRequest{
		ID:        request.RequestID,
		SessionID: turn.sessionID,
		TurnID:    turn.id,
		Items:     items,
	}
	emitted := turn.emitEvent(core.EventQuestionRequired, func(event *core.Event) {
		event.ItemID = request.ItemID
		event.Question = coreRequest
	})
	if !emitted {
		d.mu.Lock()
		delete(d.pendingQuestions, request.RequestID)
		d.mu.Unlock()
		_ = client.Respond(request.RawID, map[string]any{"answers": map[string][]string{}})
	}
}

func takeEarlyQuestions(d *Driver, turn *turn) []codexrpc.QuestionRequest {
	var matched []codexrpc.QuestionRequest
	kept := d.earlyQuestions[:0]
	for _, request := range d.earlyQuestions {
		if request.TurnID == turn.id || (request.TurnID == "" && request.ThreadID == turn.sessionID) {
			matched = append(matched, request)
			continue
		}
		kept = append(kept, request)
	}
	d.earlyQuestions = kept
	return matched
}

func (d *Driver) onTerminal(err error) {
	wrapped := driverutil.TerminalError(driverName, "stream.Next", err)
	d.mu.Lock()
	d.terminalErr = wrapped
	turns := make([]*turn, 0, len(d.active))
	for _, turn := range d.active {
		turns = append(turns, turn)
	}
	d.active = make(map[string]*turn)
	d.bySession = make(map[string]*turn)
	d.pendingApprovals = make(map[string]*pendingApproval)
	d.pendingQuestions = make(map[string]*pendingQuestion)
	d.early = make(map[string][]codexrpc.Notification)
	d.earlyApprovals = nil
	d.earlyQuestions = nil
	d.mu.Unlock()
	for _, turn := range turns {
		turn.mu.Lock()
		turn.closed = true
		turn.mu.Unlock()
		turn.queue.Finish(wrapped)
	}
}

func (d *Driver) finishTurn(t *turn) {
	d.detachTurn(t)
	t.queue.Finish(nil)
}

func (d *Driver) detachTurn(t *turn) {
	d.mu.Lock()
	if d.active[t.id] == t {
		delete(d.active, t.id)
	}
	if d.bySession[t.sessionID] == t {
		delete(d.bySession, t.sessionID)
	}
	for id, pending := range d.pendingApprovals {
		if pending.turnID == t.id {
			delete(d.pendingApprovals, id)
		}
	}
	for id, pending := range d.pendingQuestions {
		if pending.turnID == t.id {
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
