package jsonrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/runtime/process"
)

type testServer struct {
	reader *bufio.Reader
	writer io.Writer
	mu     sync.Mutex
}

func newPipeServer(t *testing.T) (*Transport, *testServer, func()) {
	t.Helper()
	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()
	server := &testServer{reader: bufio.NewReader(clientToServerR), writer: serverToClientW}
	client := New(serverToClientR, clientToServerW)
	cleanup := func() {
		_ = client.Close()
		_ = serverToClientW.Close()
		_ = clientToServerR.Close()
	}
	return client, server, cleanup
}

func (s *testServer) readMessage(t *testing.T) Message {
	t.Helper()
	line, err := s.reader.ReadString('\n')
	if err != nil {
		t.Fatalf("server read: %v", err)
	}
	var msg Message
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("server decode: %v", err)
	}
	return msg
}

func (s *testServer) writeMessage(t *testing.T, msg Message) {
	t.Helper()
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("server encode: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.writer.Write(append(data, '\n')); err != nil {
		t.Fatalf("server write: %v", err)
	}
}

func serveConcurrentCalls(server *testServer, notifications chan string, serverErr chan error, exited chan struct{}) {
	defer close(exited)
	eventCount := 0
	for {
		line, err := server.reader.ReadString('\n')
		if err != nil {
			return
		}
		var msg Message
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			serverErr <- err
			return
		}
		switch msg.Method {
		case "slow":
			var params struct {
				Value int `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			response := Message{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Result:  json.RawMessage(fmt.Sprintf(`{"value":%d}`, params.Value*2)),
			}
			data, _ := json.Marshal(response)
			server.mu.Lock()
			_, _ = server.writer.Write(append(data, '\n'))
			server.mu.Unlock()
		case "event":
			eventCount++
			if eventCount == 2 {
				data, _ := json.Marshal(Message{JSONRPC: "2.0", Method: "server.ready"})
				server.mu.Lock()
				_, _ = server.writer.Write(append(data, '\n'))
				server.mu.Unlock()
			}
		}
	}
}

func TestCallNotifyAndConcurrentCalls(t *testing.T) {
	baseline := runtime.NumGoroutine()
	client, server, cleanup := newPipeServer(t)

	notifications := make(chan string, 4)
	client.SetNotificationHandler(func(method string, params json.RawMessage) {
		notifications <- method
	})

	serverErr := make(chan error, 1)
	serverExited := make(chan struct{})
	go serveConcurrentCalls(server, notifications, serverErr, serverExited)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(value int) {
			defer wg.Done()
			var result struct {
				Value int `json:"value"`
			}
			if err := client.Call(context.Background(), "slow", map[string]int{"value": value}, &result); err != nil {
				t.Errorf("call slow %d: %v", value, err)
				return
			}
			if result.Value != value*2 {
				t.Errorf("unexpected result for %d: %d", value, result.Value)
			}
		}(i + 1)
	}
	wg.Wait()
	if err := client.Notify(context.Background(), "event", map[string]string{"name": "one"}); err != nil {
		t.Fatalf("notify: %v", err)
	}
	if err := client.Notify(context.Background(), "event", map[string]string{"name": "two"}); err != nil {
		t.Fatalf("notify: %v", err)
	}

	select {
	case method := <-notifications:
		if method != "server.ready" {
			t.Fatalf("unexpected notification: %q", method)
		}
	case err := <-serverErr:
		t.Fatalf("server error: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("server notification not received")
	}

	cleanup()
	<-serverExited
	time.Sleep(20 * time.Millisecond)
	if runtime.NumGoroutine() > baseline+3 {
		t.Fatalf("goroutine leak: baseline=%d now=%d", baseline, runtime.NumGoroutine())
	}
}

func TestInboundRequestAndRespond(t *testing.T) {
	client, server, cleanup := newPipeServer(t)
	defer cleanup()

	received := make(chan Request, 1)
	client.SetRequestHandler(func(req Request) {
		received <- req
	})

	responseCh := make(chan Message, 1)
	go func() {
		server.writeMessage(t, Message{
			JSONRPC: "2.0",
			ID:      json.RawMessage(`77`),
			Method:  "ask",
			Params:  json.RawMessage(`{"q":"yes"}`),
		})
		responseCh <- server.readMessage(t)
	}()

	var req Request
	select {
	case req = <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("inbound request not received")
	}
	if req.IDString() != "77" || req.Method != "ask" {
		t.Fatalf("unexpected request: %+v", req)
	}
	if err := client.Respond(req.ID, map[string]string{"answer": "ok"}); err != nil {
		t.Fatalf("respond: %v", err)
	}
	response := <-responseCh
	if response.IDString() != "77" {
		t.Fatalf("unexpected response id: %s", response.ID)
	}
	if string(response.Result) != `{"answer":"ok"}` {
		t.Fatalf("unexpected response result: %s", response.Result)
	}
}

func TestRPCErrorAndMethodNotFound(t *testing.T) {
	client, server, cleanup := newPipeServer(t)
	defer cleanup()

	go func() {
		msg := server.readMessage(t)
		server.writeMessage(t, Message{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Error:   &RPCError{Code: -32601, Message: "method not found"},
		})
	}()
	err := client.Call(context.Background(), "missing", nil, nil)
	if err == nil || !IsMethodNotFound(err) {
		t.Fatalf("expected method not found, got %v", err)
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32601 {
		t.Fatalf("expected RPCError, got %v", err)
	}
}

func TestMalformedFrameFailsPendingCall(t *testing.T) {
	client, server, cleanup := newPipeServer(t)
	defer cleanup()

	terminal := make(chan error, 1)
	client.SetTerminalHandler(func(err error) {
		terminal <- err
	})
	go func() {
		_ = server.readMessage(t)
		_, _ = server.writer.Write([]byte("not json\n"))
	}()
	err := client.Call(context.Background(), "ping", nil, nil)
	if err == nil {
		t.Fatal("expected malformed frame error")
	}
	var malformed *MalformedFrameError
	if !errors.As(err, &malformed) {
		t.Fatalf("expected MalformedFrameError, got %T: %v", err, err)
	}
	select {
	case termErr := <-terminal:
		var termMalformed *MalformedFrameError
		if !errors.As(termErr, &termMalformed) {
			t.Fatalf("expected malformed terminal error, got %v", termErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal handler not invoked")
	}
	if err := client.Call(context.Background(), "after", nil, nil); err == nil {
		t.Fatal("expected transport to stay failed")
	}
}

func TestContextCancellationRemovesPendingCall(t *testing.T) {
	client, server, cleanup := newPipeServer(t)
	defer cleanup()

	go func() {
		_ = server.readMessage(t)
		// Never respond.
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := client.Call(ctx, "hang", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	client.mu.Lock()
	pending := len(client.pending)
	client.mu.Unlock()
	if pending != 0 {
		t.Fatalf("pending calls leaked: %d", pending)
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_JSONRPC_HELPER") != "1" {
		return
	}
	mode, _ := splitHelperArgs(os.Args)
	if mode == "crash" {
		_, _ = os.Stderr.WriteString("boom-detail")
		os.Exit(3)
	}
	os.Exit(0)
}

func splitHelperArgs(args []string) (string, []string) {
	for i, arg := range args {
		if arg == "--" && i+1 < len(args) {
			return args[i+1], args[i+2:]
		}
	}
	return "exit0", nil
}

func TestProcessCrashAttribution(t *testing.T) {
	baseline := runtime.NumGoroutine()
	proc, err := process.Start(context.Background(), process.Spec{
		Command: os.Args[0],
		Args:    []string{"-test.run=TestHelperProcess", "--", "crash"},
		Env:     append(os.Environ(), "GO_WANT_JSONRPC_HELPER=1"),
	})
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	transport := NewProcess(proc)
	select {
	case <-transport.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("transport did not terminate after process crash")
	}
	termErr := transport.Err()
	var exitErr *process.ExitError
	if !errors.As(termErr, &exitErr) {
		t.Fatalf("expected process.ExitError in cause chain, got %T: %v", termErr, termErr)
	}
	if exitErr.ExitCode != 3 {
		t.Fatalf("expected exit code 3, got %d", exitErr.ExitCode)
	}
	if err := transport.Close(); err != nil && !errors.Is(err, ErrClosed) {
		t.Logf("close transport: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if runtime.NumGoroutine() > baseline+2 {
		t.Fatalf("goroutine leak: baseline=%d now=%d", baseline, runtime.NumGoroutine())
	}
}
