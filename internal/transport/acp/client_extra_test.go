package acp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

func TestParseUpdateAcceptsArrayAndSyntheticContent(t *testing.T) {
	raw := []byte(`{"sessionUpdate":"tool_call_update","toolCallId":"tool-1","title":"run","status":"completed","content":[{"type":"text","text":"part one"},{"type":"text","text":" part two"}],"_meta":{"opencode":{"synthetic":true}}}`)
	update := parseUpdate("sess-1", raw)
	if update.Text != "part one part two" {
		t.Fatalf("array content text = %q", update.Text)
	}
	if update.ToolCallID != "tool-1" || update.ToolName != "run" {
		t.Fatalf("unexpected tool update: %+v", update)
	}
	if !update.Synthetic {
		t.Fatalf("expected synthetic metadata to be decoded: %+v", update)
	}
	objectUpdate := parseUpdate("sess-1", []byte(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"}}`))
	if objectUpdate.Text != "hello" || objectUpdate.Synthetic {
		t.Fatalf("object content decode regressed: %+v", objectUpdate)
	}
}

func TestClearPendingPermissionsBySession(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()

	requests := make(chan PermissionRequest, 2)
	client.SetPermissionHandler(func(req PermissionRequest) { requests <- req })
	responses := make(chan jsonrpc.Message, 2)
	go func() {
		responses <- peer.readMessage()
		responses <- peer.readMessage()
	}()
	peer.writeAsync(jsonrpc.Message{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`"p1"`),
		Method:  MethodRequestPermission,
		Params:  json.RawMessage(`{"sessionId":"sess-1","toolCall":{"toolCallId":"t1"},"options":[{"optionId":"a","kind":"allow_once"}]}`),
	})
	peer.writeAsync(jsonrpc.Message{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`"p2"`),
		Method:  MethodRequestPermission,
		Params:  json.RawMessage(`{"sessionId":"sess-2","toolCall":{"toolCallId":"t2"},"options":[{"optionId":"b","kind":"allow_once"}]}`),
	})
	<-requests
	<-requests
	client.ClearPendingPermissions("sess-1")
	first := <-responses
	if first.IDString() != "p1" || !jsonContains(first.Result, `"outcome":"cancelled"`) {
		t.Fatalf("expected cancelled response for sess-1, got %+v", first)
	}
	if err := client.ResolvePermission("p2", core.ApprovalAllow); err != nil {
		t.Fatalf("pending permission for another session must remain resolvable: %v", err)
	}
	second := <-responses
	if second.IDString() != "p2" || !jsonContains(second.Result, `"opt-allow"`) && !jsonContains(second.Result, `"b"`) {
		t.Fatalf("unexpected resolution for sess-2: %+v", second)
	}
}

func TestIsSessionNotFoundRecognizesResourceNotFound(t *testing.T) {
	if !IsSessionNotFound(&jsonrpc.RPCError{Code: CodeResourceNotFound, Message: "resource not found"}) {
		t.Fatal("expected -32002 not found to be recognized")
	}
	if IsSessionNotFound(&jsonrpc.RPCError{Code: CodeResourceNotFound, Message: "permission denied"}) {
		t.Fatal("expected -32002 without not found text to stay unclassified")
	}
	if !IsSessionNotFound(&jsonrpc.RPCError{Code: CodeSessionNotFound, Message: "missing"}) {
		t.Fatal("expected -32001 to be recognized")
	}
}

func TestSetModelSendsNativeMethod(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()
	requestCh := make(chan jsonrpc.Message, 1)
	go func() {
		msg := peer.readMessage()
		requestCh <- msg
		peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{}`)})
	}()
	if err := client.SetModel(context.Background(), "sess-1", "provider/model"); err != nil {
		t.Fatalf("set model: %v", err)
	}
	msg := <-requestCh
	if msg.Method != MethodSessionSetModel {
		t.Fatalf("method=%q want %q", msg.Method, MethodSessionSetModel)
	}
	var params map[string]string
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		t.Fatalf("decode params: %v", err)
	}
	if params["sessionId"] != "sess-1" || params["modelId"] != "provider/model" {
		t.Fatalf("unexpected set model params: %+v", params)
	}
}
