package minimax

import (
	"testing"

	"github.com/tabagent-dev/tabagent-core/internal/testutil/acpstub"
)

func TestHelperProcess(t *testing.T) {
	acpstub.RunIfEnv("GO_WANT_MINIMAX_STUB", acpstub.Options{
		ServerName:     "minimax-stub",
		CurrentModelID: "minimax-test",
		Models: []acpstub.Model{{
			ID:            "minimax-test",
			Name:          "MiniMax Test",
			Provider:      "minimax",
			Description:   "stub minimax model",
			Default:       true,
			Reasoning:     true,
			ContextWindow: 200000,
		}},
		StrictSessionCwd: true,
	})
}
