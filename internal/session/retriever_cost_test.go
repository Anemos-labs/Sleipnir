package session_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// An embeddings endpoint that reports tokens and no usage.cost is charged to the session's spend at the price its catalogue
// publishes for the model; with no known price it counts nothing rather than a guess.
func TestEmbeddingsWithoutAReportedCostAreChargedAtTheCataloguePrice(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	repo := newRepo(t)
	const tokens, perM = 1_000_000, 0.5 // each request: one dollar's half
	var requests atomic.Int64
	emb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			fmt.Fprintf(w, `{"data":[{"id":"acme/embed","architecture":{"modality":"text->embeddings"},"pricing":{"prompt":"%g","completion":"0"}}]}`, perM/1e6)
			return
		}
		var req struct{ Input []string }
		if r.URL.Path != "/embeddings" || json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		requests.Add(1)
		var data []map[string]any
		for i := range req.Input {
			data = append(data, map[string]any{"index": i, "embedding": []float32{1, 0, 0}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]any{"prompt_tokens": tokens}})
	}))
	t.Cleanup(emb.Close)
	spend := func(catalogs string) (usd float64, n int64) {
		t.Helper()
		requests.Store(0)
		// A model server of its own for each session, so the second does not read the first one's cache at a lower price.
		srv := mock.New(mock.Config{Engine: mock.EngineConfig{BlockTokens: 16, MinCacheTokens: 64}}, func(c *mock.Call) mock.Reply {
			if assistantTurns(c) == 0 {
				return mock.Reply{ToolCalls: []mock.ToolCall{call("m1", "memory", map[string]any{"action": "search", "query": "how do we ship"})}}
			}
			return mock.Reply{Text: "ok"}
		})
		ts := srv.Start()
		defer ts.Close()
		cfg := config.Defaults()
		cfg.Providers = map[string]config.Provider{"gw": {BaseURL: ts.URL}, "vec": {BaseURL: emb.URL}}
		cfg.Models.Roles = map[string]string{session.EmbedderRole: "vec/acme/embed"}
		s, err := session.New(context.Background(), session.Options{
			Cwd: repo, Root: repo, Home: t.TempDir(), Dir: t.TempDir(), Config: cfg, Offline: true, CatalogDir: catalogs,
			Model: "gw/acme/main", Mode: perm.ModeBypass, NoWeb: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		res, err := s.Run(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		// what a run reports it cost (its closing line, --json, the web's turn) is the session's spend, the memory's search included
		if math.Abs(res.CostUSD-s.Cost()) > 1e-12 {
			t.Errorf("the run reports $%v, the session spent $%v", res.CostUSD, s.Cost())
		}
		return s.Cost(), requests.Load()
	}
	catalogs := t.TempDir() // the endpoint's catalogue, kept as an earlier session kept it
	session.EnrichModel(context.Background(), catalogs, emb.URL, cost.Fallback("acme/embed"))

	unpriced, n0 := spend("")
	priced, n1 := spend(catalogs)
	if n0 == 0 || n1 != n0 {
		t.Fatalf("embeddings requests: %d without a price, %d with one", n0, n1)
	}
	if want := float64(n1) * tokens * perM / 1e6; math.Abs(priced-unpriced-want) > 1e-9 {
		t.Errorf("spend %v with the catalogue's price, %v without: the %d embeddings requests are charged %v, want %v", priced, unpriced, n1, priced-unpriced, want)
	}
}
