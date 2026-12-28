//go:build unix

package process

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitForPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := readFileIfExists(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for pid file %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProcessCleanExitAndPipes(t *testing.T) {
	baseline := goroutineCount()
	p, err := Start(context.Background(), helperSpec("exit0"))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if p.PID() <= 0 {
		t.Fatalf("expected positive pid, got %d", p.PID())
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("expected clean wait, got %v", err)
	}
	if p.Crash() != nil {
		t.Fatalf("expected no crash, got %v", p.Crash())
	}
	data, err := io.ReadAll(p.Stdout())
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if strings.TrimSpace(string(data)) != "ready" {
		t.Fatalf("unexpected stdout: %q", string(data))
	}
	if err := p.Stdout().Close(); err != nil {
		t.Fatalf("close stdout: %v", err)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func TestProcessCrashAttribution(t *testing.T) {
	baseline := goroutineCount()
	p, err := Start(context.Background(), helperSpec("exit3"))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	err = p.Wait()
	if err == nil {
		t.Fatal("expected crash error")
	}
	var exitErr *ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected *ExitError, got %T: %v", err, err)
	}
	if exitErr.ExitCode != 3 {
		t.Fatalf("expected exit code 3, got %d", exitErr.ExitCode)
	}
	if !strings.Contains(exitErr.Stderr, "crash-detail") {
		t.Fatalf("stderr missing detail: %q", exitErr.Stderr)
	}
	if p.Crash() == nil {
		t.Fatal("expected Crash() to report unexpected exit")
	}
	if !errors.Is(err, exitErr.Cause) {
		t.Fatal("exit error should unwrap to underlying cause")
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("stop after crash: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func TestProcessStderrBounded(t *testing.T) {
	spec := helperSpec("stderr-large")
	spec.MaxStderrBytes = 128
	p, err := Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	err = p.Wait()
	if err == nil {
		t.Fatal("expected crash error")
	}
	var exitErr *ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected *ExitError, got %T", err)
	}
	if len(exitErr.Stderr) > 128 {
		t.Fatalf("stderr exceeded bound: %d", len(exitErr.Stderr))
	}
	if !strings.Contains(exitErr.Stderr, "TAIL-MARKER") {
		t.Fatalf("bounded stderr lost tail marker: %q", exitErr.Stderr)
	}
	if exitErr.ExitCode != 2 {
		t.Fatalf("unexpected exit code %d", exitErr.ExitCode)
	}
	_ = p.Stop(context.Background())
}

func TestProcessStopGraceful(t *testing.T) {
	baseline := goroutineCount()
	p, err := Start(context.Background(), helperSpec("sleep"))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	start := time.Now()
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("graceful stop took too long: %v", elapsed)
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("intentional stop should not be a crash: %v", err)
	}
	if p.Crash() != nil {
		t.Fatalf("intentional stop should not report crash: %v", p.Crash())
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("second stop: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func TestProcessStopEscalatesAfterGrace(t *testing.T) {
	baseline := goroutineCount()
	spec := helperSpec("ignore-term")
	spec.GracePeriod = 100 * time.Millisecond
	p, err := Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	start := time.Now()
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 80*time.Millisecond {
		t.Fatalf("stop returned before grace period: %v", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("stop took too long: %v", elapsed)
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("wait after forced stop: %v", err)
	}
	assertNoGoroutineLeak(t, baseline)
}

func TestProcessStopHonorsContextDeadline(t *testing.T) {
	baseline := goroutineCount()
	spec := helperSpec("ignore-term")
	spec.GracePeriod = 5 * time.Second
	p, err := Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := p.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("context deadline did not escalate quickly: %v", elapsed)
	}
	_ = p.Wait()
	assertNoGoroutineLeak(t, baseline)
}

func TestProcessGroupCleanupOnStop(t *testing.T) {
	baseline := goroutineCount()
	pidFile := t.TempDir() + "/grandchild.pid"
	p, err := Start(context.Background(), helperSpec("spawn-grandchild", pidFile))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	grandchildPID := waitForPIDFile(t, pidFile)
	if !processAlive(grandchildPID) {
		t.Fatalf("grandchild %d should be alive before stop", grandchildPID)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}
	waitForExit(t, grandchildPID)
	assertNoGoroutineLeak(t, baseline)
}

func TestProcessContextCancellationCleansGroup(t *testing.T) {
	baseline := goroutineCount()
	pidFile := t.TempDir() + "/grandchild.pid"
	ctx, cancel := context.WithCancel(context.Background())
	p, err := Start(ctx, helperSpec("spawn-grandchild", pidFile))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	grandchildPID := waitForPIDFile(t, pidFile)
	cancel()
	select {
	case <-p.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("process did not stop after context cancellation")
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("context cancellation should not be reported as crash: %v", err)
	}
	waitForExit(t, grandchildPID)
	assertNoGoroutineLeak(t, baseline)
}

func TestStartRejectsEmptyCommandAndCancelledContext(t *testing.T) {
	if _, err := Start(context.Background(), Spec{}); err == nil {
		t.Fatal("expected empty command error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Start(ctx, helperSpec("sleep")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestTailBuffer(t *testing.T) {
	b := newTailBuffer(4)
	_, _ = b.Write([]byte("abc"))
	if b.String() != "abc" {
		t.Fatalf("unexpected buffer: %q", b.String())
	}
	_, _ = b.Write([]byte("de"))
	if b.String() != "bcde" {
		t.Fatalf("unexpected buffer: %q", b.String())
	}
	_, _ = b.Write([]byte("012345"))
	if b.String() != "2345" {
		t.Fatalf("unexpected buffer after large write: %q", b.String())
	}
	if b.Len() != 4 {
		t.Fatalf("unexpected length: %d", b.Len())
	}
}

func readProcessOutput(t *testing.T, spec Spec) string {
	t.Helper()
	p, err := Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("wait: %v", err)
	}
	data, err := io.ReadAll(p.Stdout())
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	_ = p.Stdout().Close()
	_ = p.Stop(context.Background())
	return strings.TrimSpace(string(data))
}

func TestProcessEnvironmentIsolationAndAllowlist(t *testing.T) {
	t.Setenv("PROCESS_TEST_ENV", "parent-value")
	spec := helperSpec("print-env", "PROCESS_TEST_ENV")
	spec.Env = []string{"GO_WANT_HELPER_PROCESS=1"}
	if got := readProcessOutput(t, spec); got != "" {
		t.Fatalf("isolated env leaked parent value: %q", got)
	}
	spec.Env = []string{"GO_WANT_HELPER_PROCESS=1", "PROCESS_TEST_ENV=explicit"}
	if got := readProcessOutput(t, spec); got != "explicit" {
		t.Fatalf("explicit env not applied: %q", got)
	}
	spec.Env = []string{"GO_WANT_HELPER_PROCESS=1", "PROCESS_TEST_ENV"}
	if got := readProcessOutput(t, spec); got != "parent-value" {
		t.Fatalf("allowlisted env not applied: %q", got)
	}
}
