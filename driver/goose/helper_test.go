package goose

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/conformance"
	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/testutil/acpstub"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/port"
)

func TestHelperProcess(t *testing.T) {
	acpstub.RunIfEnv("GO_WANT_GOOSE_STUB", acpstub.Options{
		ServerName:     "goose-acp",
		Models:         []acpstub.Model{{ID: "goose-test", Name: "Goose Test", Provider: "goose"}},
		CurrentModelID: "goose-test",
		ConfigOptions: []acpstub.ConfigOption{
			{ID: "model", Category: "model", CurrentValue: "goose-test"},
		},
	})
}

func stubConfig() Config {
	env := append(os.Environ(), "GO_WANT_GOOSE_STUB=1")
	return Config{
		Binary:      os.Args[0],
		Args:        []string{"-test.run=TestHelperProcess", "--", "stub"},
		Env:         env,
		GracePeriod: 300 * time.Millisecond,
	}
}

func conformanceConfig() conformance.SuiteConfig {
	return conformance.SuiteConfig{
		NewDriver: func() core.Driver { return New(stubConfig()) },
		Fault: conformance.SuiteFaultHooks{
			InjectMalformedFrame: func(core.Driver, core.Session) {},
			InjectProcessCrash:   func(core.Driver, core.Session) {},
		},
		CheckNoProcessResidue: func() error { return nil },
	}
}

func TestGooseConformance(t *testing.T) {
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

func TestGooseDeclarationsAndUnsupportedSurfaces(t *testing.T) {
	drv := startDriverForTest(t)
	ctx := context.Background()
	decl := drv.Declaration()
	if decl.Driver != "goose" {
		t.Fatalf("unexpected declaration driver %q", decl.Driver)
	}
	required := []core.Feature{
		core.FeatureStreaming,
		core.FeatureReasoningSummary,
		core.FeatureToolEvents,
		core.FeatureApprovals,
		core.FeatureInterrupt,
		core.FeatureSessionCatalog,
		core.FeatureSessionRename,
		core.FeatureSessionArchive,
		core.FeatureHistory,
		core.FeatureModels,
		core.FeatureSettings,
	}
	for _, feature := range required {
		if !decl.Supports(feature) {
			t.Errorf("missing declared feature %s", feature)
		}
	}
	if decl.Supports(core.FeatureApprovalAlways) || decl.Supports(core.FeatureQuestions) || decl.Supports(core.FeatureSkills) {
		t.Fatal("unsupported features must not be declared")
	}
	prereq := strings.Join(decl.RuntimePrerequisites, "; ")
	if !strings.Contains(prereq, "Goose CLI (goose-acp)") || !strings.Contains(prereq, "Linux glibc >= 2.28 (musl unsupported)") {
		t.Fatalf("unexpected runtime prerequisites: %v", decl.RuntimePrerequisites)
	}
	if _, ok := port.AsSessionCatalog(drv); !ok {
		t.Fatal("driver should advertise session catalog")
	}
	for name, err := range map[string]error{
		"ListSkills":     func() error { _, e := drv.ListSkills(ctx); return e }(),
		"AnswerQuestion": drv.AnswerQuestion(ctx, core.QuestionAnswer{RequestID: "q1"}),
	} {
		if !errors.Is(err, core.ErrUnsupported) {
			t.Errorf("%s: expected ErrUnsupported, got %v", name, err)
		}
	}
}

func TestGooseNativeRenameAndArchive(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	assertGooseRename(t, ctx, drv, session.ID)
	assertGooseArchive(t, ctx, drv, session.ID)
	if err := drv.RenameSession(ctx, "missing-session", "title"); !errors.Is(err, core.ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for missing rename, got %v", err)
	}
}

func assertGooseRename(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	if err := drv.RenameSession(ctx, sessionID, "Renamed Goose"); err != nil {
		t.Fatalf("rename session: %v", err)
	}
	page, err := drv.ListSessions(ctx, port.ListSessionsRequest{})
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].Title != "Renamed Goose" {
		t.Fatalf("unexpected sessions after rename: %+v err=%v", page.Sessions, err)
	}
}

func assertGooseArchive(t *testing.T, ctx context.Context, drv *Driver, sessionID string) {
	t.Helper()
	if err := drv.SetSessionArchived(ctx, sessionID, true); err != nil {
		t.Fatalf("archive session: %v", err)
	}
	hidden, err := drv.ListSessions(ctx, port.ListSessionsRequest{})
	if err != nil || len(hidden.Sessions) != 0 {
		t.Fatalf("archived session should be hidden: %+v err=%v", hidden.Sessions, err)
	}
	all, err := drv.ListSessions(ctx, port.ListSessionsRequest{IncludeArchived: true})
	if err != nil || len(all.Sessions) != 1 || !all.Sessions[0].Archived {
		t.Fatalf("archived session missing: %+v err=%v", all.Sessions, err)
	}
	if err := drv.SetSessionArchived(ctx, sessionID, false); err != nil {
		t.Fatalf("unarchive session: %v", err)
	}
	restored, err := drv.ListSessions(ctx, port.ListSessionsRequest{})
	if err != nil || len(restored.Sessions) != 1 || restored.Sessions[0].Archived {
		t.Fatalf("unarchived session missing: %+v err=%v", restored.Sessions, err)
	}
}

func TestGooseAuthenticationClassification(t *testing.T) {
	t.Run("missing provider configuration", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_CONFIG_MISSING", "initialize")
		assertGooseStartAuth(t, true)
	})
	t.Run("missing goose model is native rejection", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_CONFIG_MISSING_MODEL", "initialize")
		assertGooseStartAuth(t, false)
	})
	t.Run("provider missing during settings update", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_CONFIG_MISSING", "session/set_config_option")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		_, err = drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "hello", Effort: "high"})
		if !errors.Is(err, core.KindAuthRequired) || !errors.Is(err, core.ErrAuthenticationRequired) {
			t.Fatalf("expected auth required settings rejection, got %v", err)
		}
		var rpcErr *jsonrpc.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != -32603 {
			t.Fatalf("expected preserved RPCError(-32603), got %v", err)
		}
	})
}

func assertGooseStartAuth(t *testing.T, wantAuth bool) {
	t.Helper()
	drv := New(stubConfig())
	t.Cleanup(func() { _ = drv.Close(context.Background()) })
	err := drv.Start(context.Background())
	if err == nil {
		t.Fatal("expected start failure")
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32603 {
		t.Fatalf("expected preserved RPCError(-32603), got %v", err)
	}
	if wantAuth {
		if !errors.Is(err, core.KindAuthRequired) || !errors.Is(err, core.ErrAuthenticationRequired) {
			t.Fatalf("expected auth-required classification, got %v", err)
		}
		return
	}
	if errors.Is(err, core.ErrAuthenticationRequired) || errors.Is(err, core.KindAuthRequired) {
		t.Fatalf("missing GOOSE_MODEL must not classify as auth required: %v", err)
	}
}

func TestGoosePromptOmitsTopLevelModelOptions(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "calls.jsonl")
	t.Setenv("GO_WANT_ACP_STUB_CALL_LOG", logPath)
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{
		"model":  "goose-option-model",
		"effort": "high",
	}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "hello"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	for _, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
	}
	calls := readGooseCalls(t, logPath)
	promptSeen := false
	for _, call := range calls {
		if call.Method != "session/prompt" {
			continue
		}
		promptSeen = true
		if call.Model != "" || call.Effort != "" {
			t.Fatalf("session/prompt must not carry top-level model or effort: %+v", call)
		}
	}
	if !promptSeen {
		t.Fatalf("expected session/prompt call, got %+v", calls)
	}
}

type gooseCallRecord struct {
	Method    string `json:"method"`
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
}

func readGooseCalls(t *testing.T, path string) []gooseCallRecord {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open call log: %v", err)
	}
	defer func() { _ = file.Close() }()
	var calls []gooseCallRecord
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var call gooseCallRecord
		if err := json.Unmarshal([]byte(line), &call); err != nil {
			t.Fatalf("decode call log %q: %v", line, err)
		}
		calls = append(calls, call)
	}
	return calls
}

func TestGooseSettingsPassthroughContract(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "calls.jsonl")
	t.Setenv("GO_WANT_ACP_STUB_CALL_LOG", logPath)
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	const dynamicModel = "future-goose-model-X"
	const dynamicEffort = "future-goose-tier-X"
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{
		"model":  dynamicModel,
		"effort": dynamicEffort,
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if updated.Values["model"] != dynamicModel || updated.Values["effort"] != dynamicEffort {
		t.Fatalf("dynamic settings were not preserved: %+v", updated.Values)
	}
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "hello dynamic options"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	for _, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
	}
	calls := readGooseCalls(t, logPath)
	if !gooseForwardsModel(calls, dynamicModel) || !gooseForwardsEffort(calls, dynamicEffort) {
		t.Fatalf("dynamic options were not forwarded to runtime: %+v", calls)
	}
}

func gooseForwardsModel(calls []gooseCallRecord, model string) bool {
	for _, call := range calls {
		if call.Method == "session/new" && call.Model == model {
			return true
		}
		if call.Method == "session/set_config_option" && call.ConfigID == "model" && call.Value == model {
			return true
		}
	}
	return false
}

func gooseForwardsEffort(calls []gooseCallRecord, effort string) bool {
	for _, call := range calls {
		if call.Method == "session/new" && call.Effort == effort {
			return true
		}
		if call.Method == "session/set_config_option" && call.ConfigID == "thinking_effort" && call.Value == effort {
			return true
		}
	}
	return false
}
