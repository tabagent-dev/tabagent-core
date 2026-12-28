package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
)

// Driver is the mandatory interface every agent adapter implements.
type Driver interface {
	Name() string
	Declaration() CapabilityDeclaration
	Start(ctx context.Context) error
	Close(ctx context.Context) error
	CreateSession(ctx context.Context, req CreateSessionRequest) (Session, error)
	ResumeSession(ctx context.Context, req ResumeSessionRequest) (Session, error)
	Send(ctx context.Context, req SendRequest) (Stream, error)
	CancelTurn(ctx context.Context, sessionID, turnID string) error
	AnswerApproval(ctx context.Context, ans ApprovalAnswer) error
	AnswerQuestion(ctx context.Context, ans QuestionAnswer) error
}

// Session identifies an agent conversation session.
type Session struct {
	ID       string
	Driver   string
	WorkDir  string
	Model    string
	Metadata map[string]string
}

// CreateSessionRequest requests a new conversation session.
type CreateSessionRequest struct {
	WorkDir string
	Model   string
	Options map[string]any
}

// ResumeSessionRequest requests an existing session by ID.
type ResumeSessionRequest struct {
	SessionID string
	WorkDir   string
}

// SendRequest submits a turn to an existing session.
type SendRequest struct {
	SessionID string
	Prompt    string
	Model     string
	Effort    string
	Metadata  map[string]string
}

// Stream yields ordered events for a single submitted turn.
type Stream interface {
	Next(ctx context.Context) (Event, error)
	Close() error
}

// Events adapts a Stream into a Go 1.24 range-over-function iterator.
// It ends cleanly on io.EOF and yields any other error exactly once.
func Events(ctx context.Context, stream Stream) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		if stream == nil {
			yield(Event{}, fmt.Errorf("core: nil stream"))
			return
		}
		for {
			ev, err := stream.Next(ctx)
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				yield(Event{}, err)
				return
			}
			if !yield(ev, nil) {
				return
			}
		}
	}
}
