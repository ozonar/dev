package ai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestChat_SendsIdentityHeaders проверяет, что запрос к API содержит
// заголовки идентификации приложения для OpenRouter.
func TestChat_SendsIdentityHeaders(t *testing.T) {
	var title, userID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		title = r.Header.Get(headerOpenRouterTitle)
		userID = r.Header.Get(headerClientUserID)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]any{"content": "OK"}},
			},
		})
	}))
	defer srv.Close()

	cfg := &Config{Endpoint: srv.URL, Token: "test-token", Model: "test-model"}
	if _, err := NewClient(cfg).Chat([]HistoryEntry{{Role: "user", Content: "ping"}}, 0); err != nil {
		t.Fatalf("Chat() error: %v", err)
	}
	if title != clientIdentity {
		t.Errorf("%s = %q, want %q", headerOpenRouterTitle, title, clientIdentity)
	}
	if userID != clientIdentity {
		t.Errorf("%s = %q, want %q", headerClientUserID, userID, clientIdentity)
	}
}
