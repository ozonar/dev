package rag

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// fakeEmbedder — детерминированный эмбеддер без сети: вектор зависит от
// содержимого текста. Считает число вызовов, чтобы проверять работу кэша.
type fakeEmbedder struct {
	dim   int
	calls int
}

func (f *fakeEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	f.calls++
	vecs := make([][]float32, len(texts))
	for i, t := range texts {
		h := sha256.Sum256([]byte(t))
		v := make([]float32, f.dim)
		for j := range v {
			v[j] = float32(h[j%len(h)])
		}
		vecs[i] = v
	}
	return vecs, nil
}

func TestIndexWritesFilesAndSkipsVendor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()

	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {}\n")
	writeFile(t, filepath.Join(root, "sub", "util.go"), "package sub\n\nfunc Util() {}\n")
	writeFile(t, filepath.Join(root, "vendor", "dep.go"), "package dep\n")

	stats, err := Index(root, "test-model", &fakeEmbedder{dim: 4})
	if err != nil {
		t.Fatalf("Index() error: %v", err)
	}
	if stats.Indexed != 2 {
		t.Errorf("Indexed = %d, want 2", stats.Indexed)
	}

	store, err := Open(indexPath(mustAbs(t, root)), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	if _, ok := files["vendor/dep.go"]; ok {
		t.Error("vendor file must be excluded from the index")
	}
	if _, ok := files["main.go"]; !ok {
		t.Error("main.go must be indexed")
	}
	if _, ok := files["sub/util.go"]; !ok {
		t.Error("sub/util.go must be indexed")
	}
}

func TestIndexUsesEmbeddingCacheOnRebuild(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A() {}\n")

	emb := &fakeEmbedder{dim: 3}
	if _, err := Index(root, "m", emb); err != nil {
		t.Fatalf("first Index() error: %v", err)
	}
	firstCalls := emb.calls
	if firstCalls == 0 {
		t.Fatal("embedder was not called on first index")
	}

	// Повторная индексация того же содержимого не должна обращаться к API:
	// векторы берутся из общего кэша.
	if _, err := Index(root, "m", emb); err != nil {
		t.Fatalf("second Index() error: %v", err)
	}
	if emb.calls != firstCalls {
		t.Errorf("embedder called again (%d -> %d) despite cache", firstCalls, emb.calls)
	}
}

func TestUpdateReindexesOnlyChangedFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A() {}\n")
	writeFile(t, filepath.Join(root, "b.go"), "package b\n\nfunc B() {}\n")

	emb := &fakeEmbedder{dim: 3}
	if _, err := Index(root, "m", emb); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	// Меняем a.go, добавляем c.go, удаляем b.go.
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A2() {}\n")
	writeFile(t, filepath.Join(root, "c.go"), "package c\n\nfunc C() {}\n")
	if err := os.Remove(filepath.Join(root, "b.go")); err != nil {
		t.Fatalf("remove b.go: %v", err)
	}

	stats, err := Update(root, "m", emb)
	if err != nil {
		t.Fatalf("Update() error: %v", err)
	}
	if stats.Indexed != 2 {
		t.Errorf("Indexed = %d, want 2 (a.go changed, c.go new)", stats.Indexed)
	}
	if stats.Removed != 1 {
		t.Errorf("Removed = %d, want 1 (b.go)", stats.Removed)
	}

	store, err := Open(indexPath(mustAbs(t, root)), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	if _, ok := files["b.go"]; ok {
		t.Error("b.go must be removed from the index")
	}
	if _, ok := files["c.go"]; !ok {
		t.Error("c.go must be indexed")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func mustAbs(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	return abs
}

// badEmbedder нарушает контракт Embedder, чтобы проверить валидацию ответа.
type badEmbedder struct{ mode string }

func (b badEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	switch b.mode {
	case "short":
		return [][]float32{}, nil // меньше векторов, чем входов
	default: // "empty"
		return make([][]float32, len(texts)), nil // пустые векторы
	}
}

func TestIndexRejectsInvalidEmbedderResponse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A() {}\n")

	for _, mode := range []string{"short", "empty"} {
		if _, err := Index(root, "m", badEmbedder{mode: mode}); err == nil {
			t.Errorf("Index() with %q embedder: expected error, got nil", mode)
		}
	}
}

func TestUpdateRemovesFileThatBecameBinary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A() {}\n")

	emb := &fakeEmbedder{dim: 3}
	if _, err := Index(root, "m", emb); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	// Файл стал бинарным (NUL-байт) — должен исчезнуть из индекса.
	writeFile(t, filepath.Join(root, "a.go"), "package a\x00\n")

	stats, err := Update(root, "m", emb)
	if err != nil {
		t.Fatalf("Update() error: %v", err)
	}
	if stats.Removed != 1 {
		t.Errorf("Removed = %d, want 1", stats.Removed)
	}

	store, err := Open(indexPath(mustAbs(t, root)), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	if _, ok := files["a.go"]; ok {
		t.Error("a.go must be removed from the index after becoming binary")
	}
}

// failEmbedder успешно обрабатывает первые ok вызовов, затем возвращает ошибку.
// Служит для проверки атомарности: сбой не должен менять индекс.
type failEmbedder struct {
	ok    int
	calls int
}

func (f *failEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	f.calls++
	if f.calls > f.ok {
		return nil, errors.New("embedding backend failure")
	}
	vecs := make([][]float32, len(texts))
	for i := range vecs {
		vecs[i] = []float32{1, 0, 0}
	}
	return vecs, nil
}

func TestIndexKeepsPreviousIndexOnEmbedderFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A() {}\n")
	writeFile(t, filepath.Join(root, "b.go"), "package b\n\nfunc B() {}\n")

	if _, err := Index(root, "m", &fakeEmbedder{dim: 3}); err != nil {
		t.Fatalf("first Index() error: %v", err)
	}

	// Меняем оба файла и добавляем третий; эмбеддер падает на втором вызове.
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A2() {}\n")
	writeFile(t, filepath.Join(root, "b.go"), "package b\n\nfunc B2() {}\n")
	writeFile(t, filepath.Join(root, "c.go"), "package c\n\nfunc C() {}\n")

	if _, err := Index(root, "m", &failEmbedder{ok: 1}); err == nil {
		t.Fatal("Index() expected error from failing embedder, got nil")
	}

	store, err := Open(indexPath(mustAbs(t, root)), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("index has %d files after failed rebuild, want previous 2", len(files))
	}
	if _, ok := files["c.go"]; ok {
		t.Error("partial index leaked c.go after failed rebuild")
	}
	if rec, ok := files["a.go"]; !ok || rec.SHA256 != hashBytes([]byte("package a\n\nfunc A() {}\n")) {
		t.Error("a.go was modified despite failed rebuild")
	}
}

func TestUpdateKeepsPreviousIndexOnEmbedderFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A() {}\n")
	writeFile(t, filepath.Join(root, "b.go"), "package b\n\nfunc B() {}\n")

	if _, err := Index(root, "m", &fakeEmbedder{dim: 3}); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	// Меняем a.go и удаляем b.go; эмбеддер падает — ни правка, ни удаление
	// не должны примениться.
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A2() {}\n")
	if err := os.Remove(filepath.Join(root, "b.go")); err != nil {
		t.Fatalf("remove b.go: %v", err)
	}

	if _, err := Update(root, "m", &failEmbedder{ok: 0}); err == nil {
		t.Fatal("Update() expected error from failing embedder, got nil")
	}

	store, err := Open(indexPath(mustAbs(t, root)), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("index has %d files after failed update, want previous 2", len(files))
	}
	if _, ok := files["b.go"]; !ok {
		t.Error("b.go must remain in the index after failed update")
	}
}

func TestIndexSkipsCacheFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc A() {}\n")
	writeFile(t, filepath.Join(root, ".phpunit.result.cache"), "{\"x\":1}\n")

	if _, err := Index(root, "m", &fakeEmbedder{dim: 3}); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	store, err := Open(indexPath(mustAbs(t, root)), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	if _, ok := files[".phpunit.result.cache"]; ok {
		t.Error("cache file must not be indexed")
	}
}

func TestIndexSkipsHiddenDirs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {}\n")
	writeFile(t, filepath.Join(root, ".idea", "module.xml"), "<module/>\n")
	writeFile(t, filepath.Join(root, ".vscode", "settings.json"), "{}\n")

	if _, err := Index(root, "m", &fakeEmbedder{dim: 3}); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	store, err := Open(indexPath(mustAbs(t, root)), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	for _, hidden := range []string{".idea/module.xml", ".vscode/settings.json"} {
		if _, ok := files[hidden]; ok {
			t.Errorf("%s must not be indexed (hidden directory)", hidden)
		}
	}
	if _, ok := files["main.go"]; !ok {
		t.Error("main.go must be indexed")
	}
}

func TestIndexSkipsEnvFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {}\n")
	writeFile(t, filepath.Join(root, ".env"), "SECRET=abc\n")
	writeFile(t, filepath.Join(root, ".env.test"), "TOKEN=xyz\n")
	writeFile(t, filepath.Join(root, ".env.local"), "PASS=qwerty\n")

	if _, err := Index(root, "m", &fakeEmbedder{dim: 3}); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	store, err := Open(indexPath(mustAbs(t, root)), embeddingsPath())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	defer func() { _ = store.Close() }()

	files, err := store.Files()
	if err != nil {
		t.Fatalf("Files() error: %v", err)
	}
	for _, env := range []string{".env", ".env.test", ".env.local"} {
		if _, ok := files[env]; ok {
			t.Errorf("%s must not be indexed (env file)", env)
		}
	}
	if _, ok := files["main.go"]; !ok {
		t.Error("main.go must be indexed")
	}
}
