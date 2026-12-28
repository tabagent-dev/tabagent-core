package minimax

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

func assertAuthenticationError(t *testing.T, err error, operation string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected authentication error", operation)
	}
	if !errors.Is(err, core.KindAuthRequired) {
		t.Fatalf("%s: expected KindAuthRequired, got %v", operation, err)
	}
	if !errors.Is(err, core.ErrAuthenticationRequired) {
		t.Fatalf("%s: expected ErrAuthenticationRequired, got %v", operation, err)
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32000 || !strings.Contains(strings.ToLower(rpcErr.Message), "authentication required") {
		t.Fatalf("%s: expected wrapped RPCError(-32000), got %v", operation, err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) || structured.Driver != "minimax" || structured.Operation != operation || structured.Cause == nil {
		t.Fatalf("%s: expected structured error with cause, got %#v", operation, err)
	}
}

func TestMiniMaxAuthenticationRequiredClassification(t *testing.T) {
	t.Run("start", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_AUTH_REQUIRED", "initialize")
		drv := New(stubConfig())
		t.Cleanup(func() { _ = drv.Close(context.Background()) })
		err := drv.Start(context.Background())
		assertAuthenticationError(t, err, "Start")
	})
	t.Run("create session", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_AUTH_REQUIRED", "session/new")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
		assertAuthenticationError(t, err, "CreateSession")
	})
	t.Run("prompt stream", func(t *testing.T) {
		t.Setenv("GO_WANT_ACP_STUB_AUTH_REQUIRED", "session/prompt")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		stream, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "hello"})
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		var streamErr error
		for _, nextErr := range core.Events(ctx, stream) {
			if nextErr != nil {
				streamErr = nextErr
			}
		}
		assertAuthenticationError(t, streamErr, "stream.Next")
	})
}
