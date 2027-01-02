package acp

import (
	"strings"
	"testing"
)

func TestExtractContentBlockDiffObjectAndArray(t *testing.T) {
	object := []byte(`{"type":"diff","path":"main.go","oldText":"before","newText":"after"}`)
	wantObject := "diff main.go\n--- old\nbefore\n+++ new\nafter"
	if got := extractContentBlockText(object); got != wantObject {
		t.Fatalf("object diff = %q", got)
	}

	array := []byte(`[{"type":"text","text":"before"},{"type":"diff","path":"main.go","old_text":"old","new_text":"new"},{"type":"text","text":"after"}]`)
	wantArray := "before\ndiff main.go\n--- old\nold\n+++ new\nnew\nafter"
	if got := extractContentBlockText(array); got != wantArray {
		t.Fatalf("mixed array = %q", got)
	}
}

func TestExtractContentBlockPrefersCamelCaseDiffFields(t *testing.T) {
	raw := []byte(`{"type":"diff","path":"a.go","oldText":"camel-old","old_text":"snake-old","newText":"camel-new","new_text":"snake-new"}`)
	want := "diff a.go\n--- old\ncamel-old\n+++ new\ncamel-new"
	if got := extractContentBlockText(raw); got != want {
		t.Fatalf("camelCase preference = %q", got)
	}
	snake := []byte(`{"type":"diff","path":"a.go","old_text":"only-old","new_text":"only-new"}`)
	wantSnake := "diff a.go\n--- old\nonly-old\n+++ new\nonly-new"
	if got := extractContentBlockText(snake); got != wantSnake {
		t.Fatalf("snake_case diff = %q", got)
	}
}

func TestExtractContentBlockSkipsEmptyAndMalformedDiffs(t *testing.T) {
	raw := []byte(`[{"type":"text","text":"keep"},{"type":"diff"},{"type":"diff","path":"","oldText":"","newText":""},5,{"type":"diff","path":1,"newText":"bad"},{"type":"diff","path":"ok.go","newText":"next"}]`)
	want := "keep\ndiff ok.go\n+++ new\nnext"
	if got := extractContentBlockText(raw); got != want {
		t.Fatalf("degraded array = %q", got)
	}
	if got := extractContentBlockText([]byte(`[1,2,3]`)); got != "" {
		t.Fatalf("numeric array = %q", got)
	}
}

func TestExtractContentBlockDropsOversizedBlock(t *testing.T) {
	huge := strings.Repeat("x", maxContentBlockBytes)
	raw := `[{"type":"text","text":"keep"},{"type":"diff","path":"big.go","newText":"` + huge + `"},{"type":"text","text":"tail"}]`
	if got := extractContentBlockText([]byte(raw)); got != "keeptail" {
		t.Fatalf("oversized sibling preservation = %q", got)
	}
}

func TestParseUpdateDeltaChunkAliases(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		text  string
		id    string
		index int
		has   bool
	}{
		{
			name: "snake id and arguments delta",
			raw:  `{"sessionUpdate":"tool_call_delta_chunk","tool_call_id":"call-1","arguments_delta":"{\"a\":1}","tool_index":0}`,
			text: `{"a":1}`, id: "call-1", index: 0, has: true,
		},
		{
			name: "camelCase id wins and positive index",
			raw:  `{"sessionUpdate":"tool_call","toolCallId":"camel","tool_call_id":"snake","toolIndex":7,"tool_index":1}`,
			id:   "camel", index: 7, has: true,
		},
		{
			name: "delta wins over arguments",
			raw:  `{"sessionUpdate":"tool_call_delta_chunk","delta":"live","arguments_delta":"hidden","argumentsDelta":"also-hidden"}`,
			text: "live",
		},
		{
			name: "arguments delta snake wins over camel",
			raw:  `{"sessionUpdate":"tool_call_delta_chunk","arguments_delta":"snake","argumentsDelta":"camel"}`,
			text: "snake",
		},
		{
			name: "content still overrides arguments delta",
			raw:  `{"sessionUpdate":"tool_call_update","arguments_delta":"hidden","content":{"type":"text","text":"visible"}}`,
			text: "visible",
		},
		{
			name:  "negative index falls back to snake",
			raw:   `{"sessionUpdate":"tool_call_delta_chunk","toolIndex":-1,"tool_index":4}`,
			index: 4, has: true,
		},
		{
			name: "fractional index is ignored",
			raw:  `{"sessionUpdate":"tool_call_delta_chunk","tool_index":1.5,"toolCallId":"kept"}`,
			id:   "kept",
		},
		{
			name: "omitted index stays unset",
			raw:  `{"sessionUpdate":"tool_call","toolCallId":"plain"}`,
			id:   "plain",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			update := parseUpdate("sess-1", []byte(tc.raw))
			if update.Text != tc.text || update.ToolCallID != tc.id || update.HasToolIndex != tc.has || update.ToolIndex != tc.index {
				t.Fatalf("update text=%q id=%q index=%d has=%v", update.Text, update.ToolCallID, update.ToolIndex, update.HasToolIndex)
			}
		})
	}
}

func TestParseUpdateRendersDiffContentOverArguments(t *testing.T) {
	raw := []byte(`{"sessionUpdate":"tool_call_update","tool_call_id":"call-9","arguments_delta":"ignored","content":{"type":"diff","path":"a.go","new_text":"body"}}`)
	update := parseUpdate("sess-1", raw)
	if update.ToolCallID != "call-9" {
		t.Fatalf("id = %q", update.ToolCallID)
	}
	if update.Text != "diff a.go\n+++ new\nbody" {
		t.Fatalf("diff text = %q", update.Text)
	}
}
