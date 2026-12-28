package port

import (
	"context"

	"github.com/tabagent-dev/tabagent-core/core"
)

// RecallAndSendRequest combines recalled context with a new prompt.
type RecallAndSendRequest struct {
	SessionID string
	Prompt    string
	Recall    []string
	Model     string
	Effort    string
	Metadata  map[string]string
}

// ForkSessionRequest clones a session into a new branch.
type ForkSessionRequest struct {
	SessionID string
	WorkDir   string
}

// CompactSessionRequest condenses session history to reclaim context.
type CompactSessionRequest struct {
	SessionID    string
	Instructions string
}

// SessionOperations exposes optional session-level transformations.
type SessionOperations interface {
	RecallAndSend(ctx context.Context, req RecallAndSendRequest) (core.Stream, error)
	ForkSession(ctx context.Context, req ForkSessionRequest) (core.Session, error)
	CompactSession(ctx context.Context, req CompactSessionRequest) (core.Stream, error)
}

// UnsupportedSessionOperations provides explicit ErrUnsupported defaults.
type UnsupportedSessionOperations struct {
	Driver string
}

func (u UnsupportedSessionOperations) RecallAndSend(ctx context.Context, req RecallAndSendRequest) (core.Stream, error) {
	return nil, core.Unsupported(u.Driver, "RecallAndSend")
}

func (u UnsupportedSessionOperations) ForkSession(ctx context.Context, req ForkSessionRequest) (core.Session, error) {
	return core.Session{}, core.Unsupported(u.Driver, "ForkSession")
}

func (u UnsupportedSessionOperations) CompactSession(ctx context.Context, req CompactSessionRequest) (core.Stream, error) {
	return nil, core.Unsupported(u.Driver, "CompactSession")
}

// AsSessionOperations probes for session operations with declaration checks.
func AsSessionOperations(v any) (SessionOperations, bool) {
	if isNilValue(v) {
		return nil, false
	}
	ops, ok := v.(SessionOperations)
	if !ok {
		return nil, false
	}
	if !declarationSupportsAny(v, core.FeatureRecall, core.FeatureFork, core.FeatureCompact) {
		return nil, false
	}
	return ops, true
}
