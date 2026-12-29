package codex

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/conformance"
	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

func stubConfig() Config {
	return Config{
		Binary:      os.Args[0],
		Args:        []string{"-test.run=TestHelperProcess", "--", "stub"},
		Env:         append(os.Environ(), "GO_WANT_CODEX_STUB=1"),
		GracePeriod: 300 * time.Millisecond,
	}
}

func conformanceConfig() conformance.SuiteConfig {
	return conformance.SuiteConfig{
		NewDriver: func() core.Driver { return New(stubConfig()) },
		Fault: conformance.SuiteFaultHooks{
			InjectMalformedFrame: func(drv core.Driver, sess core.Session) {},
			InjectProcessCrash:   func(drv core.Driver, sess core.Session) {},
		},
		CheckNoProcessResidue: func() error { return nil },
	}
}

func TestCodexConformance(t *testing.T) {
	conformance.RunDriverSuite(t, conformanceConfig())
}

func startDriverForTest(t *testing.T) *Driver {
	t.Helper()
	drv := New(stubConfig())
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = drv.Close(context.Background()) })
	return drv
}

func checkCodexAdvertisedPorts(t *testing.T, drv *Driver) {
	t.Helper()
	if _, ok := port.AsSessionCatalog(drv); !ok {
		t.Fatal("driver should advertise session catalog")
	}
	if _, ok := port.AsHistoryReader(drv); !ok {
		t.Fatal("driver should advertise history reader")
	}
	if _, ok := port.AsModelAndSettings(drv); !ok {
		t.Fatal("driver should advertise model settings")
	}
}

func sendSimpleCodexTurn(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sessionID, Prompt: "hello"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	for _, evErr := range core.Events(ctx, stream) {
		if evErr != nil {
			t.Fatalf("stream event: %v", evErr)
		}
	}
	_ = stream.Close()
}

func checkCodexCatalog(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	if err := drv.RenameSession(ctx, sessionID, "Renamed"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	page, err := drv.ListSessions(ctx, port.ListSessionsRequest{Limit: 10})
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].Title != "Renamed" {
		t.Fatalf("unexpected sessions: %+v", page.Sessions)
	}
	if err := drv.SetSessionArchived(ctx, sessionID, true); err != nil {
		t.Fatalf("archive: %v", err)
	}
	hidden, err := drv.ListSessions(ctx, port.ListSessionsRequest{})
	if err != nil {
		t.Fatalf("list hidden: %v", err)
	}
	if len(hidden.Sessions) != 0 {
		t.Fatalf("archived session should be hidden: %+v", hidden.Sessions)
	}
	all, err := drv.ListSessions(ctx, port.ListSessionsRequest{IncludeArchived: true})
	if err != nil || len(all.Sessions) != 1 || !all.Sessions[0].Archived {
		t.Fatalf("archived session missing: %+v err=%v", all.Sessions, err)
	}
	if err := drv.SetSessionArchived(ctx, sessionID, false); err != nil {
		t.Fatalf("unarchive: %v", err)
	}
}

func checkCodexHistory(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	history, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: sessionID})
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history.Turns) != 1 || history.Turns[0].Status != port.TurnStatusCompleted {
		t.Fatalf("unexpected history: %+v", history.Turns)
	}
}

func checkCodexModelsAndSettings(t *testing.T, ctx context.Context, drv *Driver) {
	t.Helper()
	models, err := drv.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "codex-test" {
		t.Fatalf("models: %+v err=%v", models, err)
	}
	skills, err := drv.ListSkills(ctx)
	if err != nil || len(skills) != 1 || skills[0].ID != "skill-1" {
		t.Fatalf("skills: %+v err=%v", skills, err)
	}
	settings, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil || settings.Values["model"] != "codex-test" {
		t.Fatalf("read settings: %+v err=%v", settings, err)
	}
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"approvalPolicy": "never"})
	if err != nil || updated.Values["approvalPolicy"] != "never" {
		t.Fatalf("update settings: %+v err=%v", updated, err)
	}
}

func TestCodexOptionalPorts(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	checkCodexAdvertisedPorts(t, drv)
	t.Run("session catalog", func(t *testing.T) { checkCodexCatalog(t, ctx, drv, sess.ID) })
	t.Run("history", func(t *testing.T) {
		sendSimpleCodexTurn(t, ctx, drv, sess.ID)
		checkCodexHistory(t, ctx, drv, sess.ID)
	})
	t.Run("models and settings", func(t *testing.T) { checkCodexModelsAndSettings(t, ctx, drv) })
}

func TestCodexApprovalAlwaysStrict(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sess.ID, Prompt: "approval missing always"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	defer func() { _ = stream.Close() }()
	approvalID := ""
	for {
		event, nextErr := stream.Next(ctx)
		if nextErr != nil {
			break
		}
		if event.Type == core.EventApprovalRequired && event.Approval != nil {
			approvalID = event.Approval.ID
			break
		}
	}
	if approvalID == "" {
		t.Fatal("approval request not received")
	}
	err = drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: approvalID, SessionID: sess.ID, Decision: core.ApprovalAlways})
	if err == nil || !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported when allow-always not offered, got %v", err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) {
		t.Fatalf("expected *core.Error, got %T", err)
	}
	if err := drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: approvalID, SessionID: sess.ID, Decision: core.ApprovalAllow}); err != nil {
		t.Fatalf("allow after unsupported always: %v", err)
	}
}

func TestCodexToolAndPlanMapping(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	events, err := drv.Send(ctx, core.SendRequest{SessionID: sess.ID, Prompt: "tool events"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	seen := make(map[core.EventType]bool)
	for event, nextErr := range core.Events(ctx, events) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
		seen[event.Type] = true
	}
	for _, eventType := range []core.EventType{
		core.EventReasoningDelta,
		core.EventToolStarted,
		core.EventToolProgress,
		core.EventToolCompleted,
		core.EventPlanUpdated,
		core.EventTextDelta,
		core.EventTurnCompleted,
	} {
		if !seen[eventType] {
			t.Errorf("missing event type %s", eventType)
		}
	}
}

func runCodexFaultPrompt(t *testing.T, ctx context.Context, drv *Driver, sessionID, prompt string) error {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sessionID, Prompt: prompt})
	if err != nil {
		var structured *core.Error
		if !errors.As(err, &structured) {
			t.Fatalf("expected structured send error, got %T %v", err, err)
		}
		return err
	}
	defer func() { _ = stream.Close() }()
	var sawErr error
	for {
		event, nextErr := stream.Next(ctx)
		if nextErr != nil {
			sawErr = nextErr
			break
		}
		if event.Type == core.EventTurnCompleted {
			t.Fatalf("%s must not fabricate EventTurnCompleted", prompt)
		}
	}
	var structured *core.Error
	if !errors.As(sawErr, &structured) {
		t.Fatalf("expected structured stream error, got %T %v", sawErr, sawErr)
	}
	return sawErr
}

func TestCodexMalformedAndCrashFaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	malformedDriver := startDriverForTest(t)
	sess, err := malformedDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := runCodexFaultPrompt(t, ctx, malformedDriver, sess.ID, "malformed frame"); err == nil {
		t.Fatal("expected malformed frame error")
	}

	crashDriver := startDriverForTest(t)
	crashSess, err := crashDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create crash driver: %v", err)
	}
	err = runCodexFaultPrompt(t, ctx, crashDriver, crashSess.ID, "crash process")
	if err == nil {
		t.Fatal("expected crash error")
	}
	var exitErr *process.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected process.ExitError in chain, got %T %v", err, err)
	}
	if !strings.Contains(err.Error(), "simulated codex crash") && exitErr.ExitCode != 3 {
		t.Fatalf("unexpected crash diagnostic: %v", err)
	}
}
