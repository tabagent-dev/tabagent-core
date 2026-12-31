package acpdriver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/port"
)

var optionKeys = []string{"model", "effort", "fast", "context"}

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
		return port.SessionPage{}, d.acpError("ListSessions", err)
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

// RenameSession reports that this ACP runtime does not expose native rename.
func (d *Driver) RenameSession(ctx context.Context, sessionID, title string) error {
	if err := d.stateError("RenameSession"); err != nil {
		return err
	}
	return core.Unsupported(d.cfg.Name, "RenameSession")
}

// SetSessionArchived reports that this ACP runtime does not expose archive.
func (d *Driver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	if err := d.stateError("SetSessionArchived"); err != nil {
		return err
	}
	return core.Unsupported(d.cfg.Name, "SetSessionArchived")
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
			return port.HistoryPage{}, driverutil.NotFoundError(d.cfg.Name, "ReadHistory", core.ErrSessionNotFound, err)
		}
		return port.HistoryPage{}, d.acpError("ReadHistory", err)
	}
	sessionWorkDir := d.cachedSessionWorkDir(req.SessionID)
	if sessionWorkDir == "" {
		sessionWorkDir = findSessionWorkDir(ctx, client, req.SessionID)
	}
	loaded, updates, loadErr := d.loadSessionReplay(ctx, client, req.SessionID, sessionWorkDir)
	if loadErr != nil {
		if acp.IsSessionNotFound(loadErr) {
			return port.HistoryPage{}, driverutil.NotFoundError(d.cfg.Name, "ReadHistory", core.ErrSessionNotFound, loadErr)
		}
		return port.HistoryPage{}, d.acpError("ReadHistory", loadErr)
	}
	d.seedSessionConfig(req.SessionID, loaded.ConfigOptions)
	d.markModelSync(req.SessionID)
	if len(loaded.Turns) > 0 {
		return mapHistoryPage(acp.HistoryPage{Turns: loaded.Turns}, req.SessionID), nil
	}
	return port.HistoryPage{Turns: turnsFromReplayUpdates(updates, req.SessionID)}, nil
}

func findSessionWorkDir(ctx context.Context, client *acp.Client, sessionID string) string {
	const maxPages = 20
	seenCursors := make(map[string]bool)
	cursor := ""
	for page := 0; page < maxPages; page++ {
		listed, err := client.ListSessions(ctx, cursor, 100)
		if err != nil {
			return ""
		}
		for _, item := range listed.Sessions {
			if item.SessionID == sessionID {
				return item.Cwd
			}
		}
		if listed.NextCursor == "" || seenCursors[listed.NextCursor] {
			return ""
		}
		seenCursors[listed.NextCursor] = true
		cursor = listed.NextCursor
	}
	return ""
}

func (d *Driver) cachedSessionWorkDir(sessionID string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessions[sessionID].WorkDir
}

func (d *Driver) loadSessionReplay(ctx context.Context, client *acp.Client, sessionID, workDir string) (acp.SessionResult, []acp.Update, error) {
	updatesCh := make(chan acp.Update, 1024)
	d.mu.Lock()
	d.replayUpdate = func(update acp.Update) {
		select {
		case updatesCh <- update:
		default:
		}
	}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.replayUpdate = nil
		d.mu.Unlock()
	}()
	loaded, loadErr := client.LoadSession(ctx, sessionID, workDir)
	if loadErr != nil {
		return acp.SessionResult{}, nil, loadErr
	}
	if len(loaded.Turns) > 0 {
		return loaded, nil, nil
	}
	var updates []acp.Update
	quiet := time.NewTimer(300 * time.Millisecond)
	defer quiet.Stop()
	deadline := time.NewTimer(d.replayDrainTimeout())
	defer deadline.Stop()
	for {
		select {
		case update := <-updatesCh:
			if d.cfg.ReplayUpdateFilter != nil && d.cfg.ReplayUpdateFilter(update) {
				continue
			}
			updates = append(updates, update)
			if !quiet.Stop() {
				select {
				case <-quiet.C:
				default:
				}
			}
			quiet.Reset(300 * time.Millisecond)
		case <-quiet.C:
			return loaded, updates, nil
		case <-deadline.C:
			return loaded, updates, nil
		case <-ctx.Done():
			return loaded, updates, nil
		}
	}
}

func turnsFromReplayUpdates(updates []acp.Update, sessionID string) []port.Turn {
	turns := make([]port.Turn, 0)
	var current *port.Turn
	assistantSeen := false
	now := time.Now().UTC()
	startTurn := func() *port.Turn {
		turns = append(turns, port.Turn{
			ID:        fmt.Sprintf("turn-%d", len(turns)+1),
			SessionID: sessionID,
			Status:    port.TurnStatusCompleted,
			StartedAt: now,
		})
		current = &turns[len(turns)-1]
		assistantSeen = false
		return current
	}
	ensureTurn := func() *port.Turn {
		if current == nil {
			return startTurn()
		}
		return current
	}
	for _, update := range updates {
		kind := strings.ToLower(strings.TrimSpace(update.Kind))
		switch kind {
		case "user_message_chunk":
			if current == nil || assistantSeen {
				startTurn()
			}
			current.Prompt += update.Text
			current.Items = append(current.Items, port.WorkItem{
				Kind: "message", Role: "user", Text: update.Text, Status: "completed", Timestamp: now,
			})
		case "agent_message_chunk":
			target := ensureTurn()
			assistantSeen = true
			target.Items = append(target.Items, port.WorkItem{
				Kind: "message", Role: "assistant", Text: update.Text, Status: "completed", Timestamp: now,
			})
		case "agent_thought_chunk":
			target := ensureTurn()
			assistantSeen = true
			target.Items = append(target.Items, port.WorkItem{
				Kind: "reasoning", Role: "assistant", Text: update.Text, Status: "completed", Timestamp: now,
			})
		case "tool_call", "tool_call_delta_chunk", "tool_call_update":
			target := ensureTurn()
			assistantSeen = true
			target.Items = append(target.Items, port.WorkItem{
				ID: update.ToolCallID, Kind: "tool", Tool: firstNonEmpty(update.ToolName, "tool"),
				Text: update.Text, Status: update.Status, Timestamp: now,
			})
		}
	}
	for i := range turns {
		turns[i].CompletedAt = now
	}
	return turns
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
		metadata := make(map[string]string, len(record.Metadata)+1)
		for key, value := range record.Metadata {
			metadata[key] = value
		}
		if _, ok := metadata["parameters"]; !ok {
			metadata["parameters"] = "model,effort,fast,context"
		}
		models = append(models, port.ModelInfo{
			ID:            record.ID,
			Name:          record.Name,
			Provider:      record.Provider,
			Description:   record.Description,
			Default:       record.Default,
			Reasoning:     record.Reasoning,
			ContextWindow: record.ContextWindow,
			Metadata:      metadata,
		})
	}
	return models, nil
}

// ListSkills reports explicit unsupported semantics for runtimes without a
// skill catalog surface.
func (d *Driver) ListSkills(ctx context.Context) ([]port.SkillInfo, error) {
	if err := d.stateError("ListSkills"); err != nil {
		return nil, err
	}
	return nil, core.Unsupported(d.cfg.Name, "ListSkills")
}

func (d *Driver) settingsValues(scope port.SettingsScope) map[string]any {
	values := map[string]any{
		"protocol": "acp",
		"driver":   d.cfg.Name,
	}
	if d.currentModel != "" {
		values["model"] = d.currentModel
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

// UpdateSettings stores runtime configuration and parameterized model options
// for subsequent session and prompt calls.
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
	if model, ok := d.settings[scopeKey]["model"].(string); ok && model != "" {
		d.currentModel = model
	}
	resultValues := d.settingsValues(scope)
	d.mu.Unlock()
	return port.Settings{Scope: scope, Values: resultValues}, nil
}
