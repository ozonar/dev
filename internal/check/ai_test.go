package check

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dev/internal/ai"
	"dev/internal/detector"
)

// TestReadScopeFiles_SkipsLargeFiles проверяет, что файлы, размер которых
// превышает общий лимит MaxReviewFileSize, исключаются из ревью целиком,
// а допустимые файлы попадают в текст.
func TestReadScopeFiles_SkipsLargeFiles(t *testing.T) {
	tmp := t.TempDir()

	small := filepath.Join(tmp, "small.go")
	if err := os.WriteFile(small, []byte("package small\n"), 0o644); err != nil {
		t.Fatalf("write small: %v", err)
	}

	large := filepath.Join(tmp, "large.go")
	big := make([]byte, ai.MaxReviewFileSize+1)
	for i := range big {
		big[i] = 'a'
	}
	if err := os.WriteFile(large, big, 0o644); err != nil {
		t.Fatalf("write large: %v", err)
	}

	text := readScopeFiles([]string{small, large})

	if !strings.Contains(text, "small.go") || !strings.Contains(text, "package small") {
		t.Errorf("small file should be included in review text, got: %q", text)
	}
	if strings.Contains(text, "large.go") {
		t.Errorf("large file should be excluded from review text")
	}
}

// TestReadScopeFiles_BoundarySize проверяет, что файл размером ровно
// MaxReviewFileSize включается в ревью (лимит — строгое превышение).
func TestReadScopeFiles_BoundarySize(t *testing.T) {
	tmp := t.TempDir()

	exact := filepath.Join(tmp, "exact.go")
	data := make([]byte, ai.MaxReviewFileSize)
	for i := range data {
		data[i] = 'b'
	}
	if err := os.WriteFile(exact, data, 0o644); err != nil {
		t.Fatalf("write exact: %v", err)
	}

	text := readScopeFiles([]string{exact})
	if !strings.Contains(text, "exact.go") {
		t.Errorf("file of exact limit size should be included in review text")
	}
}

// TestReadScopeFiles_MissingFile проверяет, что несуществующий файл
// молча пропускается.
func TestReadScopeFiles_MissingFile(t *testing.T) {
	text := readScopeFiles([]string{filepath.Join(t.TempDir(), "missing.go")})
	if text != "" {
		t.Errorf("missing file should be skipped, got: %q", text)
	}
}

// TestReadScopeFiles_SkipsBinary проверяет, что бинарный файл (содержащий
// NUL-байт) исключается из текста ревью, а текстовый файл рядом остаётся.
func TestReadScopeFiles_SkipsBinary(t *testing.T) {
	tmp := t.TempDir()

	textFile := filepath.Join(tmp, "main.go")
	if err := os.WriteFile(textFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write text file: %v", err)
	}

	// Сигнатура PNG содержит NUL-байты — это признак бинарного файла.
	binaryFile := filepath.Join(tmp, "icon.png")
	if err := os.WriteFile(binaryFile, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00}, 0o644); err != nil {
		t.Fatalf("write binary file: %v", err)
	}

	text := readScopeFiles([]string{textFile, binaryFile})

	if !strings.Contains(text, "main.go") {
		t.Errorf("text file should be included in review text, got: %q", text)
	}
	if strings.Contains(text, "icon.png") {
		t.Errorf("binary file should be skipped from review text, got: %q", text)
	}
}

// TestRunAI_Verdicts проверяет, что вердикт модели превращается в результат
// ревью: OK — успех, CRITICAL и отсутствие вердикта — ошибки, на которых
// основан ненулевой код возврата в CI.
func TestRunAI_Verdicts(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    error
	}{
		{"ok", "Проблем нет.\nVERDICT: OK", nil},
		{"critical", "Найден баг.\nVERDICT: CRITICAL", ErrCriticalFindings},
		{"unknown", "Ответ без вердикта", ErrVerdictUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := tt.content
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []any{
						map[string]any{"message": map[string]any{"content": content}},
					},
				})
			}))
			defer srv.Close()

			t.Setenv("LLM_ENDPOINT", srv.URL)
			t.Setenv("LLM_TOKEN", "test-token")
			t.Setenv("LLM_MODEL", "test-model")

			scope := Scope{Name: "test", Changes: "package a\n", kind: scopeChanged}
			err := RunAI(&detector.ProjectInfo{Language: "go", Framework: "go"}, Options{Scope: &scope}, "")
			if !errors.Is(err, tt.want) {
				t.Errorf("RunAI() error = %v, want %v", err, tt.want)
			}
		})
	}
}

// TestReviewBudget проверяет нормализацию бюджета AI-ревью: незаданный
// бюджет заменяется значением по умолчанию, а заданный используется как есть.
func TestReviewBudget(t *testing.T) {
	tests := []struct {
		name   string
		budget int
		want   int
	}{
		{"unset", 0, ai.MaxReviewTotalChars},
		{"negative falls back to default", -100, ai.MaxReviewTotalChars},
		{"custom", 12345, 12345},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reviewBudget(tt.budget); got != tt.want {
				t.Errorf("reviewBudget(%d) = %d, want %d", tt.budget, got, tt.want)
			}
		})
	}
}

// TestRunAI_CustomBudget проверяет, что заданный бюджет символов ограничивает
// текст кода, отправляемый на ревью: в запрос к LLM попадает только его начало.
func TestRunAI_CustomBudget(t *testing.T) {
	const prefix = "CODE-"
	const budget = 64
	changes := prefix + strings.Repeat("x", 4096)
	want := prefix + strings.Repeat("x", budget-len(prefix))

	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil && len(req.Messages) > 0 {
			sent = req.Messages[0].Content
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "Looks fine.\nVERDICT: OK"}},
			},
		})
	}))
	defer srv.Close()

	t.Setenv("LLM_ENDPOINT", srv.URL)
	t.Setenv("LLM_TOKEN", "test-token")
	t.Setenv("LLM_MODEL", "test-model")

	scope := Scope{Name: "test", Changes: changes, kind: scopeChanged}
	err := RunAI(&detector.ProjectInfo{Language: "go", Framework: "go"}, Options{Scope: &scope, Budget: budget}, "")
	if err != nil {
		t.Fatalf("RunAI() error = %v, want nil", err)
	}
	if !strings.HasSuffix(sent, want) {
		t.Errorf("code text in request was not truncated to the budget")
	}
	if strings.Contains(sent, strings.Repeat("x", budget-len(prefix)+1)) {
		t.Errorf("code text in request exceeds the budget")
	}
}
