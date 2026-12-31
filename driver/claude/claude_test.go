package claude

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"

	"github.com/tabagent-dev/tabagent-core/conformance"
	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

func stubConfig() Config {
	return Config{
		BridgeCommand: os.Args[0],
		BridgeArgs:    []string{"-test.run=TestHelperProcess", "--", "bridge"},
		Env:           append(os.Environ(), "GO_WANT_CLAUDE_BRIDGE=1"),
		GracePeriod:   300 * time.Millisecond,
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

func TestClaudeConformance(t *testing.T) {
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

func TestClaudeDeclarationsAndPrerequisites(t *testing.T) {
	drv := startDriverForTest(t)
	ctx := context.Background()
	decl := drv.Declaration()
	if decl.Driver != "claude" {
		t.Fatalf("unexpected declaration driver %q", decl.Driver)
	}
	prereq := strings.Join(decl.RuntimePrerequisites, "; ")
	if !strings.Contains(prereq, "Node.js >= 18.14.0") || !strings.Contains(prereq, "@anthropic-ai/claude-agent-sdk") {
		t.Fatalf("missing runtime prerequisites: %v", decl.RuntimePrerequisites)
	}
	for _, feature := range []core.Feature{
		core.FeatureStreaming,
		core.FeatureApprovals,
		core.FeatureApprovalAlways,
		core.FeatureQuestions,
		core.FeatureInterrupt,
		core.FeatureSessionCatalog,
		core.FeatureHistory,
		core.FeatureModels,
		core.FeatureSettings,
	} {
		if !decl.Supports(feature) {
			t.Errorf("missing declared feature %s", feature)
		}
	}
	if decl.Supports(core.FeatureSkills) || decl.Supports(core.FeatureSessionRename) || decl.Supports(core.FeatureSessionArchive) {
		t.Fatal("unsupported surfaces must not be declared")
	}
	if _, err := drv.ListSkills(ctx); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected unsupported skills, got %v", err)
	}
	if err := drv.RenameSession(ctx, "id", "title"); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected unsupported rename, got %v", err)
	}
	if err := drv.SetSessionArchived(ctx, "id", true); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected unsupported archive, got %v", err)
	}
}

func checkClaudeAdvertisedPorts(t *testing.T, drv *Driver) {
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

func checkClaudeCatalogAndHistory(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	page, err := drv.ListSessions(ctx, port.ListSessionsRequest{Limit: 1})
	if err != nil || len(page.Sessions) != 1 || page.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v err=%v", page, err)
	}
	if err := drv.RenameSession(ctx, sessionID, "title"); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected rename unsupported, got %v", err)
	}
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
	if _, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: "missing"}); !errors.Is(err, core.ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
}

func checkClaudeModelsAndSettings(t *testing.T, ctx context.Context, drv *Driver) {
	t.Helper()
	models, err := drv.ListModels(ctx)
	if err != nil || len(models) != 2 || models[0].ID != "haiku" {
		t.Fatalf("models: %+v err=%v", models, err)
	}
	settings, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil || settings.Values["model"] != "haiku" || settings.Values["effort"] != "medium" {
		t.Fatalf("read settings: %+v err=%v", settings, err)
	}
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"model": "sonnet", "effort": "high"})
	if err != nil || updated.Values["model"] != "sonnet" || updated.Values["effort"] != "high" {
		t.Fatalf("updated settings: %+v err=%v", updated, err)
	}
	readBack, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil || readBack.Values["model"] != "sonnet" {
		t.Fatalf("read back settings: %+v err=%v", readBack, err)
	}
}

func collectClaudeText(t *testing.T, ctx context.Context, drv *Driver, req core.SendRequest) string {
	t.Helper()
	stream, err := drv.Send(ctx, req)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	var merged strings.Builder
	for event, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
		if event.Type == core.EventTextDelta {
			merged.WriteString(event.Text)
		}
	}
	return merged.String()
}

func TestClaudeOptionalPorts(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"}); err != nil {
		t.Fatalf("create second session: %v", err)
	}
	checkClaudeAdvertisedPorts(t, drv)
	t.Run("catalog and history", func(t *testing.T) { checkClaudeCatalogAndHistory(t, ctx, drv, first.ID) })
	t.Run("models and settings", func(t *testing.T) { checkClaudeModelsAndSettings(t, ctx, drv) })
	t.Run("parameterized send", func(t *testing.T) {
		text := collectClaudeText(t, ctx, drv, core.SendRequest{
			SessionID: first.ID,
			Prompt:    "hello options",
			Model:     "haiku",
			Effort:    "medium",
		})
		if !strings.Contains(text, "model=haiku") || !strings.Contains(text, "effort=medium") {
			t.Fatalf("send parameters not forwarded: %q", text)
		}
	})
}

func TestClaudeApprovalAlwaysStrict(t *testing.T) {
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
	if !errors.As(err, &structured) || structured.Driver != "claude" {
		t.Fatalf("expected structured claude error, got %T %v", err, err)
	}
	if err := drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: approvalID, SessionID: session.ID, Decision: core.ApprovalAllow}); err != nil {
		t.Fatalf("allow after unsupported: %v", err)
	}
}

func TestClaudeToolMapping(t *testing.T) {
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
		core.EventTextDelta,
		core.EventTurnCompleted,
	} {
		if !seen[eventType] {
			t.Errorf("missing event type %s", eventType)
		}
	}
}

func runClaudeFaultPrompt(t *testing.T, ctx context.Context, drv *Driver, sessionID, prompt string) error {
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

func TestClaudeMalformedAndCrashFaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	malformedDriver := startDriverForTest(t)
	sess, err := malformedDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := runClaudeFaultPrompt(t, ctx, malformedDriver, sess.ID, "malformed frame"); err == nil {
		t.Fatal("expected malformed frame error")
	}
	crashDriver := startDriverForTest(t)
	crashSess, err := crashDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create crash session: %v", err)
	}
	err = runClaudeFaultPrompt(t, ctx, crashDriver, crashSess.ID, "crash process")
	if err == nil {
		t.Fatal("expected crash error")
	}
	var exitErr *process.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected process.ExitError in chain, got %T %v", err, err)
	}
}

func TestClaudeStartFailureCleansUpAndPreservesCause(t *testing.T) {
	t.Setenv("GO_WANT_CLAUDE_STUB_INIT_FAIL", "1")
	drv := New(stubConfig())
	err := drv.Start(context.Background())
	if err == nil {
		t.Fatal("expected start failure")
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32603 {
		t.Fatalf("expected preserved RPCError(-32603) cause, got %v", err)
	}
	if !errors.Is(err, core.KindUnavailable) {
		t.Fatalf("expected unavailable structured start error, got %v", err)
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if closeErr := drv.Close(closeCtx); closeErr != nil {
		t.Fatalf("close after start failure: %v", closeErr)
	}
}
