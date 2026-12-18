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
// (артефакты, дампы) не являются исходным кодом и пропускаются.
const maxFileSize = 1024 * 1024

// binaryExts — расширения заведомо бинарных файлов: пропускаются без чтения.
// Это чёрный список, а не белый: код с любым расширением (или без него) всё
// равно допускается к индексации и проверяется по содержимому.
var binaryExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".ico": true, ".bmp": true, ".tiff": true, ".svgz": true,
	".pdf": true, ".zip": true, ".gz": true, ".tgz": true, ".bz2": true,
	".xz": true, ".7z": true, ".rar": true, ".tar": true,
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".bin": true,
	".o": true, ".a": true, ".class": true, ".jar": true, ".war": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".mp3": true, ".mp4": true, ".mov": true, ".avi": true, ".webm": true,
	".sqlite": true, ".db": true, ".pyc": true, ".pyo": true,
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
// записывает результат, полностью заменяя прежний индекс этого корня.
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

	if err := store.Reset(); err != nil {
		return IndexStats{}, err
	}

	files, err := collectFiles(abs)
	if err != nil {
		return IndexStats{}, err
	}

	var stats IndexStats
	for _, rel := range files {
		data, ok := readIndexableFile(abs, rel)
		if !ok {
			stats.Skipped++
			continue
		}
		count, err := storeFileChunks(store, rel, data, model, emb)
		if err != nil {
			return IndexStats{}, err
		}
		stats.Indexed++
		stats.Chunks += count
	}

	if err := store.SetMeta("embed_model", model); err != nil {
		return IndexStats{}, err
	}
	if err := store.SetMeta("indexed_at", strconv.FormatInt(time.Now().Unix(), 10)); err != nil {
		return IndexStats{}, err
	}
	return stats, nil
}

// Update выполняет инкрементальную синхронизацию индекса: индексирует только
// новые и изменённые файлы (по sha256 содержимого) и удаляет исчезнувшие.
// Файл, переставший быть индексируемым (стал бинарным, крупным или не UTF-8),
// тоже удаляется из индекса. Если сохранённая модель эмбеддингов отличается
// от текущей, индекс пересобирается полностью — смешивать векторы разных
// моделей нельзя.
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
		count, err := storeFileChunks(store, rel, data, model, emb)
		if err != nil {
			return stats, err
		}
		stats.Indexed++
		stats.Chunks += count
	}

	for rel := range indexed {
		if !seen[rel] {
			if err := store.DeleteFile(rel); err != nil {
				return stats, err
			}
			stats.Removed++
		}
	}

	if err := store.SetMeta("embed_model", model); err != nil {
		return stats, err
	}
	if err := store.SetMeta("indexed_at", strconv.FormatInt(time.Now().Unix(), 10)); err != nil {
		return stats, err
	}
	return stats, nil
}

// collectFiles возвращает относительные пути всех файлов проекта, исключая
// вендорские и служебные каталоги (общий обход common).
func collectFiles(root string) ([]string, error) {
	var files []string
	err := common.WalkWithExclusions(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	}, nil)
	if err != nil {
		return nil, err
	}
	return files, nil
}

// readIndexableFile читает файл и возвращает его содержимое, если он пригоден
// для индексации: расширение не бинарное, размер в пределах лимита, содержимое
// — валидный UTF-8 без NUL-байтов. ok=false означает, что файл пропускается.
func readIndexableFile(root, rel string) (data []byte, ok bool) {
	if binaryExts[strings.ToLower(filepath.Ext(rel))] {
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

// storeFileChunks разбивает содержимое на чанки, получает недостающие
// эмбеддинги (с использованием кэша) и записывает файл в индекс, заменяя
// прежние чанки (в том числе удаляя их у опустевшего файла). Возвращает
// число записанных чанков.
func storeFileChunks(store *Store, rel string, data []byte, model string, emb Embedder) (int, error) {
	chunks := chunkContent(string(data))

	hashes := make([]string, len(chunks))
	for i, ch := range chunks {
		hashes[i] = hashBytes([]byte(ch.Content))
	}
	cached, err := store.GetEmbeddings(model, hashes)
	if err != nil {
		return 0, err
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
			return 0, err
		}
		// Контракт Embedder не гарантирует корректность ответа, поэтому
		// результат проверяется: иначе возможны паника и запись пустых векторов.
		if len(vecs) != len(missingTexts) {
			return 0, fmt.Errorf(i18n.T("embedder returned %d vectors for %d inputs"), len(vecs), len(missingTexts))
		}
		dim := 0
		fresh := make(map[string][]float32, len(vecs))
		for i, v := range vecs {
			if len(v) == 0 {
				return 0, fmt.Errorf(i18n.T("embedder returned an empty vector for %s"), missingHashes[i])
			}
			if dim == 0 {
				dim = len(v)
			} else if len(v) != dim {
				return 0, errors.New(i18n.T("embedder returned vectors of different dimensions"))
			}
			fresh[missingHashes[i]] = v
		}
		if err := store.PutEmbeddings(model, dim, fresh); err != nil {
			return 0, err
		}
	}

	rec := FileRecord{Path: rel, SHA256: hashBytes(data)}
	if err := store.ReplaceFile(rec, chunks); err != nil {
		return 0, err
	}
	return len(chunks), nil
}
