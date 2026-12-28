package antigravity

import (
	"context"
	"errors"
	"os"
	"runtime"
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
		Env:         append(os.Environ(), "GO_WANT_ANTIGRAVITY_STUB=1"),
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

func TestAntigravityConformance(t *testing.T) {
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

func TestAntigravityDeclarationsAndUnsupportedSurfaces(t *testing.T) {
	drv := startDriverForTest(t)
	ctx := context.Background()
	decl := drv.Declaration()
	if decl.Driver != "antigravity" {
		t.Fatalf("unexpected declaration driver %q", decl.Driver)
	}
	if decl.Supports(core.FeatureQuestions) {
		t.Fatal("questions must not be declared without a native RPC")
	}
	if decl.Supports(core.FeatureSessionRename) || decl.Supports(core.FeatureSessionArchive) {
		t.Fatal("rename and archive must not be declared when unsupported")
	}
	if decl.Supports(core.FeatureSkills) {
		t.Fatal("skills must not be declared when unsupported")
	}
	if !decl.Supports(core.FeatureUsageQuota) {
		t.Fatal("usage quota must be declared")
	}
	err := drv.AnswerQuestion(ctx, core.QuestionAnswer{RequestID: "q1"})
	if err == nil || !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) || structured.Driver != "antigravity" {
		t.Fatalf("expected structured antigravity error, got %T %v", err, err)
	}
	if _, err := drv.ListSkills(ctx); !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected unsupported skills, got %v", err)
	}
}

func checkAntigravityAdvertisedPorts(t *testing.T, drv *Driver) {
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
	if _, ok := port.AsUsageQuota(drv); !ok {
		t.Fatal("driver should advertise usage quota")
	}
}

func checkAntigravityCatalogAndHistory(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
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

func checkAntigravityModelsAndSettings(t *testing.T, ctx context.Context, drv *Driver) {
	t.Helper()
	models, err := drv.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "antigravity-test" {
		t.Fatalf("models: %+v err=%v", models, err)
	}
	settings, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil || settings.Values["model"] != "antigravity-test" {
		t.Fatalf("settings: %+v err=%v", settings, err)
	}
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"effort": "medium"})
	if err != nil || updated.Values["effort"] != "medium" {
		t.Fatalf("updated settings: %+v err=%v", updated, err)
	}
}

func TestAntigravityOptionalPorts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("usage helper wrapper uses a POSIX shell script")
	}
	wrapper := writeUsageWrapper(t)
	env := append(os.Environ(), "GO_WANT_ANTIGRAVITY_STUB=1", "GO_WANT_ANTIGRAVITY_USAGE=normal")
	drv := New(Config{
		Binary:       wrapper,
		Args:         []string{"-test.run=TestHelperProcess", "--", "stub"},
		Env:          env,
		GracePeriod:  300 * time.Millisecond,
		UsageTimeout: 3 * time.Second,
	})
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = drv.Close(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"}); err != nil {
		t.Fatalf("create second session: %v", err)
	}
	checkAntigravityAdvertisedPorts(t, drv)
	t.Run("catalog and history", func(t *testing.T) {
		checkAntigravityCatalogAndHistory(t, ctx, drv, session.ID)
	})
	t.Run("models and settings", func(t *testing.T) { checkAntigravityModelsAndSettings(t, ctx, drv) })
	t.Run("usage quota", func(t *testing.T) { verifyAntigravityUsageQuota(t, ctx, drv) })
	t.Run("usage does not block active turn", func(t *testing.T) {
		verifyAntigravityUsageDuringTurn(t, ctx, drv, session.ID)
	})
}

func verifyAntigravityUsageQuota(t *testing.T, ctx context.Context, drv *Driver) {
	t.Helper()
	snapshot, quotaErr := drv.ReadUsageQuota(ctx)
	if quotaErr != nil {
		t.Fatalf("read usage quota: %v", quotaErr)
	}
	if len(snapshot.Windows) != 2 {
		t.Fatalf("expected 2 windows, got %+v", snapshot.Windows)
	}
	if snapshot.Windows[1].Remaining != 450 {
		t.Fatalf("expected computed remaining 450, got %+v", snapshot.Windows[1])
	}
	if snapshot.Windows[0].ResetsAt.IsZero() {
		t.Fatalf("expected future reset time: %+v", snapshot.Windows[0])
	}
}

func verifyAntigravityUsageDuringTurn(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	stream, sendErr := drv.Send(ctx, core.SendRequest{SessionID: sessionID, Prompt: "slow cancel"})
	if sendErr != nil {
		t.Fatalf("send slow prompt: %v", sendErr)
	}
	defer func() { _ = stream.Close() }()
	first, nextErr := stream.Next(ctx)
	if nextErr != nil || first.Type != core.EventTurnStarted {
		t.Fatalf("unexpected first event %+v err=%v", first, nextErr)
	}
	snapshot, quotaErr := drv.ReadUsageQuota(ctx)
	if quotaErr != nil || len(snapshot.Windows) != 2 {
		t.Fatalf("usage during active turn failed: %+v err=%v", snapshot, quotaErr)
	}
	if cancelErr := drv.CancelTurn(ctx, sessionID, first.TurnID); cancelErr != nil {
		t.Fatalf("cancel: %v", cancelErr)
	}
	for _, evErr := range core.Events(ctx, stream) {
		_ = evErr
	}
}

func startUsageModeDriver(t *testing.T, mode string, timeout time.Duration) *Driver {
	t.Helper()
	wrapper := writeUsageWrapper(t)
	env := append(os.Environ(), "GO_WANT_ANTIGRAVITY_STUB=1", "GO_WANT_ANTIGRAVITY_USAGE="+mode)
	drv := New(Config{
		Binary:         wrapper,
		Args:           []string{"-test.run=TestHelperProcess", "--", "stub"},
		Env:            env,
		GracePeriod:    100 * time.Millisecond,
		MaxStderrBytes: 4096,
		UsageTimeout:   timeout,
	})
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("start mode %s: %v", mode, err)
	}
	t.Cleanup(func() { _ = drv.Close(context.Background()) })
	return drv
}

func TestAntigravityUsageQuotaNormalizationAndErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("usage helper wrapper uses a POSIX shell script")
	}
	t.Run("zero reset times normalize", testAntigravityUsageZeroReset)
	t.Run("exit code 2 maps to unsupported", testAntigravityUsageExitCode2)
	t.Run("invalid format maps to unsupported", testAntigravityUsageInvalidFormat)
	t.Run("timeout cleans up process", testAntigravityUsageTimeout)
}

func testAntigravityUsageZeroReset(t *testing.T) {
	ctx := context.Background()
	drv := startUsageModeDriver(t, "zero_reset", 2*time.Second)
	snapshot, err := drv.ReadUsageQuota(ctx)
	if err != nil {
		t.Fatalf("read quota: %v", err)
	}
	if len(snapshot.Windows) != 2 {
		t.Fatalf("unexpected windows: %+v", snapshot.Windows)
	}
	for _, window := range snapshot.Windows {
		if !window.ResetsAt.IsZero() {
			t.Errorf("window %q reset time not normalized: %v", window.Name, window.ResetsAt)
		}
	}
}

func testAntigravityUsageExitCode2(t *testing.T) {
	ctx := context.Background()
	drv := startUsageModeDriver(t, "exit2", 2*time.Second)
	_, err := drv.ReadUsageQuota(ctx)
	if err == nil || !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) || structured.Driver != "antigravity" {
		t.Fatalf("expected structured antigravity error, got %T %v", err, err)
	}
}

func testAntigravityUsageInvalidFormat(t *testing.T) {
	ctx := context.Background()
	drv := startUsageModeDriver(t, "badformat", 2*time.Second)
	_, err := drv.ReadUsageQuota(ctx)
	if err == nil || !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) {
		t.Fatalf("expected structured error, got %T %v", err, err)
	}
}

func testAntigravityUsageTimeout(t *testing.T) {
	ctx := context.Background()
	drv := startUsageModeDriver(t, "timeout", 250*time.Millisecond)
	start := time.Now()
	_, err := drv.ReadUsageQuota(ctx)
	elapsed := time.Since(start)
	if err == nil || !errors.Is(err, core.KindTimeout) {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("timeout cleanup took too long: %v", elapsed)
	}
}

func TestAntigravityApprovalAlwaysStrict(t *testing.T) {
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
	if err := drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: approvalID, SessionID: session.ID, Decision: core.ApprovalAllow}); err != nil {
		t.Fatalf("allow after unsupported: %v", err)
	}
}

func TestAntigravityMalformedAndCrashFaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	malformedDriver := startDriverForTest(t)
	sess, err := malformedDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	wrapped := sendFaultPrompt(t, ctx, malformedDriver, sess.ID, "malformed frame")
	if wrapped == nil {
		t.Fatal("expected malformed frame error")
	}
	crashDriver := startDriverForTest(t)
	crashSess, err := crashDriver.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create crash session: %v", err)
	}
	crashErr := sendFaultPrompt(t, ctx, crashDriver, crashSess.ID, "crash process")
	var exitErr *process.ExitError
	if !errors.As(crashErr, &exitErr) {
		t.Fatalf("expected process.ExitError in chain, got %T %v", crashErr, crashErr)
	}
}

func sendFaultPrompt(t *testing.T, ctx context.Context, drv *Driver, sessionID, prompt string) error {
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
