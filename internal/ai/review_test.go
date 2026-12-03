package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"dev/internal/i18n"
)

// TestBuildReviewPrompt_Rules проверяет, что системный промпт содержит
// правила честного ревью и не содержит код.
func TestBuildReviewPrompt_Rules(t *testing.T) {
	prompt := buildReviewPrompt("")

	if !strings.Contains(prompt, "НЕ выдумывай") {
		t.Errorf("prompt should instruct the LLM not to invent problems")
	}
	if !strings.Contains(prompt, "НЕ значит, что он не определён") {
		t.Errorf("prompt should forbid undefined conclusions from missing code")
	}
	if !strings.Contains(prompt, "Признаки нейрослопа") {
		t.Errorf("prompt should contain the neuroslop category")
	}
	if !strings.Contains(prompt, "missing import") {
		t.Errorf("prompt should forbid compile-error conclusions from a diff")
	}
	if !strings.Contains(prompt, "два разных подхода для одних и тех же действий") {
		t.Errorf("prompt should describe duplicated approaches as neuroslop")
	}
}

// TestBuildReviewPrompt_ContainsCode проверяет, что код попадает
// в раздел кода системного промпта.
func TestBuildReviewPrompt_ContainsCode(t *testing.T) {
	const code = "package foo\n\nfunc Foo() {}"
	prompt := buildReviewPrompt(code)

	section := strings.Index(prompt, "=== Код для ревью ===")
	codeIdx := strings.Index(prompt, code)
	if section < 0 {
		t.Fatalf("prompt should contain the code section header")
	}
	if codeIdx < section {
		t.Errorf("code should follow the code section header")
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

// TestRunCodeReview_SendsCodeAndLanguage проверяет, что в запрос к LLM
// попадают текст кода и требование отвечать на выбранном языке.
func TestRunCodeReview_SendsCodeAndLanguage(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "no problems\nVERDICT: OK"}},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("LLM_ENDPOINT", srv.URL)
	t.Setenv("LLM_TOKEN", "test-token")
	t.Setenv("LLM_MODEL", "test-model")
	prev := i18n.Current()
	i18n.SetLang("ru")
	t.Cleanup(func() { i18n.SetLang(prev) })

	if _, err := RunCodeReview("package foo\n\nfunc Foo() {}", ""); err != nil {
		t.Fatalf("RunCodeReview() error: %v", err)
	}
	if !strings.Contains(body, "package foo") {
		t.Errorf("request should contain the code")
	}
	if !strings.Contains(body, "Ответь ТОЛЬКО на русском") {
		t.Errorf("request should contain the Russian answer instruction")
	}
	// Без инструкции пустое user-сообщение не отправляется.
	if strings.Contains(body, `"content":""`) {
		t.Errorf("request should not contain an empty message")
	}
}

// TestRunCodeReview_SendsInstruction проверяет, что непустая инструкция
// пользователя попадает в запрос.
func TestRunCodeReview_SendsInstruction(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "no problems\nVERDICT: OK"}},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("LLM_ENDPOINT", srv.URL)
	t.Setenv("LLM_TOKEN", "test-token")
	t.Setenv("LLM_MODEL", "test-model")

	if _, err := RunCodeReview("package foo\n", "Проверь уязвимости"); err != nil {
		t.Fatalf("RunCodeReview() error: %v", err)
	}
	if !strings.Contains(body, "Проверь уязвимости") {
		t.Errorf("request should contain the user instruction")
	}
}

// TestRunCodeReview_RequestsVerdictWithoutCode проверяет, что при ответе без
// вердикта второй запрос отправляет только ревью, без повторной отправки кода.
func TestRunCodeReview_RequestsVerdictWithoutCode(t *testing.T) {
	const codeMarker = "UNIQUE_CODE_MARKER"
	var calls int
	var secondBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		data, _ := io.ReadAll(r.Body)
		content := "Ревью без вердикта"
		if calls > 1 {
			secondBody = string(data)
			content = "VERDICT: OK"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": content}},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("LLM_ENDPOINT", srv.URL)
	t.Setenv("LLM_TOKEN", "test-token")
	t.Setenv("LLM_MODEL", "test-model")

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error: %v", err)
	}
	defer func() { _ = r.Close() }()

	oldStdout := os.Stdout
	t.Cleanup(func() { os.Stdout = oldStdout })
	os.Stdout = w
	verdict, err := RunCodeReview(codeMarker, "")
	os.Stdout = oldStdout
	if closeErr := w.Close(); closeErr != nil {
		t.Fatalf("close pipe: %v", closeErr)
	}
	out, readErr := io.ReadAll(r)
	if readErr != nil {
		t.Fatalf("read pipe: %v", readErr)
	}
	if err != nil {
		t.Fatalf("RunCodeReview() error: %v", err)
	}
	if verdict != VerdictOK {
		t.Errorf("verdict = %v, want OK", verdict)
	}
	if !strings.Contains(string(out), "Ревью без вердикта") {
		t.Errorf("review text should be printed, got: %q", string(out))
	}
	if !strings.Contains(string(out), "VERDICT: OK") {
		t.Errorf("verdict answer should be appended to the review, got: %q", string(out))
	}
	if calls != 2 {
		t.Fatalf("expected 2 requests, got %d", calls)
	}
	if strings.Contains(secondBody, codeMarker) {
		t.Errorf("second request should not contain the code")
	}
	if !strings.Contains(secondBody, "Ревью без вердикта") {
		t.Errorf("second request should contain the review text")
	}
}

// TestRequestVerdict проверяет разбор вердикта из ответа на повторный запрос.
func TestRequestVerdict(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "VERDICT: CRITICAL"}},
			},
		})
	}))
	defer srv.Close()

	cfg := &Config{Endpoint: srv.URL, Token: "test-token", Model: "test-model"}
	verdict, answer := requestVerdict(cfg, "Найден баг")
	if verdict != VerdictCritical {
		t.Errorf("requestVerdict() verdict = %v, want CRITICAL", verdict)
	}
	if !strings.Contains(answer, "VERDICT: CRITICAL") {
		t.Errorf("requestVerdict() answer = %q, want the model reply", answer)
	}
}

// TestRunCodeReview_RejectsTooShortAnswer проверяет, что короткий ответ модели
// (отписка) считается сбоем ревью и после ретраев возвращает ошибку.
func TestRunCodeReview_RejectsTooShortAnswer(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "OK"}},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("LLM_ENDPOINT", srv.URL)
	t.Setenv("LLM_TOKEN", "test-token")
	t.Setenv("LLM_MODEL", "test-model")

	if _, err := RunCodeReview("код", ""); err == nil {
		t.Fatal("RunCodeReview() must fail on a too short answer")
	}
	if calls != 3 {
		t.Errorf("expected 3 attempts, got %d", calls)
	}
}

// TestChat_SendsLargeBodyViaStdin проверяет, что тело запроса крупнее
// MAX_ARG_STRLEN передаётся в curl без потерь. При передаче тела аргументом
// командной строки такой запрос падал с "argument list too long".
func TestChat_SendsLargeBodyViaStdin(t *testing.T) {
	const size = 140 * 1024
	const tail = "TAIL_MARKER"
	large := strings.Repeat("a", size) + tail

	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "OK"}},
			},
		})
	}))
	defer srv.Close()

	cfg := &Config{Endpoint: srv.URL, Token: "test-token", Model: "test-model"}
	if _, err := NewClient(cfg).Chat([]HistoryEntry{{Role: "user", Content: large}}, 0); err != nil {
		t.Fatalf("Chat() error: %v", err)
	}
	var req chatRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("request body must be valid JSON: %v", err)
	}
	if len(req.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(req.Messages))
	}
	if req.Messages[0].Content != large {
		t.Errorf("message content was not delivered intact: got %d characters, want %d",
			len(req.Messages[0].Content), len(large))
	}
}

// TestChat_AcceptsShortAnswer проверяет, что общий Chat не навязывает
// минимальную длину: порог применяется только в ревью.
func TestChat_AcceptsShortAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "OK"}},
			},
		})
	}))
	defer srv.Close()

	cfg := &Config{Endpoint: srv.URL, Token: "test-token", Model: "test-model"}
	got, err := NewClient(cfg).Chat([]HistoryEntry{{Role: "user", Content: "ping"}}, 0)
	if err != nil {
		t.Fatalf("Chat() error: %v", err)
	}
	if got != "OK" {
		t.Errorf("Chat() = %q, want %q", got, "OK")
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
