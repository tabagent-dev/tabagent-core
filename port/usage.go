package port

import (
	"context"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
)

// QuotaWindow describes consumption within one quota window.
type QuotaWindow struct {
	Name      string
	Unit      string
	Used      float64
	Limit     float64
	Remaining float64
	ResetsAt  time.Time
}

// UsageQuotaSnapshot is a point-in-time view of account quota usage.
type UsageQuotaSnapshot struct {
	Windows   []QuotaWindow
	UpdatedAt time.Time
	Metadata  map[string]string
}

// UsageQuota exposes account or provider quota queries.
type UsageQuota interface {
	ReadUsageQuota(ctx context.Context) (UsageQuotaSnapshot, error)
}

// UnsupportedUsageQuota provides explicit ErrUnsupported defaults.
type UnsupportedUsageQuota struct {
	Driver string
}

func (u UnsupportedUsageQuota) ReadUsageQuota(ctx context.Context) (UsageQuotaSnapshot, error) {
	return UsageQuotaSnapshot{}, core.Unsupported(u.Driver, "ReadUsageQuota")
}

// AsUsageQuota probes for usage quota support with declaration checks.
func AsUsageQuota(v any) (UsageQuota, bool) {
	if isNilValue(v) {
		return nil, false
	}
	quota, ok := v.(UsageQuota)
	if !ok {
		return nil, false
	}
	if !declarationSupportsAny(v, core.FeatureUsageQuota) {
		return nil, false
	}
	return quota, true
}
