package rag

import (
	"path/filepath"
	"testing"
)

func TestSearchReturnsClosestChunk(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.go"), "package a\n\nfunc Alpha() {}\n")
	writeFile(t, filepath.Join(root, "b.go"), "package b\n\nfunc Beta() {}\n")

	emb := &fakeEmbedder{dim: 4}
	if _, err := Index(root, "m", emb); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	// Вектор запроса совпадает с содержимым чанка a.go.
	target := "package a\n\nfunc Alpha() {}"
	vecs, err := emb.EmbedBatch([]string{target})
	if err != nil {
		t.Fatalf("EmbedBatch() error: %v", err)
	}

	results, err := Search(root, "m", vecs[0], 2)
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if len(results) == 0 {
		t.Fatal("Search() returned no results")
	}
	if results[0].Path != "a.go" {
		t.Errorf("top result = %q, want a.go", results[0].Path)
	}
}

func TestSearchEmptyIndex(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "empty.txt"), "\n\n")

	emb := &fakeEmbedder{dim: 4}
	if _, err := Index(root, "m", emb); err != nil {
		t.Fatalf("Index() error: %v", err)
	}

	results, err := Search(root, "m", []float32{1, 0, 0, 0}, 3)
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("Search() = %d results, want 0", len(results))
	}
}
