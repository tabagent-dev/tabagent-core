// Package acpdriver provides the shared driver lifecycle and event engine for
// Agent Client Protocol runtimes. Each SDK driver package configures its own
// name, binary, default arguments, and truthful capability declaration.
package acpdriver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

// Config configures an ACP-backed driver.
type Config struct {
	Name                 string
	Version              string
	Binary               string
	Args                 []string
	DefaultArgs          []string
	WorkDir              string
	Env                  []string
	GracePeriod          time.Duration
	MaxStderrBytes       int
	Features             []core.Feature
	RuntimePrerequisites []string
	// ExplicitSessionConfig enables per-session configOptions seeding and
	// explicit session/set_config_option application before prompts.
	ExplicitSessionConfig bool
	// AuthError optionally classifies runtime-specific authentication errors in
	// addition to the standard ACP authentication-required RPC error.
	AuthError func(error) bool
	// ValidateWorkDir optionally validates a session working directory before
	// launching a session.
	ValidateWorkDir func(string) error
	// ReplayDrainTimeout bounds how long cold history replay waits for updates.
	// The default is two seconds.
	ReplayDrainTimeout time.Duration
	// ReplayUpdateFilter drops matching updates from cold session replay.
	ReplayUpdateFilter func(acp.Update) bool
	// UseSetModel selects session/set_model instead of session/set_config_option
	// when applying an explicit model change.
	UseSetModel bool
	// EffortConfigID overrides the native config option identifier used to apply
	// reasoning effort. The default is "reasoning_effort".
	EffortConfigID string
	// NoPromptOptions omits model and effort fields from session/prompt params
	// when the runtime only accepts them through explicit session config calls.
	NoPromptOptions bool
	// BeforePrompt and AfterPrompt optionally observe or adjust one prompt turn.
	BeforePrompt func(ctx context.Context, req core.SendRequest) (any, error)
	AfterPrompt  func(ctx context.Context, req core.SendRequest, result acp.PromptResult, state any, cancelRequested bool) (acp.PromptResult, error)
	// CancelFallbackTimeout bounds how long turn cancellation retries before
	// force-converging the local turn state. The default is five seconds.
	CancelFallbackTimeout time.Duration
}

// Driver implements core.Driver and the optional ports for an ACP runtime.
type Driver struct {
	cfg Config

	startMu       sync.Mutex
	mu            sync.Mutex
	started       bool
	closed        bool
	proc          *process.ManagedProcess
	tr            *jsonrpc.Transport
	client        *acp.Client
	sessions      map[string]core.Session
	active        map[string]*turn
	bySession     map[string]*turn
	models        []acp.ModelDescriptor
	currentModel  string
	settings      map[string]map[string]any
	sessionConfig map[string]sessionConfigState
	nextTurn      int64
	opCtx         context.Context
	opCancel      context.CancelFunc
	terminalErr   error
	replayUpdate  func(acp.Update)
	turnWG        sync.WaitGroup
}

// New creates an ACP driver for the supplied configuration.
func New(cfg Config) *Driver {
	if cfg.Name == "" {
		cfg.Name = "acp"
	}
	if cfg.Version == "" {
		cfg.Version = "0.1.0"
	}
	return &Driver{
		cfg:           cfg,
		sessions:      make(map[string]core.Session),
		active:        make(map[string]*turn),
		bySession:     make(map[string]*turn),
		settings:      make(map[string]map[string]any),
		sessionConfig: make(map[string]sessionConfigState),
	}
}

// Name returns the configured driver name.
func (d *Driver) Name() string { return d.cfg.Name }

func (d *Driver) supportsFeature(feature core.Feature) bool {
	for _, declared := range d.cfg.Features {
		if declared == feature {
			return true
		}
	}
	return false
}

// Declaration returns the configured capability declaration.
func (d *Driver) Declaration() core.CapabilityDeclaration {
	return core.CapabilityDeclaration{
		Driver:               d.cfg.Name,
		Version:              d.cfg.Version,
		Features:             append([]core.Feature(nil), d.cfg.Features...),
		RuntimePrerequisites: append([]string(nil), d.cfg.RuntimePrerequisites...),
	}
}

func (d *Driver) stateError(operation string) error {
	return d.StateError(operation)
}

// StateError returns the standard pre-start or post-close error.
func (d *Driver) StateError(operation string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return driverutil.StateError(d.cfg.Name, operation, d.started, d.closed)
}

func (d *Driver) processSpec() process.Spec {
	binary := d.cfg.Binary
	if binary == "" {
		binary = d.cfg.Name
	}
	args := append([]string(nil), d.cfg.Args...)
	if len(args) == 0 {
		args = append([]string(nil), d.cfg.DefaultArgs...)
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

// Start launches the ACP runtime and performs the initialize handshake.
func (d *Driver) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.startMu.Lock()
	defer d.startMu.Unlock()

	if err := ctx.Err(); err != nil {
		return driverutil.OperationError(d.cfg.Name, "Start", core.KindUnavailable, err)
	}
	alreadyStarted, err := d.prepareStart()
	if err != nil || alreadyStarted {
		return err
	}
	opCtx := d.opCtx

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
	client := acp.NewClient(tr, acp.ClientOptions{Driver: d.cfg.Name})
	client.SetUpdateHandler(d.dispatchUpdate)
	client.SetPermissionHandler(d.onPermission)
	tr.SetTerminalHandler(d.onTerminal)

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		d.rollbackStart(tr, proc)
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, d.cfg.Name, "Start")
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
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, d.cfg.Name, "Start")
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

func (d *Driver) prepareStart() (bool, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return false, core.WrapError(core.ErrDriverClosed, core.KindUnavailable, d.cfg.Name, "Start")
	}
	if d.started {
		d.mu.Unlock()
		return true, nil
	}
	d.mu.Unlock()
	if d.cfg.ValidateWorkDir != nil && strings.TrimSpace(d.cfg.WorkDir) != "" {
		if err := d.cfg.ValidateWorkDir(d.cfg.WorkDir); err != nil {
			return false, driverutil.OperationError(d.cfg.Name, "Start", core.KindNativeRejection, err)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return false, core.WrapError(core.ErrDriverClosed, core.KindUnavailable, d.cfg.Name, "Start")
	}
	if d.started {
		return true, nil
	}
	opCtx, opCancel := context.WithCancel(context.Background())
	d.opCtx = opCtx
	d.opCancel = opCancel
	return false, nil
}

func (d *Driver) startFailure(tr *jsonrpc.Transport, proc *process.ManagedProcess, cause error) error {
	closed := d.isClosed()
	d.rollbackStart(tr, proc)
	if closed {
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, d.cfg.Name, "Start")
	}
	if d.isAuthRequired(cause) {
		return driverutil.AuthenticationRequiredError(d.cfg.Name, "Start", cause)
	}
	return driverutil.TerminalError(d.cfg.Name, "Start", cause)
}

func (d *Driver) isAuthRequired(err error) bool {
	if err == nil {
		return false
	}
	if d.cfg.AuthError != nil && d.cfg.AuthError(err) {
		return true
	}
	return acp.IsAuthenticationRequired(err)
}

func (d *Driver) acpError(operation string, err error) error {
	if d.isAuthRequired(err) {
		return driverutil.AuthenticationRequiredError(d.cfg.Name, operation, err)
	}
	return driverutil.OperationError(d.cfg.Name, operation, core.KindNativeFailure, err)
}

func (d *Driver) settingsUpdateError(operation string, err error) error {
	if d.isAuthRequired(err) {
		return driverutil.AuthenticationRequiredError(d.cfg.Name, operation, err)
	}
	kind := core.KindNativeFailure
	var rpcErr *jsonrpc.RPCError
	if errors.As(err, &rpcErr) {
		kind = core.KindNativeRejection
	}
	return driverutil.OperationError(d.cfg.Name, operation, kind, err)
}

func (d *Driver) replayDrainTimeout() time.Duration {
	if d.cfg.ReplayDrainTimeout > 0 {
		return d.cfg.ReplayDrainTimeout
	}
	return 2 * time.Second
}

func (d *Driver) cancelFallbackTimeout() time.Duration {
	if d.cfg.CancelFallbackTimeout > 0 {
		return d.cfg.CancelFallbackTimeout
	}
	return 5 * time.Second
}

// CallExtension invokes an ACP extension method with standard state and error
// classification.
func (d *Driver) CallExtension(ctx context.Context, operation, method string, params any, out any) error {
	if err := d.StateError(operation); err != nil {
		return err
	}
	client := d.currentClient()
	if client == nil {
		return core.WrapError(core.ErrDriverNotStarted, core.KindUnavailable, d.cfg.Name, operation)
	}
	if err := client.Call(ctx, method, params, out); err != nil {
		if d.isAuthRequired(err) {
			return driverutil.AuthenticationRequiredError(d.cfg.Name, operation, err)
		}
		if acp.IsSessionNotFound(err) {
			return driverutil.NotFoundError(d.cfg.Name, operation, core.ErrSessionNotFound, err)
		}
		var rpcErr *jsonrpc.RPCError
		if errors.As(err, &rpcErr) {
			return driverutil.OperationError(d.cfg.Name, operation, core.KindNativeRejection, err)
		}
		return driverutil.OperationError(d.cfg.Name, operation, core.KindNativeFailure, err)
	}
	return nil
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
	client := d.client
	opCancel := d.opCancel
	d.opCtx = nil
	d.opCancel = nil
	d.proc = nil
	d.tr = nil
	d.client = nil
	active := make([]*turn, 0, len(d.active))
	for _, target := range d.active {
		active = append(active, target)
	}
	d.active = make(map[string]*turn)
	d.bySession = make(map[string]*turn)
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
		client.ClearAllPendingPermissions()
	}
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

func (d *Driver) currentClient() *acp.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client
}

func (d *Driver) dispatchUpdate(update acp.Update) {
	d.mu.Lock()
	replay := d.replayUpdate
	d.mu.Unlock()
	if replay != nil {
		replay(update)
		return
	}
	d.onUpdate(update)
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

// CreateSession creates a new ACP session with parameterized options.
func (d *Driver) CreateSession(ctx context.Context, req core.CreateSessionRequest) (core.Session, error) {
	if err := d.stateError("CreateSession"); err != nil {
		return core.Session{}, err
	}
	if d.cfg.ValidateWorkDir != nil {
		dir := strings.TrimSpace(req.WorkDir)
		if dir == "" {
			dir = strings.TrimSpace(d.cfg.WorkDir)
		}
		if err := d.cfg.ValidateWorkDir(dir); err != nil {
			return core.Session{}, driverutil.OperationError(d.cfg.Name, "CreateSession", core.KindNativeRejection, err)
		}
	}
	options := d.createSessionOptions(req)
	client := d.currentClient()
	result, err := client.NewSessionWithOptions(ctx, req.WorkDir, options)
	if err != nil {
		return core.Session{}, d.acpError("CreateSession", err)
	}
	if result.SessionID == "" {
		return core.Session{}, driverutil.OperationError(d.cfg.Name, "CreateSession", core.KindInternal, errors.New("empty acp session id"))
	}
	d.recordSessionCache(result)
	d.seedSessionConfig(result.SessionID, result.ConfigOptions)
	d.markModelSync(result.SessionID)
	model := req.Model
	if model == "" {
		model = optionString(options, "model")
	}
	if model == "" {
		model = result.CurrentModelID
	}
	d.mu.Lock()
	if model == "" {
		model = d.currentModel
	}
	session := core.Session{
		ID:       result.SessionID,
		Driver:   d.cfg.Name,
		WorkDir:  req.WorkDir,
		Model:    model,
		Metadata: map[string]string{},
	}
	if result.Title != "" {
		session.Metadata["title"] = result.Title
	}
	d.sessions[session.ID] = session
	d.mu.Unlock()
	return session, nil
}

func optionString(options map[string]any, key string) string {
	if options == nil {
		return ""
	}
	value, ok := options[key].(string)
	if !ok {
		return ""
	}
	return value
}

func (d *Driver) createSessionOptions(req core.CreateSessionRequest) map[string]any {
	options := map[string]any{}
	d.mu.Lock()
	for _, source := range []map[string]any{d.settings["global"], d.settings["project"]} {
		for _, key := range optionKeys {
			if value, ok := source[key]; ok {
				options[key] = value
			}
		}
	}
	d.mu.Unlock()
	for key, value := range req.Options {
		if value != nil {
			options[key] = value
		}
	}
	if req.Model != "" {
		options["model"] = req.Model
	}
	delete(options, "cwd")
	delete(options, "mcpServers")
	if len(options) == 0 {
		return nil
	}
	return options
}

// ResumeSession loads an existing ACP session.
func (d *Driver) ResumeSession(ctx context.Context, req core.ResumeSessionRequest) (core.Session, error) {
	if err := d.stateError("ResumeSession"); err != nil {
		return core.Session{}, err
	}
	if d.cfg.ValidateWorkDir != nil && strings.TrimSpace(req.WorkDir) != "" {
		if err := d.cfg.ValidateWorkDir(req.WorkDir); err != nil {
			return core.Session{}, driverutil.OperationError(d.cfg.Name, "ResumeSession", core.KindNativeRejection, err)
		}
	}
	client := d.currentClient()
	result, err := client.LoadSession(ctx, req.SessionID, req.WorkDir)
	if err != nil {
		if d.isAuthRequired(err) {
			return core.Session{}, driverutil.AuthenticationRequiredError(d.cfg.Name, "ResumeSession", err)
		}
		if acp.IsSessionNotFound(err) {
			return core.Session{}, driverutil.NotFoundError(d.cfg.Name, "ResumeSession", core.ErrSessionNotFound, err)
		}
		return core.Session{}, d.acpError("ResumeSession", err)
	}
	d.recordSessionCache(result)
	sessionID := result.SessionID
	if sessionID == "" {
		sessionID = req.SessionID
	}
	d.seedSessionConfig(sessionID, result.ConfigOptions)
	d.markModelSync(sessionID)
	d.mu.Lock()
	session, ok := d.sessions[sessionID]
	if !ok {
		session = core.Session{
			ID:       sessionID,
			Driver:   d.cfg.Name,
			WorkDir:  req.WorkDir,
			Model:    d.currentModel,
			Metadata: map[string]string{},
		}
	}
	if req.WorkDir != "" {
		session.WorkDir = req.WorkDir
	}
	if result.CurrentModelID != "" {
		session.Model = result.CurrentModelID
	}
	d.sessions[sessionID] = session
	d.mu.Unlock()
	return session, nil
}

// Send starts an asynchronous ACP prompt and returns its event stream.
func (d *Driver) Send(ctx context.Context, req core.SendRequest) (core.Stream, error) {
	client, err := d.sendPrecheck(req)
	if err != nil {
		return nil, err
	}
	options := d.promptOptions(req)
	if err := d.applySendSessionConfig(ctx, client, req, options); err != nil {
		return nil, err
	}
	promptOptions := options
	if d.cfg.NoPromptOptions {
		promptOptions = nil
	}
	d.mu.Lock()
	if err := d.sendLockedError(req); err != nil {
		d.mu.Unlock()
		return nil, err
	}
	d.nextTurn++
	turnID := fmt.Sprintf("turn-%d", d.nextTurn)
	target := newTurn(d, turnID, req.SessionID)
	d.active[turnID] = target
	d.bySession[req.SessionID] = target
	d.turnWG.Add(1)
	opCtx := d.opCtx
	client = d.client
	d.mu.Unlock()

	turnCtx, turnCancel := context.WithCancel(opCtx)
	target.setCancel(turnCancel)
	target.emitEvent(core.EventTurnStarted, nil)
	ready := make(chan struct{})
	var readyOnce sync.Once
	signalReady := func() { readyOnce.Do(func() { close(ready) }) }
	go d.runPrompt(client, target, turnCtx, turnCancel, req, promptOptions, signalReady)
	<-ready
	return &acpStream{driver: d, turn: target}, nil
}

func (d *Driver) sendPrecheck(req core.SendRequest) (*acp.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.sendLockedError(req); err != nil {
		return nil, err
	}
	return d.client, nil
}

func (d *Driver) sendLockedError(req core.SendRequest) error {
	if err := driverutil.StateError(d.cfg.Name, "Send", d.started, d.closed); err != nil {
		return err
	}
	if d.terminalErr != nil {
		return d.terminalErr
	}
	if _, ok := d.sessions[req.SessionID]; !ok {
		return driverutil.NotFoundError(d.cfg.Name, "Send", core.ErrSessionNotFound, nil)
	}
	if _, busy := d.bySession[req.SessionID]; busy {
		return core.WrapError(core.ErrSessionBusy, core.KindNativeRejection, d.cfg.Name, "Send")
	}
	return nil
}

func (d *Driver) promptOptions(req core.SendRequest) map[string]any {
	options := map[string]any{}
	d.mu.Lock()
	for _, scope := range []string{"global", "project", "session:" + req.SessionID} {
		source := d.settings[scope]
		for _, key := range optionKeys {
			if value, ok := source[key]; ok {
				options[key] = value
			}
		}
	}
	d.mu.Unlock()
	if req.Model != "" {
		options["model"] = req.Model
	}
	if req.Effort != "" {
		options["effort"] = req.Effort
	}
	for _, key := range optionKeys {
		if value := req.Metadata[key]; value != "" {
			options[key] = value
		}
	}
	if len(options) == 0 {
		return nil
	}
	return options
}

// CancelTurn sends the ACP session/cancel notification.
func (d *Driver) CancelTurn(ctx context.Context, sessionID, turnID string) error {
	d.mu.Lock()
	if err := driverutil.StateError(d.cfg.Name, "CancelTurn", d.started, d.closed); err != nil {
		d.mu.Unlock()
		return err
	}
	client := d.client
	target, ok := d.active[turnID]
	if !ok || target.sessionID != sessionID {
		d.mu.Unlock()
		return core.WrapError(core.ErrTurnNotActive, core.KindNativeRejection, d.cfg.Name, "CancelTurn")
	}
	d.mu.Unlock()
	target.setCancelRequested()
	if err := client.Cancel(ctx, sessionID); err != nil {
		return driverutil.OperationError(d.cfg.Name, "CancelTurn", core.KindUnavailable, err)
	}
	client.ClearPendingPermissions(sessionID)
	go d.retryCancel(orderCancelContext(ctx, d.opCtx), client, sessionID, turnID)
	return nil
}

func orderCancelContext(ctx, opCtx context.Context) context.Context {
	if opCtx != nil {
		return opCtx
	}
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (d *Driver) retryCancel(ctx context.Context, client *acp.Client, sessionID, turnID string) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	fallback := time.NewTimer(d.cancelFallbackTimeout())
	defer fallback.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-fallback.C:
			d.forceCancelTurn(sessionID, turnID)
			return
		case <-ticker.C:
			d.mu.Lock()
			_, active := d.active[turnID]
			d.mu.Unlock()
			if !active {
				return
			}
			cancelCtx, cancel := context.WithTimeout(ctx, time.Second)
			_ = client.Cancel(cancelCtx, sessionID)
			cancel()
		}
	}
}

func (d *Driver) forceCancelTurn(sessionID, turnID string) {
	d.mu.Lock()
	target, active := d.active[turnID]
	if !active || target == nil || target.sessionID != sessionID {
		d.mu.Unlock()
		return
	}
	client := d.client
	d.mu.Unlock()
	if client != nil {
		client.ClearPendingPermissions(sessionID)
	}
	target.gate.Lock()
	target.settleOpenTools("cancelled", false)
	target.emitTerminal(core.EventTurnCancelled, "", nil)
	d.detachTurn(target)
	target.queue.Finish(nil)
	target.cancelContext()
	target.gate.Unlock()
}

// AnswerApproval resolves a pending session/request_permission strictly using
// the offered option kinds.
func (d *Driver) AnswerApproval(ctx context.Context, ans core.ApprovalAnswer) error {
	if err := d.stateError("AnswerApproval"); err != nil {
		return err
	}
	if ans.Decision == core.ApprovalAlways && !d.supportsFeature(core.FeatureApprovalAlways) {
		return core.Unsupported(d.cfg.Name, "AnswerApproval")
	}
	return d.currentClient().ResolvePermission(ans.RequestID, ans.Decision)
}

// AnswerQuestion reports explicit unsupported semantics for ACP runtimes
// without a native dynamic question request.
func (d *Driver) AnswerQuestion(ctx context.Context, ans core.QuestionAnswer) error {
	if err := d.stateError("AnswerQuestion"); err != nil {
		return err
	}
	return core.Unsupported(d.cfg.Name, "AnswerQuestion")
}

type acpStream struct {
	driver *Driver
	turn   *turn
}

func (s *acpStream) Next(ctx context.Context) (core.Event, error) {
	return s.turn.queue.Next(ctx)
}

func (s *acpStream) Close() error {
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
			client.ClearPendingPermissions(target.sessionID)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = client.Cancel(ctx, target.sessionID)
			cancel()
		}
	}
	target.cancelContext()
	return nil
}
