package acp

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// maxContentBlockBytes bounds one structured content block before it is rendered.
// Oversized blocks are dropped so the rest of an update can still be decoded.
const maxContentBlockBytes = 1 << 20

type contentPiece struct {
	text  string
	block bool
}

type contentBlock struct {
	Type         string          `json:"type"`
	Text         string          `json:"text"`
	Path         json.RawMessage `json:"path"`
	OldText      json.RawMessage `json:"oldText"`
	OldTextSnake json.RawMessage `json:"old_text"`
	NewText      json.RawMessage `json:"newText"`
	NewTextSnake json.RawMessage `json:"new_text"`
}

type decodedString struct {
	value   string
	present bool
	valid   bool
}

// extractContentBlockText decodes content blocks encoded either as one JSON
// object or as an array of structured content blocks. Text blocks are
// concatenated. Diff blocks become readable plain text. A malformed or
// oversized block is skipped without discarding its siblings.
func extractContentBlockText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '[' {
		return joinContentPieces(decodeContentArray(raw))
	}
	piece, ok := contentBlockPiece(raw)
	if !ok {
		return ""
	}
	return piece.text
}

func decodeContentArray(raw json.RawMessage) []contentPiece {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	pieces := make([]contentPiece, 0, len(items))
	for _, item := range items {
		piece, ok := contentBlockPiece(item)
		if ok && piece.text != "" {
			pieces = append(pieces, piece)
		}
	}
	return pieces
}

func contentBlockPiece(raw json.RawMessage) (contentPiece, bool) {
	if len(raw) > maxContentBlockBytes {
		return contentPiece{}, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return contentPiece{}, false
	}
	var block contentBlock
	if err := json.Unmarshal(raw, &block); err != nil {
		return contentPiece{}, false
	}
	if strings.TrimSpace(block.Type) == "diff" {
		return diffContentPiece(block)
	}
	if block.Text == "" {
		return contentPiece{}, false
	}
	return contentPiece{text: block.Text}, true
}

func diffContentPiece(block contentBlock) (contentPiece, bool) {
	text := renderDiffBlock(block)
	if text == "" {
		return contentPiece{}, false
	}
	return contentPiece{text: text, block: true}, true
}

func joinContentPieces(pieces []contentPiece) string {
	var builder strings.Builder
	lastBlock := false
	for _, piece := range pieces {
		appendContentPiece(&builder, piece, lastBlock)
		if piece.text != "" {
			lastBlock = piece.block
		}
	}
	return builder.String()
}

func appendContentPiece(builder *strings.Builder, piece contentPiece, lastBlock bool) {
	if piece.text == "" {
		return
	}
	if builder.Len() > 0 && (piece.block || lastBlock) {
		builder.WriteByte('\n')
	}
	builder.WriteString(piece.text)
}

func renderDiffBlock(block contentBlock) string {
	path := decodeJSONString(block.Path)
	oldText, oldOK := preferDecodedString(decodeJSONString(block.OldText), decodeJSONString(block.OldTextSnake))
	newText, newOK := preferDecodedString(decodeJSONString(block.NewText), decodeJSONString(block.NewTextSnake))
	if !path.valid || !oldOK || !newOK || diffIsEmpty(path, oldText, newText) {
		return ""
	}
	return formatDiff(path.value, oldText, newText)
}

func diffIsEmpty(path, oldText, newText decodedString) bool {
	if strings.TrimSpace(path.value) != "" {
		return false
	}
	if oldText.present && oldText.value != "" {
		return false
	}
	return !newText.present || newText.value == ""
}

func formatDiff(path string, oldText, newText decodedString) string {
	var builder strings.Builder
	builder.WriteString("diff")
	if trimmed := strings.TrimSpace(path); trimmed != "" {
		builder.WriteByte(' ')
		builder.WriteString(path)
	}
	writeDiffSection(&builder, "--- old", oldText)
	writeDiffSection(&builder, "+++ new", newText)
	return builder.String()
}

func writeDiffSection(builder *strings.Builder, header string, field decodedString) {
	if !field.present {
		return
	}
	builder.WriteByte('\n')
	builder.WriteString(header)
	builder.WriteByte('\n')
	builder.WriteString(field.value)
}

func preferDecodedString(primary, fallback decodedString) (decodedString, bool) {
	if !primary.valid || !fallback.valid {
		return decodedString{}, false
	}
	if primary.present {
		return primary, true
	}
	return fallback, true
}

func decodeJSONString(raw json.RawMessage) decodedString {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return decodedString{valid: true}
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil || !utf8.ValidString(value) {
		return decodedString{}
	}
	return decodedString{value: value, present: true, valid: true}
}
