package lessons

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

// An answer that reports tokens and no usage.cost is charged at the model's price when one was given (SetPrice), and counts
// nothing without one; a cost the endpoint reports, zero included, is what counts.
func TestUsageWithoutAReportedCostIsPricedOnlyAtAKnownPrice(t *testing.T) {
	var report any // the usage.cost of the next answer; nil leaves it out
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		usage := map[string]any{"prompt_tokens": 2000, "total_tokens": 2000}
		if report != nil {
			usage["cost"] = report
		}
		if r.URL.Path == "/rerank" {
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"index": 0, "relevance_score": 1}}, "usage": usage})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"index": 0, "embedding": []float32{1}}}, "usage": usage})
	}))
	defer srv.Close()
	for _, c := range []struct {
		name   string
		price  float64
		report any
		want   float64
	}{
		{"priced", 0.5, nil, 2000 * 0.5 / 1e6},
		{"no price known", 0, nil, 0},
		{"reported", 0.5, 0.25, 0.25},
		{"reported free", 0.5, 0.0, 0},
	} {
		report = c.report
		e := NewHTTPEmbedder(srv.URL, "", "acme/embed", nil, srv.Client()).SetPrice(c.price)
		if _, err := e.Embed(context.Background(), []string{"a"}); err != nil {
			t.Fatal(err)
		}
		r := NewHTTPReranker(srv.URL, "", "acme/rerank", nil, srv.Client()).SetPrice(c.price)
		if _, err := r.Rerank(context.Background(), "q", []string{"a"}); err != nil {
			t.Fatal(err)
		}
		if got := e.TakeUsage().Cost; math.Abs(got-c.want) > 1e-12 {
			t.Errorf("%s: embeddings cost %v, want %v", c.name, got, c.want)
		}
		if got := r.TakeUsage().Cost; math.Abs(got-c.want) > 1e-12 {
			t.Errorf("%s: rerank cost %v, want %v", c.name, got, c.want)
		}
	}
}
