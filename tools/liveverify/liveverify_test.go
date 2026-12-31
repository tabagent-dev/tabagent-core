package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

type mockStream struct {
	events   chan core.Event
	done     chan struct{}
	closeOne sync.Once
	mu       sync.Mutex
	seq      int64
	terminal bool
}

func newMockStream() *mockStream {
	return &mockStream{events: make(chan core.Event, 32), done: make(chan struct{})}
}

func (s *mockStream) push(sessionID, turnID string, eventType core.EventType, apply func(*core.Event)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal {
		return false
	}
	s.seq++
	event := core.Event{
		Type:      eventType,
		SessionID: sessionID,
		TurnID:    turnID,
		Sequence:  s.seq,
		Timestamp: time.Now(),
	}
	if apply != nil {
		apply(&event)
	}
	if isTerminalEvent(event.Type) {
		s.terminal = true
	}
	s.events <- event
	return true
}

func (s *mockStream) Next(ctx context.Context) (core.Event, error) {
	select {
	case event := <-s.events:
		return event, nil
	default:
	}
	s.mu.Lock()
	terminal := s.terminal
	s.mu.Unlock()
	if terminal {
		return core.Event{}, io.EOF
	}
	select {
	case event := <-s.events:
		return event, nil
	case <-s.done:
		return core.Event{}, io.EOF
	case <-ctx.Done():
		return core.Event{}, ctx.Err()
	}
}

func (s *mockStream) Close() error {
	s.closeOne.Do(func() { close(s.done) })
	return nil
}

type mockDriver struct {
	mu              sync.Mutex
	started         bool
	closed          bool
	startErr        error
	nextSession     int
	nextTurn        int
	sessions        map[string]core.Session
	active          map[string]*mockStream
	pendingApproval map[string]*mockStream
	pendingQuestion map[string]*mockStream
	history         []port.Turn
	settings        map[string]any
}

func newMockDriver() *mockDriver {
	return &mockDriver{
		sessions:        make(map[string]core.Session),
		active:          make(map[string]*mockStream),
		pendingApproval: make(map[string]*mockStream),
		pendingQuestion: make(map[string]*mockStream),
		settings:        map[string]any{},
	}
}

func (m *mockDriver) Name() string { return "mock" }

func (m *mockDriver) Declaration() core.CapabilityDeclaration {
	return core.CapabilityDeclaration{
		Driver:  "mock",
		Version: "test",
		Features: []core.Feature{
			core.FeatureStreaming,
			core.FeatureToolEvents,
			core.FeatureApprovals,
			core.FeatureApprovalAlways,
			core.FeatureQuestions,
			core.FeatureInterrupt,
			core.FeatureSessionCatalog,
			core.FeatureHistory,
			core.FeatureModels,
			core.FeatureSettings,
		},
		RuntimePrerequisites: []string{"mock runtime"},
	}
}

func (m *mockDriver) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.startErr != nil {
		return m.startErr
	}
	m.started = true
	return nil
}

func (m *mockDriver) Close(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

func (m *mockDriver) CreateSession(ctx context.Context, req core.CreateSessionRequest) (core.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSession++
	session := core.Session{
		ID:       "mock-session-" + itoa(m.nextSession),
		Driver:   "mock",
		WorkDir:  req.WorkDir,
		Model:    req.Model,
		Metadata: map[string]string{},
	}
	m.sessions[session.ID] = session
	return session, nil
}

func (m *mockDriver) ResumeSession(ctx context.Context, req core.ResumeSessionRequest) (core.Session, error) {
	return core.Session{}, core.Unsupported("mock", "ResumeSession")
}

func (m *mockDriver) recordTurnLocked(sessionID, turnID, prompt string, status port.TurnStatus, text string) {
	now := time.Now().UTC()
	m.history = append(m.history, port.Turn{
		ID:          turnID,
		SessionID:   sessionID,
		Prompt:      prompt,
		Status:      status,
		StartedAt:   now,
		CompletedAt: now,
		Items:       []port.WorkItem{{ID: turnID + "-item", Kind: "message", Role: "assistant", Text: text, Status: string(status), Timestamp: now}},
	})
}

func (m *mockDriver) Send(ctx context.Context, req core.SendRequest) (core.Stream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[req.SessionID]; !ok {
		return nil, core.WrapError(core.ErrSessionNotFound, core.KindNativeRejection, "mock", "Send")
	}
	m.nextTurn++
	turnID := "mock-turn-" + itoa(m.nextTurn)
	stream := newMockStream()
	m.active[req.SessionID] = stream
	switch req.Prompt {
	case promptChat:
		stream.push(req.SessionID, turnID, core.EventTurnStarted, nil)
		stream.push(req.SessionID, turnID, core.EventTextDelta, func(event *core.Event) { event.Text = "ok" })
		stream.push(req.SessionID, turnID, core.EventTurnCompleted, func(event *core.Event) { event.Text = "ok" })
		m.recordTurnLocked(req.SessionID, turnID, req.Prompt, port.TurnStatusCompleted, "ok")
	case promptTool:
		stream.push(req.SessionID, turnID, core.EventTurnStarted, nil)
		stream.push(req.SessionID, turnID, core.EventApprovalRequired, func(event *core.Event) {
			event.Approval = &core.ApprovalRequest{
				ID:        "mock-approval-1",
				SessionID: req.SessionID,
				TurnID:    turnID,
				Tool:      "shell",
				Command:   "pwd",
				Options:   []core.ApprovalDecision{core.ApprovalAllow, core.ApprovalDeny, core.ApprovalAlways},
			}
		})
		m.pendingApproval["mock-approval-1"] = stream
	case promptCancel:
		stream.push(req.SessionID, turnID, core.EventTurnStarted, nil)
	default:
		stream.push(req.SessionID, turnID, core.EventTurnStarted, nil)
		stream.push(req.SessionID, turnID, core.EventTurnCompleted, nil)
	}
	return stream, nil
}

func (m *mockDriver) CancelTurn(ctx context.Context, sessionID, turnID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stream, ok := m.active[sessionID]
	if !ok {
		return core.WrapError(core.ErrTurnNotActive, core.KindNativeRejection, "mock", "CancelTurn")
	}
	stream.push(sessionID, turnID, core.EventTurnCancelled, nil)
	m.recordTurnLocked(sessionID, turnID, promptCancel, port.TurnStatusCancelled, "")
	delete(m.active, sessionID)
	return nil
}

func (m *mockDriver) AnswerApproval(ctx context.Context, ans core.ApprovalAnswer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stream, ok := m.pendingApproval[ans.RequestID]
	if !ok {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, "mock", "AnswerApproval")
	}
	delete(m.pendingApproval, ans.RequestID)
	stream.push(ans.SessionID, ans.TurnID, core.EventQuestionRequired, func(event *core.Event) {
		event.Question = &core.QuestionRequest{
			ID:        "mock-question-1",
			SessionID: ans.SessionID,
			TurnID:    ans.TurnID,
			Items: []core.QuestionItem{{
				ID:       "q1",
				Question: "Pick one",
				Options:  []core.QuestionOption{{Label: "Yes", Value: "yes"}},
			}},
		}
	})
	m.pendingQuestion["mock-question-1"] = stream
	return nil
}

func (m *mockDriver) AnswerQuestion(ctx context.Context, ans core.QuestionAnswer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stream, ok := m.pendingQuestion[ans.RequestID]
	if !ok {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, "mock", "AnswerQuestion")
	}
	delete(m.pendingQuestion, ans.RequestID)
	stream.push(ans.SessionID, ans.TurnID, core.EventToolStarted, func(event *core.Event) {
		event.Tool = &core.ToolEvent{ID: "tool-1", Name: "shell", Status: "started"}
	})
	stream.push(ans.SessionID, ans.TurnID, core.EventToolCompleted, func(event *core.Event) {
		event.Tool = &core.ToolEvent{ID: "tool-1", Name: "shell", Status: "completed", Output: "/tmp"}
	})
	stream.push(ans.SessionID, ans.TurnID, core.EventTextDelta, func(event *core.Event) { event.Text = "done" })
	stream.push(ans.SessionID, ans.TurnID, core.EventTurnCompleted, func(event *core.Event) { event.Text = "done" })
	m.recordTurnLocked(ans.SessionID, ans.TurnID, promptTool, port.TurnStatusCompleted, "done")
	delete(m.active, ans.SessionID)
	return nil
}

func (m *mockDriver) ListModels(ctx context.Context) ([]port.ModelInfo, error) {
	return []port.ModelInfo{{ID: "mock-model", Name: "Mock Model", Provider: "mock", Default: true, Reasoning: true}}, nil
}

func (m *mockDriver) ListSkills(ctx context.Context) ([]port.SkillInfo, error) {
	return nil, core.Unsupported("mock", "ListSkills")
}

func (m *mockDriver) ReadSettings(ctx context.Context, scope port.SettingsScope) (port.Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	values := map[string]any{"model": "mock-model"}
	for key, value := range m.settings {
		values[key] = value
	}
	return port.Settings{Scope: scope, Values: values}, nil
}

func (m *mockDriver) UpdateSettings(ctx context.Context, scope port.SettingsScope, values map[string]any) (port.Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, value := range values {
		m.settings[key] = value
	}
	return port.Settings{Scope: scope, Values: map[string]any{"model": "mock-model"}}, nil
}

func (m *mockDriver) ListSessions(ctx context.Context, req port.ListSessionsRequest) (port.SessionPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	summaries := make([]port.SessionSummary, 0, len(m.sessions))
	for _, session := range m.sessions {
		summaries = append(summaries, port.SessionSummary{ID: session.ID, WorkDir: session.WorkDir, Model: session.Model})
	}
	return port.SessionPage{Sessions: summaries}, nil
}

func (m *mockDriver) RenameSession(ctx context.Context, sessionID, title string) error {
	return core.Unsupported("mock", "RenameSession")
}

func (m *mockDriver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	return core.Unsupported("mock", "SetSessionArchived")
}

func (m *mockDriver) ReadHistory(ctx context.Context, req port.HistoryRequest) (port.HistoryPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	turns := make([]port.Turn, 0, len(m.history))
	for _, turn := range m.history {
		if turn.SessionID == req.SessionID {
			turns = append(turns, turn)
		}
	}
	return port.HistoryPage{Turns: turns}, nil
}

func TestVerificationWithMockDriver(t *testing.T) {
	mock := newMockDriver()
	opts := Options{Driver: "mock", WorkDir: t.TempDir(), Model: "mock-model", Effort: "medium"}
	report := runVerification(context.Background(), mock, opts)
	if report.Status != statusPassed {
		t.Fatalf("expected passed report, got %s: %+v", report.Status, report)
	}
	expectedSteps := []string{
		"start_and_models",
		"stream_chat",
		"tool_approval_probe",
		"cancel_turn",
		"history_read",
		"graceful_close",
	}
	if len(report.Steps) != len(expectedSteps) {
		t.Fatalf("expected %d steps, got %d", len(expectedSteps), len(report.Steps))
	}
	for i, name := range expectedSteps {
		if report.Steps[i].Name != name || report.Steps[i].Status != statusPassed {
			t.Fatalf("step %d unexpected: %+v", i, report.Steps[i])
		}
	}
	if report.Steps[2].Details["approvals_observed"] != 1 || report.Steps[2].Details["questions_observed"] != 1 {
		t.Fatalf("approval/question probe details unexpected: %+v", report.Steps[2].Details)
	}
	if report.Steps[2].Details["tool_observed"] != true {
		t.Fatalf("tool probe should observe tool events: %+v", report.Steps[2].Details)
	}
	if report.Steps[4].Details["turns_count"] != 3 {
		t.Fatalf("history should include chat, tool, and cancelled turns: %+v", report.Steps[4].Details)
	}
	mock.mu.Lock()
	closed := mock.closed
	mock.mu.Unlock()
	if !closed {
		t.Fatal("driver was not closed")
	}
}

func TestVerificationFailureSkipsDependentSteps(t *testing.T) {
	mock := newMockDriver()
	mock.startErr = errors.New("start failed token=supersecret")
	report := runVerification(context.Background(), mock, Options{Driver: "mock", WorkDir: t.TempDir()})
	if report.Status != statusFailed {
		t.Fatalf("expected failed report, got %s", report.Status)
	}
	if report.Steps[0].Status != statusFailed {
		t.Fatalf("first step should fail: %+v", report.Steps[0])
	}
	if strings.Contains(report.Steps[0].Error, "supersecret") {
		t.Fatalf("secret leaked into error: %q", report.Steps[0].Error)
	}
	for _, step := range report.Steps[1:] {
		if step.Status != statusSkipped {
			t.Fatalf("dependent step %s should be skipped, got %s", step.Name, step.Status)
		}
	}
}

func TestReportFilesAndSanitization(t *testing.T) {
	homePath := "/" + "Users" + "/example/work"
	if got := sanitizeText("Authorization: Bearer abcdef123456 token=supersecret " + homePath); strings.Contains(got, "abcdef123456") ||
		strings.Contains(got, "supersecret") || strings.Contains(got, homePath) {
		t.Fatalf("sanitizeText did not redact secrets: %q", got)
	}
	report := Report{
		Driver: "mock",
		Model:  "mock-model",
		Status: statusPassed,
		Steps: []StepResult{{
			Name:       "stream_chat",
			Status:     statusPassed,
			DurationMS: 12,
			Details:    map[string]any{"text_delta_count": 1, "terminal_event": "turn.completed"},
		}},
	}
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "nested", "report.json")
	if err := writeReportFiles(report, reportPath); err != nil {
		t.Fatalf("write reports: %v", err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read json report: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if decoded.Driver != "mock" || len(decoded.Steps) != 1 {
		t.Fatalf("unexpected decoded report: %+v", decoded)
	}
	mdData, err := os.ReadFile(markdownPath(reportPath))
	if err != nil {
		t.Fatalf("read markdown report: %v", err)
	}
	md := string(mdData)
	for _, expected := range []string{"# Live Verification Report", "stream_chat", "turn.completed", "passed"} {
		if !strings.Contains(md, expected) {
			t.Errorf("markdown missing %q:\n%s", expected, md)
		}
	}
}

func TestBuildDriverIncludesACPCapabilities(t *testing.T) {
	for _, name := range []string{"qwen", "kimi", "minimax", "goose", "mimo"} {
		drv, err := buildDriver(Options{Driver: name})
		if err != nil {
			t.Fatalf("buildDriver(%s): %v", name, err)
		}
		if drv.Name() != name {
			t.Fatalf("buildDriver(%s).Name() = %q", name, drv.Name())
		}
	}
}

func TestCLIValidation(t *testing.T) {
	var stdout, stderr strings.Builder
	if code := runCLI(nil, &stdout, &stderr); code != 2 {
		t.Fatalf("missing flags should exit 2, got %d", code)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"--driver", "unknown", "--workdir", t.TempDir()}, &stdout, &stderr); code != 2 {
		t.Fatalf("unknown driver should exit 2, got %d", code)
	}
}
