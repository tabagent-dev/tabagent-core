package opencodehttp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxResponseBytes = 8 * 1024 * 1024

// Client is the raw HTTP REST and SSE client for an OpenCode v2 server.
type Client struct {
	baseURL    string
	httpClient *http.Client

	mu        sync.Mutex
	username  string
	password  string
	sseCancel context.CancelFunc
	sseBody   io.Closer
	sseDone   chan struct{}
	closing   atomic.Bool
}

// NewClient constructs a client for baseURL.
func NewClient(baseURL string) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{},
	}
}

// SetBasicAuth configures HTTP Basic credentials for the server.
func (c *Client) SetBasicAuth(username, password string) {
	c.mu.Lock()
	c.username = username
	c.password = password
	c.mu.Unlock()
}

func (c *Client) currentAuth() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.username, c.password
}

func (c *Client) endpoint(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return c.baseURL + path
}

func escapePath(value string) string {
	return url.PathEscape(value)
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("opencode: encode request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(path), reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if user, pass := c.currentAuth(); user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPError{
			StatusCode: resp.StatusCode,
			Method:     method,
			Path:       path,
			Body:       strings.TrimSpace(string(data)),
		}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("opencode: decode %s response: %w", path, err)
		}
	}
	return nil
}

// IsNotFound reports whether err is an HTTP 404 response.
func IsNotFound(err error) bool {
	var httpErr *HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound
}

// Health checks the v2 server info readiness endpoint.
func (c *Client) Health(ctx context.Context) error {
	var payload map[string]any
	return c.doJSON(ctx, http.MethodGet, "/api/info", nil, &payload)
}

type wireTime struct {
	Created  float64 `json:"created"`
	Updated  float64 `json:"updated"`
	Archived float64 `json:"archived"`
}

type wireSession struct {
	ID       string    `json:"id"`
	Title    string    `json:"title,omitempty"`
	Model    *ModelRef `json:"model,omitempty"`
	Location *struct {
		Directory string `json:"directory"`
	} `json:"location,omitempty"`
	Time     wireTime       `json:"time"`
	Archived bool           `json:"archived,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

func formatWireTime(value float64) string {
	if value <= 0 {
		return ""
	}
	if value > 100000000000 {
		return time.UnixMilli(int64(value)).UTC().Format(time.RFC3339Nano)
	}
	return time.Unix(int64(value), 0).UTC().Format(time.RFC3339)
}

func metadataStrings(metadata map[string]any) map[string]string {
	if len(metadata) == 0 {
		return nil
	}
	result := make(map[string]string, len(metadata))
	for key, value := range metadata {
		switch typed := value.(type) {
		case string:
			result[key] = typed
		case nil:
		default:
			result[key] = fmt.Sprint(typed)
		}
	}
	return result
}

func composeModel(ref *ModelRef) string {
	if ref == nil {
		return ""
	}
	if ref.ProviderID != "" && ref.ID != "" {
		base := ref.ProviderID + "/" + ref.ID
		if ref.Variant != "" {
			return base + "#" + ref.Variant
		}
		return base
	}
	return ref.ID
}

func convertSession(raw wireSession) Session {
	session := Session{
		ID:        raw.ID,
		Title:     raw.Title,
		Model:     composeModel(raw.Model),
		CreatedAt: formatWireTime(raw.Time.Created),
		UpdatedAt: formatWireTime(raw.Time.Updated),
		Archived:  raw.Archived || raw.Time.Archived > 0,
		Metadata:  metadataStrings(raw.Metadata),
	}
	if raw.Location != nil {
		session.WorkDir = raw.Location.Directory
	}
	if raw.Model != nil {
		session.ProviderID = raw.Model.ProviderID
		session.ModelID = raw.Model.ID
		session.Variant = raw.Model.Variant
	}
	return session
}

// CreateSession creates a session at the requested working directory.
func (c *Client) CreateSession(ctx context.Context, workDir string, model *ModelRef) (Session, error) {
	body := map[string]any{"location": map[string]any{"directory": workDir}}
	if model != nil {
		body["model"] = model
	}
	var response struct {
		Data wireSession `json:"data"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/session", body, &response); err != nil {
		return Session{}, err
	}
	session := convertSession(response.Data)
	if session.WorkDir == "" {
		session.WorkDir = workDir
	}
	return session, nil
}

// GetSession fetches a session by ID.
func (c *Client) GetSession(ctx context.Context, sessionID string) (Session, error) {
	var response struct {
		Data wireSession `json:"data"`
	}
	path := "/api/session/" + escapePath(sessionID)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &response); err != nil {
		return Session{}, err
	}
	return convertSession(response.Data), nil
}

// ListSessions queries the cursor-paginated session catalog.
func (c *Client) ListSessions(ctx context.Context, req ListSessionsRequest) (SessionPage, error) {
	query := url.Values{}
	if req.Cursor != "" {
		query.Set("cursor", req.Cursor)
	}
	if req.Limit > 0 {
		query.Set("limit", strconv.Itoa(req.Limit))
	}
	if !req.IncludeArchived {
		query.Set("archived", "false")
	}
	if req.WorkDir != "" {
		query.Set("directory", req.WorkDir)
	}
	path := "/api/session"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var response struct {
		Data   []wireSession `json:"data"`
		Cursor struct {
			Previous *string `json:"previous"`
			Next     *string `json:"next"`
		} `json:"cursor"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &response); err != nil {
		return SessionPage{}, err
	}
	page := SessionPage{}
	if response.Cursor.Next != nil {
		page.NextCursor = *response.Cursor.Next
	}
	for _, raw := range response.Data {
		page.Sessions = append(page.Sessions, convertSession(raw))
	}
	return page, nil
}

// PatchSession updates session metadata such as title or archived state.
func (c *Client) PatchSession(ctx context.Context, sessionID string, patch map[string]any) (Session, error) {
	path := "/api/session/" + escapePath(sessionID)
	if err := c.doJSON(ctx, http.MethodPatch, path, patch, nil); err != nil {
		return Session{}, err
	}
	return Session{ID: sessionID}, nil
}

// SwitchModel changes the active model or variant for a session.
func (c *Client) SwitchModel(ctx context.Context, sessionID string, model ModelRef) error {
	body := map[string]any{"model": model}
	path := "/api/session/" + escapePath(sessionID) + "/model"
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// Prompt submits a prompt to a session.
func (c *Client) Prompt(ctx context.Context, sessionID string, req PromptRequest) error {
	body := map[string]any{"text": req.Prompt}
	path := "/api/session/" + escapePath(sessionID) + "/prompt"
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// Interrupt requests cancellation of an active session execution.
func (c *Client) Interrupt(ctx context.Context, sessionID string) (bool, error) {
	var response struct {
		Interrupted bool `json:"interrupted"`
	}
	path := "/api/session/" + escapePath(sessionID) + "/interrupt"
	if err := c.doJSON(ctx, http.MethodPost, path, map[string]any{}, &response); err != nil {
		return false, err
	}
	return response.Interrupted, nil
}

// ReplyPermission answers a permission request.
func (c *Client) ReplyPermission(ctx context.Context, sessionID, requestID, decision string) error {
	body := map[string]any{"decision": decision}
	path := "/api/session/" + escapePath(sessionID) + "/permission/" + escapePath(requestID) + "/reply"
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// ReplyForm answers a form/question request.
func (c *Client) ReplyForm(ctx context.Context, sessionID, formID string, answer map[string]any) error {
	body := map[string]any{"answer": answer}
	path := "/api/session/" + escapePath(sessionID) + "/form/" + escapePath(formID) + "/reply"
	return c.doJSON(ctx, http.MethodPost, path, body, nil)
}

// ReadMessages reads persisted messages for a session.
func (c *Client) ReadMessages(ctx context.Context, sessionID, cursor string, limit int) (MessagePage, error) {
	query := url.Values{}
	if cursor != "" {
		query.Set("cursor", cursor)
	} else {
		query.Set("order", "asc")
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	path := "/api/session/" + escapePath(sessionID) + "/message"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var response struct {
		Data   []Message `json:"data"`
		Cursor struct {
			Previous *string `json:"previous"`
			Next     *string `json:"next"`
		} `json:"cursor"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &response); err != nil {
		return MessagePage{}, err
	}
	page := MessagePage{Messages: response.Data}
	if response.Cursor.Next != nil {
		page.NextCursor = *response.Cursor.Next
	}
	return page, nil
}

// ListModels returns available models.
func (c *Client) ListModels(ctx context.Context) ([]Model, error) {
	var response struct {
		Data []Model `json:"data"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/model", nil, &response); err != nil {
		return nil, err
	}
	return response.Data, nil
}

// ListProviders returns model providers.
func (c *Client) ListProviders(ctx context.Context) ([]Provider, error) {
	var response struct {
		Data []Provider `json:"data"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/provider", nil, &response); err != nil {
		return nil, err
	}
	return response.Data, nil
}

// ListSkills returns available skills.
func (c *Client) ListSkills(ctx context.Context) ([]Skill, error) {
	var response struct {
		Data   []Skill `json:"data"`
		Skills []Skill `json:"skills"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/skill", nil, &response); err != nil {
		return nil, err
	}
	if len(response.Data) == 0 {
		return response.Skills, nil
	}
	return response.Data, nil
}

// StartEvents opens the /api/event SSE stream and dispatches v2 events.
func (c *Client) StartEvents(ctx context.Context, onEvent func(Event), onError func(error)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sseCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, c.endpoint("/api/event"), nil)
	if err != nil {
		cancel()
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if user, pass := c.currentAuth(); user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		cancel()
		return err
	}
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
		cancel()
		return &HTTPError{
			StatusCode: resp.StatusCode,
			Method:     http.MethodGet,
			Path:       "/api/event",
			Body:       strings.TrimSpace(string(data)),
		}
	}
	done := make(chan struct{})
	c.mu.Lock()
	c.sseCancel = cancel
	c.sseBody = resp.Body
	c.sseDone = done
	c.mu.Unlock()
	go c.readEvents(resp.Body, onEvent, onError, done)
	return nil
}

func (c *Client) readEvents(body io.ReadCloser, onEvent func(Event), onError func(error), done chan struct{}) {
	defer close(done)
	defer func() { _ = body.Close() }()
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var eventName string
	var dataLines []string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if len(dataLines) > 0 {
				if err := dispatchSSEEvent(eventName, strings.Join(dataLines, "\n"), onEvent); err != nil {
					if !c.closing.Load() && onError != nil {
						onError(err)
					}
					return
				}
			}
			eventName = ""
			dataLines = nil
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			field = line
			value = ""
		} else if strings.HasPrefix(value, " ") {
			value = value[1:]
		}
		switch field {
		case "event":
			eventName = value
		case "data":
			dataLines = append(dataLines, value)
		}
	}
	if c.closing.Load() {
		return
	}
	err := scanner.Err()
	if err == nil {
		err = errors.New("event stream closed")
	}
	if onError != nil {
		onError(fmt.Errorf("opencode: event stream disconnected: %w", err))
	}
}

func dispatchSSEEvent(name, data string, onEvent func(Event)) error {
	var event Event
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		return &MalformedEventError{Err: err}
	}
	if event.Type == "" {
		event.Type = name
	}
	if onEvent != nil {
		onEvent(event)
	}
	return nil
}

// Close terminates the SSE stream and waits for its reader goroutine.
func (c *Client) Close() error {
	c.closing.Store(true)
	c.mu.Lock()
	cancel := c.sseCancel
	body := c.sseBody
	done := c.sseDone
	c.sseCancel = nil
	c.sseBody = nil
	c.sseDone = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if body != nil {
		_ = body.Close()
	}
	if done != nil {
		<-done
	}
	c.httpClient.CloseIdleConnections()
	return nil
}
