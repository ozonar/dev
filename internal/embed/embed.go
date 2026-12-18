package embed

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"dev/internal/i18n"
)

// httpTimeout — таймаут запроса эмбеддинга. Индексация шлёт батчи,
// поэтому таймаут задан с запасом.
const httpTimeout = 60 * time.Second

// embedRequest — тело запроса к /v1/embeddings.
type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// embedResponse — ответ API эмбеддингов.
type embedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
	Error json.RawMessage `json:"error,omitempty"`
}

// Client — HTTP-клиент к OpenAI-совместимому API эмбеддингов.
type Client struct {
	Endpoint string
	Token    string
	Model    string
	HTTP     *http.Client
}

// NewClient создаёт клиента из конфигурации.
func NewClient(cfg *Config) *Client {
	return &Client{
		Endpoint: cfg.Endpoint,
		Token:    cfg.Token,
		Model:    cfg.Model,
		HTTP:     &http.Client{Timeout: httpTimeout},
	}
}

// Embed возвращает вектор для одного текста.
func (c *Client) Embed(text string) ([]float32, error) {
	vecs, err := c.EmbedBatch([]string{text})
	if err != nil {
		return nil, err
	}
	return vecs[0], nil
}

// EmbedBatch возвращает векторы для набора текстов. Порядок результата
// соответствует порядку входа: ответ API раскладывается по полю index.
func (c *Client) EmbedBatch(texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}

	body, err := json.Marshal(embedRequest{Model: c.Model, Input: texts})
	if err != nil {
		return nil, fmt.Errorf(i18n.T("failed to marshal embeddings request: %w"), err)
	}

	req, err := http.NewRequest(http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf(i18n.T("failed to create embeddings request: %w"), err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("embeddings request failed: %w"), err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("failed to read embeddings response: %w"), err)
	}

	// Статус проверяется до разбора тела: при ошибке (например, 404 на
	// неверном endpoint) сервер может вернуть HTML, и разбор JSON лишь
	// запутал бы причину.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf(i18n.T("embeddings API returned status %d"), resp.StatusCode)
	}

	var parsed embedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf(i18n.T("unparsable embeddings response: %w"), err)
	}
	if len(parsed.Error) > 0 && !bytes.Equal(bytes.TrimSpace(parsed.Error), []byte("null")) {
		return nil, fmt.Errorf(i18n.T("embeddings API error: %s"), strings.TrimSpace(string(parsed.Error)))
	}
	if len(parsed.Data) != len(texts) {
		return nil, fmt.Errorf(i18n.T("embeddings count mismatch: got %d, want %d"), len(parsed.Data), len(texts))
	}

	vecs := make([][]float32, len(texts))
	for _, d := range parsed.Data {
		if d.Index < 0 || d.Index >= len(texts) {
			return nil, fmt.Errorf(i18n.T("embeddings index out of range: %d"), d.Index)
		}
		vecs[d.Index] = d.Embedding
	}
	return vecs, nil
}
