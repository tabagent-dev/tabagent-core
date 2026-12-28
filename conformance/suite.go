// Package conformance provides a public verification suite for drivers that
// implement core.Driver and optional port interfaces.
package conformance

import (
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

const (
	defaultCaseTimeout    = 10 * time.Second
	defaultGoroutineSlack = 4
)

// DriverFactory creates a fresh driver instance for each conformance case.
type DriverFactory func() core.Driver

// SuitePrompts configures the prompts used to trigger each scenario.
type SuitePrompts struct {
	Simple         string
	ApprovalAllow  string
	ApprovalDeny   string
	ApprovalAlways string
	Question       string
	Cancel         string
	Malformed      string
	Crash          string
}

func (p SuitePrompts) withDefaults() SuitePrompts {
	defaults := SuitePrompts{
		Simple:         "hello",
		ApprovalAllow:  "approval allow",
		ApprovalDeny:   "approval deny",
		ApprovalAlways: "approval always",
		Question:       "question choose",
		Cancel:         "slow cancel",
		Malformed:      "malformed frame",
		Crash:          "crash process",
	}
	if p.Simple == "" {
		p.Simple = defaults.Simple
	}
	if p.ApprovalAllow == "" {
		p.ApprovalAllow = defaults.ApprovalAllow
	}
	if p.ApprovalDeny == "" {
		p.ApprovalDeny = defaults.ApprovalDeny
	}
	if p.ApprovalAlways == "" {
		p.ApprovalAlways = defaults.ApprovalAlways
	}
	if p.Question == "" {
		p.Question = defaults.Question
	}
	if p.Cancel == "" {
		p.Cancel = defaults.Cancel
	}
	if p.Malformed == "" {
		p.Malformed = defaults.Malformed
	}
	if p.Crash == "" {
		p.Crash = defaults.Crash
	}
	return p
}

// SuiteFaultHooks injects deterministic protocol and process faults.
type SuiteFaultHooks struct {
	InjectMalformedFrame func(drv core.Driver, sess core.Session)
	InjectProcessCrash   func(drv core.Driver, sess core.Session)
}

// SuiteConfig configures a conformance run.
type SuiteConfig struct {
	NewDriver             DriverFactory
	WorkDir               string
	Prompts               SuitePrompts
	Fault                 SuiteFaultHooks
	CheckNoProcessResidue func() error
	GoroutineTolerance    int
}

func (c SuiteConfig) normalized() SuiteConfig {
	c.Prompts = c.Prompts.withDefaults()
	if c.GoroutineTolerance <= 0 {
		c.GoroutineTolerance = defaultGoroutineSlack
	}
	return c
}

type testT interface {
	Helper()
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
	Cleanup(func())
	TempDir() string
	Run(name string, fn func(testT))
}

type goTestT struct {
	*testing.T
}

func (g goTestT) Run(name string, fn func(testT)) {
	g.T.Run(name, func(t *testing.T) {
		fn(goTestT{t})
	})
}

// RunDriverSuite executes all conformance cases against cfg.NewDriver.
func RunDriverSuite(t *testing.T, cfg SuiteConfig) {
	t.Helper()
	runSuite(goTestT{t}, cfg)
}

func runSuite(root testT, cfg SuiteConfig) {
	if cfg.NewDriver == nil {
		root.Fatalf("conformance: SuiteConfig.NewDriver is required")
		return
	}
	cfg = cfg.normalized()
	root.Run("Lifecycle", func(t testT) { runLifecycleCase(t, cfg) })
	root.Run("SessionStreaming", func(t testT) { runSessionStreamingCase(t, cfg) })
	root.Run("ApprovalsAndQuestions", func(t testT) { runApprovalQuestionCase(t, cfg) })
	root.Run("CancellationAndResidue", func(t testT) { runCancellationResidueCase(t, cfg) })
	root.Run("FaultInjection", func(t testT) { runFaultInjectionCase(t, cfg) })
	root.Run("OptionalPorts", func(t testT) { runOptionalPortsCase(t, cfg) })
}

func caseContext(t testT) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), defaultCaseTimeout)
}

func workDirFor(t testT, cfg SuiteConfig) string {
	t.Helper()
	if cfg.WorkDir != "" {
		return cfg.WorkDir
	}
	return t.TempDir()
}

func startDriver(t testT, ctx context.Context, cfg SuiteConfig) core.Driver {
	t.Helper()
	drv := cfg.NewDriver()
	if drv == nil {
		t.Fatalf("conformance: factory returned nil driver")
		return nil
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = drv.Close(closeCtx)
	})
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return drv
}

func createSession(t testT, ctx context.Context, drv core.Driver, cfg SuiteConfig) core.Session {
	t.Helper()
	sess, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: workDirFor(t, cfg)})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
		return core.Session{}
	}
	if strings.TrimSpace(sess.ID) == "" {
		t.Fatalf("CreateSession returned empty session ID")
	}
	return sess
}

func assertDriverStateError(t testT, operation string, err error, sentinel error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: expected error matching %v, got nil", operation, sentinel)
		return
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("%s: expected errors.Is(%v), got %v", operation, sentinel, err)
	}
}

func probeStateContracts(t testT, ctx context.Context, drv core.Driver, sentinel error) {
	t.Helper()
	_, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "tmp"})
	assertDriverStateError(t, "CreateSession", err, sentinel)

	_, err = drv.ResumeSession(ctx, core.ResumeSessionRequest{SessionID: "missing"})
	assertDriverStateError(t, "ResumeSession", err, sentinel)

	stream, err := drv.Send(ctx, core.SendRequest{SessionID: "missing", Prompt: "hello"})
	if stream != nil {
		_ = stream.Close()
	}
	assertDriverStateError(t, "Send", err, sentinel)

	err = drv.CancelTurn(ctx, "missing", "missing")
	assertDriverStateError(t, "CancelTurn", err, sentinel)

	err = drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: "missing", Decision: core.ApprovalAllow})
	assertDriverStateError(t, "AnswerApproval", err, sentinel)

	err = drv.AnswerQuestion(ctx, core.QuestionAnswer{RequestID: "missing", Answers: map[string][]string{}})
	assertDriverStateError(t, "AnswerQuestion", err, sentinel)
}

func runLifecycleCase(t testT, cfg SuiteConfig) {
	t.Helper()
	ctx, cancel := caseContext(t)
	defer cancel()

	drv := cfg.NewDriver()
	if drv == nil {
		t.Fatalf("conformance: factory returned nil driver")
		return
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = drv.Close(closeCtx)
	})
	if strings.TrimSpace(drv.Name()) == "" {
		t.Errorf("Name returned an empty string")
	}
	decl := drv.Declaration()
	if decl.Driver != drv.Name() {
		t.Errorf("Declaration.Driver=%q does not match Name()=%q", decl.Driver, drv.Name())
	}

	probeStateContracts(t, ctx, drv, core.ErrDriverNotStarted)

	startCtx, cancelStart := context.WithTimeout(context.Background(), defaultCaseTimeout)
	startErr := drv.Start(startCtx)
	cancelStart()
	if startErr != nil {
		t.Fatalf("Start: %v", startErr)
	}
	probeSession, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: workDirFor(t, cfg)})
	if err != nil {
		t.Errorf("CreateSession after Start context cancellation: %v", err)
	} else if strings.TrimSpace(probeSession.ID) == "" {
		t.Errorf("CreateSession after Start context cancellation returned empty session ID")
	}
	if err := drv.Start(ctx); err != nil {
		t.Errorf("second Start should be idempotent, got %v", err)
	}
	if err := drv.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := drv.Close(ctx); err != nil {
		t.Errorf("second Close should be idempotent, got %v", err)
	}
	probeStateContracts(t, ctx, drv, core.ErrDriverClosed)
}

func validateEventOrdering(t testT, events []core.Event, sessionID string) {
	t.Helper()
	var previous int64
	var turnID string
	for i, ev := range events {
		if ev.Sequence <= previous {
			t.Errorf("event %d: sequence %d is not greater than %d", i, ev.Sequence, previous)
		}
		previous = ev.Sequence
		if ev.SessionID != sessionID {
			t.Errorf("event %d: SessionID=%q want %q", i, ev.SessionID, sessionID)
		}
		if ev.TurnID == "" {
			t.Errorf("event %d: missing TurnID", i)
			continue
		}
		if turnID == "" {
			turnID = ev.TurnID
		} else if ev.TurnID != turnID {
			t.Errorf("event %d: TurnID=%q want %q", i, ev.TurnID, turnID)
		}
	}
}

func isTerminalEvent(eventType core.EventType) bool {
	switch eventType {
	case core.EventTurnCompleted, core.EventTurnCancelled, core.EventTurnFailed:
		return true
	default:
		return false
	}
}

func validateTerminalEvents(t testT, events []core.Event, sessionID string, expected core.EventType) {
	t.Helper()
	if len(events) < 2 {
		t.Errorf("expected at least 2 events, got %d", len(events))
		return
	}
	if events[0].Type != core.EventTurnStarted {
		t.Errorf("first event type=%q want %q", events[0].Type, core.EventTurnStarted)
	}
	validateEventOrdering(t, events, sessionID)
	terminalCount := 0
	for _, ev := range events {
		if isTerminalEvent(ev.Type) {
			terminalCount++
		}
	}
	if terminalCount != 1 {
		t.Errorf("expected exactly one terminal event, got %d", terminalCount)
	}
	if last := events[len(events)-1]; last.Type != expected {
		t.Errorf("last event type=%q want %q", last.Type, expected)
	}
}

func validateCompletedEvents(t testT, events []core.Event, sessionID string) {
	t.Helper()
	if len(events) < 3 {
		t.Errorf("expected at least 3 events, got %d", len(events))
		return
	}
	validateTerminalEvents(t, events, sessionID, core.EventTurnCompleted)

	var merged strings.Builder
	for _, ev := range events {
		if ev.Type == core.EventTextDelta {
			merged.WriteString(ev.Text)
		}
	}
	if merged.Len() == 0 {
		t.Errorf("expected at least one non-empty text delta")
	}
	terminal := events[len(events)-1]
	if terminal.Text != "" && terminal.Text != merged.String() {
		t.Errorf("merged text deltas %q do not match terminal text %q", merged.String(), terminal.Text)
	}
}

func collectStreamEvents(t testT, ctx context.Context, stream core.Stream) []core.Event {
	t.Helper()
	defer func() {
		if err := stream.Close(); err != nil {
			t.Errorf("stream.Close: %v", err)
		}
	}()
	var events []core.Event
	for {
		ev, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			return events
		}
		if err != nil {
			t.Fatalf("stream.Next: %v", err)
			return events
		}
		events = append(events, ev)
	}
}

func sendSimpleTurn(t testT, ctx context.Context, drv core.Driver, sessionID, prompt string) []core.Event {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sessionID, Prompt: prompt})
	if err != nil {
		t.Fatalf("Send: %v", err)
		return nil
	}
	events := collectStreamEvents(t, ctx, stream)
	validateCompletedEvents(t, events, sessionID)
	return events
}

func runSessionStreamingCase(t testT, cfg SuiteConfig) {
	t.Helper()
	ctx, cancel := caseContext(t)
	defer cancel()

	drv := startDriver(t, ctx, cfg)
	wd := workDirFor(t, cfg)
	sess, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: wd})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if strings.TrimSpace(sess.ID) == "" {
		t.Fatalf("CreateSession returned empty session ID")
	}

	resumed, err := drv.ResumeSession(ctx, core.ResumeSessionRequest{SessionID: sess.ID, WorkDir: wd})
	if err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if resumed.ID != sess.ID {
		t.Errorf("ResumeSession returned ID=%q want %q", resumed.ID, sess.ID)
	}

	_, err = drv.ResumeSession(ctx, core.ResumeSessionRequest{SessionID: "missing-session"})
	if err == nil || !errors.Is(err, core.ErrSessionNotFound) {
		t.Errorf("ResumeSession(missing): expected ErrSessionNotFound, got %v", err)
	}

	sendSimpleTurn(t, ctx, drv, sess.ID, cfg.Prompts.Simple)
	sendSimpleTurn(t, ctx, drv, resumed.ID, cfg.Prompts.Simple)
}

func driveApprovalDecision(t testT, ctx context.Context, drv core.Driver, sess core.Session, prompt string, decision core.ApprovalDecision, expectUnsupported bool) {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sess.ID, Prompt: prompt})
	if err != nil {
		t.Fatalf("Send approval prompt: %v", err)
		return
	}
	defer func() { _ = stream.Close() }()

	answered := false
	var answerErr error
	var events []core.Event
	for {
		ev, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("approval stream.Next: %v", err)
			return
		}
		events = append(events, ev)
		if ev.Type != core.EventApprovalRequired {
			continue
		}
		if ev.Approval == nil {
			t.Fatalf("EventApprovalRequired missing Approval payload")
			return
		}
		if ev.Approval.ID == "" {
			t.Errorf("ApprovalRequest.ID is empty")
		}
		if answered {
			continue
		}
		answered = true
		answerErr = drv.AnswerApproval(ctx, core.ApprovalAnswer{
			RequestID: ev.Approval.ID,
			SessionID: sess.ID,
			TurnID:    ev.TurnID,
			Decision:  decision,
		})
		if answerErr != nil {
			break
		}
		if expectUnsupported {
			t.Errorf("%s: AnswerApproval returned nil; expected ErrUnsupported and must not downgrade", decision)
		}
	}

	if !answered {
		t.Errorf("expected EventApprovalRequired, none observed")
		return
	}
	evaluateApprovalAnswer(t, decision, expectUnsupported, answerErr)
	if expectUnsupported || answerErr != nil {
		return
	}
	validateCompletedEvents(t, events, sess.ID)
}

func evaluateApprovalAnswer(t testT, decision core.ApprovalDecision, expectUnsupported bool, answerErr error) {
	t.Helper()
	if !expectUnsupported {
		if answerErr != nil {
			t.Errorf("AnswerApproval(%s): %v", decision, answerErr)
		}
		return
	}
	if answerErr == nil {
		t.Errorf("%s: AnswerApproval returned nil; expected ErrUnsupported and must not downgrade", decision)
		return
	}
	if !errors.Is(answerErr, core.ErrUnsupported) {
		t.Errorf("AnswerApproval(%s): expected ErrUnsupported, got %v", decision, answerErr)
	}
	var structured *core.Error
	if !errors.As(answerErr, &structured) {
		t.Errorf("AnswerApproval(%s): expected *core.Error, got %T", decision, answerErr)
	}
}

func runQuestionFlow(t testT, ctx context.Context, drv core.Driver, sess core.Session, prompt string) {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sess.ID, Prompt: prompt})
	if err != nil {
		t.Fatalf("Send question prompt: %v", err)
		return
	}
	defer func() { _ = stream.Close() }()

	answered := false
	var events []core.Event
	for {
		ev, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("question stream.Next: %v", err)
			return
		}
		events = append(events, ev)
		if ev.Type != core.EventQuestionRequired {
			continue
		}
		req := ev.Question
		if req == nil {
			t.Fatalf("EventQuestionRequired missing Question payload")
			return
		}
		if req.ID == "" || len(req.Items) == 0 {
			t.Errorf("QuestionRequest must include an ID and at least one item")
		}
		answers := buildQuestionAnswers(req)
		if err := drv.AnswerQuestion(ctx, core.QuestionAnswer{
			RequestID: req.ID,
			SessionID: sess.ID,
			TurnID:    ev.TurnID,
			Answers:   answers,
		}); err != nil {
			t.Fatalf("AnswerQuestion: %v", err)
			return
		}
		answered = true
	}

	if !answered {
		t.Errorf("expected EventQuestionRequired, none observed")
		return
	}
	validateCompletedEvents(t, events, sess.ID)
}

func buildQuestionAnswers(req *core.QuestionRequest) map[string][]string {
	answers := make(map[string][]string, len(req.Items))
	for _, item := range req.Items {
		if len(item.Options) == 0 {
			answers[item.ID] = []string{"custom-answer"}
			continue
		}
		value := item.Options[0].Value
		if value == "" {
			value = item.Options[0].Label
		}
		answers[item.ID] = []string{value}
	}
	return answers
}

func runApprovalQuestionCase(t testT, cfg SuiteConfig) {
	t.Helper()
	ctx, cancel := caseContext(t)
	defer cancel()

	drv := startDriver(t, ctx, cfg)
	sess := createSession(t, ctx, drv, cfg)

	driveApprovalDecision(t, ctx, drv, sess, cfg.Prompts.ApprovalAllow, core.ApprovalAllow, false)
	driveApprovalDecision(t, ctx, drv, sess, cfg.Prompts.ApprovalDeny, core.ApprovalDeny, false)

	declaration := drv.Declaration()
	alwaysSupported := declaration.Supports(core.FeatureApprovalAlways)
	driveApprovalDecision(t, ctx, drv, sess, cfg.Prompts.ApprovalAlways, core.ApprovalAlways, !alwaysSupported)

	if declaration.Supports(core.FeatureQuestions) {
		runQuestionFlow(t, ctx, drv, sess, cfg.Prompts.Question)
	} else {
		err := drv.AnswerQuestion(ctx, core.QuestionAnswer{
			RequestID: "unsupported-question",
			SessionID: sess.ID,
			Answers:   map[string][]string{},
		})
		if !errors.Is(err, core.ErrUnsupported) {
			t.Errorf("AnswerQuestion: expected ErrUnsupported when FeatureQuestions is undeclared, got %v", err)
		}
		var structured *core.Error
		if !errors.As(err, &structured) {
			t.Errorf("AnswerQuestion: expected *core.Error, got %T", err)
		}
	}
}

func goroutineSnapshot() int {
	runtime.GC()
	return runtime.NumGoroutine()
}

func assertGoroutinesStabilized(t testT, baseline, tolerance int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		runtime.GC()
		now := runtime.NumGoroutine()
		if now <= baseline+tolerance {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("goroutine leak: baseline=%d now=%d tolerance=%d", baseline, now, tolerance)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func validateCancelledEvents(t testT, events []core.Event, sessionID string) {
	t.Helper()
	validateTerminalEvents(t, events, sessionID, core.EventTurnCancelled)
	for _, ev := range events {
		if ev.Type == core.EventTurnCompleted {
			t.Errorf("cancelled turn must not fabricate EventTurnCompleted")
		}
	}
}

func runTurnCancellation(t testT, ctx context.Context, drv core.Driver, sess core.Session, prompt string) {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sess.ID, Prompt: prompt})
	if err != nil {
		t.Fatalf("Send cancel prompt: %v", err)
		return
	}
	startEvent, err := stream.Next(ctx)
	if err != nil {
		t.Fatalf("cancel stream first Next: %v", err)
		_ = stream.Close()
		return
	}
	if startEvent.Type != core.EventTurnStarted {
		t.Errorf("first event type=%q want %q", startEvent.Type, core.EventTurnStarted)
	}
	if startEvent.TurnID == "" {
		t.Fatalf("first event missing TurnID")
	}
	if err := drv.CancelTurn(ctx, sess.ID, startEvent.TurnID); err != nil {
		t.Errorf("CancelTurn: %v", err)
	}
	events := []core.Event{startEvent}
	for {
		ev, nextErr := stream.Next(ctx)
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			t.Fatalf("cancel stream.Next: %v", nextErr)
			break
		}
		events = append(events, ev)
	}
	if err := stream.Close(); err != nil {
		t.Errorf("cancel stream.Close: %v", err)
	}
	validateCancelledEvents(t, events, sess.ID)
}

func runStreamContextCancellation(t testT, ctx context.Context, drv core.Driver, sess core.Session, prompt string) {
	t.Helper()
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sess.ID, Prompt: prompt})
	if err != nil {
		t.Fatalf("Send stream cancellation prompt: %v", err)
		return
	}
	first, err := stream.Next(turnCtx)
	if err != nil {
		t.Fatalf("stream cancellation first Next: %v", err)
		_ = stream.Close()
		return
	}
	if first.TurnID == "" {
		t.Errorf("first event missing TurnID")
	}
	cancel()
	if _, err := stream.Next(turnCtx); err == nil {
		t.Errorf("expected context cancellation error from stream.Next, got nil")
	} else if !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}
	_ = stream.Close()
	_ = drv.CancelTurn(context.Background(), sess.ID, first.TurnID)
}

func runCancellationResidueCase(t testT, cfg SuiteConfig) {
	t.Helper()
	baseline := goroutineSnapshot()
	ctx, cancel := caseContext(t)
	defer cancel()

	drv := startDriver(t, ctx, cfg)
	sess := createSession(t, ctx, drv, cfg)

	runTurnCancellation(t, ctx, drv, sess, cfg.Prompts.Cancel)
	runStreamContextCancellation(t, ctx, drv, sess, cfg.Prompts.Cancel)

	if err := drv.Close(ctx); err != nil {
		t.Errorf("Close: %v", err)
	}
	if cfg.CheckNoProcessResidue != nil {
		if err := cfg.CheckNoProcessResidue(); err != nil {
			t.Errorf("process residue detected: %v", err)
		}
	}
	assertGoroutinesStabilized(t, baseline, cfg.GoroutineTolerance)
}

func assertStructuredError(t testT, driverName, operation string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: expected structured error, got nil", operation)
		return
	}
	var structured *core.Error
	if !errors.As(err, &structured) {
		t.Errorf("%s: expected *core.Error, got %T: %v", operation, err, err)
		return
	}
	if structured.Driver != driverName {
		t.Errorf("%s: structured error Driver=%q want %q", operation, structured.Driver, driverName)
	}
	if structured.Operation == "" {
		t.Errorf("%s: structured error missing Operation", operation)
	}
	if structured.Kind == "" {
		t.Errorf("%s: structured error missing Kind", operation)
	}
	if structured.Cause == nil {
		t.Errorf("%s: structured error missing Cause", operation)
	}
}

func runFaultStreamAssertions(t testT, ctx context.Context, drv core.Driver, sess core.Session, prompt, label string) {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sess.ID, Prompt: prompt})
	if err != nil {
		assertStructuredError(t, drv.Name(), label+" Send", err)
		return
	}
	if stream == nil {
		t.Fatalf("%s: Send returned nil stream and nil error", label)
		return
	}
	defer func() { _ = stream.Close() }()

	for {
		ev, nextErr := stream.Next(ctx)
		if errors.Is(nextErr, io.EOF) {
			t.Errorf("%s: stream ended with io.EOF without a structured error", label)
			return
		}
		if nextErr != nil {
			assertStructuredError(t, drv.Name(), label+" stream.Next", nextErr)
			return
		}
		if ev.Type == core.EventTurnCompleted {
			t.Errorf("%s: driver fabricated EventTurnCompleted after fault", label)
		}
	}
}

func runMalformedFaultCase(t testT, cfg SuiteConfig) {
	t.Helper()
	if cfg.Fault.InjectMalformedFrame == nil {
		t.Fatalf("conformance: SuiteConfig.Fault.InjectMalformedFrame is required")
		return
	}
	ctx, cancel := caseContext(t)
	defer cancel()
	drv := startDriver(t, ctx, cfg)
	sess := createSession(t, ctx, drv, cfg)
	cfg.Fault.InjectMalformedFrame(drv, sess)
	runFaultStreamAssertions(t, ctx, drv, sess, cfg.Prompts.Malformed, "malformed frame")
}

func runCrashFaultCase(t testT, cfg SuiteConfig) {
	t.Helper()
	if cfg.Fault.InjectProcessCrash == nil {
		t.Fatalf("conformance: SuiteConfig.Fault.InjectProcessCrash is required")
		return
	}
	ctx, cancel := caseContext(t)
	defer cancel()
	drv := startDriver(t, ctx, cfg)
	sess := createSession(t, ctx, drv, cfg)
	cfg.Fault.InjectProcessCrash(drv, sess)
	runFaultStreamAssertions(t, ctx, drv, sess, cfg.Prompts.Crash, "process crash")
}

func runFaultInjectionCase(t testT, cfg SuiteConfig) {
	t.Helper()
	t.Run("MalformedFrame", func(sub testT) { runMalformedFaultCase(sub, cfg) })
	t.Run("ProcessCrash", func(sub testT) { runCrashFaultCase(sub, cfg) })
}

type unsupportedCall struct {
	operation string
	call      func(ctx context.Context) error
}

type optionalPortCase struct {
	name       string
	features   []core.Feature
	implements func(core.Driver) bool
	probe      func(any) bool
	calls      func(ctx context.Context, drv any) []unsupportedCall
}

func optionalPortCases() []optionalPortCase {
	return []optionalPortCase{
		{
			name:     "SessionCatalog",
			features: []core.Feature{core.FeatureSessionCatalog, core.FeatureSessionRename, core.FeatureSessionArchive},
			implements: func(drv core.Driver) bool {
				_, ok := drv.(port.SessionCatalog)
				return ok
			},
			probe: func(v any) bool { _, ok := port.AsSessionCatalog(v); return ok },
			calls: func(ctx context.Context, v any) []unsupportedCall {
				catalog := v.(port.SessionCatalog)
				return []unsupportedCall{
					{"ListSessions", func(ctx context.Context) error {
						_, err := catalog.ListSessions(ctx, port.ListSessionsRequest{})
						return err
					}},
					{"RenameSession", func(ctx context.Context) error {
						return catalog.RenameSession(ctx, "id", "title")
					}},
					{"SetSessionArchived", func(ctx context.Context) error {
						return catalog.SetSessionArchived(ctx, "id", true)
					}},
				}
			},
		},
		{
			name:     "HistoryReader",
			features: []core.Feature{core.FeatureHistory},
			implements: func(drv core.Driver) bool {
				_, ok := drv.(port.HistoryReader)
				return ok
			},
			probe: func(v any) bool { _, ok := port.AsHistoryReader(v); return ok },
			calls: func(ctx context.Context, v any) []unsupportedCall {
				reader := v.(port.HistoryReader)
				return []unsupportedCall{
					{"ReadHistory", func(ctx context.Context) error {
						_, err := reader.ReadHistory(ctx, port.HistoryRequest{})
						return err
					}},
				}
			},
		},
		{
			name:     "ModelAndSettings",
			features: []core.Feature{core.FeatureModels, core.FeatureSkills, core.FeatureSettings},
			implements: func(drv core.Driver) bool {
				_, ok := drv.(port.ModelAndSettings)
				return ok
			},
			probe: func(v any) bool { _, ok := port.AsModelAndSettings(v); return ok },
			calls: func(ctx context.Context, v any) []unsupportedCall {
				ms := v.(port.ModelAndSettings)
				return []unsupportedCall{
					{"ListModels", func(ctx context.Context) error { _, err := ms.ListModels(ctx); return err }},
					{"ListSkills", func(ctx context.Context) error { _, err := ms.ListSkills(ctx); return err }},
					{"ReadSettings", func(ctx context.Context) error {
						_, err := ms.ReadSettings(ctx, port.SettingsScopeGlobal)
						return err
					}},
					{"UpdateSettings", func(ctx context.Context) error {
						_, err := ms.UpdateSettings(ctx, port.SettingsScopeGlobal, nil)
						return err
					}},
				}
			},
		},
		{
			name:     "SessionOperations",
			features: []core.Feature{core.FeatureRecall, core.FeatureFork, core.FeatureCompact},
			implements: func(drv core.Driver) bool {
				_, ok := drv.(port.SessionOperations)
				return ok
			},
			probe: func(v any) bool { _, ok := port.AsSessionOperations(v); return ok },
			calls: func(ctx context.Context, v any) []unsupportedCall {
				ops := v.(port.SessionOperations)
				return []unsupportedCall{
					{"RecallAndSend", func(ctx context.Context) error {
						_, err := ops.RecallAndSend(ctx, port.RecallAndSendRequest{})
						return err
					}},
					{"ForkSession", func(ctx context.Context) error {
						_, err := ops.ForkSession(ctx, port.ForkSessionRequest{})
						return err
					}},
					{"CompactSession", func(ctx context.Context) error {
						_, err := ops.CompactSession(ctx, port.CompactSessionRequest{})
						return err
					}},
				}
			},
		},
		{
			name:     "Observability",
			features: []core.Feature{core.FeatureSubagents, core.FeatureBackgroundTasks},
			implements: func(drv core.Driver) bool {
				_, ok := drv.(port.Observability)
				return ok
			},
			probe: func(v any) bool { _, ok := port.AsObservability(v); return ok },
			calls: func(ctx context.Context, v any) []unsupportedCall {
				obs := v.(port.Observability)
				return []unsupportedCall{
					{"ListSubagents", func(ctx context.Context) error {
						_, err := obs.ListSubagents(ctx, "id")
						return err
					}},
					{"ReadSubagentHistory", func(ctx context.Context) error {
						_, err := obs.ReadSubagentHistory(ctx, port.SubagentHistoryRequest{})
						return err
					}},
					{"ListBackgroundTasks", func(ctx context.Context) error {
						_, err := obs.ListBackgroundTasks(ctx, "id")
						return err
					}},
					{"StopBackgroundTask", func(ctx context.Context) error {
						return obs.StopBackgroundTask(ctx, "id", "task")
					}},
				}
			},
		},
		{
			name:     "UsageQuota",
			features: []core.Feature{core.FeatureUsageQuota},
			implements: func(drv core.Driver) bool {
				_, ok := drv.(port.UsageQuota)
				return ok
			},
			probe: func(v any) bool { _, ok := port.AsUsageQuota(v); return ok },
			calls: func(ctx context.Context, v any) []unsupportedCall {
				quota := v.(port.UsageQuota)
				return []unsupportedCall{
					{"ReadUsageQuota", func(ctx context.Context) error {
						_, err := quota.ReadUsageQuota(ctx)
						return err
					}},
				}
			},
		},
		{
			name:     "ExtensionHook",
			features: []core.Feature{core.FeatureExtensions},
			implements: func(drv core.Driver) bool {
				_, ok := drv.(port.ExtensionHook)
				return ok
			},
			probe: func(v any) bool { _, ok := port.AsExtensionHook(v); return ok },
			calls: func(ctx context.Context, v any) []unsupportedCall {
				hook := v.(port.ExtensionHook)
				return []unsupportedCall{
					{"ListExtensions", func(ctx context.Context) error {
						_, err := hook.ListExtensions(ctx)
						return err
					}},
					{"OperateExtension", func(ctx context.Context) error {
						_, err := hook.OperateExtension(ctx, port.ExtensionOperation{})
						return err
					}},
				}
			},
		},
	}
}

func checkOptionalPort(t testT, ctx context.Context, drv core.Driver, decl core.CapabilityDeclaration, c optionalPortCase) {
	t.Helper()
	declared := false
	for _, feature := range c.features {
		if decl.Supports(feature) {
			declared = true
			break
		}
	}
	implements := c.implements(drv)
	probed := c.probe(drv)
	if declared && !implements {
		t.Errorf("%s: declaration advertises feature but driver does not implement the port", c.name)
		return
	}
	if !implements {
		if probed {
			t.Errorf("%s: probe returned true for a non-implementer", c.name)
		}
		return
	}
	if declared {
		if !probed {
			t.Errorf("%s: declared and implemented port was rejected by safe probe", c.name)
		}
		return
	}
	if probed {
		t.Errorf("%s: undeclared port must not be advertised by safe probe", c.name)
	}
	for _, call := range c.calls(ctx, drv) {
		err := call.call(ctx)
		if err == nil {
			t.Errorf("%s.%s: expected ErrUnsupported, got nil", c.name, call.operation)
			continue
		}
		if !errors.Is(err, core.ErrUnsupported) {
			t.Errorf("%s.%s: expected ErrUnsupported, got %v", c.name, call.operation, err)
		}
		var structured *core.Error
		if !errors.As(err, &structured) {
			t.Errorf("%s.%s: expected *core.Error, got %T", c.name, call.operation, err)
		}
	}
}

func runOptionalPortsCase(t testT, cfg SuiteConfig) {
	t.Helper()
	ctx, cancel := caseContext(t)
	defer cancel()

	drv := startDriver(t, ctx, cfg)
	decl := drv.Declaration()
	for _, pc := range optionalPortCases() {
		checkOptionalPort(t, ctx, drv, decl, pc)
	}
}
