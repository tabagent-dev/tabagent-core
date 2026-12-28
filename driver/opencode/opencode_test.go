package opencode

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/conformance"
	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

func conformanceConfig(t *testing.T) conformance.SuiteConfig {
	t.Helper()
	return conformance.SuiteConfig{
		NewDriver: func() core.Driver {
			stub := newHTTPStub()
			server := httptest.NewServer(stub)
			t.Cleanup(server.Close)
			return New(Config{BaseURL: server.URL})
		},
		Fault: conformance.SuiteFaultHooks{
			InjectMalformedFrame: func(drv core.Driver, sess core.Session) {},
			InjectProcessCrash:   func(drv core.Driver, sess core.Session) {},
		},
		CheckNoProcessResidue: func() error { return nil },
	}
}

func TestOpencodeConformance(t *testing.T) {
	conformance.RunDriverSuite(t, conformanceConfig(t))
}

func startDriverForTest(t *testing.T) (*Driver, *httpStub) {
	t.Helper()
	stub := newHTTPStub()
	server := httptest.NewServer(stub)
	t.Cleanup(server.Close)
	drv := New(Config{BaseURL: server.URL})
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = drv.Close(context.Background()) })
	return drv, stub
}

func checkOpencodeAdvertisedPorts(t *testing.T, drv *Driver) {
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

func checkOpencodeCatalog(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	if err := drv.RenameSession(ctx, sessionID, "Renamed"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	page, err := drv.ListSessions(ctx, port.ListSessionsRequest{})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].Title != "Renamed" {
		t.Fatalf("list sessions: %+v err=%v", page, err)
	}
	if err := drv.SetSessionArchived(ctx, sessionID, true); err != nil {
		t.Fatalf("archive: %v", err)
	}
	hidden, err := drv.ListSessions(ctx, port.ListSessionsRequest{})
	if err != nil || len(hidden.Sessions) != 0 {
		t.Fatalf("archived session should be hidden: %+v err=%v", hidden, err)
	}
	if err := drv.SetSessionArchived(ctx, sessionID, false); err != nil {
		t.Fatalf("unarchive: %v", err)
	}
}

func drainOpencodeTurn(t *testing.T, ctx context.Context, drv *Driver, sessionID, prompt string) {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sessionID, Prompt: prompt})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	for _, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
	}
}

func checkOpencodeHistory(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	drainOpencodeTurn(t, ctx, drv, sessionID, "hello")
	history, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: sessionID})
	if err != nil || len(history.Turns) != 1 || history.Turns[0].Status != port.TurnStatusCompleted {
		t.Fatalf("history: %+v err=%v", history, err)
	}
}

func checkOpencodeModelsAndSettings(t *testing.T, ctx context.Context, drv *Driver) {
	t.Helper()
	models, err := drv.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].Provider != "Stub Provider" || models[0].ID != "prov-1/opencode-test" {
		t.Fatalf("models: %+v err=%v", models, err)
	}
	skills, err := drv.ListSkills(ctx)
	if err != nil || len(skills) != 1 || skills[0].ID != "skill-1" {
		t.Fatalf("skills: %+v err=%v", skills, err)
	}
	settings, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil || settings.Values["driver"] != "opencode" {
		t.Fatalf("settings: %+v err=%v", settings, err)
	}
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"model": "next"})
	if err != nil || updated.Values["model"] != "next" {
		t.Fatalf("updated settings: %+v err=%v", updated, err)
	}
}

func TestOpencodeOptionalPorts(t *testing.T) {
	drv, _ := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	checkOpencodeAdvertisedPorts(t, drv)
	t.Run("session catalog", func(t *testing.T) { checkOpencodeCatalog(t, ctx, drv, session.ID) })
	t.Run("history", func(t *testing.T) { checkOpencodeHistory(t, ctx, drv, session.ID) })
	t.Run("models and settings", func(t *testing.T) { checkOpencodeModelsAndSettings(t, ctx, drv) })
}

func TestOpencodeApprovalAlwaysStrict(t *testing.T) {
	drv, _ := startDriverForTest(t)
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
	if !errors.As(err, &structured) || structured.Driver != "opencode" {
		t.Fatalf("expected structured error, got %T %v", err, err)
	}
	if err := drv.AnswerApproval(ctx, core.ApprovalAnswer{RequestID: approvalID, SessionID: session.ID, Decision: core.ApprovalAllow}); err != nil {
		t.Fatalf("allow after unsupported: %v", err)
	}
}

func TestOpencodeToolMapping(t *testing.T) {
	drv, _ := startDriverForTest(t)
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

func TestOpencodeMalformedAndDisconnectFaults(t *testing.T) {
	drv, _ := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "malformed frame"})
	if err != nil {
		var structured *core.Error
		if !errors.As(err, &structured) {
			t.Fatalf("expected structured send error, got %T %v", err, err)
		}
	} else {
		var sawErr error
		for {
			event, nextErr := stream.Next(ctx)
			if nextErr != nil {
				sawErr = nextErr
				break
			}
			if event.Type == core.EventTurnCompleted {
				t.Fatal("malformed frame must not fabricate completion")
			}
		}
		_ = stream.Close()
		var structured *core.Error
		if !errors.As(sawErr, &structured) {
			t.Fatalf("expected structured error, got %T %v", sawErr, sawErr)
		}
	}
}

func TestOpencodeSubprocessLifecycle(t *testing.T) {
	baseline := runtime.NumGoroutine()
	drv := New(Config{
		Binary:      os.Args[0],
		Args:        []string{"-test.run=TestOpencodeHelperProcess", "--", "serve"},
		Env:         append(os.Environ(), "GO_WANT_OPENCODE_HELPER=1"),
		GracePeriod: 300 * time.Millisecond,
	})
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("start subprocess driver: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"}); err != nil {
		t.Fatalf("create session via subprocess: %v", err)
	}
	drv.mu.Lock()
	proc := drv.proc
	drv.mu.Unlock()
	if proc == nil {
		t.Fatal("expected managed opencode process")
	}
	if err := drv.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case <-proc.Done():
	default:
		t.Fatal("managed opencode process was not stopped on close")
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("unexpected process wait error: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine leak: baseline=%d now=%d", baseline, runtime.NumGoroutine())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
