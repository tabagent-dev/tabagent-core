package codex

import (
	"errors"
	"strings"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/driverutil"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

const (
	codexRPCAuthFailed     = -32000
	codexRPCInvalidRequest = -32600
	codexRPCServerError    = -32603
)

// classifyCodexRPCError classifies a Codex app-server operation failure.
// Authentication-required and session-not-found rejections keep priority.
// Archived-session rejections preserve both the archived sentinel and the
// original JSON-RPC error. Server errors remain native failures; other
// semantic JSON-RPC rejections become native rejections with the original
// transport error preserved as the cause.
func classifyCodexRPCError(operation, method string, err error) error {
	if err == nil {
		return nil
	}
	if isCodexAuthRequired(err) || errors.Is(err, core.ErrAuthenticationRequired) {
		return driverutil.AuthenticationRequiredError(driverName, operation, err)
	}
	if !jsonrpc.IsMethodNotFound(err) && isSessionNotFound(err) {
		return driverutil.NotFoundError(driverName, operation, core.ErrSessionNotFound, err)
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) {
		return driverutil.OperationError(driverName, operation, core.KindNativeFailure, err)
	}
	if rpcErr.Code == codexRPCServerError {
		return driverutil.OperationError(driverName, operation, core.KindNativeFailure, err)
	}
	if isCodexArchivedRejection(method, rpcErr) {
		return driverutil.OperationError(driverName, operation, core.KindNativeRejection, errors.Join(err, core.ErrSessionArchived))
	}
	return driverutil.OperationError(driverName, operation, core.KindNativeRejection, err)
}

func isCodexAuthRequired(err error) bool {
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	lower := strings.ToLower(rpcErr.Message)
	if rpcErr.Code == codexRPCAuthFailed && strings.Contains(lower, "authentication required") {
		return true
	}
	if rpcErr.Code != codexRPCAuthFailed && rpcErr.Code != codexRPCServerError && rpcErr.Code != codexRPCInvalidRequest {
		return false
	}
	return strings.Contains(lower, "401 unauthorized") ||
		strings.Contains(lower, "token_revoked") ||
		strings.Contains(lower, "invalid_token") ||
		strings.Contains(lower, "authentication required") ||
		strings.Contains(lower, "auth required")
}

func isCodexArchivedRejection(method string, rpcErr *jsonrpc.RPCError) bool {
	if rpcErr == nil || rpcErr.Code != codexRPCInvalidRequest || method == "thread/unarchive" {
		return false
	}
	message := strings.ToLower(strings.TrimSpace(rpcErr.Message))
	return (strings.Contains(message, "session ") || strings.Contains(message, "thread ")) &&
		strings.Contains(message, " is archived")
}
