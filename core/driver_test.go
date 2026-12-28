package core

import (
	"context"
	"errors"
	"io"
	"testing"
)

type scriptedStream struct {
	events []Event
	errs   []error
	index  int
	closed int
}

func (s *scriptedStream) Next(ctx context.Context) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if s.index >= len(s.events) && s.index >= len(s.errs) {
		return Event{}, io.EOF
	}
	if s.index < len(s.errs) && s.errs[s.index] != nil {
		err := s.errs[s.index]
		s.index++
		return Event{}, err
	}
	if s.index < len(s.events) {
		ev := s.events[s.index]
		s.index++
		return ev, nil
	}
	return Event{}, io.EOF
}

func (s *scriptedStream) Close() error {
	s.closed++
	return nil
}

func TestEventsCollectsUntilEOF(t *testing.T) {
	stream := &scriptedStream{events: []Event{
		{Type: EventTurnStarted, Sequence: 1},
		{Type: EventTextDelta, Sequence: 2, Text: "hello"},
		{Type: EventTurnCompleted, Sequence: 3},
	}}
	var got []Event
	for ev, err := range Events(context.Background(), stream) {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got = append(got, ev)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 events, got %d", len(got))
	}
	if got[1].Text != "hello" {
		t.Fatalf("unexpected event text: %q", got[1].Text)
	}
}

func TestEventsYieldsErrorOnceAndStops(t *testing.T) {
	boom := errors.New("boom")
	stream := &scriptedStream{
		events: []Event{{Type: EventTurnStarted}},
		errs:   []error{nil, boom, nil, errors.New("should not be seen")},
	}
	count := 0
	var sawErr error
	for ev, err := range Events(context.Background(), stream) {
		if err != nil {
			sawErr = err
			count++
			continue
		}
		if ev.Type != EventTurnStarted {
			t.Fatalf("unexpected event: %+v", ev)
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one error yield, got %d", count)
	}
	if !errors.Is(sawErr, boom) {
		t.Fatalf("unexpected error: %v", sawErr)
	}
}

func TestEventsStopsWhenYieldReturnsFalse(t *testing.T) {
	stream := &scriptedStream{events: []Event{
		{Type: EventTurnStarted, Sequence: 1},
		{Type: EventTextDelta, Sequence: 2, Text: "a"},
		{Type: EventTextDelta, Sequence: 3, Text: "b"},
	}}
	seen := 0
	for _, err := range Events(context.Background(), stream) {
		if err != nil {
			t.Fatalf("unexpected iterator error: %v", err)
		}
		seen++
		break
	}
	if seen != 1 {
		t.Fatalf("expected one yielded event, got %d", seen)
	}
	if stream.index != 1 {
		t.Fatalf("iterator should stop pulling after yield returns false, index=%d", stream.index)
	}
}

func TestEventsNilStream(t *testing.T) {
	count := 0
	for _, err := range Events(context.Background(), nil) {
		count++
		if err == nil {
			t.Fatal("expected error for nil stream")
		}
	}
	if count != 1 {
		t.Fatalf("expected one error, got %d", count)
	}
}

func TestEventsPropagatesContextErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stream := &scriptedStream{events: []Event{{Type: EventTurnStarted}}}
	var got error
	for _, err := range Events(ctx, stream) {
		got = err
	}
	if !errors.Is(got, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", got)
	}
}
