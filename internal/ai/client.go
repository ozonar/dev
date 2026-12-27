package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"unicode/utf8"

	"dev/internal/i18n"
)

// maxChatAttempts — число попыток запроса к LLM при временных сбоях.
const maxChatAttempts = 3

// Таймауты curl-запроса к LLM (в секундах). connect-timeout ограничивает
// установление соединения, max-time — весь запрос.
const (
	curlConnectTimeout = 10
	curlMaxTime        = 1800
)

// chatRequest — запрос к OpenAI-совместимому API.
type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	Tools       []chatTool    `json:"tools,omitempty"`
}

// chatResponse — ответ API.
type chatResponse struct {
	Choices []struct {
		Message struct {
			Content   string         `json:"content"`
			ToolCalls []chatToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Error json.RawMessage `json:"error,omitempty"`
}

// Client — HTTP-клиент к OpenAI-совместимому API. Единственный владелец
// формата запроса/ответа; используется диалогом (dev ai), код-ревью
// (dev review), прод-отчётами (prod llm) и поиском (dev search).
type Client struct {
	Endpoint string
	Token    string
	Model    string
}

// NewClient создаёт клиента из конфигурации.
func NewClient(cfg *Config) *Client {
	return &Client{Endpoint: cfg.Endpoint, Token: cfg.Token, Model: cfg.Model}
}

// Chat отправляет историю сообщений и возвращает текстовый ответ модели.
// Временные сбои (непарсируемый ответ, API-ошибка, пустой ответ)
// обрабатываются авторетраем — до 3 попыток. Ошибка транспорта (сбой curl)
// возвращается сразу: повтор запроса её не исправит.
func (c *Client) Chat(history []HistoryEntry, temperature float64) (string, error) {
	return c.chat(history, temperature, 0)
}

// ChatMinLength — как Chat, но ответ короче minRunes символов считается сбоем
// и повторяется. Длина задаётся в символах (рунах), чтобы порог одинаково
// работал для всех языков.
func (c *Client) ChatMinLength(history []HistoryEntry, temperature float64, minRunes int) (string, error) {
	return c.chat(history, temperature, minRunes)
}

func (c *Client) chat(history []HistoryEntry, temperature float64, minRunes int) (string, error) {
	resp, err := c.request(toChatMessages(history), nil, temperature, func(r chatResponse) error {
		content := strings.TrimSpace(r.Choices[0].Message.Content)
		if content == "" {
			return errors.New(i18n.T("empty response from API"))
		}
		if n := utf8.RuneCountInString(content); n < minRunes {
			return fmt.Errorf(i18n.T("response is too short: %d characters, minimum is %d"), n, minRunes)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Choices[0].Message.Content), nil
}

// ChatTools отправляет историю с описанием доступных инструментов и
// возвращает ответ модели: текст и/или запрошенные вызовы инструментов.
// Используется агентом поиска (dev search) при нативном function calling.
func (c *Client) ChatTools(history []HistoryEntry, tools []ToolSpec, temperature float64) (ChatResult, error) {
	resp, err := c.request(toChatMessages(history), toChatTools(tools), temperature, func(r chatResponse) error {
		msg := r.Choices[0].Message
		// Пустой ответ без вызовов инструментов бесполезен — считаем сбоем.
		if strings.TrimSpace(msg.Content) == "" && len(msg.ToolCalls) == 0 {
			return errors.New(i18n.T("empty response from API"))
		}
		return nil
	})
	if err != nil {
		return ChatResult{}, err
	}

	msg := resp.Choices[0].Message
	result := ChatResult{Content: strings.TrimSpace(msg.Content)}
	for _, tc := range msg.ToolCalls {
		result.ToolCalls = append(result.ToolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	return result, nil
}

// request выполняет запрос к API с авторетраем временных сбоев. valid
// проверяет разобранный ответ: nil — ответ принят, иначе ошибка считается
// временным сбоем и запрос повторяется. Сбой транспорта (send) возвращается
// сразу как фатальная ошибка.
func (c *Client) request(messages []chatMessage, tools []chatTool, temperature float64, valid func(chatResponse) error) (chatResponse, error) {
	var lastErr error
	for attempt := 0; attempt < maxChatAttempts; attempt++ {
		body, err := json.Marshal(chatRequest{
			Model:       c.Model,
			Messages:    messages,
			Temperature: temperature,
			Tools:       tools,
		})
		if err != nil {
			return chatResponse{}, fmt.Errorf(i18n.T("failed to marshal request: %w"), err)
		}

		raw, err := c.send(body)
		if err != nil {
			return chatResponse{}, err
		}

		var resp chatResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			lastErr = fmt.Errorf(i18n.T("unparsable response: %w\nBody: %s"), err, raw)
			i18n.Red("LLM returned unparsable response (attempt %d/%d)", attempt+1, maxChatAttempts)
			continue
		}

		if hasAPIError(resp.Error) {
			lastErr = fmt.Errorf(i18n.T("API error: %s"), strings.TrimSpace(string(resp.Error)))
			i18n.Red("LLM API error (attempt %d/%d)", attempt+1, maxChatAttempts)
			continue
		}

		if len(resp.Choices) == 0 {
			lastErr = errors.New(i18n.T("empty response from API"))
			i18n.Red("LLM returned empty response (attempt %d/%d)", attempt+1, maxChatAttempts)
			continue
		}

		if err := valid(resp); err != nil {
			lastErr = err
			i18n.Red("LLM returned an unusable response (attempt %d/%d)", attempt+1, maxChatAttempts)
			continue
		}
		return resp, nil
	}

	return chatResponse{}, fmt.Errorf(i18n.T("LLM request failed after %d attempts: %w"), maxChatAttempts, lastErr)
}

// hasAPIError сообщает, содержит ли поле error ответа реальную ошибку.
// "null" (так многие API шлют поле при успехе) ошибкой не считается.
func hasAPIError(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

// Имена заголовков идентификации в запросах к OpenRouter API.
const (
	headerOpenRouterTitle = "X-OpenRouter-Title"
	headerClientUserID    = "X-Client-User-Id"
)

// clientIdentity — значение заголовков идентификации клиента.
const clientIdentity = "dev"

// send выполняет один HTTP-запрос к API через curl и возвращает тело ответа.
func (c *Client) send(body []byte) ([]byte, error) {
	curlCmd := exec.Command("curl", "-s",
		"-k",
		"--connect-timeout", strconv.Itoa(curlConnectTimeout),
		"--max-time", strconv.Itoa(curlMaxTime),
		"-X", "POST",
		c.Endpoint,
		"-H", "Content-Type: application/json",
		"-H", "Authorization: Bearer "+c.Token,
		"-H", headerOpenRouterTitle+": "+clientIdentity,
		"-H", headerClientUserID+": "+clientIdentity,
		"--data-binary", "@-",
	)
	curlCmd.Stdin = bytes.NewReader(body)

	var stdout, stderr bytes.Buffer
	curlCmd.Stdout = &stdout
	curlCmd.Stderr = &stderr

	if err := curlCmd.Run(); err != nil {
		return nil, fmt.Errorf(i18n.T("curl failed: %w\nStderr: %s"), err, stderr.String())
	}
	return stdout.Bytes(), nil
}
