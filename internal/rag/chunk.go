package rag

import (
	"strings"
	"unicode/utf8"
)

// Chunk — фрагмент файла: единица индексации и поиска.
type Chunk struct {
	Ordinal   int
	StartLine int // 1-based, включительно
	EndLine   int // 1-based, включительно
	Content   string
}

// chunkMaxLines — максимальное число строк в одном чанке. Ограничение
// связано с качеством вектора: чанк должен описывать одну логическую единицу.
const chunkMaxLines = 80

// chunkMaxChars — максимальное число символов в одном чанке. Ограничение
// связано с лимитом токенов модели эмбеддингов: одна длинная строка
// (минифицированный код, дамп, файл кэша) иначе превысила бы лимит запроса.
const chunkMaxChars = 4000

// chunkContent разбивает содержимое файла на чанки. Границы чанков
// выравниваются по пустым строкам — естественным разделителям функций и
// блоков. Чанк не превышает ни chunkMaxLines строк, ни chunkMaxChars
// символов; строка длиннее лимита разрезается на части.
func chunkContent(content string) []Chunk {
	lines := strings.Split(content, "\n")
	// Завершающая пустая строка после последнего \n не образует чанк.
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}

	var chunks []Chunk
	for start := 0; start < len(lines); {
		end := chunkEnd(lines, start)
		if end == start {
			// Строка сама превышает лимит символов — режем её на части.
			chunks = appendSplitLine(chunks, lines[start], start)
			start++
			continue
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

// chunkEnd возвращает конец диапазона строк, начинающегося с start, с учётом
// лимитов по строкам и символам. Если сработал лимит строк, граница
// сдвигается к ближайшей пустой строке (логический разделитель). Возвращает
// start, если первая строка сама превышает лимит символов.
func chunkEnd(lines []string, start int) int {
	end := start
	size := 0
	for end < len(lines) && end-start < chunkMaxLines {
		add := utf8.RuneCountInString(lines[end])
		if end > start {
			add++ // разделитель '\n'
		}
		if size+add > chunkMaxChars {
			break
		}
		size += add
		end++
	}
	if end-start == chunkMaxLines && end < len(lines) {
		end = breakLine(lines, start, end)
	}
	return end
}

// appendSplitLine разрезает строку, превышающую лимит символов, на чанки.
// Все части относятся к одной строке файла, поэтому их границы совпадают.
func appendSplitLine(chunks []Chunk, line string, lineIdx int) []Chunk {
	runes := []rune(line)
	for start := 0; start < len(runes); start += chunkMaxChars {
		end := start + chunkMaxChars
		if end > len(runes) {
			end = len(runes)
		}
		part := string(runes[start:end])
		if strings.TrimSpace(part) == "" {
			continue
		}
		chunks = append(chunks, Chunk{
			Ordinal:   len(chunks),
			StartLine: lineIdx + 1,
			EndLine:   lineIdx + 1,
			Content:   part,
		})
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
