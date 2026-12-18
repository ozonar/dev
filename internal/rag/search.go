package rag

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"

	"dev/internal/i18n"
)

// Result — найденный фрагмент кода.
type Result struct {
	Path      string
	StartLine int
	EndLine   int
	Score     float64
	Content   string
}

// Search находит topK ближайших к запросу чанков по косинусной близости.
// Вектор запроса вычисляет вызывающая сторона; его размерность должна
// совпадать с моделью индекса — иначе вернётся ошибка, а не неверный результат.
func Search(root, model string, queryVec []float32, topK int) ([]Result, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	store, err := Open(indexPath(abs), embeddingsPath())
	if err != nil {
		return nil, err
	}
	defer func() { _ = store.Close() }()

	chunks, err := store.Chunks()
	if err != nil {
		return nil, err
	}
	if len(chunks) == 0 {
		return nil, nil
	}

	hashes := make([]string, 0, len(chunks))
	seen := make(map[string]bool, len(chunks))
	for _, ch := range chunks {
		if !seen[ch.ContentHash] {
			seen[ch.ContentHash] = true
			hashes = append(hashes, ch.ContentHash)
		}
	}
	vecs, err := store.GetEmbeddings(model, hashes)
	if err != nil {
		return nil, err
	}

	results := make([]Result, 0, len(chunks))
	for _, ch := range chunks {
		v, ok := vecs[ch.ContentHash]
		if !ok {
			continue
		}
		if len(v) != len(queryVec) {
			return nil, fmt.Errorf(i18n.T("embedding dimension mismatch: index has %d, query has %d (model changed?)"),
				len(v), len(queryVec))
		}
		results = append(results, Result{
			Path:      ch.Path,
			StartLine: ch.StartLine,
			EndLine:   ch.EndLine,
			Score:     cosine(queryVec, v),
			Content:   ch.Content,
		})
	}
	sort.Slice(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	if topK > 0 && len(results) > topK {
		results = results[:topK]
	}
	return results, nil
}

// cosine возвращает косинусную близость двух векторов. Для нулевых векторов
// возвращается 0, чтобы не делить на ноль.
func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
