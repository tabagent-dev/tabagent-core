// Package claude implements a core.Driver for the Claude Agent SDK through an
// isolated Node.js bridge subprocess. Other SDK drivers remain pure Go.
package claude

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/claudebridge"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

const driverName = "claude"

// Config configures how the Claude SDK bridge subprocess is launched.
type Config struct {
	NodeBinary     string
	SDKPath        string
	CLIBinary      string
	BridgeCommand  string
	BridgeArgs     []string
	WorkDir        string
	Env            []string
	GracePeriod    time.Duration
	MaxStderrBytes int
}

type pendingApproval struct {
	available map[core.ApprovalDecision]bool
	turnID    string
}

type pendingQuestion struct {
	turnID string
}

// Driver implements core.Driver and the optional ports for Claude.
type Driver struct {
	cfg Config

	startMu          sync.Mutex
	mu               sync.Mutex
	started          bool
	closed           bool
	proc             *process.ManagedProcess
	tr               *jsonrpc.Transport
	client           *claudebridge.Client
	scriptPath       string
	opCtx            context.Context
	opCancel         context.CancelFunc
	sessions         map[string]core.Session
	active           map[string]*turn
	bySession        map[string]*turn
	pendingApprovals map[string]*pendingApproval
	pendingQuestions map[string]*pendingQuestion
	nextTurn         int64
	terminalErr      error
}

// New creates a Claude bridge driver.
func New(cfg Config) *Driver {
	return &Driver{
		cfg:              cfg,
		sessions:         make(map[string]core.Session),
		active:           make(map[string]*turn),
		bySession:        make(map[string]*turn),
		pendingApprovals: make(map[string]*pendingApproval),
		pendingQuestions: make(map[string]*pendingQuestion),
	}
}

// Name returns the driver name.
func (d *Driver) Name() string { return driverName }

// Declaration returns the truthful Claude capability declaration.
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
			core.FeatureHistory,
			core.FeatureModels,
			core.FeatureSettings,
		},
		RuntimePrerequisites: []string{"Node.js >= 18.14.0", "@anthropic-ai/claude-agent-sdk"},
	}
}

func (d *Driver) stateError(operation string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return driverutil.StateError(driverName, operation, d.started, d.closed)
}

func (d *Driver) buildSpec() (process.Spec, string, error) {
	spec := process.Spec{
		WorkDir:        d.cfg.WorkDir,
		Env:            d.cfg.Env,
		GracePeriod:    d.cfg.GracePeriod,
		MaxStderrBytes: d.cfg.MaxStderrBytes,
	}
	if d.cfg.BridgeCommand != "" {
		spec.Command = d.cfg.BridgeCommand
		spec.Args = append([]string(nil), d.cfg.BridgeArgs...)
		return spec, "", nil
	}
	node := d.cfg.NodeBinary
	if node == "" {
		node = "node"
	}
	scriptFile, err := os.CreateTemp("", "tabagent-claude-bridge-*.mjs")
	if err != nil {
		return process.Spec{}, "", fmt.Errorf("write bridge script: %w", err)
	}
	scriptPath := scriptFile.Name()
	if _, err := scriptFile.Write(claudebridge.Script()); err != nil {
		_ = scriptFile.Close()
		_ = os.Remove(scriptPath)
		return process.Spec{}, "", fmt.Errorf("write bridge script: %w", err)
	}
	if err := scriptFile.Close(); err != nil {
		_ = os.Remove(scriptPath)
		return process.Spec{}, "", fmt.Errorf("write bridge script: %w", err)
	}
	spec.Command = node
	spec.Args = []string{scriptPath, d.cfg.SDKPath, d.cfg.CLIBinary}
	return spec, scriptPath, nil
}

// Start launches the bridge subprocess and performs the initialize handshake.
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
	d.opCtx = opCtx
	d.opCancel = opCancel
	d.mu.Unlock()

	startCtx, stopStart := driverutil.LinkContext(ctx, opCtx)
	defer stopStart()
	if err := startCtx.Err(); err != nil {
		return d.startFailure(nil, nil, "", err)
	}
	spec, scriptPath, err := d.buildSpec()
	if err != nil {
		return d.startFailure(nil, nil, "", err)
	}
	proc, err := process.Start(opCtx, spec)
	if err != nil {
		return d.startFailure(nil, nil, scriptPath, err)
	}
	tr := jsonrpc.NewProcess(proc)
	client := claudebridge.NewClient(tr)
	client.SetEventHandler(d.onEvent)
	tr.SetTerminalHandler(d.onTerminal)

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = d.rollbackStart(tr, proc)
		removeScript(scriptPath)
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	d.proc = proc
	d.tr = tr
	d.client = client
	d.mu.Unlock()

	if _, err := client.Initialize(startCtx); err != nil {
		return d.startFailure(tr, proc, scriptPath, err)
	}
	if err := startCtx.Err(); err != nil {
		return d.startFailure(tr, proc, scriptPath, err)
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = d.rollbackStart(tr, proc)
		removeScript(scriptPath)
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	if d.terminalErr != nil {
		terminalErr := d.terminalErr
		d.mu.Unlock()
		_ = d.rollbackStart(tr, proc)
		removeScript(scriptPath)
		return terminalErr
	}
	d.scriptPath = scriptPath
	d.started = true
	d.mu.Unlock()
	return nil
}

func (d *Driver) startFailure(tr *jsonrpc.Transport, proc *process.ManagedProcess, scriptPath string, cause error) error {
	closed := d.isClosed()
	cleanupErr := d.rollbackStart(tr, proc)
	removeScript(scriptPath)
	if closed {
		return core.WrapError(errors.Join(core.ErrDriverClosed, cleanupErr), core.KindUnavailable, driverName, "Start")
	}
	if cleanupErr != nil {
		cause = errors.Join(cause, cleanupErr)
	}
	return driverutil.TerminalError(driverName, "Start", cause)
}

func removeScript(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}

func (d *Driver) rollbackStart(tr *jsonrpc.Transport, proc *process.ManagedProcess) error {
	d.mu.Lock()
	opCancel := d.opCancel
	d.opCtx = nil
	d.opCancel = nil
	d.proc = nil
	d.tr = nil
	d.client = nil
	d.mu.Unlock()
	if opCancel != nil {
		opCancel()
	}
	var errs []error
	if proc != nil {
		if err := closeIgnoringClosed(proc.Stdin()); err != nil {
			errs = append(errs, fmt.Errorf("close bridge stdin: %w", err))
		}
	}
	if tr != nil {
		if err := tr.Close(); err != nil && !errors.Is(err, jsonrpc.ErrClosed) {
			errs = append(errs, fmt.Errorf("close bridge transport: %w", err))
		}
	}
	if proc != nil {
		if err := proc.Stop(context.Background()); err != nil {
			errs = append(errs, fmt.Errorf("stop bridge process: %w", err))
		}
	}
	return errors.Join(errs...)
}

func closeIgnoringClosed(closer io.Closer) error {
	if closer == nil {
		return nil
	}
	if err := closer.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

func (d *Driver) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// Close shuts down the bridge without leaving a script file or process behind.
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
	client := d.client
	scriptPath := d.scriptPath
	opCancel := d.opCancel
	d.opCtx = nil
	d.opCancel = nil
	d.proc = nil
	d.tr = nil
	d.client = nil
	d.scriptPath = ""
	active := make([]*turn, 0, len(d.active))
	for _, target := range d.active {
		active = append(active, target)
	}
	d.active = make(map[string]*turn)
	d.bySession = make(map[string]*turn)
	d.pendingApprovals = make(map[string]*pendingApproval)
	d.pendingQuestions = make(map[string]*pendingQuestion)
	d.mu.Unlock()

	defer removeScript(scriptPath)
	for _, target := range active {
		target.markClosed()
		_ = target.queue.Close()
	}
	var firstErr error
	if client != nil && tr != nil {
		closeCtx, cancel := context.WithTimeout(ctx, time.Second)
		_ = client.Close(closeCtx)
		cancel()
	}
	if opCancel != nil {
		opCancel()
	}
	if tr != nil {
		if err := tr.Close(); err != nil && !errors.Is(err, jsonrpc.ErrClosed) && firstErr == nil {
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

// CreateSession creates a new bridge session.
func (d *Driver) CreateSession(ctx context.Context, req core.CreateSessionRequest) (core.Session, error) {
	if err := d.stateError("CreateSession"); err != nil {
		return core.Session{}, err
	}
	client := d.currentClient()
	session, err := client.CreateSession(ctx, req.WorkDir, req.Model, req.Options)
	if err != nil {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindNativeFailure, err)
	}
	if session.SessionID == "" {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindInternal, errors.New("empty bridge session id"))
	}
	coreSession := core.Session{
		ID:       session.SessionID,
		Driver:   driverName,
		WorkDir:  firstNonEmpty(session.WorkDir, req.WorkDir),
		Model:    firstNonEmpty(session.Model, req.Model),
		Metadata: metadataOrEmpty(session.Metadata),
	}
	d.mu.Lock()
	d.sessions[coreSession.ID] = coreSession
	d.mu.Unlock()
	return coreSession, nil
}

func metadataOrEmpty(metadata map[string]string) map[string]string {
	if metadata == nil {
		return map[string]string{}
	}
	return metadata
}

func (d *Driver) currentClient() *claudebridge.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client
}

// ResumeSession resumes an existing bridge session.
func (d *Driver) ResumeSession(ctx context.Context, req core.ResumeSessionRequest) (core.Session, error) {
	if err := d.stateError("ResumeSession"); err != nil {
		return core.Session{}, err
	}
	client := d.currentClient()
	session, err := client.ResumeSession(ctx, req.SessionID, req.WorkDir)
	if err != nil {
		if claudebridge.IsSessionNotFound(err) {
			return core.Session{}, driverutil.NotFoundError(driverName, "ResumeSession", core.ErrSessionNotFound, err)
		}
		return core.Session{}, driverutil.OperationError(driverName, "ResumeSession", core.KindNativeFailure, err)
	}
	sessionID := firstNonEmpty(session.SessionID, req.SessionID)
	d.mu.Lock()
	coreSession, ok := d.sessions[sessionID]
	if !ok {
		coreSession = core.Session{ID: sessionID, Driver: driverName, Metadata: map[string]string{}}
	}
	if req.WorkDir != "" {
		coreSession.WorkDir = req.WorkDir
	} else if coreSession.WorkDir == "" {
		coreSession.WorkDir = session.WorkDir
	}
	if session.Model != "" {
		coreSession.Model = session.Model
	}
	d.sessions[sessionID] = coreSession
	d.mu.Unlock()
	return coreSession, nil
}

// Send submits a streaming turn to the bridge.
func (d *Driver) Send(ctx context.Context, req core.SendRequest) (core.Stream, error) {
	d.mu.Lock()
	if err := driverutil.StateError(driverName, "Send", d.started, d.closed); err != nil {
		d.mu.Unlock()
		return nil, err
	}
	if d.terminalErr != nil {
		terminalErr := d.terminalErr
		d.mu.Unlock()
		return nil, terminalErr
	}
	if _, ok := d.sessions[req.SessionID]; !ok {
		d.mu.Unlock()
		return nil, driverutil.NotFoundError(driverName, "Send", core.ErrSessionNotFound, nil)
	}
	if _, busy := d.bySession[req.SessionID]; busy {
		d.mu.Unlock()
		return nil, core.WrapError(core.ErrSessionBusy, core.KindNativeRejection, driverName, "Send")
	}
	d.nextTurn++
	turnID := fmt.Sprintf("turn-%d", d.nextTurn)
	target := newTurn(d, turnID, req.SessionID)
	d.active[turnID] = target
	d.bySession[req.SessionID] = target
	client := d.client
	d.mu.Unlock()

	target.emitEvent(core.EventTurnStarted, nil)
	params := claudebridge.SendParams{
		SessionID: req.SessionID,
		TurnID:    turnID,
		Prompt:    req.Prompt,
		Model:     req.Model,
		Effort:    req.Effort,
		Metadata:  req.Metadata,
	}
	if _, err := client.Send(ctx, params); err != nil {
		wrapped := sendError(err)
		target.gate.Lock()
		d.failTurn(target, wrapped)
		target.gate.Unlock()
		return nil, wrapped
	}
	return &claudeStream{driver: d, turn: target}, nil
}

func sendError(err error) error {
	var rpcErr *jsonrpc.RPCError
	if errors.As(err, &rpcErr) {
		return driverutil.OperationError(driverName, "Send", core.KindNativeFailure, err)
	}
	return driverutil.TerminalError(driverName, "Send", err)
}

// CancelTurn cancels an active bridge turn.
func (d *Driver) CancelTurn(ctx context.Context, sessionID, turnID string) error {
	d.mu.Lock()
	if err := driverutil.StateError(driverName, "CancelTurn", d.started, d.closed); err != nil {
		d.mu.Unlock()
		return err
	}
	client := d.client
	target, ok := d.active[turnID]
	if !ok || target.sessionID != sessionID {
		d.mu.Unlock()
		return core.WrapError(core.ErrTurnNotActive, core.KindNativeRejection, driverName, "CancelTurn")
	}
	d.mu.Unlock()
	if err := client.Cancel(ctx, sessionID, turnID); err != nil {
		return driverutil.OperationError(driverName, "CancelTurn", core.KindUnavailable, err)
	}
	return nil
}

// AnswerApproval resolves a pending approval strictly without downgrading.
func (d *Driver) AnswerApproval(ctx context.Context, ans core.ApprovalAnswer) error {
	if err := d.stateError("AnswerApproval"); err != nil {
		return err
	}
	d.mu.Lock()
	pending, ok := d.pendingApprovals[ans.RequestID]
	client := d.client
	d.mu.Unlock()
	if !ok {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, driverName, "AnswerApproval")
	}
	if !pending.available[ans.Decision] {
		return core.Unsupported(driverName, "AnswerApproval")
	}
	decision := wireDecision(ans.Decision)
	if decision == "" {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, driverName, "AnswerApproval")
	}
	if err := client.PermissionDecision(ctx, ans.RequestID, decision); err != nil {
		return driverutil.OperationError(driverName, "AnswerApproval", core.KindUnavailable, err)
	}
	d.mu.Lock()
	delete(d.pendingApprovals, ans.RequestID)
	d.mu.Unlock()
	return nil
}

// AnswerQuestion resolves a pending question request.
func (d *Driver) AnswerQuestion(ctx context.Context, ans core.QuestionAnswer) error {
	if err := d.stateError("AnswerQuestion"); err != nil {
		return err
	}
	d.mu.Lock()
	_, ok := d.pendingQuestions[ans.RequestID]
	client := d.client
	d.mu.Unlock()
	if !ok {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, driverName, "AnswerQuestion")
	}
	if err := client.QuestionAnswer(ctx, ans.RequestID, ans.Answers); err != nil {
		return driverutil.OperationError(driverName, "AnswerQuestion", core.KindUnavailable, err)
	}
	d.mu.Lock()
	delete(d.pendingQuestions, ans.RequestID)
	d.mu.Unlock()
	return nil
}

type claudeStream struct {
	driver *Driver
	turn   *turn
}

func (s *claudeStream) Next(ctx context.Context) (core.Event, error) {
	return s.turn.queue.Next(ctx)
}

func (s *claudeStream) Close() error {
	return s.driver.closeStream(s.turn)
}

func (d *Driver) closeStream(target *turn) error {
	target.mu.Lock()
	alreadyTerminal := target.terminal
	target.closed = true
	target.mu.Unlock()
	d.detachTurn(target)
	_ = target.queue.Close()
	if !alreadyTerminal {
		client := d.currentClient()
		if client != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = client.Cancel(ctx, target.sessionID, target.id)
			cancel()
		}
	}
	return nil
}

func wireDecision(decision core.ApprovalDecision) string {
	switch decision {
	case core.ApprovalAllow:
		return "allow"
	case core.ApprovalDeny:
		return "deny"
	case core.ApprovalAlways:
		return "always"
	default:
		return ""
	}
}

func decisionFromWire(value string) (core.ApprovalDecision, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "allow", "allow_once", "accept":
		return core.ApprovalAllow, true
	case "deny", "reject", "reject_once", "decline":
		return core.ApprovalDeny, true
	case "always", "allow_always", "acceptforsession":
		return core.ApprovalAlways, true
	default:
		return "", false
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
