package search

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev/internal/ai"
)

// scriptedModel — тестовая модель: на каждый вызов отдаёт заранее заданный
// результат и сохраняет полученную историю для проверок.
type scriptedModel struct {
	results []ai.ChatResult
	calls   int
	history []ai.HistoryEntry
}

func (m *scriptedModel) ChatTools(history []ai.HistoryEntry, _ []ai.ToolSpec, _ float64) (ai.ChatResult, error) {
	m.history = history
	if m.calls >= len(m.results) {
		// Защита: если сценарий исчерпан, возвращаем финальный пустой ответ.
		return ai.ChatResult{Content: `{"findings":[]}`}, nil
	}
	res := m.results[m.calls]
	m.calls++
	return res, nil
}

// TestAgent_ExecutesToolThenAnswers проверяет полный цикл: модель просит
// вызвать read, получает результат, затем возвращает финальные находки.
func TestAgent_ExecutesToolThenAnswers(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"),
		[]byte("package a\n\nfunc Foo() {}\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	final := `{"findings":[{"path":"a.go","start_line":3,"end_line":3,"symbol":"Foo","why":"target function"}]}`
	m := &scriptedModel{results: []ai.ChatResult{
		{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "read", Arguments: `{"path":"a.go"}`}}},
		{Content: final},
	}}

	findings, err := NewAgent(root, m).Run("find Foo")
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(findings))
	}
	f := findings[0]
	if f.Path != "a.go" || f.Symbol != "Foo" {
		t.Errorf("unexpected finding: %+v", f)
	}
	if !strings.Contains(f.Snippet, "func Foo() {}") {
		t.Errorf("finding snippet must be read from the file, got: %q", f.Snippet)
	}

	// В историю второго вызова должен попасть результат инструмента.
	if len(m.history) == 0 {
		t.Fatal("model must receive the history")
	}
	last := m.history[len(m.history)-1]
	if last.Role != "tool" || last.ToolCallID != "c1" {
		t.Errorf("tool result must be appended to history, got: %+v", last)
	}
}

// TestAgent_DropsMissingFiles проверяет, что находки с несуществующими
// файлами отбрасываются: результат содержит только проверенные места.
func TestAgent_DropsMissingFiles(t *testing.T) {
	root := t.TempDir()
	final := `{"findings":[
		{"path":"missing.go","why":"does not exist"},
		{"path":"","why":"empty path"}
	]}`
	m := &scriptedModel{results: []ai.ChatResult{{Content: final}}}

	findings, err := NewAgent(root, m).Run("task")
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if len(findings) != 0 {
		t.Errorf("expected no findings for missing files, got %d: %+v", len(findings), findings)
	}
}

// TestParseFindings_SealsEndLine проверяет, что EndLine приводится в
// соответствие с фактическим окном snippet при усечении диапазона.
func TestParseFindings_SealsEndLine(t *testing.T) {
	root := t.TempDir()
	// Файл длиннее maxSnippetLines, чтобы сработало усечение.
	var b strings.Builder
	for i := 0; i < maxSnippetLines+50; i++ {
		b.WriteString("line\n")
	}
	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	findings, err := parseFindings(root, `{"findings":[{"path":"big.txt","start_line":1,"end_line":100000,"why":"w"}]}`)
	if err != nil {
		t.Fatalf("parseFindings error: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(findings))
	}
	if findings[0].EndLine != maxSnippetLines {
		t.Errorf("EndLine = %d, want %d (snippet window)", findings[0].EndLine, maxSnippetLines)
	}
}

// TestParseFindings_ExcludesSecrets проверяет, что находка по секретному
// файлу (.env) отбрасывается: содержимое секретов не попадает в результат.
func TestParseFindings_ExcludesSecrets(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	findings, err := parseFindings(root, `{"findings":[{"path":".env","why":"leak"}]}`)
	if err != nil {
		t.Fatalf("parseFindings error: %v", err)
	}
	if len(findings) != 0 {
		t.Errorf("findings must not include secrets, got: %+v", findings)
	}
}

// TestAgent_StopsAtToolCallLimit проверяет, что лимит считается по суммарному
// числу вызовов инструментов, а не по числу обращений к модели: при трёх
// вызовах за итерацию Run завершается ошибкой раньше maxToolCalls итераций.
func TestAgent_StopsAtToolCallLimit(t *testing.T) {
	root := t.TempDir()
	m := &alwaysToolsModel{perCall: 3}

	if _, err := NewAgent(root, m).Run("task"); err == nil {
		t.Fatal("Run must fail when the tool call limit is exceeded")
	}
	// Первая итерация, на которой лимит будет превышен, — floor(maxToolCalls/3)+1.
	if want := maxToolCalls/3 + 1; m.calls != want {
		t.Errorf("expected %d model calls, got %d", want, m.calls)
	}
}

// alwaysToolsModel всегда запрашивает perCall вызовов инструмента с
// уникальными идентификаторами.
type alwaysToolsModel struct {
	calls   int
	perCall int
}

func (m *alwaysToolsModel) ChatTools(_ []ai.HistoryEntry, _ []ai.ToolSpec, _ float64) (ai.ChatResult, error) {
	m.calls++
	tcs := make([]ai.ToolCall, m.perCall)
	for i := range tcs {
		tcs[i] = ai.ToolCall{
			ID:        fmt.Sprintf("c%d", i),
			Name:      "glob",
			Arguments: `{"pattern":"*.go"}`,
		}
	}
	return ai.ChatResult{ToolCalls: tcs}, nil
}

// TestParseFindings_EnrichesSnippet проверяет, что snippet берётся из файла
// по диапазону строк, а не из ответа модели.
func TestParseFindings_EnrichesSnippet(t *testing.T) {
	root := t.TempDir()
	content := "line1\nline2\nline3\nline4\n"
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	findings, err := parseFindings(root, `{"findings":[{"path":"f.txt","start_line":2,"end_line":3,"why":"w"}]}`)
	if err != nil {
		t.Fatalf("parseFindings error: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(findings))
	}
	if findings[0].Snippet != "line2\nline3" {
		t.Errorf("snippet = %q, want %q", findings[0].Snippet, "line2\nline3")
	}
}

// TestParseFindings_StartOnly проверяет, что при указанном только start_line
// фрагмент содержит одну строку, а не пустоту.
func TestParseFindings_StartOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	findings, err := parseFindings(root, `{"findings":[{"path":"f.txt","start_line":2,"why":"w"}]}`)
	if err != nil {
		t.Fatalf("parseFindings error: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(findings))
	}
	if findings[0].Snippet != "line2" {
		t.Errorf("snippet = %q, want %q", findings[0].Snippet, "line2")
	}
	if findings[0].EndLine != 2 {
		t.Errorf("EndLine = %d, want 2", findings[0].EndLine)
	}
}

// TestParseFindings_InvalidJSON проверяет ошибку на невалидном ответе модели.
func TestParseFindings_InvalidJSON(t *testing.T) {
	if _, err := parseFindings(t.TempDir(), "not json"); err == nil {
		t.Fatal("parseFindings must fail on invalid JSON")
	}
}

// TestParseFindings_MarkdownBlock проверяет, что JSON внутри markdown-блока
// разбирается без ошибок.
func TestParseFindings_MarkdownBlock(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	content := "```json\n{\"findings\":[{\"path\":\"f.txt\",\"why\":\"w\"}]}\n```"
	findings, err := parseFindings(root, content)
	if err != nil {
		t.Fatalf("parseFindings error: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(findings))
	}
}

// TestRenderJSON проверяет сериализацию находок.
func TestRenderJSON(t *testing.T) {
	out, err := RenderJSON([]Finding{{Path: "a.go", StartLine: 1, EndLine: 2, Why: "w", Snippet: "x"}})
	if err != nil {
		t.Fatalf("RenderJSON error: %v", err)
	}
	var parsed struct {
		Findings []Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("output must be valid JSON: %v", err)
	}
	if len(parsed.Findings) != 1 || parsed.Findings[0].Path != "a.go" {
		t.Errorf("unexpected JSON output: %s", out)
	}
}

// TestRenderMarkdown проверяет человекочитаемый вывод.
func TestRenderMarkdown(t *testing.T) {
	out := RenderMarkdown([]Finding{{Path: "a.go", StartLine: 3, EndLine: 5, Symbol: "Foo", Why: "w", Snippet: "code"}})
	if !strings.Contains(out, "Foo") || !strings.Contains(out, "a.go:3-5") || !strings.Contains(out, "code") {
		t.Errorf("markdown output missing fields: %q", out)
	}
}
