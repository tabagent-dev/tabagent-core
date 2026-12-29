package pi

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/pirpc"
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
	retrying bool
	stopMode string
	stopErr  string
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

func (t *turn) setRetrying(retrying bool) {
	t.mu.Lock()
	t.retrying = retrying
	t.mu.Unlock()
}

func (t *turn) isRetrying() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.retrying
}

func (t *turn) setAssistantResult(stopReason, errorMessage string) {
	t.mu.Lock()
	t.stopMode = stopReason
	t.stopErr = errorMessage
	t.mu.Unlock()
}

func (t *turn) assistantResult() (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopMode, t.stopErr
}

func isTerminalEvent(eventType core.EventType) bool {
	switch eventType {
	case core.EventTurnCompleted, core.EventTurnCancelled, core.EventTurnFailed:
		return true
	default:
		return false
	}
}

func terminalError(err error) error {
	kind := core.KindUnavailable
	var malformed *pirpc.MalformedFrameError
	if errors.As(err, &malformed) {
		kind = core.KindNativeFailure
	}
	return core.WrapError(err, kind, driverName, "stream.Next")
}

func promptError(err error) error {
	var cmdErr *pirpc.CommandError
	if errors.As(err, &cmdErr) {
		return driverutil.OperationError(driverName, "stream.Next", core.KindNativeFailure, err)
	}
	return terminalError(err)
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

func (d *Driver) onEvent(event pirpc.Event) {
	target := d.activeTurn()
	if target == nil {
		return
	}
	target.gate.Lock()
	d.handleEventForTurn(target, event)
	target.gate.Unlock()
}

func (d *Driver) handleEventForTurn(target *turn, event pirpc.Event) {
	switch strings.ToLower(strings.TrimSpace(event.Type)) {
	case "message_update":
		d.handleMessageUpdate(target, event)
	case "message_end":
		if event.Message != nil && event.Message.Role == "assistant" {
			target.setAssistantResult(event.Message.StopReason, event.Message.ErrorMessage)
		}
	case "tool_execution_start":
		d.emitToolStarted(target, event)
	case "tool_execution_update":
		d.emitToolProgress(target, event)
	case "tool_execution_end":
		d.emitToolCompleted(target, event)
	case "agent_end":
		if event.WillRetry {
			target.setRetrying(true)
		}
	case "auto_retry_start":
		target.setRetrying(true)
	case "auto_retry_end":
		target.setRetrying(false)
	case "agent_settled":
		target.setRetrying(false)
		d.handleAgentSettled(target, event)
	}
}

func (d *Driver) handleMessageUpdate(target *turn, event pirpc.Event) {
	update := event.AssistantMessageEvent
	if update == nil {
		return
	}
	switch strings.ToLower(update.Type) {
	case "text_delta":
		target.emitText(update.Delta)
	case "thinking_delta":
		target.emitReasoning(update.Delta)
	}
}

func (d *Driver) emitToolStarted(target *turn, event pirpc.Event) {
	tool := &core.ToolEvent{
		ID:     event.ToolCallID,
		Name:   firstNonEmpty(event.ToolName, "tool"),
		Status: "started",
		Input:  event.Args,
	}
	target.emitEvent(core.EventToolStarted, func(coreEvent *core.Event) {
		coreEvent.ItemID = event.ToolCallID
		coreEvent.Tool = tool
	})
}

func (d *Driver) emitToolProgress(target *turn, event pirpc.Event) {
	text := extractRawContentText(event.PartialResult)
	tool := &core.ToolEvent{
		ID:      event.ToolCallID,
		Name:    firstNonEmpty(event.ToolName, "tool"),
		Status:  "running",
		Output:  text,
		Message: text,
		Input:   event.Args,
	}
	target.emitEvent(core.EventToolProgress, func(coreEvent *core.Event) {
		coreEvent.ItemID = event.ToolCallID
		coreEvent.Tool = tool
	})
}

func (d *Driver) emitToolCompleted(target *turn, event pirpc.Event) {
	text := extractRawContentText(event.Result)
	status := "completed"
	if event.IsError {
		status = "failed"
	}
	tool := &core.ToolEvent{
		ID:      event.ToolCallID,
		Name:    firstNonEmpty(event.ToolName, "tool"),
		Status:  status,
		Output:  text,
		Message: text,
		Input:   event.Args,
		IsError: event.IsError,
	}
	target.emitEvent(core.EventToolCompleted, func(coreEvent *core.Event) {
		coreEvent.ItemID = event.ToolCallID
		coreEvent.Tool = tool
	})
}

func (d *Driver) handleAgentSettled(target *turn, event pirpc.Event) {
	stopMode, stopErr := target.assistantResult()
	aborted := event.Aborted || strings.EqualFold(stopMode, "aborted")
	switch {
	case aborted:
		target.emitTerminal(core.EventTurnCancelled, "", nil)
	case strings.EqualFold(stopMode, "error"):
		message := firstNonEmpty(stopErr, "agent run failed")
		target.emitTerminal(core.EventTurnFailed, "", errors.New(message))
	default:
		target.emitCompleted("")
	}
	d.finishTurn(target)
}

func extractRawContentText(raw json.RawMessage) string {
	return extractRawContentTextDepth(raw, 0)
}

func extractRawContentTextDepth(raw json.RawMessage, depth int) string {
	if len(raw) == 0 || depth > 3 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var merged strings.Builder
		for _, block := range blocks {
			merged.WriteString(extractBlockText(block))
		}
		return merged.String()
	}
	var wrapper struct {
		Content json.RawMessage `json:"content"`
		Text    string          `json:"text"`
	}
	if err := json.Unmarshal(raw, &wrapper); err == nil {
		if len(wrapper.Content) > 0 {
			return extractRawContentTextDepth(wrapper.Content, depth+1)
		}
		return wrapper.Text
	}
	return ""
}

func extractBlockText(raw json.RawMessage) string {
	var block struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	}
	if err := json.Unmarshal(raw, &block); err != nil {
		return ""
	}
	switch block.Type {
	case "thinking":
		return block.Thinking
	default:
		return block.Text
	}
}

func (d *Driver) onUIRequest(request pirpc.UIRequest) {
	target := d.activeTurn()
	if target == nil {
		return
	}
	target.gate.Lock()
	defer target.gate.Unlock()
	switch strings.ToLower(strings.TrimSpace(request.Method)) {
	case "confirm":
		d.emitConfirmRequest(target, request)
	case "select":
		d.emitSelectRequest(target, request)
	case "input", "editor":
		d.emitInputRequest(target, request)
	}
}

func (d *Driver) emitConfirmRequest(target *turn, request pirpc.UIRequest) {
	options, available := decisionSet(core.ApprovalAllow, core.ApprovalDeny)
	d.mu.Lock()
	d.pendingApprovals[request.ID] = &pendingApproval{available: available, turnID: target.id}
	d.mu.Unlock()
	approval := &core.ApprovalRequest{
		ID:        request.ID,
		SessionID: target.sessionID,
		TurnID:    target.id,
		ItemID:    request.ID,
		Tool:      firstNonEmpty(request.Title, "confirm"),
		Command:   request.Message,
		Reason:    request.Message,
		Options:   options,
	}
	emitted := target.emitEvent(core.EventApprovalRequired, func(event *core.Event) {
		event.ItemID = request.ID
		event.Approval = approval
	})
	if !emitted {
		d.mu.Lock()
		delete(d.pendingApprovals, request.ID)
		d.mu.Unlock()
	}
}

func decisionSet(decisions ...core.ApprovalDecision) ([]core.ApprovalDecision, map[core.ApprovalDecision]bool) {
	available := make(map[core.ApprovalDecision]bool, len(decisions))
	for _, decision := range decisions {
		available[decision] = true
	}
	return decisions, available
}

func questionOptions(values []string) []core.QuestionOption {
	options := make([]core.QuestionOption, 0, len(values))
	for _, value := range values {
		options = append(options, core.QuestionOption{Label: value, Value: value})
	}
	return options
}

func (d *Driver) emitSelectRequest(target *turn, request pirpc.UIRequest) {
	d.mu.Lock()
	d.pendingQuestions[request.ID] = &pendingQuestion{turnID: target.id}
	d.mu.Unlock()
	question := &core.QuestionRequest{
		ID:        request.ID,
		SessionID: target.sessionID,
		TurnID:    target.id,
		Items: []core.QuestionItem{{
			ID:       request.ID,
			Header:   firstNonEmpty(request.Title, request.ID),
			Question: firstNonEmpty(request.Title, "Choose an option"),
			Options:  questionOptions(request.Options),
		}},
	}
	emitted := target.emitEvent(core.EventQuestionRequired, func(event *core.Event) {
		event.ItemID = request.ID
		event.Question = question
	})
	if !emitted {
		d.mu.Lock()
		delete(d.pendingQuestions, request.ID)
		d.mu.Unlock()
	}
}

func (d *Driver) emitInputRequest(target *turn, request pirpc.UIRequest) {
	d.mu.Lock()
	d.pendingQuestions[request.ID] = &pendingQuestion{turnID: target.id}
	d.mu.Unlock()
	question := &core.QuestionRequest{
		ID:        request.ID,
		SessionID: target.sessionID,
		TurnID:    target.id,
		Items: []core.QuestionItem{{
			ID:          request.ID,
			Header:      firstNonEmpty(request.Title, request.ID),
			Question:    firstNonEmpty(request.Title, request.Message, "Enter a value"),
			AllowCustom: true,
		}},
	}
	emitted := target.emitEvent(core.EventQuestionRequired, func(event *core.Event) {
		event.ItemID = request.ID
		event.Question = question
	})
	if !emitted {
		d.mu.Lock()
		delete(d.pendingQuestions, request.ID)
		d.mu.Unlock()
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

func (d *Driver) onTerminal(err error) {
	wrapped := terminalError(err)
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
