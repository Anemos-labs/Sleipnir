package kv

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/core"
)

// Doc is one searchable turn: where it is (Scope, such as an earlier session's id, "" for the archive searched), its id, and
// the search text the archive keeps for it.
type Doc struct {
	Scope   string
	Turn    core.TurnID
	preview string
}

// NewDoc is the searchable form of turn t of scope: the same capped preview an Archive keeps, so a search over the turns of
// several sessions holds a few hundred bytes per turn, never the turns.
func NewDoc(scope string, t core.Turn) Doc {
	return Doc{Scope: scope, Turn: t.ID, preview: buildPreview(searchText(t))}
}

// Hit is a search result.
type Hit struct {
	Scope   string // the Doc's scope
	Turn    core.TurnID
	Score   int     // how many of the query's terms the turn has
	Rank    float64 // its BM25 score: what the hits are ordered by
	Snippet string
}

// BM25's parameters: how fast repeats of a term stop adding (k1), and how much a long text is held against its matches (b).
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// stopwords are the function words a query is written with, which every turn has. A query of nothing else keeps them.
var stopwords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an and are as at be but by did do does for from had has have how i if in into is it its
		me my no not of on or our so that the their then there these this those to was we were what when where which who why will
		with you your`) {
		m[w] = true
	}
	return m
}()

// maxQueryTerms bounds the distinct words of a query that are ranked.
const maxQueryTerms = 64

// queryTerms are the distinct lower-cased words of query, without stopwords unless nothing else is left.
func queryTerms(query string) []string {
	var all, content []string
	seen := map[string]bool{}
	// The bound is on the words that are ranked: stopwords a query holds do not use it up while content words are left.
	for word := range strings.FieldsSeq(query) {
		t := strings.ToLower(word)
		if seen[t] {
			continue
		}
		seen[t] = true
		switch {
		case !stopwords[t]:
			content = append(content, t)
			if len(content) == maxQueryTerms {
				return content
			}
		case len(all) < maxQueryTerms:
			all = append(all, t)
		}
	}
	if len(content) > 0 {
		return content
	}
	return all
}

// Rank scores docs against query with Okapi BM25 and returns at most limit hits (all for limit <= 0), best first; equal ranks
// put the newer turn first. A term matches where it appears in a turn's text, also inside a longer word, so a query in a
// language written without spaces still finds its turns. Each term counts by its rarity across docs, so a word every turn
// has decides nothing and a rare identifier or error message decides much.
func Rank(docs []Doc, query string, limit int) []Hit {
	terms := queryTerms(query)
	if len(terms) == 0 || len(docs) == 0 {
		return nil
	}
	tf := make([][]int, len(docs))
	var rows []int
	matched := 0
	df := make([]int, len(terms))
	var total float64
	for i, d := range docs {
		total += float64(len(d.preview))
		for j, t := range terms {
			if n := strings.Count(d.preview, t); n > 0 {
				if tf[i] == nil {
					// Batch frequency rows only for hits. Start small for rare terms
					// and cap each batch at 256 rows for broad queries.
					if len(rows) == 0 {
						batch := min(len(docs)-i, 256, max(8, matched))
						rows = make([]int, batch*len(terms))
					}
					tf[i], rows = rows[:len(terms):len(terms)], rows[len(terms):]
					matched++
				}
				tf[i][j] = n
				df[j]++
			}
		}
	}
	if matched == 0 {
		return nil
	}
	n := float64(len(docs))
	avg := max(total/n, 1)
	idf := make([]float64, len(terms))
	for j := range terms {
		idf[j] = math.Log(1 + (n-float64(df[j])+0.5)/(float64(df[j])+0.5)) // always positive
	}
	// Rank document indexes first so discarded matches need no excerpts.
	type candidate struct {
		doc, score int
		rank       float64
	}
	matches := make([]candidate, 0, matched)
	for i, d := range docs {
		if tf[i] == nil {
			continue
		}
		m := candidate{doc: i}
		norm := bm25K1 * (1 - bm25B + bm25B*float64(len(d.preview))/avg)
		for j := range terms {
			f := float64(tf[i][j])
			if f == 0 {
				continue
			}
			m.score++
			m.rank += idf[j] * f * (bm25K1 + 1) / (f + norm)
		}
		matches = append(matches, m)
	}
	slices.SortStableFunc(matches, func(a, b candidate) int {
		if a.rank != b.rank {
			return cmp.Compare(b.rank, a.rank)
		}
		return cmp.Compare(docs[b.doc].Turn, docs[a.doc].Turn) // newer first on ties
	})
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	hits := make([]Hit, len(matches))
	for i, m := range matches {
		d := docs[m.doc]
		// Anchor on the rarest match, then the earliest and longest on ties.
		first, width, frequency := -1, 0, len(docs)
		for j, t := range terms {
			if tf[m.doc][j] == 0 || df[j] > frequency {
				continue
			}
			if k := strings.Index(d.preview, t); df[j] < frequency || first < 0 || k < first || (k == first && len(t) > width) {
				first, width, frequency = k, len(t), df[j]
			}
		}
		hits[i] = Hit{Scope: d.Scope, Turn: d.Turn, Score: m.score, Rank: m.rank, Snippet: snippet(d.preview, first, width)}
	}
	return hits
}

// snippet gives long matches priority over leading context within a 200-byte window.
func snippet(pv string, at, width int) string {
	// Spend unused context on the opposite side when the match is near an edge.
	const budget = 200
	after := min(len(pv)-at, budget, max(140, width))
	lo := at - len(tailBytes(pv[:at], budget-after))
	hi := lo + len(headBytes(pv[lo:], budget))
	return strings.Join(strings.Fields(pv[lo:hi]), " ")
}
