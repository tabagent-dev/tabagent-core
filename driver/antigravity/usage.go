package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/port"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

const (
	defaultUsageTimeout = 10 * time.Second
	maxUsageOutputBytes = 1 << 20
)

type usageResponse struct {
	Windows   []usageWindow     `json:"windows"`
	UpdatedAt json.RawMessage   `json:"updatedAt,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

type usageWindow struct {
	Name      string          `json:"name"`
	Unit      string          `json:"unit"`
	Used      float64         `json:"used"`
	Limit     float64         `json:"limit"`
	Remaining *float64        `json:"remaining,omitempty"`
	ResetsAt  json.RawMessage `json:"resetsAt,omitempty"`
}

func unsupportedUsage(cause error) error {
	if cause == nil {
		cause = core.ErrUnsupported
	} else if !errors.Is(cause, core.ErrUnsupported) {
		cause = fmt.Errorf("%w: %w", core.ErrUnsupported, cause)
	}
	return core.WrapError(cause, core.KindNativeRejection, driverName, "ReadUsageQuota")
}

// ReadUsageQuota runs a bounded headless usage probe outside the ACP process.
func (d *Driver) ReadUsageQuota(ctx context.Context) (port.UsageQuotaSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := d.StateError("ReadUsageQuota"); err != nil {
		return port.UsageQuotaSnapshot{}, err
	}
	timeout := d.usage.timeout
	if timeout <= 0 {
		timeout = defaultUsageTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	output, exitCode, err := d.runUsageCommand(probeCtx)
	if err != nil {
		if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
			return port.UsageQuotaSnapshot{}, driverutil.OperationError(driverName, "ReadUsageQuota", core.KindTimeout, probeCtx.Err())
		}
		if errors.Is(probeCtx.Err(), context.Canceled) {
			return port.UsageQuotaSnapshot{}, driverutil.OperationError(driverName, "ReadUsageQuota", core.KindUnavailable, probeCtx.Err())
		}
		if exitCode == 2 {
			return port.UsageQuotaSnapshot{}, unsupportedUsage(err)
		}
		return port.UsageQuotaSnapshot{}, driverutil.OperationError(driverName, "ReadUsageQuota", core.KindNativeFailure, err)
	}
	if exitCode == 2 {
		return port.UsageQuotaSnapshot{}, unsupportedUsage(errors.New("unauthenticated or missing API key"))
	}
	snapshot, parseErr := parseUsageOutput(output)
	if parseErr != nil {
		return port.UsageQuotaSnapshot{}, unsupportedUsage(parseErr)
	}
	return snapshot, nil
}

func (d *Driver) runUsageCommand(ctx context.Context) ([]byte, int, error) {
	spec := process.Spec{
		Command:     d.usage.binary,
		Args:        []string{"-p", "/usage", "--output-format", "json"},
		WorkDir:     d.usage.workDir,
		Env:         d.usage.env,
		GracePeriod: d.usage.grace,
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	proc, err := process.Start(ctx, spec)
	if err != nil {
		return nil, 0, err
	}
	output, readErr := io.ReadAll(io.LimitReader(proc.Stdout(), maxUsageOutputBytes))
	waitErr := proc.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return output, 0, ctxErr
	}
	if waitErr != nil {
		var exitErr *process.ExitError
		if errors.As(waitErr, &exitErr) {
			return output, exitErr.ExitCode, waitErr
		}
		return output, 0, waitErr
	}
	if readErr != nil {
		return output, 0, readErr
	}
	return output, 0, nil
}

func parseUsageOutput(output []byte) (port.UsageQuotaSnapshot, error) {
	trimmed := strings.TrimSpace(string(output))
	if trimmed == "" {
		return port.UsageQuotaSnapshot{}, errors.New("empty usage output")
	}
	var response usageResponse
	if err := json.Unmarshal([]byte(trimmed), &response); err != nil {
		return port.UsageQuotaSnapshot{}, fmt.Errorf("invalid usage format: %w", err)
	}
	windows := make([]port.QuotaWindow, 0, len(response.Windows))
	for _, raw := range response.Windows {
		window := port.QuotaWindow{
			Name:      raw.Name,
			Unit:      raw.Unit,
			Used:      raw.Used,
			Limit:     raw.Limit,
			Remaining: remainingValue(raw),
			ResetsAt:  parseResetTime(raw.ResetsAt),
		}
		windows = append(windows, window)
	}
	updatedAt := parseTimestamp(response.UpdatedAt)
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	return port.UsageQuotaSnapshot{
		Windows:   windows,
		UpdatedAt: updatedAt,
		Metadata:  response.Metadata,
	}, nil
}

func remainingValue(raw usageWindow) float64 {
	if raw.Remaining != nil {
		return *raw.Remaining
	}
	if raw.Limit <= 0 {
		return 0
	}
	remaining := raw.Limit - raw.Used
	if remaining < 0 {
		return 0
	}
	return remaining
}

func parseTimestamp(raw json.RawMessage) time.Time {
	if len(raw) == 0 {
		return time.Time{}
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return time.Time{}
	}
	if text == "" || text == "0" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, text)
	}
	if err != nil || parsed.Unix() <= 0 {
		return time.Time{}
	}
	return parsed.UTC()
}

func parseResetTime(raw json.RawMessage) time.Time {
	if len(raw) == 0 {
		return time.Time{}
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err == nil {
		if number <= 0 {
			return time.Time{}
		}
		return time.Unix(int64(number), 0).UTC()
	}
	return parseTimestamp(raw)
}
