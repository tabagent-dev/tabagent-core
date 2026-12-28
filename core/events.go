package core

import "time"

// EventType identifies a streaming event emitted by a turn.
type EventType string

const (
	EventTurnStarted      EventType = "turn.started"
	EventTextDelta        EventType = "text.delta"
	EventReasoningDelta   EventType = "reasoning.delta"
	EventToolStarted      EventType = "tool.started"
	EventToolProgress     EventType = "tool.progress"
	EventToolCompleted    EventType = "tool.completed"
	EventPlanUpdated      EventType = "plan.updated"
	EventApprovalRequired EventType = "approval.required"
	EventQuestionRequired EventType = "question.required"
	EventTurnCompleted    EventType = "turn.completed"
	EventTurnCancelled    EventType = "turn.cancelled"
	EventTurnFailed       EventType = "turn.failed"
	EventError            EventType = "error"
)

// Event is a single item in a driver's streaming event sequence.
type Event struct {
	Type      EventType
	SessionID string
	TurnID    string
	ItemID    string
	Sequence  int64
	Timestamp time.Time
	Text      string
	Reasoning string
	Tool      *ToolEvent
	Plan      *PlanEvent
	Approval  *ApprovalRequest
	Question  *QuestionRequest
	Usage     *TurnUsage
	Err       error
}

// ApprovalDecision is the caller's answer to an approval request.
type ApprovalDecision string

const (
	ApprovalAllow  ApprovalDecision = "allow"
	ApprovalDeny   ApprovalDecision = "deny"
	ApprovalAlways ApprovalDecision = "always"
)

// ApprovalRequest describes a pending tool or action approval prompt.
type ApprovalRequest struct {
	ID        string
	SessionID string
	TurnID    string
	ItemID    string
	Tool      string
	Command   string
	Reason    string
	Options   []ApprovalDecision
	Details   map[string]string
}

// ApprovalAnswer carries the decision for a pending approval request.
type ApprovalAnswer struct {
	RequestID string
	SessionID string
	TurnID    string
	Decision  ApprovalDecision
}

// QuestionOption is one selectable answer for a dynamic question item.
type QuestionOption struct {
	Label       string
	Value       string
	Description string
}

// QuestionItem is a single question within a QuestionRequest.
type QuestionItem struct {
	ID          string
	Header      string
	Question    string
	Options     []QuestionOption
	Multiple    bool
	AllowCustom bool
}

// QuestionRequest describes a dynamic question prompt.
type QuestionRequest struct {
	ID        string
	SessionID string
	TurnID    string
	Items     []QuestionItem
}

// QuestionAnswer maps question item IDs to selected option values or labels.
type QuestionAnswer struct {
	RequestID string
	SessionID string
	TurnID    string
	Answers   map[string][]string
}

// ToolEvent describes tool lifecycle progress.
type ToolEvent struct {
	ID       string
	Name     string
	Status   string
	Input    map[string]any
	Output   string
	Message  string
	ExitCode *int
	IsError  bool
}

// PlanStep is one entry in an agent plan update.
type PlanStep struct {
	ID     string
	Title  string
	Status string
}

// PlanEvent carries an updated plan snapshot.
type PlanEvent struct {
	Steps []PlanStep
}

// TurnUsage reports token or cost accounting for a turn.
type TurnUsage struct {
	InputTokens       int64
	OutputTokens      int64
	CachedInputTokens int64
	ReasoningTokens   int64
	TotalTokens       int64
	CostUSD           float64
}
