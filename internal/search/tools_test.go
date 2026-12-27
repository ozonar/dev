package search

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupProject создаёт временный проект с набором файлов и возвращает
// корень и готовый инструмент поиска.
func setupProject(t *testing.T) (string, *tools) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"main.go":              "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n",
		"internal/ai/ai.go":    "package ai\n\n// LoadConfig loads the config.\nfunc LoadConfig() string {\n\treturn \"cfg\"\n}\n",
		"internal/ai/dump.bin": "binary\x00data",
		"README.md":            "# Project\n\nSome documentation.\n",
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	return root, &tools{root: root}
}

// TestGlob_DoubleStar проверяет, что "**" соответствует любой вложенности.
func TestGlob_DoubleStar(t *testing.T) {
	root, ts := setupProject(t)
	rel, _ := filepath.Rel(root, filepath.Join(root, "internal", "ai", "ai.go"))

	out, err := ts.glob(json.RawMessage(`{"pattern":"**/*.go"}`))
	if err != nil {
		t.Fatalf("glob error: %v", err)
	}
	if !strings.Contains(out, "main.go") {
		t.Errorf("glob must match root file, got: %q", out)
	}
	if !strings.Contains(out, rel) {
		t.Errorf("glob must match nested file %q, got: %q", rel, out)
	}
	if strings.Contains(out, "README.md") {
		t.Errorf("glob must not match README.md, got: %q", out)
	}
}

// TestGlob_NameOnly проверяет, что паттерн без "/" сопоставляется с именем
// файла в любом каталоге.
func TestGlob_NameOnly(t *testing.T) {
	_, ts := setupProject(t)
	out, err := ts.glob(json.RawMessage(`{"pattern":"ai.go"}`))
	if err != nil {
		t.Fatalf("glob error: %v", err)
	}
	if !strings.Contains(out, "internal/ai/ai.go") {
		t.Errorf("glob by name must find nested file, got: %q", out)
	}
}

// TestGlob_NoMatch проверяет сообщение при отсутствии совпадений.
func TestGlob_NoMatch(t *testing.T) {
	_, ts := setupProject(t)
	out, err := ts.glob(json.RawMessage(`{"pattern":"**/*.rs"}`))
	if err != nil {
		t.Fatalf("glob error: %v", err)
	}
	if !strings.Contains(out, "No files match") {
		t.Errorf("expected no-match message, got: %q", out)
	}
}

// TestGrep_FindsMatches проверяет поиск совпадений с указанием файла и строки.
func TestGrep_FindsMatches(t *testing.T) {
	_, ts := setupProject(t)
	out, err := ts.grep(json.RawMessage(`{"pattern":"func LoadConfig"}`))
	if err != nil {
		t.Fatalf("grep error: %v", err)
	}
	if !strings.Contains(out, "internal/ai/ai.go:4:") {
		t.Errorf("grep must report file:line, got: %q", out)
	}
}

// TestGrep_GlobFilter проверяет ограничение поиска по glob.
func TestGrep_GlobFilter(t *testing.T) {
	_, ts := setupProject(t)
	out, err := ts.grep(json.RawMessage(`{"pattern":"package","glob":"**/*.go"}`))
	if err != nil {
		t.Fatalf("grep error: %v", err)
	}
	if strings.Contains(out, "README.md") {
		t.Errorf("grep must respect the glob filter, got: %q", out)
	}
	if !strings.Contains(out, "main.go") {
		t.Errorf("grep must include matching .go files, got: %q", out)
	}
}

// TestGrep_SkipsBinary проверяет, что бинарные файлы (с NUL-байтом)
// не участвуют в поиске.
func TestGrep_SkipsBinary(t *testing.T) {
	_, ts := setupProject(t)
	out, err := ts.grep(json.RawMessage(`{"pattern":"data"}`))
	if err != nil {
		t.Fatalf("grep error: %v", err)
	}
	if strings.Contains(out, "dump.bin") {
		t.Errorf("grep must skip binary files, got: %q", out)
	}
}

// TestGrep_InvalidPattern проверяет ошибку на некорректном регулярном выражении.
func TestGrep_InvalidPattern(t *testing.T) {
	_, ts := setupProject(t)
	if _, err := ts.grep(json.RawMessage(`{"pattern":"("}`)); err == nil {
		t.Fatal("grep must fail on an invalid regexp")
	}
}

// TestRead_Range проверяет чтение диапазона строк с нумерацией.
func TestRead_Range(t *testing.T) {
	_, ts := setupProject(t)
	out, err := ts.read(json.RawMessage(`{"path":"internal/ai/ai.go","start":3,"end":5}`))
	if err != nil {
		t.Fatalf("read error: %v", err)
	}
	if !strings.HasPrefix(out, "3 | ") {
		t.Errorf("read must number lines starting from start, got: %q", out)
	}
	if !strings.Contains(out, "LoadConfig") {
		t.Errorf("read must include the requested range, got: %q", out)
	}
}

// TestGlob_ExcludesSecrets проверяет, что glob не показывает секретные и
// служебные файлы (.env*, каталоги из SkipDirs).
func TestGlob_ExcludesSecrets(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{".env", "vendor/lib.go", "app.go"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte("x\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	out, err := (&tools{root: root}).glob(json.RawMessage(`{"pattern":"**/*"}`))
	if err != nil {
		t.Fatalf("glob error: %v", err)
	}
	if strings.Contains(out, ".env") {
		t.Errorf("glob must not list .env, got: %q", out)
	}
	if strings.Contains(out, "vendor/") {
		t.Errorf("glob must not list vendor files, got: %q", out)
	}
	if !strings.Contains(out, "app.go") {
		t.Errorf("glob must list regular files, got: %q", out)
	}
}

// TestRead_ExcludesSecrets проверяет, что служебные и секретные файлы
// (.env*, каталоги из SkipDirs) недоступны для чтения и поиска.
func TestRead_ExcludesSecrets(t *testing.T) {
	root := t.TempDir()
	secrets := map[string]string{
		".env":          "TOKEN=secret",
		".env.local":    "TOKEN=secret",
		".git/config":   "[core]",
		"vendor/lib.go": "package lib",
	}
	for rel, content := range secrets {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	ts := &tools{root: root}
	for rel := range secrets {
		if _, err := ts.read(json.RawMessage(`{"path":"` + rel + `"}`)); err == nil {
			t.Errorf("read must reject excluded path %q", rel)
		}
	}
	if _, ok := readTextFile(root, ".env"); ok {
		t.Error("readTextFile must skip .env")
	}
}

// TestIsExcludedPath проверяет, что исключаются только файлы окружения и
// служебные каталоги, а похожие имена (.envrc) остаются доступны.
func TestIsExcludedPath(t *testing.T) {
	tests := []struct {
		rel  string
		want bool
	}{
		{".env", true},
		{".env.local", true},
		{"config/.env.prod", true},
		{".envrc", false},
		{"vendor/lib.go", true},
		{".git/config", true},
		{"internal/app.go", false},
	}
	for _, tt := range tests {
		if got := isExcludedPath(tt.rel); got != tt.want {
			t.Errorf("isExcludedPath(%q) = %v, want %v", tt.rel, got, tt.want)
		}
	}
}

// TestRead_OutsideRoot проверяет запрет на чтение вне корня проекта.
func TestRead_OutsideRoot(t *testing.T) {
	_, ts := setupProject(t)
	if _, err := ts.read(json.RawMessage(`{"path":"../../etc/passwd"}`)); err == nil {
		t.Fatal("read must reject paths outside the project root")
	}
}

// TestRead_MissingFile проверяет ошибку на несуществующем файле.
func TestRead_MissingFile(t *testing.T) {
	_, ts := setupProject(t)
	if _, err := ts.read(json.RawMessage(`{"path":"nope.go"}`)); err == nil {
		t.Fatal("read must fail on a missing file")
	}
}

// TestRun_UnknownTool проверяет ошибку на неизвестном инструменте.
func TestRun_UnknownTool(t *testing.T) {
	_, ts := setupProject(t)
	if _, err := ts.Run("nope", json.RawMessage(`{}`)); err == nil {
		t.Fatal("Run must fail on an unknown tool")
	}
}

// TestMatchGlob проверяет сопоставление паттернов без обращения к файлам.
func TestMatchGlob(t *testing.T) {
	tests := []struct {
		pattern string
		rel     string
		want    bool
	}{
		{"**/*.go", "a/b/c.go", true},
		{"**/*.go", "c.go", true},
		{"internal/**/x.go", "internal/a/b/x.go", true},
		{"internal/**/x.go", "internal/x.go", true},
		{"internal/*/x.go", "internal/a/x.go", true},
		{"internal/*/x.go", "internal/a/b/x.go", false},
		{"*.go", "a/b/c.go", true}, // паттерн без "/" — по имени файла
		{"*.go", "a/b/c.md", false},
		{"a.go", "dir/a.go", true},
	}
	for _, tt := range tests {
		if got := matchGlob(tt.pattern, tt.rel); got != tt.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", tt.pattern, tt.rel, got, tt.want)
		}
	}
}

// TestResolveInsideRoot проверяет защиту от выхода за пределы корня.
func TestResolveInsideRoot(t *testing.T) {
	root := t.TempDir()
	if _, ok := resolveInsideRoot(root, "a/b.go"); !ok {
		t.Error("relative path inside root must be accepted")
	}
	if _, ok := resolveInsideRoot(root, "../x"); ok {
		t.Error("path with .. must be rejected")
	}
	if _, ok := resolveInsideRoot(root, "/etc/passwd"); ok {
		t.Error("absolute path must be rejected")
	}
	if _, ok := resolveInsideRoot(root, ""); ok {
		t.Error("empty path must be rejected")
	}
}
