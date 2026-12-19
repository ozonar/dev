package embed

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newTestServer поднимает заглушку /v1/embeddings с заданным обработчиком.
func newTestServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := &Client{Endpoint: srv.URL, Model: "test-model", HTTP: srv.Client()}
	return srv, c
}

func TestEmbedBatchOrdersByIndex(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		// Отдаём data в обратном порядке, чтобы проверить сортировку по index.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 1, "embedding": []float32{0, 1}},
				{"index": 0, "embedding": []float32{1, 0}},
			},
		})
	})

	vecs, err := c.EmbedBatch([]string{"a", "b"})
	if err != nil {
		t.Fatalf("EmbedBatch() error: %v", err)
	}
	if len(vecs) != 2 {
		t.Fatalf("EmbedBatch() returned %d vectors, want 2", len(vecs))
	}
	if vecs[0][0] != 1 || vecs[0][1] != 0 {
		t.Errorf("vecs[0] = %v, want [1 0]", vecs[0])
	}
	if vecs[1][0] != 0 || vecs[1][1] != 1 {
		t.Errorf("vecs[1] = %v, want [0 1]", vecs[1])
	}
}

func TestEmbedSendsAuthHeaderWhenTokenSet(t *testing.T) {
	var gotAuth string
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": []float32{1}}},
		})
	})
	c.Token = "secret"

	if _, err := c.Embed("x"); err != nil {
		t.Fatalf("Embed() error: %v", err)
	}
	if gotAuth != "Bearer secret" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer secret")
	}
}

func TestEmbedOmitsAuthHeaderWithoutToken(t *testing.T) {
	var hadAuth bool
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, hadAuth = r.Header["Authorization"]
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": []float32{1}}},
		})
	})

	if _, err := c.Embed("x"); err != nil {
		t.Fatalf("Embed() error: %v", err)
	}
	if hadAuth {
		t.Error("Authorization header must be absent when token is empty")
	}
}

func TestEmbedBatchCountMismatch(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": []float32{1}}},
		})
	})

	if _, err := c.EmbedBatch([]string{"a", "b"}); err == nil {
		t.Error("EmbedBatch() expected error on count mismatch, got nil")
	}
}

func TestEmbedBatchAPIError(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"message": "bad model"},
		})
	})

	if _, err := c.EmbedBatch([]string{"a"}); err == nil {
		t.Error("EmbedBatch() expected API error, got nil")
	}
}

func TestEmbedBatchReportsHTTPStatus(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	_, err := c.EmbedBatch([]string{"a"})
	if err == nil {
		t.Fatal("EmbedBatch() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Errorf("error %q does not mention HTTP status", err.Error())
	}
}

func TestEmbedBatchReportsErrorDetail(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
	})

	_, err := c.EmbedBatch([]string{"a"})
	if err == nil {
		t.Fatal("EmbedBatch() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "model not found") {
		t.Errorf("error %q must mention both status and API reason", err.Error())
	}
}

func TestEmbedBatchReportsRawBodyWhenNotJSON(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream unavailable"))
	})

	_, err := c.EmbedBatch([]string{"a"})
	if err == nil {
		t.Fatal("EmbedBatch() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "upstream unavailable") {
		t.Errorf("error %q must include the raw response body", err.Error())
	}
}

func TestEmbedBatchIgnoresNullError(t *testing.T) {
	_, c := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data":  []map[string]any{{"index": 0, "embedding": []float32{1, 2}}},
			"error": nil,
		})
	})

	vecs, err := c.EmbedBatch([]string{"a"})
	if err != nil {
		t.Fatalf("EmbedBatch() error: %v", err)
	}
	if len(vecs) != 1 {
		t.Errorf("EmbedBatch() = %d vectors, want 1", len(vecs))
	}
}

func TestEmbedBatchEmptyInput(t *testing.T) {
	c := &Client{Endpoint: "http://unused", Model: "m"}
	vecs, err := c.EmbedBatch(nil)
	if err != nil {
		t.Fatalf("EmbedBatch(nil) error: %v", err)
	}
	if vecs != nil {
		t.Errorf("EmbedBatch(nil) = %v, want nil", vecs)
	}
}
