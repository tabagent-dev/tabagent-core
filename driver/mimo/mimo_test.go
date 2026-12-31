package mimo

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/conformance"
	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/testutil/acpstub"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/port"
)

func TestHelperProcess(t *testing.T) {
	acpstub.RunIfEnv("GO_WANT_MIMO_STUB", acpstub.Options{
		ServerName:     "mimo",
		Models:         []acpstub.Model{{ID: "mimo-test", Name: "MiMo Test", Provider: "mimo"}},
		CurrentModelID: "mimo-test",
		ConfigOptions: []acpstub.ConfigOption{
			{ID: "model", Category: "model", CurrentValue: "mimo-test"},
		},
	})
}

func stubConfig() Config {
	return Config{
		Binary:      os.Args[0],
		Args:        []string{"-test.run=TestHelperProcess", "--", "stub"},
		Env:         append(os.Environ(), "GO_WANT_MIMO_STUB=1"),
		GracePeriod: 300 * time.Millisecond,
	}
}

func TestMiMoConformance(t *testing.T) {
	conformance.RunDriverSuite(t, conformance.SuiteConfig{
		NewDriver: func() core.Driver {
			cfg := stubConfig()
			cfg.HomeDir = t.TempDir()
			return New(cfg)
		},
		Fault: conformance.SuiteFaultHooks{
			InjectMalformedFrame: func(core.Driver, core.Session) {},
			InjectProcessCrash:   func(core.Driver, core.Session) {},
		},
		CheckNoProcessResidue: func() error { return nil },
	})
}

func startDriverForTest(t *testing.T, mutate func(*Config)) *Driver {
	t.Helper()
	cfg := stubConfig()
	cfg.HomeDir = t.TempDir()
	if mutate != nil {
		mutate(&cfg)
	}
	drv := New(cfg)
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = drv.Close(context.Background()) })
	return drv
}

func TestMiMoDeclarationsAndUnsupportedSurfaces(t *testing.T) {
	drv := startDriverForTest(t, nil)
	ctx := context.Background()
	decl := drv.Declaration()
	if decl.Driver != "mimo" {
		t.Fatalf("unexpected declaration driver %q", decl.Driver)
	}
	for _, feature := range []core.Feature{
		core.FeatureStreaming,
		core.FeatureReasoningSummary,
		core.FeatureToolEvents,
		core.FeatureApprovals,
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
	for _, feature := range []core.Feature{
		core.FeatureApprovalAlways,
		core.FeatureQuestions,
		core.FeatureSessionRename,
		core.FeatureSessionArchive,
		core.FeatureSkills,
	} {
		if decl.Supports(feature) {
			t.Errorf("unsupported feature must not be declared: %s", feature)
		}
	}
	if len(decl.RuntimePrerequisites) != 1 || decl.RuntimePrerequisites[0] != "MiMo Code CLI (mimo acp --pure)" {
		t.Fatalf("unexpected prerequisites: %v", decl.RuntimePrerequisites)
	}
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
	}
}

func TestMiMoWorkDirValidation(t *testing.T) {
	drv := startDriverForTest(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	filePath := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filePath, filepath.Join(t.TempDir(), "missing")} {
		if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: dir}); !errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("workdir %q: expected KindNativeRejection, got %v", dir, err)
		}
	}
	if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()}); err != nil {
		t.Fatalf("valid workdir rejected: %v", err)
	}
}

type mimoCallRecord struct {
	Method    string `json:"method"`
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
}

func readMiMoCalls(t *testing.T, path string) []mimoCallRecord {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open calls: %v", err)
	}
	defer func() { _ = file.Close() }()
	var calls []mimoCallRecord
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var call mimoCallRecord
		if err := json.Unmarshal([]byte(line), &call); err != nil {
			t.Fatalf("decode call %q: %v", line, err)
		}
		calls = append(calls, call)
	}
	return calls
}

func lastIndex(calls []mimoCallRecord, method string) int {
	last := -1
	for i, call := range calls {
		if call.Method == method {
			last = i
		}
	}
	return last
}

func firstIndexAfter(calls []mimoCallRecord, method string, after int) int {
	for i := after + 1; i < len(calls); i++ {
		if calls[i].Method == method {
			return i
		}
	}
	return -1
}

func drainMiMoStream(t *testing.T, ctx context.Context, drv *Driver, req core.SendRequest) string {
	t.Helper()
	stream, err := drv.Send(ctx, req)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	defer func() { _ = stream.Close() }()
	var merged strings.Builder
	for ev, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
		if ev.Type == core.EventTextDelta {
			merged.WriteString(ev.Text)
		}
	}
	return merged.String()
}

func TestMiMoExplicitSetModelBeforePromptAndAfterResume(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "calls.jsonl")
	t.Setenv("GO_WANT_ACP_STUB_CALL_LOG", logPath)
	drv := startDriverForTest(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	const dynamicModel = "opencode-go/mimo-v2.6-flash"
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"model": dynamicModel})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if updated.Values["model"] != dynamicModel {
		t.Fatalf("settings not preserved: %+v", updated.Values)
	}
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	text := drainMiMoStream(t, ctx, drv, core.SendRequest{SessionID: session.ID, Prompt: "hello", Model: dynamicModel})
	if !strings.Contains(text, "model="+dynamicModel) {
		t.Fatalf("model was not forwarded: %q", text)
	}
	calls := readMiMoCalls(t, logPath)
	setIdx := lastIndex(calls, "session/set_model")
	promptIdx := lastIndex(calls, "session/prompt")
	if setIdx < 0 || promptIdx < 0 || setIdx > promptIdx {
		t.Fatalf("expected session/set_model before prompt, calls=%+v", calls)
	}
	if calls[setIdx].ModelID != dynamicModel || calls[setIdx].SessionID != session.ID {
		t.Fatalf("unexpected set_model call: %+v", calls[setIdx])
	}
	if _, err := drv.ResumeSession(ctx, core.ResumeSessionRequest{SessionID: session.ID, WorkDir: session.WorkDir}); err != nil {
		t.Fatalf("resume session: %v", err)
	}
	calls = readMiMoCalls(t, logPath)
	loadIdx := lastIndex(calls, "session/load")
	if loadIdx < 0 {
		t.Fatalf("expected session/load call: %+v", calls)
	}
	drainMiMoStream(t, ctx, drv, core.SendRequest{SessionID: session.ID, Prompt: "again", Model: dynamicModel})
	calls = readMiMoCalls(t, logPath)
	syncIdx := firstIndexAfter(calls, "session/set_model", loadIdx)
	nextPromptIdx := firstIndexAfter(calls, "session/prompt", loadIdx)
	if syncIdx < 0 || nextPromptIdx < 0 || syncIdx > nextPromptIdx {
		t.Fatalf("expected explicit set_model after load before prompt, calls=%+v", calls)
	}
}

func createMiMoTestDB(t *testing.T, home string) *sql.DB {
	t.Helper()
	dir := filepath.Join(home, "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "mimocode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		t.Fatalf("enable WAL: %v", err)
	}
	if _, err := db.Exec(`
		CREATE TABLE session (
			id TEXT PRIMARY KEY,
			directory TEXT,
			title TEXT,
			time_updated INTEGER,
			time_archived INTEGER
		);
		CREATE TABLE message (
			id TEXT PRIMARY KEY,
			session_id TEXT,
			time_created INTEGER,
			data TEXT
		);
	`); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	return db
}

func insertMiMoMessage(t *testing.T, db *sql.DB, id, sessionID string, created int64, data string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO message (id, session_id, time_created, data) VALUES (?, ?, ?, ?)`, id, sessionID, created, data); err != nil {
		t.Fatalf("insert message: %v", err)
	}
}

type mimoWALCase struct {
	name string
	kind string
	data string
}

func TestMiMoWALTerminalRecovery(t *testing.T) {
	cases := []mimoWALCase{
		{
			name: "api 401 auth required",
			kind: "auth",
			data: `{"role":"assistant","error":{"name":"APIError","data":{"message":"unauthorized","statusCode":401}}}`,
		},
		{
			name: "message aborted cancelled",
			kind: "cancelled",
			data: `{"role":"assistant","error":{"name":"MessageAbortedError","data":{"message":"aborted"}}}`,
		},
		{
			name: "unknown error failed",
			kind: "failed",
			data: `{"role":"assistant","error":{"name":"UnknownError","data":{"message":"boom"}}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runMiMoWALTerminalCase(t, tc) })
	}
}

func runMiMoWALTerminalCase(t *testing.T, tc mimoWALCase) {
	t.Helper()
	t.Setenv("GO_WANT_ACP_STUB_PROMPT_DELAY_MS", "150")
	home := t.TempDir()
	db := createMiMoTestDB(t, home)
	drv := startDriverForTest(t, func(cfg *Config) { cfg.HomeDir = home })
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "hello"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	insertMiMoMessage(t, db, "msg-new", session.ID, 1000, tc.data)
	terminal, failedMsg, streamErr := collectMiMoTerminal(t, ctx, stream)
	assertMiMoWALOutcome(t, tc.kind, streamErr, terminal, failedMsg)
}

func collectMiMoTerminal(t *testing.T, ctx context.Context, stream core.Stream) (core.EventType, string, error) {
	t.Helper()
	var streamErr error
	var terminal core.EventType
	var failedMsg string
	for {
		ev, nextErr := stream.Next(ctx)
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			streamErr = nextErr
			break
		}
		if ev.Type == core.EventTurnCancelled || ev.Type == core.EventTurnFailed {
			terminal = ev.Type
			if ev.Err != nil {
				failedMsg = ev.Err.Error()
			}
		}
	}
	_ = stream.Close()
	return terminal, failedMsg, streamErr
}

func assertMiMoWALOutcome(t *testing.T, kind string, streamErr error, terminal core.EventType, failedMsg string) {
	t.Helper()
	switch kind {
	case "auth":
		if !errors.Is(streamErr, core.KindAuthRequired) || !errors.Is(streamErr, core.ErrAuthenticationRequired) {
			t.Fatalf("expected auth-required stream error, got %v", streamErr)
		}
	case "cancelled":
		if streamErr != nil || terminal != core.EventTurnCancelled {
			t.Fatalf("expected cancelled terminal, event=%q err=%v", terminal, streamErr)
		}
	case "failed":
		if streamErr != nil || terminal != core.EventTurnFailed || !strings.Contains(failedMsg, "boom") {
			t.Fatalf("expected failed terminal with boom, event=%q msg=%q err=%v", terminal, failedMsg, streamErr)
		}
	}
}

func TestMiMoCancelRequestedPollsWAL(t *testing.T) {
	home := t.TempDir()
	db := createMiMoTestDB(t, home)
	drv := New(Config{HomeDir: home})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := core.SendRequest{SessionID: "cancel-session"}
	baseline, err := drv.beforePrompt(ctx, req)
	if err != nil {
		t.Fatalf("before prompt: %v", err)
	}
	go func() {
		time.Sleep(80 * time.Millisecond)
		_, _ = db.Exec(`INSERT INTO message (id, session_id, time_created, data) VALUES (?, ?, ?, ?)`,
			"aborted-msg", "cancel-session", 2000,
			`{"role":"assistant","error":{"name":"MessageAbortedError","data":{"message":"aborted"}}}`)
	}()
	result, err := drv.afterPrompt(ctx, req, acp.PromptResult{StopReason: "end_turn"}, baseline, true)
	if err != nil {
		t.Fatalf("after prompt: %v", err)
	}
	if result.StopReason != "cancelled" {
		t.Fatalf("expected cancelled stop reason after cancel polling, got %+v", result)
	}
}

func TestMiMoCancelRequestedWithoutErrorRow(t *testing.T) {
	home := t.TempDir()
	_ = createMiMoTestDB(t, home)
	drv := New(Config{HomeDir: home})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := core.SendRequest{SessionID: "silent-cancel-session"}
	baseline, err := drv.beforePrompt(ctx, req)
	if err != nil {
		t.Fatalf("before prompt: %v", err)
	}
	result, err := drv.afterPrompt(ctx, req, acp.PromptResult{StopReason: "end_turn"}, baseline, true)
	if err != nil {
		t.Fatalf("after prompt: %v", err)
	}
	if result.StopReason != "cancelled" {
		t.Fatalf("expected cancelled fallback for silent cancel, got %+v", result)
	}
}

func TestMiMoSystemReminderReplayFilter(t *testing.T) {
	t.Setenv("GO_WANT_ACP_STUB_NO_SESSION_UPDATES", "1")
	t.Setenv("GO_WANT_ACP_STUB_LOAD_UPDATES", "1")
	drv := startDriverForTest(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	history, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: session.ID})
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	var texts []string
	for _, turn := range history.Turns {
		for _, item := range turn.Items {
			texts = append(texts, item.Text)
		}
	}
	joined := strings.Join(texts, "|")
	if strings.Contains(joined, "system-reminder") {
		t.Fatalf("synthetic reminder leaked into replay: %q", joined)
	}
	if !strings.Contains(joined, "replayed") {
		t.Fatalf("expected genuine replay content, got %q", joined)
	}
	if !mimoReplayUpdateFilter(acp.Update{Kind: "user_message_chunk", Text: "<system-reminder>injected</system-reminder>"}) {
		t.Fatal("pure system reminder chunk must be filtered")
	}
	if mimoReplayUpdateFilter(acp.Update{Kind: "user_message_chunk", Text: "real user text"}) {
		t.Fatal("real user chunk must not be filtered")
	}
}

func TestMiMoCrossProjectSessionList(t *testing.T) {
	home := t.TempDir()
	db := createMiMoTestDB(t, home)
	dirOne := t.TempDir()
	dirTwo := t.TempDir()
	insertMiMoMessage(t, db, "m1", "db-session-1", 1000, `{"role":"assistant","content":"ok"}`)
	insertMiMoMessage(t, db, "m2", "db-session-4", 1000, `{"role":"assistant","content":"ok"}`)
	if _, err := db.Exec(`INSERT INTO session (id, directory, title, time_updated, time_archived) VALUES
		('db-session-1', ?, 'Alpha', 2000, NULL),
		('db-session-2', ?, 'Untitled', 1900, NULL),
		('db-session-3', ?, 'Archived', 1800, 1234),
		('db-session-4', ?, 'Beta', 1700, NULL)`, dirOne, dirOne, dirTwo, dirTwo); err != nil {
		t.Fatalf("insert sessions: %v", err)
	}
	drv := startDriverForTest(t, func(cfg *Config) { cfg.HomeDir = home })
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: t.TempDir()}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	page, err := drv.ListSessions(ctx, port.ListSessionsRequest{})
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	seen := map[string]port.SessionSummary{}
	for _, session := range page.Sessions {
		seen[session.ID] = session
	}
	for _, id := range []string{"db-session-1", "db-session-4"} {
		if _, ok := seen[id]; !ok {
			t.Errorf("expected %s in merged catalog: %+v", id, page.Sessions)
		}
	}
	if _, ok := seen["db-session-2"]; ok {
		t.Error("ghost Untitled session without messages must be omitted")
	}
	if _, ok := seen["db-session-3"]; ok {
		t.Error("archived session must be omitted from default listing")
	}
	filtered, err := drv.ListSessions(ctx, port.ListSessionsRequest{WorkDir: dirOne})
	if err != nil {
		t.Fatalf("filtered list: %v", err)
	}
	if len(filtered.Sessions) != 1 || filtered.Sessions[0].ID != "db-session-1" || filtered.Sessions[0].WorkDir != normalizeRealPath(dirOne) {
		t.Fatalf("unexpected filtered sessions: %+v", filtered.Sessions)
	}
}
