// Package antigravity implements a core.Driver for the Antigravity CLI ACP
// runtime with an isolated headless usage quota probe.
package antigravity

import (
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil/acpdriver"
)

const driverName = "antigravity"

// Config configures how the Antigravity runtime is launched.
type Config struct {
	Binary         string
	Args           []string
	WorkDir        string
	Env            []string
	GracePeriod    time.Duration
	MaxStderrBytes int
	UsageTimeout   time.Duration
}

// Driver implements core.Driver and the optional ports for Antigravity.
type Driver struct {
	*acpdriver.Driver
	usage usageConfig
}

type usageConfig struct {
	binary  string
	workDir string
	env     []string
	timeout time.Duration
	grace   time.Duration
}

// New creates an Antigravity ACP driver.
func New(cfg Config) *Driver {
	binary := cfg.Binary
	if binary == "" {
		binary = "antigravity"
	}
	return &Driver{
		Driver: acpdriver.New(acpdriver.Config{
			Name:           driverName,
			Version:        "0.1.0",
			Binary:         binary,
			Args:           cfg.Args,
			DefaultArgs:    []string{"acp"},
			WorkDir:        cfg.WorkDir,
			Env:            cfg.Env,
			GracePeriod:    cfg.GracePeriod,
			MaxStderrBytes: cfg.MaxStderrBytes,
			Features: []core.Feature{
				core.FeatureStreaming,
				core.FeatureReasoningSummary,
				core.FeatureToolEvents,
				core.FeatureApprovals,
				core.FeatureApprovalAlways,
				core.FeatureInterrupt,
				core.FeatureSessionCatalog,
				core.FeatureHistory,
				core.FeatureModels,
				core.FeatureSettings,
				core.FeatureUsageQuota,
			},
			RuntimePrerequisites: []string{"Antigravity CLI"},
			ReplayDrainTimeout:   20 * time.Second,
		}),
		usage: usageConfig{
			binary:  binary,
			workDir: cfg.WorkDir,
			env:     cfg.Env,
			timeout: cfg.UsageTimeout,
			grace:   cfg.GracePeriod,
		},
	}
}
