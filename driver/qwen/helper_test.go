package qwen

import (
	"testing"

	"github.com/tabagent-dev/tabagent-core/internal/testutil/acpstub"
)

func TestHelperProcess(t *testing.T) {
	acpstub.RunIfEnv("GO_WANT_QWEN_STUB", acpstub.Options{
		ServerName:     "qwen-stub",
		CurrentModelID: "qwen-test",
		Models: []acpstub.Model{{
			ID:            "qwen-test",
			Name:          "Qwen Test",
			Provider:      "qwen",
			Description:   "stub qwen model",
			Default:       true,
			Reasoning:     true,
			ContextWindow: 200000,
		}},
		StrictSessionCwd: true,
		ConfigOptions: []acpstub.ConfigOption{
			{ID: "model", Category: "model", CurrentValue: "qwen-test"},
			{ID: "reasoning_effort", Category: "thought_level", CurrentValue: "medium"},
		},
	})
}
