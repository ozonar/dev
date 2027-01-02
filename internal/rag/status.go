package rag

import (
	"os"
	"path/filepath"
	"strconv"
)

// Status описывает состояние индекса проекта.
type Status struct {
	Root      string
	Model     string
	Files     int
	Chunks    int
	IndexedAt int64
	Exists    bool
}

// GetStatus возвращает состояние индекса проекта с корнем root. Отсутствие
// индекса — не ошибка: Exists остаётся false.
func GetStatus(path string) (Status, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Status{}, err
	}
	// Недоступная цель не мешает показать статус: индекс мог остаться от
	// прежнего запуска, а ключом каталога служит сам путь.
	key, err := indexKeyFor(abs)
	if err != nil {
		key = abs
	}
	st := Status{Root: abs}
	if _, err := os.Stat(indexPath(key)); err != nil {
		return st, nil
	}
	store, err := Open(indexPath(key), embeddingsPath())
	if err != nil {
		return Status{}, err
	}
	defer func() { _ = store.Close() }()

	st.Exists = true
	if st.Model, err = store.Meta("embed_model"); err != nil {
		return Status{}, err
	}
	if v, err := store.Meta("indexed_at"); err != nil {
		return Status{}, err
	} else if v != "" {
		st.IndexedAt, _ = strconv.ParseInt(v, 10, 64)
	}
	if st.Files, st.Chunks, err = store.Counts(); err != nil {
		return Status{}, err
	}
	return st, nil
}

// Clear удаляет индекс цели вместе с его каталогом. Общий кэш эмбеддингов
// не трогается: он переиспользуется другими индексами.
func Clear(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	// Недоступная цель не мешает очистке: ключом каталога служит сам путь.
	key, err := indexKeyFor(abs)
	if err != nil {
		key = abs
	}
	return os.RemoveAll(filepath.Dir(indexPath(key)))
}
