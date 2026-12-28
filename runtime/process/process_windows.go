//go:build windows

package process

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
)

func configureProcess(cmd *exec.Cmd) {
	// The default creation flags are sufficient; tree teardown uses taskkill.
}

func terminateGroupGraceful(pid int) error {
	return terminateGroupForce(pid)
}

func terminateGroupForce(pid int) error {
	if pid <= 0 {
		return nil
	}
	if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run(); err == nil {
		return nil
	}
	if proc, err := os.FindProcess(pid); err == nil {
		_ = proc.Kill()
	}
	return nil
}

func processExitInfo(err error) (int, string) {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), ""
	}
	return -1, ""
}
