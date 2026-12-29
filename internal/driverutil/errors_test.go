package driverutil

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
	"github.com/tabagent-dev/tabagent-core/internal/transport/pirpc"
)

func TestSettingsUpdateErrorJSONRPCRejection(t *testing.T) {
	cause := &jsonrpc.RPCError{Code: -32602, Message: "unsupported effort"}
	err := SettingsUpdateError("demo", "UpdateSettings", cause)
	if !errors.Is(err, core.KindNativeRejection) {
		t.Fatalf("expected KindNativeRejection, got %v", err)
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32602 {
		t.Fatalf("expected wrapped RPCError, got %v", err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) || structured.Operation != "UpdateSettings" {
		t.Fatalf("expected structured error, got %#v", err)
	}
}

func TestSettingsUpdateErrorPIRPCRejection(t *testing.T) {
	cause := &pirpc.CommandError{Command: "set_thinking_level", Message: "unsupported effort"}
	err := SettingsUpdateError("demo", "UpdateSettings", cause)
	if !errors.Is(err, core.KindNativeRejection) {
		t.Fatalf("expected KindNativeRejection, got %v", err)
	}
	var cmdErr *pirpc.CommandError
	if !errors.As(err, &cmdErr) || cmdErr.Command != "set_thinking_level" {
		t.Fatalf("expected wrapped CommandError, got %v", err)
	}
}

func TestACPErrorAuthenticationRequired(t *testing.T) {
	cause := &jsonrpc.RPCError{Code: -32000, Message: "Authentication required: please sign in"}
	err := ACPError("demo", "CreateSession", cause)
	if !errors.Is(err, core.KindAuthRequired) {
		t.Fatalf("expected KindAuthRequired, got %v", err)
	}
	if !errors.Is(err, core.ErrAuthenticationRequired) {
		t.Fatalf("expected ErrAuthenticationRequired in cause chain, got %v", err)
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32000 {
		t.Fatalf("expected wrapped RPCError, got %v", err)
	}
}

func TestACPErrorNonAuthRPCRejection(t *testing.T) {
	cause := &jsonrpc.RPCError{Code: -32000, Message: "other rejection"}
	err := ACPError("demo", "CreateSession", cause)
	if !errors.Is(err, core.KindNativeFailure) || errors.Is(err, core.KindAuthRequired) {
		t.Fatalf("expected KindNativeFailure, got %v", err)
	}
}

func TestSettingsUpdateErrorTransportFaultsRemainNativeFailure(t *testing.T) {
	cases := []error{
		io.ErrUnexpectedEOF,
		context.DeadlineExceeded,
		jsonrpc.ErrClosed,
		&jsonrpc.MalformedFrameError{Line: 1, Err: errors.New("invalid json")},
		&pirpc.MalformedFrameError{Line: 1, Err: errors.New("invalid json")},
		pirpc.ErrClosed,
		errors.New("process exited"),
	}
	for _, cause := range cases {
		err := SettingsUpdateError("demo", "UpdateSettings", cause)
		if !errors.Is(err, core.KindNativeFailure) {
			t.Fatalf("expected KindNativeFailure for %T, got %v", cause, err)
		}
		if errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("unexpected KindNativeRejection for %T: %v", cause, err)
		}
		if errors.Unwrap(err) == nil {
			t.Fatalf("cause chain lost for %T", cause)
		}
	}
}
