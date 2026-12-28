package port

import (
	"context"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
)

// SessionSummary is a catalog entry for a stored session.
type SessionSummary struct {
	ID        string
	Title     string
	WorkDir   string
	Model     string
	CreatedAt time.Time
	UpdatedAt time.Time
	Archived  bool
	Metadata  map[string]string
}

// SessionPage is a cursor-paginated page of sessions.
type SessionPage struct {
	Sessions   []SessionSummary
	NextCursor string
}

// ListSessionsRequest filters and paginates a session catalog query.
type ListSessionsRequest struct {
	Cursor          string
	Limit           int
	IncludeArchived bool
	WorkDir         string
}

// SessionCatalog exposes cursor-paginated session listing and organization.
type SessionCatalog interface {
	ListSessions(ctx context.Context, req ListSessionsRequest) (SessionPage, error)
	RenameSession(ctx context.Context, sessionID, title string) error
	SetSessionArchived(ctx context.Context, sessionID string, archived bool) error
}

// UnsupportedSessionCatalog provides explicit ErrUnsupported defaults for
// drivers that embed it while not supporting the catalog port.
type UnsupportedSessionCatalog struct {
	Driver string
}

func (u UnsupportedSessionCatalog) ListSessions(ctx context.Context, req ListSessionsRequest) (SessionPage, error) {
	return SessionPage{}, core.Unsupported(u.Driver, "ListSessions")
}

func (u UnsupportedSessionCatalog) RenameSession(ctx context.Context, sessionID, title string) error {
	return core.Unsupported(u.Driver, "RenameSession")
}

func (u UnsupportedSessionCatalog) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	return core.Unsupported(u.Driver, "SetSessionArchived")
}

// AsSessionCatalog probes for a catalog implementation whose declaration also
// advertises at least one catalog-related feature.
func AsSessionCatalog(v any) (SessionCatalog, bool) {
	if isNilValue(v) {
		return nil, false
	}
	catalog, ok := v.(SessionCatalog)
	if !ok {
		return nil, false
	}
	if !declarationSupportsAny(v, core.FeatureSessionCatalog, core.FeatureSessionRename, core.FeatureSessionArchive) {
		return nil, false
	}
	return catalog, true
}
