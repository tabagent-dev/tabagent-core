package pi

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/pirpc"
	"github.com/tabagent-dev/tabagent-core/port"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

func TestPiSettingsPassthroughContract(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	const dynamicModel = "future-provider/future-model-X"
	const dynamicThinking = "future-tier-X"
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{
		"model":         dynamicModel,
		"thinkingLevel": dynamicThinking,
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if updated.Values["model"] != dynamicModel || updated.Values["thinkingLevel"] != dynamicThinking {
		t.Fatalf("dynamic settings did not reach runtime: %+v", updated.Values)
	}

	const sendEffort = "future-send-tier-Y"
	collectPiText(t, ctx, drv, core.SendRequest{
		SessionID: session.ID,
		Prompt:    "hello dynamic options",
		Model:     dynamicModel,
		Effort:    sendEffort,
	})
	readBack, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if readBack.Values["model"] != dynamicModel || readBack.Values["thinkingLevel"] != sendEffort {
		t.Fatalf("dynamic send options did not reach runtime: %+v", readBack.Values)
	}
}

func TestPiSettingsNativeRejectionClassification(t *testing.T) {
	const rejected = "unsupported-by-native"
	t.Run("native rejection", func(t *testing.T) {
		t.Setenv("GO_WANT_PI_STUB_REJECT_THINKING", rejected)
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"}); err != nil {
			t.Fatalf("create session: %v", err)
		}
		_, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"thinkingLevel": rejected})
		if err == nil {
			t.Fatal("expected native rejection")
		}
		if !errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("expected KindNativeRejection, got %v", err)
		}
		var commandErr *pirpc.CommandError
		if !errors.As(err, &commandErr) || commandErr.Command != "set_thinking_level" {
			t.Fatalf("expected wrapped CommandError, got %v", err)
		}
		var structured *core.Error
		if !errors.As(err, &structured) || structured.Cause == nil {
			t.Fatalf("expected structured error with cause, got %v", err)
		}
	})
	t.Run("malformed transport fault", func(t *testing.T) {
		t.Setenv("GO_WANT_PI_STUB_UPDATE_FAULT", "malformed")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"}); err != nil {
			t.Fatalf("create session: %v", err)
		}
		_, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"thinkingLevel": "future-tier-X"})
		if err == nil {
			t.Fatal("expected malformed frame error")
		}
		if !errors.Is(err, core.KindNativeFailure) || errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("expected KindNativeFailure, got %v", err)
		}
		var malformed *pirpc.MalformedFrameError
		if !errors.As(err, &malformed) {
			t.Fatalf("expected wrapped MalformedFrameError, got %v", err)
		}
	})
	t.Run("process crash fault", func(t *testing.T) {
		t.Setenv("GO_WANT_PI_STUB_UPDATE_FAULT", "crash")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"}); err != nil {
			t.Fatalf("create session: %v", err)
		}
		_, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"thinkingLevel": "future-tier-X"})
		if err == nil {
			t.Fatal("expected process crash error")
		}
		if !errors.Is(err, core.KindNativeFailure) || errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("expected KindNativeFailure, got %v", err)
		}
		var exitErr *process.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("expected wrapped process.ExitError, got %v", err)
		}
	})
}
