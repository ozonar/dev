package runner

import (
	"strings"
	"testing"

	"dev/internal/detector"
)

// TestVersionFor проверяет выбор версии раннера: версия берётся из проекта
// только при совпадении языка, иначе возвращается пустая строка.
func TestVersionFor(t *testing.T) {
	goProject := &detector.ProjectInfo{Language: "go", LanguageVersion: "1.22"}
	phpProject := &detector.ProjectInfo{Language: "php", LanguageVersion: "8.2"}

	cases := []struct {
		name     string
		info     *detector.ProjectInfo
		language string
		want     string
	}{
		{"совпадающий язык", goProject, "go", "1.22"},
		{"другой язык", goProject, "php", ""},
		{"php-проект", phpProject, "php", "8.2"},
		{"нет информации", nil, "go", ""},
		{"пустая версия", &detector.ProjectInfo{Language: "go"}, "go", ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := versionFor(c.info, c.language); got != c.want {
				t.Fatalf("versionFor(%+v, %q) = %q, want %q", c.info, c.language, got, c.want)
			}
		})
	}
}

// TestRunUnsupportedLanguage проверяет, что запуск раннера для неподдерживаемого
// языка завершается ошибкой до старта процесса.
func TestRunUnsupportedLanguage(t *testing.T) {
	err := Run("cobol", nil)
	if err == nil {
		t.Fatal("Run для неподдерживаемого языка должен вернуть ошибку")
	}
	if !strings.Contains(err.Error(), "unsupported runtime language") {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}
