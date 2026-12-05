package lessons

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

// conceptEmbedder embeds by meaning, as far as a test needs one: each word of a concept table is a dimension of its concept, so
// "ship" and "release" land together while sharing no letters. Words outside the table have a dimension each.
type conceptEmbedder struct {
	mu    sync.Mutex
	calls int
	texts int
	fail  error
}

var concepts = map[string]int{
	"ship": 0, "release": 0, "publish": 0, "deploy": 0,
	"database": 1, "postgres": 1, "sql": 1, "migration": 1,
	"flaky": 2, "intermittent": 2, "race": 2,
}

func (c *conceptEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.texts += len(texts)
	if c.fail != nil {
		return nil, c.fail
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, 64)
		v[63] = 0.05 // never a zero vector
		for _, w := range strings.FieldsFunc(strings.ToLower(t), func(r rune) bool { return r < 'a' || r > 'z' }) {
			if d, ok := concepts[w]; ok {
				v[d] += 1
			} else {
				v[3+int(w[0]-'a')]++
			}
		}
		out[i] = v
	}
	return out, nil
}

// lengthReranker prefers the shortest document that names the query's first word: a second stage that orders differently from the
// first.
type lengthReranker struct {
	calls int
	fail  error
}

func (l *lengthReranker) Rerank(_ context.Context, query string, docs []string) ([]float64, error) {
	l.calls++
	if l.fail != nil {
		return nil, l.fail
	}
	first := strings.Fields(strings.ToLower(query))[0]
	out := make([]float64, len(docs))
	for i, d := range docs {
		out[i] = 1 / float64(1+len(d))
		if strings.Contains(strings.ToLower(d), first) {
			out[i] += 1
		}
	}
	return out, nil
}

func memoryDocs() []Doc {
	return []Doc{
		{Kind: "note", Label: "project", Text: "Release with make dist; the tag is pushed by CI"},
		{Kind: "note", Label: "user", Text: "The person prefers tabs over spaces in Go files"},
		{Kind: "lesson", Label: "pitfall", Text: "Run the postgres migration before the integration tests"},
		{Kind: "note", Label: "session", Text: "The flaky test in api/auth is a race on the token cache"},
	}
}

// Without an embedder a search ranks by keyword: a note that has the query's words is found, one that says the same in other words
// is not, and nothing matching is no hit.
func TestSearchByKeyword(t *testing.T) {
	ctx := context.Background()
	hits, info, err := Search(ctx, "integration tests migration", memoryDocs(), SearchOptions{})
	if err != nil || info.Semantic || info.Reranked || info.Fallback != "" {
		t.Fatalf("err %v info %+v", err, info)
	}
	if len(hits) == 0 || hits[0].Label != "pitfall" {
		t.Fatalf("the keyword match is not first: %+v", hits)
	}
	if hits, _, _ := Search(ctx, "how do we ship", memoryDocs(), SearchOptions{}); len(hits) != 0 {
		t.Errorf("a keyword search found a note by meaning: %+v", hits)
	}
	if hits, _, _ := Search(ctx, "", memoryDocs(), SearchOptions{}); hits != nil {
		t.Errorf("an empty query found %+v", hits)
	}
	// the words of a coding agent's trade count in a search, though a lesson's keywords leave them out
	if hits, _, _ := Search(ctx, "test", memoryDocs(), SearchOptions{}); len(hits) == 0 {
		t.Errorf("a query of one trade word found nothing")
	}
}

// With an embedder, a note that says the same thing in other words is found by meaning and ranked above the rest; the vectors of
// documents are kept in the cache, so a second search embeds the query alone.
func TestSearchByMeaning(t *testing.T) {
	ctx := context.Background()
	emb, cache := &conceptEmbedder{}, &VecCache{}
	hits, info, err := Search(ctx, "how do we ship", memoryDocs(), SearchOptions{Emb: emb, Cache: cache})
	if err != nil || !info.Semantic || info.Fallback != "" {
		t.Fatalf("err %v info %+v", err, info)
	}
	if len(hits) == 0 || !strings.HasPrefix(hits[0].Text, "Release") {
		t.Fatalf("the note about releasing is not first: %+v", hits)
	}
	if cache.Len() != len(memoryDocs()) {
		t.Errorf("the cache keeps %d vectors", cache.Len())
	}
	before := emb.texts
	if _, _, err := Search(ctx, "database setup", memoryDocs(), SearchOptions{Emb: emb, Cache: cache}); err != nil {
		t.Fatal(err)
	}
	if got := emb.texts - before; got != 1 {
		t.Errorf("a second search embedded %d texts, want the query alone", got)
	}
	// a lesson's own vector of the query's length is used as it is
	v := make([]float32, 64)
	v[1] = 1
	docs := []Doc{{Kind: "lesson", Label: "strategy", Text: "unrelated words", Vec: v}}
	hits, _, _ = Search(ctx, "postgres", docs, SearchOptions{Emb: emb})
	if len(hits) != 1 {
		t.Errorf("the lesson's own vector was not used: %+v", hits)
	}
}

// A reranker orders the best candidates again, and the search keeps K.
func TestSearchReranks(t *testing.T) {
	ctx := context.Background()
	rr := &lengthReranker{}
	docs := []Doc{
		{Kind: "note", Label: "user", Text: "release notes are written by hand in CHANGELOG.md, one entry per change, newest first"},
		{Kind: "note", Label: "project", Text: "release: make dist"},
		{Kind: "note", Label: "session", Text: "nothing about it"},
	}
	hits, info, err := Search(ctx, "release notes", docs, SearchOptions{RR: rr, K: 1})
	if err != nil || !info.Reranked || rr.calls != 1 {
		t.Fatalf("err %v info %+v calls %d", err, info, rr.calls)
	}
	if len(hits) != 1 || hits[0].Label != "project" {
		t.Errorf("the reranker's choice is not kept: %+v", hits)
	}
	// without it the keyword cover decides: the note with both words
	hits, _, _ = Search(ctx, "release notes", docs, SearchOptions{K: 1})
	if len(hits) != 1 || hits[0].Label != "user" {
		t.Errorf("keyword order: %+v", hits)
	}
}

// An embeddings or rerank endpoint that fails does not fail the search: it falls back to the stage before and says why.
func TestSearchFallsBack(t *testing.T) {
	ctx := context.Background()
	emb := &conceptEmbedder{fail: errors.New("502 bad gateway")}
	rr := &lengthReranker{fail: errors.New("timeout")}
	hits, info, err := Search(ctx, "integration tests migration", memoryDocs(), SearchOptions{Emb: emb, RR: rr})
	if err != nil {
		t.Fatal(err)
	}
	if info.Semantic || info.Reranked || !strings.Contains(info.Fallback, "502 bad gateway") || !strings.Contains(info.Fallback, "timeout") {
		t.Errorf("info %+v", info)
	}
	if len(hits) == 0 || hits[0].Label != "pitfall" {
		t.Errorf("the keyword hits are not kept: %+v", hits)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := Search(cctx, "anything", memoryDocs(), SearchOptions{Emb: &conceptEmbedder{}}); err == nil {
		t.Error("a cancelled search did not say so")
	}
}

// The cache is bounded and keeps vectors by text and length.
func TestVecCache(t *testing.T) {
	var nilCache *VecCache
	nilCache.put("a", []float32{1})
	if nilCache.get("a", 1) != nil || nilCache.Len() != 0 {
		t.Error("a nil cache kept something")
	}
	c := &VecCache{}
	c.put("a", []float32{1, 0})
	if c.get("a", 2) == nil || c.get("a", 3) != nil || c.get("b", 2) != nil {
		t.Error("lookup by text and length")
	}
	for i := range MaxCachedVectors + 1 {
		c.put(strings.Repeat("x", i+2), []float32{1})
	}
	if c.Len() > MaxCachedVectors {
		t.Errorf("the cache holds %d", c.Len())
	}
}
