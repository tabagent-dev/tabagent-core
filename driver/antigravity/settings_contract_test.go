package antigravity

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

func TestAntigravitySettingsPassthroughContract(t *testing.T) {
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
	stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "hello dynamic options"})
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
	if !strings.Contains(text.String(), "model="+dynamicModel) || !strings.Contains(text.String(), "effort="+dynamicEffort) {
		t.Fatalf("dynamic options were not forwarded to the runtime: %q", text.String())
	}
}
