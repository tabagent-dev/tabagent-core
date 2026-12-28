package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/jsonrpc"
)

type testPeer struct {
	t      *testing.T
	reader *bufio.Reader
	writer io.Writer
	mu     sync.Mutex
}

func newACPClient(t *testing.T) (*Client, *testPeer, func()) {
	t.Helper()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	peer := &testPeer{t: t, reader: bufio.NewReader(c2sR), writer: s2cW}
	tr := jsonrpc.New(s2cR, c2sW)
	client := NewClient(tr, ClientOptions{Driver: "test-acp"})
	cleanup := func() {
		_ = tr.Close()
		_ = s2cW.Close()
		_ = c2sR.Close()
	}
	return client, peer, cleanup
}

func (p *testPeer) readMessage() jsonrpc.Message {
	p.t.Helper()
	line, err := p.reader.ReadString('\n')
	if err != nil {
		p.t.Fatalf("peer read: %v", err)
	}
	var msg jsonrpc.Message
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		p.t.Fatalf("peer decode: %v", err)
	}
	return msg
}

func (p *testPeer) writeMessage(msg jsonrpc.Message) {
	p.t.Helper()
	data, err := json.Marshal(msg)
	if err != nil {
		p.t.Fatalf("peer encode: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := p.writer.Write(append(data, '\n')); err != nil {
		p.t.Fatalf("peer write: %v", err)
	}
}

func (p *testPeer) writeAsync(msg jsonrpc.Message) {
	data, _ := json.Marshal(msg)
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = p.writer.Write(append(data, '\n'))
}

func respondACPTestMessage(peer *testPeer, msg jsonrpc.Message) {
	switch msg.Method {
	case MethodInitialize:
		peer.writeMessage(jsonrpc.Message{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Result:  json.RawMessage(`{"protocolVersion":1,"agentInfo":{"name":"agent","version":"1.0"},"models":[{"id":"m1","name":"Model 1"}]}`),
		})
	case MethodSessionNew:
		peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"sessionId":"sess-1"}`)})
	case MethodSessionList:
		peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"sessions":[{"sessionId":"sess-1","cwd":"/tmp","title":"One"}],"nextCursor":"next"}`)})
	case MethodSessionLoad:
		peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"sessionId":"sess-1"}`)})
	}
}

func assertACPInitialize(t *testing.T, client *Client, paramsCh <-chan json.RawMessage) {
	t.Helper()
	initRes, err := client.Initialize(context.Background())
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	if initRes.AgentInfo.Name != "agent" || len(initRes.Models) != 1 {
		t.Fatalf("unexpected initialize result: %+v", initRes)
	}
	var initPayload map[string]any
	if err := json.Unmarshal(<-paramsCh, &initPayload); err != nil {
		t.Fatal(err)
	}
	info, _ := initPayload["clientInfo"].(map[string]any)
	if info["name"] != "tabagent-core" || info["version"] != "0.1.0" {
		t.Fatalf("unexpected client metadata: %v", initPayload["clientInfo"])
	}
}

func assertACPSessions(t *testing.T, client *Client, paramsCh <-chan json.RawMessage) {
	t.Helper()
	session, err := client.NewSession(context.Background(), "/tmp")
	if err != nil || session.SessionID != "sess-1" {
		t.Fatalf("new session: %+v err=%v", session, err)
	}
	<-paramsCh
	list, err := client.ListSessions(context.Background(), "", 10)
	if err != nil || len(list.Sessions) != 1 || list.NextCursor != "next" {
		t.Fatalf("list sessions: %+v err=%v", list, err)
	}
	<-paramsCh
	loaded, err := client.LoadSession(context.Background(), "sess-1", "/tmp")
	if err != nil || loaded.SessionID != "sess-1" {
		t.Fatalf("load session: %+v err=%v", loaded, err)
	}
	<-paramsCh
}

func TestInitializeAndSessionOperations(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()
	paramsCh := make(chan json.RawMessage, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 4; i++ {
			msg := peer.readMessage()
			paramsCh <- msg.Params
			respondACPTestMessage(peer, msg)
		}
	}()
	assertACPInitialize(t, client, paramsCh)
	assertACPSessions(t, client, paramsCh)
	<-done
}

func TestPromptUpdatesAndCancel(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()

	updates := make(chan Update, 4)
	client.SetUpdateHandler(func(update Update) {
		updates <- update
	})

	go func() {
		msg := peer.readMessage()
		peer.writeAsync(jsonrpc.Message{
			JSONRPC: "2.0",
			Method:  MethodSessionUpdate,
			Params:  json.RawMessage(`{"sessionId":"sess-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello"}}}`),
		})
		peer.writeAsync(jsonrpc.Message{
			JSONRPC: "2.0",
			Method:  MethodSessionUpdate,
			Params:  json.RawMessage(`{"sessionId":"sess-1","update":{"sessionUpdate":"tool_call","toolCallId":"tool-1","title":"run","status":"pending"}}`),
		})
		peer.writeMessage(jsonrpc.Message{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Result:  json.RawMessage(`{"stopReason":"end_turn"}`),
		})
	}()

	result, err := client.Prompt(context.Background(), "sess-1", "hello")
	if err != nil || result.StopReason != "end_turn" {
		t.Fatalf("prompt: %+v err=%v", result, err)
	}
	first := <-updates
	if first.Kind != "agent_message_chunk" || first.Text != "Hello" {
		t.Fatalf("unexpected first update: %+v", first)
	}
	second := <-updates
	if second.Kind != "tool_call" || second.ToolCallID != "tool-1" || second.ToolName != "run" {
		t.Fatalf("unexpected second update: %+v", second)
	}

	notifyCh := make(chan jsonrpc.Message, 1)
	go func() {
		notifyCh <- peer.readMessage()
	}()
	if err := client.Cancel(context.Background(), "sess-1"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	notify := <-notifyCh
	if notify.Method != MethodSessionCancel {
		t.Fatalf("unexpected cancel method: %q", notify.Method)
	}
}

func TestPermissionStrictAlwaysNonDowngrade(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()

	requests := make(chan PermissionRequest, 2)
	client.SetPermissionHandler(func(req PermissionRequest) {
		requests <- req
	})

	sendPermission := func(optionID string, includeAlways bool) {
		options := `[{"optionId":"opt-allow","name":"Allow","kind":"allow_once"},{"optionId":"opt-deny","name":"Deny","kind":"reject_once"}]`
		if includeAlways {
			options = `[{"optionId":"opt-allow","name":"Allow","kind":"allow_once"},{"optionId":"opt-deny","name":"Deny","kind":"reject_once"},{"optionId":"opt-always","name":"Always","kind":"allow_always"}]`
		}
		peer.writeAsync(jsonrpc.Message{
			JSONRPC: "2.0",
			ID:      json.RawMessage(optionID),
			Method:  MethodRequestPermission,
			Params:  json.RawMessage(`{"sessionId":"sess-1","toolCall":{"toolCallId":"tool-1","title":"cmd","kind":"execute"},"command":"rm -rf tmp","options":` + options + `}`),
		})
	}
	responseCh := make(chan jsonrpc.Message, 2)
	go func() {
		for i := 0; i < 2; i++ {
			responseCh <- peer.readMessage()
		}
	}()

	sendPermission(`101`, false)
	req := <-requests
	if req.ID != "101" || req.ToolName != "cmd" {
		t.Fatalf("unexpected permission req: %+v", req)
	}
	if decided := req.Decisions(); len(decided) != 2 {
		t.Fatalf("unexpected decisions: %v", decided)
	}
	err := client.ResolvePermission(req.ID, core.ApprovalAlways)
	if err == nil || !errors.Is(err, core.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for missing allow_always, got %v", err)
	}
	var structured *core.Error
	if !errors.As(err, &structured) || structured.Driver != "test-acp" {
		t.Fatalf("expected structured error, got %T %v", err, err)
	}
	if err := client.ResolvePermission(req.ID, core.ApprovalAllow); err != nil {
		t.Fatalf("allow should still resolve: %v", err)
	}
	resp := <-responseCh
	if resp.IDString() != "101" {
		t.Fatalf("unexpected permission response: %+v", resp)
	}
	if !jsonContains(resp.Result, "opt-allow") {
		t.Fatalf("unexpected permission response result: %s", resp.Result)
	}

	sendPermission(`102`, true)
	req = <-requests
	if err := client.ResolvePermission(req.ID, core.ApprovalAlways); err != nil {
		t.Fatalf("always should resolve when offered: %v", err)
	}
	resp = <-responseCh
	if !jsonContains(resp.Result, "opt-always") {
		t.Fatalf("expected always option response, got %s", resp.Result)
	}
}

func jsonContains(raw json.RawMessage, substring string) bool {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	data, _ := json.Marshal(value)
	return len(data) > 0 && stringContains(string(data), substring)
}

func stringContains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

func TestSkillsConfigAndHistory(t *testing.T) {
	client, peer, cleanup := newACPClient(t)
	defer cleanup()

	go func() {
		for i := 0; i < 3; i++ {
			msg := peer.readMessage()
			switch msg.Method {
			case MethodSkillsList:
				peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"skills":[{"id":"s1","name":"Skill","enabled":true}]}`)})
			case MethodConfigUpdate:
				peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"values":{"model":"m2"}}`)})
			case MethodSessionUpdates:
				peer.writeMessage(jsonrpc.Message{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"turns":[{"id":"t1","status":"completed"}],"nextCursor":"c2"}`)})
			}
		}
	}()
	skills, err := client.ListSkills(context.Background())
	if err != nil || len(skills) != 1 || skills[0].ID != "s1" {
		t.Fatalf("list skills: %+v err=%v", skills, err)
	}
	values, err := client.UpdateConfig(context.Background(), "global", map[string]any{"model": "m2"})
	if err != nil || values["model"] != "m2" {
		t.Fatalf("update config: %+v err=%v", values, err)
	}
	page, err := client.SessionUpdates(context.Background(), "s1", "", 10)
	if err != nil || len(page.Turns) != 1 || page.NextCursor != "c2" {
		t.Fatalf("session updates: %+v err=%v", page, err)
	}
	time.Sleep(10 * time.Millisecond)
}

func TestInitializeDecodesNestedModelState(t *testing.T) {
	var result InitializeResult
	data := []byte(`{"protocolVersion":1,"agentInfo":{"name":"demo"},"authMethods":[{"id":"grok.com"}],"_meta":{"modelState":{"currentModelId":"grok-4.6","availableModels":[{"modelId":"grok-4.6","name":"Grok 4.6","_meta":{"totalContextTokens":500000,"supportsReasoningEffort":true}}]}}}`)
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.CurrentModelID != "grok-4.6" {
		t.Fatalf("current model=%q", result.CurrentModelID)
	}
	if len(result.Models) != 1 || result.Models[0].ID != "grok-4.6" || result.Models[0].ContextWindow != 500000 || !result.Models[0].Reasoning {
		t.Fatalf("unexpected models: %+v", result.Models)
	}
	if name := result.Models[0].Name; name != "Grok 4.6" {
		t.Fatalf("unexpected model name %q", name)
	}
}

func TestSessionResultDecodesModelObjectCatalog(t *testing.T) {
	var result SessionResult
	data := []byte(`{"sessionId":"s1","cwd":"/tmp/work","models":{"currentModelId":"default[]","availableModels":[{"modelId":"default[]","name":"Auto"},{"modelId":"grok-4.6[effort=high]","name":"grok-4.6"}]}}`)
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.SessionID != "s1" || result.CurrentModelID != "default[]" || len(result.Models) != 2 || result.Models[1].ID != "grok-4.6[effort=high]" {
		t.Fatalf("unexpected session result: %+v", result)
	}
}
