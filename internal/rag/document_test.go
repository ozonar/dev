package rag

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestIndexSingleFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	writeFile(t, path, "alpha beta gamma\n")

	if _, err := Index(path, "m", &fakeEmbedder{dim: 3}); err != nil {
		t.Fatalf("Index() error: %v", err)
	}
	store := openDocumentStore(t, path)
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	if _, ok := files["notes.txt"]; !ok {
		t.Error("notes.txt must be indexed as a single file")
	}
}

func TestIndexDocumentUsesRawHashAndExtractedText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "page.html")
	raw := "<html><body><p>Hello document</p></body></html>"
	writeFile(t, path, raw)

	if _, err := Index(path, "m", &fakeEmbedder{dim: 3}); err != nil {
		t.Fatalf("Index() error: %v", err)
	}
	store := openDocumentStore(t, path)
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	rec, ok := files["page.html"]
	if !ok {
		t.Fatal("page.html must be indexed")
	}
	// Хэш файла считается по сырым байтам, а не по извлечённому тексту.
	if rec.SHA256 != hashBytes([]byte(raw)) {
		t.Errorf("sha256 = %q, want the raw-bytes hash", rec.SHA256)
	}

	chunks, err := store.Chunks()
	if err != nil {
		t.Fatalf("Chunks() error: %v", err)
	}
	var joined strings.Builder
	for _, c := range chunks {
		joined.WriteString(c.Content)
	}
	if !strings.Contains(joined.String(), "Hello document") {
		t.Errorf("chunks do not contain the extracted text: %q", joined.String())
	}
	if strings.Contains(joined.String(), "<p>") {
		t.Error("chunks contain raw HTML markup")
	}
}

func TestDocumentSkipsEmptyText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.html")
	writeFile(t, path, "<html><body></body></html>")

	stats, err := Index(path, "m", &fakeEmbedder{dim: 3})
	if err != nil {
		t.Fatalf("Index() error: %v", err)
	}
	if stats.Indexed != 0 || stats.Skipped != 1 {
		t.Errorf("Indexed = %d, Skipped = %d, want 0 and 1", stats.Indexed, stats.Skipped)
	}
}

func TestDocumentContentChangeChangesIndexKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.txt")
	writeFile(t, path, "version one\n")
	key1, err := indexKeyFor(path)
	if err != nil {
		t.Fatalf("indexKeyFor() error: %v", err)
	}
	writeFile(t, path, "version two\n")
	key2, err := indexKeyFor(path)
	if err != nil {
		t.Fatalf("indexKeyFor() error: %v", err)
	}
	if key1 == key2 {
		t.Error("content change must produce a different index key")
	}
}

func TestDocumentRebuildsOnExtractorChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "doc.txt")
	writeFile(t, path, "some text\n")

	emb := &fakeEmbedder{dim: 3}
	if _, err := Index(path, "m", emb); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	key, err := indexKeyFor(path)
	if err != nil {
		t.Fatalf("indexKeyFor() error: %v", err)
	}
	store, err := Open(indexPath(key), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	if err := store.SetMeta("extractor", "0"); err != nil {
		t.Fatalf("SetMeta() error: %v", err)
	}
	_ = store.Close()

	if _, err := Update(path, "m", emb); err != nil {
		t.Fatalf("Update() error: %v", err)
	}

	reopened, err := Open(indexPath(key), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if v, err := reopened.Meta("extractor"); err != nil {
		t.Fatalf("Meta() error: %v", err)
	} else if v != extractorVersion {
		t.Errorf("extractor = %q, want %q", v, extractorVersion)
	}
}

func TestDocumentEmbedsInBatches(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "big.html")
	// Текста больше, чем помещается в один батч эмбеддингов.
	writeFile(t, path, "<html><body>"+strings.Repeat("a", embedBatchSize*chunkMaxChars+100)+"</body></html>")

	emb := &batchEmbedder{dim: 3}
	if _, err := Index(path, "m", emb); err != nil {
		t.Fatalf("Index() error: %v", err)
	}
	if emb.maxBatch > embedBatchSize {
		t.Errorf("largest embedding batch = %d, want <= %d", emb.maxBatch, embedBatchSize)
	}
	if emb.batches < 2 {
		t.Errorf("embedding batches = %d, want >= 2", emb.batches)
	}
}

// batchEmbedder считает число запросов и максимальный размер батча.
type batchEmbedder struct {
	dim      int
	maxBatch int
	batches  int
}

func (b *batchEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	b.batches++
	if len(texts) > b.maxBatch {
		b.maxBatch = len(texts)
	}
	vecs := make([][]float32, len(texts))
	for i := range vecs {
		vecs[i] = make([]float32, b.dim)
	}
	return vecs, nil
}

// openDocumentStore открывает индекс документа по его пути.
func openDocumentStore(t *testing.T, path string) *Store {
	t.Helper()
	key, err := indexKeyFor(path)
	if err != nil {
		t.Fatalf("indexKeyFor() error: %v", err)
	}
	store, err := Open(indexPath(key), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	return store
}

func TestPartialHashStableAndSensitiveToEdges(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	writeFile(t, path, "hello")

	h1, err := partialHash(path)
	if err != nil {
		t.Fatalf("partialHash() error: %v", err)
	}
	h2, err := partialHash(path)
	if err != nil {
		t.Fatalf("partialHash() error: %v", err)
	}
	if h1 != h2 {
		t.Error("partialHash must be stable for unchanged content")
	}

	writeFile(t, path, "hellp")
	h3, err := partialHash(path)
	if err != nil {
		t.Fatalf("partialHash() error: %v", err)
	}
	if h3 == h1 {
		t.Error("partialHash must change when edge content changes")
	}
}

func TestPartialHashIgnoresMiddleOfLargeFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "big.bin")

	// Файл больше двух окон частичного хэша: изменение строго между первым и
	// последним окном не влияет на ключ.
	head := strings.Repeat("H", 2*partialHashWindow)
	tail := strings.Repeat("T", 2*partialHashWindow)
	writeFile(t, path, head+strings.Repeat("a", partialHashWindow)+tail)
	h1, err := partialHash(path)
	if err != nil {
		t.Fatalf("partialHash() error: %v", err)
	}
	writeFile(t, path, head+strings.Repeat("b", partialHashWindow)+tail)
	h2, err := partialHash(path)
	if err != nil {
		t.Fatalf("partialHash() error: %v", err)
	}
	if h1 != h2 {
		t.Error("partialHash must ignore the middle of a file larger than its window")
	}
}
