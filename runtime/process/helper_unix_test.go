//go:build unix

package process

import (
	"os/signal"
	"syscall"
)

func ignoreTerminationSignal() {
	signal.Ignore(syscall.SIGTERM)
}
