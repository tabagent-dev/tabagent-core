package codex

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/codexrpc"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/port"
)

func isSessionNotFound(err error) bool {
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	if rpcErr.Code == -32001 {
		return true
	}
	return strings.Contains(strings.ToLower(rpcErr.Message), "not found")
}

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
	switch lowerDecision(strings.TrimSpace(raw)) {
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

// ListSessions lists Codex threads with cursor pagination.
func (d *Driver) ListSessions(ctx context.Context, req port.ListSessionsRequest) (port.SessionPage, error) {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "ListSessions", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return port.SessionPage{}, stateErr
	}
	page, err := client.ThreadList(ctx, req.Cursor, req.Limit, req.IncludeArchived, req.WorkDir)
	if err != nil {
		return port.SessionPage{}, driverutil.OperationError(driverName, "ListSessions", core.KindNativeFailure, err)
	}
	sessions := make([]port.SessionSummary, 0, len(page.Sessions))
	for _, record := range page.Sessions {
		if record.Archived && !req.IncludeArchived {
			continue
		}
		sessions = append(sessions, port.SessionSummary{
			ID:        record.ID,
			Title:     record.Title,
			WorkDir:   record.WorkDir,
			Model:     record.Model,
			CreatedAt: parseTime(record.CreatedAt),
			UpdatedAt: parseTime(record.UpdatedAt),
			Archived:  record.Archived,
			Metadata:  record.Metadata,
		})
	}
	return port.SessionPage{Sessions: sessions, NextCursor: page.NextCursor}, nil
}

// RenameSession sets a Codex thread name.
func (d *Driver) RenameSession(ctx context.Context, sessionID, title string) error {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "RenameSession", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return stateErr
	}
	if err := client.ThreadNameSet(ctx, sessionID, title); err != nil {
		if isSessionNotFound(err) {
			return driverutil.NotFoundError(driverName, "RenameSession", core.ErrSessionNotFound, err)
		}
		return driverutil.OperationError(driverName, "RenameSession", core.KindNativeFailure, err)
	}
	return nil
}

// SetSessionArchived archives or unarchives a Codex thread.
func (d *Driver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "SetSessionArchived", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return stateErr
	}
	if err := client.ThreadArchive(ctx, sessionID, archived); err != nil {
		if isSessionNotFound(err) {
			return driverutil.NotFoundError(driverName, "SetSessionArchived", core.ErrSessionNotFound, err)
		}
		return driverutil.OperationError(driverName, "SetSessionArchived", core.KindNativeFailure, err)
	}
	return nil
}

// ReadHistory reads persisted Codex turns, falling back to thread/read.
func (d *Driver) ReadHistory(ctx context.Context, req port.HistoryRequest) (port.HistoryPage, error) {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "ReadHistory", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return port.HistoryPage{}, stateErr
	}
	page, err := client.ThreadTurnsList(ctx, req.SessionID, req.Cursor, req.Limit)
	if err != nil {
		if !jsonrpc.IsMethodNotFound(err) {
			if isSessionNotFound(err) {
				return port.HistoryPage{}, driverutil.NotFoundError(driverName, "ReadHistory", core.ErrSessionNotFound, err)
			}
			return port.HistoryPage{}, driverutil.OperationError(driverName, "ReadHistory", core.KindNativeFailure, err)
		}
		fallback, fallbackErr := client.ThreadRead(ctx, req.SessionID)
		if fallbackErr != nil {
			return port.HistoryPage{}, driverutil.OperationError(driverName, "ReadHistory", core.KindNativeFailure, fallbackErr)
		}
		page = fallback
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
		sessionID := raw.SessionID
		if sessionID == "" {
			sessionID = req.SessionID
		}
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

// ListModels returns Codex models.
func (d *Driver) ListModels(ctx context.Context) ([]port.ModelInfo, error) {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "ListModels", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return nil, stateErr
	}
	records, err := client.ModelList(ctx)
	if err != nil {
		return nil, driverutil.OperationError(driverName, "ListModels", core.KindNativeFailure, err)
	}
	models := make([]port.ModelInfo, 0, len(records))
	for _, record := range records {
		models = append(models, modelInfoFromRecord(record))
	}
	return models, nil
}

func modelInfoFromRecord(record codexrpc.ModelRecord) port.ModelInfo {
	return port.ModelInfo{
		ID:            record.ID,
		Name:          record.Name,
		Provider:      record.Provider,
		Description:   record.Description,
		Default:       record.Default,
		Reasoning:     record.Reasoning,
		ContextWindow: record.ContextWindow,
		Metadata:      record.Metadata,
	}
}

// ListSkills returns Codex skills.
func (d *Driver) ListSkills(ctx context.Context) ([]port.SkillInfo, error) {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "ListSkills", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return nil, stateErr
	}
	records, err := client.SkillsList(ctx)
	if err != nil {
		return nil, driverutil.OperationError(driverName, "ListSkills", core.KindNativeFailure, err)
	}
	skills := make([]port.SkillInfo, 0, len(records))
	for _, record := range records {
		skills = append(skills, port.SkillInfo{
			ID:          record.ID,
			Name:        record.Name,
			Description: record.Description,
			Source:      record.Source,
			Enabled:     record.Enabled,
		})
	}
	return skills, nil
}

// ReadSettings reads Codex configuration values.
func (d *Driver) ReadSettings(ctx context.Context, scope port.SettingsScope) (port.Settings, error) {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "ReadSettings", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return port.Settings{}, stateErr
	}
	values, err := client.ConfigRead(ctx, string(scope))
	if err != nil {
		return port.Settings{}, driverutil.OperationError(driverName, "ReadSettings", core.KindNativeFailure, err)
	}
	if values == nil {
		values = map[string]any{}
	}
	return port.Settings{Scope: scope, Values: values}, nil
}

// UpdateSettings updates Codex thread settings.
func (d *Driver) UpdateSettings(ctx context.Context, scope port.SettingsScope, values map[string]any) (port.Settings, error) {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "UpdateSettings", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return port.Settings{}, stateErr
	}
	updated, err := client.ThreadSettingsUpdate(ctx, string(scope), values)
	if err != nil {
		return port.Settings{}, driverutil.OperationError(driverName, "UpdateSettings", core.KindNativeFailure, err)
	}
	if updated == nil {
		updated = map[string]any{}
	}
	return port.Settings{Scope: scope, Values: updated}, nil
}
