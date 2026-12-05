// Package codeindex finds code by what it does: a search of a working tree's files, cut into chunks of whole lines, ranked by
// keyword (identifier-aware BM25) and, with an embeddings model, by the cosine of the query's embedding and each chunk's, and then
// ordered again by a reranker when there is one (lessons.RerankHits).
//
// What a search reads is what the grep tool would search (fs.WalkFiles: .gitignore honoured, .git and links skipped), less what
// says nothing or must not leave the machine: files over MaxFileBytes, binary files, lock files and minified bundles, dependency
// stores (node_modules and the like), and files that may hold secrets (.env files, private keys, token files), which are never
// read, so never sent to an embeddings endpoint.
//
// Embedding costs money, so it is lazy and bounded. Nothing is embedded until a search asks; a search embeds the chunks that have
// no vector yet, those the keywords rank highest first, up to Budget.SearchBytes of text and Budget.TotalBytes over the life of
// the Index, and the rest are ranked by keyword until later searches embed them. Vectors are kept by the SHA-256 of the text
// embedded, in one file per project and model under the state directory's cache (see store.go), so a chunk is embedded once
// whatever the commit, branch or worktree: an edit costs the chunks it changed, and a new worktree of the project costs nothing.
// Each search says what it embedded and how much is left.
package codeindex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/gitx"
	"github.com/anemos-labs/sleipnir/internal/lessons"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/tools/fs"
)

// Bounds of what a search reads.
const (
	// MaxFileBytes is the largest file a search reads; a larger one is generated or data more often than code.
	MaxFileBytes = 256 << 10
	// MaxFiles and MaxTotalBytes bound the files and bytes one search reads; a tree past them is searched in part, and the
	// answer says so.
	MaxFiles      = 20000
	MaxTotalBytes = 48 << 20
	// embedBatch is the number of texts in one embeddings request, and embedWorkers how many requests run at once.
	embedBatch   = 64
	embedWorkers = 4
)

// Budget bounds the text a search sends to the embeddings endpoint. Zero fields take the defaults.
type Budget struct {
	// SearchBytes is the most text one search embeds (default 2 MiB, about half a million tokens).
	SearchBytes int
	// TotalBytes is the most text the Index embeds over its life (default 16 MiB).
	TotalBytes int64
}

// Default budgets.
const (
	DefaultSearchBytes = 2 << 20
	DefaultTotalBytes  = 16 << 20
)

// Options configure an Index. Every field is optional: without Emb a search ranks by keyword alone and keeps no file.
type Options struct {
	// File is the vector file ("" keeps the vectors in memory only); Model names the embeddings model whose vectors it holds.
	File, Model string
	Emb         lessons.Embedder
	RR          lessons.Reranker
	Budget      Budget
}

// Index searches working trees for code. It is safe for concurrent use; searches run one at a time.
type Index struct {
	o Options

	mu     sync.Mutex
	loaded bool
	dims   int
	vecs   map[[32]byte][]int8
	spent  int64
}

// New returns an Index with options o. The vector file is read on the first search.
func New(o Options) *Index {
	if o.Budget.SearchBytes <= 0 {
		o.Budget.SearchBytes = DefaultSearchBytes
	}
	if o.Budget.TotalBytes <= 0 {
		o.Budget.TotalBytes = DefaultTotalBytes
	}
	return &Index{o: o, vecs: map[[32]byte][]int8{}}
}

// Semantic says whether the Index ranks by meaning (it has an embeddings model).
func (x *Index) Semantic() bool { return x != nil && x.o.Emb != nil }

// Hit is a chunk a search found.
type Hit struct {
	Path       string // slash-separated, relative to the searched root
	Start, End int    // 1-based, inclusive
	Text       string // the chunk's lines
	Score      float64
}

// Result is what a search found and what it did to find it.
type Result struct {
	Hits []Hit
	// Files and Chunks are what was searched; Skipped counts files left out by reason ("over 256 KB", "binary", "may hold
	// secrets", "lock file or bundle"); Partial says a bound on files, bytes or the walk stopped the reading early.
	Files, Chunks int
	Skipped       map[string]int
	Partial       bool
	// Semantic and Reranked say how the hits were ranked; Fallback why a stage that was asked for did not take part.
	Semantic, Reranked bool
	Fallback           string
	// Embedded and EmbeddedBytes are the chunks this search embedded and their text; Indexed is the chunks of the tree that have
	// a vector now, and Budget is true when the budget stopped embedding before every chunk had one.
	Embedded, Indexed int
	EmbeddedBytes     int
	Budget            bool
	// SaveErr is why the vector file could not be written ("" when it was, or when nothing changed).
	SaveErr string
}

// chunk is one chunk of a searched file.
type chunk struct {
	rel        string
	start, end int    // lines, 0-based, end exclusive
	text       string // the lines
	embed      string // what is embedded: a line naming the file and lines, then the text
	hash       [32]byte
}

// Search returns the k chunks of the tree at root that bear most on query, best first (k of 0 or less is 8).
func (x *Index) Search(ctx context.Context, root, query string, k int) (*Result, error) {
	if k <= 0 {
		k = 8
	}
	query = strings.TrimSpace(query)
	qw := words(query)
	if len(qw) == 0 {
		return nil, errors.New("the query has no words to search for: say what the code does, in words or identifiers")
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	res := &Result{Skipped: map[string]int{}}
	chunks := readTree(ctx, root, res)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res.Chunks = len(chunks)
	docs := make([]map[string]int, len(chunks))
	for i, c := range chunks {
		docs[i] = queryCounts(words(c.rel+" "+c.text), qw)
	}
	rel := keywordScores(qw, docs)
	if x.o.Emb != nil {
		if err := x.semantic(ctx, query, chunks, rel, res); err != nil {
			return nil, err
		}
	}
	order := make([]int, 0, len(chunks))
	for i := range chunks {
		if rel[i] > 0 {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return rel[order[a]] > rel[order[b]] })
	hits := make([]lessons.Hit, len(order))
	for j, i := range order {
		hits[j] = lessons.Hit{Doc: lessons.Doc{Kind: "code", Label: strconv.Itoa(i), Text: chunks[i].embed}, Score: rel[i]}
	}
	hits, reranked, fb, err := lessons.RerankHits(ctx, x.o.RR, query, hits, k)
	if err != nil {
		return nil, err
	}
	res.Reranked = reranked
	res.Fallback = join(res.Fallback, fb)
	for _, h := range hits[:min(k, len(hits))] {
		i, _ := strconv.Atoi(h.Label)
		c := chunks[i]
		res.Hits = append(res.Hits, Hit{Path: c.rel, Start: c.start + 1, End: c.end, Text: c.text, Score: h.Score})
	}
	return res, nil
}

// semantic embeds the query and, within the budget, the chunks without a vector, and raises each chunk's relevance in rel to its
// cosine with the query where that is higher and at least lessons.SearchMinCosine. An endpoint that fails leaves rel as it is
// and says so in res.Fallback; the error is ctx's alone.
func (x *Index) semantic(ctx context.Context, query string, chunks []chunk, rel []float64, res *Result) error {
	if !x.loaded {
		x.loaded = true
		if x.o.File != "" {
			x.dims, x.vecs = loadVectors(x.o.File, x.o.Model)
		}
	}
	qv, err := x.o.Emb.Embed(ctx, []string{lessons.Clean(query, 2000)})
	if err == nil && len(qv) != 1 {
		err = fmt.Errorf("%d vectors for one query", len(qv))
	}
	var q []float32
	if err == nil {
		if q = lessons.Normalize(qv[0]); q == nil {
			err = errors.New("the embedding of the query is empty, zero or not finite")
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		res.Fallback = join(res.Fallback, "the embeddings could not be read ("+oneLine(err)+"): ranked by keyword")
		return nil
	}
	if x.dims != len(q) { // another model's vectors, or none yet
		x.dims, x.vecs = len(q), map[[32]byte][]int8{}
	}
	// The chunks to embed: those without a vector, each text once, the best by keyword first.
	var need []int
	seen := map[[32]byte]bool{}
	for i, c := range chunks {
		if _, ok := x.vecs[c.hash]; !ok && !seen[c.hash] {
			seen[c.hash] = true
			need = append(need, i)
		}
	}
	sort.SliceStable(need, func(a, b int) bool { return rel[need[a]] > rel[need[b]] })
	room := min(int64(x.o.Budget.SearchBytes), x.o.Budget.TotalBytes-x.spent)
	var take []int
	var size int64
	for _, i := range need {
		n := int64(len(chunks[i].embed))
		if size+n > room {
			res.Budget = true
			break
		}
		size += n
		take = append(take, i)
	}
	got, failed := x.embedChunks(ctx, chunks, take, len(q))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, i := range got {
		res.Embedded++
		res.EmbeddedBytes += len(chunks[i].embed)
	}
	x.spent += int64(res.EmbeddedBytes)
	if failed != nil {
		res.Fallback = join(res.Fallback, fmt.Sprintf("%d chunks could not be embedded (%s): they are ranked by keyword", len(take)-len(got), oneLine(failed)))
	}
	res.Semantic = true
	for i, c := range chunks {
		v, ok := x.vecs[c.hash]
		if !ok {
			continue
		}
		res.Indexed++
		if cos := dot(q, v); cos >= lessons.SearchMinCosine && cos > rel[i] {
			rel[i] = cos
		}
	}
	if len(got) > 0 && x.o.File != "" {
		x.prune(chunks)
		if err := saveVectors(x.o.File, x.o.Model, x.dims, x.vecs); err != nil {
			res.SaveErr = oneLine(err)
		}
	}
	return nil
}

// embedChunks embeds the chunks at the indexes take, embedBatch texts to a request and embedWorkers requests at once, and keeps
// each vector of length dims. It returns the indexes embedded and the first error.
func (x *Index) embedChunks(ctx context.Context, chunks []chunk, take []int, dims int) (got []int, first error) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	batches := make(chan []int)
	for w := 0; w < embedWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for b := range batches {
				texts := make([]string, len(b))
				for j, i := range b {
					texts[j] = chunks[i].embed
				}
				vs, err := x.o.Emb.Embed(ctx, texts)
				if err == nil && len(vs) != len(b) {
					err = fmt.Errorf("%d vectors for %d texts", len(vs), len(b))
				}
				mu.Lock()
				if err != nil {
					if first == nil {
						first = err
					}
					mu.Unlock()
					continue
				}
				for j, i := range b {
					if v := lessons.Normalize(vs[j]); len(v) == dims {
						x.vecs[chunks[i].hash] = quantize(v)
						got = append(got, i)
					}
				}
				mu.Unlock()
			}
		}()
	}
	for s := 0; s < len(take); s += embedBatch {
		if ctx.Err() != nil {
			break
		}
		batches <- take[s:min(s+embedBatch, len(take))]
	}
	close(batches)
	wg.Wait()
	sort.Ints(got)
	return got, first
}

// prune keeps the vector file within MaxVectors: the vectors of chunks this search saw stay, and of the others those with the
// smallest hashes stay (an arbitrary but stable choice).
func (x *Index) prune(chunks []chunk) {
	if len(x.vecs) <= MaxVectors {
		return
	}
	live := map[[32]byte]bool{}
	for _, c := range chunks {
		live[c.hash] = true
	}
	var other [][32]byte
	for k := range x.vecs {
		if !live[k] {
			other = append(other, k)
		}
	}
	sort.Slice(other, func(a, b int) bool { return string(other[a][:]) < string(other[b][:]) })
	for i := len(other) - 1; i >= 0 && len(x.vecs) > MaxVectors; i-- {
		delete(x.vecs, other[i])
	}
}

// queryCounts keeps of a chunk's word counts those of the query's words, and the chunk's length in words under the key "" (BM25
// needs it, and no word is empty).
func queryCounts(w, q map[string]int) map[string]int {
	out := map[string]int{}
	n := 0
	for t, c := range w {
		n += c
		if _, ok := q[t]; ok {
			out[t] = c
		}
	}
	out[""] = n
	return out
}

// readTree reads and chunks the files of the tree at root that a search reads, counting in res what it read and left out.
func readTree(ctx context.Context, root string, res *Result) []chunk {
	var out []chunk
	total := 0
	truncated := fs.WalkFiles(ctx, root, func(p, rel string) bool {
		if why := skipName(rel); why != "" {
			res.Skipped[why]++
			return true
		}
		if res.Files >= MaxFiles || total >= MaxTotalBytes {
			res.Partial = true
			return false
		}
		b, why := readFile(p)
		if why != "" {
			if why != "unreadable" {
				res.Skipped[why]++
			}
			return true
		}
		res.Files++
		total += len(b)
		lines := splitLines(string(b))
		for _, s := range chunkLines(lines) {
			text := strings.Join(lines[s.start:s.end], "\n")
			embed := fmt.Sprintf("%s (lines %d-%d)\n%s", rel, s.start+1, s.end, text)
			out = append(out, chunk{rel: rel, start: s.start, end: s.end, text: text, embed: embed, hash: sha256.Sum256([]byte(embed))})
		}
		return true
	})
	if truncated && ctx.Err() == nil {
		res.Partial = true
	}
	return out
}

// readFile reads the regular file at p, or says why a search leaves it out: "over 256 KB", "binary" (a NUL byte in its first 8 KB,
// or text that is not UTF-8) or "unreadable".
func readFile(p string) ([]byte, string) {
	f, err := os.Open(p)
	if err != nil {
		return nil, "unreadable"
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, "unreadable"
	}
	if fi.Size() > MaxFileBytes {
		return nil, "over 256 KB"
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, "unreadable"
	}
	if len(b) > MaxFileBytes {
		return nil, "over 256 KB"
	}
	if bytes.IndexByte(b[:min(len(b), 8<<10)], 0) >= 0 || !utf8.Valid(b) {
		return nil, "binary"
	}
	return b, ""
}

// Names a search never reads.
var (
	// secretNames are files that hold keys and tokens by convention.
	secretNames = map[string]bool{
		".netrc": true, ".git-credentials": true, ".npmrc": true, ".pypirc": true, "credentials.json": true, "id_rsa": true,
		"id_dsa": true, "id_ecdsa": true, "id_ed25519": true, ".htpasswd": true, "auth.json": true,
	}
	// secretExts are extensions of key stores and private keys.
	secretExts = map[string]bool{".pem": true, ".key": true, ".p12": true, ".pfx": true, ".jks": true, ".keystore": true, ".kdbx": true}
	// noiseNames are lock files: long, generated, and about versions rather than behaviour.
	noiseNames = map[string]bool{
		"go.sum": true, "package-lock.json": true, "yarn.lock": true, "pnpm-lock.yaml": true, "Cargo.lock": true,
		"poetry.lock": true, "composer.lock": true, "Gemfile.lock": true, "uv.lock": true, "bun.lockb": true,
	}
	// binaryExts are extensions of files that are not text, left out without being opened.
	binaryExts = map[string]bool{
		".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".pdf": true, ".zip": true, ".gz": true,
		".tgz": true, ".tar": true, ".xz": true, ".zst": true, ".7z": true, ".exe": true, ".dll": true, ".so": true, ".dylib": true,
		".a": true, ".o": true, ".wasm": true, ".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".mp3": true, ".mp4": true,
		".mov": true, ".webm": true, ".jar": true, ".class": true, ".pyc": true, ".bin": true, ".db": true, ".sqlite": true,
	}
)

// skipName says why a search leaves out the file at the slash-separated path rel without opening it, or "".
func skipName(rel string) string {
	base := path.Base(rel)
	ext := strings.ToLower(path.Ext(base))
	switch {
	case perm.InCredentialDir("/"+rel) || secretNames[base] || secretExts[ext] || envFile(base):
		return "may hold secrets"
	case gitx.InDependencyStore(rel):
		return "dependency store"
	case noiseNames[base] || strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".min.css") || ext == ".map":
		return "lock file or bundle"
	case binaryExts[ext]:
		return "binary"
	}
	return ""
}

// envFile reports whether base is an .env file that may hold secrets, as the permission engine's built-in protection judges one:
// ".env" and ".env.<anything>" but the templates that document a project's variables.
func envFile(base string) bool {
	if base == ".env" {
		return true
	}
	rest, ok := strings.CutPrefix(base, ".env.")
	if !ok {
		return false
	}
	switch strings.ToLower(rest) {
	case "example", "sample", "template", "dist", "tpl", "defaults":
		return false
	}
	return true
}

// join adds b to the note a.
func join(a, b string) string {
	switch {
	case b == "":
		return a
	case a == "":
		return b
	}
	return a + "; " + b
}

// oneLine is an error as an answer tells it: one line of printable text, bounded (an endpoint's answer may be in it).
func oneLine(err error) string { return provider.SanitizeText(err.Error(), 160) }
