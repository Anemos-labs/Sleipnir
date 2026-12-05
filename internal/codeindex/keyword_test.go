package codeindex

import "testing"

// Equal chunks score equally, every time: a score summed in map order differs in its last bits between runs, and tied chunks then
// change places, and which of them makes the cut, from one search to the same search.
func TestKeywordScoresAreTheSameEveryRun(t *testing.T) {
	q := words("retry backoff jitter scheduler deadline token bucket limiter")
	doc := map[string]int{"retry": 1, "backoff": 2, "jitter": 1, "scheduler": 3, "deadline": 1, "token": 1, "bucket": 2, "limiter": 1, "": 40}
	docs := []map[string]int{doc, doc}
	for i := 0; i < 60; i++ {
		d := map[string]int{"": 30}
		for j, w := range []string{"retry", "backoff", "jitter", "scheduler", "deadline", "token", "bucket", "limiter"} {
			if i%(j+2) == 0 {
				d[w] = 1
			}
		}
		docs = append(docs, d)
	}
	first := keywordScores(q, docs)
	for n := 0; n < 200; n++ {
		s := keywordScores(q, docs)
		if s[0] != s[1] || s[0] != first[0] {
			t.Fatalf("run %d: identical chunks scored %v and %v (first run %v)", n, s[0], s[1], first[0])
		}
	}
}
