// Package grok implements a core.Driver for the Grok ACP runtime.
package grok

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

const driverName = "grok"

// Config configures how the Grok ACP process is launched.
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

	startMu      sync.Mutex
	mu           sync.Mutex
	started      bool
	closed       bool
	proc         *process.ManagedProcess
	tr           *jsonrpc.Transport
	client       *acp.Client
	sessions     map[string]core.Session
	active       map[string]*turn
	bySession    map[string]*turn
	models       []acp.ModelDescriptor
	currentModel string
	settings     map[string]map[string]any
	nextTurn     int64
	opCtx        context.Context
	opCancel     context.CancelFunc
	terminalErr  error
	turnWG       sync.WaitGroup
}

// New creates a Grok ACP driver.
func New(cfg Config) *Driver {
	return &Driver{
		cfg:       cfg,
		sessions:  make(map[string]core.Session),
		active:    make(map[string]*turn),
		bySession: make(map[string]*turn),
		settings:  make(map[string]map[string]any),
	}
}

// Name returns the driver name.
func (d *Driver) Name() string { return driverName }

// Declaration returns the truthful Grok capability declaration.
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
			core.FeatureInterrupt,
			core.FeatureSessionCatalog,
			core.FeatureHistory,
			core.FeatureModels,
			core.FeatureSkills,
			core.FeatureSettings,
		},
		RuntimePrerequisites: []string{"grok CLI"},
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
		binary = "grok"
	}
	args := append([]string(nil), d.cfg.Args...)
	if len(args) == 0 {
		args = []string{"--model", "grok-4.6", "--reasoning-effort", "medium", "acp"}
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

// Start launches grok acp and performs the initialize handshake.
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
	tr := jsonrpc.NewProcess(proc)
	client := acp.NewClient(tr, acp.ClientOptions{Driver: driverName})
	client.SetUpdateHandler(d.onUpdate)
	client.SetPermissionHandler(d.onPermission)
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

	initResult, err := client.Initialize(startCtx)
	if err != nil {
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
	d.models = append([]acp.ModelDescriptor(nil), initResult.Models...)
	d.currentModel = initResult.CurrentModelID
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
	if acp.IsAuthenticationRequired(cause) {
		return driverutil.AuthenticationRequiredError(driverName, "Start", cause)
	}
	return driverutil.TerminalError(driverName, "Start", cause)
}

func (d *Driver) rollbackStart(tr *jsonrpc.Transport, proc *process.ManagedProcess) {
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
	d.opCtx = nil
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
	d.turnWG.Wait()
	return firstErr
}

// CreateSession creates a new ACP session.
func (d *Driver) CreateSession(ctx context.Context, req core.CreateSessionRequest) (core.Session, error) {
	if err := d.stateError("CreateSession"); err != nil {
		return core.Session{}, err
	}
	client := d.currentClient()
	result, err := client.NewSession(ctx, req.WorkDir)
	if err != nil {
		return core.Session{}, driverutil.ACPError(driverName, "CreateSession", err)
	}
	if result.SessionID == "" {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindInternal, errors.New("empty acp session id"))
	}
	d.recordSessionCache(result)
	d.mu.Lock()
	model := req.Model
	if model == "" {
		model = d.currentModel
	}
	session := core.Session{
		ID:       result.SessionID,
		Driver:   driverName,
		WorkDir:  req.WorkDir,
		Model:    model,
		Metadata: map[string]string{},
	}
	d.sessions[session.ID] = session
	d.mu.Unlock()
	return session, nil
}

func (d *Driver) recordSessionCache(result acp.SessionResult) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(result.Models) > 0 {
		d.models = append([]acp.ModelDescriptor(nil), result.Models...)
	}
	if result.CurrentModelID != "" {
		d.currentModel = result.CurrentModelID
	}
}

// ResumeSession loads an existing ACP session.
func (d *Driver) ResumeSession(ctx context.Context, req core.ResumeSessionRequest) (core.Session, error) {
	if err := d.stateError("ResumeSession"); err != nil {
		return core.Session{}, err
	}
	client := d.currentClient()
	result, err := client.LoadSession(ctx, req.SessionID, req.WorkDir)
	if err != nil {
		if acp.IsAuthenticationRequired(err) {
			return core.Session{}, driverutil.AuthenticationRequiredError(driverName, "ResumeSession", err)
		}
		if acp.IsSessionNotFound(err) {
			return core.Session{}, driverutil.NotFoundError(driverName, "ResumeSession", core.ErrSessionNotFound, err)
		}
		return core.Session{}, driverutil.ACPError(driverName, "ResumeSession", err)
	}
	d.recordSessionCache(result)
	sessionID := result.SessionID
	if sessionID == "" {
		sessionID = req.SessionID
	}
	d.mu.Lock()
	session, ok := d.sessions[sessionID]
	if !ok {
		session = core.Session{ID: sessionID, Driver: driverName, WorkDir: req.WorkDir, Model: d.currentModel, Metadata: map[string]string{}}
	}
	if req.WorkDir != "" {
		session.WorkDir = req.WorkDir
	}
	d.sessions[sessionID] = session
	d.mu.Unlock()
	return session, nil
}

// Send starts an asynchronous ACP prompt and returns its event stream.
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
	turn := newTurn(d, turnID, req.SessionID)
	d.active[turnID] = turn
	d.bySession[req.SessionID] = turn
	d.turnWG.Add(1)
	opCtx := d.opCtx
	client := d.client
	d.mu.Unlock()

	turn.emitEvent(core.EventTurnStarted, nil)
	ready := make(chan struct{})
	var readyOnce sync.Once
	signalReady := func() { readyOnce.Do(func() { close(ready) }) }
	go d.runPrompt(client, turn, opCtx, req.Prompt, signalReady)
	<-ready
	return &grokStream{driver: d, turn: turn}, nil
}

func (d *Driver) currentClient() *acp.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client
}

// CancelTurn sends the ACP session/cancel notification.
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
	if err := client.Cancel(ctx, sessionID); err != nil {
		return driverutil.OperationError(driverName, "CancelTurn", core.KindUnavailable, err)
	}
	return nil
}

// AnswerApproval resolves a pending session/request_permission strictly using
// the offered option kinds.
func (d *Driver) AnswerApproval(ctx context.Context, ans core.ApprovalAnswer) error {
	if err := d.stateError("AnswerApproval"); err != nil {
		return err
	}
	return d.currentClient().ResolvePermission(ans.RequestID, ans.Decision)
}

// AnswerQuestion reports explicit unsupported semantics because Grok ACP does
// not expose a native dynamic question RPC.
func (d *Driver) AnswerQuestion(ctx context.Context, ans core.QuestionAnswer) error {
	if err := d.stateError("AnswerQuestion"); err != nil {
		return err
	}
	return core.Unsupported(driverName, "AnswerQuestion")
}

type grokStream struct {
	driver *Driver
	turn   *turn
}

func (s *grokStream) Next(ctx context.Context) (core.Event, error) {
	return s.turn.queue.Next(ctx)
}

func (s *grokStream) Close() error {
	return s.driver.closeStream(s.turn)
}

func (d *Driver) closeStream(turn *turn) error {
	turn.mu.Lock()
	alreadyTerminal := turn.terminal
	turn.closed = true
	turn.mu.Unlock()
	d.detachTurn(turn)
	_ = turn.queue.Close()
	if !alreadyTerminal {
		client := d.currentClient()
		if client != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = client.Cancel(ctx, turn.sessionID)
			cancel()
		}
	}
	return nil
}
