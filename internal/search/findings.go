package search

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"dev/internal/ai"
)

// maxSnippetLines — предел строк фрагмента кода в одной находке. Диапазон
// задаёт модель; слишком широкий диапазон обрезается, чтобы результат
// оставался обозримым для агента-потребителя.
const maxSnippetLines = 200

// Finding — одна находка: место в коде, которое пригодится для задачи.
// Поля path и why заполняет модель; snippet подтягивается из файла по
// указанному диапазону строк, поэтому код в результате всегда точный.
type Finding struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	Why       string `json:"why"`
	Snippet   string `json:"snippet,omitempty"`
}

// findingsResponse — финальный ответ модели: список находок.
type findingsResponse struct {
	Findings []Finding `json:"findings"`
}

// parseFindings разбирает финальный ответ модели и обогащает находки
// фрагментами кода. Находки с нечитаемым или несуществующим файлом
// отбрасываются: результат содержит только проверенные места, чтобы
// агент-потребитель не получал мусорные пути.
func parseFindings(root, content string) ([]Finding, error) {
	raw := ai.ExtractJSON(content)
	var resp findingsResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, fmt.Errorf("the model did not return a valid findings JSON: %w", err)
	}

	out := make([]Finding, 0, len(resp.Findings))
	for _, f := range resp.Findings {
		if strings.TrimSpace(f.Path) == "" {
			continue
		}
		snippet, actualEnd, ok := readSnippet(root, f.Path, f.StartLine, f.EndLine)
		if !ok {
			continue
		}
		f.Snippet = snippet
		// Диапазон мог быть усечён до окна сниппета: сдвигаем EndLine, чтобы
		// он не расходился с фактическим содержимым snippet.
		if f.StartLine > 0 && actualEnd > 0 {
			f.EndLine = actualEnd
		}
		out = append(out, f)
	}
	return out, nil
}

// readSnippet читает фрагмент файла по диапазону строк (1-based, включительно)
// и возвращает фактический номер последней строки snippet (с учётом усечения
// до maxSnippetLines). ok=false означает, что файл отсутствует, нечитаем,
// небезопасен (служебный или секретный) либо путь выходит за пределы корня —
// тогда находка считается невалидной. Пустой диапазон (start<=0 или end<=0)
// допустим: файл существует, но фрагмент не запрашивался.
func readSnippet(root, path string, start, end int) (snippet string, actualEnd int, ok bool) {
	// Чтение идёт через readTextFile — единая проверка безопасности
	// (исключение .env* и служебных каталогов, размер, UTF-8 без NUL).
	data, ok := readTextFile(root, path)
	if !ok {
		return "", 0, false
	}
	// Диапазон не задан — фрагмент не запрашивался.
	if start <= 0 {
		return "", 0, true
	}
	// Задано только начало — читаем одну строку, а не пустой фрагмент.
	if end <= 0 {
		end = start
	}

	lines := strings.Split(string(data), "\n")
	chunk, first, ok := lineRange(lines, start, end)
	if !ok {
		return "", 0, false
	}
	return strings.Join(chunk, "\n"), first + len(chunk) - 1, true
}

// resolveInsideRoot приводит относительный путь к абсолютному внутри корня
// и отклоняет выход за его пределы ("../" и абсолютные пути). Симлинки
// разрешаются, поэтому ссылка внутри проекта, ведущая наружу, тоже
// отклоняется. Защищает от чтения файлов вне проекта по пути, предложенному
// моделью.
func resolveInsideRoot(root, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolved
	}
	absFull, err := filepath.Abs(filepath.Join(absRoot, clean))
	if err != nil {
		return "", false
	}
	// Разрешаем симлинки и у найденного файла: цель должна остаться внутри
	// корня. Если файл не существует, EvalSymlinks вернёт ошибку — тогда
	// проверяем неразрешённый путь (дальнейшее чтение всё равно не пройдёт).
	if resolved, err := filepath.EvalSymlinks(absFull); err == nil {
		absFull = resolved
	}
	if absFull != absRoot && !strings.HasPrefix(absFull, absRoot+string(filepath.Separator)) {
		return "", false
	}
	return absFull, true
}

// RenderJSON сериализует находки в JSON — основной машиночитаемый формат
// для агента-потребителя.
func RenderJSON(findings []Finding) (string, error) {
	data, err := json.MarshalIndent(findingsResponse{Findings: findings}, "", "  ")
	if err != nil {
		return "", fmt.Errorf("failed to marshal findings: %w", err)
	}
	return string(data), nil
}

// RenderMarkdown выводит находки в человекочитаемом виде для отладки.
func RenderMarkdown(findings []Finding) string {
	if len(findings) == 0 {
		return "No matching code found."
	}
	var b strings.Builder
	for i, f := range findings {
		if i > 0 {
			b.WriteString("\n")
		}
		loc := f.Path
		switch {
		case f.StartLine > 0 && f.EndLine >= f.StartLine:
			loc = fmt.Sprintf("%s:%d-%d", f.Path, f.StartLine, f.EndLine)
		case f.StartLine > 0:
			loc = fmt.Sprintf("%s:%d", f.Path, f.StartLine)
		}
		if f.Symbol != "" {
			fmt.Fprintf(&b, "## %s (%s)\n", f.Symbol, loc)
		} else {
			fmt.Fprintf(&b, "## %s\n", loc)
		}
		if f.Why != "" {
			fmt.Fprintf(&b, "_Why:_ %s\n", f.Why)
		}
		if f.Snippet != "" {
			b.WriteString("```\n")
			b.WriteString(f.Snippet)
			if !strings.HasSuffix(f.Snippet, "\n") {
				b.WriteString("\n")
			}
			b.WriteString("```\n")
		}
	}
	return b.String()
}
