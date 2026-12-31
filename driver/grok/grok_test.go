package grok

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/conformance"
	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/port"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

func stubConfig() Config {
	return Config{
		Binary:      os.Args[0],
		Args:        []string{"-test.run=TestHelperProcess", "--", "stub"},
		Env:         append(os.Environ(), "GO_WANT_GROK_STUB=1"),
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

func TestGrokConformance(t *testing.T) {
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

func TestGrokDeclarationsAndUnsupportedQuestion(t *testing.T) {
	drv := startDriverForTest(t)
	decl := drv.Declaration()
	if decl.Supports(core.FeatureQuestions) {
		t.Fatal("question flow must not be declared without a native RPC")
	}
	if decl.Supports(core.FeatureSessionRename) || decl.Supports(core.FeatureSessionArchive) {
		t.Fatal("rename/archive must not be declared when unsupported")
	}
	err := drv.AnswerQuestion(context.Background(), core.QuestionAnswer{RequestID: "q1"})
	if err == nil || !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) {
		t.Fatalf("expected *core.Error, got %T", err)
	}
}

func checkGrokAdvertisedPorts(t *testing.T, drv *Driver) {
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

func checkGrokCatalog(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	page, err := drv.ListSessions(ctx, port.ListSessionsRequest{Limit: 1})
	if err != nil || len(page.Sessions) != 1 || page.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v err=%v", page, err)
	}
	if err := drv.RenameSession(ctx, sessionID, "title"); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected rename unsupported, got %v", err)
	}
	if err := drv.SetSessionArchived(ctx, sessionID, true); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected archive unsupported, got %v", err)
	}
}

func checkGrokHistory(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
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
	history, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: sessionID})
	if err != nil || len(history.Turns) != 1 || history.Turns[0].Status != port.TurnStatusCompleted {
		t.Fatalf("history: %+v err=%v", history, err)
	}
}

func checkGrokModelsAndSettings(t *testing.T, ctx context.Context, drv *Driver) {
	t.Helper()
	models, err := drv.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "grok-test" {
		t.Fatalf("models: %+v err=%v", models, err)
	}
	skills, err := drv.ListSkills(ctx)
	if err != nil || len(skills) != 1 || skills[0].ID != "skill-1" {
		t.Fatalf("skills: %+v err=%v", skills, err)
	}
	settings, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil || settings.Values["model"] != "grok-test" {
		t.Fatalf("settings: %+v err=%v", settings, err)
	}
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"model": "grok-next"})
	if err != nil || updated.Values["model"] != "grok-next" {
		t.Fatalf("updated settings: %+v err=%v", updated, err)
	}
}

func TestGrokOptionalPorts(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"}); err != nil {
		t.Fatalf("create second session: %v", err)
	}
	checkGrokAdvertisedPorts(t, drv)
	t.Run("session catalog", func(t *testing.T) { checkGrokCatalog(t, ctx, drv, session.ID) })
	t.Run("history", func(t *testing.T) { checkGrokHistory(t, ctx, drv, session.ID) })
	t.Run("models and settings", func(t *testing.T) { checkGrokModelsAndSettings(t, ctx, drv) })
}

func TestGrokApprovalAlwaysStrict(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "approval missing always"})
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
	err = drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: approvalID, SessionID: session.ID, Decision: core.ApprovalAlways})
	if err == nil || !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) || structured.Driver != "grok" {
		t.Fatalf("expected structured grok error, got %T %v", err, err)
	}
	if err := drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: approvalID, SessionID: session.ID, Decision: core.ApprovalAllow}); err != nil {
		t.Fatalf("allow after unsupported: %v", err)
	}
}

func TestGrokToolMapping(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "tool events"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	seen := make(map[core.EventType]bool)
	for event, nextErr := range core.Events(ctx, stream) {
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

func runGrokFaultPrompt(t *testing.T, ctx context.Context, drv *Driver, sessionID, prompt string) error {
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

func TestGrokMalformedAndCrashFaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	malformedDriver := startDriverForTest(t)
	sess, err := malformedDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := runGrokFaultPrompt(t, ctx, malformedDriver, sess.ID, "malformed frame"); err == nil {
		t.Fatal("expected malformed frame error")
	}

	crashDriver := startDriverForTest(t)
	crashSess, err := crashDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create crash session: %v", err)
	}
	err = runGrokFaultPrompt(t, ctx, crashDriver, crashSess.ID, "crash process")
	if err == nil {
		t.Fatal("expected crash error")
	}
	var exitErr *process.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected process.ExitError in chain, got %T %v", err, err)
	}
}

func assertGrokAuthError(t *testing.T, err error, operation string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected authentication error", operation)
	}
	if !errors.Is(err, core.KindAuthRequired) || !errors.Is(err, core.ErrAuthenticationRequired) {
		t.Fatalf("%s: expected auth-required classification, got %v", operation, err)
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32000 {
		t.Fatalf("%s: expected wrapped RPCError(-32000), got %v", operation, err)
	}
}

func TestGrokAuthenticationClassification(t *testing.T) {
	t.Run("start", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_AUTH_REQUIRED", "initialize")
		drv := New(stubConfig())
		t.Cleanup(func() { _ = drv.Close(context.Background()) })
		assertGrokAuthError(t, drv.Start(context.Background()), "Start")
	})
	t.Run("create session", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_AUTH_REQUIRED", "session/new")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
		assertGrokAuthError(t, err, "CreateSession")
	})
	t.Run("resume session", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_AUTH_REQUIRED", "session/load")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"}); err != nil {
			t.Fatalf("create session: %v", err)
		}
		_, err := drv.ResumeSession(ctx, core.ResumeSessionRequest{SessionID: "missing"})
		assertGrokAuthError(t, err, "ResumeSession")
	})
	t.Run("prompt stream", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_AUTH_REQUIRED", "session/prompt")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "hello"})
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		var streamErr error
		for _, nextErr := range core.Events(ctx, stream) {
			if nextErr != nil {
				streamErr = nextErr
			}
		}
		assertGrokAuthError(t, streamErr, "stream.Next")
	})
}
