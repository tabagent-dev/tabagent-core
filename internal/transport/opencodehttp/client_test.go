package opencodehttp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHealthAndHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/info":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"stub"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := NewClient(server.URL)
	if err := client.Health(context.Background()); err != nil {
		t.Fatalf("health: %v", err)
	}
	_, err := client.GetSession(context.Background(), "missing")
	if err == nil || !IsNotFound(err) {
		t.Fatalf("expected not-found HTTP error, got %v", err)
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		t.Fatalf("expected HTTPError, got %v", err)
	}
	_ = client.Close()
}

func TestSSEEventsAndMalformedFrame(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/event" {
			http.NotFound(w, r)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"type\":\"server.connected\",\"data\":{}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"session.text.delta\",\"data\":{\"sessionID\":\"s1\",\"delta\":\"hi\"}}\n\n")
		flusher.Flush()
	}))
	defer server.Close()
	client := NewClient(server.URL)
	events := make(chan Event, 2)
	errCh := make(chan error, 1)
	if err := client.StartEvents(context.Background(), func(event Event) {
		events <- event
	}, func(err error) {
		errCh <- err
	}); err != nil {
		t.Fatalf("start events: %v", err)
	}
	select {
	case event := <-events:
		if event.Type != "server.connected" {
			t.Fatalf("unexpected event: %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connected event timeout")
	}
	select {
	case event := <-events:
		if event.Type != "session.text.delta" || !contains(event.Data, "hi") {
			t.Fatalf("unexpected event: %+v data=%s", event, string(event.Data))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("delta event timeout")
	}
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected disconnect error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disconnect error timeout")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func contains(data []byte, text string) bool {
	return len(data) > 0 && len(text) > 0 && string(data) != "" && (len(data) >= len(text) && indexOf(string(data), text) >= 0)
}

func indexOf(value, needle string) int {
	for i := 0; i+len(needle) <= len(value); i++ {
		if value[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

func TestSSEMalformedEventError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {not json\n\n")
		flusher.Flush()
	}))
	defer server.Close()
	client := NewClient(server.URL)
	errCh := make(chan error, 1)
	if err := client.StartEvents(context.Background(), func(Event) {}, func(err error) {
		errCh <- err
	}); err != nil {
		t.Fatalf("start events: %v", err)
	}
	select {
	case err := <-errCh:
		var malformed *MalformedEventError
		if !errors.As(err, &malformed) {
			t.Fatalf("expected MalformedEventError, got %T %v", err, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("malformed event error timeout")
	}
	_ = client.Close()
}
