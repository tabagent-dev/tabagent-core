package acpdriver

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

type turn struct {
	driver    *Driver
	id        string
	sessionID string
	queue     *driverutil.EventQueue

	gate            sync.Mutex
	mu              sync.Mutex
	seq             int64
	text            strings.Builder
	terminal        bool
	closed          bool
	cancel          context.CancelFunc
	cancelRequested bool
	openTools       map[string]string
	toolOrder       []string
}

func newTurn(driver *Driver, turnID, sessionID string) *turn {
	return &turn{
		driver:    driver,
		id:        turnID,
		sessionID: sessionID,
		queue:     driverutil.NewEventQueue(),
		openTools: make(map[string]string),
	}
}

func (t *turn) markClosed() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
}

func (t *turn) setCancel(cancel context.CancelFunc) {
	t.mu.Lock()
	t.cancel = cancel
	t.mu.Unlock()
}

func (t *turn) setCancelRequested() {
	t.mu.Lock()
	t.cancelRequested = true
	t.mu.Unlock()
}

func (t *turn) wasCancelRequested() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancelRequested
}

func (t *turn) cancelContext() {
	t.mu.Lock()
	cancel := t.cancel
	t.cancel = nil
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (t *turn) noteToolStarted(id, name string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	if _, exists := t.openTools[id]; !exists {
		t.toolOrder = append(t.toolOrder, id)
	}
	if name != "" {
		t.openTools[id] = name
	}
	t.mu.Unlock()
}

func (t *turn) noteToolFinished(id string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	delete(t.openTools, id)
	t.mu.Unlock()
}

// settleOpenTools emits terminal tool events for every tool call that started
// in this turn but never received a terminal update.
func (t *turn) settleOpenTools(status string, isError bool) {
	t.mu.Lock()
	if t.closed || t.terminal {
		t.mu.Unlock()
		return
	}
	events := make([]core.Event, 0)
	for _, id := range t.toolOrder {
		name, open := t.openTools[id]
		if !open {
			continue
		}
		delete(t.openTools, id)
		event := t.nextEventLocked(core.EventToolCompleted)
		event.ItemID = id
		event.Tool = &core.ToolEvent{
			ID:      id,
			Name:    firstNonEmpty(name, "tool"),
			Status:  status,
			IsError: isError,
		}
		events = append(events, event)
	}
	t.mu.Unlock()
	for _, event := range events {
		t.queue.Push(event)
	}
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

func (d *Driver) runPrompt(client *acp.Client, target *turn, ctx context.Context, turnCancel context.CancelFunc, req core.SendRequest, options map[string]any, onSent func()) {
	defer d.turnWG.Done()
	defer turnCancel()
	defer onSent()
	var hookState any
	if d.cfg.BeforePrompt != nil {
		state, err := d.cfg.BeforePrompt(ctx, req)
		if err != nil {
			target.gate.Lock()
			d.failTurn(target, d.promptError(err))
			target.gate.Unlock()
			return
		}
		hookState = state
	}
	result, err := client.PromptWithOptions(ctx, target.sessionID, req.Prompt, options, onSent)
	if err != nil {
		wrapped := d.promptError(err)
		target.gate.Lock()
		d.failTurn(target, wrapped)
		target.gate.Unlock()
		return
	}
	if d.cfg.AfterPrompt != nil {
		adjusted, hookErr := d.cfg.AfterPrompt(ctx, req, result, hookState, target.wasCancelRequested())
		if hookErr != nil {
			target.gate.Lock()
			d.failTurn(target, d.promptError(hookErr))
			target.gate.Unlock()
			return
		}
		result = adjusted
	}
	target.gate.Lock()
	finishPromptTurn(d, target, result)
	target.gate.Unlock()
}

func (d *Driver) promptError(err error) error {
	if d.isAuthRequired(err) || errors.Is(err, core.ErrAuthenticationRequired) {
		return driverutil.AuthenticationRequiredError(d.cfg.Name, "stream.Next", err)
	}
	var rpcErr *jsonrpc.RPCError
	if errors.As(err, &rpcErr) {
		return driverutil.OperationError(d.cfg.Name, "stream.Next", core.KindNativeFailure, err)
	}
	return driverutil.TerminalError(d.cfg.Name, "stream.Next", err)
}

func (d *Driver) failTurn(target *turn, err error) {
	target.mu.Lock()
	alreadyClosed := target.closed || target.terminal
	target.mu.Unlock()
	if !alreadyClosed {
		target.settleOpenTools("failed", true)
		target.mu.Lock()
		target.closed = true
		target.mu.Unlock()
	}
	d.clearTurnPermissions(target.sessionID)
	d.detachTurn(target)
	if !alreadyClosed {
		target.queue.Finish(err)
	}
}

func finishPromptTurn(d *Driver, target *turn, result acp.PromptResult) {
	switch strings.ToLower(strings.TrimSpace(result.StopReason)) {
	case "cancelled", "canceled", "interrupted":
		target.settleOpenTools("cancelled", false)
		target.emitTerminal(core.EventTurnCancelled, "", nil)
	case "refusal", "failed", "error":
		target.settleOpenTools("failed", true)
		message := result.Error
		if message == "" {
			message = "prompt failed"
		}
		target.emitTerminal(core.EventTurnFailed, "", errors.New(message))
	default:
		target.settleOpenTools("completed", false)
		target.emitCompleted("")
	}
	d.clearTurnPermissions(target.sessionID)
	d.detachTurn(target)
	target.queue.Finish(nil)
}

func (d *Driver) clearTurnPermissions(sessionID string) {
	client := d.currentClient()
	if client != nil {
		client.ClearPendingPermissions(sessionID)
	}
}

func (d *Driver) onUpdate(update acp.Update) {
	d.mu.Lock()
	target := d.bySession[update.SessionID]
	d.mu.Unlock()
	if target == nil {
		return
	}
	target.gate.Lock()
	d.handleUpdateForTurn(target, update)
	target.gate.Unlock()
}

func (d *Driver) handleUpdateForTurn(target *turn, update acp.Update) {
	switch strings.ToLower(update.Kind) {
	case "agent_message_chunk":
		target.emitText(update.Text)
	case "agent_thought_chunk":
		target.emitReasoning(update.Text)
	case "tool_call":
		d.emitToolStarted(target, update)
	case "tool_call_delta_chunk":
		d.emitToolProgressOrCompleted(target, update, core.EventToolProgress)
	case "tool_call_update":
		d.emitToolUpdate(target, update)
	case "plan":
		d.emitPlanUpdate(target, update)
	}
}

func toolName(update acp.Update) string {
	if update.ToolName != "" {
		return update.ToolName
	}
	return "tool"
}

func (d *Driver) emitToolStarted(target *turn, update acp.Update) {
	status := update.Status
	if status == "" {
		status = "started"
	}
	target.noteToolStarted(update.ToolCallID, toolName(update))
	tool := &core.ToolEvent{ID: update.ToolCallID, Name: toolName(update), Status: status}
	target.emitEvent(core.EventToolStarted, func(event *core.Event) {
		event.ItemID = update.ToolCallID
		event.Tool = tool
	})
}

func (d *Driver) emitToolProgressOrCompleted(target *turn, update acp.Update, eventType core.EventType) {
	status := update.Status
	if status == "" {
		status = "running"
	}
	lower := strings.ToLower(strings.TrimSpace(status))
	if lower == "completed" || lower == "failed" || lower == "error" || lower == "cancelled" || lower == "canceled" {
		target.noteToolFinished(update.ToolCallID)
	} else {
		target.noteToolStarted(update.ToolCallID, toolName(update))
	}
	tool := &core.ToolEvent{
		ID:      update.ToolCallID,
		Name:    toolName(update),
		Status:  status,
		Output:  update.Text,
		Message: update.Text,
	}
	target.emitEvent(eventType, func(event *core.Event) {
		event.ItemID = update.ToolCallID
		event.Tool = tool
	})
}

func (d *Driver) emitToolUpdate(target *turn, update acp.Update) {
	status := strings.ToLower(strings.TrimSpace(update.Status))
	if status == "completed" || status == "failed" || status == "error" || status == "cancelled" || status == "canceled" {
		target.noteToolFinished(update.ToolCallID)
		tool := &core.ToolEvent{
			ID:      update.ToolCallID,
			Name:    toolName(update),
			Status:  update.Status,
			Output:  update.Text,
			Message: update.Text,
			IsError: status == "failed" || status == "error",
		}
		target.emitEvent(core.EventToolCompleted, func(event *core.Event) {
			event.ItemID = update.ToolCallID
			event.Tool = tool
		})
		return
	}
	d.emitToolProgressOrCompleted(target, update, core.EventToolProgress)
}

func (d *Driver) emitPlanUpdate(target *turn, update acp.Update) {
	steps := make([]core.PlanStep, 0, len(update.Plan))
	for index, entry := range update.Plan {
		steps = append(steps, core.PlanStep{
			ID:     "step-" + strconv.Itoa(index),
			Title:  entry.Content,
			Status: entry.Status,
		})
	}
	target.emitEvent(core.EventPlanUpdated, func(event *core.Event) {
		event.Plan = &core.PlanEvent{Steps: steps}
	})
}

func (d *Driver) onPermission(request acp.PermissionRequest) {
	d.mu.Lock()
	target := d.bySession[request.SessionID]
	d.mu.Unlock()
	if target == nil {
		return
	}
	options := request.Decisions()
	if !d.supportsFeature(core.FeatureApprovalAlways) {
		filtered := options[:0]
		for _, option := range options {
			if option != core.ApprovalAlways {
				filtered = append(filtered, option)
			}
		}
		options = filtered
	}
	approval := &core.ApprovalRequest{
		ID:        request.ID,
		SessionID: target.sessionID,
		TurnID:    target.id,
		ItemID:    request.ToolCallID,
		Tool:      firstNonEmpty(request.ToolName, request.Kind, "tool"),
		Command:   request.Command,
		Options:   options,
	}
	target.gate.Lock()
	target.emitEvent(core.EventApprovalRequired, func(event *core.Event) {
		event.ItemID = request.ToolCallID
		event.Approval = approval
	})
	target.gate.Unlock()
}

func (d *Driver) onTerminal(err error) {
	wrapped := driverutil.TerminalError(d.cfg.Name, "stream.Next", err)
	d.mu.Lock()
	d.terminalErr = wrapped
	turns := make([]*turn, 0, len(d.active))
	for _, target := range d.active {
		turns = append(turns, target)
	}
	d.active = make(map[string]*turn)
	d.bySession = make(map[string]*turn)
	d.mu.Unlock()
	for _, target := range turns {
		target.gate.Lock()
		target.settleOpenTools("failed", true)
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
