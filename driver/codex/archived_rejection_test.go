package codex

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

func assertArchivedRejection(t *testing.T, err error, operation string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected archived rejection, got nil", operation)
	}
	if !errors.Is(err, core.KindNativeRejection) {
		t.Fatalf("%s: expected KindNativeRejection, got %v", operation, err)
	}
	if !errors.Is(err, core.ErrSessionArchived) {
		t.Fatalf("%s: expected ErrSessionArchived, got %v", operation, err)
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32600 {
		t.Fatalf("%s: expected wrapped RPCError(-32600), got %v", operation, err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) || structured.Operation != operation {
		t.Fatalf("%s: expected structured error with operation, got %v", operation, err)
	}
}

func TestCodexArchivedSessionRejections(t *testing.T) {
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := drv.SetSessionArchived(ctx, session.ID, true); err != nil {
		t.Fatalf("archive session: %v", err)
	}
	if _, err := drv.Send(ctx, core.SendRequest{SessionID: session.ID, Prompt: "hello archived"}); err != nil {
		assertArchivedRejection(t, err, "Send")
	}
	if _, err := drv.ResumeSession(ctx, core.ResumeSessionRequest{SessionID: session.ID}); err != nil {
		assertArchivedRejection(t, err, "ResumeSession")
	}
	if err := drv.RenameSession(ctx, session.ID, "renamed archived"); err != nil {
		assertArchivedRejection(t, err, "RenameSession")
	}
}

func TestCodexUnarchiveArchivedErrorIsNotArchivedSentinel(t *testing.T) {
	t.Setenv("GO_WANT_CODEX_STUB_UNARCHIVE_ARCHIVED_ERROR", "1")
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "work"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := drv.SetSessionArchived(ctx, session.ID, true); err != nil {
		t.Fatalf("archive session: %v", err)
	}
	err = drv.SetSessionArchived(ctx, session.ID, false)
	if err == nil {
		t.Fatal("expected unarchive rejection")
	}
	if !errors.Is(err, core.KindNativeRejection) {
		t.Fatalf("expected KindNativeRejection, got %v", err)
	}
	if errors.Is(err, core.ErrSessionArchived) {
		t.Fatalf("thread/unarchive must not report ErrSessionArchived: %v", err)
	}
	var rpcErr *jsonrpc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32600 {
		t.Fatalf("expected wrapped RPCError(-32600), got %v", err)
	}
}

func TestClassifyCodexRPCErrorArchived(t *testing.T) {
	cases := []struct {
		name      string
		operation string
		method    string
		message   string
	}{
		{name: "archived session", operation: "Send", method: "turn/start", message: "session 01a23f42 is archived. Run `codex unarchive` first."},
		{name: "archived thread", operation: "ResumeSession", method: "thread/resume", message: "Thread 01a23f42 is archived"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rpc := &jsonrpc.RPCError{Code: -32600, Message: tc.message}
			err := classifyCodexRPCError(tc.operation, tc.method, rpc)
			assertArchivedRejection(t, err, tc.operation)
		})
	}
}

func assertRPCRejectionCause(t *testing.T, err error, want *jsonrpc.RPCError) {
	t.Helper()
	if !errors.Is(err, core.KindNativeRejection) {
		t.Fatalf("expected KindNativeRejection, got %v", err)
	}
	var got *jsonrpc.RPCError
	if !errors.As(err, &got) || got != want {
		t.Fatalf("expected original RPCError cause, got %v", err)
	}
}

func TestClassifyCodexRPCErrorNonArchived(t *testing.T) {
	t.Run("unrelated invalid request", func(t *testing.T) {
		rpc := &jsonrpc.RPCError{Code: -32600, Message: "invalid parameters"}
		err := classifyCodexRPCError("Send", "turn/start", rpc)
		assertRPCRejectionCause(t, err, rpc)
		if errors.Is(err, core.ErrSessionArchived) {
			t.Fatalf("unrelated -32600 must not match ErrSessionArchived: %v", err)
		}
	})
	t.Run("thread unarchive exclusion", func(t *testing.T) {
		rpc := &jsonrpc.RPCError{Code: -32600, Message: "session abc is archived"}
		err := classifyCodexRPCError("SetSessionArchived", "thread/unarchive", rpc)
		assertRPCRejectionCause(t, err, rpc)
		if errors.Is(err, core.ErrSessionArchived) {
			t.Fatalf("thread/unarchive must not match ErrSessionArchived: %v", err)
		}
	})
	t.Run("method not found", func(t *testing.T) {
		rpc := &jsonrpc.RPCError{Code: -32601, Message: "method not found"}
		err := classifyCodexRPCError("ListSkills", "skills/list", rpc)
		assertRPCRejectionCause(t, err, rpc)
		if errors.Is(err, core.ErrSessionNotFound) {
			t.Fatalf("method not found must not match ErrSessionNotFound: %v", err)
		}
	})
}

func TestClassifyCodexRPCErrorFailureAndPriority(t *testing.T) {
	t.Run("internal error remains native failure", func(t *testing.T) {
		rpc := &jsonrpc.RPCError{Code: -32603, Message: "session abc is archived"}
		err := classifyCodexRPCError("ResumeSession", "thread/resume", rpc)
		if !errors.Is(err, core.KindNativeFailure) || errors.Is(err, core.ErrSessionArchived) {
			t.Fatalf("expected KindNativeFailure without archived sentinel, got %v", err)
		}
		var got *jsonrpc.RPCError
		if !errors.As(err, &got) || got != rpc {
			t.Fatalf("expected original RPCError cause, got %v", err)
		}
	})
	t.Run("authentication required keeps priority", func(t *testing.T) {
		rpc := &jsonrpc.RPCError{Code: -32000, Message: "Authentication required: please sign in"}
		err := classifyCodexRPCError("CreateSession", "thread/start", rpc)
		if !errors.Is(err, core.KindAuthRequired) || !errors.Is(err, core.ErrAuthenticationRequired) {
			t.Fatalf("expected KindAuthRequired, got %v", err)
		}
		var got *jsonrpc.RPCError
		if !errors.As(err, &got) || got != rpc {
			t.Fatalf("expected original RPCError cause, got %v", err)
		}
	})
	t.Run("session not found keeps priority", func(t *testing.T) {
		rpc := &jsonrpc.RPCError{Code: -32001, Message: "session not found"}
		err := classifyCodexRPCError("ResumeSession", "thread/resume", rpc)
		if !errors.Is(err, core.ErrSessionNotFound) || !errors.Is(err, core.KindNativeRejection) {
			t.Fatalf("expected ErrSessionNotFound rejection, got %v", err)
		}
	})
	t.Run("transport failure remains native failure", func(t *testing.T) {
		cause := errors.New("connection reset")
		err := classifyCodexRPCError("ListSessions", "thread/list", cause)
		if !errors.Is(err, core.KindNativeFailure) || !errors.Is(err, cause) {
			t.Fatalf("expected KindNativeFailure with cause, got %v", err)
		}
	})
}

func TestCodexAuthRequiredVariants(t *testing.T) {
	cases := []struct {
		name    string
		code    int
		message string
	}{
		{name: "401 unauthorized", code: -32603, message: "401 Unauthorized: invalid credentials"},
		{name: "token revoked", code: -32603, message: "token_revoked"},
		{name: "invalid token", code: -32600, message: "invalid_token"},
		{name: "auth required", code: -32603, message: "auth required"},
		{name: "authentication required", code: -32000, message: "Authentication required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rpc := &jsonrpc.RPCError{Code: tc.code, Message: tc.message}
			err := classifyCodexRPCError("ReadUsage", "account/rateLimits/read", rpc)
			if !errors.Is(err, core.KindAuthRequired) || !errors.Is(err, core.ErrAuthenticationRequired) {
				t.Fatalf("expected auth-required classification, got %v", err)
			}
			var got *jsonrpc.RPCError
			if !errors.As(err, &got) || got != rpc {
				t.Fatalf("expected original RPCError cause, got %v", err)
			}
		})
	}
	t.Run("auth priority over archived rejection", func(t *testing.T) {
		rpc := &jsonrpc.RPCError{Code: -32600, Message: "session abc is archived: 401 unauthorized"}
		err := classifyCodexRPCError("Send", "turn/start", rpc)
		if !errors.Is(err, core.KindAuthRequired) || errors.Is(err, core.ErrSessionArchived) {
			t.Fatalf("auth must win over archived classification, got %v", err)
		}
	})
	t.Run("unrelated server error remains native failure", func(t *testing.T) {
		rpc := &jsonrpc.RPCError{Code: -32603, Message: "internal failure"}
		err := classifyCodexRPCError("ReadUsage", "account/rateLimits/read", rpc)
		if !errors.Is(err, core.KindNativeFailure) || errors.Is(err, core.ErrAuthenticationRequired) {
			t.Fatalf("expected native failure, got %v", err)
		}
	})
}
