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

func TestSettingsUpdateErrorClassification(t *testing.T) {
	t.Run("jsonrpc rejection", func(t *testing.T) {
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
	})
	t.Run("pirpc rejection", func(t *testing.T) {
		cause := &pirpc.CommandError{Command: "set_thinking_level", Message: "unsupported effort"}
		err := SettingsUpdateError("demo", "UpdateSettings", cause)
		if !errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("expected KindNativeRejection, got %v", err)
		}
		var cmdErr *pirpc.CommandError
		if !errors.As(err, &cmdErr) || cmdErr.Command != "set_thinking_level" {
			t.Fatalf("expected wrapped CommandError, got %v", err)
		}
	})
	t.Run("transport and process faults remain native failure", func(t *testing.T) {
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
	})
}
