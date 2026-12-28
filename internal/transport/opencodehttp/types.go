// Package opencodehttp implements the raw OpenCode 2.x v2 HTTP REST and SSE
// transport used by the OpenCode driver.
package opencodehttp

import (
	"encoding/json"
	"fmt"
)

// HTTPError reports a non-2xx HTTP response.
type HTTPError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
}

func (e *HTTPError) Error() string {
	if e == nil {
		return "opencode: http error"
	}
	if e.Body == "" {
		return fmt.Sprintf("opencode: %s %s returned status %d", e.Method, e.Path, e.StatusCode)
	}
	return fmt.Sprintf("opencode: %s %s returned status %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

// MalformedEventError reports an invalid SSE event payload.
type MalformedEventError struct {
	Err error
}

func (e *MalformedEventError) Error() string {
	if e == nil {
		return "opencode: malformed event"
	}
	return fmt.Sprintf("opencode: malformed sse event: %v", e.Err)
}

func (e *MalformedEventError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ModelRef identifies an OpenCode provider model and optional variant.
type ModelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Variant    string `json:"variant,omitempty"`
}

// Session is the normalized wire representation of an OpenCode session.
type Session struct {
	ID         string            `json:"id"`
	Title      string            `json:"title,omitempty"`
	WorkDir    string            `json:"workDir,omitempty"`
	Model      string            `json:"model,omitempty"`
	ProviderID string            `json:"providerId,omitempty"`
	ModelID    string            `json:"modelId,omitempty"`
	Variant    string            `json:"variant,omitempty"`
	CreatedAt  string            `json:"createdAt,omitempty"`
	UpdatedAt  string            `json:"updatedAt,omitempty"`
	Archived   bool              `json:"archived,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

// SessionPage is a cursor-paginated session list response.
type SessionPage struct {
	Sessions   []Session `json:"sessions"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

// ListSessionsRequest filters a session list query.
type ListSessionsRequest struct {
	Cursor          string
	Limit           int
	IncludeArchived bool
	WorkDir         string
}

// PromptRequest describes a prompt submission.
type PromptRequest struct {
	Prompt string
	Model  string
	Effort string
}

// StructuredError is the wire error object embedded in messages/events.
type StructuredError struct {
	Type         string `json:"type,omitempty"`
	Message      string `json:"message,omitempty"`
	Status       int    `json:"status,omitempty"`
	RetryAfterMs int64  `json:"retryAfterMs,omitempty"`
}

// ContentBlock is one tool content block.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// ToolState is the persisted state of an assistant tool call.
type ToolState struct {
	Status  string           `json:"status,omitempty"`
	Input   json.RawMessage  `json:"input,omitempty"`
	Content []ContentBlock   `json:"content,omitempty"`
	Error   *StructuredError `json:"error,omitempty"`
}

// MessageContent is one assistant content block.
type MessageContent struct {
	Type  string     `json:"type"`
	Text  string     `json:"text,omitempty"`
	ID    string     `json:"id,omitempty"`
	Name  string     `json:"name,omitempty"`
	State *ToolState `json:"state,omitempty"`
}

// MessageTime holds millisecond timestamps for a persisted message.
type MessageTime struct {
	Created    float64 `json:"created,omitempty"`
	FirstToken float64 `json:"firstToken,omitempty"`
	Streamed   float64 `json:"streamed,omitempty"`
	Completed  float64 `json:"completed,omitempty"`
}

// MessageTokens holds persisted token accounting.
type MessageTokens struct {
	Input     int64 `json:"input,omitempty"`
	Output    int64 `json:"output,omitempty"`
	Reasoning int64 `json:"reasoning,omitempty"`
	Cache     struct {
		Read  int64 `json:"read,omitempty"`
		Write int64 `json:"write,omitempty"`
	} `json:"cache,omitempty"`
}

// Message is one persisted OpenCode message entry.
type Message struct {
	ID      string           `json:"id"`
	Type    string           `json:"type"`
	Text    string           `json:"text,omitempty"`
	Time    MessageTime      `json:"time,omitempty"`
	Content []MessageContent `json:"content,omitempty"`
	Finish  string           `json:"finish,omitempty"`
	Outcome string           `json:"outcome,omitempty"`
	Error   *StructuredError `json:"error,omitempty"`
	Tokens  *MessageTokens   `json:"tokens,omitempty"`
}

// MessagePage is a cursor-paginated persisted message page.
type MessagePage struct {
	Messages   []Message
	NextCursor string
}

// Model describes an available OpenCode model.
type Model struct {
	ID           string `json:"id"`
	ModelID      string `json:"modelID,omitempty"`
	ProviderID   string `json:"providerID,omitempty"`
	Canonical    string `json:"canonical,omitempty"`
	Type         string `json:"type,omitempty"`
	Family       string `json:"family,omitempty"`
	Name         string `json:"name,omitempty"`
	Enabled      bool   `json:"enabled,omitempty"`
	Capabilities struct {
		Reasoning json.RawMessage `json:"reasoning,omitempty"`
	} `json:"capabilities,omitempty"`
	Variants []struct {
		ID string `json:"id"`
	} `json:"variants,omitempty"`
	Limit struct {
		Context int `json:"context,omitempty"`
		Input   int `json:"input,omitempty"`
		Output  int `json:"output,omitempty"`
	} `json:"limit,omitempty"`
}

// Provider describes a model provider.
type Provider struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Skill describes an available skill.
type Skill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
	Enabled     bool   `json:"enabled,omitempty"`
}

// Event is a raw v2 SSE event. Data contains the event-specific payload.
type Event struct {
	ID      string          `json:"id,omitempty"`
	Created float64         `json:"created,omitempty"`
	Type    string          `json:"type"`
	Data    json.RawMessage `json:"data,omitempty"`
}
