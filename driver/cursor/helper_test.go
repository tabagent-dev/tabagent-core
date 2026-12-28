package cursor

import (
	"testing"

	"github.com/tabagent-dev/tabagent-core/internal/testutil/acpstub"
)

func TestHelperProcess(t *testing.T) {
	acpstub.RunIfEnv("GO_WANT_CURSOR_STUB", acpstub.Options{
		ServerName:     "cursor-stub",
		CurrentModelID: "cursor-test",
		Models: []acpstub.Model{{
			ID:            "cursor-test",
			Name:          "Cursor Test",
			Provider:      "cursor",
			Description:   "stub cursor model",
			Default:       true,
			Reasoning:     true,
			ContextWindow: 200000,
			Metadata: map[string]string{
				"effort_options":  "low,medium,high",
				"fast_options":    "true,false",
				"context_options": "128000,200000",
			},
		}},
	})
}
