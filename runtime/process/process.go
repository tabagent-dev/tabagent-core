// Package process provides managed subprocess lifecycle control with
// process-group teardown, bounded diagnostics, and reusable pools.
package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	defaultGracePeriod    = 2 * time.Second
	defaultMaxStderrBytes = 64 * 1024
	stderrDrainTimeout    = 250 * time.Millisecond
)

// Spec describes how a managed subprocess should be launched.
type Spec struct {
	Command        string
	Args           []string
	WorkDir        string
	Env            []string
	GracePeriod    time.Duration
	MaxStderrBytes int
}

func (s Spec) normalized() Spec {
	if s.GracePeriod <= 0 {
		s.GracePeriod = defaultGracePeriod
	}
	if s.MaxStderrBytes <= 0 {
		s.MaxStderrBytes = defaultMaxStderrBytes
	}
	return s
}

// ExitError is the structured crash attribution for an unexpected exit.
type ExitError struct {
	Command  string
	PID      int
	ExitCode int
	Signal   string
	Stderr   string
	Cause    error
}

// Error returns a bounded diagnostic including the captured stderr tail.
func (e *ExitError) Error() string {
	if e == nil {
		return "<nil exit error>"
	}
	var b strings.Builder
	b.WriteString("process ")
	b.WriteString(e.Command)
	fmt.Fprintf(&b, " (pid %d)", e.PID)
	if e.Signal != "" {
		b.WriteString(" terminated by signal ")
		b.WriteString(e.Signal)
	} else {
		fmt.Fprintf(&b, " exited with code %d", e.ExitCode)
	}
	if tail := strings.TrimSpace(e.Stderr); tail != "" {
		b.WriteString(": ")
		b.WriteString(tail)
	}
	return b.String()
}

// Unwrap returns the underlying exec error.
func (e *ExitError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ManagedProcess represents a running child process owned by this SDK.
type ManagedProcess struct {
	spec Spec
	cmd  *exec.Cmd
	pid  int

	stdin      *onceWriteCloser
	stdout     *onceReadCloser
	stderrRead *os.File
	stderrOnce sync.Once
	stderrBuf  *tailBuffer
	stderrDone chan struct{}

	done chan struct{}

	stateMu       sync.Mutex
	exited        bool
	waitErr       error
	stopRequested bool

	stopMu sync.Mutex
}

// Start launches a managed child process bound to ctx.
func Start(ctx context.Context, spec Spec) (*ManagedProcess, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if spec.Command == "" {
		return nil, errors.New("process: empty command")
	}
	spec = spec.normalized()

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("process: create stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		closeFiles(&stdinR, &stdinW)
		return nil, fmt.Errorf("process: create stdout pipe: %w", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		closeFiles(&stdinR, &stdinW, &stdoutR, &stdoutW)
		return nil, fmt.Errorf("process: create stderr pipe: %w", err)
	}

	cmd := exec.Command(spec.Command, spec.Args...)
	cmd.Dir = spec.WorkDir
	if spec.Env != nil {
		cmd.Env = resolveEnv(spec.Env)
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	configureProcess(cmd)

	if err := cmd.Start(); err != nil {
		closeFiles(&stdinR, &stdinW, &stdoutR, &stdoutW, &stderrR, &stderrW)
		return nil, fmt.Errorf("process: start %q: %w", spec.Command, err)
	}

	// The child inherited its ends; close them in the parent.
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()

	p := &ManagedProcess{
		spec:       spec,
		cmd:        cmd,
		pid:        cmd.Process.Pid,
		stdin:      &onceWriteCloser{file: stdinW},
		stdout:     &onceReadCloser{file: stdoutR},
		stderrRead: stderrR,
		stderrBuf:  newTailBuffer(spec.MaxStderrBytes),
		stderrDone: make(chan struct{}),
		done:       make(chan struct{}),
	}

	go p.readStderr()
	go p.waitLoop()
	if ctx.Done() != nil {
		go p.watchContext(ctx)
	}
	return p, nil
}

func resolveEnv(env []string) []string {
	resolved := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.Contains(entry, "=") {
			resolved = append(resolved, entry)
			continue
		}
		if value, ok := os.LookupEnv(entry); ok {
			resolved = append(resolved, entry+"="+value)
		}
	}
	return resolved
}

func closeFiles(files ...**os.File) {
	for _, file := range files {
		if file != nil && *file != nil {
			_ = (*file).Close()
			*file = nil
		}
	}
}

func (p *ManagedProcess) watchContext(ctx context.Context) {
	select {
	case <-ctx.Done():
		_ = p.Stop(context.Background())
	case <-p.done:
	}
}

func (p *ManagedProcess) readStderr() {
	defer close(p.stderrDone)
	defer p.closeStderrRead()
	buf := make([]byte, 32*1024)
	for {
		n, err := p.stderrRead.Read(buf)
		if n > 0 {
			_, _ = p.stderrBuf.Write(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func (p *ManagedProcess) closeStderrRead() {
	p.stderrOnce.Do(func() {
		if p.stderrRead != nil {
			_ = p.stderrRead.Close()
		}
	})
}

func (p *ManagedProcess) waitLoop() {
	err := p.cmd.Wait()

	// Reclaim any descendants that outlived the process-group leader.
	_ = terminateGroupForce(p.pid)

	select {
	case <-p.stderrDone:
	case <-time.After(stderrDrainTimeout):
		p.closeStderrRead()
		<-p.stderrDone
	}

	p.stateMu.Lock()
	intentional := p.stopRequested
	p.stateMu.Unlock()

	var waitErr error
	if !intentional && err != nil {
		code, signal := processExitInfo(err)
		waitErr = &ExitError{
			Command:  p.spec.Command,
			PID:      p.pid,
			ExitCode: code,
			Signal:   signal,
			Stderr:   p.stderrBuf.String(),
			Cause:    err,
		}
	}

	p.stateMu.Lock()
	p.waitErr = waitErr
	p.exited = true
	p.stateMu.Unlock()
	close(p.done)
}

// Stdin returns the writable stdin pipe of the child process.
func (p *ManagedProcess) Stdin() io.WriteCloser {
	return p.stdin
}

// Stdout returns the readable stdout pipe of the child process.
func (p *ManagedProcess) Stdout() io.ReadCloser {
	return p.stdout
}

// PID returns the child process identifier.
func (p *ManagedProcess) PID() int {
	return p.pid
}

// Done closes once the process exited and its diagnostic I/O is drained.
func (p *ManagedProcess) Done() <-chan struct{} {
	return p.done
}

// Wait blocks until the process exits and returns unexpected-exit attribution.
func (p *ManagedProcess) Wait() error {
	<-p.done
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	return p.waitErr
}

// Crash returns crash attribution if the process exited unexpectedly, or nil.
func (p *ManagedProcess) Crash() error {
	p.stateMu.Lock()
	defer p.stateMu.Unlock()
	return p.waitErr
}

// Stop terminates the owned process group gracefully, escalating to a forced
// kill after the grace period or when ctx is cancelled.
func (p *ManagedProcess) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p.stopMu.Lock()
	defer p.stopMu.Unlock()

	p.stateMu.Lock()
	if p.exited {
		p.stateMu.Unlock()
		p.closePipes()
		return nil
	}
	p.stopRequested = true
	p.stateMu.Unlock()

	_ = terminateGroupGraceful(p.pid)

	timer := time.NewTimer(p.spec.GracePeriod)
	defer timer.Stop()

	select {
	case <-p.done:
	case <-timer.C:
		_ = terminateGroupForce(p.pid)
		<-p.done
	case <-ctx.Done():
		_ = terminateGroupForce(p.pid)
		<-p.done
	}

	p.closePipes()
	return nil
}

func (p *ManagedProcess) closePipes() {
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	if p.stdout != nil {
		_ = p.stdout.Close()
	}
	p.closeStderrRead()
}

func (p *ManagedProcess) isDone() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

type onceWriteCloser struct {
	file *os.File
	once sync.Once
	err  error
}

func (w *onceWriteCloser) Write(data []byte) (int, error) {
	return w.file.Write(data)
}

func (w *onceWriteCloser) Close() error {
	w.once.Do(func() {
		w.err = w.file.Close()
	})
	return w.err
}

type onceReadCloser struct {
	file *os.File
	once sync.Once
	err  error
}

func (r *onceReadCloser) Read(data []byte) (int, error) {
	return r.file.Read(data)
}

func (r *onceReadCloser) Close() error {
	r.once.Do(func() {
		r.err = r.file.Close()
	})
	return r.err
}

type tailBuffer struct {
	max  int
	data []byte
}

func newTailBuffer(max int) *tailBuffer {
	if max <= 0 {
		max = defaultMaxStderrBytes
	}
	return &tailBuffer{max: max}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	if n >= b.max {
		b.data = append(b.data[:0], p[n-b.max:]...)
		return n, nil
	}
	if len(b.data)+n > b.max {
		overflow := len(b.data) + n - b.max
		copy(b.data, b.data[overflow:])
		b.data = b.data[:len(b.data)-overflow]
	}
	b.data = append(b.data, p...)
	return n, nil
}

func (b *tailBuffer) String() string {
	return string(b.data)
}

func (b *tailBuffer) Len() int {
	return len(b.data)
}
