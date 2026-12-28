package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

const (
	stepTimeout = 2 * time.Minute

	promptChat   = "Reply with the single word: ok"
	promptTool   = "Run the shell command pwd in the current working directory, then report the result in one short sentence."
	promptCancel = "Write a very detailed 20-paragraph explanation of the Go programming language. Do not stop early."

	goroutineTolerance = 8
)

// Options configures one live verification run.
type Options struct {
	Driver     string
	WorkDir    string
	Model      string
	Effort     string
	Binary     string
	BaseURL    string
	SDKPath    string
	ReportPath string
}

type stepFunc func(context.Context) (map[string]any, error)

type verifier struct {
	opts       Options
	drv        core.Driver
	report     Report
	started    bool
	closed     bool
	sessionID  string
	baselineGo int
}

type turnObserver struct {
	ctx             context.Context
	drv             core.Driver
	sessionID       string
	answerApprovals bool
	answerQuestions bool
	textDeltaCount  int
	textChars       int
	toolEvents      int
	approvalsSeen   int
	approvalsDone   int
	questionsSeen   int
	questionsDone   int
	terminal        string
}

func featureStrings(features []core.Feature) []string {
	out := make([]string, 0, len(features))
	for _, feature := range features {
		out = append(out, string(feature))
	}
	return out
}

func isTerminalEvent(eventType core.EventType) bool {
	switch eventType {
	case core.EventTurnCompleted, core.EventTurnCancelled, core.EventTurnFailed:
		return true
	default:
		return false
	}
}

func answerMap(items []core.QuestionItem) map[string][]string {
	answers := make(map[string][]string, len(items))
	for _, item := range items {
		value := "default"
		if len(item.Options) > 0 {
			value = item.Options[0].Value
			if value == "" {
				value = item.Options[0].Label
			}
		}
		answers[item.ID] = []string{value}
	}
	return answers
}

func (o *turnObserver) observe(event core.Event) error {
	switch event.Type {
	case core.EventTextDelta:
		if event.Text != "" {
			o.textDeltaCount++
			o.textChars += len(event.Text)
		}
	case core.EventToolStarted, core.EventToolProgress, core.EventToolCompleted:
		o.toolEvents++
	case core.EventApprovalRequired:
		if err := o.handleApproval(event); err != nil {
			return err
		}
	case core.EventQuestionRequired:
		if err := o.handleQuestion(event); err != nil {
			return err
		}
	}
	if isTerminalEvent(event.Type) {
		o.terminal = string(event.Type)
	}
	return nil
}

func (o *turnObserver) handleApproval(event core.Event) error {
	o.approvalsSeen++
	if !o.answerApprovals {
		return nil
	}
	if event.Approval == nil {
		return errors.New("approval event missing payload")
	}
	err := o.drv.AnswerApproval(o.ctx, core.ApprovalAnswer{
		RequestID: event.Approval.ID,
		SessionID: o.sessionID,
		TurnID:    event.TurnID,
		Decision:  core.ApprovalAllow,
	})
	if err != nil {
		return fmt.Errorf("answer approval: %w", err)
	}
	o.approvalsDone++
	return nil
}

func (o *turnObserver) handleQuestion(event core.Event) error {
	o.questionsSeen++
	if !o.answerQuestions {
		return nil
	}
	if event.Question == nil {
		return errors.New("question event missing payload")
	}
	err := o.drv.AnswerQuestion(o.ctx, core.QuestionAnswer{
		RequestID: event.Question.ID,
		SessionID: o.sessionID,
		TurnID:    event.TurnID,
		Answers:   answerMap(event.Question.Items),
	})
	if err != nil {
		return fmt.Errorf("answer question: %w", err)
	}
	o.questionsDone++
	return nil
}

func (o *turnObserver) consume(stream core.Stream) error {
	for {
		event, err := stream.Next(o.ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := o.observe(event); err != nil {
			return err
		}
		if o.terminal != "" {
			return nil
		}
	}
}

func (v *verifier) runStep(parent context.Context, name string, fn stepFunc) {
	if !v.started && name != "start_and_models" {
		v.report.addStep(StepResult{Name: name, Status: statusSkipped})
		return
	}
	ctx, cancel := context.WithTimeout(parent, stepTimeout)
	defer cancel()
	start := time.Now()
	details, err := fn(ctx)
	result := StepResult{
		Name:       name,
		Status:     statusPassed,
		DurationMS: time.Since(start).Milliseconds(),
		Details:    details,
	}
	if err != nil {
		result.Status = statusFailed
		result.Error = err.Error()
	}
	v.report.addStep(result)
}

func (v *verifier) stepStartAndModels(ctx context.Context) (map[string]any, error) {
	details := map[string]any{"started": false}
	if err := v.drv.Start(ctx); err != nil {
		return details, fmt.Errorf("start driver: %w", err)
	}
	v.started = true
	details["started"] = true
	decl := v.drv.Declaration()
	v.report.Version = decl.Version
	v.report.Features = featureStrings(decl.Features)
	v.report.RuntimePrerequisites = append([]string(nil), decl.RuntimePrerequisites...)
	details["driver"] = decl.Driver
	details["declared_features"] = featureStrings(decl.Features)
	details["runtime_prerequisites"] = append([]string(nil), decl.RuntimePrerequisites...)
	msettings, ok := port.AsModelAndSettings(v.drv)
	if !ok {
		return details, errors.New("driver does not advertise model settings")
	}
	models, err := msettings.ListModels(ctx)
	if err != nil {
		return details, fmt.Errorf("list models: %w", err)
	}
	modelIDs := make([]string, 0, len(models))
	for _, model := range models {
		modelIDs = append(modelIDs, model.ID)
	}
	v.report.Models = modelIDs
	details["models_count"] = len(models)
	if v.opts.Model != "" {
		details["configured_model"] = v.opts.Model
		details["configured_model_listed"] = slices.Contains(modelIDs, v.opts.Model)
	}
	return details, nil
}

func (v *verifier) stepStreamChat(ctx context.Context) (map[string]any, error) {
	details := map[string]any{"session_created": false}
	session, err := v.drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: v.opts.WorkDir, Model: v.opts.Model})
	if err != nil {
		return details, fmt.Errorf("create session: %w", err)
	}
	if session.ID == "" {
		return details, errors.New("create session returned empty session ID")
	}
	v.sessionID = session.ID
	details["session_created"] = true
	stream, err := v.drv.Send(ctx, core.SendRequest{
		SessionID: session.ID,
		Prompt:    promptChat,
		Model:     v.opts.Model,
		Effort:    v.opts.Effort,
	})
	if err != nil {
		return details, fmt.Errorf("send chat prompt: %w", err)
	}
	defer func() { _ = stream.Close() }()
	observer := &turnObserver{ctx: ctx, drv: v.drv, sessionID: session.ID}
	if err := observer.consume(stream); err != nil {
		return details, fmt.Errorf("stream chat turn: %w", err)
	}
	details["text_delta_count"] = observer.textDeltaCount
	details["text_chars"] = observer.textChars
	details["terminal_event"] = observer.terminal
	if observer.textDeltaCount == 0 || observer.textChars == 0 {
		return details, errors.New("expected at least one non-empty text delta")
	}
	if observer.terminal != string(core.EventTurnCompleted) {
		return details, fmt.Errorf("expected turn.completed terminal event, got %q", observer.terminal)
	}
	return details, nil
}

func (v *verifier) stepToolApprovalProbe(ctx context.Context) (map[string]any, error) {
	details := map[string]any{}
	if v.sessionID == "" {
		return details, errors.New("no active session available")
	}
	stream, err := v.drv.Send(ctx, core.SendRequest{
		SessionID: v.sessionID,
		Prompt:    promptTool,
		Model:     v.opts.Model,
		Effort:    v.opts.Effort,
	})
	if err != nil {
		return details, fmt.Errorf("send tool prompt: %w", err)
	}
	defer func() { _ = stream.Close() }()
	observer := &turnObserver{
		ctx:             ctx,
		drv:             v.drv,
		sessionID:       v.sessionID,
		answerApprovals: true,
		answerQuestions: true,
	}
	if err := observer.consume(stream); err != nil {
		return details, fmt.Errorf("tool probe turn: %w", err)
	}
	details["tool_events"] = observer.toolEvents
	details["tool_observed"] = observer.toolEvents > 0
	details["approvals_observed"] = observer.approvalsSeen
	details["approvals_answered"] = observer.approvalsDone
	details["questions_observed"] = observer.questionsSeen
	details["questions_answered"] = observer.questionsDone
	details["terminal_event"] = observer.terminal
	if observer.terminal != string(core.EventTurnCompleted) {
		return details, fmt.Errorf("expected turn.completed terminal event, got %q", observer.terminal)
	}
	return details, nil
}

func (v *verifier) stepCancelTurn(ctx context.Context) (map[string]any, error) {
	details := map[string]any{"cancel_acknowledged": false}
	if v.sessionID == "" {
		return details, errors.New("no active session available")
	}
	stream, err := v.drv.Send(ctx, core.SendRequest{
		SessionID: v.sessionID,
		Prompt:    promptCancel,
		Model:     v.opts.Model,
		Effort:    v.opts.Effort,
	})
	if err != nil {
		return details, fmt.Errorf("send cancel prompt: %w", err)
	}
	defer func() { _ = stream.Close() }()
	first, err := stream.Next(ctx)
	if err != nil {
		return details, fmt.Errorf("first event: %w", err)
	}
	if first.Type != core.EventTurnStarted || first.TurnID == "" {
		return details, fmt.Errorf("unexpected first event type=%q turnID=%q", first.Type, first.TurnID)
	}
	if err := v.drv.CancelTurn(ctx, v.sessionID, first.TurnID); err != nil {
		return details, fmt.Errorf("cancel turn: %w", err)
	}
	details["cancel_acknowledged"] = true
	terminal, err := drainTerminal(ctx, stream)
	if err != nil {
		return details, err
	}
	details["terminal_event"] = terminal
	if terminal != string(core.EventTurnCancelled) {
		return details, fmt.Errorf("expected turn.cancelled terminal event, got %q", terminal)
	}
	return details, nil
}

func drainTerminal(ctx context.Context, stream core.Stream) (string, error) {
	terminal := ""
	for {
		event, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			return terminal, nil
		}
		if err != nil {
			return terminal, fmt.Errorf("drain cancelled turn: %w", err)
		}
		if isTerminalEvent(event.Type) {
			terminal = string(event.Type)
		}
	}
}

func (v *verifier) stepHistoryRead(ctx context.Context) (map[string]any, error) {
	details := map[string]any{}
	if v.sessionID == "" {
		return details, errors.New("no active session available")
	}
	reader, ok := port.AsHistoryReader(v.drv)
	if !ok {
		return details, errors.New("driver does not advertise history reader")
	}
	page, err := reader.ReadHistory(ctx, port.HistoryRequest{SessionID: v.sessionID})
	if err != nil {
		return details, fmt.Errorf("read history: %w", err)
	}
	statuses := map[string]int{}
	for _, turn := range page.Turns {
		statuses[string(turn.Status)]++
	}
	details["turns_count"] = len(page.Turns)
	details["statuses"] = statuses
	details["next_cursor_present"] = page.NextCursor != ""
	if len(page.Turns) == 0 {
		return details, errors.New("expected at least one persisted history turn")
	}
	return details, nil
}

func waitGoroutinesStable(baseline, tolerance int, timeout time.Duration) (int, bool) {
	deadline := time.Now().Add(timeout)
	var current int
	for {
		runtime.GC()
		current = runtime.NumGoroutine()
		if current <= baseline+tolerance {
			return current, true
		}
		if time.Now().After(deadline) {
			return current, false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (v *verifier) stepGracefulClose(ctx context.Context) (map[string]any, error) {
	before := runtime.NumGoroutine()
	details := map[string]any{
		"goroutines_baseline":     v.baselineGo,
		"goroutines_before_close": before,
	}
	if err := v.drv.Close(ctx); err != nil {
		return details, fmt.Errorf("close driver: %w", err)
	}
	v.closed = true
	after, stable := waitGoroutinesStable(v.baselineGo, goroutineTolerance, 3*time.Second)
	details["goroutines_after_close"] = after
	details["goroutines_stabilized"] = stable
	if !stable {
		return details, fmt.Errorf("goroutine leak: baseline=%d after=%d tolerance=%d", v.baselineGo, after, goroutineTolerance)
	}
	return details, nil
}

func runVerification(parent context.Context, drv core.Driver, opts Options) Report {
	v := &verifier{
		opts:       opts,
		drv:        drv,
		report:     newReport(opts),
		baselineGo: runtime.NumGoroutine(),
	}
	steps := []struct {
		name string
		fn   stepFunc
	}{
		{"start_and_models", v.stepStartAndModels},
		{"stream_chat", v.stepStreamChat},
		{"tool_approval_probe", v.stepToolApprovalProbe},
		{"cancel_turn", v.stepCancelTurn},
		{"history_read", v.stepHistoryRead},
		{"graceful_close", v.stepGracefulClose},
	}
	for _, step := range steps {
		v.runStep(parent, step.name, step.fn)
	}
	if v.started && !v.closed {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = v.drv.Close(closeCtx)
		cancel()
	}
	v.report.Finalize()
	return v.report
}
