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
