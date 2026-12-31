package acpdriver

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/testutil/acpstub"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/port"
)

func TestACPDriverStubHelperProcess(t *testing.T) {
	acpstub.RunIfEnv("GO_WANT_ACPD_DRIVER_STUB", acpstub.Options{
		ServerName:       "acpdriver-stub",
		StrictSessionCwd: true,
		Models:           []acpstub.Model{{ID: "test-model", Name: "Test Model"}},
		CurrentModelID:   "test-model",
		ConfigOptions:    []acpstub.ConfigOption{{ID: "model", Category: "model", CurrentValue: "test-model"}},
	})
}

func testDriverConfig() Config {
	return Config{
		Name:                  "acpdriver-test",
		Version:               "0.1.0",
		Binary:                os.Args[0],
		Args:                  []string{"-test.run=TestACPDriverStubHelperProcess", "--", "stub"},
		Env:                   append(os.Environ(), "GO_WANT_ACPD_DRIVER_STUB=1"),
		GracePeriod:           200 * time.Millisecond,
		Features:              []core.Feature{core.FeatureStreaming, core.FeatureReasoningSummary, core.FeatureToolEvents, core.FeatureApprovals, core.FeatureInterrupt, core.FeatureSessionCatalog, core.FeatureHistory, core.FeatureModels, core.FeatureSettings},
		CancelFallbackTimeout: 200 * time.Millisecond,
	}
}

func startTestDriver(t *testing.T, mutate func(*Config)) *Driver {
	t.Helper()
	cfg := testDriverConfig()
	if mutate != nil {
		mutate(&cfg)
	}
	d := New(cfg)
	if err := d.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	return d
}

func TestTerminalToolSettlement(t *testing.T) {
	d := startTestDriver(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	session, err := d.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	stream, err := d.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "unfinished tool"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	var events []core.Event
	for ev, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
		events = append(events, ev)
	}
	toolIndex, terminalIndex := -1, -1
	for i, ev := range events {
		if ev.Type == core.EventToolCompleted && ev.ItemID == "tool-open" {
			if ev.Tool == nil || ev.Tool.Status != "completed" || ev.Tool.IsError {
				t.Fatalf("unexpected settled tool event: %+v", ev.Tool)
			}
			toolIndex = i
		}
		if ev.Type == core.EventTurnCompleted {
			terminalIndex = i
		}
	}
	if toolIndex < 0 || terminalIndex < 0 || toolIndex > terminalIndex {
		t.Fatalf("expected settled tool event before terminal, events=%+v", events)
	}
}

func TestCancelFallbackConverges(t *testing.T) {
	t.Setenv("GO_WANT_ACP_STUB_IGNORE_CANCEL", "1")
	d := startTestDriver(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	session, err := d.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	stream, err := d.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "slow cancel"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	first, err := stream.Next(ctx)
	if err != nil || first.Type != core.EventTurnStarted {
		t.Fatalf("first event: %+v err=%v", first, err)
	}
	if err := d.CancelTurn(ctx, session.ID, first.TurnID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	var terminal core.Event
	for {
		ev, nextErr := stream.Next(ctx)
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			t.Fatalf("stream error: %v", nextErr)
		}
		if isTerminalEvent(ev.Type) {
			terminal = ev
			break
		}
	}
	if terminal.Type != core.EventTurnCancelled {
		t.Fatalf("expected fallback cancellation terminal, got %+v", terminal)
	}
	_ = stream.Close()
}

func TestReadHistoryPaginatesSessionList(t *testing.T) {
	t.Setenv("GO_WANT_ACP_STUB_NO_SESSION_UPDATES", "1")
	t.Setenv("GO_WANT_ACP_STUB_MAX_LIST_PAGE", "1")
	d := startTestDriver(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	firstWorkDir := t.TempDir()
	secondWorkDir := t.TempDir()
	if _, err := d.CreateSession(ctx, core.CreateSessionRequest{WorkDir: firstWorkDir}); err != nil {
		t.Fatalf("create first: %v", err)
	}
	second, err := d.CreateSession(ctx, core.CreateSessionRequest{WorkDir: secondWorkDir})
	if err != nil {
		t.Fatalf("create second: %v", err)
	}
	stream, err := d.Send(ctx, core.SendRequest{SessionID: second.ID, Prompt: "hello"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	for _, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
	}
	_ = stream.Close()
	// Drop the cached workdir so ReadHistory must resolve it across pages.
	d.mu.Lock()
	delete(d.sessions, second.ID)
	d.mu.Unlock()
	history, err := d.ReadHistory(ctx, port.HistoryRequest{SessionID: second.ID})
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	if len(history.Turns) == 0 {
		t.Fatal("expected replayed history turns")
	}
}

func TestReplayUpdateFilterDropsSyntheticUpdates(t *testing.T) {
	t.Setenv("GO_WANT_ACP_STUB_NO_SESSION_UPDATES", "1")
	t.Setenv("GO_WANT_ACP_STUB_LOAD_UPDATES", "1")
	d := startTestDriver(t, func(cfg *Config) {
		cfg.ReplayUpdateFilter = func(update acp.Update) bool { return update.Synthetic }
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	session, err := d.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	history, err := d.ReadHistory(ctx, port.HistoryRequest{SessionID: session.ID})
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	if len(history.Turns) == 0 {
		t.Fatal("expected replayed turn")
	}
	var texts []string
	for _, turn := range history.Turns {
		for _, item := range turn.Items {
			texts = append(texts, item.Text)
		}
	}
	joined := strings.Join(texts, "|")
	if strings.Contains(joined, "system-reminder") {
		t.Fatalf("synthetic update was not filtered: %q", joined)
	}
	if !strings.Contains(joined, "replayed") {
		t.Fatalf("expected genuine replayed content, got %q", joined)
	}
}
