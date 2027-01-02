package rag

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dev/internal/i18n"
)

// Embedder возвращает векторы для набора текстов. Реализуется embed.Client;
// интерфейс позволяет тестировать индексацию без обращения к сети.
type Embedder interface {
	EmbedBatch(texts []string) ([][]float32, error)
}

// embedBatchSize — максимум текстов в одном запросе к API эмбеддингов. Один
// документ может дать сотни чанков, поэтому они отправляются несколькими
// батчами, а не одним запросом.
const embedBatchSize = 100

// embedBatchChars — максимум суммарной длины текстов в одном запросе к API
// эмбеддингов. Ограничения по числу текстов недостаточно: чанки могут быть
// длинными, и запрос превысит лимит токенов модели.
const embedBatchChars = 100_000

// IndexStats описывает результат индексации.
type IndexStats struct {
	Indexed int // файлов проиндексировано (новых или изменённых)
	Skipped int // файлов пропущено (бинарные, крупные, пустые)
	Removed int // файлов удалено из индекса
	Chunks  int // чанков записано
}

// source — прочитанный источник индексации: хэш сырых байтов файла (признак
// «изменился ли файл») и текст для чанкинга.
type source struct {
	hash string
	text string
}

// target — цель индексации. Разные цели добывают текст по-разному (обход
// проекта против одного документа), но записываются в индекс одинаково.
type target interface {
	// indexKey возвращает ключ индекса. Ключ определяет, какой индекс
	// открывается: для одинакового содержимого он совпадает.
	indexKey() string
	// files возвращает относительные пути файлов цели.
	files() []string
	// read читает файл цели. ok=false означает, что файл не подлежит
	// индексации. Ошибка означает, что цель не удалось прочитать.
	read(rel string) (source, bool, error)
	// meta возвращает служебные параметры режима. Их изменение требует
	// полной пересборки индекса (например, версия экстрактора документов).
	meta() map[string]string
}

// Index выполняет полную индексацию цели path: если path — директория,
// обходятся все её файлы; если файл — индексируется только он. Содержимое
// разбивается на чанки, эмбеддинги берутся из кэша, прежний индекс этой цели
// атомарно заменяется. При сбое прежний индекс остаётся нетронутым.
func Index(path, model string, emb Embedder) (IndexStats, error) {
	tgt, err := resolveTarget(path)
	if err != nil {
		return IndexStats{}, err
	}
	return indexTarget(tgt, model, emb)
}

// indexTarget индексирует уже разрешённую цель.
func indexTarget(tgt target, model string, emb Embedder) (IndexStats, error) {
	store, err := Open(indexPath(tgt.indexKey()), embeddingsPath())
	if err != nil {
		return IndexStats{}, err
	}
	defer func() { _ = store.Close() }()

	var stats IndexStats
	var plans []FilePlan
	for _, rel := range tgt.files() {
		src, ok, err := tgt.read(rel)
		if err != nil {
			return IndexStats{}, err
		}
		if !ok {
			stats.Skipped++
			continue
		}
		plan, err := prepareFile(store, rel, src, model, emb)
		if err != nil {
			return IndexStats{}, err
		}
		plans = append(plans, plan)
		stats.Indexed++
		stats.Chunks += len(plan.Chunks)
	}

	if err := store.ReplaceAll(plans, indexMeta(model, tgt.meta())); err != nil {
		return IndexStats{}, err
	}
	return stats, nil
}

// Update выполняет инкрементальную синхронизацию индекса: индексирует только
// новые и изменённые файлы (по хэшу содержимого) и удаляет исчезнувшие. Файл,
// переставший быть индексируемым, тоже удаляется из индекса. Если сохранённые
// параметры режима (модель эмбеддингов, версия экстрактора) отличаются от
// текущих, индекс пересобирается полностью. Изменения применяются атомарно.
func Update(path, model string, emb Embedder) (IndexStats, error) {
	tgt, err := resolveTarget(path)
	if err != nil {
		return IndexStats{}, err
	}
	return updateTarget(tgt, model, emb)
}

// updateTarget инкрементально синхронизирует индекс уже разрешённой цели.
func updateTarget(tgt target, model string, emb Embedder) (IndexStats, error) {
	store, err := Open(indexPath(tgt.indexKey()), embeddingsPath())
	if err != nil {
		return IndexStats{}, err
	}

	rebuild, err := needsRebuild(store, indexMeta(model, tgt.meta()))
	if err != nil {
		_ = store.Close()
		return IndexStats{}, err
	}
	if rebuild {
		_ = store.Close()
		return indexTarget(tgt, model, emb)
	}

	indexed, err := store.Files()
	if err != nil {
		_ = store.Close()
		return IndexStats{}, err
	}
	defer func() { _ = store.Close() }()

	files := tgt.files()
	var stats IndexStats
	var plans []FilePlan
	seen := make(map[string]bool, len(files))
	for _, rel := range files {
		src, ok, err := tgt.read(rel)
		if err != nil {
			return stats, err
		}
		if !ok {
			// Файл больше не индексируется — он не попадает в seen и будет
			// удалён из индекса вместе со старыми чанками.
			continue
		}
		seen[rel] = true
		if rec, ok := indexed[rel]; ok && rec.SHA256 == src.hash {
			continue // содержимое не изменилось
		}
		plan, err := prepareFile(store, rel, src, model, emb)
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

	if err := store.ApplyChanges(plans, removes, indexMeta(model, tgt.meta())); err != nil {
		return stats, err
	}
	return stats, nil
}

// resolveTarget разбирает цель индексации и возвращает соответствующий режим:
// каталог — индексация проекта, файл — индексация одного документа.
// Несуществующая цель — ошибка: молчаливое обнуление индекса недопустимо.
func resolveTarget(path string) (target, error) {
	abs, isDir, err := statTarget(path)
	if err != nil {
		return nil, err
	}
	if isDir {
		return newProjectTarget(abs)
	}
	key, err := indexKey(abs, false)
	if err != nil {
		return nil, err
	}
	return newDocumentTarget(abs, key), nil
}

// indexKeyFor возвращает ключ индекса для пути-цели, не выполняя обход.
func indexKeyFor(path string) (string, error) {
	abs, isDir, err := statTarget(path)
	if err != nil {
		return "", err
	}
	return indexKey(abs, isDir)
}

// indexKey вычисляет ключ индекса для уже разрешённого пути: для каталога —
// сам путь, для файла — частичный хэш содержимого. Ключ определяет, какой
// индекс открывается, поэтому одинаковый документ в разных путях использует
// один индекс, а изменённый файл — новый.
func indexKey(abs string, isDir bool) (string, error) {
	if isDir {
		return abs, nil
	}
	return partialHash(abs)
}

// statTarget возвращает абсолютный путь цели и признак «это каталог».
func statTarget(path string) (abs string, isDir bool, err error) {
	abs, err = filepath.Abs(path)
	if err != nil {
		return "", false, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", false, err
	}
	return abs, info.IsDir(), nil
}

// indexMeta формирует служебные параметры завершённого индекса.
func indexMeta(model string, extra map[string]string) map[string]string {
	meta := map[string]string{
		"embed_model": model,
		"indexed_at":  strconv.FormatInt(time.Now().Unix(), 10),
	}
	for key, value := range extra {
		meta[key] = value
	}
	return meta
}

// needsRebuild сообщает, что сохранённые параметры индекса расходятся с
// ожидаемыми (сменилась модель эмбеддингов или версия экстрактора): тогда
// индекс пересобирается полностью. Параметр, отсутствующий в сохранённом
// индексе, пересборку не вызывает — это индекс, собранный без этого признака.
func needsRebuild(store *Store, expected map[string]string) (bool, error) {
	for key, want := range expected {
		if key == "indexed_at" {
			continue
		}
		stored, err := store.Meta(key)
		if err != nil {
			return false, err
		}
		if stored != "" && stored != want {
			return true, nil
		}
	}
	return false, nil
}

// readRawFile читает файл целиком, если он существует и не превышает лимит.
func readRawFile(root, rel string, maxSize int64) ([]byte, bool) {
	full := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > maxSize {
		return nil, false
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, false
	}
	return data, true
}

// isEnvFile сообщает, что имя файла относится к файлам окружения (.env,
// .env.test, .env.local и т.п.). Они не индексируются: содержат секреты
// (токены, пароли), которые не должны попадать в выдачу поиска.
func isEnvFile(name string) bool {
	return strings.HasPrefix(name, ".env")
}

// prepareFile разбивает текст источника на чанки, получает недостающие
// эмбеддинги (с использованием кэша) и формирует план записи файла в индекс.
// Векторы кэшируются по мере получения: частичное заполнение кэша при
// последующем сбое безвредно и ускоряет повторный запуск.
func prepareFile(store *Store, rel string, src source, model string, emb Embedder) (FilePlan, error) {
	chunks := chunkContent(src.text)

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
	for start := 0; start < len(missingTexts); {
		end := batchEnd(missingTexts, start)
		if err := embedAndCache(store, model, missingTexts[start:end], missingHashes[start:end], emb); err != nil {
			return FilePlan{}, err
		}
		start = end
	}

	return FilePlan{Record: FileRecord{Path: rel, SHA256: src.hash}, Chunks: chunks}, nil
}

// batchEnd возвращает конец батча, начиная с start: не более embedBatchSize
// текстов и не более embedBatchChars символов суммарно. Хотя бы один текст
// всегда попадает в батч, даже если он длиннее лимита символов.
func batchEnd(texts []string, start int) int {
	end := start
	chars := 0
	for end < len(texts) && end-start < embedBatchSize {
		n := len([]rune(texts[end]))
		if end > start && chars+n > embedBatchChars {
			break
		}
		chars += n
		end++
	}
	return end
}

// embedAndCache получает эмбеддинги для одного батча текстов и сохраняет их в
// кэш. Контракт Embedder не гарантирует корректность ответа, поэтому результат
// проверяется: иначе возможны паника и запись пустых векторов.
func embedAndCache(store *Store, model string, texts, hashes []string, emb Embedder) error {
	vecs, err := emb.EmbedBatch(texts)
	if err != nil {
		return err
	}
	if len(vecs) != len(texts) {
		return fmt.Errorf(i18n.T("embedder returned %d vectors for %d inputs"), len(vecs), len(texts))
	}
	dim := 0
	fresh := make(map[string][]float32, len(vecs))
	for i, v := range vecs {
		if len(v) == 0 {
			return fmt.Errorf(i18n.T("embedder returned an empty vector for %s"), hashes[i])
		}
		if dim == 0 {
			dim = len(v)
		} else if len(v) != dim {
			return errors.New(i18n.T("embedder returned vectors of different dimensions"))
		}
		fresh[hashes[i]] = v
	}
	return store.PutEmbeddings(model, dim, fresh)
}
