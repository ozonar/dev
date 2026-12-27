package search

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"dev/internal/ai"
	"dev/internal/common"
)

// errStopWalk — сигнал обхода о досрочной остановке (лимит результатов).
var errStopWalk = errors.New("stop walk")

// Лимиты результата инструментов. Они защищают контекст модели от
// переполнения: инструмент возвращает модель только обозримую выборку.
const (
	maxGlobResults  = 200 // максимум путей от glob
	maxGrepMatches  = 200 // максимум совпадений от grep
	maxGrepLineLen  = 500 // максимум символов в строке совпадения
	maxReadFileSize = 512 * 1024
)

// tools выполняет примитивы поиска в корне проекта.
type tools struct {
	root string
}

// Specs описывает инструменты для модели (нативный function calling).
func (t *tools) Specs() []ai.ToolSpec {
	return []ai.ToolSpec{
		{
			Name:        "glob",
			Description: "Find files in the project by a glob pattern (supports ** for any depth). Use it to locate files by name or extension.",
			Parameters: json.RawMessage(`{
				"type": "object",
				"properties": {
					"pattern": {"type": "string", "description": "Glob pattern relative to the project root, e.g. \"**/*.go\" or \"internal/**/client*.go\""}
				},
				"required": ["pattern"]
			}`),
		},
		{
			Name:        "grep",
			Description: "Search file contents across the project with a regular expression. Returns matching lines with file and line number.",
			Parameters: json.RawMessage(`{
				"type": "object",
				"properties": {
					"pattern": {"type": "string", "description": "Regular expression (RE2 syntax) to match against file lines"},
					"glob": {"type": "string", "description": "Optional glob to restrict which files are searched, e.g. \"**/*.go\""}
				},
				"required": ["pattern"]
			}`),
		},
		{
			Name:        "read",
			Description: "Read a file or a line range of a file. Returns numbered lines to help referencing exact code locations.",
			Parameters: json.RawMessage(`{
				"type": "object",
				"properties": {
					"path": {"type": "string", "description": "File path relative to the project root"},
					"start": {"type": "integer", "description": "First line to read (1-based, inclusive). Optional."},
					"end": {"type": "integer", "description": "Last line to read (1-based, inclusive). Optional."}
				},
				"required": ["path"]
			}`),
		},
	}
}

// isExcludedPath сообщает, что путь недоступен для чтения и поиска: это
// файл окружения (.env*) или файл внутри служебного каталога (SkipDirs,
// например .git, node_modules). Защищает от попадания секретов и служебных
// данных в результаты поиска.
func isExcludedPath(rel string) bool {
	rel = filepath.ToSlash(rel)
	name := filepath.Base(rel)
	if name == ".env" || strings.HasPrefix(name, ".env.") {
		return true
	}
	for _, seg := range strings.Split(rel, "/") {
		if common.SkipDirs[seg] {
			return true
		}
	}
	return false
}

// Run выполняет инструмент по имени с аргументами в формате JSON.
func (t *tools) Run(name string, args json.RawMessage) (string, error) {
	switch name {
	case "glob":
		return t.glob(args)
	case "grep":
		return t.grep(args)
	case "read":
		return t.read(args)
	default:
		return "", fmt.Errorf("unknown tool: %s", name)
	}
}

// globArgs — аргументы инструмента glob.
type globArgs struct {
	Pattern string `json:"pattern"`
}

// glob возвращает пути файлов проекта, соответствующих паттерну.
// Паттерн без "/" сопоставляется с именем файла, с "/" — с относительным
// путём. Поддерживается "**" (любая вложенность).
func (t *tools) glob(args json.RawMessage) (string, error) {
	var a globArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("invalid arguments for glob: %w", err)
	}
	pattern := filepath.ToSlash(strings.TrimSpace(a.Pattern))
	if pattern == "" {
		return "", fmt.Errorf("glob requires a pattern")
	}

	var matches []string
	err := t.walkFiles(func(rel string) bool {
		if isExcludedPath(rel) || !matchGlob(pattern, rel) {
			return true
		}
		matches = append(matches, rel)
		// Собираем на один элемент больше лимита, чтобы отличить «ровно
		// maxGlobResults без усечения» от реального усечения.
		return len(matches) <= maxGlobResults
	})
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return fmt.Sprintf("No files match %s.", a.Pattern), nil
	}
	truncated := len(matches) > maxGlobResults
	if truncated {
		matches = matches[:maxGlobResults]
	}
	return formatList(matches, truncated, maxGlobResults), nil
}

// grepArgs — аргументы инструмента grep.
type grepArgs struct {
	Pattern string `json:"pattern"`
	Glob    string `json:"glob"`
}

// grep ищет совпадения регулярного выражения в строках файлов проекта.
// Необязательный glob ограничивает набор файлов.
func (t *tools) grep(args json.RawMessage) (string, error) {
	var a grepArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("invalid arguments for grep: %w", err)
	}
	if strings.TrimSpace(a.Pattern) == "" {
		return "", fmt.Errorf("grep requires a pattern")
	}
	re, err := regexp.Compile(a.Pattern)
	if err != nil {
		return "", fmt.Errorf("invalid grep pattern: %w", err)
	}
	fileGlob := filepath.ToSlash(strings.TrimSpace(a.Glob))

	var out []string
	walkErr := t.walkFiles(func(rel string) bool {
		if fileGlob != "" && !matchGlob(fileGlob, rel) {
			return true
		}
		data, ok := readTextFile(t.root, rel)
		if !ok {
			return true
		}
		for i, line := range strings.Split(string(data), "\n") {
			if !re.MatchString(line) {
				continue
			}
			out = append(out, fmt.Sprintf("%s:%d: %s", rel, i+1, clampLine(line)))
			// На один элемент больше лимита — для точного признака усечения.
			if len(out) > maxGrepMatches {
				return false
			}
		}
		return true
	})
	if walkErr != nil {
		return "", walkErr
	}
	if len(out) == 0 {
		return fmt.Sprintf("No matches for %s.", a.Pattern), nil
	}
	truncated := len(out) > maxGrepMatches
	if truncated {
		out = out[:maxGrepMatches]
	}
	return formatList(out, truncated, maxGrepMatches), nil
}

// readArgs — аргументы инструмента read.
type readArgs struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// read возвращает содержимое файла или его диапазона строк с нумерацией
// (1-based). Номера строк помогают модели указывать точные локации.
func (t *tools) read(args json.RawMessage) (string, error) {
	var a readArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("invalid arguments for read: %w", err)
	}
	data, ok := readTextFile(t.root, a.Path)
	if !ok {
		return "", fmt.Errorf("cannot read file: %s", a.Path)
	}

	lines := strings.Split(string(data), "\n")
	chunk, first, ok := lineRange(lines, a.Start, a.End)
	if !ok {
		return fmt.Sprintf("Line %d is beyond the end of %s (%d lines).", a.Start, a.Path, len(lines)), nil
	}
	out := numberLines(chunk, first)
	if wantEnd := a.End; wantEnd > 0 && wantEnd > first+len(chunk)-1 {
		out += fmt.Sprintf("\n... output truncated at %d lines ...", maxSnippetLines)
	}
	return out, nil
}

// walkFiles обходит файлы проекта (без служебных каталогов) и вызывает fn
// для каждого относительного пути (slash-разделители). Если fn возвращает
// false — обход прекращается.
func (t *tools) walkFiles(fn func(rel string) bool) error {
	absRoot, err := filepath.Abs(t.root)
	if err != nil {
		return err
	}
	err = common.WalkWithExclusions(absRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(absRoot, path)
		if relErr != nil {
			return nil
		}
		if !fn(filepath.ToSlash(rel)) {
			return errStopWalk
		}
		return nil
	}, nil)
	if errors.Is(err, errStopWalk) {
		return nil
	}
	return err
}

// matchGlob сопоставляет glob-паттерн с относительным путём. Паттерн без
// разделителя "/" применяется к имени файла; "**" соответствует любому
// числу сегментов пути.
func matchGlob(pattern, rel string) bool {
	rel = filepath.ToSlash(rel)
	if !strings.Contains(pattern, "/") {
		return matchSegments([]string{pattern}, []string{filepath.Base(rel)})
	}
	return matchSegments(strings.Split(pattern, "/"), strings.Split(rel, "/"))
}

// matchSegments рекурсивно сопоставляет сегменты паттерна и пути. Сегмент
// "**" поглощает ноль и более сегментов пути.
func matchSegments(pat, seg []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			if len(pat) == 1 {
				return true
			}
			for i := 0; i <= len(seg); i++ {
				if matchSegments(pat[1:], seg[i:]) {
					return true
				}
			}
			return false
		}
		if len(seg) == 0 {
			return false
		}
		if ok, _ := filepath.Match(pat[0], seg[0]); !ok {
			return false
		}
		pat, seg = pat[1:], seg[1:]
	}
	return len(seg) == 0
}

// readTextFile читает файл проекта, если он пригоден для текстового поиска:
// путь не служебный, размер в пределах лимита, содержимое — валидный UTF-8
// без NUL-байтов.
func readTextFile(root, rel string) ([]byte, bool) {
	if isExcludedPath(rel) {
		return nil, false
	}
	full, ok := resolveInsideRoot(root, rel)
	if !ok {
		return nil, false
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > maxReadFileSize {
		return nil, false
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, false
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, false
	}
	return data, true
}

// lineRange возвращает срез строк [start-1:end] (1-based, включительно) с
// обрезкой до maxSnippetLines. Возвращает фактический номер первой строки;
// ok=false, если start выходит за конец файла. Общая логика для инструмента
// read и подтягивания фрагментов находок.
func lineRange(lines []string, start, end int) (chunk []string, first int, ok bool) {
	if start <= 0 {
		start = 1
	}
	if end <= 0 || end > len(lines) {
		end = len(lines)
	}
	if start > len(lines) {
		return nil, 0, false
	}
	if end < start {
		end = start
	}
	if end-start+1 > maxSnippetLines {
		end = start + maxSnippetLines - 1
	}
	return lines[start-1 : end], start, true
}

// numberLines нумерует строки начиная с firstLine в формате "<n> | <text>".
func numberLines(lines []string, firstLine int) string {
	var b strings.Builder
	for i, line := range lines {
		fmt.Fprintf(&b, "%d | %s\n", firstLine+i, line)
	}
	return strings.TrimRight(b.String(), "\n")
}

// clampLine обрезает длинную строку совпадения, чтобы одна строка не
// занимала весь контекст модели.
func clampLine(line string) string {
	if utf8.RuneCountInString(line) <= maxGrepLineLen {
		return line
	}
	return string([]rune(line)[:maxGrepLineLen]) + "..."
}

// formatList формирует результат инструмента: элементы построчно и пометка
// об усечении выборки.
func formatList(items []string, truncated bool, limit int) string {
	out := strings.Join(items, "\n")
	if truncated {
		out += fmt.Sprintf("\n... output truncated at %d results ...", limit)
	}
	return out
}
