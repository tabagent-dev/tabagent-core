// Package codex implements a core.Driver for the Codex app-server protocol.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/codexrpc"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

const driverName = "codex"

// Config configures how the Codex app-server process is launched.
type Config struct {
	Binary         string
	Args           []string
	WorkDir        string
	Env            []string
	GracePeriod    time.Duration
	MaxStderrBytes int
}

// Driver implements core.Driver and the high-frequency optional ports.
type Driver struct {
	cfg Config

	startMu          sync.Mutex
	mu               sync.Mutex
	started          bool
	closed           bool
	proc             *process.ManagedProcess
	tr               *jsonrpc.Transport
	client           *codexrpc.Client
	opCancel         context.CancelFunc
	sessions         map[string]core.Session
	active           map[string]*turn
	bySession        map[string]*turn
	early            map[string][]codexrpc.Notification
	earlyApprovals   []codexrpc.ApprovalRequest
	earlyQuestions   []codexrpc.QuestionRequest
	pendingStarts    int
	terminalErr      error
	pendingApprovals map[string]*pendingApproval
	pendingQuestions map[string]*pendingQuestion
	nextTurn         int64
}

type pendingApproval struct {
	rawID     json.RawMessage
	available map[string]bool
	turnID    string
}

type pendingQuestion struct {
	rawID  json.RawMessage
	turnID string
}

// New creates a Codex driver with the provided configuration.
func New(cfg Config) *Driver {
	return &Driver{
		cfg:              cfg,
		sessions:         make(map[string]core.Session),
		active:           make(map[string]*turn),
		bySession:        make(map[string]*turn),
		early:            make(map[string][]codexrpc.Notification),
		pendingApprovals: make(map[string]*pendingApproval),
		pendingQuestions: make(map[string]*pendingQuestion),
	}
}

// Name returns the driver name.
func (d *Driver) Name() string { return driverName }

// Declaration returns the truthful Codex capability declaration.
func (d *Driver) Declaration() core.CapabilityDeclaration {
	return core.CapabilityDeclaration{
		Driver:  driverName,
		Version: "0.1.0",
		Features: []core.Feature{
			core.FeatureStreaming,
			core.FeatureReasoningSummary,
			core.FeatureToolEvents,
			core.FeatureApprovals,
			core.FeatureApprovalAlways,
			core.FeatureQuestions,
			core.FeatureInterrupt,
			core.FeatureSessionCatalog,
			core.FeatureSessionRename,
			core.FeatureSessionArchive,
			core.FeatureHistory,
			core.FeatureModels,
			core.FeatureSkills,
			core.FeatureSettings,
		},
		RuntimePrerequisites: []string{"codex CLI"},
	}
}

func (d *Driver) processSpec() process.Spec {
	binary := d.cfg.Binary
	if binary == "" {
		binary = "codex"
	}
	args := append([]string(nil), d.cfg.Args...)
	if len(args) == 0 {
		args = []string{"app-server"}
	}
	return process.Spec{
		Command:        binary,
		Args:           args,
		WorkDir:        d.cfg.WorkDir,
		Env:            d.cfg.Env,
		GracePeriod:    d.cfg.GracePeriod,
		MaxStderrBytes: d.cfg.MaxStderrBytes,
	}
}

// Start launches codex app-server and performs the JSON-RPC handshake.
func (d *Driver) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.startMu.Lock()
	defer d.startMu.Unlock()

	if err := ctx.Err(); err != nil {
		return driverutil.OperationError(driverName, "Start", core.KindUnavailable, err)
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	if d.started {
		d.mu.Unlock()
		return nil
	}
	opCtx, opCancel := context.WithCancel(context.Background())
	d.opCancel = opCancel
	d.mu.Unlock()

	startCtx, stopStart := driverutil.LinkContext(ctx, opCtx)
	defer stopStart()
	if err := startCtx.Err(); err != nil {
		return d.startFailure(nil, nil, err)
	}

	proc, err := process.Start(opCtx, d.processSpec())
	if err != nil {
		return d.startFailure(nil, nil, err)
	}
	tr := jsonrpc.NewProcess(proc)
	client := codexrpc.NewClient(tr)
	client.SetNotificationHandler(d.onNotification)
	client.SetApprovalHandler(d.onApprovalRequest)
	client.SetQuestionHandler(d.onQuestionRequest)
	tr.SetTerminalHandler(d.onTerminal)

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		d.rollbackStart(tr, proc)
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	d.proc = proc
	d.tr = tr
	d.client = client
	d.mu.Unlock()

	if err := client.Initialize(startCtx); err != nil {
		return d.startFailure(tr, proc, err)
	}
	if err := startCtx.Err(); err != nil {
		return d.startFailure(tr, proc, err)
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		d.rollbackStart(tr, proc)
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	if d.terminalErr != nil {
		terminalErr := d.terminalErr
		d.mu.Unlock()
		d.rollbackStart(tr, proc)
		return terminalErr
	}
	d.started = true
	d.mu.Unlock()
	return nil
}

func (d *Driver) startFailure(tr *jsonrpc.Transport, proc *process.ManagedProcess, cause error) error {
	closed := d.isClosed()
	d.rollbackStart(tr, proc)
	if closed {
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	return driverutil.TerminalError(driverName, "Start", cause)
}

func (d *Driver) rollbackStart(tr *jsonrpc.Transport, proc *process.ManagedProcess) {
	d.mu.Lock()
	opCancel := d.opCancel
	d.opCancel = nil
	d.proc = nil
	d.tr = nil
	d.client = nil
	d.mu.Unlock()
	if opCancel != nil {
		opCancel()
	}
	if tr != nil {
		_ = tr.Close()
	}
	if proc != nil {
		_ = proc.Stop(context.Background())
	}
}

func (d *Driver) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// Close stops the managed process and terminates active streams.
func (d *Driver) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.started = false
	tr := d.tr
	proc := d.proc
	opCancel := d.opCancel
	d.opCancel = nil
	d.proc = nil
	d.tr = nil
	d.client = nil
	active := make([]*turn, 0, len(d.active))
	for _, turn := range d.active {
		active = append(active, turn)
	}
	d.active = make(map[string]*turn)
	d.bySession = make(map[string]*turn)
	d.pendingApprovals = make(map[string]*pendingApproval)
	d.pendingQuestions = make(map[string]*pendingQuestion)
	d.early = make(map[string][]codexrpc.Notification)
	d.earlyApprovals = nil
	d.earlyQuestions = nil
	d.mu.Unlock()

	if opCancel != nil {
		opCancel()
	}
	for _, turn := range active {
		turn.markClosed()
		_ = turn.queue.Close()
	}
	var firstErr error
	if tr != nil {
		if err := tr.Close(); err != nil && !errors.Is(err, jsonrpc.ErrClosed) {
			firstErr = err
		}
	}
	if proc != nil {
		if err := proc.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// CreateSession starts a new Codex thread.
func (d *Driver) CreateSession(ctx context.Context, req core.CreateSessionRequest) (core.Session, error) {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "CreateSession", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return core.Session{}, stateErr
	}
	threadID, err := client.ThreadStart(ctx, req.WorkDir, req.Model, req.Options)
	if err != nil {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindNativeFailure, err)
	}
	if threadID == "" {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindInternal, errors.New("empty thread id"))
	}
	session := core.Session{
		ID:       threadID,
		Driver:   driverName,
		WorkDir:  req.WorkDir,
		Model:    req.Model,
		Metadata: map[string]string{},
	}
	d.mu.Lock()
	d.sessions[threadID] = session
	d.mu.Unlock()
	return session, nil
}

// ResumeSession resumes an existing Codex thread.
func (d *Driver) ResumeSession(ctx context.Context, req core.ResumeSessionRequest) (core.Session, error) {
	d.mu.Lock()
	stateErr := driverutil.StateError(driverName, "ResumeSession", d.started, d.closed)
	client := d.client
	d.mu.Unlock()
	if stateErr != nil {
		return core.Session{}, stateErr
	}
	threadID, err := client.ThreadResume(ctx, req.SessionID, req.WorkDir)
	if err != nil {
		if isSessionNotFound(err) {
			return core.Session{}, driverutil.NotFoundError(driverName, "ResumeSession", core.ErrSessionNotFound, err)
		}
		return core.Session{}, driverutil.OperationError(driverName, "ResumeSession", core.KindNativeFailure, err)
	}
	if threadID == "" {
		threadID = req.SessionID
	}
	session := core.Session{ID: threadID, Driver: driverName, WorkDir: req.WorkDir, Metadata: map[string]string{}}
	d.mu.Lock()
	if stored, ok := d.sessions[threadID]; ok {
		session = stored
		if req.WorkDir != "" {
			session.WorkDir = req.WorkDir
		}
	}
	d.sessions[threadID] = session
	d.mu.Unlock()
	return session, nil
}

// Send starts a turn and returns a live event stream.
func (d *Driver) Send(ctx context.Context, req core.SendRequest) (core.Stream, error) {
	d.mu.Lock()
	if err := driverutil.StateError(driverName, "Send", d.started, d.closed); err != nil {
		d.mu.Unlock()
		return nil, err
	}
	client := d.client
	if _, ok := d.sessions[req.SessionID]; !ok {
		d.mu.Unlock()
		return nil, driverutil.NotFoundError(driverName, "Send", core.ErrSessionNotFound, nil)
	}
	if _, busy := d.bySession[req.SessionID]; busy {
		d.mu.Unlock()
		return nil, core.WrapError(core.ErrSessionBusy, core.KindNativeRejection, driverName, "Send")
	}
	d.pendingStarts++
	d.mu.Unlock()

	nativeTurnID, err := client.TurnStart(ctx, req.SessionID, req.Prompt, req.Model, req.Effort)
	if err != nil {
		d.mu.Lock()
		d.pendingStarts--
		d.mu.Unlock()
		return nil, driverutil.OperationError(driverName, "Send", core.KindNativeFailure, err)
	}

	if nativeTurnID == "" {
		d.mu.Lock()
		d.nextTurn++
		nativeTurnID = fmt.Sprintf("turn-%d", d.nextTurn)
		d.mu.Unlock()
	}
	turn := newTurn(d, nativeTurnID, req.SessionID)
	turn.gate.Lock()
	d.mu.Lock()
	if d.closed {
		d.pendingStarts--
		d.mu.Unlock()
		turn.gate.Unlock()
		return nil, core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Send")
	}
	if d.terminalErr != nil {
		d.pendingStarts--
		terminalErr := d.terminalErr
		d.mu.Unlock()
		turn.gate.Unlock()
		return nil, terminalErr
	}
	d.active[turn.id] = turn
	d.bySession[req.SessionID] = turn
	early := d.early[turn.id]
	delete(d.early, turn.id)
	earlyApprovals := takeEarlyApprovals(d, turn)
	earlyQuestions := takeEarlyQuestions(d, turn)
	d.pendingStarts--
	d.mu.Unlock()
	turn.emitEvent(core.EventTurnStarted, nil)
	for _, notification := range early {
		d.handleNotificationForTurn(turn, notification)
	}
	for _, request := range earlyApprovals {
		d.storeAndEmitApproval(turn, request)
	}
	for _, request := range earlyQuestions {
		d.storeAndEmitQuestion(turn, request)
	}
	turn.gate.Unlock()
	return &codexStream{driver: d, turn: turn}, nil
}

// CancelTurn requests cancellation of an active turn.
func (d *Driver) CancelTurn(ctx context.Context, sessionID, turnID string) error {
	d.mu.Lock()
	if err := driverutil.StateError(driverName, "CancelTurn", d.started, d.closed); err != nil {
		d.mu.Unlock()
		return err
	}
	client := d.client
	turn, ok := d.active[turnID]
	if !ok || turn.sessionID != sessionID {
		d.mu.Unlock()
		return core.WrapError(core.ErrTurnNotActive, core.KindNativeRejection, driverName, "CancelTurn")
	}
	d.mu.Unlock()
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		err := client.TurnInterrupt(ctx, sessionID, turnID)
		if err == nil {
			return nil
		}
		if !noActiveTurnError(err) || time.Now().After(deadline) {
			return driverutil.OperationError(driverName, "CancelTurn", core.KindNativeFailure, err)
		}
		select {
		case <-ctx.Done():
			return driverutil.OperationError(driverName, "CancelTurn", core.KindNativeFailure, ctx.Err())
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func noActiveTurnError(err error) bool {
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	return strings.Contains(strings.ToLower(rpcErr.Message), "no active turn")
}

func nativeDecisionFor(decision core.ApprovalDecision) (string, bool) {
	switch decision {
	case core.ApprovalAllow:
		return "accept", true
	case core.ApprovalDeny:
		return "decline", true
	case core.ApprovalAlways:
		return "acceptForSession", true
	default:
		return "", false
	}
}

// AnswerApproval replies to a pending Codex approval request strictly using
// the offered decisions.
func (d *Driver) AnswerApproval(ctx context.Context, ans core.ApprovalAnswer) error {
	d.mu.Lock()
	if err := driverutil.StateError(driverName, "AnswerApproval", d.started, d.closed); err != nil {
		d.mu.Unlock()
		return err
	}
	pending, ok := d.pendingApprovals[ans.RequestID]
	client := d.client
	if !ok {
		d.mu.Unlock()
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, driverName, "AnswerApproval")
	}
	native, valid := nativeDecisionFor(ans.Decision)
	if !valid {
		d.mu.Unlock()
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, driverName, "AnswerApproval")
	}
	if !pending.available[lowerDecision(native)] {
		d.mu.Unlock()
		return core.Unsupported(driverName, "AnswerApproval")
	}
	delete(d.pendingApprovals, ans.RequestID)
	d.mu.Unlock()

	if err := client.Respond(pending.rawID, map[string]any{"decision": native}); err != nil {
		return driverutil.OperationError(driverName, "AnswerApproval", core.KindUnavailable, err)
	}
	return nil
}

func lowerDecision(value string) string {
	lower := make([]byte, len(value))
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		lower[i] = ch
	}
	return string(lower)
}

// AnswerQuestion replies to a pending requestUserInput request.
func (d *Driver) AnswerQuestion(ctx context.Context, ans core.QuestionAnswer) error {
	d.mu.Lock()
	if err := driverutil.StateError(driverName, "AnswerQuestion", d.started, d.closed); err != nil {
		d.mu.Unlock()
		return err
	}
	pending, ok := d.pendingQuestions[ans.RequestID]
	client := d.client
	if !ok {
		d.mu.Unlock()
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, driverName, "AnswerQuestion")
	}
	delete(d.pendingQuestions, ans.RequestID)
	d.mu.Unlock()
	if err := client.Respond(pending.rawID, map[string]any{"answers": ans.Answers}); err != nil {
		return driverutil.OperationError(driverName, "AnswerQuestion", core.KindUnavailable, err)
	}
	return nil
}

type codexStream struct {
	driver *Driver
	turn   *turn
}

func (s *codexStream) Next(ctx context.Context) (core.Event, error) {
	return s.turn.queue.Next(ctx)
}

func (s *codexStream) Close() error {
	return s.driver.closeStream(s.turn)
}

func (d *Driver) closeStream(turn *turn) error {
	turn.mu.Lock()
	alreadyTerminal := turn.terminal
	turn.closed = true
	turn.mu.Unlock()
	d.detachTurn(turn)
	if !alreadyTerminal {
		client := d.currentClient()
		if client != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = client.TurnInterrupt(ctx, turn.sessionID, turn.id)
			cancel()
		}
	}
	return turn.queue.Close()
}

func (d *Driver) currentClient() *codexrpc.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client
}
