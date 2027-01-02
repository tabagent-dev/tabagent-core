package grok

import (
	"context"
	"strings"

	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
)

const maxHistorySessionPages = 20

func (d *Driver) historyWorkDir(ctx context.Context, sessionID string) string {
	recorded, fallback := d.recordedWorkDir(sessionID)
	if strings.TrimSpace(recorded) != "" {
		return recorded
	}
	if found := d.listedWorkDir(ctx, sessionID); found != "" {
		return found
	}
	return fallback
}

func (d *Driver) recordedWorkDir(sessionID string) (string, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessions[sessionID].WorkDir, d.cfg.WorkDir
}

func (d *Driver) listedWorkDir(ctx context.Context, sessionID string) string {
	client := d.currentClient()
	if client == nil {
		return ""
	}
	cursor := ""
	seen := map[string]struct{}{}
	for page := 0; page < maxHistorySessionPages; page++ {
		listed, err := client.ListSessions(ctx, cursor, 100)
		if err != nil {
			return ""
		}
		if cwd := cwdForSession(listed, sessionID); cwd != "" {
			return cwd
		}
		if listed.NextCursor == "" {
			return ""
		}
		if _, ok := seen[listed.NextCursor]; ok {
			return ""
		}
		seen[listed.NextCursor] = struct{}{}
		cursor = listed.NextCursor
	}
	return ""
}

func cwdForSession(listed acp.ListSessionsResult, sessionID string) string {
	for _, item := range listed.Sessions {
		if item.SessionID == sessionID && strings.TrimSpace(item.Cwd) != "" {
			return item.Cwd
		}
	}
	return ""
}
