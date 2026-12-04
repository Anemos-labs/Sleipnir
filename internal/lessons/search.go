package lessons

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"

	"github.com/anemos-labs/sleipnir/internal/provider"
)

// A memory search ranks what an agent's memory holds (the memory tool's notes, these lessons, the agent's archived turns) against
// one query. It works in two stages, each optional:
//
//  1. relevance: the keyword cover of the query (the idf weight of the query's content words a document has, over the weight of
//     all of them) and, with an embedder, the cosine of the two embeddings; a document's relevance is the higher of the two, so a
//     note that names the exact command is found even when the vectors drift apart, and one that says the same thing in other
//     words is found by meaning;
//  2. with a reranker, the best candidates of stage 1 are ordered again by the cross-encoder.
//
// An embeddings or rerank endpoint that fails does not fail the search: it falls back to the stage before and says so
// (SearchInfo.Fallback).

// Bounds of a memory search.
const (
	// SearchMinCosine is the cosine below which a document is not about the query by meaning. It is lower than MinSimilarity:
	// a search is asked for, so a weaker match is still worth showing, and the reranker or the reader judges it.
	SearchMinCosine = 0.3
	// SearchRerankPool is the most candidates of stage 1 a reranker orders.
	SearchRerankPool = 24
	// maxDocRunes is how much of a document is embedded or reranked.
	maxDocRunes = 2000
)

// Doc is one thing a memory search can find.
type Doc struct {
	// Kind is what it is ("note", "lesson", "turn"), Label where it is from ("user", "project", "session", "strategy", "t12"):
	// both are shown with the hit.
	Kind, Label string
	Text        string
	// Vec is an embedding the caller already has (a lesson's), unit length; one of another length than the query's (another
	// model's) is not used, and Text is embedded instead.
	Vec []float32
}

// Hit is a document a search found, with its score in the order of the stage that ranked it last.
type Hit struct {
	Doc
	Score float64
}

// SearchOptions are what a search may call and how many hits it keeps.
type SearchOptions struct {
	Emb   Embedder  // nil: by keyword only
	RR    Reranker  // nil: no second stage
	Cache *VecCache // nil: every document without a usable Vec is embedded on every search
	K     int       // hits kept; 0 or less is 8
}

// SearchInfo says how a search ranked its hits.
type SearchInfo struct {
	Semantic bool   // the embeddings took part
	Reranked bool   // the reranker ordered the hits
	Fallback string // why a stage that was asked for did not take part, "" when every one did
}

// Search returns the documents of docs that bear on query, best first, at most o.K. An empty query or no documents is no call.
func Search(ctx context.Context, query string, docs []Doc, o SearchOptions) ([]Hit, SearchInfo, error) {
	var info SearchInfo
	k := o.K
	if k <= 0 {
		k = 8
	}
	query = Clean(query, maxQueryRunes)
	if query == "" || len(docs) == 0 {
		return nil, info, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, info, err
	}
	rel := keywordCover(query, docs)
	if o.Emb != nil {
		cos, err := cosines(ctx, o.Emb, o.Cache, query, docs)
		if err != nil {
			if ctx.Err() != nil {
				return nil, info, ctx.Err()
			}
			info.Fallback = "the embeddings could not be read (" + short(err) + "): ranked by keyword"
		} else {
			info.Semantic = true
			for i, c := range cos {
				if c >= SearchMinCosine && c > rel[i] {
					rel[i] = c
				}
			}
		}
	}
	var hits []Hit
	for i, d := range docs {
		if rel[i] > 0 {
			hits = append(hits, Hit{Doc: d, Score: rel[i]})
		}
	}
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].Score > hits[b].Score })
	hits, reranked, fb, err := RerankHits(ctx, o.RR, query, hits, k)
	if err != nil {
		return nil, info, err
	}
	info.Reranked = reranked
	if fb != "" {
		info.Fallback = joinFallback(info.Fallback, fb)
	}
	return hits[:min(k, len(hits))], info, nil
}

// RerankHits is a search's second stage: with a reranker and more than one hit, the best hits of the first stage (a pool of
// between k and SearchRerankPool of them) are ordered again by rr's scores and the pool replaces hits. A reranker that fails
// leaves hits as they are and says why in fallback; err is set only when ctx ended. A nil rr changes nothing.
func RerankHits(ctx context.Context, rr Reranker, query string, hits []Hit, k int) (out []Hit, reranked bool, fallback string, err error) {
	if k <= 0 {
		k = 8
	}
	if rr == nil || len(hits) <= 1 {
		return hits, false, "", nil
	}
	pool := hits[:min(len(hits), max(k, min(3*k, SearchRerankPool)))]
	texts := make([]string, len(pool))
	for i, h := range pool {
		texts[i] = Clean(h.Text, maxDocRunes)
	}
	scores, rerr := rr.Rerank(ctx, query, texts)
	switch {
	case rerr == nil && len(scores) == len(pool):
		ranked := make([]Hit, len(pool))
		copy(ranked, pool)
		for i := range ranked {
			ranked[i].Score = scores[i]
		}
		sort.SliceStable(ranked, func(a, b int) bool { return ranked[a].Score > ranked[b].Score })
		return ranked, true, "", nil
	case ctx.Err() != nil:
		return nil, false, "", ctx.Err()
	case rerr == nil:
		return hits, false, fmt.Sprintf("the reranker answered %d scores for %d documents: not reranked", len(scores), len(pool)), nil
	default:
		return hits, false, "the reranker could not be read (" + short(rerr) + "): not reranked", nil
	}
}

// joinFallback adds b to the fallback note a.
func joinFallback(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// short is an endpoint's error as a search tells it: one line, bounded.
func short(err error) string { return provider.SanitizeText(err.Error(), 160) }

// keywordCover is, for each document, the share of the query's content words it has, each word weighted by its rarity among the
// documents (BM25's inverse document frequency): 1 when it has them all, 0 when it has none.
func keywordCover(query string, docs []Doc) []float64 {
	out := make([]float64, len(docs))
	// A search keeps the words of a coding agent's trade ("test", "build"): they are what a query about a note is often about.
	q := termsWithout(query, functionWords)
	if len(q) == 0 {
		return out
	}
	sets := make([]map[string]bool, len(docs))
	df := map[string]int{}
	for i, d := range docs {
		sets[i] = termsWithout(d.Text+" "+d.Label, functionWords)
		for t := range q {
			if sets[i][t] {
				df[t]++
			}
		}
	}
	n := float64(len(docs))
	idf := func(t string) float64 { d := float64(df[t]); return math.Log(1 + (n-d+0.5)/(d+0.5)) }
	var all float64
	for t := range q {
		all += idf(t)
	}
	for i := range docs {
		var hit float64
		for t := range q {
			if sets[i][t] {
				hit += idf(t)
			}
		}
		out[i] = hit / all
	}
	return out
}

// cosines is the cosine of the query's embedding with each document's: its own Vec when that has the query's length, else the
// embedding of its text (from cache when it has one, which then keeps the new ones).
func cosines(ctx context.Context, emb Embedder, cache *VecCache, query string, docs []Doc) ([]float64, error) {
	vs, err := emb.Embed(ctx, []string{query})
	if err != nil {
		return nil, err
	}
	if len(vs) != 1 {
		return nil, fmt.Errorf("%d vectors for one query", len(vs))
	}
	q := normalize(vs[0])
	if q == nil {
		return nil, errors.New("the embedding of the query is empty, zero or not finite")
	}
	vecs := make([][]float32, len(docs))
	var need []string
	var at []int
	for i, d := range docs {
		switch {
		case len(d.Vec) == len(q):
			vecs[i] = d.Vec
		default:
			t := Clean(d.Text, maxDocRunes)
			if v := cache.get(t, len(q)); v != nil {
				vecs[i] = v
				continue
			}
			need, at = append(need, t), append(at, i)
		}
	}
	if len(need) > 0 {
		got, err := emb.Embed(ctx, need)
		if err != nil {
			return nil, err
		}
		if len(got) != len(need) {
			return nil, fmt.Errorf("%d vectors for %d texts", len(got), len(need))
		}
		for j, v := range got {
			if v = normalize(v); v != nil {
				vecs[at[j]] = v
				cache.put(need[j], v)
			}
		}
	}
	out := make([]float64, len(docs))
	for i, v := range vecs {
		out[i] = cosine(q, v)
	}
	return out, nil
}

// MaxCachedVectors bounds a VecCache; when it is full it starts again empty.
const MaxCachedVectors = 4096

// VecCache keeps the embeddings of texts a session's searches embedded, by the SHA-256 of the text, so a note is embedded once per
// session however often it is searched. It is safe for concurrent use; a nil cache keeps nothing.
type VecCache struct {
	mu sync.Mutex
	m  map[[32]byte][]float32
}

// get is the cached vector of text t when it has dims components, else nil.
func (c *VecCache) get(t string, dims int) []float32 {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if v := c.m[sha256.Sum256([]byte(t))]; len(v) == dims {
		return v
	}
	return nil
}

// put keeps v as the vector of text t.
func (c *VecCache) put(t string, v []float32) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= MaxCachedVectors {
		c.m = map[[32]byte][]float32{}
	}
	c.m[sha256.Sum256([]byte(t))] = v
}

// Len is how many vectors the cache keeps.
func (c *VecCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}
