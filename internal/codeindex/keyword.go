package codeindex

import (
	"maps"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Ranking by keyword is the search without an embeddings model, and the half of the search with one that finds the chunk naming
// the exact identifier. Code is tokenized as identifiers: a run of letters and digits is one word, and its camelCase and snake_case
// parts are words too, so "where are retries scheduled" finds scheduleRetry and retry_schedule. A chunk's keyword relevance is the
// idf-weighted share of the query's words it has (the cover, in [0, 1]), with BM25 breaking ties among chunks of equal cover.

// BM25's parameters, at their usual values.
const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// stopwords are English function words and words every program is full of; a query's other words decide.
var stopwords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a about after all also an and any are as at be been but by can could do does done each else
		for from had has have how if in into is it its may more most must no not of on one only or other our out over same should so
		some such than that the their them then there these they this those to too under up use used uses using via was we were what
		when where which while who why will with within would you your code file function func method find show`) {
		m[w] = true
	}
	return m
}()

// words returns the words of s with how often each occurs: lowercased runs of letters and digits, and the parts of a run that
// changes case or is joined by underscores. Words of one rune, numbers alone and stopwords are left out.
func words(s string) map[string]int {
	out := map[string]int{}
	add := func(w string) {
		w = strings.ToLower(w)
		if len(w) < 2 || stopwords[w] || strings.IndexFunc(w, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
			return
		}
		out[w]++
	}
	for _, ident := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
		parts := splitIdent(ident)
		if len(parts) > 1 {
			add(strings.ReplaceAll(ident, "_", ""))
		}
		for _, p := range parts {
			add(p)
		}
	}
	return out
}

// splitIdent splits an identifier at underscores and at changes of case: parseHTTPRequest is parse, HTTP, Request.
func splitIdent(s string) []string {
	var out []string
	for _, part := range strings.Split(s, "_") {
		rs := []rune(part)
		start := 0
		for i := 1; i < len(rs); i++ {
			lowerToUpper := unicode.IsLower(rs[i-1]) && unicode.IsUpper(rs[i])
			acronymEnd := i+1 < len(rs) && unicode.IsUpper(rs[i-1]) && unicode.IsUpper(rs[i]) && unicode.IsLower(rs[i+1])
			digitEdge := unicode.IsDigit(rs[i-1]) != unicode.IsDigit(rs[i])
			if lowerToUpper || acronymEnd || digitEdge {
				out = append(out, string(rs[start:i]))
				start = i
			}
		}
		if start < len(rs) {
			out = append(out, string(rs[start:]))
		}
	}
	return out
}

// keywordScores is, for each document (the counts of the query's words in it, and its length in words under the key ""), its keyword relevance to the query's words in [0, 1]: the cover
// of the query's words, times 0.85, plus 0.15 times its BM25 score over the best BM25 score among the documents.
func keywordScores(q map[string]int, docs []map[string]int) []float64 {
	out := make([]float64, len(docs))
	if len(q) == 0 || len(docs) == 0 {
		return out
	}
	df := map[string]int{}
	total := 0
	for _, d := range docs {
		for w := range d {
			if _, ok := q[w]; ok {
				df[w]++
			}
		}
		total += d[""]
	}
	n := float64(len(docs))
	avg := float64(total) / n
	if avg == 0 {
		avg = 1
	}
	// the query's words in one order: float sums taken in map order differ in their last bits from run to run, and chunks of equal
	// score would change places, and which of them makes the cut, between two runs of the same search
	words := slices.Sorted(maps.Keys(q))
	idf := map[string]float64{}
	var all float64
	for _, w := range words {
		d := float64(df[w])
		idf[w] = math.Log(1 + (n-d+0.5)/(d+0.5))
		all += idf[w]
	}
	bm := make([]float64, len(docs))
	best := 0.0
	for i, d := range docs {
		length := d[""]
		var cover float64
		for _, w := range words {
			tf := float64(d[w])
			if tf == 0 {
				continue
			}
			cover += idf[w]
			bm[i] += idf[w] * tf * (bm25K1 + 1) / (tf + bm25K1*(1-bm25B+bm25B*float64(length)/avg))
		}
		if all > 0 {
			out[i] = cover / all
		}
		best = max(best, bm[i])
	}
	if best > 0 {
		for i := range out {
			out[i] = 0.85*out[i] + 0.15*bm[i]/best
		}
	}
	return out
}
