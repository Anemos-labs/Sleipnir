package lessons

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A credential inside a note, a turn or a file is withheld from what the embeddings and rerank endpoints are sent (docs/CONFIGURATION.md,
// memory): the rest of the text still goes, so that it can be found by meaning.
func TestCredentialsAreWithheldFromTheEmbeddingsAndRerankEndpoints(t *testing.T) {
	const token = "ghp_" + "Zx9KqT2mWv7LpR4sNa8Yb3Hc6Jd1Fe5Gu0Io"
	note := "deploy with the token " + token + " from the release box"
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if strings.HasSuffix(r.URL.Path, "/rerank") {
			_, _ = io.WriteString(w, `{"results":[{"index":0,"relevance_score":0.5}]}`)
			return
		}
		var req struct{ Input []string }
		_ = json.Unmarshal(b, &req)
		data := make([]map[string]any, len(req.Input))
		for i := range req.Input {
			data[i] = map[string]any{"index": i, "embedding": []float32{1, 0}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()
	if _, err := NewHTTPEmbedder(srv.URL+"/v1", "", "emb", nil, srv.Client()).Embed(context.Background(), []string{note}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewHTTPReranker(srv.URL+"/v1", "", "rr", nil, srv.Client()).Rerank(context.Background(), "where is "+token, []string{note}); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 {
		t.Fatalf("%d requests", len(bodies))
	}
	for i, b := range bodies {
		if strings.Contains(b, token) {
			t.Errorf("request %d carried the credential: %s", i, b)
		}
		if !strings.Contains(b, "from the release box") {
			t.Errorf("request %d lost the rest of the text: %s", i, b)
		}
	}
}
