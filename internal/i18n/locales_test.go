package i18n

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// localeEntry — пара «ключ словаря → перевод» в порядке следования в файле.
type localeEntry struct {
	key   string
	value string
}

// parseCatalog разбирает словарь локали, сохраняя порядок ключей и выявляя
// повторяющиеся ключи: encoding/json при разборе в map молча оставляет
// последнее значение, поэтому дубликаты ищем по потоку токенов.
func parseCatalog(data []byte) ([]localeEntry, []string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, nil, fmt.Errorf("ожидался JSON-объект словаря")
	}
	var entries []localeEntry
	seen := make(map[string]bool)
	var dups []string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, nil, fmt.Errorf("ключ словаря должен быть строкой")
		}
		var value string
		if err := dec.Decode(&value); err != nil {
			return nil, nil, fmt.Errorf("перевод ключа %q должен быть строкой: %w", key, err)
		}
		if seen[key] {
			dups = append(dups, key)
		}
		seen[key] = true
		entries = append(entries, localeEntry{key: key, value: value})
	}
	return entries, dups, nil
}

// isSectionHeader сообщает, является ли ключ заголовком-разделителем словаря.
// Такие ключи оформляются как "=== <текст> ===" и по замыслу имеют пустое
// значение: они разделяют переводы по исходным модулям и не являются
// сообщениями приложения.
func isSectionHeader(key string) bool {
	return strings.HasPrefix(key, "===") && strings.HasSuffix(key, "===")
}

// TestLocalesComplete проверяет целостность встроенных словарей: у каждого
// ключа-сообщения есть непустой перевод, а повторяющиеся ключи отсутствуют.
// Проверка идёт по тем же данным (localeFS), что использует приложение, —
// это единый источник истины.
func TestLocalesComplete(t *testing.T) {
	entries, err := localeFS.ReadDir("locales")
	if err != nil {
		t.Fatalf("не удалось прочитать каталог локалей: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("не найдено ни одного файла локали")
	}
	for _, e := range entries {
		name := e.Name()
		data, err := localeFS.ReadFile("locales/" + name)
		if err != nil {
			t.Errorf("%s: не удалось прочитать файл: %v", name, err)
			continue
		}
		items, dups, err := parseCatalog(data)
		if err != nil {
			t.Errorf("%s: некорректный словарь: %v", name, err)
			continue
		}
		for _, dup := range dups {
			t.Errorf("%s: ключ %q объявлен повторно", name, dup)
		}
		for _, item := range items {
			if isSectionHeader(item.key) {
				continue
			}
			if strings.TrimSpace(item.value) == "" {
				t.Errorf("%s: у ключа %q нет перевода", name, item.key)
			}
		}
	}
}

// TestParseCatalog проверяет, что разбор словаря действительно выявляет
// повторяющиеся ключи и отвергает некорректные структуры, — иначе проверка
// целостности могла бы молча пропускать проблемы.
func TestParseCatalog(t *testing.T) {
	t.Run("дубликаты", func(t *testing.T) {
		_, dups, err := parseCatalog([]byte(`{"a":"1","a":"2","b":"3"}`))
		if err != nil {
			t.Fatalf("неожиданная ошибка: %v", err)
		}
		if len(dups) != 1 || dups[0] != "a" {
			t.Fatalf("dups = %v, ожидался [a]", dups)
		}
	})
	t.Run("не объект", func(t *testing.T) {
		if _, _, err := parseCatalog([]byte(`["a"]`)); err == nil {
			t.Fatal("ожидалась ошибка для не-объекта")
		}
	})
	t.Run("не строковое значение", func(t *testing.T) {
		if _, _, err := parseCatalog([]byte(`{"a":1}`)); err == nil {
			t.Fatal("ожидалась ошибка для не-строкового значения")
		}
	})
}

// TestIsSectionHeader проверяет распознавание заголовков-разделителей.
func TestIsSectionHeader(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"=== internal/recipe ===", true},
		{"=== Плюральные формы ===", true},
		{"=== %s ===", true},
		{"recipe name is empty", false},
		{"=== не закрыт", false},
	}
	for _, c := range cases {
		if got := isSectionHeader(c.key); got != c.want {
			t.Errorf("isSectionHeader(%q) = %v, want %v", c.key, got, c.want)
		}
	}
}
