package kv

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/events"
)

func BenchmarkRankEightOfTenThousand(b *testing.B) {
	docs := make([]Doc, 10000)
	for i := range docs {
		text := strings.Repeat("build completed with warnings ", 10)
		if i >= len(docs)-8 {
			text += " rare issue"
		}
		docs[i] = NewDoc("s", turnOf(i+1, text))
	}
	for _, query := range []string{"build warnings", "rare issue"} {
		b.Run(query, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				hits := Rank(docs, query, 8)
				if len(hits) != 8 || hits[7].Snippet == "" || (query == "rare issue" && hits[0].Turn != 10000) {
					b.Fatal("unexpected results")
				}
			}
		})
	}
}

func TestSearchFindsPaddedMessage(t *testing.T) {
	padding := strings.Repeat("\n\t\u3000", 400)
	doc := NewDoc("s", turnOf(1, padding+"Build failed: E4721"+padding))
	hits := Rank([]Doc{doc}, "E4721", 1)
	if len(hits) != 1 || hits[0].Snippet != "build failed: e4721" {
		t.Fatalf("outer whitespace hid the message: %+v", hits)
	}
}

func TestSearchSnippetShowsRareTerm(t *testing.T) {
	docs := []Doc{
		NewDoc("s", turnOf(1, "build "+strings.Repeat("界", 80)+" E4721: failed")),
		NewDoc("s", turnOf(2, "build completed")),
	}
	hits := Rank(docs, "build E4721", 1)
	if len(hits) != 1 || hits[0].Score != 2 || !strings.Contains(hits[0].Snippet, "e4721: failed") {
		t.Fatalf("expected the distinctive error in the top preview: %+v", hits)
	}
}

func TestSearchSnippetUsesAvailableContext(t *testing.T) {
	context := strings.Repeat("界", 80)
	for _, body := range []string{"Key" + context, context + "Key"} {
		hits := Rank([]Doc{NewDoc("s", turnOf(1, body))}, "key", 1)
		if len(hits) != 1 {
			t.Fatalf("expected a case-insensitive match: %+v", hits)
		}
		s := hits[0].Snippet
		if !utf8.ValidString(s) || !strings.Contains(s, "key") || len(s) < 198 || len(s) > 200 {
			t.Errorf("expected match and available context, got %d bytes: %q", len(s), s)
		}
	}
}

func TestSearchSnippetKeepsLongMatch(t *testing.T) {
	term := strings.Repeat("検索", 30)
	doc := NewDoc("s", turnOf(1, strings.Repeat("前", 40)+term+strings.Repeat("後", 40)))
	for _, query := range []string{term, "検索 " + term} {
		hits := Rank([]Doc{doc}, query, 1)
		if len(hits) != 1 || !strings.Contains(hits[0].Snippet, term) || !utf8.ValidString(hits[0].Snippet) || len(hits[0].Snippet) > 200 {
			t.Fatalf("expected the whole match within the snippet budget: %+v", hits)
		}
	}
}

// A word every turn has decides nothing; the rare identifier of the query decides which turn comes first, and a stopword in
// the query matches nothing on its own.
func TestSearchRanksByTheRarityOfTheWords(t *testing.T) {
	a := NewArchive(events.NewMemBlobs())
	for i := 1; i <= 9; i++ {
		_ = a.Put("be-1", turnOf(i, fmt.Sprintf("the build ran the build again and the build passed, build %d", i)))
	}
	_ = a.Put("be-1", turnOf(10, "the migration failed: ErrNoSuchTable in the orders table"))
	hits := a.Search("be-1", "the build errnosuchtable", 3)
	if len(hits) == 0 || hits[0].Turn != 10 {
		t.Fatalf("the turn with the rare word should come first: %+v", hits)
	}
	if hits[0].Score != 1 || len(hits) < 2 || hits[0].Rank <= hits[1].Rank {
		t.Fatalf("score and rank: %+v", hits)
	}
	if h := a.Search("be-1", "the of", 20); len(h) != 10 {
		t.Fatalf("a query of stopwords alone keeps them: %d hits", len(h))
	}
}

func TestRankKeepsScopeOrderOnExactTies(t *testing.T) {
	var docs []Doc
	for i := range 40 {
		docs = append(docs, NewDoc(fmt.Sprint(i), turnOf(i%2+1, "same match")))
	}
	hits := Rank(docs, "match", 8)
	if len(hits) != 8 {
		t.Fatalf("got %d hits", len(hits))
	}
	for i, h := range hits {
		if h.Turn != 2 || h.Scope != fmt.Sprint(2*i+1) {
			t.Fatalf("unexpected order at %d: %+v", i, h)
		}
	}
}

// Rank orders docs of several scopes on one scale, and each hit says which scope it is from.
func TestRankAcrossScopes(t *testing.T) {
	docs := []Doc{
		NewDoc("s1", turnOf(3, "configured the reverse proxy for websocket upgrades")),
		NewDoc("s2", turnOf(3, "wrote the README")),
		NewDoc("s2", turnOf(7, "websocket upgrades fail behind the proxy without Connection: upgrade")),
	}
	hits := Rank(docs, "websocket upgrade proxy", 0)
	if len(hits) != 2 || hits[0].Scope != "s2" || hits[0].Turn != 7 || hits[1].Scope != "s1" {
		t.Fatalf("hits = %+v", hits)
	}
	top := Rank(docs, "websocket upgrade proxy", 1)
	if len(top) != 1 || top[0] != hits[0] || !strings.Contains(top[0].Snippet, "fail behind") {
		t.Fatalf("limited search lost the top document or its excerpt: %+v", top)
	}
}

func BenchmarkQueryTermsLongPaste(b *testing.B) {
	var prefix strings.Builder
	for i := range maxQueryTerms {
		fmt.Fprintf(&prefix, "the w%d ", i)
	}
	query := prefix.String() + strings.Repeat("UNUSED ", 100000)
	b.ReportAllocs()
	for b.Loop() {
		if got := queryTerms(query); len(got) != maxQueryTerms || got[0] != "w0" {
			b.Fatal("unexpected query terms")
		}
	}
}

// A query of more distinct words than are ranked keeps the first maxQueryTerms of them.
func TestQueryTermsAreBounded(t *testing.T) {
	var words []string
	for i := 0; i < 10*maxQueryTerms; i++ {
		words = append(words, fmt.Sprintf("w%d", i))
	}
	if got := queryTerms(strings.Join(words, " ")); len(got) != maxQueryTerms || got[0] != "w0" {
		t.Errorf("%d terms, first %q", len(got), got[0])
	}
}

// Stopwords do not use up the bound: a query of a stopword and 64 content words ranks all 64, the last one too.
func TestQueryTermsBoundCountsContentWords(t *testing.T) {
	words := []string{"the"}
	for i := range maxQueryTerms - 1 {
		words = append(words, fmt.Sprintf("w%d", i))
	}
	words = append(words, "needle")
	got := queryTerms(strings.Join(words, " "))
	if len(got) != maxQueryTerms || got[len(got)-1] != "needle" {
		t.Errorf("queryTerms kept %d words, the last %q", len(got), got[len(got)-1])
	}
	if got := queryTerms("the of and"); len(got) != 3 {
		t.Errorf("a query of stopwords only keeps them: %v", got)
	}
}
