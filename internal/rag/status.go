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
func GetStatus(root string) (Status, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return Status{}, err
	}
	st := Status{Root: abs}
	if _, err := os.Stat(indexPath(abs)); err != nil {
		return st, nil
	}
	store, err := Open(indexPath(abs), embeddingsPath())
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

// Clear удаляет индекс проекта вместе с его каталогом. Общий кэш эмбеддингов
// не трогается: он переиспользуется другими индексами.
func Clear(root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Dir(indexPath(abs)))
}
