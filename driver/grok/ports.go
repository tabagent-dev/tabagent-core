package grok

import (
	"context"
	"strings"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/port"
)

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

func turnUsageFromACP(usage *acp.TokenUsage) *core.TurnUsage {
	if usage == nil {
		return nil
	}
	return &core.TurnUsage{
		InputTokens:  usage.InputTokens,
		OutputTokens: usage.OutputTokens,
		TotalTokens:  usage.InputTokens + usage.OutputTokens,
	}
}

func mapHistoryPage(page acp.HistoryPage, fallbackSessionID string) port.HistoryPage {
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
				Timestamp: acp.ParseTimestamp(rawItem.Timestamp),
				Data:      rawItem.Data,
			})
		}
		sessionID := raw.SessionID
		if sessionID == "" {
			sessionID = fallbackSessionID
		}
		turns = append(turns, port.Turn{
			ID:          raw.ID,
			SessionID:   sessionID,
			Prompt:      raw.Prompt,
			Status:      historyStatus(raw.Status),
			StartedAt:   acp.ParseTimestamp(raw.StartedAt),
			CompletedAt: acp.ParseTimestamp(raw.CompletedAt),
			Items:       items,
			Usage:       turnUsageFromACP(raw.Usage),
			Error:       raw.Error,
		})
	}
	return port.HistoryPage{Turns: turns, NextCursor: page.NextCursor}
}

// ListSessions lists ACP sessions with cursor pagination.
func (d *Driver) ListSessions(ctx context.Context, req port.ListSessionsRequest) (port.SessionPage, error) {
	if err := d.stateError("ListSessions"); err != nil {
		return port.SessionPage{}, err
	}
	client := d.currentClient()
	result, err := client.ListSessions(ctx, req.Cursor, req.Limit)
	if err != nil {
		return port.SessionPage{}, driverutil.OperationError(driverName, "ListSessions", core.KindNativeFailure, err)
	}
	sessions := make([]port.SessionSummary, 0, len(result.Sessions))
	for _, item := range result.Sessions {
		if item.Archived && !req.IncludeArchived {
			continue
		}
		if req.WorkDir != "" && item.Cwd != req.WorkDir {
			continue
		}
		sessions = append(sessions, port.SessionSummary{
			ID:        item.SessionID,
			Title:     item.Title,
			WorkDir:   item.Cwd,
			UpdatedAt: acp.ParseTimestamp(item.UpdatedAt),
			Archived:  item.Archived,
			Metadata:  item.Metadata,
		})
	}
	return port.SessionPage{Sessions: sessions, NextCursor: result.NextCursor}, nil
}

// RenameSession reports that Grok ACP does not expose native rename.
func (d *Driver) RenameSession(ctx context.Context, sessionID, title string) error {
	if err := d.stateError("RenameSession"); err != nil {
		return err
	}
	return core.Unsupported(driverName, "RenameSession")
}

// SetSessionArchived reports that Grok ACP does not expose native archive.
func (d *Driver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	if err := d.stateError("SetSessionArchived"); err != nil {
		return err
	}
	return core.Unsupported(driverName, "SetSessionArchived")
}

// ReadHistory reads persisted ACP session updates with session/load fallback.
func (d *Driver) ReadHistory(ctx context.Context, req port.HistoryRequest) (port.HistoryPage, error) {
	if err := d.stateError("ReadHistory"); err != nil {
		return port.HistoryPage{}, err
	}
	client := d.currentClient()
	page, err := client.SessionUpdates(ctx, req.SessionID, req.Cursor, req.Limit)
	if err == nil {
		return mapHistoryPage(page, req.SessionID), nil
	}
	if !jsonrpc.IsMethodNotFound(err) {
		if acp.IsSessionNotFound(err) {
			return port.HistoryPage{}, driverutil.NotFoundError(driverName, "ReadHistory", core.ErrSessionNotFound, err)
		}
		return port.HistoryPage{}, driverutil.OperationError(driverName, "ReadHistory", core.KindNativeFailure, err)
	}
	loaded, loadErr := client.LoadSession(ctx, req.SessionID, "")
	if loadErr != nil {
		if acp.IsSessionNotFound(loadErr) {
			return port.HistoryPage{}, driverutil.NotFoundError(driverName, "ReadHistory", core.ErrSessionNotFound, loadErr)
		}
		return port.HistoryPage{}, driverutil.OperationError(driverName, "ReadHistory", core.KindNativeFailure, loadErr)
	}
	return mapHistoryPage(acp.HistoryPage{Turns: loaded.Turns}, req.SessionID), nil
}

// ListModels returns models discovered during the initialize/session handshake.
func (d *Driver) ListModels(ctx context.Context) ([]port.ModelInfo, error) {
	if err := d.stateError("ListModels"); err != nil {
		return nil, err
	}
	d.mu.Lock()
	records := append([]acp.ModelDescriptor(nil), d.models...)
	d.mu.Unlock()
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

// ListSkills queries runtime skills through the ACP extension namespace.
func (d *Driver) ListSkills(ctx context.Context) ([]port.SkillInfo, error) {
	if err := d.stateError("ListSkills"); err != nil {
		return nil, err
	}
	client := d.currentClient()
	records, err := client.ListSkills(ctx)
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

func (d *Driver) settingsValues(scope port.SettingsScope) map[string]any {
	values := map[string]any{
		"protocol": "acp",
		"driver":   driverName,
	}
	if d.currentModel != "" {
		values["model"] = d.currentModel
	}
	for key, value := range d.settings[string(scope)] {
		values[key] = value
	}
	return values
}

// ReadSettings returns the cached runtime configuration snapshot.
func (d *Driver) ReadSettings(ctx context.Context, scope port.SettingsScope) (port.Settings, error) {
	if err := d.stateError("ReadSettings"); err != nil {
		return port.Settings{}, err
	}
	d.mu.Lock()
	values := d.settingsValues(scope)
	d.mu.Unlock()
	return port.Settings{Scope: scope, Values: values}, nil
}

// UpdateSettings applies runtime config/model updates.
func (d *Driver) UpdateSettings(ctx context.Context, scope port.SettingsScope, values map[string]any) (port.Settings, error) {
	if err := d.stateError("UpdateSettings"); err != nil {
		return port.Settings{}, err
	}
	client := d.currentClient()
	updated, err := client.UpdateConfig(ctx, string(scope), values)
	if err != nil {
		return port.Settings{}, driverutil.OperationError(driverName, "UpdateSettings", core.KindNativeFailure, err)
	}
	d.mu.Lock()
	scopeKey := string(scope)
	if d.settings[scopeKey] == nil {
		d.settings[scopeKey] = make(map[string]any)
	}
	for key, value := range values {
		d.settings[scopeKey][key] = value
	}
	for key, value := range updated {
		d.settings[scopeKey][key] = value
	}
	if model, ok := d.settings[scopeKey]["model"].(string); ok && model != "" {
		d.currentModel = model
	}
	resultValues := d.settingsValues(scope)
	d.mu.Unlock()
	return port.Settings{Scope: scope, Values: resultValues}, nil
}
