package codex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/port"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

func TestCodexSettingsPassthroughContract(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const dynamicModel = "future-model-X"
	const dynamicEffort = "future-tier-X"
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{
		"model":  dynamicModel,
		"effort": dynamicEffort,
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if updated.Values["model"] != dynamicModel || updated.Values["effort"] != dynamicEffort {
		t.Fatalf("dynamic settings were not forwarded to runtime: %+v", updated.Values)
	}
	readBack, err := drv.ReadSettings(ctx, port.SettingsScopeGlobal)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if readBack.Values["model"] != dynamicModel || readBack.Values["effort"] != dynamicEffort {
		t.Fatalf("dynamic settings readback mismatch: %+v", readBack.Values)
	}
}

func TestCodexSettingsNativeRejectionClassification(t *testing.T) {
	const rejected = "unsupported-by-native"
	t.Run("native rejection", func(t *testing.T) {
		t.Setenv("GO_WANT_CODEX_STUB_REJECT_EFFORT", rejected)
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"effort": rejected})
		if err == nil {
			t.Fatal("expected native rejection")
		}
		if !errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("expected KindNativeRejection, got %v", err)
		}
		var rpcErr *jsonrpc.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 {
			t.Fatalf("expected wrapped RPCError(-32602), got %v", err)
		}
		var structured *core.Error
		if !errors.As(err, &structured) || structured.Cause == nil {
			t.Fatalf("expected structured error with cause, got %v", err)
		}
	})
	t.Run("malformed transport fault", func(t *testing.T) {
		t.Setenv("GO_WANT_CODEX_STUB_UPDATE_FAULT", "malformed")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"model": "future-model-X"})
		if err == nil {
			t.Fatal("expected malformed frame error")
		}
		if !errors.Is(err, core.KindNativeFailure) || errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("expected KindNativeFailure, got %v", err)
		}
		var malformed *jsonrpc.MalformedFrameError
		if !errors.As(err, &malformed) {
			t.Fatalf("expected wrapped MalformedFrameError, got %v", err)
		}
	})
	t.Run("process crash fault", func(t *testing.T) {
		t.Setenv("GO_WANT_CODEX_STUB_UPDATE_FAULT", "crash")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{"model": "future-model-X"})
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
