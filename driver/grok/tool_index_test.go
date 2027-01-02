package grok

import (
	"context"
	"sync"
	"testing"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/internal/transport/acp"
)

func TestGrokToolIndexBindsZeroAndPositive(t *testing.T) {
	drv := &Driver{}
	target := newTurn(drv, "turn-1", "sess-1")
	target.gate.Lock()
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call", ToolCallID: "call-0", ToolName: "shell", HasToolIndex: true, ToolIndex: 0,
	})
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call", ToolCallID: "call-7", ToolName: "edit", HasToolIndex: true, ToolIndex: 7,
	})
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call_delta_chunk", HasToolIndex: true, ToolIndex: 0, Text: "zero",
	})
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call_update", HasToolIndex: true, ToolIndex: 7, Status: "completed", Text: "seven",
	})
	target.gate.Unlock()

	events := readToolEvents(t, target, 4)
	if events[2].ItemID != "call-0" || events[2].Tool.Output != "zero" {
		t.Fatalf("zero index delta = %+v tool=%+v", events[2], events[2].Tool)
	}
	if events[3].Type != core.EventToolCompleted || events[3].ItemID != "call-7" || events[3].Tool.Output != "seven" {
		t.Fatalf("positive index update = %+v tool=%+v", events[3], events[3].Tool)
	}
}

func TestGrokToolIndexUnknownStaysEmpty(t *testing.T) {
	drv := &Driver{}
	target := newTurn(drv, "turn-1", "sess-1")
	target.gate.Lock()
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call_delta_chunk", HasToolIndex: true, ToolIndex: 3, Text: "missing",
	})
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "agent_message_chunk", HasToolIndex: true, ToolIndex: 3, ToolCallID: "not-a-tool", Text: "hi",
	})
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call_delta_chunk", HasToolIndex: true, ToolIndex: 3, Text: "still-missing",
	})
	target.gate.Unlock()

	events := readToolEvents(t, target, 3)
	if events[0].ItemID != "" || events[0].Tool.ID != "" {
		t.Fatalf("unknown index was invented: %+v", events[0])
	}
	if events[1].Type != core.EventTextDelta {
		t.Fatalf("message chunk changed type: %s", events[1].Type)
	}
	if events[2].ItemID != "" {
		t.Fatalf("non-tool update stored a binding: %+v", events[2])
	}
}

func TestGrokToolIndexCapKeepsExistingUpdates(t *testing.T) {
	drv := &Driver{}
	target := newTurn(drv, "turn-1", "sess-1")
	target.gate.Lock()
	for index := 0; index < maxToolIndexBindings; index++ {
		drv.handleUpdateForTurn(target, acp.Update{
			Kind: "tool_call", ToolCallID: "id", ToolName: "shell", HasToolIndex: true, ToolIndex: index,
		})
	}
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call", ToolCallID: "overflow", ToolName: "shell", HasToolIndex: true, ToolIndex: 10000,
	})
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call", ToolCallID: "replaced", ToolName: "shell", HasToolIndex: true, ToolIndex: 0,
	})
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call_delta_chunk", HasToolIndex: true, ToolIndex: 10000, Text: "lost",
	})
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call_delta_chunk", HasToolIndex: true, ToolIndex: 0, Text: "kept",
	})
	target.gate.Unlock()

	if len(target.toolIndexIDs) != maxToolIndexBindings {
		t.Fatalf("bindings = %d", len(target.toolIndexIDs))
	}
	if _, ok := target.toolIndexIDs[10000]; ok || target.toolIndexIDs[0] != "replaced" {
		t.Fatalf("cap did not preserve replacement semantics: %#v", target.toolIndexIDs)
	}
	events := readToolEvents(t, target, maxToolIndexBindings+4)
	overflow := events[maxToolIndexBindings]
	unknown := events[maxToolIndexBindings+2]
	replaced := events[maxToolIndexBindings+3]
	if overflow.ItemID != "overflow" || unknown.ItemID != "" || replaced.ItemID != "replaced" || replaced.Tool.Output != "kept" {
		t.Fatalf("overflow=%q unknown=%q replaced=%q output=%q", overflow.ItemID, unknown.ItemID, replaced.ItemID, replaced.Tool.Output)
	}
}

func TestGrokToolIndexBindingIsSerializedByGate(t *testing.T) {
	drv := &Driver{}
	target := newTurn(drv, "turn-1", "sess-1")
	var wg sync.WaitGroup
	for index := 0; index < 32; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			target.gate.Lock()
			drv.handleUpdateForTurn(target, acp.Update{
				Kind: "tool_call", ToolCallID: "id", ToolName: "shell", HasToolIndex: true, ToolIndex: index,
			})
			target.gate.Unlock()
		}(index)
	}
	wg.Wait()
	target.gate.Lock()
	drv.handleUpdateForTurn(target, acp.Update{
		Kind: "tool_call_delta_chunk", HasToolIndex: true, ToolIndex: 31, Text: "last",
	})
	target.gate.Unlock()
	if len(target.toolIndexIDs) != 32 {
		t.Fatalf("bindings = %d", len(target.toolIndexIDs))
	}
	events := readToolEvents(t, target, 33)
	if events[32].ItemID != "id" || events[32].Tool.Output != "last" {
		t.Fatalf("resolved tail = %+v", events[32])
	}
}

func readToolEvents(t *testing.T, target *turn, count int) []core.Event {
	t.Helper()
	events := make([]core.Event, 0, count)
	for index := 0; index < count; index++ {
		event, err := target.queue.Next(context.Background())
		if err != nil {
			t.Fatalf("event %d: %v", index, err)
		}
		events = append(events, event)
	}
	return events
}
