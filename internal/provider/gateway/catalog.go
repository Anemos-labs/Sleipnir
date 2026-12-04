// Package gateway understands OpenAI-compatible marketplaces such as Heimdallm
// and OpenRouter: their public model catalogue, prices, and capabilities.
//
// Prices arrive as exact decimal strings per token. They are converted to the
// per-million-token figures the cost package uses. Marketplace engines cache
// prefixes automatically and charge no write premium, so a cache write costs
// the same as ordinary input.
//
// The catalogue is data from a third party, and every dollar figure and window
// size the harness plans with comes from it. Parse therefore keeps only entries
// whose numbers survive cost.Model.Validate (no NaN, infinite, negative or absurd
// price or window) and whose id is printable: an entry that fails is left out, and
// the model is then priced with cost.Fallback's conservative estimate instead of
// with numbers that could make a budget unreachable.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/provider"
)

const (
	// MaxCatalogueBytes bounds the body of a catalogue response.
	MaxCatalogueBytes = 32 << 20
	// MaxCatalogueEntries bounds the number of models in a catalogue. Real ones
	// list hundreds; more than this is a flood, and the catalogue is refused.
	MaxCatalogueEntries = 50_000
	// maxSupported bounds the capability list of one entry.
	maxSupported = 256
	// maxCapabilityBytes bounds one capability name and the modality string.
	maxCapabilityBytes = 64
)

// Entry is one catalogue model with the fields the harness cares about.
type Entry struct {
	Model cost.Model
	// Modality is the catalogue's "input->output" description.
	Modality string
	// Supported lists supported request parameters ("tools", "reasoning_effort").
	Supported []string
	// Endpoints is how many providers serve the model. With a single endpoint,
	// session affinity cannot change where a request lands.
	Endpoints int
	// Unpriced says the catalogue published no price for the model (vLLM's and
	// SGLang's give a window and no prices): its zero prices are unknown, not free.
	Unpriced bool
}

// SupportsTools reports whether the model accepts tool definitions.
func (e Entry) SupportsTools() bool { return has(e.Supported, "tools") }

// SupportsReasoning reports whether reasoning effort is configurable.
func (e Entry) SupportsReasoning() bool {
	return has(e.Supported, "reasoning_effort") || has(e.Supported, "reasoning")
}

// IsChat reports whether the model produces text from text (the only kind a
// coding agent can use). A catalogue that does not say what its models take and give
// (OpenAI's own, Ollama's, vLLM's and LM Studio's say nothing of it) leaves the
// question open, and open counts as yes: the alternative is a listing of nothing.
func (e Entry) IsChat() bool {
	return e.Modality == "" || strings.HasSuffix(e.Modality, "->text")
}

// TakesImages reports whether the model accepts images as input: the input side of its modality names "image"
// ("text+image->text"). A catalogue that does not say leaves it open, and open counts as yes.
func (e Entry) TakesImages() bool {
	in, _, found := strings.Cut(strings.ToLower(e.Modality), "->")
	return e.Modality == "" || !found || strings.Contains(in, "image")
}

// IsEmbedding reports whether the model turns text into vectors (an OpenAI-compatible POST /embeddings): its modality ends in
// "->embeddings", or, in a catalogue that does not say, its id names an embedding model ("text-embedding-3-small", "nomic-embed-text").
func (e Entry) IsEmbedding() bool {
	m := strings.ToLower(e.Modality)
	if m != "" {
		return strings.HasSuffix(m, "->embeddings") || strings.HasSuffix(m, "->embedding")
	}
	return strings.Contains(strings.ToLower(e.Model.ID), "embed")
}

// IsReranker reports whether the model scores documents against a query (a POST /rerank): its modality ends in "->rerank", or, in
// a catalogue that does not say, its id names a reranker ("bge-reranker-v2-m3").
func (e Entry) IsReranker() bool {
	m := strings.ToLower(e.Modality)
	if m != "" {
		return strings.HasSuffix(m, "->rerank") || strings.HasSuffix(m, "->reranking")
	}
	return strings.Contains(strings.ToLower(e.Model.ID), "rerank")
}

// has reports exact membership in a provider capability list.
func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type rawModel struct {
	ID            string `json:"id"`
	ContextLength int    `json:"context_length"`
	// MaxModelLen is the window of vLLM's and SGLang's catalogues: the one the server was
	// started with, which is the one it serves.
	MaxModelLen  int `json:"max_model_len"`
	Architecture struct {
		Modality string `json:"modality"`
	} `json:"architecture"`
	Pricing struct {
		Prompt         string `json:"prompt"`
		Completion     string `json:"completion"`
		InputCacheRead string `json:"input_cache_read"`
	} `json:"pricing"`
	TopProvider struct {
		MaxCompletionTokens *int `json:"max_completion_tokens"`
	} `json:"top_provider"`
	SupportedParameters []string `json:"supported_parameters"`
	EndpointCount       int      `json:"endpoint_count"`
	// Limit and Cost are the shape of catalogues in the models.dev style (opencode's): a window and output limit, and
	// prices in dollars per million tokens. Cost is read leniently (costOf): a catalogue whose cost is some other shape keeps
	// its entries, unpriced.
	Limit struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
	Cost json.RawMessage `json:"cost"`
	// Capabilities is opencode's way of saying what a model supports, where OpenRouter's lists supported_parameters.
	Capabilities struct {
		Tools struct {
			Supported bool `json:"supported"`
		} `json:"tools"`
		Reasoning struct {
			Supported bool `json:"supported"`
		} `json:"reasoning"`
	} `json:"capabilities"`
}

// nestedCost is a models.dev-style price per million tokens: flat (models.dev's own catalogue) or per modality (opencode's
// /models, under "text").
type nestedCost struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

// costOf reads a models.dev-style cost: {"input": 0.15, "output": 0.6, "cache_read": ...} or
// {"text": {"input": {"price": 0.15, "cache": {"read": 0.003}}, "output": {"price": 0.6}}}. ok is false when the field is absent or
// holds neither shape.
func costOf(raw json.RawMessage) (c nestedCost, ok bool) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return c, false
	}
	if json.Unmarshal(raw, &c) == nil && c.Input != nil && c.Output != nil {
		return c, true
	}
	var t struct {
		Text struct {
			Input struct {
				Price *float64 `json:"price"`
				Cache struct {
					Read  *float64 `json:"read"`
					Write *float64 `json:"write"`
				} `json:"cache"`
			} `json:"input"`
			Output struct {
				Price *float64 `json:"price"`
			} `json:"output"`
		} `json:"text"`
	}
	if json.Unmarshal(raw, &t) != nil || t.Text.Input.Price == nil || t.Text.Output.Price == nil {
		return nestedCost{}, false
	}
	return nestedCost{Input: t.Text.Input.Price, Output: t.Text.Output.Price, CacheRead: t.Text.Input.Cache.Read, CacheWrite: t.Text.Input.Cache.Write}, true
}

// Rejection says why an entry of a catalogue was left out.
type Rejection struct {
	// ID is the entry's id, made printable and bounded (it is not trusted).
	ID     string
	Reason string
}

// Parse converts a /models response body into entries. Entries that fail
// validation (see the package comment) are left out; ParseDetailed says which and
// why.
func Parse(body []byte) ([]Entry, error) {
	entries, _, err := ParseDetailed(body)
	return entries, err
}

// ParseDetailed is Parse plus the list of entries that were left out.
func ParseDetailed(body []byte) (entries []Entry, rejected []Rejection, err error) {
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, nil, fmt.Errorf("gateway: bad catalogue: %s", provider.SanitizeText(err.Error(), 200))
	}
	// The entries are decoded one at a time, and the count is checked before each: compact entries would otherwise
	// each become a large typed value before the limit refused them all.
	var data []rawModel
	if d := bytes.TrimSpace(env.Data); len(d) > 0 && !bytes.Equal(d, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(d))
		if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
			return nil, nil, errors.New("gateway: bad catalogue: data is not a list")
		}
		for dec.More() {
			if len(data) == MaxCatalogueEntries {
				return nil, nil, fmt.Errorf("gateway: the catalogue lists more than %d models; refusing it", MaxCatalogueEntries)
			}
			var m rawModel
			if err := dec.Decode(&m); err != nil {
				return nil, nil, fmt.Errorf("gateway: bad catalogue: %s", provider.SanitizeText(err.Error(), 200))
			}
			data = append(data, m)
		}
	}
	out := make([]Entry, 0, len(data))
	for _, m := range data {
		e, err := entryOf(m)
		if err != nil {
			rejected = append(rejected, Rejection{ID: provider.SanitizeText(m.ID, 80), Reason: err.Error()})
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model.ID < out[j].Model.ID })
	return out, rejected, nil
}

// entryOf builds and validates one entry.
func entryOf(m rawModel) (Entry, error) {
	in, err := perMillion(m.Pricing.Prompt)
	if err != nil {
		return Entry{}, fmt.Errorf("input price: %w", err)
	}
	outp, err := perMillion(m.Pricing.Completion)
	if err != nil {
		return Entry{}, fmt.Errorf("output price: %w", err)
	}
	read, err := perMillion(m.Pricing.InputCacheRead)
	if err != nil {
		return Entry{}, fmt.Errorf("cache read price: %w", err)
	}
	if m.Pricing.InputCacheRead == "" {
		read = in // no published cache price: cached tokens bill as input
	}
	write := in // no write premium
	unpriced := strings.TrimSpace(m.Pricing.Prompt) == "" && strings.TrimSpace(m.Pricing.Completion) == ""
	if c, ok := costOf(m.Cost); ok && unpriced {
		in, outp, read, write = *c.Input, *c.Output, *c.Input, *c.Input
		if c.CacheRead != nil {
			read = *c.CacheRead
		}
		if c.CacheWrite != nil {
			write = *c.CacheWrite
		}
		unpriced = false
	}
	maxOut := 0
	if m.TopProvider.MaxCompletionTokens != nil {
		maxOut = *m.TopProvider.MaxCompletionTokens
	}
	if maxOut == 0 {
		maxOut = m.Limit.Output
	}
	window := m.ContextLength
	if window == 0 {
		window = m.MaxModelLen
	}
	if window == 0 {
		window = m.Limit.Context
	}
	model := cost.Model{
		ID: m.ID, Provider: "gateway", ContextTokens: window, MaxOutput: maxOut,
		Price: cost.Price{
			InputPerM: in, OutputPerM: outp, CacheReadPerM: read,
			CacheWrite5mPerM: write, CacheWrite1hPerM: write,
		},
		Cache: cost.OpenAICacheModel(),
	}
	if err := model.Validate(); err != nil {
		return Entry{}, err
	}
	supported := m.SupportedParameters
	if m.Capabilities.Tools.Supported && !has(supported, "tools") {
		supported = append(supported, "tools")
	}
	if m.Capabilities.Reasoning.Supported && !has(supported, "reasoning") {
		supported = append(supported, "reasoning")
	}
	return Entry{
		Model:     model,
		Modality:  capability(m.Architecture.Modality),
		Supported: capabilities(supported),
		Endpoints: max(m.EndpointCount, 0),
		Unpriced:  unpriced,
	}, nil
}

// capability makes one capability word printable and bounded.
func capability(s string) string { return provider.SanitizeText(s, maxCapabilityBytes) }

// capabilities normalizes at most maxSupported capability entries and drops unrecognized values.
func capabilities(in []string) []string {
	if len(in) > maxSupported {
		in = in[:maxSupported]
	}
	var out []string
	for _, s := range in {
		if c := capability(s); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// perMillion converts a per-token decimal string to dollars per million tokens.
// An empty string is a price that was not published (0, which callers may
// replace); anything that is not a finite number is an error, never a price.
func perMillion(perToken string) (float64, error) {
	perToken = strings.TrimSpace(perToken)
	if perToken == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(perToken, 64)
	switch {
	case err != nil:
		return 0, errors.New("not a number")
	case math.IsNaN(f) || math.IsInf(f, 0):
		return 0, errors.New("not a finite number")
	}
	v := f * 1e6
	if math.IsInf(v, 0) {
		return 0, errors.New("out of range")
	}
	return v, nil
}

// Fetch downloads and parses the public catalogue at baseURL + "/models". It
// follows redirects only within the origin of baseURL, and reads at most
// MaxCatalogueBytes.
func Fetch(ctx context.Context, hc *http.Client, baseURL string) ([]Entry, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second, Transport: provider.ProxyTransport()}
	}
	hc = provider.HardenClient(hc)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		if re, ok := provider.AsRedirect(err); ok {
			return nil, fmt.Errorf("gateway: %w", re)
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gateway: catalogue returned http %d", resp.StatusCode)
	}
	b, err := provider.ReadCapped(resp.Body, MaxCatalogueBytes)
	if err != nil {
		return nil, fmt.Errorf("gateway: catalogue: %s", provider.SanitizeText(err.Error(), 200))
	}
	return Parse(b)
}

// Vet returns the entries of es that pass the checks Parse applies to a fresh
// download. Use it on a catalogue that comes from anywhere else (a cached copy on
// disk), so that an edited file cannot smuggle in numbers the network could not.
func Vet(es []Entry) []Entry {
	out := make([]Entry, 0, len(es))
	for _, e := range es {
		if e.Model.Validate() != nil || len(e.Supported) > maxSupported {
			continue
		}
		e.Modality = capability(e.Modality)
		e.Supported = capabilities(e.Supported)
		e.Endpoints = max(e.Endpoints, 0)
		out = append(out, e)
	}
	return out
}

// Table builds a cost table from entries, layered over base (so known vendors'
// own price entries survive). An entry the cost table refuses is skipped.
func Table(base *cost.Table, entries []Entry) *cost.Table {
	if base == nil {
		base = cost.NewTable()
	}
	for _, e := range entries {
		_ = base.Put(e.Model)
	}
	return base
}
