package driverutil

import (
	"errors"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/internal/transport/pirpc"
)

// SettingsUpdateError wraps a settings update failure and classifies explicit
// native protocol rejections as core.KindNativeRejection. Transport, process,
// and encoding failures remain core.KindNativeFailure. The original error is
// always retained as the cause so errors.Is and errors.As can inspect it.
func SettingsUpdateError(driver, operation string, err error) error {
	kind := core.KindNativeFailure
	var rpcErr *jsonrpc.RPCError
	var commandErr *pirpc.CommandError
	if errors.As(err, &rpcErr) || errors.As(err, &commandErr) {
		kind = core.KindNativeRejection
	}
	return OperationError(driver, operation, kind, err)
}
