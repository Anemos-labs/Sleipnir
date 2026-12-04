package codeindex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// conceptEmbedder maps words of a few concepts onto one dimension each, so texts that say the same thing in other words embed
// close together; it records every text it was given.
type conceptEmbedder struct {
	mu    sync.Mutex
	texts []string
	calls int
	fail  error
}

var concepts = map[string]int{
	"retry": 0, "backoff": 0, "again": 0, "attempt": 0,
	"login": 1, "password": 1, "credential": 1, "authenticate": 1,
}

func (c *conceptEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.fail != nil {
		return nil, c.fail
	}
	c.texts = append(c.texts, texts...)
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, 16)
		v[15] = 0.01
		for w := range words(t) {
			if d, ok := concepts[w]; ok {
				v[d]++
			}
		}
		out[i] = v
	}
	return out, nil
}

// embedded is how many texts c was given in all.
func (c *conceptEmbedder) embedded() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.texts)
}

// tree writes files (relative path: content) under a new directory and returns it.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestSplitIdentAndWords(t *testing.T) {
	if got := splitIdent("parseHTTPRequest_v2"); !slices.Equal(got, []string{"parse", "HTTP", "Request", "v", "2"}) {
		t.Errorf("splitIdent = %v", got)
	}
	w := words("func scheduleRetry(ctx context.Context) // the retry_backoff")
	for _, want := range []string{"scheduleretry", "schedule", "retry", "ctx", "context", "retrybackoff", "backoff"} {
		if w[want] == 0 {
			t.Errorf("words lack %q: %v", want, w)
		}
	}
	if w["the"] != 0 || w["func"] != 0 {
		t.Errorf("stopwords counted: %v", w)
	}
}

func TestChunkLinesCutsAtDeclarations(t *testing.T) {
	var b strings.Builder
	for f := 0; f < 5; f++ {
		fmt.Fprintf(&b, "// f%d does a thing.\nfunc f%d() {\n", f, f)
		for i := 0; i < 20; i++ {
			fmt.Fprintf(&b, "\tx := %d\n", i)
		}
		b.WriteString("}\n\n")
	}
	lines := splitLines(b.String())
	spans := chunkLines(lines)
	if len(spans) != 5 {
		t.Fatalf("%d chunks, want one per function: %v", len(spans), spans)
	}
	for _, s := range spans {
		if !strings.HasPrefix(lines[s.start], "// f") {
			t.Errorf("a chunk starts at %q, not at a function's comment", lines[s.start])
		}
	}
	// A long run without declarations is cut by size, and no line is lost or repeated.
	long := strings.Repeat("\tx++\n", 500)
	ls := splitLines(long)
	got := 0
	prev := 0
	for _, s := range chunkLines(ls) {
		if s.start != prev || s.end-s.start > chunkMaxLines {
			t.Fatalf("bad span %v after %d", s, prev)
		}
		prev = s.end
		got += s.end - s.start
	}
	if got != len(ls) {
		t.Errorf("chunks cover %d of %d lines", got, len(ls))
	}
}

var sample = map[string]string{
	"net/client.go": "package net\n\n// scheduleRetry waits with exponential backoff before the next attempt.\nfunc scheduleRetry(n int) {\n\tsleep(n)\n}\n",
	"auth/login.go": "package auth\n\n// checkPassword compares the credential the user typed.\nfunc checkPassword(p string) bool {\n\treturn p != \"\"\n}\n",
	"README.md":     "# Demo\n\nA small program.\n",
	".gitignore":    "build/\n",
	"build/gen.go":  "package build\n\n// scheduleRetry generated copy\nfunc scheduleRetry() {}\n",
	".env":          "API_KEY=retry-secret\n",
	"keys/id.pem":   "-----BEGIN PRIVATE KEY----- retry\n",
	"go.sum":        "example.com/retry v1.0.0 h1:abc\n",
	"img/logo.png":  "\x89PNG retry",
	"data/blob.txt": "retry\x00\x01\x02",
}

func TestKeywordSearchWithoutAnEmbedder(t *testing.T) {
	root := tree(t, sample)
	x := New(Options{})
	res, err := x.Search(context.Background(), root, "scheduleRetry", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) == 0 || res.Hits[0].Path != "net/client.go" || res.Hits[0].Start != 1 {
		t.Fatalf("hits = %+v", res.Hits)
	}
	for _, h := range res.Hits {
		if strings.HasPrefix(h.Path, "build/") {
			t.Errorf("a git-ignored file was searched: %s", h.Path)
		}
	}
	if res.Semantic || res.Embedded != 0 {
		t.Errorf("a search without an embedder says it ranked by meaning: %+v", res)
	}
	for _, why := range []string{"may hold secrets", "lock file or bundle", "binary"} {
		if res.Skipped[why] == 0 {
			t.Errorf("nothing left out as %q: %v", why, res.Skipped)
		}
	}
	text := res.Text()
	for _, want := range []string{"net/client.go:1-6", "ranked by keyword", "left out:"} {
		if !strings.Contains(text, want) {
			t.Errorf("the answer lacks %q:\n%s", want, text)
		}
	}
	if _, err := x.Search(context.Background(), root, "the of", 5); err == nil {
		t.Error("a query of stopwords alone was searched")
	}
}

func TestSemanticSearchIsLazyBoundedAndIncremental(t *testing.T) {
	root := tree(t, sample)
	emb := &conceptEmbedder{}
	file := filepath.Join(t.TempDir(), "cache", "vectors.idx")
	x := New(Options{File: file, Model: "p/emb", Emb: emb})
	if emb.calls != 0 {
		t.Fatal("New embedded something")
	}
	// "attempt again" shares no word with the retry function: only its meaning finds it.
	res, err := x.Search(context.Background(), root, "where do we attempt again", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) == 0 || res.Hits[0].Path != "net/client.go" {
		t.Fatalf("hits = %+v", res.Hits)
	}
	if !res.Semantic || res.Embedded != res.Chunks || res.Indexed != res.Chunks {
		t.Errorf("first search: %+v", res)
	}
	for _, txt := range emb.texts {
		for _, secret := range []string{"API_KEY", "PRIVATE KEY", "h1:abc", "generated copy"} {
			if strings.Contains(txt, secret) {
				t.Errorf("sent to the embedder: %q", txt)
			}
		}
	}
	first := emb.embedded()

	// The same tree again: only the query is embedded.
	res, err = x.Search(context.Background(), root, "login credential", 3)
	if err != nil {
		t.Fatal(err)
	}
	if res.Embedded != 0 || emb.embedded() != first+1 || res.Hits[0].Path != "auth/login.go" {
		t.Errorf("second search embedded %d (%d texts in all, want %d): %+v", res.Embedded, emb.embedded(), first+1, res.Hits)
	}

	// An edit costs the chunk it changed, and a new Index reads the vectors the first one kept.
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Demo\n\nRetries with backoff.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	emb2 := &conceptEmbedder{}
	y := New(Options{File: file, Model: "p/emb", Emb: emb2})
	res, err = y.Search(context.Background(), root, "backoff", 3)
	if err != nil {
		t.Fatal(err)
	}
	if res.Embedded != 1 || emb2.embedded() != 2 {
		t.Errorf("after an edit a new Index embedded %d chunks (%d texts): %+v", res.Embedded, emb2.embedded(), res)
	}

	// Another model's vectors are not used.
	emb3 := &conceptEmbedder{}
	z := New(Options{File: file, Model: "p/other", Emb: emb3})
	if res, err = z.Search(context.Background(), root, "backoff", 3); err != nil || res.Embedded != res.Chunks {
		t.Errorf("another model reused the vectors: %+v %v", res, err)
	}
}

func TestEmbeddingBudget(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 30; i++ {
		files[fmt.Sprintf("pkg/f%02d.go", i)] = fmt.Sprintf("package pkg\n\n// helper%d returns a value.\nfunc helper%d() int { return %d }\n", i, i, i)
	}
	files["pkg/retry.go"] = "package pkg\n\n// retry tries again with backoff.\nfunc retry() {}\n"
	root := tree(t, files)
	emb := &conceptEmbedder{}
	x := New(Options{Emb: emb, Budget: Budget{SearchBytes: 300, TotalBytes: 500}})
	res, err := x.Search(context.Background(), root, "retry backoff", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Budget || res.Embedded == 0 || res.Embedded >= res.Chunks || res.EmbeddedBytes > 300 {
		t.Fatalf("budget not kept: %+v", res)
	}
	// The best chunk by keyword is embedded first.
	if !strings.Contains(emb.texts[1], "pkg/retry.go") {
		t.Errorf("the first chunk embedded is %q", emb.texts[1])
	}
	if !strings.Contains(res.Text(), "budget") {
		t.Errorf("the answer does not mention the budget:\n%s", res.Text())
	}
	before := x.spent
	res, _ = x.Search(context.Background(), root, "retry backoff", 3)
	if x.spent > 500 || res.EmbeddedBytes > 500-int(before) {
		t.Errorf("the total budget was passed: spent %d", x.spent)
	}
}

func TestFailingEmbedderFallsBackToKeywords(t *testing.T) {
	root := tree(t, sample)
	x := New(Options{Emb: &conceptEmbedder{fail: errors.New("HTTP 500: down")}})
	res, err := x.Search(context.Background(), root, "scheduleRetry", 3)
	if err != nil {
		t.Fatal(err)
	}
	if res.Semantic || len(res.Hits) == 0 || !strings.Contains(res.Text(), "ranked by keyword") || !strings.Contains(res.Fallback, "HTTP 500") {
		t.Errorf("fallback: %+v\n%s", res, res.Text())
	}
}

// firstReranker scores a document 1 when it names the query's last word and 0 otherwise.
type firstReranker struct{}

func (firstReranker) Rerank(_ context.Context, q string, docs []string) ([]float64, error) {
	f := strings.Fields(q)
	out := make([]float64, len(docs))
	for i, d := range docs {
		if strings.Contains(d, f[len(f)-1]) {
			out[i] = 1
		}
	}
	return out, nil
}

func TestRerankerOrdersTheHits(t *testing.T) {
	root := tree(t, sample)
	x := New(Options{RR: firstReranker{}})
	res, err := x.Search(context.Background(), root, "checkPassword scheduleRetry", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Reranked || res.Hits[0].Path != "net/client.go" {
		t.Errorf("reranked: %+v", res)
	}
}

func TestVectorFileRoundTripAndDamage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "v.idx")
	vecs := map[[32]byte][]int8{{1}: quantize([]float32{0.6, 0.8}), {2}: quantize([]float32{1, 0})}
	if err := saveVectors(file, "m", 2, vecs); err != nil {
		t.Fatal(err)
	}
	dims, got := loadVectors(file, "m")
	if dims != 2 || len(got) != 2 || !slices.Equal(got[[32]byte{1}], vecs[[32]byte{1}]) {
		t.Fatalf("round trip: %d %v", dims, got)
	}
	if c := dot([]float32{0.6, 0.8}, got[[32]byte{1}]); c < 0.99 || c > 1.01 {
		t.Errorf("cosine of a vector with itself = %f", c)
	}
	b, _ := os.ReadFile(file)
	if err := os.WriteFile(file, b[:len(b)-1], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, got := loadVectors(file, "m"); len(got) != 0 {
		t.Errorf("a cut file gave %d vectors", len(got))
	}
}
