package opencode

import (
	"context"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

func TestOpencodeSettingsPassthroughContract(t *testing.T) {
	drv, stub := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const dynamicModel = "future-model-X"
	const dynamicEffort = "future-tier-X"
	updated, err := drv.UpdateSettings(ctx, port.SettingsScopeGlobal, map[string]any{
		"model":  "future-provider/" + dynamicModel,
		"effort": dynamicEffort,
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if updated.Values["model"] != "future-provider/"+dynamicModel || updated.Values["effort"] != dynamicEffort {
		t.Fatalf("dynamic settings were not preserved: %+v", updated.Values)
	}

	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	stream, err := drv.Send(ctx, core.SendRequest{
		SessionID: session.ID,
		Prompt:    "hello dynamic options",
		Model:     "future-provider/" + dynamicModel,
		Effort:    dynamicEffort,
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	for _, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			t.Fatalf("events: %v", nextErr)
		}
	}
	stub.mu.Lock()
	model := stub.sessions[session.ID].Model
	stub.mu.Unlock()
	if model.ProviderID != "future-provider" || model.ID != dynamicModel || model.Variant != dynamicEffort {
		t.Fatalf("dynamic options were not forwarded to the runtime: %+v", model)
	}
}
