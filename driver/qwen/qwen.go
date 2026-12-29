// Package qwen implements a core.Driver for the Qwen Code ACP runtime.
package qwen

import (
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil/acpdriver"
)

const driverName = "qwen"

// Config configures how the Qwen Code ACP process is launched.
type Config struct {
	Binary         string
	Args           []string
	WorkDir        string
	Env            []string
	GracePeriod    time.Duration
	MaxStderrBytes int
}

// Driver implements core.Driver and the optional ports for Qwen Code.
type Driver struct {
	*acpdriver.Driver
}

// New creates a Qwen Code ACP driver.
func New(cfg Config) *Driver {
	binary := cfg.Binary
	if binary == "" {
		binary = "qwen"
	}
	return &Driver{Driver: acpdriver.New(acpdriver.Config{
		Name:           driverName,
		Version:        "0.1.0",
		Binary:         binary,
		Args:           cfg.Args,
		DefaultArgs:    []string{"--acp"},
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
			"Node.js >= 22.0.0",
			"Qwen Code CLI (@qwen-code/qwen-code)",
		},
		ExplicitSessionConfig: true,
	})}
}
