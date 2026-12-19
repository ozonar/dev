package rag

import (
	"strings"
	"testing"
)

func TestChunkContentKeepsSmallFileWhole(t *testing.T) {
	content := "func a() {\n\tx()\n}\n\nfunc b() {\n\ty()\n}\n"
	chunks := chunkContent(content)
	if len(chunks) != 1 {
		t.Fatalf("chunkContent() = %d chunks, want 1", len(chunks))
	}
	if chunks[0].StartLine != 1 || chunks[0].EndLine != 7 {
		t.Errorf("chunk lines = %d-%d, want 1-7", chunks[0].StartLine, chunks[0].EndLine)
	}
}

func TestChunkContentRespectsMaxLines(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString("line\n")
	}
	chunks := chunkContent(b.String())
	if len(chunks) < 2 {
		t.Fatalf("chunkContent() = %d chunks, want >= 2", len(chunks))
	}
	for _, ch := range chunks {
		if lines := ch.EndLine - ch.StartLine + 1; lines > chunkMaxLines {
			t.Errorf("chunk %d has %d lines, want <= %d", ch.Ordinal, lines, chunkMaxLines)
		}
	}
}

func TestChunkContentSkipsBlankContent(t *testing.T) {
	if chunks := chunkContent("\n\n   \n"); len(chunks) != 0 {
		t.Errorf("chunkContent(blank) = %d chunks, want 0", len(chunks))
	}
}

func TestChunkContentSplitsAtBlankLine(t *testing.T) {
	// Строк больше лимита: разрез должен попасть на пустую строку.
	var b strings.Builder
	for i := 0; i < chunkMaxLines+5; i++ {
		if i == 40 {
			b.WriteString("\n")
			continue
		}
		b.WriteString("line\n")
	}
	chunks := chunkContent(b.String())
	if len(chunks) < 2 {
		t.Fatalf("chunkContent() = %d chunks, want >= 2", len(chunks))
	}
	// Первый чанк должен закончиться на пустой строке (после неё начинается
	// следующий), то есть его EndLine указывает на пустую строку.
	first := chunks[0]
	lines := strings.Split(b.String(), "\n")
	if strings.TrimSpace(lines[first.EndLine-1]) != "" {
		t.Errorf("first chunk ends at non-blank line %d: %q", first.EndLine, lines[first.EndLine-1])
	}
}

func TestChunkContentSplitsLongLine(t *testing.T) {
	// Строка длиннее лимита должна быть разрезана на несколько чанков,
	// иначе эмбеддинг превысит лимит токенов модели.
	line := strings.Repeat("x", chunkMaxChars*2+10)
	chunks := chunkContent(line + "\n")
	if len(chunks) < 3 {
		t.Fatalf("chunkContent(long line) = %d chunks, want >= 3", len(chunks))
	}
	var joined strings.Builder
	for _, ch := range chunks {
		if n := len([]rune(ch.Content)); n > chunkMaxChars {
			t.Errorf("chunk %d has %d chars, want <= %d", ch.Ordinal, n, chunkMaxChars)
		}
		if ch.StartLine != 1 || ch.EndLine != 1 {
			t.Errorf("chunk %d lines = %d-%d, want 1-1", ch.Ordinal, ch.StartLine, ch.EndLine)
		}
		joined.WriteString(ch.Content)
	}
	if joined.String() != line {
		t.Error("split chunks do not reconstruct the original line")
	}
}

func TestChunkContentLimitsCharsPerChunk(t *testing.T) {
	// Много коротких строк суммарно длиннее лимита: чанк не должен превышать
	// лимит символов, даже если укладывается в лимит строк.
	var b strings.Builder
	for i := 0; i < chunkMaxLines; i++ {
		b.WriteString(strings.Repeat("a", 100))
		b.WriteString("\n")
	}
	chunks := chunkContent(b.String())
	if len(chunks) < 2 {
		t.Fatalf("chunkContent() = %d chunks, want >= 2", len(chunks))
	}
	for _, ch := range chunks {
		if n := len([]rune(ch.Content)); n > chunkMaxChars {
			t.Errorf("chunk %d has %d chars, want <= %d", ch.Ordinal, n, chunkMaxChars)
		}
	}
}

func TestChunkContentCountsLimitInRunes(t *testing.T) {
	// Лимит считается в рунах, а не байтах: строка из CJK-символов, которая
	// в байтах превышает лимит, в рунах укладывается и дробиться не должна.
	line := strings.Repeat("漢", chunkMaxChars/2)
	chunks := chunkContent(line + "\n")
	if len(chunks) != 1 {
		t.Fatalf("chunkContent() = %d chunks, want 1", len(chunks))
	}
	if got := len([]rune(chunks[0].Content)); got != chunkMaxChars/2 {
		t.Errorf("chunk has %d runes, want %d", got, chunkMaxChars/2)
	}
}
