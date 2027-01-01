package grok

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/port"
)

func TestGrokHistoryWorkDirPrefersRecordedSession(t *testing.T) {
	drv := New(Config{WorkDir: "/fallback"})
	drv.sessions["kept"] = core.Session{ID: "kept", WorkDir: "/recorded"}
	if got := drv.historyWorkDir(context.Background(), "kept"); got != "/recorded" {
		t.Fatalf("recorded workdir = %q", got)
	}
	if got := drv.historyWorkDir(context.Background(), "missing"); got != "/fallback" {
		t.Fatalf("fallback workdir = %q", got)
	}
}

func TestGrokHistoryReadsStreamedChunksWithListedWorkDir(t *testing.T) {
	t.Setenv("GO_WANT_GROK_HISTORY_MODE", "chunks")
	drv := startDriverForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "/repo"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	drv.mu.Lock()
	stored := drv.sessions[session.ID]
	stored.WorkDir = ""
	drv.sessions[session.ID] = stored
	drv.cfg.WorkDir = "/other"
	drv.mu.Unlock()

	page, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: session.ID})
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(page.Turns) != 1 || page.Turns[0].ID != "prompt-1" || page.Turns[0].Prompt != "hello" || page.Turns[0].Status != port.TurnStatusCompleted {
		t.Fatalf("turn=%+v", page.Turns)
	}
	if len(page.Turns[0].Items) != 2 || page.Turns[0].Items[1].Text != "world" {
		t.Fatalf("items=%+v", page.Turns[0].Items)
	}
}

func TestGrokHistoryNotFoundAndMethodFallback(t *testing.T) {
	t.Run("missing method", func(t *testing.T) {
		t.Setenv("GO_WANT_GROK_HISTORY_MODE", "missing")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		session, err := drv.CreateSession(ctx, core.CreateSessionRequest{WorkDir: "/repo"})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		page, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: session.ID})
		if err != nil || len(page.Turns) != 0 {
			t.Fatalf("page=%+v err=%v", page, err)
		}
	})
	t.Run("session not found", func(t *testing.T) {
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: "missing"})
		if !errors.Is(err, core.ErrSessionNotFound) {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("resource not found", func(t *testing.T) {
		t.Setenv("GO_WANT_GROK_HISTORY_MODE", "resource-not-found")
		drv := startDriverForTest(t)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, err := drv.ReadHistory(ctx, port.HistoryRequest{SessionID: "missing"})
		if !errors.Is(err, core.ErrSessionNotFound) {
			t.Fatalf("err=%v", err)
		}
	})
}
