package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

const commandTimeout = 30 * time.Second

func runDrivers(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("drivers", stderr)
	if ok, code := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if err := renderDrivers(stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "render drivers: %v\n", err)
		return 1
	}
	return 0
}

func featureList(decl core.CapabilityDeclaration) string {
	features := make([]string, 0, len(decl.Features))
	for _, feature := range decl.Features {
		features = append(features, string(feature))
	}
	return strings.Join(features, ", ")
}

func renderDrivers(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "DRIVER\tTRANSPORT\tCAPABILITIES")
	for _, def := range registeredDrivers() {
		decl := def.New(commonOptions{}).Declaration()
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", def.Name, def.Transport, featureList(decl))
	}
	return tw.Flush()
}

func closeDriver(drv core.Driver) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = drv.Close(ctx)
}

func runModels(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("models", stderr)
	var cf commonFlags
	addCommonFlags(fs, &cf)
	if ok, code := parseFlags(fs, args, stderr); !ok {
		return code
	}
	drv, err := newDriver(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "models: %v\n", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := drv.Start(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "start driver: %v\n", err)
		return 1
	}
	defer closeDriver(drv)
	settings, ok := port.AsModelAndSettings(drv)
	if !ok {
		_, _ = fmt.Fprintln(stderr, "driver does not advertise model settings")
		return 1
	}
	models, err := settings.ListModels(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "list models: %v\n", err)
		return 1
	}
	if err := renderModels(stdout, models); err != nil {
		_, _ = fmt.Fprintf(stderr, "render models: %v\n", err)
		return 1
	}
	return 0
}

func renderModels(w io.Writer, models []port.ModelInfo) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tPROVIDER\tDEFAULT\tREASONING")
	for _, model := range models {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%t\n", model.ID, model.Name, model.Provider, model.Default, model.Reasoning)
	}
	return tw.Flush()
}

func runHistory(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("history", stderr)
	var cf commonFlags
	var sessionID string
	addCommonFlags(fs, &cf)
	fs.StringVar(&sessionID, "session", "", "session ID to inspect")
	if ok, code := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if cf.driver == "" || sessionID == "" {
		_, _ = fmt.Fprintln(stderr, "history requires --driver and --session")
		return 2
	}
	drv, err := newDriver(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "history: %v\n", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := drv.Start(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "start driver: %v\n", err)
		return 1
	}
	defer closeDriver(drv)
	reader, ok := port.AsHistoryReader(drv)
	if !ok {
		_, _ = fmt.Fprintln(stderr, "driver does not advertise history support")
		return 1
	}
	page, err := reader.ReadHistory(ctx, port.HistoryRequest{SessionID: sessionID})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "read history: %v\n", err)
		return 1
	}
	if err := renderHistory(stdout, page); err != nil {
		_, _ = fmt.Fprintf(stderr, "render history: %v\n", err)
		return 1
	}
	return 0
}

func renderHistory(w io.Writer, page port.HistoryPage) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TURN\tSTATUS\tPROMPT")
	for _, turn := range page.Turns {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", turn.ID, turn.Status, strings.Join(strings.Fields(turn.Prompt), " "))
	}
	return tw.Flush()
}

func runUsage(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("usage", stderr)
	var cf commonFlags
	addCommonFlags(fs, &cf)
	if ok, code := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if cf.driver == "" {
		_, _ = fmt.Fprintln(stderr, "usage requires --driver")
		return 2
	}
	drv, err := newDriver(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "usage: %v\n", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := drv.Start(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "start driver: %v\n", err)
		return 1
	}
	defer closeDriver(drv)
	quota, ok := port.AsUsageQuota(drv)
	if !ok {
		_, _ = fmt.Fprintln(stderr, "driver does not advertise usage quota")
		return 1
	}
	snapshot, err := quota.ReadUsageQuota(ctx)
	if err != nil {
		if errors.Is(err, core.ErrUnsupported) {
			_, _ = fmt.Fprintf(stderr, "usage quota unsupported: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stderr, "read usage quota: %v\n", err)
		return 1
	}
	if err := renderUsage(stdout, snapshot); err != nil {
		_, _ = fmt.Fprintf(stderr, "render usage: %v\n", err)
		return 1
	}
	return 0
}

func renderUsage(w io.Writer, snapshot port.UsageQuotaSnapshot) error {
	if len(snapshot.Windows) == 0 {
		_, _ = fmt.Fprintln(w, "no quota windows reported")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tUNIT\tUSED\tLIMIT\tREMAINING\tRESETS_AT")
	for _, window := range snapshot.Windows {
		resets := "-"
		if !window.ResetsAt.IsZero() {
			resets = window.ResetsAt.UTC().Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%g\t%g\t%g\t%s\n",
			window.Name, window.Unit, window.Used, window.Limit, window.Remaining, resets)
	}
	return tw.Flush()
}

type cancelState struct {
	mu     sync.Mutex
	turnID string
}

func (c *cancelState) set(turnID string) {
	c.mu.Lock()
	c.turnID = turnID
	c.mu.Unlock()
}

func (c *cancelState) get() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turnID
}

func startSignalCancel(drv core.Driver, sessionID string) (*cancelState, func()) {
	state := &cancelState{}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, terminationSignals()...)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			case <-sigCh:
				if turnID := state.get(); turnID != "" {
					_ = drv.CancelTurn(context.Background(), sessionID, turnID)
				}
			}
		}
	}()
	stop := func() {
		signal.Stop(sigCh)
		close(done)
		wg.Wait()
	}
	return state, stop
}

func runChat(args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	fs := newFlagSet("chat", stderr)
	var cf commonFlags
	var prompt, model, effort string
	var autoApprove bool
	addCommonFlags(fs, &cf)
	fs.StringVar(&prompt, "prompt", "", "prompt text to send")
	fs.StringVar(&model, "model", "", "model override")
	fs.StringVar(&effort, "effort", "", "reasoning effort override")
	fs.BoolVar(&autoApprove, "auto-approve", false, "automatically allow approval requests")
	if ok, code := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if cf.driver == "" || cf.workdir == "" || prompt == "" {
		_, _ = fmt.Fprintln(stderr, "chat requires --driver, --workdir, and --prompt")
		return 2
	}
	drv, err := newDriver(cf)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "chat: %v\n", err)
		return 2
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := drv.Start(ctx); err != nil {
		_, _ = fmt.Fprintf(stderr, "start driver: %v\n", err)
		return 1
	}
	defer closeDriver(drv)
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: cf.workdir, Model: model})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "create session: %v\n", err)
		return 1
	}
	stream, err := drv.Send(ctx, core.SendRequest{
		SessionID: session.ID,
		Prompt:    prompt,
		Model:     model,
		Effort:    effort,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "send prompt: %v\n", err)
		return 1
	}
	defer func() { _ = stream.Close() }()
	state, stopSignals := startSignalCancel(drv, session.ID)
	defer stopSignals()
	reader := bufio.NewReader(stdin)
	for event, nextErr := range core.Events(ctx, stream) {
		if nextErr != nil {
			_, _ = fmt.Fprintf(stderr, "stream error: %v\n", nextErr)
			return 1
		}
		if event.TurnID != "" {
			state.set(event.TurnID)
		}
		if code, done := handleChatEvent(ctx, drv, session, event, autoApprove, reader, stdout, stderr); done {
			return code
		}
	}
	return 0
}

func handleChatEvent(ctx context.Context, drv core.Driver, session core.Session, event core.Event, autoApprove bool, reader *bufio.Reader, stdout, stderr io.Writer) (int, bool) {
	switch event.Type {
	case core.EventTextDelta:
		_, _ = io.WriteString(stdout, event.Text)
	case core.EventReasoningDelta, core.EventToolStarted, core.EventToolProgress, core.EventToolCompleted:
		writeToolEvent(stderr, event)
	case core.EventApprovalRequired:
		if err := answerApproval(ctx, drv, session, event, autoApprove, reader, stderr); err != nil {
			_, _ = fmt.Fprintf(stderr, "approval failed: %v\n", err)
			return 1, true
		}
	case core.EventQuestionRequired:
		if err := answerQuestion(ctx, drv, session, event, autoApprove, reader, stderr); err != nil {
			_, _ = fmt.Fprintf(stderr, "question failed: %v\n", err)
			return 1, true
		}
	case core.EventTurnCompleted:
		_, _ = fmt.Fprintln(stdout)
		return 0, true
	case core.EventTurnCancelled:
		_, _ = fmt.Fprintln(stdout)
		return 130, true
	case core.EventTurnFailed:
		_, _ = fmt.Fprintln(stdout)
		if event.Err != nil {
			_, _ = fmt.Fprintf(stderr, "turn failed: %v\n", event.Err)
		}
		return 1, true
	}
	return 0, false
}

func writeToolEvent(w io.Writer, event core.Event) {
	tool := event.Tool
	if tool == nil {
		return
	}
	detail := tool.Message
	if detail == "" {
		detail = tool.Output
	}
	if detail == "" {
		detail = tool.Status
	}
	_, _ = fmt.Fprintf(w, "[tool] %s %s\n", tool.Name, detail)
}

func answerApproval(ctx context.Context, drv core.Driver, session core.Session, event core.Event, autoApprove bool, reader *bufio.Reader, stderr io.Writer) error {
	request := event.Approval
	if request == nil {
		return errors.New("missing approval payload")
	}
	decision := core.ApprovalAllow
	if !autoApprove {
		_, _ = fmt.Fprintf(stderr, "Approve tool %s (%s)? [a]llow/[d]eny/[w]always [d]: ", request.Tool, request.Command)
		line, _ := reader.ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "a", "allow", "y", "yes":
			decision = core.ApprovalAllow
		case "w", "always":
			decision = core.ApprovalAlways
		default:
			decision = core.ApprovalDeny
		}
	}
	return drv.AnswerApproval(ctx, core.ApprovalAnswer{
		RequestID: request.ID,
		SessionID: session.ID,
		TurnID:    event.TurnID,
		Decision:  decision,
	})
}

func answerQuestion(ctx context.Context, drv core.Driver, session core.Session, event core.Event, autoApprove bool, reader *bufio.Reader, stderr io.Writer) error {
	request := event.Question
	if request == nil {
		return errors.New("missing question payload")
	}
	answers := make(map[string][]string, len(request.Items))
	for _, item := range request.Items {
		value := ""
		if len(item.Options) > 0 {
			value = item.Options[0].Value
			if value == "" {
				value = item.Options[0].Label
			}
		}
		if !autoApprove {
			_, _ = fmt.Fprintf(stderr, "Question: %s\n", item.Question)
			for _, option := range item.Options {
				_, _ = fmt.Fprintf(stderr, "  - %s (%s)\n", option.Label, option.Value)
			}
			line, _ := reader.ReadString('\n')
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				value = matchQuestionOption(item, trimmed)
			}
		}
		if value == "" {
			value = "custom-answer"
		}
		answers[item.ID] = []string{value}
	}
	return drv.AnswerQuestion(ctx, core.QuestionAnswer{
		RequestID: request.ID,
		SessionID: session.ID,
		TurnID:    event.TurnID,
		Answers:   answers,
	})
}

func matchQuestionOption(item core.QuestionItem, answer string) string {
	lower := strings.ToLower(answer)
	for _, option := range item.Options {
		if strings.ToLower(option.Value) == lower || strings.ToLower(option.Label) == lower {
			if option.Value != "" {
				return option.Value
			}
			return option.Label
		}
	}
	return answer
}
