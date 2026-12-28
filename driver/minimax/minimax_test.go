package minimax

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
)

func stubConfig() Config {
	return Config{
		Binary:      os.Args[0],
		Args:        []string{"-test.run=TestHelperProcess", "--", "stub"},
		Env:         append(os.Environ(), "GO_WANT_MINIMAX_STUB=1"),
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

func TestMiniMaxConformance(t *testing.T) {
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

func assertDeclaredFeatures(t *testing.T, decl core.CapabilityDeclaration) {
	t.Helper()
	required := []core.Feature{
		core.FeatureStreaming,
		core.FeatureReasoningSummary,
		core.FeatureToolEvents,
		core.FeatureApprovals,
		core.FeatureInterrupt,
		core.FeatureSessionCatalog,
		core.FeatureHistory,
		core.FeatureModels,
		core.FeatureSettings,
	}
	for _, feature := range required {
		if !decl.Supports(feature) {
			t.Errorf("missing declared feature %s", feature)
		}
	}
	for _, feature := range []core.Feature{
		core.FeatureApprovalAlways,
		core.FeatureQuestions,
		core.FeatureSessionRename,
		core.FeatureSessionArchive,
		core.FeatureSkills,
		core.FeatureUsageQuota,
	} {
		if decl.Supports(feature) {
			t.Errorf("unsupported feature must not be declared: %s", feature)
		}
	}
}

func TestMiniMaxDeclarationsAndUnsupportedSurfaces(t *testing.T) {
	drv := startDriverForTest(t)
	ctx := context.Background()
	decl := drv.Declaration()
	if decl.Driver != "minimax" {
		t.Fatalf("unexpected declaration driver %q", decl.Driver)
	}
	assertDeclaredFeatures(t, decl)
	if _, ok := port.AsSessionCatalog(drv); !ok {
		t.Fatal("driver should advertise session catalog")
	}
	if _, ok := port.AsHistoryReader(drv); !ok {
		t.Fatal("driver should advertise history reader")
	}
	if _, ok := port.AsModelAndSettings(drv); !ok {
		t.Fatal("driver should advertise model settings")
	}
	for name, err := range map[string]error{
		"ListSkills":     func() error { _, e := drv.ListSkills(ctx); return e }(),
		"AnswerQuestion": drv.AnswerQuestion(ctx, core.QuestionAnswer{RequestID: "q1"}),
		"RenameSession":  drv.RenameSession(ctx, "id", "title"),
		"SetArchived":    drv.SetSessionArchived(ctx, "id", true),
	} {
		if !errors.Is(err, core.ErrUnsupported) {
			t.Errorf("%s: expected ErrUnsupported, got %v", name, err)
		}
		var structured *core.Error
		if !errors.As(err, &structured) {
			t.Errorf("%s: expected *core.Error, got %T", name, err)
		}
	}
}

func TestMiniMaxOptionalPorts(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	models, err := drv.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "minimax-test" {
		t.Fatalf("models: %+v err=%v", models, err)
	}
	settings, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil || settings.Values["driver"] != "minimax" {
		t.Fatalf("settings: %+v err=%v", settings, err)
	}
	page, err := drv.ListSessions(ctx, port.ListSessionsRequest{Limit: 10})
	if err != nil || len(page.Sessions) == 0 {
		t.Fatalf("list sessions: %+v err=%v", page, err)
	}
	if text := collectOptionalPortsText(t, ctx, drv, session.ID); !strings.Contains(text, "Hello") {
		t.Fatalf("unexpected turn text: %q", text)
	}
	history, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: session.ID})
	if err != nil || len(history.Turns) == 0 {
		t.Fatalf("history: %+v err=%v", history, err)
	}
	if _, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: "missing"}); !errors.Is(err, core.ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
}

func collectOptionalPortsText(t *testing.T, ctx context.Context, drv *Driver, sessionID string) string {
	t.Helper()
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: sessionID, Prompt: "hello"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	var text strings.Builder
	for event, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
		if event.Type == core.EventTextDelta {
			text.WriteString(event.Text)
		}
	}
	return text.String()
}
