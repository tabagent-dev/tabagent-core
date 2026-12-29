// Package pi implements a core.Driver for the Pi CLI native RPC mode.
package pi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/pirpc"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

const driverName = "pi"

// Config configures how the Pi RPC process is launched.
type Config struct {
	Binary         string
	Args           []string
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

// Driver implements core.Driver and the optional ports for Pi.
type Driver struct {
	cfg Config

	startMu          sync.Mutex
	mu               sync.Mutex
	started          bool
	closed           bool
	proc             *process.ManagedProcess
	client           *pirpc.Client
	opCtx            context.Context
	opCancel         context.CancelFunc
	sessions         map[string]core.Session
	sessionOrder     []string
	sessionPaths     map[string]string
	activeSessionID  string
	active           map[string]*turn
	bySession        map[string]*turn
	pendingApprovals map[string]*pendingApproval
	pendingQuestions map[string]*pendingQuestion
	models           []pirpc.ModelInfo
	currentModel     string
	settings         map[string]map[string]any
	nextTurn         int64
	terminalErr      error
}

// New creates a Pi RPC driver.
func New(cfg Config) *Driver {
	return &Driver{
		cfg:              cfg,
		sessions:         make(map[string]core.Session),
		sessionPaths:     make(map[string]string),
		active:           make(map[string]*turn),
		bySession:        make(map[string]*turn),
		pendingApprovals: make(map[string]*pendingApproval),
		pendingQuestions: make(map[string]*pendingQuestion),
		settings:         make(map[string]map[string]any),
	}
}

// Name returns the driver name.
func (d *Driver) Name() string { return driverName }

// Declaration returns the truthful Pi capability declaration.
func (d *Driver) Declaration() core.CapabilityDeclaration {
	return core.CapabilityDeclaration{
		Driver:  driverName,
		Version: "0.1.0",
		Features: []core.Feature{
			core.FeatureStreaming,
			core.FeatureReasoningSummary,
			core.FeatureToolEvents,
			core.FeatureApprovals,
			core.FeatureQuestions,
			core.FeatureInterrupt,
			core.FeatureSessionCatalog,
			core.FeatureSessionRename,
			core.FeatureHistory,
			core.FeatureModels,
			core.FeatureSkills,
			core.FeatureSettings,
		},
		RuntimePrerequisites: []string{"Pi CLI"},
	}
}

func (d *Driver) stateError(operation string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return driverutil.StateError(driverName, operation, d.started, d.closed)
}

func (d *Driver) processSpec() process.Spec {
	binary := d.cfg.Binary
	if binary == "" {
		binary = "pi"
	}
	args := append([]string(nil), d.cfg.Args...)
	if len(args) == 0 {
		args = []string{"--mode", "rpc"}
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

// Start launches pi --mode rpc and probes model availability as readiness.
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
		return d.startFailure(nil, nil, err)
	}

	proc, err := process.Start(opCtx, d.processSpec())
	if err != nil {
		return d.startFailure(nil, nil, err)
	}
	client := pirpc.NewClient(proc)
	client.SetEventHandler(d.onEvent)
	client.SetUIRequestHandler(d.onUIRequest)
	client.SetTerminalHandler(d.onTerminal)

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		d.rollbackStart(client, proc)
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	d.proc = proc
	d.client = client
	d.mu.Unlock()

	models, err := client.GetAvailableModels(startCtx)
	if err != nil {
		return d.startFailure(client, proc, err)
	}
	if err := startCtx.Err(); err != nil {
		return d.startFailure(client, proc, err)
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		d.rollbackStart(client, proc)
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	if d.terminalErr != nil {
		terminalErr := d.terminalErr
		d.mu.Unlock()
		d.rollbackStart(client, proc)
		return terminalErr
	}
	d.models = models
	d.started = true
	d.mu.Unlock()
	return nil
}

func (d *Driver) startFailure(client *pirpc.Client, proc *process.ManagedProcess, cause error) error {
	closed := d.isClosed()
	d.rollbackStart(client, proc)
	if closed {
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	return driverutil.TerminalError(driverName, "Start", cause)
}

func (d *Driver) rollbackStart(client *pirpc.Client, proc *process.ManagedProcess) {
	d.mu.Lock()
	opCancel := d.opCancel
	d.opCtx = nil
	d.opCancel = nil
	d.proc = nil
	d.client = nil
	d.mu.Unlock()
	if opCancel != nil {
		opCancel()
	}
	if client != nil {
		_ = client.Close()
	} else if proc != nil {
		_ = proc.Stop(context.Background())
	}
}

func (d *Driver) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// Close stops the managed Pi process and terminates active streams.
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
	client := d.client
	opCancel := d.opCancel
	d.opCtx = nil
	d.opCancel = nil
	d.proc = nil
	d.client = nil
	active := make([]*turn, 0, len(d.active))
	for _, target := range d.active {
		active = append(active, target)
	}
	d.active = make(map[string]*turn)
	d.bySession = make(map[string]*turn)
	d.pendingApprovals = make(map[string]*pendingApproval)
	d.pendingQuestions = make(map[string]*pendingQuestion)
	d.mu.Unlock()

	if opCancel != nil {
		opCancel()
	}
	for _, target := range active {
		target.markClosed()
		_ = target.queue.Close()
	}
	var firstErr error
	if client != nil {
		if err := client.CloseWithContext(ctx); err != nil && !errors.Is(err, pirpc.ErrClosed) {
			firstErr = err
		}
	}
	return firstErr
}

func splitModel(value string) (string, string) {
	trimmed := strings.TrimSpace(value)
	if before, after, found := strings.Cut(trimmed, "/"); found {
		return before, after
	}
	return "", trimmed
}

func modelDisplay(provider, modelID string) string {
	if provider == "" {
		return modelID
	}
	return provider + "/" + modelID
}

func stateModelDisplay(state pirpc.SessionState) string {
	if state.Model == nil {
		return ""
	}
	return modelDisplay(state.Model.Provider, state.Model.ID)
}

func (d *Driver) storeSession(session core.Session, path string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.sessions[session.ID]; !exists {
		d.sessionOrder = append(d.sessionOrder, session.ID)
	}
	d.sessions[session.ID] = session
	if path != "" {
		d.sessionPaths[session.ID] = path
	}
	d.activeSessionID = session.ID
}

func (d *Driver) setModelForCreate(ctx context.Context, client *pirpc.Client, model string, options map[string]any) error {
	if model != "" {
		provider, modelID := splitModel(model)
		if err := client.SetModel(ctx, provider, modelID); err != nil {
			return err
		}
	}
	level := firstStringValue(options, "thinkingLevel", "thinking_level", "effort")
	if level != "" {
		if err := client.SetThinkingLevel(ctx, level); err != nil {
			return err
		}
	}
	return nil
}

// CreateSession creates a fresh Pi session.
func (d *Driver) CreateSession(ctx context.Context, req core.CreateSessionRequest) (core.Session, error) {
	if err := d.stateError("CreateSession"); err != nil {
		return core.Session{}, err
	}
	client := d.currentClient()
	if err := client.NewSession(ctx); err != nil {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindNativeFailure, err)
	}
	if err := d.setModelForCreate(ctx, client, req.Model, req.Options); err != nil {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindNativeFailure, err)
	}
	state, err := client.GetState(ctx)
	if err != nil {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindNativeFailure, err)
	}
	if state.SessionID == "" {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindInternal, errors.New("empty pi session id"))
	}
	model := req.Model
	if model == "" {
		model = stateModelDisplay(state)
	}
	session := core.Session{
		ID:       state.SessionID,
		Driver:   driverName,
		WorkDir:  req.WorkDir,
		Model:    model,
		Metadata: map[string]string{},
	}
	if state.SessionFile != "" {
		session.Metadata["sessionFile"] = state.SessionFile
	}
	if state.SessionName != "" {
		session.Metadata["title"] = state.SessionName
	}
	if state.ThinkingLevel != "" {
		session.Metadata["thinkingLevel"] = state.ThinkingLevel
	}
	d.storeSession(session, state.SessionFile)
	if model != "" {
		d.mu.Lock()
		d.currentModel = model
		d.mu.Unlock()
	}
	return session, nil
}

// ResumeSession switches to an existing Pi session.
func (d *Driver) ResumeSession(ctx context.Context, req core.ResumeSessionRequest) (core.Session, error) {
	if err := d.stateError("ResumeSession"); err != nil {
		return core.Session{}, err
	}
	path, err := d.resolveSessionPath(req.SessionID)
	if err != nil {
		return core.Session{}, driverutil.NotFoundError(driverName, "ResumeSession", core.ErrSessionNotFound, err)
	}
	client := d.currentClient()
	if err := client.SwitchSession(ctx, path); err != nil {
		if pirpc.IsNotFound(err) {
			return core.Session{}, driverutil.NotFoundError(driverName, "ResumeSession", core.ErrSessionNotFound, err)
		}
		return core.Session{}, driverutil.OperationError(driverName, "ResumeSession", core.KindNativeFailure, err)
	}
	state, err := client.GetState(ctx)
	if err != nil {
		return core.Session{}, driverutil.OperationError(driverName, "ResumeSession", core.KindNativeFailure, err)
	}
	sessionID := firstNonEmpty(state.SessionID, req.SessionID)
	d.mu.Lock()
	session, ok := d.sessions[sessionID]
	d.mu.Unlock()
	if !ok {
		session = core.Session{ID: sessionID, Driver: driverName, Metadata: map[string]string{}}
	}
	if req.WorkDir != "" {
		session.WorkDir = req.WorkDir
	}
	if state.SessionFile != "" {
		session.Metadata["sessionFile"] = state.SessionFile
	}
	if model := stateModelDisplay(state); model != "" {
		session.Model = model
	}
	if state.SessionName != "" {
		session.Metadata["title"] = state.SessionName
	}
	if state.ThinkingLevel != "" {
		session.Metadata["thinkingLevel"] = state.ThinkingLevel
	}
	d.storeSession(session, firstNonEmpty(state.SessionFile, path))
	return session, nil
}

func (d *Driver) ensureActiveSession(ctx context.Context, sessionID string) error {
	d.mu.Lock()
	activeID := d.activeSessionID
	path := d.sessionPaths[sessionID]
	d.mu.Unlock()
	if activeID == sessionID {
		return nil
	}
	if path == "" {
		return errors.New("session is not active")
	}
	if err := d.currentClient().SwitchSession(ctx, path); err != nil {
		return err
	}
	d.mu.Lock()
	d.activeSessionID = sessionID
	d.mu.Unlock()
	return nil
}

func (d *Driver) applySendSelection(ctx context.Context, req core.SendRequest) error {
	client := d.currentClient()
	if req.Model != "" {
		provider, modelID := splitModel(req.Model)
		if err := client.SetModel(ctx, provider, modelID); err != nil {
			return err
		}
		d.mu.Lock()
		d.currentModel = req.Model
		d.mu.Unlock()
	}
	if req.Effort != "" {
		if err := client.SetThinkingLevel(ctx, req.Effort); err != nil {
			return err
		}
	}
	return nil
}

// Send submits a prompt and returns the event stream.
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

	if err := d.ensureActiveSession(ctx, req.SessionID); err != nil {
		d.failTurn(target, driverutil.OperationError(driverName, "Send", core.KindNativeFailure, err))
		return nil, driverutil.OperationError(driverName, "Send", core.KindNativeFailure, err)
	}
	if err := d.applySendSelection(ctx, req); err != nil {
		wrapped := driverutil.OperationError(driverName, "Send", core.KindNativeFailure, err)
		d.failTurn(target, wrapped)
		return nil, wrapped
	}
	target.emitEvent(core.EventTurnStarted, nil)
	if _, err := client.Prompt(ctx, req.Prompt, nil); err != nil {
		wrapped := promptError(err)
		d.failTurn(target, wrapped)
		return nil, wrapped
	}
	return &piStream{driver: d, turn: target}, nil
}

func (d *Driver) currentClient() *pirpc.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client
}

func (d *Driver) activeTurn() *turn {
	d.mu.Lock()
	defer d.mu.Unlock()
	if target := d.bySession[d.activeSessionID]; target != nil {
		return target
	}
	for _, target := range d.active {
		return target
	}
	return nil
}

// CancelTurn aborts the active Pi run.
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
	retrying := target.isRetrying()
	d.mu.Unlock()
	if retrying {
		_ = client.AbortRetry(ctx)
	}
	if err := client.Abort(ctx); err != nil {
		return driverutil.OperationError(driverName, "CancelTurn", core.KindUnavailable, err)
	}
	return nil
}

// AnswerApproval resolves a pending Pi confirm dialog strictly without
// downgrading unsupported decisions.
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
	confirmed := ans.Decision == core.ApprovalAllow
	if err := client.RespondUI(ctx, ans.RequestID, map[string]any{"confirmed": confirmed}); err != nil {
		return driverutil.OperationError(driverName, "AnswerApproval", core.KindUnavailable, err)
	}
	d.mu.Lock()
	delete(d.pendingApprovals, ans.RequestID)
	d.mu.Unlock()
	return nil
}

func firstAnswerValue(answers map[string][]string) string {
	for _, values := range answers {
		if len(values) > 0 && values[0] != "" {
			return values[0]
		}
	}
	return ""
}

// AnswerQuestion resolves a pending Pi select/input dialog.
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
	value := firstAnswerValue(ans.Answers)
	if err := client.RespondUI(ctx, ans.RequestID, map[string]any{"value": value}); err != nil {
		return driverutil.OperationError(driverName, "AnswerQuestion", core.KindUnavailable, err)
	}
	d.mu.Lock()
	delete(d.pendingQuestions, ans.RequestID)
	d.mu.Unlock()
	return nil
}

type piStream struct {
	driver *Driver
	turn   *turn
}

func (s *piStream) Next(ctx context.Context) (core.Event, error) {
	return s.turn.queue.Next(ctx)
}

func (s *piStream) Close() error {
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
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = client.Abort(ctx)
			cancel()
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
