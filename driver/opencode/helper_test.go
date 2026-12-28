package opencode

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/internal/transport/opencodehttp"
)

type sseFrame struct {
	raw string
}

type sseClient struct {
	events chan sseFrame
	done   chan struct{}
	once   sync.Once
}

func (c *sseClient) close() {
	c.once.Do(func() { close(c.done) })
}

type stubSession struct {
	ID       string
	Title    string
	WorkDir  string
	Model    opencodehttp.ModelRef
	Created  time.Time
	Updated  time.Time
	Archived bool
	Metadata map[string]string
	Messages []opencodehttp.Message
}

type httpStub struct {
	mu                sync.Mutex
	authPassword      string
	sessions          map[string]*stubSession
	order             []string
	nextSession       int
	nextMessage       int
	nextRequest       int
	sseClients        map[*sseClient]struct{}
	pendingPermission map[string]func(string)
	pendingForm       map[string]func(map[string]any)
	pendingInterrupt  map[string]func()
}

func newHTTPStub() *httpStub {
	return &httpStub{
		sessions:          make(map[string]*stubSession),
		sseClients:        make(map[*sseClient]struct{}),
		pendingPermission: make(map[string]func(string)),
		pendingForm:       make(map[string]func(map[string]any)),
		pendingInterrupt:  make(map[string]func()),
	}
}

func TestOpencodeHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_OPENCODE_HELPER") != "1" {
		return
	}
	port := ""
	for i := 0; i+1 < len(os.Args); i++ {
		if os.Args[i] == "--port" {
			port = os.Args[i+1]
		}
	}
	if port == "" {
		os.Exit(92)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(93)
	}
	stub := newHTTPStub()
	stub.authPassword = "stub-password"
	fmt.Printf("server listening on http://127.0.0.1:%s\n", port)
	fmt.Println("server password stub-password")
	server := &http.Server{Handler: stub}
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		os.Exit(94)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "encode failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeNoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func (s *httpStub) authorized(r *http.Request) bool {
	if s.authPassword == "" {
		return true
	}
	user, pass, ok := r.BasicAuth()
	return ok && user == "opencode" && pass == s.authPassword
}

func (s *httpStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"_tag": "UnauthorizedError", "message": "Authentication required"})
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/")
	path = strings.Trim(path, "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	switch parts[0] {
	case "info":
		writeJSON(w, http.StatusOK, map[string]any{"version": "stub", "pid": 1})
	case "event":
		s.handleSSE(w, r)
	case "session":
		s.handleSessionRoute(w, r, parts[1:])
	case "model":
		s.handleModels(w, r)
	case "provider":
		s.handleProviders(w, r)
	case "skill":
		s.handleSkills(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *httpStub) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	client := &sseClient{events: make(chan sseFrame, 128), done: make(chan struct{})}
	s.mu.Lock()
	s.sseClients[client] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.sseClients, client)
		s.mu.Unlock()
	}()
	_, _ = fmt.Fprint(w, "data: {\"type\":\"server.connected\",\"data\":{}}\n\n")
	flusher.Flush()
	for {
		select {
		case frame := <-client.events:
			_, _ = fmt.Fprint(w, frame.raw)
			flusher.Flush()
		case <-client.done:
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (s *httpStub) broadcastEvent(eventType string, data any) {
	payload, err := json.Marshal(map[string]any{
		"id":      fmt.Sprintf("evt-%d", time.Now().UnixNano()),
		"created": time.Now().UnixMilli(),
		"type":    eventType,
		"data":    data,
	})
	if err != nil {
		return
	}
	frame := sseFrame{raw: "data: " + string(payload) + "\n\n"}
	s.mu.Lock()
	clients := make([]*sseClient, 0, len(s.sseClients))
	for client := range s.sseClients {
		clients = append(clients, client)
	}
	s.mu.Unlock()
	for _, client := range clients {
		select {
		case client.events <- frame:
		case <-client.done:
		default:
		}
	}
}

func (s *httpStub) broadcastMalformed() {
	s.mu.Lock()
	clients := make([]*sseClient, 0, len(s.sseClients))
	for client := range s.sseClients {
		clients = append(clients, client)
	}
	s.mu.Unlock()
	for _, client := range clients {
		select {
		case client.events <- sseFrame{raw: "data: {not json\n\n"}:
		default:
		}
	}
}

func (s *httpStub) disconnectSSE() {
	s.mu.Lock()
	clients := make([]*sseClient, 0, len(s.sseClients))
	for client := range s.sseClients {
		clients = append(clients, client)
	}
	s.sseClients = make(map[*sseClient]struct{})
	s.mu.Unlock()
	for _, client := range clients {
		client.close()
	}
}

func (s *httpStub) handleSessionRoute(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 0 {
		s.handleSessionCollection(w, r)
		return
	}
	sessionID := parts[0]
	if len(parts) == 1 {
		s.handleSessionItem(w, r, sessionID)
		return
	}
	switch parts[1] {
	case "model":
		s.handleSwitchModel(w, r, sessionID)
	case "prompt":
		s.handlePrompt(w, r, sessionID)
	case "interrupt":
		s.handleInterrupt(w, r, sessionID)
	case "message":
		s.handleMessages(w, r, sessionID)
	case "permission":
		s.handlePermissionRoute(w, r, sessionID, parts[2:])
	case "form":
		s.handleFormRoute(w, r, sessionID, parts[2:])
	default:
		http.NotFound(w, r)
	}
}

func (s *httpStub) sessionPayload(session *stubSession) map[string]any {
	updated := session.Updated
	wireTime := map[string]any{"created": float64(session.Created.UnixMilli()), "updated": float64(updated.UnixMilli())}
	if session.Archived {
		wireTime["archived"] = float64(updated.UnixMilli())
	}
	return map[string]any{
		"id":       session.ID,
		"title":    session.Title,
		"model":    session.Model,
		"location": map[string]string{"directory": session.WorkDir},
		"time":     wireTime,
		"metadata": session.Metadata,
	}
}

func (s *httpStub) handleSessionCollection(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.handleSessionCreate(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	directory := r.URL.Query().Get("directory")
	archivedFilter := r.URL.Query().Get("archived")
	s.mu.Lock()
	items := make([]map[string]any, 0, len(s.order))
	for _, id := range s.order {
		session := s.sessions[id]
		if archivedFilter == "false" && session.Archived {
			continue
		}
		if archivedFilter == "true" && !session.Archived {
			continue
		}
		if directory != "" && session.WorkDir != directory {
			continue
		}
		items = append(items, s.sessionPayload(session))
	}
	s.mu.Unlock()
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":   items,
		"cursor": map[string]any{"previous": nil, "next": nil},
	})
}

func (s *httpStub) handleSessionCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title    string                 `json:"title"`
		Model    *opencodehttp.ModelRef `json:"model"`
		Location struct {
			Directory string `json:"directory"`
		} `json:"location"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.nextSession++
	now := time.Now().UTC()
	session := &stubSession{
		ID:       fmt.Sprintf("ses_%d", s.nextSession),
		Title:    body.Title,
		WorkDir:  body.Location.Directory,
		Created:  now,
		Updated:  now,
		Metadata: map[string]string{},
	}
	if body.Model != nil {
		session.Model = *body.Model
	} else {
		session.Model = opencodehttp.ModelRef{ID: "opencode-test", ProviderID: "prov-1"}
	}
	s.sessions[session.ID] = session
	s.order = append(s.order, session.ID)
	payload := s.sessionPayload(session)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"data": payload})
}

func (s *httpStub) handleSessionItem(w http.ResponseWriter, r *http.Request, sessionID string) {
	s.mu.Lock()
	session, ok := s.sessions[sessionID]
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"_tag": "SessionNotFoundError", "message": "session not found"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		payload := s.sessionPayload(session)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"data": payload})
	case http.MethodPatch:
		var patch map[string]any
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		if title, ok := patch["title"].(string); ok {
			session.Title = title
		}
		if archived, ok := patch["archived"].(bool); ok {
			session.Archived = archived
		}
		if metadata, ok := patch["metadata"].(map[string]any); ok {
			for key, value := range metadata {
				session.Metadata[key] = fmt.Sprint(value)
			}
		}
		session.Updated = time.Now().UTC()
		s.mu.Unlock()
		writeNoContent(w)
	default:
		http.NotFound(w, r)
	}
}

func (s *httpStub) handleSwitchModel(w http.ResponseWriter, r *http.Request, sessionID string) {
	var body struct {
		Model opencodehttp.ModelRef `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	session, ok := s.sessions[sessionID]
	if ok {
		session.Model = body.Model
		session.Updated = time.Now().UTC()
	}
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"_tag": "SessionNotFoundError", "message": "session not found"})
		return
	}
	writeNoContent(w)
}

func (s *httpStub) appendMessage(sessionID string, message opencodehttp.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok {
		return
	}
	s.nextMessage++
	if message.ID == "" {
		message.ID = fmt.Sprintf("msg_%d", s.nextMessage)
	}
	now := float64(time.Now().UTC().UnixMilli())
	if message.Time.Created == 0 {
		message.Time.Created = now
	}
	if message.Type == "assistant" && message.Time.Completed == 0 {
		message.Time.Completed = now
	}
	session.Messages = append(session.Messages, message)
	session.Updated = time.Now().UTC()
}

func (s *httpStub) recordAssistant(sessionID, text, outcome string) {
	s.appendMessage(sessionID, opencodehttp.Message{
		Type:    "assistant",
		Content: []opencodehttp.MessageContent{{Type: "text", Text: text}},
		Finish:  "stop",
	})
	s.appendMessage(sessionID, opencodehttp.Message{Type: "idle", Outcome: outcome})
}

func (s *httpStub) handlePrompt(w http.ResponseWriter, r *http.Request, sessionID string) {
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	session, ok := s.sessions[sessionID]
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"_tag": "SessionNotFoundError", "message": "session not found"})
		return
	}
	s.appendMessage(sessionID, opencodehttp.Message{Type: "user", Text: body.Text})
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"id": "msg-user", "sessionID": sessionID, "type": "user", "payload": map[string]any{"text": body.Text}}})
	s.triggerPrompt(session, body.Text)
}

func (s *httpStub) triggerPrompt(session *stubSession, prompt string) {
	lower := strings.ToLower(prompt)
	switch {
	case strings.Contains(lower, "malformed"):
		s.broadcastMalformed()
	case strings.Contains(lower, "crash"):
		s.disconnectSSE()
	case strings.Contains(lower, "approval"):
		s.startPermission(session, prompt)
	case strings.Contains(lower, "question"):
		s.startForm(session)
	case strings.Contains(lower, "slow") || strings.Contains(lower, "cancel"):
		s.startSlowPrompt(session)
	case strings.Contains(lower, "tool"):
		s.emitToolTurn(session)
	default:
		s.emitDefaultTurn(session)
	}
}

func (s *httpStub) nextRequestID(prefix string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextRequest++
	return fmt.Sprintf("%s-%d", prefix, s.nextRequest)
}

func (s *httpStub) startPermission(session *stubSession, prompt string) {
	requestID := s.nextRequestID("perm")
	save := []string{"session"}
	if strings.Contains(strings.ToLower(prompt), "missing always") {
		save = []string{}
	}
	callback := func(decision string) {
		text := "approval " + decision
		s.broadcastEvent("session.text.delta", map[string]any{"sessionID": session.ID, "delta": text})
		s.broadcastEvent("session.execution.succeeded", map[string]any{"sessionID": session.ID})
		s.recordAssistant(session.ID, text, "succeeded")
	}
	s.mu.Lock()
	s.pendingPermission[requestID] = callback
	s.mu.Unlock()
	s.broadcastEvent("permission.asked", map[string]any{
		"id":        requestID,
		"sessionID": session.ID,
		"action":    "shell",
		"resources": []string{"echo approval"},
		"save":      save,
		"message":   "approval required",
	})
}

func firstFormAnswer(answer map[string]any) string {
	value, ok := answer["q1"]
	if !ok {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		if len(typed) > 0 {
			return fmt.Sprint(typed[0])
		}
	case []string:
		if len(typed) > 0 {
			return typed[0]
		}
	}
	return fmt.Sprint(value)
}

func (s *httpStub) startForm(session *stubSession) {
	formID := s.nextRequestID("form")
	callback := func(answer map[string]any) {
		text := "answer=" + firstFormAnswer(answer)
		s.broadcastEvent("session.text.delta", map[string]any{"sessionID": session.ID, "delta": text})
		s.broadcastEvent("session.execution.succeeded", map[string]any{"sessionID": session.ID})
		s.recordAssistant(session.ID, text, "succeeded")
	}
	s.mu.Lock()
	s.pendingForm[formID] = callback
	s.mu.Unlock()
	s.broadcastEvent("form.created", map[string]any{
		"form": map[string]any{
			"id":        formID,
			"sessionID": session.ID,
			"title":     "Question",
			"fields": []map[string]any{{
				"key":      "q1",
				"title":    "Choose one",
				"type":     "string",
				"required": true,
				"options": []map[string]any{
					{"value": "first", "label": "First"},
					{"value": "second", "label": "Second"},
				},
			}},
		},
	})
}

func (s *httpStub) startSlowPrompt(session *stubSession) {
	callback := func() {
		s.broadcastEvent("session.execution.interrupted", map[string]any{"sessionID": session.ID, "reason": "user"})
		s.appendMessage(session.ID, opencodehttp.Message{Type: "idle", Outcome: "interrupted"})
	}
	s.mu.Lock()
	s.pendingInterrupt[session.ID] = callback
	s.mu.Unlock()
}

func (s *httpStub) emitToolTurn(session *stubSession) {
	s.broadcastEvent("session.reasoning.delta", map[string]any{"sessionID": session.ID, "delta": "thinking"})
	s.broadcastEvent("session.tool.input.started", map[string]any{"sessionID": session.ID, "id": "tool-1", "name": "shell"})
	s.broadcastEvent("session.tool.input.delta", map[string]any{"sessionID": session.ID, "id": "tool-1", "delta": "partial"})
	s.broadcastEvent("session.tool.called", map[string]any{"sessionID": session.ID, "id": "tool-1", "input": map[string]any{"command": "echo hi"}, "executed": true})
	s.broadcastEvent("session.tool.progress", map[string]any{"sessionID": session.ID, "id": "tool-1", "metadata": map[string]any{}})
	s.broadcastEvent("session.tool.success", map[string]any{"sessionID": session.ID, "id": "tool-1", "content": []map[string]any{{"type": "text", "text": "done"}}, "executed": true})
	s.broadcastEvent("session.text.delta", map[string]any{"sessionID": session.ID, "delta": "tool done"})
	s.broadcastEvent("session.execution.succeeded", map[string]any{"sessionID": session.ID})
	s.recordAssistant(session.ID, "tool done", "succeeded")
}

func (s *httpStub) emitDefaultTurn(session *stubSession) {
	s.broadcastEvent("session.text.delta", map[string]any{"sessionID": session.ID, "delta": "Hello "})
	s.broadcastEvent("session.text.delta", map[string]any{"sessionID": session.ID, "delta": "world"})
	s.broadcastEvent("session.execution.succeeded", map[string]any{"sessionID": session.ID})
	s.recordAssistant(session.ID, "Hello world", "succeeded")
}

func (s *httpStub) handleInterrupt(w http.ResponseWriter, _ *http.Request, sessionID string) {
	s.mu.Lock()
	callback := s.pendingInterrupt[sessionID]
	delete(s.pendingInterrupt, sessionID)
	s.mu.Unlock()
	if callback == nil {
		writeJSON(w, http.StatusOK, map[string]any{"interrupted": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"interrupted": true})
	callback()
}

func (s *httpStub) handleMessages(w http.ResponseWriter, r *http.Request, sessionID string) {
	s.mu.Lock()
	session, ok := s.sessions[sessionID]
	if !ok {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"_tag": "SessionNotFoundError", "message": "session not found"})
		return
	}
	messages := append([]opencodehttp.Message(nil), session.Messages...)
	s.mu.Unlock()
	if limit, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && limit > 0 && len(messages) > limit {
		messages = messages[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":   messages,
		"cursor": map[string]any{"previous": nil, "next": nil},
	})
}

func (s *httpStub) handlePermissionRoute(w http.ResponseWriter, r *http.Request, sessionID string, parts []string) {
	if len(parts) < 2 || parts[1] != "reply" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	callback := s.pendingPermission[parts[0]]
	delete(s.pendingPermission, parts[0])
	s.mu.Unlock()
	_ = sessionID
	writeNoContent(w)
	if callback != nil {
		callback(body.Decision)
	}
}

func (s *httpStub) handleFormRoute(w http.ResponseWriter, r *http.Request, sessionID string, parts []string) {
	if len(parts) < 2 || parts[1] != "reply" {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Answer map[string]any `json:"answer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	callback := s.pendingForm[parts[0]]
	delete(s.pendingForm, parts[0])
	s.mu.Unlock()
	_ = sessionID
	writeNoContent(w)
	if callback != nil {
		callback(body.Answer)
	}
}

func (s *httpStub) handleModels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"location": map[string]string{"directory": "work"},
		"data": []map[string]any{{
			"id":         "opencode-test",
			"modelID":    "opencode-test",
			"providerID": "prov-1",
			"name":       "OpenCode Test",
			"enabled":    true,
			"capabilities": map[string]any{
				"reasoning": map[string]any{"default": true},
			},
			"variants": []map[string]any{{"id": "high"}},
			"limit":    map[string]any{"context": 128000, "output": 8192},
		}},
	})
}

func (s *httpStub) handleProviders(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"location": map[string]string{"directory": "work"},
		"data":     []map[string]any{{"id": "prov-1", "name": "Stub Provider"}},
	})
}

func (s *httpStub) handleSkills(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"location": map[string]string{"directory": "work"},
		"data": []map[string]any{{
			"id": "skill-1", "name": "Skill One", "description": "stub skill", "source": "bundled", "enabled": true,
		}},
	})
}
