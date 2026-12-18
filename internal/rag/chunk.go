package rag

import "strings"

// Chunk — фрагмент файла: единица индексации и поиска.
type Chunk struct {
	Ordinal   int
	StartLine int // 1-based, включительно
	EndLine   int // 1-based, включительно
	Content   string
}

// chunkMaxLines — максимальное число строк в одном чанке. Ограничение
// связано с лимитом токенов модели эмбеддингов и качеством вектора.
const chunkMaxLines = 80

// chunkContent разбивает содержимое файла на чанки. Границы чанков
// выравниваются по пустым строкам — естественным разделителям функций и
// блоков, — но чанк не превышает chunkMaxLines строк.
func chunkContent(content string) []Chunk {
	lines := strings.Split(content, "\n")
	// Завершающая пустая строка после последнего \n не образует чанк.
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}

	var chunks []Chunk
	for start := 0; start < len(lines); {
		end := start + chunkMaxLines
		if end >= len(lines) {
			end = len(lines)
		} else {
			end = breakLine(lines, start, end)
		}
		text := strings.Join(lines[start:end], "\n")
		if strings.TrimSpace(text) != "" {
			chunks = append(chunks, Chunk{
				Ordinal:   len(chunks),
				StartLine: start + 1,
				EndLine:   end,
				Content:   text,
			})
		}
		start = end
	}
	return chunks
}

// breakLine ищет ближайшую к maxEnd пустую строку в диапазоне (start, maxEnd),
// чтобы разрезать чанк по логической границе. Если пустой строки нет,
// возвращается maxEnd.
func breakLine(lines []string, start, maxEnd int) int {
	for i := maxEnd - 1; i > start; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			return i + 1
		}
	}
	return maxEnd
}
