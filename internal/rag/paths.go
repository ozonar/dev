package rag

import (
	"path/filepath"

	"dev/internal/selfconfig"
)

// Dir возвращает каталог индексов и общего кэша эмбеддингов. Каталог лежит
// рядом с активным конфигом, как и кэш рецептов.
func Dir() string {
	return filepath.Join(selfconfig.Dir(), "rag")
}

// indexPath возвращает путь к индексу цели с ключом key. Каждая цель имеет
// свой индекс; имя каталога — хэш ключа, поэтому разные цели не смешиваются.
// Ключом каталога служит его абсолютный путь, ключом документа — частичный
// хэш его содержимого.
func indexPath(key string) string {
	return filepath.Join(Dir(), hashBytes([]byte(key))[:16], "index.db")
}

// embeddingsPath возвращает путь к общему кэшу эмбеддингов.
func embeddingsPath() string {
	return filepath.Join(Dir(), "embeddings.db")
}
