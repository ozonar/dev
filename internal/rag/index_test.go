package rag

import (
	"crypto/sha256"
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
