package kimi

import (
	"testing"

	"github.com/tabagent-dev/tabagent-core/internal/testutil/acpstub"
)

func TestHelperProcess(t *testing.T) {
	acpstub.RunIfEnv("GO_WANT_KIMI_STUB", acpstub.Options{
		ServerName:     "kimi-stub",
		CurrentModelID: "kimi-test",
		Models: []acpstub.Model{{
			ID:            "kimi-test",
			Name:          "Kimi Test",
			Provider:      "kimi",
			Description:   "stub kimi model",
			Default:       true,
			Reasoning:     true,
			ContextWindow: 200000,
		}},
		StrictSessionCwd: true,
	})
}
