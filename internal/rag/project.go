package rag

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"dev/internal/common"
)

// maxFileSize — максимальный размер файла для индексации проекта. Крупные
// файлы (артефакты, дампы, минифицированные библиотеки) не являются исходным
// кодом и пропускаются.
const maxFileSize = 256 * 1024

// skipExts — расширения заведомо неиндексируемых файлов проекта: бинарных
// данных и служебных артефактов (.lock). Они пропускаются без чтения. Это
// чёрный список, а не белый: код с любым расширением (или без него) всё равно
// допускается к индексации и проверяется по содержимому.
var skipExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".ico": true, ".bmp": true, ".tiff": true, ".svgz": true,
	".pdf": true, ".zip": true, ".gz": true, ".tgz": true, ".bz2": true,
	".xz": true, ".7z": true, ".rar": true, ".tar": true,
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".bin": true,
	".o": true, ".a": true, ".class": true, ".jar": true, ".war": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".mp3": true, ".mp4": true, ".mov": true, ".avi": true, ".webm": true,
	".sqlite": true, ".db": true, ".pyc": true, ".pyo": true,
	".cache": true, ".lock": true,
}

// projectTarget — цель индексации проекта: каталог, обходимый рекурсивно.
// Ключ индекса — абсолютный путь каталога.
type projectTarget struct {
	abs   string
	paths []string
}

// newProjectTarget собирает цель индексации проекта, обходя каталог abs.
func newProjectTarget(abs string) (target, error) {
	files, err := collectFiles(abs)
	if err != nil {
		return nil, err
	}
	return &projectTarget{abs: abs, paths: files}, nil
}

func (t *projectTarget) indexKey() string        { return t.abs }
func (t *projectTarget) files() []string         { return t.paths }
func (t *projectTarget) meta() map[string]string { return nil }

// read читает файл проекта: расширение не бинарное, содержимое — валидный
// UTF-8 без NUL-байтов. Непригодные файлы пропускаются (ok=false).
func (t *projectTarget) read(rel string) (source, bool, error) {
	name := filepath.Base(rel)
	if skipExts[strings.ToLower(filepath.Ext(name))] || isEnvFile(name) {
		return source{}, false, nil
	}
	data, ok := readRawFile(t.abs, rel, maxFileSize)
	if !ok {
		return source{}, false, nil
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return source{}, false, nil
	}
	return source{hash: hashBytes(data), text: string(data)}, true, nil
}

// collectFiles возвращает относительные пути всех файлов проекта, исключая
// служебные и скрытые каталоги, а также пути, игнорируемые .gitignore (в том
// числе вложенными файлами .gitignore).
func collectFiles(root string) ([]string, error) {
	var files []string
	if err := walkProject(root, root, &gitignoreStack{}, &files); err != nil {
		return nil, err
	}
	return files, nil
}

// walkProject рекурсивно обходит каталог dir, накапливая действующие правила
// .gitignore в стеке. Недоступность корня — фатальная ошибка: иначе пустой
// список молча обнулил бы индекс. Недоступные вложенные каталоги пропускаются.
func walkProject(root, dir string, stack *gitignoreStack, files *[]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if dir == root {
			return err
		}
		return nil
	}
	stack.push(loadGitignoreScope(root, dir))
	defer stack.pop()

	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		rel, err := filepath.Rel(root, full)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			if skipDirName(e.Name()) || stack.match(rel, true) {
				continue
			}
			if err := walkProject(root, full, stack, files); err != nil {
				return err
			}
			continue
		}
		if stack.match(rel, false) {
			continue
		}
		*files = append(*files, rel)
	}
	return nil
}

// skipDirName сообщает, что каталог служебный: из общего списка common
// (вендоры, кэш, артефакты сборки) или скрытый — его имя начинается с точки
// (.git, .idea, .vscode и т.п.).
func skipDirName(name string) bool {
	return common.SkipDirs[name] || strings.HasPrefix(name, ".")
}
