package qwen

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/port"
)

type acpCallRecord struct {
	Method    string `json:"method"`
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
	Model     string `json:"model"`
	Effort    string `json:"effort"`
}

func readACPCalls(t *testing.T, path string) []acpCallRecord {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open call log: %v", err)
	}
	defer func() { _ = file.Close() }()
	var calls []acpCallRecord
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var call acpCallRecord
		if err := json.Unmarshal([]byte(line), &call); err != nil {
			t.Fatalf("decode call log %q: %v", line, err)
		}
		calls = append(calls, call)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan call log: %v", err)
	}
	return calls
}

func configSetCalls(calls []acpCallRecord) []acpCallRecord {
	var out []acpCallRecord
	for _, call := range calls {
		if call.Method == "session/set_config_option" {
			out = append(out, call)
		}
	}
	return out
}

func countMethod(calls []acpCallRecord, method string) int {
	count := 0
	for _, call := range calls {
		if call.Method == method {
			count++
		}
	}
	return count
}

func drainQwenStream(t *testing.T, ctx context.Context, drv *Driver, req core.SendRequest) {
	t.Helper()
	stream, err := drv.Send(ctx, req)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	defer func() { _ = stream.Close() }()
	for event, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
		if event.Type == core.EventTurnCompleted {
			return
		}
	}
}

func TestQwenSeedConfigOptionsSkipsUnchangedFirstSend(t *testing.T) {
	logPath := t.TempDir() + "/calls.jsonl"
	t.Setenv("GO_WANT_ACP_STUB_CALL_LOG", logPath)
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	drainQwenStream(t, ctx, drv, core.SendRequest{
		SessionID: session.ID,
		Prompt:    "seeded defaults",
		Model:     "qwen-test",
		Effort:    "medium",
	})
	calls := readACPCalls(t, logPath)
	if sets := configSetCalls(calls); len(sets) != 0 {
		t.Fatalf("unchanged seeded options must skip set_config_option: %+v", sets)
	}
	if countMethod(calls, "session/prompt") != 1 {
		t.Fatalf("expected one prompt call, got %+v", calls)
	}
}

func assertConfigSetValues(t *testing.T, calls []acpCallRecord, wants ...[2]string) {
	t.Helper()
	sets := configSetCalls(calls)
	if len(sets) != len(wants) {
		t.Fatalf("config set calls = %+v, want %d calls", sets, len(wants))
	}
	for i, want := range wants {
		if sets[i].ConfigID != want[0] || sets[i].Value != want[1] {
			t.Fatalf("config set call %d = %+v, want %s=%s", i, sets[i], want[0], want[1])
		}
	}
}

func firstMethodIndex(calls []acpCallRecord, method string) int {
	for i, call := range calls {
		if call.Method == method {
			return i
		}
	}
	return -1
}

func TestQwenFirstSendAppliesChangedConfigBeforePrompt(t *testing.T) {
	logPath := t.TempDir() + "/calls.jsonl"
	t.Setenv("GO_WANT_ACP_STUB_CALL_LOG", logPath)
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	selection := core.SendRequest{SessionID: session.ID, Prompt: "changed effort", Model: "qwen-test", Effort: "high"}
	drainQwenStream(t, ctx, drv, selection)
	calls := readACPCalls(t, logPath)
	assertConfigSetValues(t, calls, [2]string{"reasoning_effort", "high"})
	setIdx := firstMethodIndex(calls, "session/set_config_option")
	promptIdx := firstMethodIndex(calls, "session/prompt")
	if setIdx < 0 || promptIdx < 0 || setIdx >= promptIdx {
		t.Fatalf("expected set_config_option before prompt, got %+v", calls)
	}
}

func TestQwenSendDeduplicatesAndAppliesModelChange(t *testing.T) {
	logPath := t.TempDir() + "/calls.jsonl"
	t.Setenv("GO_WANT_ACP_STUB_CALL_LOG", logPath)
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	selection := core.SendRequest{SessionID: session.ID, Prompt: "changed effort", Model: "qwen-test", Effort: "high"}
	drainQwenStream(t, ctx, drv, selection)
	second := core.SendRequest{SessionID: session.ID, Prompt: "repeat effort", Model: "qwen-test", Effort: "high"}
	drainQwenStream(t, ctx, drv, second)
	assertConfigSetValues(t, readACPCalls(t, logPath), [2]string{"reasoning_effort", "high"})
	modelChange := core.SendRequest{SessionID: session.ID, Prompt: "changed model", Model: "qwen-next", Effort: "high"}
	drainQwenStream(t, ctx, drv, modelChange)
	assertConfigSetValues(t, readACPCalls(t, logPath),
		[2]string{"reasoning_effort", "high"},
		[2]string{"model", "qwen-next"},
	)
}

func TestQwenSendConfigRejectionReturnsNativeRejectionWithoutStatePollution(t *testing.T) {
	logPath := t.TempDir() + "/calls.jsonl"
	t.Setenv("GO_WANT_ACP_STUB_CALL_LOG", logPath)
	t.Setenv("GO_WANT_ACP_STUB_REJECT_CONFIG", "unsupported-by-native")
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	_, err = drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "rejected", Effort: "unsupported-by-native"})
	if err == nil {
		t.Fatal("expected native config rejection")
	}
	if !errors.Is(err, core.KindNativeRejection) {
		t.Fatalf("expected KindNativeRejection, got %v", err)
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 {
		t.Fatalf("expected wrapped RPCError(-32602), got %v", err)
	}
	calls := readACPCalls(t, logPath)
	if len(configSetCalls(calls)) != 1 {
		t.Fatalf("expected one attempted config call, got %+v", calls)
	}
	if countMethod(calls, "session/prompt") != 0 {
		t.Fatalf("rejected send must not send prompt: %+v", calls)
	}
	// Confirmed config remains medium, so a matching send skips config calls and
	// proves no active turn was left registered after the rejection.
	drainQwenStream(t, ctx, drv, core.SendRequest{SessionID: session.ID, Prompt: "ok", Effort: "medium"})
	calls = readACPCalls(t, logPath)
	if len(configSetCalls(calls)) != 1 {
		t.Fatalf("rejected send polluted confirmed config: %+v", calls)
	}
	if countMethod(calls, "session/prompt") != 1 {
		t.Fatalf("expected follow-up prompt after rejection, got %+v", calls)
	}
}

func TestQwenSendConfigErrorClassification(t *testing.T) {
	t.Run("auth required", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_AUTH_REQUIRED", "session/set_config_option")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		_, err = drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "auth", Effort: "high"})
		if !errors.Is(err, core.KindAuthRequired) || !errors.Is(err, core.ErrAuthenticationRequired) {
			t.Fatalf("expected KindAuthRequired, got %v", err)
		}
		var rpcErr *jsonrpc.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != -32000 {
			t.Fatalf("expected RPCError(-32000) cause, got %v", err)
		}
	})
	t.Run("transport fault", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_CONFIG_FAULT", "malformed")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		_, err = drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "fault", Effort: "high"})
		if !errors.Is(err, core.KindNativeFailure) {
			t.Fatalf("expected KindNativeFailure, got %v", err)
		}
		var malformed *jsonrpc.MalformedFrameError
		if !errors.As(err, &malformed) {
			t.Fatalf("expected MalformedFrameError cause, got %v", err)
		}
	})
}

func TestQwenReadHistoryAndResumeLoadConfigOptions(t *testing.T) {
	logPath := t.TempDir() + "/calls.jsonl"
	t.Setenv("GO_WANT_ACP_STUB_CALL_LOG", logPath)
	t.Setenv("GO_WANT_ACP_STUB_NO_SESSION_UPDATES", "1")
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	drainQwenStream(t, ctx, drv, core.SendRequest{SessionID: session.ID, Prompt: "first", Effort: "high"})
	if _, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: session.ID}); err != nil {
		t.Fatalf("read history: %v", err)
	}
	if _, err := drv.ResumeSession(ctx, core.ResumeSessionRequest{SessionID: session.ID, WorkDir: "work"}); err != nil {
		t.Fatalf("resume session: %v", err)
	}
	calls := readACPCalls(t, logPath)
	if countMethod(calls, "session/load") < 2 {
		t.Fatalf("expected session/load for history and resume, got %+v", calls)
	}
	drainQwenStream(t, ctx, drv, core.SendRequest{SessionID: session.ID, Prompt: "repeat", Effort: "high"})
	calls = readACPCalls(t, logPath)
	if sets := configSetCalls(calls); len(sets) != 1 {
		t.Fatalf("history or resume load overwrote confirmed config: %+v", sets)
	}
}
