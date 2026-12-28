// Package cursor implements a core.Driver for the Cursor CLI Agent Client
// Protocol runtime.
package cursor

import (
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil/acpdriver"
)

const driverName = "cursor"

// Config configures how the Cursor ACP process is launched.
type Config struct {
	Binary         string
	Args           []string
	WorkDir        string
	Env            []string
	GracePeriod    time.Duration
	MaxStderrBytes int
}

// Driver implements core.Driver and the optional ports for Cursor.
type Driver struct {
	*acpdriver.Driver
}

// New creates a Cursor ACP driver.
func New(cfg Config) *Driver {
	binary := cfg.Binary
	if binary == "" {
		binary = "cursor-agent"
	}
	return &Driver{Driver: acpdriver.New(acpdriver.Config{
		Name:           driverName,
		Version:        "0.1.0",
		Binary:         binary,
		Args:           cfg.Args,
		DefaultArgs:    []string{"acp", "--trust", "--disable-auto-update"},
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
		},
		RuntimePrerequisites: []string{"Cursor CLI"},
	})}
}
