package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/pirpc"
	"github.com/tabagent-dev/tabagent-core/port"
)

func messageTime(ms float64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	if ms > 100000000000 {
		return time.UnixMilli(int64(ms)).UTC()
	}
	return time.Unix(int64(ms), 0).UTC()
}

func sessionAgentDir() string {
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".pi", "agent")
}

func (d *Driver) resolveSessionPath(sessionID string) (string, error) {
	if sessionID == "" {
		return "", errors.New("empty session id")
	}
	d.mu.Lock()
	path := d.sessionPaths[sessionID]
	d.mu.Unlock()
	if path != "" {
		return path, nil
	}
	root := sessionAgentDir()
	if root == "" {
		return "", fmt.Errorf("session not found: %s", sessionID)
	}
	sessionsRoot := filepath.Join(root, "sessions")
	found := ""
	_ = filepath.WalkDir(sessionsRoot, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry == nil || entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		base := strings.TrimSuffix(name, ".jsonl")
		suffix := base
		if idx := strings.LastIndex(base, "_"); idx >= 0 {
			suffix = base[idx+1:]
		}
		if suffix == sessionID || strings.HasPrefix(suffix, sessionID) || strings.HasSuffix(base, sessionID) {
			found = current
			return filepath.SkipAll
		}
		return nil
	})
	if found == "" {
		return "", fmt.Errorf("session not found: %s", sessionID)
	}
	d.mu.Lock()
	d.sessionPaths[sessionID] = found
	d.mu.Unlock()
	return found, nil
}

// ListSessions lists tracked Pi sessions with cursor pagination.
func (d *Driver) ListSessions(ctx context.Context, req port.ListSessionsRequest) (port.SessionPage, error) {
	if err := d.stateError("ListSessions"); err != nil {
		return port.SessionPage{}, err
	}
	d.mu.Lock()
	all := make([]port.SessionSummary, 0, len(d.sessionOrder))
	for _, id := range d.sessionOrder {
		session, ok := d.sessions[id]
		if !ok {
			continue
		}
		if req.WorkDir != "" && session.WorkDir != req.WorkDir {
			continue
		}
		metadata := make(map[string]string, len(session.Metadata))
		for key, value := range session.Metadata {
			metadata[key] = value
		}
		all = append(all, port.SessionSummary{
			ID:       session.ID,
			Title:    session.Metadata["title"],
			WorkDir:  session.WorkDir,
			Model:    session.Model,
			Metadata: metadata,
		})
	}
	d.mu.Unlock()
	start := 0
	if req.Cursor != "" {
		if parsed, err := strconv.Atoi(req.Cursor); err == nil && parsed >= 0 {
			start = parsed
		}
	}
	if start > len(all) {
		start = len(all)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	end := start + limit
	if end > len(all) {
		end = len(all)
	}
	next := ""
	if end < len(all) {
		next = strconv.Itoa(end)
	}
	return port.SessionPage{Sessions: all[start:end], NextCursor: next}, nil
}

// RenameSession sets the Pi session display name.
func (d *Driver) RenameSession(ctx context.Context, sessionID, title string) error {
	if err := d.stateError("RenameSession"); err != nil {
		return err
	}
	if _, err := d.resolveSessionPath(sessionID); err != nil {
		return driverutil.NotFoundError(driverName, "RenameSession", core.ErrSessionNotFound, err)
	}
	if err := d.ensureActiveSession(ctx, sessionID); err != nil {
		return driverutil.OperationError(driverName, "RenameSession", core.KindNativeFailure, err)
	}
	if err := d.currentClient().SetSessionName(ctx, title); err != nil {
		return driverutil.OperationError(driverName, "RenameSession", core.KindNativeFailure, err)
	}
	d.mu.Lock()
	if session, ok := d.sessions[sessionID]; ok {
		if session.Metadata == nil {
			session.Metadata = map[string]string{}
		}
		session.Metadata["title"] = title
		d.sessions[sessionID] = session
	}
	d.mu.Unlock()
	return nil
}

// SetSessionArchived reports that Pi has no native session archive surface.
func (d *Driver) SetSessionArchived(ctx context.Context, sessionID string, archived bool) error {
	if err := d.stateError("SetSessionArchived"); err != nil {
		return err
	}
	return core.Unsupported(driverName, "SetSessionArchived")
}

func assistantItems(raw json.RawMessage, timestamp time.Time) []port.WorkItem {
	if len(raw) == 0 {
		return nil
	}
	var blocks []struct {
		Type      string         `json:"type"`
		Text      string         `json:"text"`
		Thinking  string         `json:"thinking"`
		ID        string         `json:"id"`
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		text := extractRawContentText(raw)
		if text == "" {
			return nil
		}
		return []port.WorkItem{{Kind: "message", Role: "assistant", Text: text, Status: "completed", Timestamp: timestamp}}
	}
	items := make([]port.WorkItem, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case "text":
			items = append(items, port.WorkItem{Kind: "message", Role: "assistant", Text: block.Text, Status: "completed", Timestamp: timestamp})
		case "thinking":
			items = append(items, port.WorkItem{Kind: "reasoning", Role: "assistant", Text: block.Thinking, Status: "completed", Timestamp: timestamp})
		case "toolCall":
			items = append(items, port.WorkItem{
				ID:        block.ID,
				Kind:      "tool",
				Role:      "assistant",
				Tool:      block.Name,
				Status:    "called",
				Timestamp: timestamp,
				Data:      block.Arguments,
			})
		}
	}
	return items
}

func assistantStatus(message pirpc.AgentMessage) (port.TurnStatus, string) {
	switch strings.ToLower(strings.TrimSpace(message.StopReason)) {
	case "error":
		return port.TurnStatusFailed, firstNonEmpty(message.ErrorMessage, "assistant message failed")
	case "aborted":
		return port.TurnStatusCancelled, ""
	case "tooluse":
		return port.TurnStatusRunning, ""
	default:
		return port.TurnStatusCompleted, ""
	}
}

func messagesToTurns(messages []pirpc.AgentMessage, sessionID string, protectActive ...bool) []port.Turn {
	protect := len(protectActive) > 0 && protectActive[0]
	turns := make([]port.Turn, 0)
	var current *port.Turn
	ensureTurn := func(message pirpc.AgentMessage) *port.Turn {
		if current != nil {
			return current
		}
		started := messageTime(message.Timestamp)
		turns = append(turns, port.Turn{
			ID:        fmt.Sprintf("turn-%d", len(turns)+1),
			SessionID: sessionID,
			Status:    port.TurnStatusRunning,
			StartedAt: started,
		})
		current = &turns[len(turns)-1]
		return current
	}
	for _, message := range messages {
		role := strings.ToLower(message.Role)
		timestamp := messageTime(message.Timestamp)
		switch role {
		case "system":
			continue
		case "user":
			text := extractRawContentText(message.Content)
			turns = append(turns, port.Turn{
				ID:        fmt.Sprintf("turn-%d", len(turns)+1),
				SessionID: sessionID,
				Prompt:    text,
				Status:    port.TurnStatusRunning,
				StartedAt: timestamp,
				Items: []port.WorkItem{{
					Kind:      "message",
					Role:      "user",
					Text:      text,
					Status:    "completed",
					Timestamp: timestamp,
				}},
			})
			current = &turns[len(turns)-1]
		case "assistant":
			turn := ensureTurn(message)
			turn.Items = append(turn.Items, assistantItems(message.Content, timestamp)...)
			status, errMsg := assistantStatus(message)
			turn.Status = status
			turn.Error = errMsg
			if status == port.TurnStatusRunning {
				turn.CompletedAt = time.Time{}
			} else {
				turn.CompletedAt = timestamp
			}
		case "toolresult":
			turn := ensureTurn(message)
			text := extractRawContentText(message.Content)
			status := "completed"
			if message.IsError {
				status = "failed"
			}
			turn.Items = append(turn.Items, port.WorkItem{
				Kind:      "tool",
				Role:      "tool",
				Tool:      message.ToolName,
				ID:        message.ToolCallID,
				Text:      text,
				Status:    status,
				Timestamp: timestamp,
			})
		}
	}
	last := len(turns) - 1
	for i := range turns {
		if protect && i == last {
			turns[i].Status = port.TurnStatusRunning
			turns[i].Error = ""
			turns[i].CompletedAt = time.Time{}
			continue
		}
		if turns[i].Status == port.TurnStatusRunning {
			turns[i].Status = port.TurnStatusCompleted
		}
	}
	return turns
}

// ReadHistory reads current-session Pi messages as turns.
func (d *Driver) ReadHistory(ctx context.Context, req port.HistoryRequest) (port.HistoryPage, error) {
	if err := d.stateError("ReadHistory"); err != nil {
		return port.HistoryPage{}, err
	}
	d.mu.Lock()
	_, exists := d.sessions[req.SessionID]
	activeID := d.activeSessionID
	d.mu.Unlock()
	if !exists {
		return port.HistoryPage{}, driverutil.NotFoundError(driverName, "ReadHistory", core.ErrSessionNotFound, nil)
	}
	if activeID != req.SessionID {
		if err := d.ensureActiveSession(ctx, req.SessionID); err != nil {
			return port.HistoryPage{}, driverutil.NotFoundError(driverName, "ReadHistory", core.ErrSessionNotFound, err)
		}
	}
	client := d.currentClient()
	messages, err := client.GetMessages(ctx)
	if err != nil {
		return port.HistoryPage{}, driverutil.OperationError(driverName, "ReadHistory", core.KindNativeFailure, err)
	}
	d.mu.Lock()
	activeTurn := d.bySession[req.SessionID]
	d.mu.Unlock()
	turns := messagesToTurns(messages, req.SessionID, activeTurn != nil)
	if req.Limit > 0 && len(turns) > req.Limit {
		turns = turns[:req.Limit]
	}
	return port.HistoryPage{Turns: turns}, nil
}

// ListModels returns models advertised by the Pi runtime.
func (d *Driver) ListModels(ctx context.Context) ([]port.ModelInfo, error) {
	if err := d.stateError("ListModels"); err != nil {
		return nil, err
	}
	d.mu.Lock()
	records := append([]pirpc.ModelInfo(nil), d.models...)
	d.mu.Unlock()
	if len(records) == 0 {
		var err error
		records, err = d.currentClient().GetAvailableModels(ctx)
		if err != nil {
			return nil, driverutil.OperationError(driverName, "ListModels", core.KindNativeFailure, err)
		}
		d.mu.Lock()
		d.models = append([]pirpc.ModelInfo(nil), records...)
		d.mu.Unlock()
	}
	models := make([]port.ModelInfo, 0, len(records))
	for _, record := range records {
		id := record.ID
		if record.Provider != "" && id != "" && !strings.Contains(id, "/") {
			id = record.Provider + "/" + id
		}
		metadata := map[string]string{}
		if record.Provider != "" {
			metadata["providerID"] = record.Provider
		}
		if record.ID != "" {
			metadata["modelID"] = record.ID
		}
		models = append(models, port.ModelInfo{
			ID:            id,
			Name:          record.Name,
			Provider:      record.Provider,
			Description:   record.API,
			Default:       false,
			Reasoning:     record.Reasoning,
			ContextWindow: record.ContextWindow,
			Metadata:      metadata,
		})
	}
	return models, nil
}

// ListSkills returns skill-backed Pi commands.
func (d *Driver) ListSkills(ctx context.Context) ([]port.SkillInfo, error) {
	if err := d.stateError("ListSkills"); err != nil {
		return nil, err
	}
	commands, err := d.currentClient().GetCommands(ctx)
	if err != nil {
		return nil, driverutil.OperationError(driverName, "ListSkills", core.KindNativeFailure, err)
	}
	skills := make([]port.SkillInfo, 0)
	for _, command := range commands {
		if strings.ToLower(command.Source) != "skill" {
			continue
		}
		skills = append(skills, port.SkillInfo{
			ID:          command.Name,
			Name:        command.Name,
			Description: command.Description,
			Source:      command.Source,
			Enabled:     true,
		})
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].ID < skills[j].ID })
	return skills, nil
}

func (d *Driver) settingsValues(scope port.SettingsScope, state pirpc.SessionState) map[string]any {
	values := map[string]any{
		"protocol": "pi-rpc",
		"driver":   driverName,
	}
	if state.Model != nil {
		values["model"] = modelDisplay(state.Model.Provider, state.Model.ID)
		values["provider"] = state.Model.Provider
	}
	if state.ThinkingLevel != "" {
		values["thinkingLevel"] = state.ThinkingLevel
	}
	for key, value := range d.settings["global"] {
		if _, exists := values[key]; !exists {
			values[key] = value
		}
	}
	if scope != port.SettingsScopeGlobal {
		for key, value := range d.settings[string(scope)] {
			values[key] = value
		}
	}
	return values
}

// ReadSettings returns runtime state merged with stored scope settings.
func (d *Driver) ReadSettings(ctx context.Context, scope port.SettingsScope) (port.Settings, error) {
	if err := d.stateError("ReadSettings"); err != nil {
		return port.Settings{}, err
	}
	state, err := d.currentClient().GetState(ctx)
	if err != nil {
		return port.Settings{}, driverutil.OperationError(driverName, "ReadSettings", core.KindNativeFailure, err)
	}
	d.mu.Lock()
	values := d.settingsValues(scope, state)
	d.mu.Unlock()
	return port.Settings{Scope: scope, Values: values}, nil
}

func firstStringValue(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// UpdateSettings applies model and thinking level updates and stores scope
// settings.
func (d *Driver) UpdateSettings(ctx context.Context, scope port.SettingsScope, values map[string]any) (port.Settings, error) {
	if err := d.stateError("UpdateSettings"); err != nil {
		return port.Settings{}, err
	}
	client := d.currentClient()
	if model := firstStringValue(values, "model"); model != "" {
		provider, modelID := splitModel(model)
		if err := client.SetModel(ctx, provider, modelID); err != nil {
			return port.Settings{}, driverutil.SettingsUpdateError(driverName, "UpdateSettings", err)
		}
	}
	if level := firstStringValue(values, "thinkingLevel", "thinking_level", "effort"); level != "" {
		if err := client.SetThinkingLevel(ctx, level); err != nil {
			return port.Settings{}, driverutil.SettingsUpdateError(driverName, "UpdateSettings", err)
		}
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
	d.mu.Unlock()
	return d.ReadSettings(ctx, scope)
}
