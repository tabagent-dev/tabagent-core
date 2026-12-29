package acpdriver

import (
	"testing"

	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
)

func TestExtractConfigOptionValues(t *testing.T) {
	model, effort := extractConfigOptionValues([]acp.ConfigOption{
		{ID: "model", CurrentValue: "  model-a  "},
		{ID: "reasoning_effort", Category: "thought_level", CurrentValue: " high "},
	})
	if model != "model-a" || effort != "high" {
		t.Fatalf("extractConfigOptionValues = (%q, %q), want (model-a, high)", model, effort)
	}
	model, effort = extractConfigOptionValues([]acp.ConfigOption{
		{ID: "custom", Category: "model", CurrentValue: "model-b"},
		{ID: "other", Category: "thought_level", CurrentValue: "low"},
	})
	if model != "model-b" || effort != "low" {
		t.Fatalf("category fallback = (%q, %q), want (model-b, low)", model, effort)
	}
}

func TestSeedSessionConfigDoesNotOverwriteConfirmedValues(t *testing.T) {
	d := New(Config{Name: "qwen", ExplicitSessionConfig: true})
	d.seedSessionConfig("s1", []acp.ConfigOption{
		{ID: "model", CurrentValue: "native-model"},
		{ID: "reasoning_effort", Category: "thought_level", CurrentValue: "high"},
	})
	if got := d.sessionConfig["s1"]; got.model != "native-model" || got.effort != "high" {
		t.Fatalf("initial seed = %+v, want native values", got)
	}
	d.sessionConfig["s1"] = sessionConfigState{model: "confirmed-model", effort: "medium"}
	d.seedSessionConfig("s1", []acp.ConfigOption{
		{ID: "model", CurrentValue: "stale-model"},
		{ID: "reasoning_effort", Category: "thought_level", CurrentValue: "low"},
	})
	if got := d.sessionConfig["s1"]; got.model != "confirmed-model" || got.effort != "medium" {
		t.Fatalf("confirmed values overwritten: %+v", got)
	}
	partial := New(Config{Name: "qwen", ExplicitSessionConfig: true})
	partial.sessionConfig["s1"] = sessionConfigState{model: "confirmed-model"}
	partial.seedSessionConfig("s1", []acp.ConfigOption{
		{ID: "model", CurrentValue: "stale-model"},
		{ID: "reasoning_effort", Category: "thought_level", CurrentValue: "low"},
	})
	if got := partial.sessionConfig["s1"]; got.model != "confirmed-model" || got.effort != "low" {
		t.Fatalf("partial seed = %+v, want preserved model and filled effort", got)
	}
	disabled := New(Config{Name: "grok"})
	disabled.seedSessionConfig("s1", []acp.ConfigOption{{ID: "model", CurrentValue: "native-model"}})
	if len(disabled.sessionConfig) != 0 {
		t.Fatalf("disabled explicit config must not seed: %+v", disabled.sessionConfig)
	}
}
