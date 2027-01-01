package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

const (
	historyChunkSize      = 32
	maxHistorySourceBytes = 8 << 20
	maxHistoryChunks      = 256
	maxHistoryRecords     = 4096
)

// SessionUpdatesInWorkspace reads Grok session history for one working directory.
// A direct turns payload is returned unchanged. Otherwise records are taken from
// streamed chunk notifications or an inline updates array.
func (c *Client) SessionUpdatesInWorkspace(ctx context.Context, sessionID, cwd, cursor string, limit int) (HistoryPage, error) {
	if err := c.beginHistorySink(sessionID); err != nil {
		return HistoryPage{}, err
	}
	defer c.endHistorySink()
	var raw json.RawMessage
	params := historyUpdateParams(sessionID, cwd, cursor, limit)
	if err := c.tr.Call(ctx, MethodSessionUpdates, params, &raw); err != nil {
		return HistoryPage{}, err
	}
	c.mu.Lock()
	sink := c.historySink
	c.mu.Unlock()
	return interpretHistoryPayload(ctx, sessionID, raw, sink)
}

func historyUpdateParams(sessionID, cwd, cursor string, limit int) map[string]any {
	params := map[string]any{
		"sessionId": sessionID,
		"cwd":       cwd,
		"stream":    true,
		"chunkSize": historyChunkSize,
	}
	if cursor != "" {
		params["cursor"] = cursor
	}
	if limit > 0 {
		params["limit"] = limit
	}
	return params
}

func (c *Client) beginHistorySink(sessionID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.historySink != nil {
		return errors.New("acp: history read already in progress")
	}
	c.historySink = newHistoryChunkSink(sessionID)
	return nil
}

func (c *Client) endHistorySink() {
	c.mu.Lock()
	c.historySink = nil
	c.mu.Unlock()
}

func (c *Client) acceptHistoryChunk(params json.RawMessage) {
	c.mu.Lock()
	sink := c.historySink
	c.mu.Unlock()
	if sink == nil {
		return
	}
	sink.add(append(json.RawMessage(nil), params...))
}

type historyChunkSink struct {
	sessionID string
	mu        sync.Mutex
	chunks    map[int][]json.RawMessage
	bytes     int
	records   int
	err       error
	ready     chan struct{}
}

func newHistoryChunkSink(sessionID string) *historyChunkSink {
	return &historyChunkSink{
		sessionID: sessionID,
		chunks:    map[int][]json.RawMessage{},
		ready:     make(chan struct{}, 1),
	}
}

type historyChunkParams struct {
	SessionID string             `json:"sessionId"`
	Index     *int               `json:"index"`
	Updates   *[]json.RawMessage `json:"updates"`
}

func (s *historyChunkSink) add(raw json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return
	}
	if s.bytes+len(raw) > maxHistorySourceBytes || len(s.chunks) >= maxHistoryChunks {
		s.err = errors.New("acp: history exceeded the source memory budget")
		return
	}
	var part historyChunkParams
	if err := json.Unmarshal(raw, &part); err != nil {
		s.err = fmt.Errorf("acp: decode history chunk: %w", err)
		return
	}
	if err := s.storeChunk(part); err != nil {
		s.err = err
		s.signal()
		return
	}
	s.bytes += len(raw)
	s.signal()
}

func (s *historyChunkSink) signal() {
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

func (s *historyChunkSink) waitUntil(ctx context.Context, want int) error {
	for {
		s.mu.Lock()
		have := len(s.chunks)
		err := s.err
		s.mu.Unlock()
		if err != nil || have >= want {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ready:
		}
	}
}

func (s *historyChunkSink) storeChunk(part historyChunkParams) error {
	if part.SessionID != s.sessionID || part.Index == nil || part.Updates == nil {
		return errors.New("acp: history chunk omitted required fields")
	}
	index := *part.Index
	if index < 0 || index >= maxHistoryChunks {
		return errors.New("acp: history chunk index is out of range")
	}
	if _, exists := s.chunks[index]; exists {
		return errors.New("acp: history chunk index was repeated")
	}
	nextRecords := s.records + len(*part.Updates)
	if nextRecords > maxHistoryRecords {
		return errors.New("acp: history exceeded the record limit")
	}
	s.chunks[index] = append([]json.RawMessage(nil), (*part.Updates)...)
	s.records = nextRecords
	return nil
}

func (s *historyChunkSink) ordered() ([]json.RawMessage, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	records := make([]json.RawMessage, 0, s.records)
	for index := 0; index < len(s.chunks); index++ {
		part, ok := s.chunks[index]
		if !ok {
			return nil, errors.New("acp: history chunks were not contiguous")
		}
		records = append(records, part...)
	}
	return records, nil
}

type historyResultProbe struct {
	Turns      json.RawMessage `json:"turns"`
	Updates    json.RawMessage `json:"updates"`
	TotalCount *int            `json:"totalCount"`
	ChunkCount *int            `json:"chunkCount"`
}

func interpretHistoryPayload(ctx context.Context, sessionID string, raw json.RawMessage, sink *historyChunkSink) (HistoryPage, error) {
	if page, ok, err := directHistoryTurns(raw); ok || err != nil {
		return page, err
	}
	inline, probe, err := inlineHistoryUpdates(raw)
	if err != nil {
		return HistoryPage{}, err
	}
	if err := sink.waitForProbe(ctx, probe); err != nil {
		return HistoryPage{}, err
	}
	records, err := sink.ordered()
	if err != nil {
		return HistoryPage{}, err
	}
	if len(records) == 0 {
		records = inline
	}
	if err := checkHistoryCounts(probe, len(records), chunkLen(sink)); err != nil {
		return HistoryPage{}, err
	}
	return historyRecordsToPage(sessionID, records)
}

func (s *historyChunkSink) waitForProbe(ctx context.Context, probe historyResultProbe) error {
	if s == nil || probe.ChunkCount == nil || *probe.ChunkCount <= 0 {
		return nil
	}
	return s.waitUntil(ctx, *probe.ChunkCount)
}

func directHistoryTurns(raw json.RawMessage) (HistoryPage, bool, error) {
	var probe historyResultProbe
	if len(bytes.TrimSpace(raw)) == 0 {
		return HistoryPage{}, false, nil
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return HistoryPage{}, false, fmt.Errorf("acp: decode history result: %w", err)
	}
	if !jsonFieldPresent(probe.Turns) {
		return HistoryPage{}, false, nil
	}
	var page HistoryPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return HistoryPage{}, false, fmt.Errorf("acp: decode history turns: %w", err)
	}
	return page, true, nil
}

func inlineHistoryUpdates(raw json.RawMessage) ([]json.RawMessage, historyResultProbe, error) {
	var probe historyResultProbe
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, probe, nil
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, probe, fmt.Errorf("acp: decode history result: %w", err)
	}
	if !jsonFieldPresent(probe.Updates) {
		return nil, probe, nil
	}
	var updates []json.RawMessage
	if err := json.Unmarshal(probe.Updates, &updates); err != nil {
		return nil, probe, fmt.Errorf("acp: decode history updates: %w", err)
	}
	if len(updates) > maxHistoryRecords {
		return nil, probe, errors.New("acp: history exceeded the record limit")
	}
	return updates, probe, nil
}

func checkHistoryCounts(probe historyResultProbe, records, chunks int) error {
	if probe.TotalCount != nil && *probe.TotalCount != records {
		return errors.New("acp: history record count did not match")
	}
	if probe.ChunkCount != nil && *probe.ChunkCount != chunks {
		return errors.New("acp: history chunk count did not match")
	}
	return nil
}

func chunkLen(sink *historyChunkSink) int {
	if sink == nil {
		return 0
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return len(sink.chunks)
}

func jsonFieldPresent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}
