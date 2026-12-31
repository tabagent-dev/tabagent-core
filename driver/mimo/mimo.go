// Package mimo implements a core.Driver for the MiMo Code ACP runtime.
package mimo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil/acpdriver"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/port"
)

const (
	driverName       = "mimo"
	defaultDBTimeout = 2 * time.Second
	walPollInterval  = 50 * time.Millisecond
	walPollTimeout   = 1500 * time.Millisecond
)

// Config configures how the MiMo Code ACP process is launched.
type Config struct {
	Binary         string
	Args           []string
	WorkDir        string
	Env            []string
	HomeDir        string
	GracePeriod    time.Duration
	MaxStderrBytes int
}

// Driver implements core.Driver and the optional ports for MiMo Code.
type Driver struct {
	*acpdriver.Driver
	config Config
}

// New creates a MiMo Code ACP driver.
func New(cfg Config) *Driver {
	binary := cfg.Binary
	if binary == "" {
		binary = "mimo"
	}
	d := &Driver{config: cfg}
	d.Driver = acpdriver.New(acpdriver.Config{
		Name:           driverName,
		Version:        "0.1.0",
		Binary:         binary,
		Args:           cfg.Args,
		DefaultArgs:    []string{"acp", "--pure"},
		WorkDir:        cfg.WorkDir,
		Env:            cfg.Env,
		GracePeriod:    cfg.GracePeriod,
		MaxStderrBytes: cfg.MaxStderrBytes,
		Features: []core.Feature{
			core.FeatureStreaming,
			core.FeatureReasoningSummary,
			core.FeatureToolEvents,
			core.FeatureApprovals,
			core.FeatureInterrupt,
			core.FeatureSessionCatalog,
			core.FeatureHistory,
			core.FeatureModels,
			core.FeatureSettings,
		},
		RuntimePrerequisites:  []string{"MiMo Code CLI (mimo acp --pure)"},
		ExplicitSessionConfig: true,
		UseSetModel:           true,
		ValidateWorkDir:       validateMiMoWorkDir,
		ReplayUpdateFilter:    mimoReplayUpdateFilter,
		BeforePrompt:          d.beforePrompt,
		AfterPrompt:           d.afterPrompt,
	})
	return d
}

func validateMiMoWorkDir(dir string) error {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return errors.New("project directory is required")
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return fmt.Errorf("project directory is unavailable: %w", err)
	}
	if !info.IsDir() {
		return errors.New("project path is not a directory")
	}
	return nil
}

func mimoReplayUpdateFilter(update acp.Update) bool {
	if update.Synthetic {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(update.Kind), "user_message_chunk") &&
		isPureSystemReminder(update.Text)
}

func isPureSystemReminder(text string) bool {
	rest := strings.TrimSpace(text)
	if rest == "" {
		return false
	}
	matched := false
	for strings.HasPrefix(rest, "<system-reminder>") {
		end := strings.Index(rest, "</system-reminder>")
		if end < 0 {
			return false
		}
		matched = true
		rest = strings.TrimSpace(rest[end+len("</system-reminder>"):])
	}
	return matched && rest == ""
}

func normalizeRealPath(dir string) string {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		abs = filepath.Clean(trimmed)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func (d *Driver) rootDir() string {
	if root := strings.TrimSpace(d.config.HomeDir); root != "" {
		return root
	}
	for i := len(d.config.Env) - 1; i >= 0; i-- {
		entry := strings.TrimSpace(d.config.Env[i])
		if value, ok := strings.CutPrefix(entry, "MIMOCODE_HOME="); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	if env := strings.TrimSpace(os.Getenv("MIMOCODE_HOME")); env != "" {
		return env
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".mimocode")
	}
	return ""
}

func (d *Driver) dbPath() string {
	root := d.rootDir()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "data", "mimocode.db")
}

func readOnlySQLiteDSN(dbPath string) string {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(dbPath)}
	q := u.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "busy_timeout(1500)")
	u.RawQuery = q.Encode()
	return u.String()
}

func (d *Driver) openReadOnlyDB(ctx context.Context) (*sql.DB, error) {
	path := d.dbPath()
	if path == "" {
		return nil, errors.New("mimo database path unavailable")
	}
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return nil, errors.New("mimo database not available")
	}
	db, err := sql.Open("sqlite", readOnlySQLiteDSN(path))
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

type walBaseline struct {
	maxTimeCreated int64
	seenIDs        map[string]struct{}
	active         bool
}

func emptyBaseline() walBaseline {
	return walBaseline{seenIDs: make(map[string]struct{}), active: true}
}

func (d *Driver) beforePrompt(ctx context.Context, req core.SendRequest) (any, error) {
	baseline := emptyBaseline()
	if strings.TrimSpace(req.SessionID) == "" {
		return baseline, nil
	}
	if _, err := os.Stat(d.dbPath()); err != nil {
		return baseline, nil
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultDBTimeout)
	defer cancel()
	db, err := d.openReadOnlyDB(dbCtx)
	if err != nil {
		return baseline, nil
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(dbCtx,
		`SELECT id, time_created FROM message WHERE session_id = ? ORDER BY time_created DESC, id DESC LIMIT 16`,
		req.SessionID,
	)
	if err != nil {
		return baseline, nil
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var created int64
		if err := rows.Scan(&id, &created); err != nil {
			continue
		}
		if id != "" {
			baseline.seenIDs[id] = struct{}{}
		}
		if created > baseline.maxTimeCreated {
			baseline.maxTimeCreated = created
		}
	}
	return baseline, nil
}

type dbErrorOutcome struct {
	status  string
	message string
}

type mimoDBMessageData struct {
	Role  string `json:"role"`
	Error *struct {
		Name string `json:"name"`
		Data struct {
			Message    string `json:"message"`
			StatusCode int    `json:"statusCode"`
		} `json:"data"`
	} `json:"error"`
}

func (d *Driver) afterPrompt(ctx context.Context, req core.SendRequest, result acp.PromptResult, state any, cancelRequested bool) (acp.PromptResult, error) {
	stopReason := strings.ToLower(strings.TrimSpace(result.StopReason))
	if stopReason != "" && stopReason != "end_turn" && stopReason != "completed" {
		return result, nil
	}
	baseline, _ := state.(walBaseline)
	outcome := d.readTerminalOutcome(ctx, req.SessionID, baseline)
	if outcome.status == "" && cancelRequested {
		outcome = d.pollCanceledOutcome(ctx, req.SessionID, baseline)
	}
	switch outcome.status {
	case "":
		return result, nil
	case "cancelled":
		result.StopReason = "cancelled"
		result.Error = ""
		return result, nil
	case "auth_required":
		return result, errors.Join(core.ErrAuthenticationRequired, errors.New(outcome.message))
	case "failed":
		result.StopReason = "failed"
		result.Error = outcome.message
		return result, nil
	default:
		result.StopReason = "failed"
		result.Error = outcome.message
		return result, nil
	}
}

func (d *Driver) pollCanceledOutcome(ctx context.Context, sessionID string, baseline walBaseline) dbErrorOutcome {
	deadline := time.NewTimer(walPollTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(walPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return dbErrorOutcome{}
		case <-deadline.C:
			return d.canceledWithoutErrorOutcome(ctx, sessionID, baseline)
		case <-ticker.C:
			if outcome := d.readTerminalOutcome(ctx, sessionID, baseline); outcome.status != "" {
				return outcome
			}
		}
	}
}

func (d *Driver) canceledWithoutErrorOutcome(ctx context.Context, sessionID string, baseline walBaseline) dbErrorOutcome {
	hasAssistant, ok := d.hasNewAssistantMessage(ctx, sessionID, baseline)
	if !ok || hasAssistant {
		return dbErrorOutcome{}
	}
	return dbErrorOutcome{status: "cancelled", message: "turn cancelled"}
}

func (d *Driver) hasNewAssistantMessage(ctx context.Context, sessionID string, baseline walBaseline) (bool, bool) {
	if strings.TrimSpace(sessionID) == "" {
		return false, false
	}
	if _, err := os.Stat(d.dbPath()); err != nil {
		return false, false
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultDBTimeout)
	defer cancel()
	db, err := d.openReadOnlyDB(dbCtx)
	if err != nil {
		return false, false
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(dbCtx,
		`SELECT id, time_created, data FROM message WHERE session_id = ? ORDER BY time_created DESC, id DESC LIMIT 16`,
		sessionID,
	)
	if err != nil {
		return false, false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, raw string
		var created int64
		if err := rows.Scan(&id, &created, &raw); err != nil {
			continue
		}
		if isBeforeWALBaseline(id, created, baseline) {
			continue
		}
		var msg mimoDBMessageData
		if json.Unmarshal([]byte(raw), &msg) != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(msg.Role), "assistant") && msg.Error == nil {
			return true, true
		}
	}
	return false, rows.Err() == nil
}

func (d *Driver) readTerminalOutcome(ctx context.Context, sessionID string, baseline walBaseline) dbErrorOutcome {
	if strings.TrimSpace(sessionID) == "" {
		return dbErrorOutcome{}
	}
	if _, err := os.Stat(d.dbPath()); err != nil {
		return dbErrorOutcome{}
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultDBTimeout)
	defer cancel()
	db, err := d.openReadOnlyDB(dbCtx)
	if err != nil {
		return dbErrorOutcome{}
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(dbCtx,
		`SELECT id, time_created, data FROM message WHERE session_id = ? ORDER BY time_created DESC, id DESC LIMIT 8`,
		sessionID,
	)
	if err != nil {
		return dbErrorOutcome{}
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, raw string
		var created int64
		if err := rows.Scan(&id, &created, &raw); err != nil {
			continue
		}
		if isBeforeWALBaseline(id, created, baseline) {
			return dbErrorOutcome{}
		}
		outcome := classifyMiMoMessageData([]byte(raw))
		if outcome.status != "" {
			return outcome
		}
		if isCleanAssistantMessage([]byte(raw)) {
			return dbErrorOutcome{}
		}
	}
	return dbErrorOutcome{}
}

func isBeforeWALBaseline(id string, created int64, baseline walBaseline) bool {
	if !baseline.active {
		return false
	}
	if _, seen := baseline.seenIDs[id]; seen {
		return true
	}
	return baseline.maxTimeCreated > 0 && created < baseline.maxTimeCreated
}

func isCleanAssistantMessage(raw []byte) bool {
	var msg mimoDBMessageData
	if err := json.Unmarshal(raw, &msg); err != nil {
		return false
	}
	return strings.EqualFold(msg.Role, "assistant") && msg.Error == nil
}

func classifyMiMoMessageData(raw []byte) dbErrorOutcome {
	var msg mimoDBMessageData
	if err := json.Unmarshal(raw, &msg); err != nil || msg.Error == nil {
		return dbErrorOutcome{}
	}
	name := strings.TrimSpace(msg.Error.Name)
	detail := sanitizeErrorMessage(msg.Error.Data.Message)
	statusCode := msg.Error.Data.StatusCode
	switch name {
	case "MessageAbortedError":
		if detail == "" {
			detail = "MiMo Code turn was cancelled"
		}
		return dbErrorOutcome{status: "cancelled", message: detail}
	case "APIError":
		if statusCode == 401 || statusCode == 403 || looksLikeAuthError(detail) {
			if detail == "" {
				detail = fmt.Sprintf("HTTP %d authentication required", statusCode)
			}
			return dbErrorOutcome{status: "auth_required", message: detail}
		}
		if detail == "" {
			detail = fmt.Sprintf("MiMo Code API error (HTTP %d)", statusCode)
		}
		return dbErrorOutcome{status: "failed", message: detail}
	case "UnknownError":
		if detail == "" {
			detail = "MiMo Code reported an unknown error"
		}
		return dbErrorOutcome{status: "failed", message: detail}
	default:
		if name == "" {
			return dbErrorOutcome{}
		}
		if detail == "" {
			detail = name
		}
		return dbErrorOutcome{status: "failed", message: name + ": " + detail}
	}
}

func looksLikeAuthError(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "invalid api key") ||
		strings.Contains(lower, "authentication") ||
		strings.Contains(lower, "api key")
}

func sanitizeErrorMessage(msg string) string {
	trimmed := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(msg), "\r", " "), "\n", " ")
	if len(trimmed) > 512 {
		trimmed = trimmed[:512]
	}
	return trimmed
}

type mimoDBSessionRow struct {
	id          string
	directory   string
	title       string
	updatedAt   time.Time
	hasMessages bool
}

func (d *Driver) readDBSessions(ctx context.Context) ([]mimoDBSessionRow, bool) {
	if _, err := os.Stat(d.dbPath()); err != nil {
		return nil, false
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultDBTimeout)
	defer cancel()
	db, err := d.openReadOnlyDB(dbCtx)
	if err != nil {
		return nil, false
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(dbCtx, `
		SELECT s.id, s.directory, s.title, s.time_updated, s.time_archived,
		       EXISTS (SELECT 1 FROM message m WHERE m.session_id = s.id)
		FROM session s
		ORDER BY s.time_updated DESC, s.id DESC
	`)
	if err != nil {
		return nil, false
	}
	defer func() { _ = rows.Close() }()
	var out []mimoDBSessionRow
	for rows.Next() {
		var id string
		var dir, title sql.NullString
		var updatedMS, archivedAt sql.NullInt64
		var hasMessages bool
		if err := rows.Scan(&id, &dir, &title, &updatedMS, &archivedAt, &hasMessages); err != nil {
			continue
		}
		id = strings.TrimSpace(id)
		if id == "" || archivedAt.Valid {
			continue
		}
		var updated time.Time
		if updatedMS.Valid && updatedMS.Int64 > 0 {
			updated = time.UnixMilli(updatedMS.Int64).UTC()
		}
		out = append(out, mimoDBSessionRow{
			id:          id,
			directory:   strings.TrimSpace(dir.String),
			title:       strings.TrimSpace(title.String),
			updatedAt:   updated,
			hasMessages: hasMessages,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, false
	}
	return out, true
}

// ListSessions lists sessions across ACP and, when available, the read-only
// MiMo Code database that indexes every project directory.
func (d *Driver) ListSessions(ctx context.Context, req port.ListSessionsRequest) (port.SessionPage, error) {
	if err := d.StateError("ListSessions"); err != nil {
		return port.SessionPage{}, err
	}
	if strings.TrimSpace(req.Cursor) != "" {
		return d.Driver.ListSessions(ctx, req)
	}
	rpcPage, rpcErr := d.Driver.ListSessions(ctx, req)
	rows, dbOK := d.readDBSessions(ctx)
	if !dbOK {
		return rpcPage, rpcErr
	}
	if rpcErr != nil {
		rpcPage = port.SessionPage{}
	}
	wantWorkDir := normalizeRealPath(req.WorkDir)
	byID := make(map[string]port.SessionSummary, len(rows)+len(rpcPage.Sessions))
	ghosts := make(map[string]struct{})
	order := make([]string, 0, len(rows)+len(rpcPage.Sessions))
	add := func(summary port.SessionSummary) {
		summary.WorkDir = normalizeRealPath(summary.WorkDir)
		if wantWorkDir != "" && summary.WorkDir != wantWorkDir {
			return
		}
		if _, exists := byID[summary.ID]; exists {
			return
		}
		byID[summary.ID] = summary
		order = append(order, summary.ID)
	}
	for _, row := range rows {
		if strings.EqualFold(strings.TrimSpace(row.title), "Untitled") && !row.hasMessages {
			ghosts[row.id] = struct{}{}
			continue
		}
		add(port.SessionSummary{
			ID:        row.id,
			Title:     row.title,
			WorkDir:   row.directory,
			UpdatedAt: row.updatedAt,
		})
	}
	for _, item := range rpcPage.Sessions {
		if _, skip := ghosts[item.ID]; skip {
			continue
		}
		add(item)
	}
	sessions := make([]port.SessionSummary, 0, len(order))
	for _, id := range order {
		sessions = append(sessions, byID[id])
	}
	return port.SessionPage{Sessions: sessions}, nil
}
