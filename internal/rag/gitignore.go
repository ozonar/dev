package rag

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

// gitignorePattern — одно правило .gitignore.
type gitignorePattern struct {
	pattern  string   // паттерн без ведущего и замыкающего слэша
	segments []string // сегменты паттерна (только для anchored-правил)
	anchored bool     // правило привязано к каталогу .gitignore (содержит слэш)
	dirOnly  bool     // правило оканчивается на слэш — только каталоги
	negate   bool     // правило с '!' возвращает путь из игнорирования
}

// gitignore — разобранные правила одного файла .gitignore.
type gitignore struct {
	patterns []gitignorePattern
}

// parseGitignore разбирает содержимое .gitignore. Пустые строки и комментарии
// пропускаются.
func parseGitignore(content string) *gitignore {
	g := &gitignore{}
	for _, line := range strings.Split(content, "\n") {
		if p, ok := parseGitignoreLine(line); ok {
			g.patterns = append(g.patterns, p)
		}
	}
	return g
}

// parseGitignoreLine разбирает одну строку .gitignore. ok=false означает, что
// строка не задаёт правило.
func parseGitignoreLine(line string) (gitignorePattern, bool) {
	// Хвостовой пробел не значим, \r остаётся от переводов строк Windows.
	s := strings.TrimRight(line, " \r")
	if s == "" || strings.HasPrefix(s, "#") {
		return gitignorePattern{}, false
	}
	p := gitignorePattern{}
	if strings.HasPrefix(s, "!") {
		p.negate = true
		s = s[1:]
	}
	if strings.HasSuffix(s, "/") {
		p.dirOnly = true
		s = strings.TrimSuffix(s, "/")
	}
	if strings.HasPrefix(s, "/") {
		p.anchored = true
		s = strings.TrimPrefix(s, "/")
	}
	if s == "" {
		return gitignorePattern{}, false
	}
	if strings.Contains(s, "/") {
		p.anchored = true
	}
	p.pattern = s
	if p.anchored {
		p.segments = strings.Split(s, "/")
	}
	return p, true
}

// match сообщает, задано ли для относительного пути правило и, если да,
// игнорируется ли он. isDir указывает, что путь — каталог (нужно для правил
// вида name/). Правила применяются по порядку: последнее совпавшее определяет
// результат, поэтому правило с '!' может вернуть путь из игнорирования.
func (g *gitignore) match(rel string, isDir bool) (matched, ignored bool) {
	if g == nil {
		return false, false
	}
	rel = strings.Trim(rel, "/")
	if rel == "" {
		return false, false
	}
	parts := strings.Split(rel, "/")
	for _, p := range g.patterns {
		if p.matches(parts, isDir) {
			matched = true
			ignored = !p.negate
		}
	}
	return matched, ignored
}

// matches проверяет совпадение правила с разобранным путём. Все компоненты
// пути, кроме последнего, — каталоги; последний является каталогом только при
// isDir (это нужно, чтобы правило вида name/ игнорировало и содержимое каталога).
func (p gitignorePattern) matches(parts []string, isDir bool) bool {
	if p.anchored {
		// Правило привязано к каталогу .gitignore: путь игнорируется, если
		// совпадает с правилом сам или его каталог-предок.
		for i := 1; i <= len(parts); i++ {
			if p.dirOnly && i == len(parts) && !isDir {
				continue
			}
			if matchSegments(p.segments, parts[:i]) {
				return true
			}
		}
		return false
	}
	// Правило без слэша совпадает с любым компонентом пути.
	for i, part := range parts {
		if p.dirOnly && i == len(parts)-1 && !isDir {
			continue
		}
		if matchPattern(p.pattern, part) {
			return true
		}
	}
	return false
}

// matchSegments сравнивает сегменты паттерна с сегментами пути. Сегмент "**"
// совпадает с любым числом сегментов, включая ноль.
func matchSegments(pattern, path []string) bool {
	if len(pattern) == 0 {
		return len(path) == 0
	}
	if pattern[0] == "**" {
		if matchSegments(pattern[1:], path) {
			return true
		}
		return len(path) > 0 && matchSegments(pattern, path[1:])
	}
	if len(path) == 0 {
		return false
	}
	if !matchPattern(pattern[0], path[0]) {
		return false
	}
	return matchSegments(pattern[1:], path[1:])
}

// matchPattern сравнивает имя с glob-паттерном .gitignore. Некорректный
// паттерн не совпадает ни с чем.
func matchPattern(pattern, name string) bool {
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}

// gitignoreScope — правила одного .gitignore вместе с каталогом, в котором он
// лежит (путь относительно корня проекта; "" — корень).
type gitignoreScope struct {
	dir   string
	rules *gitignore
}

// gitignoreStack — действующие при обходе правила: стек .gitignore от корня к
// текущему каталогу. Правила вложенных файлов переопределяют внешние.
type gitignoreStack struct {
	scopes []gitignoreScope
}

// push добавляет правила каталога при входе в него.
func (s *gitignoreStack) push(sc gitignoreScope) {
	s.scopes = append(s.scopes, sc)
}

// pop удаляет правила каталога при выходе из него.
func (s *gitignoreStack) pop() {
	s.scopes = s.scopes[:len(s.scopes)-1]
}

// match сообщает, игнорируется ли путь действующими правилами.
func (s *gitignoreStack) match(rel string, isDir bool) bool {
	ignored := false
	for _, sc := range s.scopes {
		sub, ok := scopeRelative(sc.dir, rel)
		if !ok {
			continue
		}
		if matched, val := sc.rules.match(sub, isDir); matched {
			ignored = val
		}
	}
	return ignored
}

// loadGitignoreScope читает .gitignore каталога dir и возвращает правила вместе
// с путём каталога относительно корня. Отсутствие файла — не ошибка.
func loadGitignoreScope(root, dir string) gitignoreScope {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		rel = ""
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		rel = ""
	}
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return gitignoreScope{dir: rel, rules: &gitignore{}}
	}
	return gitignoreScope{dir: rel, rules: parseGitignore(string(data))}
}

// scopeRelative возвращает путь относительно каталога правил. ok=false, если
// путь не лежит внутри этого каталога или совпадает с ним (собственный
// .gitignore каталога не применяется к самому каталогу).
func scopeRelative(baseDir, rel string) (string, bool) {
	if baseDir == "" {
		return rel, true
	}
	prefix := baseDir + "/"
	if strings.HasPrefix(rel, prefix) {
		return rel[len(prefix):], true
	}
	return "", false
}
