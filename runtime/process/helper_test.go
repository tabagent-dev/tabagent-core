package process

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"testing"
	"time"
)

const helperEnv = "GO_WANT_HELPER_PROCESS"

func TestHelperProcess(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		return
	}
	mode, args := helperModeArgs(os.Args)
	switch mode {
	case "exit0":
		_, _ = fmt.Fprintln(os.Stdout, "ready")
		os.Exit(0)
	case "exit3":
		_, _ = fmt.Fprintln(os.Stderr, "crash-detail")
		os.Exit(3)
	case "stderr-large":
		chunk := make([]byte, 4096)
		for i := range chunk {
			chunk[i] = 'x'
		}
		for i := 0; i < 64; i++ {
			_, _ = os.Stderr.Write(chunk)
		}
		_, _ = os.Stderr.WriteString("TAIL-MARKER")
		os.Exit(2)
	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "print-env":
		key := ""
		if len(args) > 0 {
			key = args[0]
		}
		_, _ = fmt.Fprintln(os.Stdout, os.Getenv(key))
		os.Exit(0)
	case "ignore-term":
		ignoreTerminationSignal()
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "grandchild-ignore-term":
		writePIDFile(args)
		ignoreTerminationSignal()
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "spawn-grandchild":
		spawnGrandchild(args)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	default:
		_, _ = fmt.Fprintln(os.Stderr, "unknown helper mode: "+mode)
		os.Exit(97)
	}
}

func helperModeArgs(all []string) (string, []string) {
	for i, arg := range all {
		if arg == "--" && i+1 < len(all) {
			return all[i+1], all[i+2:]
		}
	}
	return "exit0", nil
}

func writePIDFile(args []string) {
	if len(args) < 1 {
		os.Exit(98)
	}
	if err := os.WriteFile(args[0], []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		os.Exit(99)
	}
}

func spawnGrandchild(args []string) {
	if len(args) < 1 {
		os.Exit(98)
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess", "--", "grandchild-ignore-term", args[0])
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	if err := cmd.Start(); err != nil {
		os.Exit(96)
	}
}

func helperSpec(mode string, extra ...string) Spec {
	args := []string{"-test.run=TestHelperProcess", "--", mode}
	args = append(args, extra...)
	return Spec{
		Command:        os.Args[0],
		Args:           args,
		Env:            append(os.Environ(), helperEnv+"=1"),
		GracePeriod:    150 * time.Millisecond,
		MaxStderrBytes: 1024,
	}
}

func assertNoGoroutineLeak(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		runtime.GC()
		now := runtime.NumGoroutine()
		if now <= baseline+2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine leak: baseline=%d now=%d", baseline, now)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
