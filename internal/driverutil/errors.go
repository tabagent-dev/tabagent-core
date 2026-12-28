package driverutil

import (
	"errors"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/internal/transport/pirpc"
)

// AuthenticationRequiredError wraps an authentication-required rejection while
// preserving both the sentinel and the original cause chain.
func AuthenticationRequiredError(driver, operation string, err error) error {
	if err == nil {
		err = core.ErrAuthenticationRequired
	}
	cause := errors.Join(core.ErrAuthenticationRequired, err)
	return OperationError(driver, operation, core.KindAuthRequired, cause)
}

// ACPError classifies an ACP operation failure, mapping authentication-required
// RPC rejections to core.KindAuthRequired and preserving all other failures as
// core.KindNativeFailure with the original cause intact.
func ACPError(driver, operation string, err error) error {
	if acp.IsAuthenticationRequired(err) {
		return AuthenticationRequiredError(driver, operation, err)
	}
	return OperationError(driver, operation, core.KindNativeFailure, err)
}

// SettingsUpdateError wraps a settings update failure and classifies explicit
// native protocol rejections as core.KindNativeRejection. Authentication
// required rejections use core.KindAuthRequired. Transport, process, and
// encoding failures remain core.KindNativeFailure. The original error is always
// retained as the cause so errors.Is and errors.As can inspect it.
func SettingsUpdateError(driver, operation string, err error) error {
	if acp.IsAuthenticationRequired(err) {
		return AuthenticationRequiredError(driver, operation, err)
	}
	kind := core.KindNativeFailure
	var rpcErr *jsonrpc.RPCError
	var commandErr *pirpc.CommandError
	if errors.As(err, &rpcErr) || errors.As(err, &commandErr) {
		kind = core.KindNativeRejection
	}
	return OperationError(driver, operation, kind, err)
}
