package pi

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/pirpc"
	"github.com/tabagent-dev/tabagent-core/port"
)

func waitForRetrying(t *testing.T, drv *Driver, sessionID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		drv.mu.Lock()
		target := drv.bySession[sessionID]
		drv.mu.Unlock()
		if target != nil && target.isRetrying() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("turn did not enter retrying state")
}

func collectPiTerminal(t *testing.T, stream core.Stream) []core.Event {
	t.Helper()
	var events []core.Event
	for {
		event, err := stream.Next(context.Background())
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("stream error: %v", err)
			}
			return events
		}
		events = append(events, event)
		if event.Type == core.EventTurnCompleted || event.Type == core.EventTurnFailed || event.Type == core.EventTurnCancelled {
			return events
		}
	}
}

func TestPiAutoRetryRecoveryCompletesWithoutPrematureFailure(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "retry recover"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	defer func() { _ = stream.Close() }()
	events := collectPiTerminal(t, stream)
	sawCompleted := false
	sawText := false
	for _, event := range events {
		if event.Type == core.EventTurnFailed || event.Type == core.EventTurnCancelled {
			t.Fatalf("unexpected terminal event %+v", event)
		}
		if event.Type == core.EventTurnCompleted {
			sawCompleted = true
		}
		if event.Type == core.EventTextDelta && strings.Contains(event.Text, "Recovered after retry") {
			sawText = true
		}
	}
	if !sawCompleted || !sawText {
		t.Fatalf("expected completed recovery with text, got %+v", events)
	}
	history, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: session.ID})
	if err != nil || len(history.Turns) != 1 {
		t.Fatalf("history: %+v err=%v", history, err)
	}
	if history.Turns[0].Status != port.TurnStatusCompleted || history.Turns[0].Error != "" {
		t.Fatalf("recovered history turn = %+v, want completed without error", history.Turns[0])
	}
}

func TestPiAutoRetryExhaustedSettlesAsFailed(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "retry exhausted"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	defer func() { _ = stream.Close() }()
	events := collectPiTerminal(t, stream)
	if len(events) == 0 || events[len(events)-1].Type != core.EventTurnFailed {
		t.Fatalf("expected failed terminal event, got %+v", events)
	}
	history, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: session.ID})
	if err != nil || len(history.Turns) != 1 {
		t.Fatalf("history: %+v err=%v", history, err)
	}
	if history.Turns[0].Status != port.TurnStatusFailed || history.Turns[0].Error == "" {
		t.Fatalf("exhausted history turn = %+v, want failed with error", history.Turns[0])
	}
}

func assertActiveRetryHistory(t *testing.T, drv *Driver, ctx context.Context, sessionID string) {
	t.Helper()
	history, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: sessionID})
	if err != nil || len(history.Turns) != 1 {
		t.Fatalf("active history: %+v err=%v", history, err)
	}
	active := history.Turns[0]
	if active.Status != port.TurnStatusRunning || active.Error != "" || !active.CompletedAt.IsZero() {
		t.Fatalf("active retry history turn = %+v, want running without error", active)
	}
}

func activeTurnIDForSession(t *testing.T, drv *Driver, sessionID string) string {
	t.Helper()
	drv.mu.Lock()
	defer drv.mu.Unlock()
	for id, target := range drv.active {
		if target.sessionID == sessionID {
			return id
		}
	}
	return ""
}

func assertAbortRetryBeforeAbort(t *testing.T, logPath string) {
	t.Helper()
	rawLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read command log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
	if len(lines) < 2 || lines[0] != "abort_retry" || lines[1] != "abort" {
		t.Fatalf("command order = %v, want abort_retry then abort", lines)
	}
}

func TestPiCancelDuringRetrySendsAbortRetryAndProtectsActiveHistory(t *testing.T) {
	logPath := t.TempDir() + "/commands.log"
	t.Setenv("GO_WANT_PI_STUB_COMMAND_LOG", logPath)
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "retry cancel"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	defer func() { _ = stream.Close() }()
	waitForRetrying(t, drv, session.ID)
	assertActiveRetryHistory(t, drv, ctx, session.ID)
	turnID := activeTurnIDForSession(t, drv, session.ID)
	if turnID == "" {
		t.Fatal("active turn missing")
	}
	if err := drv.CancelTurn(ctx, session.ID, turnID); err != nil {
		t.Fatalf("cancel during retry: %v", err)
	}
	assertAbortRetryBeforeAbort(t, logPath)
	events := collectPiTerminal(t, stream)
	if len(events) == 0 || events[len(events)-1].Type != core.EventTurnCancelled {
		t.Fatalf("expected cancelled terminal event, got %+v", events)
	}
}

func TestPiMessagesToTurnsClearsTransientFailureOnContinuation(t *testing.T) {
	messages := []pirpc.AgentMessage{
		{Role: "user", Content: []byte(`"do work"`)},
		{Role: "assistant", StopReason: "error", ErrorMessage: "connection reset", Content: []byte(`[]`)},
		{Role: "assistant", StopReason: "toolUse", Content: []byte(`[{"type":"text","text":"continuing"}]`)},
	}
	turns := messagesToTurns(messages, "session-1")
	if len(turns) != 1 || turns[0].Status != port.TurnStatusCompleted || turns[0].Error != "" {
		t.Fatalf("transient failure was not cleared: %+v", turns)
	}
	active := messagesToTurns(messages[:2], "session-1", true)
	if len(active) != 1 || active[0].Status != port.TurnStatusRunning || active[0].Error != "" {
		t.Fatalf("active retry turn was not protected: %+v", active)
	}
	terminal := messagesToTurns([]pirpc.AgentMessage{
		{Role: "user", Content: []byte(`"do work"`)},
		{Role: "assistant", StopReason: "error", ErrorMessage: "retries exhausted", Content: []byte(`[]`)},
	}, "session-1")
	if len(terminal) != 1 || terminal[0].Status != port.TurnStatusFailed || terminal[0].Error == "" {
		t.Fatalf("genuine terminal failure was not preserved: %+v", terminal)
	}
}
