// Package minimax implements a core.Driver for the MiniMax Code ACP runtime.
package minimax

import (
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil/acpdriver"
)

const driverName = "minimax"

// Config configures how the MiniMax Code ACP process is launched.
type Config struct {
	Binary         string
	Args           []string
	WorkDir        string
	Env            []string
	GracePeriod    time.Duration
	MaxStderrBytes int
}

// Driver implements core.Driver and the optional ports for MiniMax Code.
type Driver struct {
	*acpdriver.Driver
}

// New creates a MiniMax Code ACP driver.
func New(cfg Config) *Driver {
	binary := cfg.Binary
	if binary == "" {
		binary = "mcode"
	}
	return &Driver{Driver: acpdriver.New(acpdriver.Config{
		Name:           driverName,
		Version:        "0.1.0",
		Binary:         binary,
		Args:           cfg.Args,
		DefaultArgs:    []string{"acp", "--no-ptc"},
		WorkDir:        cfg.WorkDir,
		Env:            cfg.Env,
		GracePeriod:    cfg.GracePeriod,
		MaxStderrBytes: cfg.MaxStderrBytes,
		Features: []core.Feature{
			core.FeatureStreaming,
			core.FeatureReasoningSummary,
			core.FeatureToolEvents,
			core.FeatureApprovals,
			core.FeatureInterrupt,
			core.FeatureSessionCatalog,
			core.FeatureHistory,
			core.FeatureModels,
			core.FeatureSettings,
		},
		RuntimePrerequisites: []string{
			"Node.js >= 22.19 <23 || >=24 <27",
			"@minimax-ai/code CLI (mcode acp --no-ptc)",
			"Linux glibc (musl unsupported)",
		},
	})}
}
