package port

import (
	"context"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
)

// TurnStatus classifies a historical turn outcome.
type TurnStatus string

const (
	TurnStatusPending   TurnStatus = "pending"
	TurnStatusRunning   TurnStatus = "running"
	TurnStatusCompleted TurnStatus = "completed"
	TurnStatusCancelled TurnStatus = "cancelled"
	TurnStatusFailed    TurnStatus = "failed"
)

// WorkItem is one persisted entry inside a historical turn.
type WorkItem struct {
	ID        string
	Kind      string
	Role      string
	Tool      string
	Text      string
	Status    string
	Timestamp time.Time
	Data      map[string]any
}

// Turn is one persisted conversation turn.
type Turn struct {
	ID          string
	SessionID   string
	Prompt      string
	Status      TurnStatus
	StartedAt   time.Time
	CompletedAt time.Time
	Items       []WorkItem
	Usage       *core.TurnUsage
	Error       string
}

// HistoryRequest asks for a page of historical turns.
type HistoryRequest struct {
	SessionID string
	Cursor    string
	Limit     int
}

// HistoryPage is a cursor-paginated page of historical turns.
type HistoryPage struct {
	Turns      []Turn
	NextCursor string
}

// HistoryReader reads cold session history.
type HistoryReader interface {
	ReadHistory(ctx context.Context, req HistoryRequest) (HistoryPage, error)
}

// UnsupportedHistoryReader provides explicit ErrUnsupported defaults.
type UnsupportedHistoryReader struct {
	Driver string
}

func (u UnsupportedHistoryReader) ReadHistory(ctx context.Context, req HistoryRequest) (HistoryPage, error) {
	return HistoryPage{}, core.Unsupported(u.Driver, "ReadHistory")
}

// AsHistoryReader probes for a history reader whose declaration advertises
// the history feature.
func AsHistoryReader(v any) (HistoryReader, bool) {
	if isNilValue(v) {
		return nil, false
	}
	reader, ok := v.(HistoryReader)
	if !ok {
		return nil, false
	}
	if !declarationSupportsAny(v, core.FeatureHistory) {
		return nil, false
	}
	return reader, true
}
