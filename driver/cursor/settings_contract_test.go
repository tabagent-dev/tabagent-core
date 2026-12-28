package cursor

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

func TestCursorSettingsPassthroughContract(t *testing.T) {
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
		t.Fatalf("dynamic settings were not preserved: %+v", updated.Values)
	}

	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	text := collectTurnText(t, ctx, drv, core.SendRequest{SessionID: session.ID, Prompt: "hello dynamic options"})
	if !strings.Contains(text, "model="+dynamicModel) || !strings.Contains(text, "effort="+dynamicEffort) {
		t.Fatalf("dynamic options were not forwarded to the runtime: %q", text)
	}
}
