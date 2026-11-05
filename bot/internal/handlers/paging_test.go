package handlers

import (
	"strings"
	"testing"
)

func TestChunkLeavesShortTextAlone(t *testing.T) {
	got := Chunk("hello", 4096)
	if len(got) != 1 || got[0] != "hello" {
		t.Fatalf("Chunk = %q, want a single chunk", got)
	}
}

// The original failure this exists to prevent: a catalogue rendered into one
// string, sent as a single message, silently rejected by Telegram.
func TestChunkSplitsOnLineBoundaries(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 200; i++ {
		sb.WriteString("row with some padding to make it long enough\n")
	}
	text := sb.String()

	chunks := Chunk(text, 200)
	if len(chunks) < 2 {
		t.Fatalf("expected the text to split, got %d chunk(s)", len(chunks))
	}

	for i, chunk := range chunks {
		if len(chunk) > 200 {
			t.Errorf("chunk %d is %d bytes, over the 200 limit", i, len(chunk))
		}
		// Every chunk except possibly the last must end on a line boundary,
		// otherwise a row is visually split in half.
		if i < len(chunks)-1 && strings.HasSuffix(chunk, "\n") {
			t.Errorf("chunk %d ends with a newline, meaning the break was not clean", i)
		}
	}
}

// A single line longer than the limit must still make progress; without
// hard-splitting this loops forever.
func TestChunkHardSplitsOversizedLine(t *testing.T) {
	line := strings.Repeat("x", 1000)
	chunks := Chunk(line, 100)

	if len(chunks) != 10 {
		t.Fatalf("expected 10 chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if len(c) != 100 {
			t.Errorf("chunk %d is %d bytes, want 100", i, len(c))
		}
	}
}

func TestChunkPreservesAllContent(t *testing.T) {
	lines := make([]string, 0, 50)
	for i := 0; i < 50; i++ {
		lines = append(lines, "line "+strings.Repeat("y", i+1))
	}
	original := strings.Join(lines, "\n")

	rejoined := strings.Join(Chunk(original, 64), "\n")
	if rejoined != original {
		t.Fatalf("chunking lost content:\n got %q\nwant %q", rejoined, original)
	}
}

// A pathological row -- a long unbroken product name, or a pasted note -- must
// not be able to swallow the buffer and push the following rows out of view.
func TestChunkIsolatesOversizedLineFromNeighbours(t *testing.T) {
	text := "first row\naaaa" + strings.Repeat("b", 500) + "\nlast row"
	chunks := Chunk(text, 100)

	joined := strings.Join(chunks, "")
	if !strings.Contains(joined, "first row") {
		t.Error("lost the first row")
	}
	if !strings.Contains(joined, "last row") {
		t.Error("lost the last row")
	}
}

func TestChunkEmptyInput(t *testing.T) {
	if got := Chunk("", 100); len(got) != 1 || got[0] != "" {
		t.Fatalf("Chunk(\"\") = %q, want one empty chunk", got)
	}
}

func TestPageNav(t *testing.T) {
	if m := PageNav("x", false, false); len(m.InlineKeyboard) != 0 {
		t.Errorf("a single-page view should have no navigation, got %v", m.InlineKeyboard)
	}

	m := PageNav("cos", true, true)
	if len(m.InlineKeyboard) != 1 || len(m.InlineKeyboard[0]) != 2 {
		t.Fatalf("expected one row of two buttons, got %v", m.InlineKeyboard)
	}
	prev, next := m.InlineKeyboard[0][0], m.InlineKeyboard[0][1]
	if prev.Data != "cos:prev" || next.Data != "cos:next" {
		t.Errorf("callback data = %q/%q, want cos:prev/cos:next", prev.Data, next.Data)
	}
}

func TestPageNavSingleDirection(t *testing.T) {
	m := PageNav("cos", true, false)
	if len(m.InlineKeyboard) != 1 || len(m.InlineKeyboard[0]) != 1 {
		t.Fatalf("expected one row of one button, got %v", m.InlineKeyboard)
	}
	if m.InlineKeyboard[0][0].Data != "cos:prev" {
		t.Errorf("expected only the previous button, got %q", m.InlineKeyboard[0][0].Data)
	}
}
