package rag

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dev/internal/common"
	"dev/internal/i18n"
)

// Embedder возвращает векторы для набора текстов. Реализуется embed.Client;
// интерфейс позволяет тестировать индексацию без обращения к сети.
type Embedder interface {
	EmbedBatch(texts []string) ([][]float32, error)
}

// maxFileSize — максимальный размер файла для индексации. Крупные файлы
// (артефакты, дампы, минифицированные библиотеки) не являются исходным кодом
// и пропускаются. Заодно это гарантирует, что все чанки файла, отправляемые
// в API эмбеддингов одним батчем, не превысят лимит запроса.
const maxFileSize = 256 * 1024

// skipExts — расширения заведомо неиндексируемых файлов: бинарных данных и
// служебных артефактов (.lock). Они пропускаются без чтения. Это чёрный
// список, а не белый: код с любым расширением (или без него) всё равно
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

// IndexStats описывает результат индексации.
type IndexStats struct {
	Indexed int // файлов проиндексировано (новых или изменённых)
	Skipped int // файлов пропущено (бинарные, крупные, пустые)
	Removed int // файлов удалено из индекса
	Chunks  int // чанков записано
}

// Index выполняет полную индексацию проекта в корне root: обходит файлы,
// разбивает на чанки, получает эмбеддинги (с использованием кэша) и
// атомарно заменяет прежний индекс этого корня. При сбое прежний индекс
// остаётся нетронутым.
func Index(root, model string, emb Embedder) (IndexStats, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return IndexStats{}, err
	}
	store, err := Open(indexPath(abs), embeddingsPath())
	if err != nil {
		return IndexStats{}, err
	}
	defer func() { _ = store.Close() }()

	files, err := collectFiles(abs)
	if err != nil {
		return IndexStats{}, err
	}

	var stats IndexStats
	var plans []FilePlan
	for _, rel := range files {
		data, ok := readIndexableFile(abs, rel)
		if !ok {
			stats.Skipped++
			continue
		}
		plan, err := prepareFile(store, rel, data, model, emb)
		if err != nil {
			return IndexStats{}, err
		}
		plans = append(plans, plan)
		stats.Indexed++
		stats.Chunks += len(plan.Chunks)
	}

	if err := store.ReplaceAll(plans, indexMeta(model)); err != nil {
		return IndexStats{}, err
	}
	return stats, nil
}

// Update выполняет инкрементальную синхронизацию индекса: индексирует только
// новые и изменённые файлы (по sha256 содержимого) и удаляет исчезнувшие.
// Файл, переставший быть индексируемым (стал бинарным, крупным или не UTF-8),
// тоже удаляется из индекса. Если сохранённая модель эмбеддингов отличается
// от текущей, индекс пересобирается полностью — смешивать векторы разных
// моделей нельзя. Изменения применяются атомарно.
func Update(root, model string, emb Embedder) (IndexStats, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return IndexStats{}, err
	}
	store, err := Open(indexPath(abs), embeddingsPath())
	if err != nil {
		return IndexStats{}, err
	}

	storedModel, err := store.Meta("embed_model")
	if err != nil {
		_ = store.Close()
		return IndexStats{}, err
	}
	if storedModel != "" && storedModel != model {
		_ = store.Close()
		return Index(abs, model, emb)
	}

	indexed, err := store.Files()
	if err != nil {
		_ = store.Close()
		return IndexStats{}, err
	}
	defer func() { _ = store.Close() }()

	files, err := collectFiles(abs)
	if err != nil {
		return IndexStats{}, err
	}

	var stats IndexStats
	var plans []FilePlan
	seen := make(map[string]bool, len(files))
	for _, rel := range files {
		data, ok := readIndexableFile(abs, rel)
		if !ok {
			// Файл больше не индексируется — он не попадает в seen и будет
			// удалён из индекса вместе со старыми чанками.
			continue
		}
		seen[rel] = true
		if rec, ok := indexed[rel]; ok && rec.SHA256 == hashBytes(data) {
			continue // содержимое не изменилось
		}
		plan, err := prepareFile(store, rel, data, model, emb)
		if err != nil {
			return stats, err
		}
		plans = append(plans, plan)
		stats.Indexed++
		stats.Chunks += len(plan.Chunks)
	}

	var removes []string
	for rel := range indexed {
		if !seen[rel] {
			removes = append(removes, rel)
			stats.Removed++
		}
	}

	if err := store.ApplyChanges(plans, removes, indexMeta(model)); err != nil {
		return stats, err
	}
	return stats, nil
}

// indexMeta формирует служебные параметры завершённого индекса.
func indexMeta(model string) map[string]string {
	return map[string]string{
		"embed_model": model,
		"indexed_at":  strconv.FormatInt(time.Now().Unix(), 10),
	}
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

// isEnvFile сообщает, что имя файла относится к файлам окружения (.env,
// .env.test, .env.local и т.п.). Они не индексируются: содержат секреты
// (токены, пароли), которые не должны попадать в выдачу поиска.
func isEnvFile(name string) bool {
	return strings.HasPrefix(name, ".env")
}

// readIndexableFile читает файл и возвращает его содержимое, если он пригоден
// для индексации: расширение не бинарное, размер в пределах лимита, содержимое
// — валидный UTF-8 без NUL-байтов. ok=false означает, что файл пропускается.
func readIndexableFile(root, rel string) (data []byte, ok bool) {
	name := filepath.Base(rel)
	if skipExts[strings.ToLower(filepath.Ext(name))] || isEnvFile(name) {
		return nil, false
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > maxFileSize {
		return nil, false
	}
	data, err = os.ReadFile(full)
	if err != nil {
		return nil, false
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, false
	}
	return data, true
}

// prepareFile разбивает содержимое на чанки, получает недостающие эмбеддинги
// (с использованием кэша) и формирует план записи файла в индекс. Векторы
// кэшируются по мере получения: частичное заполнение кэша при последующем
// сбое безвредно и ускоряет повторный запуск.
func prepareFile(store *Store, rel string, data []byte, model string, emb Embedder) (FilePlan, error) {
	chunks := chunkContent(string(data))

	hashes := make([]string, len(chunks))
	for i, ch := range chunks {
		hashes[i] = hashBytes([]byte(ch.Content))
	}
	cached, err := store.GetEmbeddings(model, hashes)
	if err != nil {
		return FilePlan{}, err
	}

	var missingTexts, missingHashes []string
	for i, h := range hashes {
		if _, ok := cached[h]; !ok {
			missingTexts = append(missingTexts, chunks[i].Content)
			missingHashes = append(missingHashes, h)
		}
	}
	if len(missingTexts) > 0 {
		vecs, err := emb.EmbedBatch(missingTexts)
		if err != nil {
			return FilePlan{}, err
		}
		// Контракт Embedder не гарантирует корректность ответа, поэтому
		// результат проверяется: иначе возможны паника и запись пустых векторов.
		if len(vecs) != len(missingTexts) {
			return FilePlan{}, fmt.Errorf(i18n.T("embedder returned %d vectors for %d inputs"), len(vecs), len(missingTexts))
		}
		dim := 0
		fresh := make(map[string][]float32, len(vecs))
		for i, v := range vecs {
			if len(v) == 0 {
				return FilePlan{}, fmt.Errorf(i18n.T("embedder returned an empty vector for %s"), missingHashes[i])
			}
			if dim == 0 {
				dim = len(v)
			} else if len(v) != dim {
				return FilePlan{}, errors.New(i18n.T("embedder returned vectors of different dimensions"))
			}
			fresh[missingHashes[i]] = v
		}
		if err := store.PutEmbeddings(model, dim, fresh); err != nil {
			return FilePlan{}, err
		}
	}

	return FilePlan{Record: FileRecord{Path: rel, SHA256: hashBytes(data)}, Chunks: chunks}, nil
}
