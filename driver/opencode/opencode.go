// Package opencode implements a core.Driver for the OpenCode 2.x v2 HTTP and
// SSE runtime protocol.
package opencode

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/opencodehttp"
	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

const (
	driverName     = "opencode"
	startupTimeout = 15 * time.Second
)

// Config configures the OpenCode driver.
type Config struct {
	Binary         string
	Args           []string
	BaseURL        string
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
	client           *opencodehttp.Client
	opCtx            context.Context
	opCancel         context.CancelFunc
	sessions         map[string]core.Session
	active           map[string]*turn
	bySession        map[string]*turn
	pendingApprovals map[string]*pendingApproval
	pendingQuestions map[string]*pendingQuestion
	settings         map[string]map[string]any
	nextTurn         int64
	terminalErr      error
	ioWG             sync.WaitGroup
}

type pendingApproval struct {
	available map[core.ApprovalDecision]bool
	sessionID string
	turnID    string
}

type pendingQuestion struct {
	sessionID  string
	formID     string
	turnID     string
	fieldTypes map[string]string
}

// New creates an OpenCode driver.
func New(cfg Config) *Driver {
	return &Driver{
		cfg:              cfg,
		sessions:         make(map[string]core.Session),
		active:           make(map[string]*turn),
		bySession:        make(map[string]*turn),
		pendingApprovals: make(map[string]*pendingApproval),
		pendingQuestions: make(map[string]*pendingQuestion),
		settings:         make(map[string]map[string]any),
	}
}

// Name returns the driver name.
func (d *Driver) Name() string { return driverName }

// Declaration returns the truthful OpenCode capability declaration.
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
		RuntimePrerequisites: []string{"opencode 2.x CLI"},
	}
}

func (d *Driver) stateError(operation string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return driverutil.StateError(driverName, operation, d.started, d.closed)
}

func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	_ = listener.Close()
	if !ok {
		return 0, errors.New("unexpected listener address")
	}
	return address.Port, nil
}

func hasPortArg(args []string) bool {
	for _, arg := range args {
		if arg == "--port" || strings.HasPrefix(arg, "--port=") {
			return true
		}
	}
	return false
}

func (d *Driver) processSpec(port int) process.Spec {
	binary := d.cfg.Binary
	if binary == "" {
		binary = "opencode"
	}
	args := append([]string(nil), d.cfg.Args...)
	if len(args) == 0 {
		args = []string{"serve", "--hostname", "127.0.0.1", "--port", strconv.Itoa(port)}
	} else if !hasPortArg(args) {
		args = append(args, "--hostname", "127.0.0.1", "--port", strconv.Itoa(port))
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

func (d *Driver) readServerPassword(proc *process.ManagedProcess) <-chan string {
	ch := make(chan string, 1)
	d.ioWG.Add(1)
	go func() {
		defer d.ioWG.Done()
		scanner := bufio.NewScanner(proc.Stdout())
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if strings.HasPrefix(line, "server password ") {
				password := strings.TrimSpace(strings.TrimPrefix(line, "server password "))
				select {
				case ch <- password:
				default:
				}
			}
		}
	}()
	return ch
}

func (d *Driver) waitForPassword(ctx context.Context, proc *process.ManagedProcess, passwords <-chan string) (string, error) {
	select {
	case password := <-passwords:
		if password == "" {
			return "", errors.New("opencode server returned an empty password")
		}
		return password, nil
	case <-proc.Done():
		if crash := proc.Crash(); crash != nil {
			return "", fmt.Errorf("opencode exited before startup: %w", crash)
		}
		return "", errors.New("opencode exited before printing server password")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (d *Driver) launchManaged(startCtx, opCtx context.Context) (*process.ManagedProcess, string, string, error) {
	port, err := freePort()
	if err != nil {
		return nil, "", "", err
	}
	proc, err := process.Start(opCtx, d.processSpec(port))
	if err != nil {
		return nil, "", "", err
	}
	passwords := d.readServerPassword(proc)
	password, err := d.waitForPassword(startCtx, proc, passwords)
	if err != nil {
		return proc, "", "", err
	}
	return proc, fmt.Sprintf("http://127.0.0.1:%d", port), password, nil
}

// Start launches opencode serve or connects to BaseURL and waits for health.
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
		return d.failStart(nil, nil, err)
	}

	baseURL := strings.TrimRight(strings.TrimSpace(d.cfg.BaseURL), "/")
	var proc *process.ManagedProcess
	var password string
	if baseURL == "" {
		var err error
		proc, baseURL, password, err = d.launchManaged(startCtx, opCtx)
		if err != nil {
			return d.failStart(proc, nil, err)
		}
	}
	client := opencodehttp.NewClient(baseURL)
	if password != "" {
		client.SetBasicAuth("opencode", password)
	}
	if err := d.waitForHealth(startCtx, client, proc); err != nil {
		return d.failStart(proc, client, err)
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return d.failStart(proc, client, core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start"))
	}
	d.proc = proc
	d.client = client
	d.mu.Unlock()

	if err := client.StartEvents(opCtx, d.onEvent, d.onSSEError); err != nil {
		return d.failStart(proc, client, err)
	}
	if err := startCtx.Err(); err != nil {
		return d.failStart(proc, client, err)
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return d.failStart(proc, client, core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start"))
	}
	if d.terminalErr != nil {
		terminalErr := d.terminalErr
		d.mu.Unlock()
		_ = d.failStart(proc, client, terminalErr)
		return terminalErr
	}
	d.started = true
	d.mu.Unlock()
	return nil
}

func (d *Driver) failStart(proc *process.ManagedProcess, client *opencodehttp.Client, cause error) error {
	closed := d.isClosed()
	d.rollbackStart(proc, client)
	if closed {
		return core.WrapError(core.ErrDriverClosed, core.KindUnavailable, driverName, "Start")
	}
	if cause == nil {
		cause = errors.New("start failed")
	}
	var structured *core.Error
	if errors.As(cause, &structured) {
		return cause
	}
	return driverutil.OperationError(driverName, "Start", core.KindUnavailable, cause)
}

func (d *Driver) rollbackStart(proc *process.ManagedProcess, client *opencodehttp.Client) {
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
	}
	if proc != nil {
		_ = proc.Stop(context.Background())
	}
	d.ioWG.Wait()
}

func (d *Driver) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

func (d *Driver) waitForHealth(ctx context.Context, client *opencodehttp.Client, proc *process.ManagedProcess) error {
	healthCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	for {
		if err := client.Health(healthCtx); err == nil {
			return nil
		}
		if proc != nil {
			select {
			case <-proc.Done():
				cause := proc.Crash()
				if cause == nil {
					cause = errors.New("opencode process exited before becoming healthy")
				}
				return driverutil.TerminalError(driverName, "Start", cause)
			default:
			}
		}
		if err := healthCtx.Err(); err != nil {
			return driverutil.OperationError(driverName, "Start", core.KindUnavailable, fmt.Errorf("health check: %w", err))
		}
		select {
		case <-healthCtx.Done():
			return driverutil.OperationError(driverName, "Start", core.KindUnavailable, fmt.Errorf("health check: %w", healthCtx.Err()))
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Close stops the SSE stream, owned process, and active turn streams.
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
	proc := d.proc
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

	var firstErr error
	if opCancel != nil {
		opCancel()
	}
	if client != nil {
		if err := client.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, target := range active {
		target.markClosed()
		_ = target.queue.Close()
	}
	if proc != nil {
		if err := proc.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	d.ioWG.Wait()
	return firstErr
}

func parseModelRef(value string) *opencodehttp.ModelRef {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	variant := ""
	if before, after, found := strings.Cut(trimmed, "#"); found {
		trimmed = before
		variant = after
	}
	providerID := ""
	modelID := trimmed
	if before, after, found := strings.Cut(trimmed, "/"); found {
		providerID = before
		modelID = after
	}
	return &opencodehttp.ModelRef{ID: modelID, ProviderID: providerID, Variant: variant}
}

func composeModel(ref *opencodehttp.ModelRef) string {
	if ref == nil {
		return ""
	}
	if ref.ProviderID == "" {
		return ref.ID
	}
	base := ref.ProviderID + "/" + ref.ID
	if ref.Variant != "" {
		return base + "#" + ref.Variant
	}
	return base
}

func (d *Driver) createModelRef(req core.CreateSessionRequest) *opencodehttp.ModelRef {
	ref := parseModelRef(req.Model)
	if ref == nil {
		return nil
	}
	if variant, ok := req.Options["variant"].(string); ok && variant != "" {
		ref.Variant = variant
	}
	if effort, ok := req.Options["effort"].(string); ok && effort != "" {
		ref.Variant = effort
	}
	return ref
}

// CreateSession creates a new OpenCode v2 session.
func (d *Driver) CreateSession(ctx context.Context, req core.CreateSessionRequest) (core.Session, error) {
	if err := d.stateError("CreateSession"); err != nil {
		return core.Session{}, err
	}
	client := d.currentClient()
	modelRef := d.createModelRef(req)
	wireSession, err := client.CreateSession(ctx, req.WorkDir, modelRef)
	if err != nil {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindNativeFailure, err)
	}
	if wireSession.ID == "" {
		return core.Session{}, driverutil.OperationError(driverName, "CreateSession", core.KindInternal, errors.New("empty session id"))
	}
	model := req.Model
	if model == "" {
		model = wireSession.Model
	} else if modelRef != nil {
		model = composeModel(modelRef)
	}
	session := core.Session{
		ID:       wireSession.ID,
		Driver:   driverName,
		WorkDir:  wireSession.WorkDir,
		Model:    model,
		Metadata: map[string]string{},
	}
	for key, value := range wireSession.Metadata {
		session.Metadata[key] = value
	}
	if wireSession.Variant != "" {
		session.Metadata["variant"] = wireSession.Variant
	}
	if wireSession.ProviderID != "" {
		session.Metadata["providerID"] = wireSession.ProviderID
	}
	if wireSession.ModelID != "" {
		session.Metadata["modelID"] = wireSession.ModelID
	}
	d.mu.Lock()
	d.sessions[session.ID] = session
	d.mu.Unlock()
	return session, nil
}

// ResumeSession fetches an existing OpenCode v2 session.
func (d *Driver) ResumeSession(ctx context.Context, req core.ResumeSessionRequest) (core.Session, error) {
	if err := d.stateError("ResumeSession"); err != nil {
		return core.Session{}, err
	}
	client := d.currentClient()
	wireSession, err := client.GetSession(ctx, req.SessionID)
	if err != nil {
		if opencodehttp.IsNotFound(err) {
			return core.Session{}, driverutil.NotFoundError(driverName, "ResumeSession", core.ErrSessionNotFound, err)
		}
		return core.Session{}, driverutil.OperationError(driverName, "ResumeSession", core.KindNativeFailure, err)
	}
	if wireSession.ID == "" {
		wireSession.ID = req.SessionID
	}
	workDir := wireSession.WorkDir
	if workDir == "" {
		workDir = req.WorkDir
	}
	session := core.Session{
		ID:       wireSession.ID,
		Driver:   driverName,
		WorkDir:  workDir,
		Model:    wireSession.Model,
		Metadata: map[string]string{},
	}
	for key, value := range wireSession.Metadata {
		session.Metadata[key] = value
	}
	d.mu.Lock()
	d.sessions[session.ID] = session
	d.mu.Unlock()
	return session, nil
}

func (d *Driver) switchModelForSend(ctx context.Context, req core.SendRequest, session core.Session) error {
	ref := parseModelRef(req.Model)
	if ref == nil {
		ref = parseModelRef(session.Model)
	}
	if ref == nil {
		if req.Effort == "" {
			return nil
		}
		return nil
	}
	if ref.ProviderID == "" || ref.ID == "" {
		if req.Effort == "" {
			return nil
		}
		return errors.New("model must include provider/model for variant selection")
	}
	if req.Model == "" && req.Effort == "" {
		return nil
	}
	if req.Effort != "" {
		ref.Variant = req.Effort
	}
	if err := d.currentClient().SwitchModel(ctx, req.SessionID, *ref); err != nil {
		return err
	}
	d.mu.Lock()
	if stored, ok := d.sessions[req.SessionID]; ok {
		stored.Model = composeModel(ref)
		if stored.Metadata == nil {
			stored.Metadata = map[string]string{}
		}
		stored.Metadata["variant"] = ref.Variant
		d.sessions[req.SessionID] = stored
	}
	d.mu.Unlock()
	return nil
}

// Send submits a prompt and returns the SSE-backed event stream.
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
	session, ok := d.sessions[req.SessionID]
	if !ok {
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

	target.gate.Lock()
	target.emitEvent(core.EventTurnStarted, nil)
	target.gate.Unlock()

	if err := d.switchModelForSend(ctx, req, session); err != nil {
		wrapped := driverutil.OperationError(driverName, "Send", core.KindNativeFailure, err)
		target.gate.Lock()
		d.failTurn(target, wrapped)
		target.gate.Unlock()
		return nil, wrapped
	}
	if err := client.Prompt(ctx, req.SessionID, opencodehttp.PromptRequest{Prompt: req.Prompt}); err != nil {
		target.markClosed()
		d.detachTurn(target)
		_ = target.queue.Close()
		return nil, driverutil.OperationError(driverName, "Send", core.KindNativeFailure, err)
	}
	return &opencodeStream{driver: d, turn: target}, nil
}

func (d *Driver) currentClient() *opencodehttp.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.client
}

// CancelTurn aborts an active OpenCode session execution.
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
	deadline := time.Now().Add(750 * time.Millisecond)
	for {
		interrupted, err := client.Interrupt(ctx, sessionID)
		if err != nil {
			return driverutil.OperationError(driverName, "CancelTurn", core.KindUnavailable, err)
		}
		if interrupted {
			return nil
		}
		if time.Now().After(deadline) {
			return driverutil.OperationError(driverName, "CancelTurn", core.KindUnavailable, errors.New("opencode did not report an active execution to interrupt"))
		}
		select {
		case <-ctx.Done():
			return driverutil.OperationError(driverName, "CancelTurn", core.KindUnavailable, ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func wireApprovalDecision(decision core.ApprovalDecision) string {
	switch decision {
	case core.ApprovalAllow:
		return "once"
	case core.ApprovalDeny:
		return "reject"
	case core.ApprovalAlways:
		return "always"
	default:
		return ""
	}
}

// AnswerApproval replies to a pending permission request.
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
	decision := wireApprovalDecision(ans.Decision)
	if decision == "" {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, driverName, "AnswerApproval")
	}
	if err := client.ReplyPermission(ctx, pending.sessionID, ans.RequestID, decision); err != nil {
		return driverutil.OperationError(driverName, "AnswerApproval", core.KindUnavailable, err)
	}
	d.mu.Lock()
	delete(d.pendingApprovals, ans.RequestID)
	d.mu.Unlock()
	return nil
}

func formAnswerValue(fieldType string, values []string) any {
	if len(values) == 0 {
		return ""
	}
	switch fieldType {
	case "multiselect":
		return values
	case "boolean":
		return strings.EqualFold(values[0], "true")
	default:
		return values[0]
	}
}

// AnswerQuestion replies to a pending form/question request.
func (d *Driver) AnswerQuestion(ctx context.Context, ans core.QuestionAnswer) error {
	if err := d.stateError("AnswerQuestion"); err != nil {
		return err
	}
	d.mu.Lock()
	pending, ok := d.pendingQuestions[ans.RequestID]
	client := d.client
	d.mu.Unlock()
	if !ok {
		return core.WrapError(core.ErrRequestConflict, core.KindNativeRejection, driverName, "AnswerQuestion")
	}
	answer := make(map[string]any, len(ans.Answers))
	for key, values := range ans.Answers {
		answer[key] = formAnswerValue(pending.fieldTypes[key], values)
	}
	if err := client.ReplyForm(ctx, pending.sessionID, pending.formID, answer); err != nil {
		return driverutil.OperationError(driverName, "AnswerQuestion", core.KindUnavailable, err)
	}
	d.mu.Lock()
	delete(d.pendingQuestions, ans.RequestID)
	d.mu.Unlock()
	return nil
}

type opencodeStream struct {
	driver *Driver
	turn   *turn
}

func (s *opencodeStream) Next(ctx context.Context) (core.Event, error) {
	return s.turn.queue.Next(ctx)
}

func (s *opencodeStream) Close() error {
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
			_, _ = client.Interrupt(ctx, target.sessionID)
			cancel()
		}
	}
	return nil
}
