package port

import (
	"context"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
)

// SubagentInfo describes a child agent spawned by a session.
type SubagentInfo struct {
	ID              string
	ParentSessionID string
	Name            string
	Kind            string
	Status          string
	StartedAt       time.Time
	CompletedAt     time.Time
}

// SubagentHistoryRequest asks for the history of one subagent.
type SubagentHistoryRequest struct {
	ParentSessionID string
	SubagentID      string
	Cursor          string
	Limit           int
}

// SubagentHistoryPage is a paginated view of subagent turns.
type SubagentHistoryPage struct {
	Turns      []Turn
	NextCursor string
}

// BackgroundTaskInfo describes a task running in the background.
type BackgroundTaskInfo struct {
	ID          string
	SessionID   string
	Name        string
	Command     string
	Status      string
	StartedAt   time.Time
	CompletedAt time.Time
	ExitCode    *int
}

// Observability exposes subagent and background task introspection.
type Observability interface {
	ListSubagents(ctx context.Context, sessionID string) ([]SubagentInfo, error)
	ReadSubagentHistory(ctx context.Context, req SubagentHistoryRequest) (SubagentHistoryPage, error)
	ListBackgroundTasks(ctx context.Context, sessionID string) ([]BackgroundTaskInfo, error)
	StopBackgroundTask(ctx context.Context, sessionID, taskID string) error
}

// UnsupportedObservability provides explicit ErrUnsupported defaults.
type UnsupportedObservability struct {
	Driver string
}

func (u UnsupportedObservability) ListSubagents(ctx context.Context, sessionID string) ([]SubagentInfo, error) {
	return nil, core.Unsupported(u.Driver, "ListSubagents")
}

func (u UnsupportedObservability) ReadSubagentHistory(ctx context.Context, req SubagentHistoryRequest) (SubagentHistoryPage, error) {
	return SubagentHistoryPage{}, core.Unsupported(u.Driver, "ReadSubagentHistory")
}

func (u UnsupportedObservability) ListBackgroundTasks(ctx context.Context, sessionID string) ([]BackgroundTaskInfo, error) {
	return nil, core.Unsupported(u.Driver, "ListBackgroundTasks")
}

func (u UnsupportedObservability) StopBackgroundTask(ctx context.Context, sessionID, taskID string) error {
	return core.Unsupported(u.Driver, "StopBackgroundTask")
}

// AsObservability probes for observability with declaration checks.
func AsObservability(v any) (Observability, bool) {
	if isNilValue(v) {
		return nil, false
	}
	obs, ok := v.(Observability)
	if !ok {
		return nil, false
	}
	if !declarationSupportsAny(v, core.FeatureSubagents, core.FeatureBackgroundTasks) {
		return nil, false
	}
	return obs, true
}
