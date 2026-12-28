package conformance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

type mockOptions struct {
	bugFabricateMalformed bool
	bugDowngradeAlways    bool
}

type mockSessionMeta struct {
	title    string
	archived bool
}

type mockAnswer struct {
	decision core.ApprovalDecision
	answers  map[string][]string
}

const (
	phaseStart            = "start"
	phaseSimpleDelta1     = "simple-delta-1"
	phaseSimpleDelta2     = "simple-delta-2"
	phaseSimpleComplete   = "simple-complete"
	phaseApprovalPrompt   = "approval-prompt"
	phaseApprovalWait     = "approval-wait"
	phaseApprovalComplete = "approval-complete"
	phaseQuestionPrompt   = "question-prompt"
	phaseQuestionWait     = "question-wait"
	phaseQuestionComplete = "question-complete"
	phaseSlowDelta        = "slow-delta"
	phaseSlowWait         = "slow-wait"
	phaseMalformed        = "malformed"
	phaseCrashAfterStart  = "crash-after-start"
	phaseDone             = "done"
)

type mockTurn struct {
	driver     *mockDriver
	sessionID  string
	turnID     string
	mode       string
	phase      string
	resultText string
	seq        int64
	cancelCh   chan struct{}
	closedCh   chan struct{}
	answerCh   chan mockAnswer
	cancelOnce sync.Once
	closedOnce sync.Once
}

func (t *mockTurn) event(eventType core.EventType, text string) core.Event {
	t.seq++
	return core.Event{
		Type:      eventType,
		SessionID: t.sessionID,
		TurnID:    t.turnID,
		Sequence:  t.seq,
		Timestamp: time.Now(),
		Text:      text,
	}
}

func (t *mockTurn) closeCancel() {
	t.cancelOnce.Do(func() { close(t.cancelCh) })
}

func (t *mockTurn) closeClosed() {
	t.closedOnce.Do(func() { close(t.closedCh) })
}

func (t *mockTurn) isClosed() bool {
	select {
	case <-t.closedCh:
		return true
	default:
		return false
	}
}

type mockDriver struct {
	port.UnsupportedHistoryReader
	port.UnsupportedModelAndSettings
	port.UnsupportedSessionOperations
	port.UnsupportedObservability
	port.UnsupportedExtensionHook

	opts mockOptions

	mu            sync.Mutex
	started       bool
	closed        bool
	sessions      map[string]core.Session
	sessionMeta   map[string]*mockSessionMeta
	nextID        int
	active        map[string]*mockTurn
	approvalTurns map[string]*mockTurn
	questionTurns map[string]*mockTurn
	malformedNext bool
	crashNext     bool
}

func newMockDriver(opts mockOptions) *mockDriver {
	return &mockDriver{
		opts:                         opts,
		sessions:                     make(map[string]core.Session),
		sessionMeta:                  make(map[string]*mockSessionMeta),
		active:                       make(map[string]*mockTurn),
		approvalTurns:                make(map[string]*mockTurn),
		questionTurns:                make(map[string]*mockTurn),
		UnsupportedHistoryReader:     port.UnsupportedHistoryReader{Driver: "mock"},
		UnsupportedModelAndSettings:  port.UnsupportedModelAndSettings{Driver: "mock"},
		UnsupportedSessionOperations: port.UnsupportedSessionOperations{Driver: "mock"},
		UnsupportedObservability:     port.UnsupportedObservability{Driver: "mock"},
		UnsupportedExtensionHook:     port.UnsupportedExtensionHook{Driver: "mock"},
	}
}

func (d *mockDriver) Name() string { return "mock" }

func (d *mockDriver) Declaration() core.CapabilityDeclaration {
	return core.CapabilityDeclaration{
		Driver:  "mock",
		Version: "1.0.0",
		Features: []core.Feature{
			core.FeatureStreaming,
			core.FeatureReasoningSummary,
			core.FeatureToolEvents,
			core.FeatureApprovals,
			core.FeatureQuestions,
			core.FeatureInterrupt,
			core.FeatureSessionCatalog,
			core.FeatureUsageQuota,
		},
		RuntimePrerequisites: []string{"none"},
	}
}

func (d *mockDriver) requireOpenLocked(operation string) error {
	if d.closed {
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, "mock", operation)
	}
	if !d.started {
		return core.WrapError(core.ErrDriverNotStarted, core.KindUnavailable, "mock", operation)
	}
	return nil
}

func (d *mockDriver) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, "mock", "Start")
	}
	d.started = true
	return nil
}

func (d *mockDriver) Close(ctx context.Context) error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.started = false
	turns := make([]*mockTurn, 0, len(d.active))
	for _, turn := range d.active {
		turns = append(turns, turn)
	}
	d.mu.Unlock()
	for _, turn := range turns {
		turn.closeClosed()
		d.removeTurn(turn)
	}
	return nil
}

func (d *mockDriver) CreateSession(ctx context.Context, req core.CreateSessionRequest) (core.Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOpenLocked("CreateSession"); err != nil {
		return core.Session{}, err
	}
	d.nextID++
	id := fmt.Sprintf("mock-session-%d", d.nextID)
	sess := core.Session{ID: id, Driver: "mock", WorkDir: req.WorkDir, Model: req.Model}
	d.sessions[id] = sess
	d.sessionMeta[id] = &mockSessionMeta{}
	return sess, nil
}

func (d *mockDriver) ResumeSession(ctx context.Context, req core.ResumeSessionRequest) (core.Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOpenLocked("ResumeSession"); err != nil {
		return core.Session{}, err
	}
	sess, ok := d.sessions[req.SessionID]
	if !ok {
		return core.Session{}, core.WrapError(core.ErrSessionNotFound, core.KindNativeRejection, "mock", "ResumeSession")
	}
	if req.WorkDir != "" {
		sess.WorkDir = req.WorkDir
		d.sessions[sess.ID] = sess
	}
	return sess, nil
}

func (d *mockDriver) selectModeLocked(prompt string) string {
	if d.malformedNext {
		return "malformed"
	}
	if d.crashNext {
		return "crash"
	}
	lower := strings.ToLower(prompt)
	switch {
	case strings.HasPrefix(lower, "approval"):
		return "approval"
	case strings.HasPrefix(lower, "question"):
		return "question"
	case strings.Contains(lower, "slow") || strings.Contains(lower, "cancel"):
		return "slow"
	default:
		return "simple"
	}
}

func (d *mockDriver) Send(ctx context.Context, req core.SendRequest) (core.Stream, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOpenLocked("Send"); err != nil {
		return nil, err
	}
	if _, ok := d.sessions[req.SessionID]; !ok {
		return nil, core.WrapError(core.ErrSessionNotFound, core.KindNativeRejection, "mock", "Send")
	}
	for _, turn := range d.active {
		if turn.sessionID == req.SessionID {
			return nil, core.WrapError(core.ErrSessionBusy, core.KindNativeRejection, "mock", "Send")
		}
	}
	d.nextID++
	turnID := fmt.Sprintf("mock-turn-%d", d.nextID)
	turn := &mockTurn{
		driver:    d,
		sessionID: req.SessionID,
		turnID:    turnID,
		mode:      d.selectModeLocked(req.Prompt),
		phase:     phaseStart,
		cancelCh:  make(chan struct{}),
		closedCh:  make(chan struct{}),
		answerCh:  make(chan mockAnswer, 1),
	}
	d.malformedNext = false
	d.crashNext = false
	d.active[turnID] = turn
	return &mockStream{turn: turn}, nil
}

func (d *mockDriver) CancelTurn(ctx context.Context, sessionID, turnID string) error {
	d.mu.Lock()
	if err := d.requireOpenLocked("CancelTurn"); err != nil {
		d.mu.Unlock()
		return err
	}
	if _, ok := d.sessions[sessionID]; !ok {
		d.mu.Unlock()
		return core.WrapError(core.ErrSessionNotFound, core.KindNativeRejection, "mock", "CancelTurn")
	}
	turn, ok := d.active[turnID]
	if !ok || turn.sessionID != sessionID {
		d.mu.Unlock()
		return core.WrapError(core.ErrTurnNotActive, core.KindNativeRejection, "mock", "CancelTurn")
	}
	d.mu.Unlock()
	turn.closeCancel()
	return nil
}

func (d *mockDriver) AnswerApproval(ctx context.Context, ans core.ApprovalAnswer) error {
	d.mu.Lock()
	if err := d.requireOpenLocked("AnswerApproval"); err != nil {
		d.mu.Unlock()
		return err
	}
	turn, ok := d.approvalTurns[ans.RequestID]
	if !ok {
		d.mu.Unlock()
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, "mock", "AnswerApproval")
	}
	delete(d.approvalTurns, ans.RequestID)
	d.mu.Unlock()

	decision := ans.Decision
	if decision == core.ApprovalAlways && !d.Declaration().Supports(core.FeatureApprovalAlways) {
		if !d.opts.bugDowngradeAlways {
			return core.Unsupported("mock", "AnswerApproval")
		}
		decision = core.ApprovalAllow
	}
	if decision != core.ApprovalAllow && decision != core.ApprovalDeny && decision != core.ApprovalAlways {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, "mock", "AnswerApproval")
	}
	select {
	case turn.answerCh <- mockAnswer{decision: decision}:
	default:
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, "mock", "AnswerApproval")
	}
	return nil
}

func (d *mockDriver) AnswerQuestion(ctx context.Context, ans core.QuestionAnswer) error {
	d.mu.Lock()
	if err := d.requireOpenLocked("AnswerQuestion"); err != nil {
		d.mu.Unlock()
		return err
	}
	turn, ok := d.questionTurns[ans.RequestID]
	if !ok {
		d.mu.Unlock()
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, "mock", "AnswerQuestion")
	}
	delete(d.questionTurns, ans.RequestID)
	d.mu.Unlock()
	if len(ans.Answers) == 0 {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, "mock", "AnswerQuestion")
	}
	copied := make(map[string][]string, len(ans.Answers))
	for key, values := range ans.Answers {
		copied[key] = append([]string(nil), values...)
	}
	select {
	case turn.answerCh <- mockAnswer{answers: copied}:
	default:
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, "mock", "AnswerQuestion")
	}
	return nil
}

func (d *mockDriver) removeTurn(turn *mockTurn) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active[turn.turnID] == turn {
		delete(d.active, turn.turnID)
	}
	for id, candidate := range d.approvalTurns {
		if candidate == turn {
			delete(d.approvalTurns, id)
		}
	}
	for id, candidate := range d.questionTurns {
		if candidate == turn {
			delete(d.questionTurns, id)
		}
	}
}

func (d *mockDriver) ListSessions(ctx context.Context, req port.ListSessionsRequest) (port.SessionPage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOpenLocked("ListSessions"); err != nil {
		return port.SessionPage{}, err
	}
	page := port.SessionPage{}
	for id, sess := range d.sessions {
		meta := d.sessionMeta[id]
		if meta == nil {
			meta = &mockSessionMeta{}
		}
		if meta.archived && !req.IncludeArchived {
			continue
		}
		page.Sessions = append(page.Sessions, port.SessionSummary{
			ID:       sess.ID,
			Title:    meta.title,
			WorkDir:  sess.WorkDir,
			Model:    sess.Model,
			Archived: meta.archived,
		})
	}
	return page, nil
}

func (d *mockDriver) RenameSession(ctx context.Context, sessionID, title string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOpenLocked("RenameSession"); err != nil {
		return err
	}
	meta, ok := d.sessionMeta[sessionID]
	if !ok {
		return core.WrapError(core.ErrSessionNotFound, core.KindNativeRejection, "mock", "RenameSession")
	}
	meta.title = title
	return nil
}

func (d *mockDriver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOpenLocked("SetSessionArchived"); err != nil {
		return err
	}
	meta, ok := d.sessionMeta[sessionID]
	if !ok {
		return core.WrapError(core.ErrSessionNotFound, core.KindNativeRejection, "mock", "SetSessionArchived")
	}
	meta.archived = archived
	return nil
}

func (d *mockDriver) ReadUsageQuota(ctx context.Context) (port.UsageQuotaSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.requireOpenLocked("ReadUsageQuota"); err != nil {
		return port.UsageQuotaSnapshot{}, err
	}
	return port.UsageQuotaSnapshot{
		Windows: []port.QuotaWindow{
			{Name: "daily", Unit: "requests", Used: 1, Limit: 100, Remaining: 99},
		},
		UpdatedAt: time.Now(),
	}, nil
}

type mockStream struct {
	turn *mockTurn
}

func (s *mockStream) Next(ctx context.Context) (core.Event, error) {
	return s.turn.driver.nextEvent(ctx, s.turn)
}

func (s *mockStream) Close() error {
	s.turn.closeClosed()
	s.turn.driver.removeTurn(s.turn)
	return nil
}

func mockStructuredError(kind core.ErrorKind, operation string, cause error) error {
	return &core.Error{Kind: kind, Driver: "mock", Operation: operation, Cause: cause}
}

func (d *mockDriver) nextEvent(ctx context.Context, turn *mockTurn) (core.Event, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		d.removeTurn(turn)
		return core.Event{}, err
	}
	if turn.isClosed() {
		d.removeTurn(turn)
		return core.Event{}, core.WrapError(core.ErrTurnStopped, core.KindNativeRejection, "mock", "stream.Next")
	}
	switch turn.phase {
	case phaseStart:
		return d.nextStart(turn)
	case phaseSimpleDelta1, phaseSimpleDelta2, phaseSimpleComplete:
		return d.nextSimple(turn)
	case phaseApprovalPrompt, phaseApprovalWait, phaseApprovalComplete:
		return d.nextApproval(ctx, turn)
	case phaseQuestionPrompt, phaseQuestionWait, phaseQuestionComplete:
		return d.nextQuestion(ctx, turn)
	case phaseSlowDelta, phaseSlowWait:
		return d.nextSlow(ctx, turn)
	case phaseMalformed:
		return d.nextMalformed(turn)
	case phaseCrashAfterStart:
		return d.nextCrash(turn)
	default:
		return core.Event{}, io.EOF
	}
}

func (d *mockDriver) nextStart(turn *mockTurn) (core.Event, error) {
	ev := turn.event(core.EventTurnStarted, "")
	switch turn.mode {
	case "approval":
		turn.phase = phaseApprovalPrompt
	case "question":
		turn.phase = phaseQuestionPrompt
	case "slow":
		turn.phase = phaseSlowDelta
	case "malformed":
		turn.phase = phaseMalformed
	case "crash":
		turn.phase = phaseCrashAfterStart
	default:
		turn.phase = phaseSimpleDelta1
	}
	return ev, nil
}

func (d *mockDriver) nextSimple(turn *mockTurn) (core.Event, error) {
	switch turn.phase {
	case phaseSimpleDelta1:
		turn.phase = phaseSimpleDelta2
		return turn.event(core.EventTextDelta, "Hello "), nil
	case phaseSimpleDelta2:
		turn.phase = phaseSimpleComplete
		return turn.event(core.EventTextDelta, "world"), nil
	default:
		turn.phase = phaseDone
		ev := turn.event(core.EventTurnCompleted, "Hello world")
		d.removeTurn(turn)
		return ev, nil
	}
}

func (d *mockDriver) nextApproval(ctx context.Context, turn *mockTurn) (core.Event, error) {
	switch turn.phase {
	case phaseApprovalPrompt:
		reqID := "mock-approval-" + turn.turnID
		req := &core.ApprovalRequest{
			ID:        reqID,
			SessionID: turn.sessionID,
			TurnID:    turn.turnID,
			Tool:      "mock_tool",
			Command:   "mock",
			Options:   []core.ApprovalDecision{core.ApprovalAllow, core.ApprovalDeny},
		}
		d.mu.Lock()
		d.approvalTurns[reqID] = turn
		d.mu.Unlock()
		turn.phase = phaseApprovalWait
		ev := turn.event(core.EventApprovalRequired, "")
		ev.Approval = req
		return ev, nil
	case phaseApprovalWait:
		return waitForTurnAnswer(ctx, turn, func(ans mockAnswer) core.Event {
			turn.resultText = "approval " + string(ans.decision)
			turn.phase = phaseApprovalComplete
			return turn.event(core.EventTextDelta, turn.resultText)
		})
	default:
		turn.phase = phaseDone
		ev := turn.event(core.EventTurnCompleted, turn.resultText)
		d.removeTurn(turn)
		return ev, nil
	}
}

func (d *mockDriver) nextQuestion(ctx context.Context, turn *mockTurn) (core.Event, error) {
	switch turn.phase {
	case phaseQuestionPrompt:
		reqID := "mock-question-" + turn.turnID
		req := &core.QuestionRequest{
			ID:        reqID,
			SessionID: turn.sessionID,
			TurnID:    turn.turnID,
			Items: []core.QuestionItem{
				{
					ID:       "choice",
					Header:   "Choice",
					Question: "Pick one",
					Options: []core.QuestionOption{
						{Label: "Alpha", Value: "alpha"},
						{Label: "Beta", Value: "beta"},
					},
				},
			},
		}
		d.mu.Lock()
		d.questionTurns[reqID] = turn
		d.mu.Unlock()
		turn.phase = phaseQuestionWait
		ev := turn.event(core.EventQuestionRequired, "")
		ev.Question = req
		return ev, nil
	case phaseQuestionWait:
		return waitForTurnAnswer(ctx, turn, func(ans mockAnswer) core.Event {
			turn.resultText = "answers " + joinAnswerValues(ans.answers)
			turn.phase = phaseQuestionComplete
			return turn.event(core.EventTextDelta, turn.resultText)
		})
	default:
		turn.phase = phaseDone
		ev := turn.event(core.EventTurnCompleted, turn.resultText)
		d.removeTurn(turn)
		return ev, nil
	}
}

func joinAnswerValues(answers map[string][]string) string {
	keys := make([]string, 0, len(answers))
	for key := range answers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var values []string
	for _, key := range keys {
		values = append(values, answers[key]...)
	}
	return strings.Join(values, ",")
}

func waitForTurnAnswer(ctx context.Context, turn *mockTurn, onAnswer func(mockAnswer) core.Event) (core.Event, error) {
	select {
	case ans := <-turn.answerCh:
		return onAnswer(ans), nil
	case <-turn.cancelCh:
		turn.phase = phaseDone
		ev := turn.event(core.EventTurnCancelled, "")
		turn.driver.removeTurn(turn)
		return ev, nil
	case <-turn.closedCh:
		turn.driver.removeTurn(turn)
		return core.Event{}, core.WrapError(core.ErrTurnStopped, core.KindNativeRejection, "mock", "stream.Next")
	case <-ctx.Done():
		turn.driver.removeTurn(turn)
		return core.Event{}, ctx.Err()
	}
}

func (d *mockDriver) nextSlow(ctx context.Context, turn *mockTurn) (core.Event, error) {
	if turn.phase == phaseSlowDelta {
		select {
		case <-turn.cancelCh:
			turn.phase = phaseDone
			ev := turn.event(core.EventTurnCancelled, "")
			d.removeTurn(turn)
			return ev, nil
		default:
		}
		turn.phase = phaseSlowWait
		return turn.event(core.EventTextDelta, "working"), nil
	}
	select {
	case <-turn.cancelCh:
		turn.phase = phaseDone
		ev := turn.event(core.EventTurnCancelled, "")
		d.removeTurn(turn)
		return ev, nil
	case <-turn.closedCh:
		d.removeTurn(turn)
		return core.Event{}, core.WrapError(core.ErrTurnStopped, core.KindNativeRejection, "mock", "stream.Next")
	case <-ctx.Done():
		d.removeTurn(turn)
		return core.Event{}, ctx.Err()
	case <-time.After(30 * time.Second):
		turn.phase = phaseDone
		ev := turn.event(core.EventTurnCompleted, "slow done")
		d.removeTurn(turn)
		return ev, nil
	}
}

func (d *mockDriver) nextMalformed(turn *mockTurn) (core.Event, error) {
	turn.phase = phaseDone
	if d.opts.bugFabricateMalformed {
		ev := turn.event(core.EventTurnCompleted, "fabricated completion")
		d.removeTurn(turn)
		return ev, nil
	}
	d.removeTurn(turn)
	return core.Event{}, mockStructuredError(core.KindNativeFailure, "stream.Next", errors.New("malformed protocol frame"))
}

func (d *mockDriver) nextCrash(turn *mockTurn) (core.Event, error) {
	turn.phase = phaseDone
	d.removeTurn(turn)
	return core.Event{}, mockStructuredError(core.KindUnavailable, "stream.Next", errors.New("process crashed: simulated exit status 137"))
}

func mockSuiteConfig(opts mockOptions) SuiteConfig {
	return SuiteConfig{
		NewDriver: func() core.Driver { return newMockDriver(opts) },
		Fault: SuiteFaultHooks{
			InjectMalformedFrame: func(drv core.Driver, sess core.Session) {
				if mock, ok := drv.(*mockDriver); ok {
					mock.mu.Lock()
					mock.malformedNext = true
					mock.mu.Unlock()
				}
			},
			InjectProcessCrash: func(drv core.Driver, sess core.Session) {
				if mock, ok := drv.(*mockDriver); ok {
					mock.mu.Lock()
					mock.crashNext = true
					mock.mu.Unlock()
				}
			},
		},
		CheckNoProcessResidue: func() error { return nil },
	}
}

type fakeResults struct {
	mu       sync.Mutex
	failures []string
}

func (r *fakeResults) add(format string, args ...any) {
	r.mu.Lock()
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
	r.mu.Unlock()
}

func (r *fakeResults) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.failures...)
}

type fakeFatalSignal struct{}

type fakeT struct {
	name     string
	path     string
	results  *fakeResults
	mu       sync.Mutex
	cleanups []func()
}

func newFakeRoot() *fakeT {
	return &fakeT{name: "root", results: &fakeResults{}}
}

func (f *fakeT) Helper() {}

func (f *fakeT) Errorf(format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	if f.path == "" {
		f.results.add("%s", message)
		return
	}
	f.results.add("%s: %s", f.path, message)
}

func (f *fakeT) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	panic(fakeFatalSignal{})
}

func (f *fakeT) Cleanup(fn func()) {
	f.mu.Lock()
	f.cleanups = append(f.cleanups, fn)
	f.mu.Unlock()
}

func (f *fakeT) TempDir() string {
	dir, err := os.MkdirTemp("", "conformance-fake-*")
	if err != nil {
		f.Errorf("TempDir: %v", err)
		return os.TempDir()
	}
	f.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func (f *fakeT) Run(name string, fn func(testT)) {
	childPath := name
	if f.path != "" {
		childPath = f.path + "/" + name
	}
	child := &fakeT{name: name, path: childPath, results: f.results}
	func() {
		defer func() {
			recovered := recover()
			if recovered != nil {
				if _, ok := recovered.(fakeFatalSignal); !ok {
					panic(recovered)
				}
			}
			child.runCleanups()
		}()
		fn(child)
	}()
}

func (f *fakeT) runCleanups() {
	f.mu.Lock()
	cleanups := f.cleanups
	f.cleanups = nil
	f.mu.Unlock()
	for i := len(cleanups) - 1; i >= 0; i-- {
		cleanups[i]()
	}
}

func runSuiteWithFake(opts mockOptions) []string {
	root := newFakeRoot()
	runSuite(root, mockSuiteConfig(opts))
	return root.results.list()
}

func requireFailureMatching(t *testing.T, failures []string, substrings ...string) {
	t.Helper()
	for _, failure := range failures {
		matches := true
		for _, substring := range substrings {
			if !strings.Contains(failure, substring) {
				matches = false
				break
			}
		}
		if matches {
			return
		}
	}
	t.Fatalf("expected failure containing %v, got:\n%s", substrings, strings.Join(failures, "\n"))
}

func TestMockDriverPassesSuite(t *testing.T) {
	RunDriverSuite(t, mockSuiteConfig(mockOptions{}))
}

func TestMockSuitePassesWithFakeReporter(t *testing.T) {
	failures := runSuiteWithFake(mockOptions{})
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %s", strings.Join(failures, "\n"))
	}
}

func TestSuiteCatchesFabricatedCompletionOnMalformedFrame(t *testing.T) {
	failures := runSuiteWithFake(mockOptions{bugFabricateMalformed: true})
	requireFailureMatching(t, failures, "FaultInjection/MalformedFrame", "EventTurnCompleted")
}

func TestSuiteCatchesApprovalAlwaysDowngrade(t *testing.T) {
	failures := runSuiteWithFake(mockOptions{bugDowngradeAlways: true})
	requireFailureMatching(t, failures, "ApprovalsAndQuestions", "ErrUnsupported")
}
