// Package embed предоставляет клиент к OpenAI-совместимому API эмбеддингов
// (/v1/embeddings). Используется RAG-индексом для получения векторов кода
// и поисковых запросов.
package embed

import (
	"errors"

	"dev/internal/i18n"
	"dev/internal/selfconfig"
)

// Config хранит параметры подключения к сервису эмбеддингов.
// Endpoint задаётся явно: он не совпадает с LLM_ENDPOINT, где указан полный
// путь chat-метода. Token при отсутствии наследуется от LLM_TOKEN — один
// провайдер обычно использует один токен. Model отдельная и обязательная:
// chat-модель не является моделью эмбеддингов.
type Config struct {
	Endpoint string
	Token    string
	Model    string
}

// complete сообщает, что заданы обязательные параметры: endpoint и модель.
// Токен необязателен — локальные серверы (например, Ollama) работают без него.
func (c *Config) complete() bool {
	return c.Endpoint != "" && c.Model != ""
}

// LoadConfig загружает параметры эмбеддингов из конфига и окружения.
// EMBED_TOKEN при отсутствии наследуется от LLM_TOKEN (общий провайдер).
func LoadConfig() (*Config, error) {
	cfg := &Config{
		Endpoint: selfconfig.Value(selfconfig.KeyEmbedEndpoint),
		Token:    selfconfig.Value(selfconfig.KeyEmbedToken),
		Model:    selfconfig.Value(selfconfig.KeyEmbedModel),
	}
	if cfg.Token == "" {
		cfg.Token = selfconfig.Value(selfconfig.KeyLLMToken)
	}
	if !cfg.complete() {
		return nil, errors.New(i18n.T("embeddings are not configured: set EMBED_ENDPOINT and EMBED_MODEL in the dev config (dev self-config)"))
	}
	return cfg, nil
}
