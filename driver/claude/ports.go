package claude

import (
	"context"
	"strings"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/claudebridge"
	"github.com/tabagent-dev/tabagent-core/port"
)

func parseTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed
	}
	return time.Time{}
}

func historyStatus(raw string) port.TurnStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "complete", "success", "end_turn":
		return port.TurnStatusCompleted
	case "cancelled", "canceled", "interrupted":
		return port.TurnStatusCancelled
	case "failed", "failure", "error":
		return port.TurnStatusFailed
	case "running", "in_progress", "active":
		return port.TurnStatusRunning
	case "pending", "queued":
		return port.TurnStatusPending
	case "":
		return port.TurnStatusPending
	default:
		return port.TurnStatus(strings.ToLower(raw))
	}
}

// ListSessions lists bridge sessions with cursor pagination.
func (d *Driver) ListSessions(ctx context.Context, req port.ListSessionsRequest) (port.SessionPage, error) {
	if err := d.stateError("ListSessions"); err != nil {
		return port.SessionPage{}, err
	}
	client := d.currentClient()
	page, err := client.ListSessions(ctx, claudebridge.ListSessionsRequest{
		Cursor:          req.Cursor,
		Limit:           req.Limit,
		IncludeArchived: req.IncludeArchived,
		WorkDir:         req.WorkDir,
	})
	if err != nil {
		return port.SessionPage{}, driverutil.OperationError(driverName, "ListSessions", core.KindNativeFailure, err)
	}
	sessions := make([]port.SessionSummary, 0, len(page.Sessions))
	for _, item := range page.Sessions {
		if item.Archived && !req.IncludeArchived {
			continue
		}
		if req.WorkDir != "" && item.WorkDir != req.WorkDir {
			continue
		}
		sessions = append(sessions, port.SessionSummary{
			ID:        item.ID,
			Title:     item.Title,
			WorkDir:   item.WorkDir,
			Model:     item.Model,
			UpdatedAt: parseTime(item.UpdatedAt),
			Archived:  item.Archived,
			Metadata:  item.Metadata,
		})
	}
	return port.SessionPage{Sessions: sessions, NextCursor: page.NextCursor}, nil
}

// RenameSession reports that the SDK bridge does not expose native rename.
func (d *Driver) RenameSession(ctx context.Context, sessionID, title string) error {
	if err := d.stateError("RenameSession"); err != nil {
		return err
	}
	return core.Unsupported(driverName, "RenameSession")
}

// SetSessionArchived reports that the SDK bridge does not expose archive.
func (d *Driver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	if err := d.stateError("SetSessionArchived"); err != nil {
		return err
	}
	return core.Unsupported(driverName, "SetSessionArchived")
}

// ReadHistory reads persisted bridge turns for a session.
func (d *Driver) ReadHistory(ctx context.Context, req port.HistoryRequest) (port.HistoryPage, error) {
	if err := d.stateError("ReadHistory"); err != nil {
		return port.HistoryPage{}, err
	}
	client := d.currentClient()
	page, err := client.ReadHistory(ctx, req.SessionID, req.Cursor, req.Limit)
	if err != nil {
		if claudebridge.IsSessionNotFound(err) {
			return port.HistoryPage{}, driverutil.NotFoundError(driverName, "ReadHistory", core.ErrSessionNotFound, err)
		}
		return port.HistoryPage{}, driverutil.OperationError(driverName, "ReadHistory", core.KindNativeFailure, err)
	}
	turns := make([]port.Turn, 0, len(page.Turns))
	for _, raw := range page.Turns {
		items := make([]port.WorkItem, 0, len(raw.Items))
		for _, rawItem := range raw.Items {
			items = append(items, port.WorkItem{
				ID:        rawItem.ID,
				Kind:      rawItem.Kind,
				Role:      rawItem.Role,
				Tool:      rawItem.Tool,
				Text:      rawItem.Text,
				Status:    rawItem.Status,
				Timestamp: parseTime(rawItem.Timestamp),
				Data:      rawItem.Data,
			})
		}
		sessionID := firstNonEmpty(raw.SessionID, req.SessionID)
		turns = append(turns, port.Turn{
			ID:          raw.ID,
			SessionID:   sessionID,
			Prompt:      raw.Prompt,
			Status:      historyStatus(raw.Status),
			StartedAt:   parseTime(raw.StartedAt),
			CompletedAt: parseTime(raw.CompletedAt),
			Items:       items,
			Error:       raw.Error,
		})
	}
	return port.HistoryPage{Turns: turns, NextCursor: page.NextCursor}, nil
}

// ListModels returns models exposed by the SDK bridge.
func (d *Driver) ListModels(ctx context.Context) ([]port.ModelInfo, error) {
	if err := d.stateError("ListModels"); err != nil {
		return nil, err
	}
	client := d.currentClient()
	records, err := client.ListModels(ctx)
	if err != nil {
		return nil, driverutil.OperationError(driverName, "ListModels", core.KindNativeFailure, err)
	}
	models := make([]port.ModelInfo, 0, len(records))
	for _, record := range records {
		models = append(models, port.ModelInfo{
			ID:            record.ID,
			Name:          record.Name,
			Provider:      record.Provider,
			Description:   record.Description,
			Default:       record.Default,
			Reasoning:     record.Reasoning,
			ContextWindow: record.ContextWindow,
			Metadata:      record.Metadata,
		})
	}
	return models, nil
}

// ListSkills reports explicit unsupported semantics because the bridge does
// not expose a skill catalog.
func (d *Driver) ListSkills(ctx context.Context) ([]port.SkillInfo, error) {
	if err := d.stateError("ListSkills"); err != nil {
		return nil, err
	}
	return nil, core.Unsupported(driverName, "ListSkills")
}

// ReadSettings reads settings for a scope through the bridge.
func (d *Driver) ReadSettings(ctx context.Context, scope port.SettingsScope) (port.Settings, error) {
	if err := d.stateError("ReadSettings"); err != nil {
		return port.Settings{}, err
	}
	client := d.currentClient()
	settings, err := client.ReadSettings(ctx, string(scope))
	if err != nil {
		return port.Settings{}, driverutil.OperationError(driverName, "ReadSettings", core.KindNativeFailure, err)
	}
	values := settings.Values
	if values == nil {
		values = map[string]any{}
	}
	return port.Settings{Scope: scope, Values: values}, nil
}

// UpdateSettings updates settings for a scope through the bridge.
func (d *Driver) UpdateSettings(ctx context.Context, scope port.SettingsScope, values map[string]any) (port.Settings, error) {
	if err := d.stateError("UpdateSettings"); err != nil {
		return port.Settings{}, err
	}
	client := d.currentClient()
	settings, err := client.UpdateSettings(ctx, string(scope), values)
	if err != nil {
		return port.Settings{}, driverutil.OperationError(driverName, "UpdateSettings", core.KindNativeFailure, err)
	}
	resultValues := settings.Values
	if resultValues == nil {
		resultValues = map[string]any{}
	}
	return port.Settings{Scope: scope, Values: resultValues}, nil
}
