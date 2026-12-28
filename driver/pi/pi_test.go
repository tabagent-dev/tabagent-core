package pi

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
		Env:         append(os.Environ(), "GO_WANT_PI_STUB=1", "PI_CODING_AGENT_DIR=/tmp/tabagent-pi-stub-agent"),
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

func TestPiConformance(t *testing.T) {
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

func TestPiDeclarationsAndUnsupportedSurfaces(t *testing.T) {
	drv := startDriverForTest(t)
	ctx := context.Background()
	decl := drv.Declaration()
	if decl.Driver != "pi" {
		t.Fatalf("unexpected declaration driver %q", decl.Driver)
	}
	if !decl.Supports(core.FeatureQuestions) {
		t.Fatal("questions should be declared for Pi extension UI")
	}
	if decl.Supports(core.FeatureApprovalAlways) {
		t.Fatal("approval always must not be declared when confirm only supports allow/deny")
	}
	if !decl.Supports(core.FeatureSessionRename) || decl.Supports(core.FeatureSessionArchive) {
		t.Fatal("rename should be declared and archive must not be declared")
	}
	if !decl.Supports(core.FeatureSkills) {
		t.Fatal("skills should be declared for Pi skill commands")
	}
	skills, err := drv.ListSkills(ctx)
	if err != nil || len(skills) != 1 || skills[0].ID != "skill-1" {
		t.Fatalf("skills: %+v err=%v", skills, err)
	}
	if err := drv.RenameSession(ctx, "id", "title"); !errors.Is(err, core.ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for missing rename, got %v", err)
	}
	if err := drv.SetSessionArchived(ctx, "id", true); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected unsupported archive, got %v", err)
	}
}

func checkPiAdvertisedPorts(t *testing.T, drv *Driver) {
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

func checkPiCatalogAndHistory(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	page, err := drv.ListSessions(ctx, port.ListSessionsRequest{Limit: 1})
	if err != nil || len(page.Sessions) != 1 || page.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v err=%v", page, err)
	}
	if err := drv.RenameSession(ctx, sessionID, "title"); err != nil {
		t.Fatalf("rename session: %v", err)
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

func checkPiModelsAndSettings(t *testing.T, ctx context.Context, drv *Driver) {
	t.Helper()
	models, err := drv.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "test-provider/pi-test" {
		t.Fatalf("models: %+v err=%v", models, err)
	}
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{
		"model":         "opencode-go/deepseek-v4.1-flash",
		"thinkingLevel": "high",
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if updated.Values["model"] != "opencode-go/deepseek-v4.1-flash" || updated.Values["thinkingLevel"] != "high" {
		t.Fatalf("unexpected updated settings: %+v", updated.Values)
	}
	settings, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil || settings.Values["thinkingLevel"] != "high" {
		t.Fatalf("read settings: %+v err=%v", settings, err)
	}
}

func collectPiText(t *testing.T, ctx context.Context, drv *Driver, req core.SendRequest) string {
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

func TestPiOptionalPorts(t *testing.T) {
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
	checkPiAdvertisedPorts(t, drv)
	t.Run("catalog and history", func(t *testing.T) { checkPiCatalogAndHistory(t, ctx, drv, first.ID) })
	t.Run("models and settings", func(t *testing.T) { checkPiModelsAndSettings(t, ctx, drv) })
	t.Run("prompt options forwarded", func(t *testing.T) {
		collectPiText(t, ctx, drv, core.SendRequest{
			SessionID: first.ID,
			Prompt:    "hello options",
			Effort:    "high",
			Model:     "opencode-go/deepseek-v4.1-flash",
		})
		settings, settingsErr := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
		if settingsErr != nil {
			t.Fatalf("read settings: %v", settingsErr)
		}
		if settings.Values["model"] != "opencode-go/deepseek-v4.1-flash" || settings.Values["thinkingLevel"] != "high" {
			t.Fatalf("prompt options not forwarded: %+v", settings.Values)
		}
	})
}

func TestPiApprovalAlwaysStrict(t *testing.T) {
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
	if !errors.As(err, &structured) || structured.Driver != "pi" {
		t.Fatalf("expected structured pi error, got %T %v", err, err)
	}
	if err := drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: approvalID, SessionID: session.ID, Decision: core.ApprovalAllow}); err != nil {
		t.Fatalf("allow after unsupported: %v", err)
	}
}

func TestPiToolMapping(t *testing.T) {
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

func runPiFaultPrompt(t *testing.T, ctx context.Context, drv *Driver, sessionID, prompt string) error {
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

func TestPiMalformedAndCrashFaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	malformedDriver := startDriverForTest(t)
	sess, err := malformedDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := runPiFaultPrompt(t, ctx, malformedDriver, sess.ID, "malformed frame"); err == nil {
		t.Fatal("expected malformed frame error")
	}
	crashDriver := startDriverForTest(t)
	crashSess, err := crashDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create crash session: %v", err)
	}
	err = runPiFaultPrompt(t, ctx, crashDriver, crashSess.ID, "crash process")
	if err == nil {
		t.Fatal("expected crash error")
	}
	var exitErr *process.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected process.ExitError in chain, got %T %v", err, err)
	}
}
