package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestChatTools_ParsesToolCalls проверяет разбор ответа модели с запросом
// вызова инструментов: идентификатор, имя и аргументы должны переноситься
// в ToolCall без потерь.
func TestChatTools_ParsesToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{
					"content": "",
					"tool_calls": []any{
						map[string]any{
							"id":   "call_1",
							"type": "function",
							"function": map[string]any{
								"name":      "grep",
								"arguments": `{"pattern":"Foo"}`,
							},
						},
					},
				}},
			},
		})
	}))
	defer srv.Close()

	cfg := &Config{Endpoint: srv.URL, Token: "test-token", Model: "test-model"}
	res, err := NewClient(cfg).ChatTools([]HistoryEntry{{Role: "user", Content: "найди Foo"}}, nil, 0)
	if err != nil {
		t.Fatalf("ChatTools() error: %v", err)
	}
	if len(res.ToolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(res.ToolCalls))
	}
	tc := res.ToolCalls[0]
	if tc.ID != "call_1" || tc.Name != "grep" || tc.Arguments != `{"pattern":"Foo"}` {
		t.Errorf("unexpected tool call: %+v", tc)
	}
}

// TestChatTools_SendsTools проверяет, что описания инструментов попадают
// в запрос в формате OpenAI (type=function, function.name).
func TestChatTools_SendsTools(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "готово"}},
			},
		})
	}))
	defer srv.Close()

	specs := []ToolSpec{{
		Name:        "glob",
		Description: "Find files by pattern",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	}}
	cfg := &Config{Endpoint: srv.URL, Token: "test-token", Model: "test-model"}
	if _, err := NewClient(cfg).ChatTools([]HistoryEntry{{Role: "user", Content: "x"}}, specs, 0); err != nil {
		t.Fatalf("ChatTools() error: %v", err)
	}

	var req struct {
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("request body must be valid JSON: %v", err)
	}
	if len(req.Tools) != 1 {
		t.Fatalf("expected 1 tool in request, got %d", len(req.Tools))
	}
	if req.Tools[0].Type != "function" || req.Tools[0].Function.Name != "glob" {
		t.Errorf("unexpected tool spec in request: %+v", req.Tools[0])
	}
}

// TestChatTools_TextAnswer проверяет, что текстовый ответ без вызовов
// инструментов корректно возвращается как финальный.
func TestChatTools_TextAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "ответ по коду"}},
			},
		})
	}))
	defer srv.Close()

	cfg := &Config{Endpoint: srv.URL, Token: "test-token", Model: "test-model"}
	res, err := NewClient(cfg).ChatTools([]HistoryEntry{{Role: "user", Content: "x"}}, nil, 0)
	if err != nil {
		t.Fatalf("ChatTools() error: %v", err)
	}
	if res.Content != "ответ по коду" {
		t.Errorf("Content = %q, want %q", res.Content, "ответ по коду")
	}
	if len(res.ToolCalls) != 0 {
		t.Errorf("expected no tool calls, got %d", len(res.ToolCalls))
	}
}

// TestToChatMessages_ToolFields проверяет перенос полей инструментов из
// истории диалога в сообщения API.
func TestToChatMessages_ToolFields(t *testing.T) {
	history := []HistoryEntry{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Name: "read", Arguments: `{"path":"a.go"}`}}},
		{Role: "tool", ToolCallID: "c1", Name: "read", Content: "package a"},
	}
	msgs := toChatMessages(history)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if len(msgs[0].ToolCalls) != 1 {
		t.Fatalf("assistant message must carry tool calls")
	}
	if msgs[0].ToolCalls[0].Type != "function" || msgs[0].ToolCalls[0].Function.Name != "read" {
		t.Errorf("unexpected assistant tool call: %+v", msgs[0].ToolCalls[0])
	}
	if msgs[1].ToolCallID != "c1" || msgs[1].Name != "read" {
		t.Errorf("tool message must carry tool_call_id and name: %+v", msgs[1])
	}
}

// TestHasAPIError проверяет, что "error": null не считается ошибкой API,
// а строка и объект — считаются.
func TestHasAPIError(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{"empty", ``, false},
		{"null", `null`, false},
		{"padded null", ` null `, false},
		{"string", `"boom"`, true},
		{"object", `{"message":"boom"}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasAPIError(json.RawMessage(tt.raw)); got != tt.want {
				t.Errorf("hasAPIError(%s) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

// TestToChatTools_Empty проверяет, что без инструментов поле tools не
// заполняется (остаётся nil, чтобы не попасть в JSON).
func TestToChatTools_Empty(t *testing.T) {
	if got := toChatTools(nil); got != nil {
		t.Errorf("expected nil tools for empty specs, got %+v", got)
	}
}
