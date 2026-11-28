package ai

import (
	"strings"
	"testing"
)

// TestBuildReviewPrompt_ContainsText проверяет, что промпт содержит
// переданный текст для ревью.
func TestBuildReviewPrompt_ContainsText(t *testing.T) {
	text := "package foo\n\nfunc Foo() {}"
	prompt := buildReviewPrompt(text)

	// Промпт должен содержать инструкцию не выдумывать проблемы.
	if !strings.Contains(prompt, "НЕ выдумывай") {
		t.Errorf("prompt should instruct the LLM not to invent problems")
	}
	// Промпт должен содержать переданный код.
	if !strings.Contains(prompt, "package foo") {
		t.Errorf("prompt should contain the review text")
	}
}

// TestBuildReviewPrompt_IncompleteContext проверяет, что промпт запрещает
// считать отсутствие определения ошибкой компиляции.
func TestBuildReviewPrompt_IncompleteContext(t *testing.T) {
	prompt := buildReviewPrompt("diff --git a/foo.go b/foo.go")
	if !strings.Contains(prompt, "НЕ значит, что он не определён") {
		t.Errorf("prompt should forbid undefined conclusions from missing code")
	}
}

// TestBuildReviewPrompt_NeuroslopCategory проверяет, что промпт содержит
// четвёртую категорию — поиск признаков нейрослопа.
func TestBuildReviewPrompt_NeuroslopCategory(t *testing.T) {
	prompt := buildReviewPrompt("diff --git a/foo.go b/foo.go")

	if !strings.Contains(prompt, "Признаки нейрослопа") {
		t.Errorf("prompt should contain the neuroslop category")
	}
	if !strings.Contains(prompt, "два разных подхода для одних и тех же действий") {
		t.Errorf("prompt should describe duplicated approaches as neuroslop")
	}
}

// TestBuildReviewPrompt_EmptyText проверяет, что промпт корректен при
// пустом тексте (промпт собирается, но код отсутствует).
func TestBuildReviewPrompt_EmptyText(t *testing.T) {
	prompt := buildReviewPrompt("")

	if !strings.Contains(prompt, "Код для ревью") {
		t.Errorf("prompt should contain the code section header")
	}
	if strings.Count(prompt, "=== Код для ревью ===") != 1 {
		t.Errorf("prompt should contain exactly one code section")
	}
}

// TestRenderMarkdown_Bold проверяет, что маркеры **жирного** текста удаляются.
func TestRenderMarkdown_Bold(t *testing.T) {
	got := renderMarkdown("1. **Критические проблемы** — не обнаружено.")

	// Сырые маркеры ** должны исчезнуть.
	if strings.Contains(got, "**") {
		t.Errorf("renderMarkdown should strip ** markers, got: %q", got)
	}
	// Сам текст остаётся.
	if !strings.Contains(got, "Критические проблемы") {
		t.Errorf("renderMarkdown should keep the text, got: %q", got)
	}
}

// TestRenderMarkdown_NoBold проверяет, что без ** текст не меняется.
func TestRenderMarkdown_NoBold(t *testing.T) {
	got := renderMarkdown("просто текст без разметки")

	if got != "просто текст без разметки" {
		t.Errorf("renderMarkdown should keep plain text unchanged, got: %q", got)
	}
}

// TestRenderMarkdown_Unpaired проверяет, что незакрытая ** не ломает текст.
func TestRenderMarkdown_Unpaired(t *testing.T) {
	got := renderMarkdown("текст с **незакрытой парой")

	// Незакрытая пара должна остаться как есть.
	if !strings.Contains(got, "**") {
		t.Errorf("renderMarkdown should keep unpaired ** markers, got: %q", got)
	}
	if !strings.Contains(got, "незакрытой") {
		t.Errorf("renderMarkdown should keep the text, got: %q", got)
	}
}

// TestRenderMarkdown_InlineCode проверяет, что маркеры `инлайн-кода` удаляются.
func TestRenderMarkdown_InlineCode(t *testing.T) {
	got := renderMarkdown("Вызов `foo()` и `bar()` внутри.")

	// Маркеры бэктиков должны исчезнуть.
	if strings.Contains(got, "`") {
		t.Errorf("renderMarkdown should strip backticks, got: %q", got)
	}
	if !strings.Contains(got, "foo()") || !strings.Contains(got, "bar()") {
		t.Errorf("renderMarkdown should keep inline code text, got: %q", got)
	}
}

// TestParseVerdict проверяет разбор машиночитаемого вердикта из ответа модели.
func TestParseVerdict(t *testing.T) {
	tests := []struct {
		name   string
		review string
		want   Verdict
	}{
		{"ok", "Проблем нет.\nVERDICT: OK", VerdictOK},
		{"critical", "Найден баг.\nVERDICT: CRITICAL", VerdictCritical},
		{"lowercase", "вердикт\nverdict: critical", VerdictCritical},
		{"extra spaces", "VERDICT :  OK", VerdictOK},
		{"missing", "просто текст без вердикта", VerdictUnknown},
		{"last wins", "VERDICT: CRITICAL\n\nЛожное срабатывание.\nVERDICT: OK", VerdictOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseVerdict(tt.review); got != tt.want {
				t.Errorf("parseVerdict(%q) = %v, want %v", tt.review, got, tt.want)
			}
		})
	}
}
