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

// indexPath возвращает путь к индексу проекта с корнем root. Каждый корень
// имеет свой индекс; имя каталога — хэш абсолютного пути корня, поэтому
// запуск из разных папок не смешивает индексы.
func indexPath(root string) string {
	return filepath.Join(Dir(), hashBytes([]byte(root))[:16], "index.db")
}

// embeddingsPath возвращает путь к общему кэшу эмбеддингов.
func embeddingsPath() string {
	return filepath.Join(Dir(), "embeddings.db")
}
