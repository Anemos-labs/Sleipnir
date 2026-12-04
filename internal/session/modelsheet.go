package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// A model sheet is what the agents that start children are told about each model they may choose: its price, window, whether it
// sees images and calls tools, its benchmark results where the provider publishes them, and live, how many request slots it has
// free. The fixed part is read once when the session starts and becomes part of the shared layer (it does not change the cached
// prefix during the session); the free slots are refreshed in the background and shown in the hot layer.

// sheetFetchTimeout bounds what the session start waits for the sheets of all models together.
const sheetFetchTimeout = 8 * time.Second

// slotsRefresh is how often the free slots are read again.
const slotsRefresh = time.Minute

// benchmarksTTL is how long downloaded benchmark results are used.
const benchmarksTTL = 6 * time.Hour

// modelSheet is one model's fixed description and whether its provider reports live slots.
type modelSheet struct {
	note  string
	blind bool
	base  string // the provider's base URL when it publishes live endpoint reports, else ""
	id    string // the model id at that provider
}

// sheets are the session's model sheets by model reference, and the live slots line.
type sheets struct {
	once  sync.Once
	byRef map[string]modelSheet
	mu    sync.Mutex
	slots string
	// stop is closed when the session closes, which ends the slots refresher.
	stopOnce sync.Once
	stop     chan struct{}
}

// closing is the channel that is closed when the session closes.
func (s *Session) closing() <-chan struct{} {
	s.sheets.mu.Lock()
	defer s.sheets.mu.Unlock()
	if s.sheets.stop == nil {
		s.sheets.stop = make(chan struct{})
	}
	return s.sheets.stop
}

// stopSheets ends the slots refresher.
func (s *Session) stopSheets() {
	s.closing()
	s.sheets.stopOnce.Do(func() { close(s.sheets.stop) })
}

// shortHash is the first 12 hex digits of the SHA-256 of s.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// applySheets adds each rule's note and blind mark, reading the sheets on first use. A session offline, or one whose policy
// lists no models, reads nothing.
func (s *Session) applySheets(p tree.Policy) tree.Policy {
	if p.Off || len(p.Models) == 0 || s.opts.Offline {
		return p
	}
	s.sheets.once.Do(func() { s.sheets.byRef = s.readSheets(p) })
	models := make([]tree.ModelRule, len(p.Models))
	for i, r := range p.Models {
		if sh, ok := s.sheets.byRef[r.Ref]; ok {
			r.Note, r.Blind = sh.note, sh.blind
		}
		models[i] = r
	}
	p.Models = models
	return p
}

// readSheets reads the sheets of the policy's models at once, within sheetFetchTimeout, and starts the slots refresher for the
// models whose provider reports live endpoints.
func (s *Session) readSheets(p tree.Policy) map[string]modelSheet {
	ctx, cancel := context.WithTimeout(context.Background(), sheetFetchTimeout)
	defer cancel()
	out := map[string]modelSheet{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, r := range p.Models {
		if r.External() {
			continue
		}
		wg.Add(1)
		go func(ref string) {
			defer wg.Done()
			if sh, ok := s.readSheet(ctx, ref); ok {
				mu.Lock()
				out[ref] = sh
				mu.Unlock()
			}
		}(r.Ref)
	}
	wg.Wait()
	var live []modelSheet
	for _, ref := range sortedRefs(out) {
		if out[ref].base != "" {
			live = append(live, out[ref])
		}
	}
	if len(live) > 0 {
		s.refreshSlots(ctx, live)
		go s.slotsLoop(live)
	}
	return out
}

// readSheet is one model's sheet: its price and window as the session describes the model, what its provider's catalogue says
// it takes, and the provider's live report and benchmarks where it publishes them.
func (s *Session) readSheet(ctx context.Context, ref string) (modelSheet, bool) {
	p, m, err := s.modelFor(ctx, ref)
	if err != nil {
		return modelSheet{}, false
	}
	base := p.Profile().BaseURL
	var parts []string
	if pr := m.Price; pr.InputPerM > 0 || pr.OutputPerM > 0 {
		parts = append(parts, fmt.Sprintf("$%s in / $%s out per M tokens", money(pr.InputPerM), money(pr.OutputPerM)))
	}
	if m.ContextTokens > 0 && !m.WindowGuessed {
		parts = append(parts, tokens(m.ContextTokens)+" window")
	}
	es := s.catalogue(ctx, base, m.ID)
	entry, listed := findEntry(es, m.ID)
	ep, live := gateway.Endpoint{}, false
	if catalogueReadable(base) {
		ep, live = gateway.FetchEndpoint(ctx, nil, base, m.ID)
	}
	blind := m.NoImages || listed && !entry.TakesImages()
	switch {
	case blind:
		parts = append(parts, "blind (text only)")
	case live && ep.ImagesVerified || listed && entry.TakesImages():
		parts = append(parts, "sees images")
	}
	if listed && entry.SupportsTools() {
		parts = append(parts, "tools")
	}
	if b := s.benchmarks(ctx, base); b != nil {
		if line := gateway.BenchmarkLine(b[m.ID]); line != "" {
			parts = append(parts, line)
		}
	}
	if live && ep.TokensPerSecond > 0 {
		// to the nearest ten: the line is part of the shared layer, and a speed that moves by a token a second must not change it
		parts = append(parts, fmt.Sprintf("about %d tokens/s", max(10, int(math.Round(ep.TokensPerSecond/10))*10)))
	}
	sh := modelSheet{note: strings.Join(parts, "; "), blind: blind, id: m.ID}
	if live && ep.SlotsTotal > 0 {
		sh.base = base
	}
	return sh, sh.note != "" || sh.blind
}

// benchmarks are the benchmark results the provider at base publishes, kept under the cache for benchmarksTTL; nil when it
// publishes none.
func (s *Session) benchmarks(ctx context.Context, base string) gateway.Benchmarks {
	if !catalogueReadable(base) {
		return nil
	}
	sum := shortHash(base)
	path := filepath.Join(s.cacheDir(), "benchmarks-"+sum+".json")
	if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) < benchmarksTTL {
		if b, err := os.ReadFile(path); err == nil {
			var kept gateway.Benchmarks
			if json.Unmarshal(b, &kept) == nil {
				return kept
			}
		}
	}
	got, ok := gateway.FetchBenchmarks(ctx, nil, base)
	if !ok {
		return nil
	}
	if b, err := json.Marshal(got); err == nil && os.MkdirAll(s.cacheDir(), 0o700) == nil {
		_ = os.WriteFile(path, b, 0o600)
	}
	return got
}

// slotsLoop refreshes the free slots every slotsRefresh until the session closes.
func (s *Session) slotsLoop(live []modelSheet) {
	t := time.NewTicker(slotsRefresh)
	defer t.Stop()
	for {
		select {
		case <-s.closing():
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			s.refreshSlots(ctx, live)
			cancel()
		}
	}
}

// refreshSlots reads each live model's report and writes the slots line: "ling-3.2-air 20 of 24, ernie-5.5 3 of 8". A model whose
// report cannot be read is left out of the line.
func (s *Session) refreshSlots(ctx context.Context, live []modelSheet) {
	parts := make([]string, len(live))
	var wg sync.WaitGroup
	for i, sh := range live {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ep, ok := gateway.FetchEndpoint(ctx, nil, sh.base, sh.id); ok && ep.SlotsTotal > 0 {
				name := sh.id[strings.LastIndex(sh.id, "/")+1:]
				parts[i] = fmt.Sprintf("%s %d of %d", name, ep.SlotsTotal-ep.SlotsUsed, ep.SlotsTotal)
			}
		}()
	}
	wg.Wait()
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	s.sheets.mu.Lock()
	s.sheets.slots = strings.Join(kept, ", ")
	s.sheets.mu.Unlock()
}

// freeSlots is the latest slots line ("" when no model reports one).
func (s *Session) freeSlots() string {
	s.sheets.mu.Lock()
	defer s.sheets.mu.Unlock()
	return s.sheets.slots
}

// money formats a price per million tokens without trailing zeros.
func money(v float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", v), "0"), ".")
}

// tokens formats a token count as 32k or 1M.
func tokens(n int) string {
	if n >= 1_000_000 {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1e6), ".0") + "M"
	}
	return fmt.Sprintf("%dk", n/1000)
}

// sortedRefs are a map's keys in order.
func sortedRefs(m map[string]modelSheet) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
