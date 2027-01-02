package acp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

func TestSessionUpdatesKeepsDirectTurns(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()
	go func() {
		msg := peer.readMessage()
		var params map[string]any
		_ = json.Unmarshal(msg.Params, &params)
		if params["cwd"] != "/repo" || params["stream"] != true {
			t.Errorf("params = %#v", params)
		}
		peer.writeMessage(jsonrpc.Message{
			JSONRPC: "2.0", ID: msg.ID,
			Result: json.RawMessage(`{"turns":[{"id":"t1","status":"completed","prompt":"hi"}],"nextCursor":"c2"}`),
		})
	}()
	page, err := client.SessionUpdatesInWorkspace(context.Background(), "s1", "/repo", "", 0)
	if err != nil || len(page.Turns) != 1 || page.Turns[0].Prompt != "hi" || page.NextCursor != "c2" {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestSessionUpdatesCollectsChunksAndInlineUpdates(t *testing.T) {
	t.Run("chunks", func(t *testing.T) {
		page := readHistoryFixture(t, true, `{"totalCount":7,"chunkCount":1}`)
		if page.Turns[0].ID != "prompt-1" || page.Turns[0].Prompt != "hello" || page.Turns[0].Status != "completed" {
			t.Fatalf("turn=%+v", page.Turns[0])
		}
		if !historyItemText(page, "reasoning", "think") || !historyItemText(page, "message", "done") {
			t.Fatalf("items=%+v", page.Turns[0].Items)
		}
		tool := historyTool(t, page)
		if tool.ID != "call-1" || tool.Status != "completed" || !strings.Contains(tool.Text, "diff main.go") || !strings.Contains(tool.Text, "body") {
			t.Fatalf("tool=%+v", tool)
		}
	})
	t.Run("inline", func(t *testing.T) {
		page := readHistoryFixture(t, false, `{"updates":`+historyFixtureRecords()+`,"totalCount":7}`)
		if len(page.Turns) != 1 || page.Turns[0].Prompt != "hello" {
			t.Fatalf("page=%+v", page)
		}
	})
}

func TestSessionUpdatesWaitsForChunkAfterResult(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()
	go func() {
		msg := peer.readMessage()
		peer.writeMessage(jsonrpc.Message{
			JSONRPC: "2.0", ID: msg.ID,
			Result: json.RawMessage(`{"totalCount":1,"chunkCount":1}`),
		})
		time.Sleep(40 * time.Millisecond)
		payload := `{"sessionId":"s1","index":0,"done":true,"updates":[{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"later"}}]}`
		peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", Method: MethodSessionUpdatesChunk, Params: json.RawMessage(payload)})
	}()
	page, err := client.SessionUpdatesInWorkspace(context.Background(), "s1", "/repo", "", 0)
	if err != nil || len(page.Turns) != 1 || page.Turns[0].Prompt != "later" {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestSessionUpdatesRejectsRepeatedChunks(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()
	go func() {
		msg := peer.readMessage()
		for i := 0; i < 2; i++ {
			peer.writeMessage(jsonrpc.Message{
				JSONRPC: "2.0", Method: MethodSessionUpdatesChunk,
				Params: json.RawMessage(`{"sessionId":"s1","index":0,"done":true,"updates":[]}`),
			})
		}
		peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"totalCount":0,"chunkCount":2}`)})
	}()
	if _, err := client.SessionUpdatesInWorkspace(context.Background(), "s1", "/repo", "", 0); err == nil {
		t.Fatal("expected repeated chunk to fail")
	}
}

func readHistoryFixture(t *testing.T, streamed bool, result string) HistoryPage {
	t.Helper()
	client, peer, cleanup := newACPClient(t)
	t.Cleanup(cleanup)
	go func() {
		msg := peer.readMessage()
		if streamed {
			payload := `{"sessionId":"s1","index":0,"done":true,"updates":` + historyFixtureRecords() + `}`
			peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", Method: MethodSessionUpdatesChunk, Params: json.RawMessage(payload)})
		}
		peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(result)})
	}()
	page, err := client.SessionUpdatesInWorkspace(context.Background(), "s1", "/repo", "", 0)
	if err != nil || len(page.Turns) != 1 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	return page
}

func historyFixtureRecords() string {
	return `[
		{"method":"session/update","params":{"sessionId":"s1","_meta":{"promptId":"prompt-1"},"update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"hello"}}}},
		{"method":"session/update","params":{"sessionId":"s1","_meta":{"promptId":"prompt-1"},"update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"think"}}}},
		{"method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"tool_call","toolCallId":"call-1","tool_index":0,"title":"edit"}}},
		{"method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"tool_call_delta_chunk","tool_index":0,"arguments_delta":"body"}}},
		{"method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"tool_call_update","tool_call_id":"call-1","status":"completed","content":{"type":"diff","path":"main.go","oldText":"before","newText":"after"}}}},
		{"method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}},
		{"method":"_x.ai/session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"turn_completed","promptId":"prompt-1","stopReason":"end_turn"}}}
	]`
}

func historyItemText(page HistoryPage, kind, text string) bool {
	for _, item := range page.Turns[0].Items {
		if item.Kind == kind && strings.Contains(item.Text, text) {
			return true
		}
	}
	return false
}

func historyTool(t *testing.T, page HistoryPage) HistoryItem {
	t.Helper()
	for _, item := range page.Turns[0].Items {
		if item.Kind == "tool" {
			return item
		}
	}
	t.Fatal("missing tool item")
	return HistoryItem{}
}
