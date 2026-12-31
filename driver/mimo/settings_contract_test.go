package mimo

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

func TestMiMoSettingsPassthroughContract(t *testing.T) {
	drv := startDriverForTest(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	const dynamicModel = "opencode-go/future-mimo-model-X"
	const dynamicEffort = "future-mimo-effort-X"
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
	text := drainMiMoStream(t, ctx, drv, core.SendRequest{SessionID: session.ID, Prompt: "hello dynamic options"})
	if !strings.Contains(text, "model="+dynamicModel) || !strings.Contains(text, "effort="+dynamicEffort) {
		t.Fatalf("dynamic options were not forwarded to runtime: %q", text)
	}
}
