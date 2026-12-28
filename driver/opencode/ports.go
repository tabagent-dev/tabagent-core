package opencode

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/opencodehttp"
	"github.com/tabagent-dev/tabagent-core/port"
)

func wireTime(value float64) time.Time {
	if value <= 0 {
		return time.Time{}
	}
	if value > 100000000000 {
		return time.UnixMilli(int64(value)).UTC()
	}
	return time.Unix(int64(value), 0).UTC()
}

// ListSessions lists OpenCode sessions with cursor pagination.
func (d *Driver) ListSessions(ctx context.Context, req port.ListSessionsRequest) (port.SessionPage, error) {
	if err := d.stateError("ListSessions"); err != nil {
		return port.SessionPage{}, err
	}
	client := d.currentClient()
	page, err := client.ListSessions(ctx, opencodehttp.ListSessionsRequest{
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
			CreatedAt: parseTime(item.CreatedAt),
			UpdatedAt: parseTime(item.UpdatedAt),
			Archived:  item.Archived,
			Metadata:  item.Metadata,
		})
	}
	return port.SessionPage{Sessions: sessions, NextCursor: page.NextCursor}, nil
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

// RenameSession updates a session title.
func (d *Driver) RenameSession(ctx context.Context, sessionID, title string) error {
	if err := d.stateError("RenameSession"); err != nil {
		return err
	}
	client := d.currentClient()
	if _, err := client.PatchSession(ctx, sessionID, map[string]any{"title": title}); err != nil {
		if opencodehttp.IsNotFound(err) {
			return driverutil.NotFoundError(driverName, "RenameSession", core.ErrSessionNotFound, err)
		}
		return driverutil.OperationError(driverName, "RenameSession", core.KindNativeFailure, err)
	}
	return nil
}

// SetSessionArchived updates a session archived state.
func (d *Driver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	if err := d.stateError("SetSessionArchived"); err != nil {
		return err
	}
	client := d.currentClient()
	if _, err := client.PatchSession(ctx, sessionID, map[string]any{"archived": archived}); err != nil {
		if opencodehttp.IsNotFound(err) {
			return driverutil.NotFoundError(driverName, "SetSessionArchived", core.ErrSessionNotFound, err)
		}
		return driverutil.OperationError(driverName, "SetSessionArchived", core.KindNativeFailure, err)
	}
	return nil
}

func messageWorkItems(message opencodehttp.Message, timestamp time.Time) []port.WorkItem {
	if message.Type == "user" {
		return []port.WorkItem{{
			ID:        message.ID,
			Kind:      "message",
			Role:      "user",
			Text:      message.Text,
			Status:    "completed",
			Timestamp: timestamp,
		}}
	}
	items := make([]port.WorkItem, 0, len(message.Content))
	for _, block := range message.Content {
		item := port.WorkItem{
			ID:        message.ID,
			Kind:      block.Type,
			Role:      "assistant",
			Text:      block.Text,
			Timestamp: timestamp,
		}
		switch block.Type {
		case "reasoning":
			item.Status = "completed"
		case "tool":
			item.ID = block.ID
			item.Kind = "tool"
			item.Tool = block.Name
			if block.State != nil {
				item.Status = block.State.Status
				item.Text = toolContentText(block.State.Content)
				if block.State.Error != nil {
					item.Text = block.State.Error.Message
				}
				if len(block.State.Input) > 0 {
					var input map[string]any
					if err := json.Unmarshal(block.State.Input, &input); err == nil {
						item.Data = input
					}
				}
			}
		default:
			item.Status = "completed"
		}
		items = append(items, item)
	}
	return items
}

func applyAssistantMessage(turn *port.Turn, message opencodehttp.Message) {
	if turn == nil {
		return
	}
	updated := wireTime(message.Time.Completed)
	if updated.IsZero() {
		updated = wireTime(message.Time.Created)
	}
	if !updated.IsZero() {
		turn.CompletedAt = updated
	}
	turn.Items = append(turn.Items, messageWorkItems(message, updated)...)
	if message.Tokens != nil {
		total := message.Tokens.Input + message.Tokens.Output
		turn.Usage = &core.TurnUsage{
			InputTokens:       message.Tokens.Input,
			OutputTokens:      message.Tokens.Output,
			CachedInputTokens: message.Tokens.Cache.Read,
			ReasoningTokens:   message.Tokens.Reasoning,
			TotalTokens:       total,
		}
	}
	switch {
	case message.Error != nil:
		turn.Status = port.TurnStatusFailed
		turn.Error = message.Error.Message
	case message.Finish == "error":
		turn.Status = port.TurnStatusFailed
	default:
		if turn.Status == "" || turn.Status == port.TurnStatusPending || turn.Status == port.TurnStatusRunning {
			if message.Finish == "stop" || message.Finish == "" {
				turn.Status = port.TurnStatusCompleted
			} else {
				turn.Status = port.TurnStatusRunning
			}
		}
	}
}

func applyIdleMessage(turn *port.Turn, message opencodehttp.Message) {
	if turn == nil {
		return
	}
	completed := wireTime(message.Time.Created)
	if !completed.IsZero() {
		turn.CompletedAt = completed
	}
	switch strings.ToLower(message.Outcome) {
	case "failed":
		turn.Status = port.TurnStatusFailed
	case "interrupted":
		turn.Status = port.TurnStatusCancelled
	default:
		turn.Status = port.TurnStatusCompleted
	}
}

func messagesToTurns(messages []opencodehttp.Message, fallbackSessionID string) []port.Turn {
	turns := make([]port.Turn, 0)
	var current *port.Turn
	ensureTurn := func(message opencodehttp.Message) *port.Turn {
		if current != nil {
			return current
		}
		started := wireTime(message.Time.Created)
		turns = append(turns, port.Turn{
			ID:        message.ID,
			SessionID: fallbackSessionID,
			Status:    port.TurnStatusPending,
			StartedAt: started,
		})
		current = &turns[len(turns)-1]
		return current
	}
	for _, message := range messages {
		switch message.Type {
		case "user":
			started := wireTime(message.Time.Created)
			turns = append(turns, port.Turn{
				ID:        message.ID,
				SessionID: fallbackSessionID,
				Prompt:    message.Text,
				Status:    port.TurnStatusRunning,
				StartedAt: started,
				Items:     messageWorkItems(message, started),
			})
			current = &turns[len(turns)-1]
		case "assistant":
			applyAssistantMessage(ensureTurn(message), message)
		case "idle":
			applyIdleMessage(ensureTurn(message), message)
			current = nil
		}
	}
	return turns
}

// ReadHistory reads persisted OpenCode session messages as turns.
func (d *Driver) ReadHistory(ctx context.Context, req port.HistoryRequest) (port.HistoryPage, error) {
	if err := d.stateError("ReadHistory"); err != nil {
		return port.HistoryPage{}, err
	}
	client := d.currentClient()
	page, err := client.ReadMessages(ctx, req.SessionID, req.Cursor, req.Limit)
	if err != nil {
		if opencodehttp.IsNotFound(err) {
			return port.HistoryPage{}, driverutil.NotFoundError(driverName, "ReadHistory", core.ErrSessionNotFound, err)
		}
		return port.HistoryPage{}, driverutil.OperationError(driverName, "ReadHistory", core.KindNativeFailure, err)
	}
	return port.HistoryPage{
		Turns:      messagesToTurns(page.Messages, req.SessionID),
		NextCursor: page.NextCursor,
	}, nil
}

// ListModels returns models merged with provider metadata.
func (d *Driver) ListModels(ctx context.Context) ([]port.ModelInfo, error) {
	if err := d.stateError("ListModels"); err != nil {
		return nil, err
	}
	client := d.currentClient()
	models, err := client.ListModels(ctx)
	if err != nil {
		return nil, driverutil.OperationError(driverName, "ListModels", core.KindNativeFailure, err)
	}
	providers, err := client.ListProviders(ctx)
	if err != nil {
		return nil, driverutil.OperationError(driverName, "ListModels", core.KindNativeFailure, err)
	}
	providerNames := make(map[string]string, len(providers))
	for _, provider := range providers {
		providerNames[provider.ID] = provider.Name
	}
	result := make([]port.ModelInfo, 0, len(models))
	for _, model := range models {
		provider := providerNames[model.ProviderID]
		if provider == "" {
			provider = model.ProviderID
		}
		id := model.ID
		if model.ProviderID != "" && !strings.Contains(id, "/") {
			id = model.ProviderID + "/" + id
		}
		reasoning := len(model.Capabilities.Reasoning) > 0 &&
			string(model.Capabilities.Reasoning) != "null" &&
			string(model.Capabilities.Reasoning) != "false"
		metadata := map[string]string{}
		if model.ProviderID != "" {
			metadata["providerID"] = model.ProviderID
		}
		if model.ModelID != "" {
			metadata["modelID"] = model.ModelID
		}
		result = append(result, port.ModelInfo{
			ID:            id,
			Name:          model.Name,
			Provider:      provider,
			Description:   model.Family,
			Default:       false,
			Reasoning:     reasoning,
			ContextWindow: model.Limit.Context,
			Metadata:      metadata,
		})
	}
	return result, nil
}

// ListSkills returns available skills.
func (d *Driver) ListSkills(ctx context.Context) ([]port.SkillInfo, error) {
	if err := d.stateError("ListSkills"); err != nil {
		return nil, err
	}
	client := d.currentClient()
	skills, err := client.ListSkills(ctx)
	if err != nil {
		return nil, driverutil.OperationError(driverName, "ListSkills", core.KindNativeFailure, err)
	}
	result := make([]port.SkillInfo, 0, len(skills))
	for _, skill := range skills {
		result = append(result, port.SkillInfo{
			ID:          skill.ID,
			Name:        skill.Name,
			Description: skill.Description,
			Source:      skill.Source,
			Enabled:     skill.Enabled,
		})
	}
	return result, nil
}

func (d *Driver) settingsValues(scope port.SettingsScope) map[string]any {
	values := map[string]any{
		"protocol": "http-v2",
		"driver":   driverName,
	}
	for key, value := range d.settings["global"] {
		values[key] = value
	}
	if scope != port.SettingsScopeGlobal {
		for key, value := range d.settings[string(scope)] {
			values[key] = value
		}
	}
	return values
}

// ReadSettings returns the stored runtime configuration snapshot.
func (d *Driver) ReadSettings(ctx context.Context, scope port.SettingsScope) (port.Settings, error) {
	if err := d.stateError("ReadSettings"); err != nil {
		return port.Settings{}, err
	}
	d.mu.Lock()
	values := d.settingsValues(scope)
	d.mu.Unlock()
	return port.Settings{Scope: scope, Values: values}, nil
}

// UpdateSettings stores runtime configuration values for a scope.
func (d *Driver) UpdateSettings(ctx context.Context, scope port.SettingsScope, values map[string]any) (port.Settings, error) {
	if err := d.stateError("UpdateSettings"); err != nil {
		return port.Settings{}, err
	}
	d.mu.Lock()
	scopeKey := string(scope)
	if scopeKey == "" {
		scopeKey = string(port.SettingsScopeGlobal)
	}
	if d.settings[scopeKey] == nil {
		d.settings[scopeKey] = make(map[string]any)
	}
	for key, value := range values {
		d.settings[scopeKey][key] = value
	}
	resultValues := d.settingsValues(scope)
	d.mu.Unlock()
	return port.Settings{Scope: scope, Values: resultValues}, nil
}
