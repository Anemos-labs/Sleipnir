package lessons

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/provider"
)

// Embedder turns texts into vectors, one per text, in order.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// Bounds of the HTTP embedder.
const (
	embedBatch       = 64       // texts per request
	maxEmbedResponse = 64 << 20 // bytes of one response read
	embedTimeout     = 60 * time.Second
	// stallPause is how long an endpoint that did not answer in time is not asked again: a search falls back to keywords at
	// once instead of waiting out the timeout on every call.
	stallPause = 5 * time.Minute
)

// stall remembers when an endpoint last failed to answer in time. It is safe for concurrent use.
type stall struct {
	mu    sync.Mutex
	until time.Time
}

// check is the error of a call made while the endpoint is paused, nil otherwise.
func (s *stall) check() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if left := time.Until(s.until); left > 0 {
		return fmt.Errorf("the endpoint did not answer in time a moment ago; it is asked again in %s", left.Round(time.Second))
	}
	return nil
}

// note pauses the endpoint when err, the error of a call made with ctx, is a timeout: the client's, or the deadline of ctx. A
// call the caller cancelled pauses nothing.
func (s *stall) note(ctx context.Context, err error) {
	var ne net.Error
	if !errors.Is(err, context.DeadlineExceeded) && !(errors.As(err, &ne) && ne.Timeout()) || errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	s.mu.Lock()
	s.until = time.Now().Add(stallPause)
	s.mu.Unlock()
}

// Usage is what an embeddings endpoint reported for the requests it answered.
type Usage struct {
	Requests     int
	PromptTokens int
	// Cost is in US dollars: each answer's usage.cost, else its tokens at the model's price (SetPrice); an answer without either
	// counts 0, never a guessed price.
	Cost float64
}

// add counts one answer of tokens tokens: what the endpoint reported it cost, else the tokens at perM dollars per million tokens
// (0, a price that is not known, counts nothing).
func (u *Usage) add(tokens int, cost *float64, perM float64) {
	u.Requests++
	u.PromptTokens += tokens
	switch {
	case cost != nil:
		if *cost > 0 {
			u.Cost += *cost
		}
	case tokens > 0 && perM > 0:
		u.Cost += float64(tokens) * perM / 1e6
	}
}

// HTTPEmbedder calls an OpenAI-compatible POST {base}/embeddings, with the credentials in the texts withheld (config.ScrubText).
// It is safe for concurrent use.
type HTTPEmbedder struct {
	url, apiKey, model string
	headers            map[string]string
	hc                 *http.Client
	keyErr             error // why the key must not be sent to this URL
	stall              *stall

	mu    sync.Mutex
	usage Usage
	perM  float64 // the model's price per million input tokens (SetPrice), 0 when it is not known
}

// SetPrice gives the model's known price in US dollars per million input tokens, which charges the tokens of an answer that
// reports no usage.cost; without it (or with 0) such an answer counts nothing. It returns e.
func (e *HTTPEmbedder) SetPrice(perM float64) *HTTPEmbedder {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.perM = max(perM, 0)
	return e
}

// NewHTTPEmbedder returns an embedder for model at baseURL (the API root, such as https://host/api/v1). apiKey goes in an
// Authorization: Bearer header when it is not empty, and only over https or to a loopback host. headers are added to every
// request. A nil client gets one that honours HTTPS_PROXY and the like, reports a refused proxy CONNECT as such, and times out
// after a minute; any client is wrapped so that redirects stay on the endpoint's origin. An endpoint that does not answer in time is
// not asked again for five minutes: its calls fail at once.
func NewHTTPEmbedder(baseURL, apiKey, model string, headers map[string]string, client *http.Client) *HTTPEmbedder {
	if client == nil {
		client = &http.Client{Timeout: embedTimeout, Transport: &http.Transport{
			Proxy:                  provider.ProxyFromEnvironment,
			OnProxyConnectResponse: provider.CheckProxyConnect,
			ForceAttemptHTTP2:      true,
			TLSHandshakeTimeout:    15 * time.Second,
			IdleConnTimeout:        90 * time.Second,
			DialContext:            (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		}}
	}
	base := strings.TrimRight(baseURL, "/")
	e := &HTTPEmbedder{url: base + "/embeddings", apiKey: apiKey, model: model, headers: headers, hc: provider.HardenClient(client), stall: &stall{}}
	if apiKey != "" {
		e.keyErr = provider.CheckKeyTransport(base)
	}
	return e
}

// Usage returns what the endpoint reported over the life of e.
func (e *HTTPEmbedder) Usage() Usage {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.usage
}

// TakeUsage returns what the endpoint reported since the last TakeUsage and starts counting again, so a caller can add each
// share to a session's spend exactly once.
func (e *HTTPEmbedder) TakeUsage() Usage {
	e.mu.Lock()
	defer e.mu.Unlock()
	u := e.usage
	e.usage = Usage{}
	return u
}

// Embed implements Embedder, in requests of at most 64 texts. No texts is no request.
func (e *HTTPEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if e.keyErr != nil {
		return nil, fmt.Errorf("embeddings: %w", e.keyErr)
	}
	if err := e.stall.check(); err != nil {
		return nil, fmt.Errorf("embeddings: %w", err)
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += embedBatch {
		vs, err := e.embed(ctx, texts[start:min(start+embedBatch, len(texts))])
		if err != nil {
			return nil, err
		}
		out = append(out, vs...)
	}
	return out, nil
}

// scrubAll is texts with their credentials withheld (config.ScrubText): what leaves for an embeddings or rerank endpoint (notes,
// archived turns, code) may hold a token.
func scrubAll(texts []string) []string {
	out := make([]string, len(texts))
	for i, t := range texts {
		out[i] = config.ScrubText(t)
	}
	return out
}

// embedResponse is the part of an embeddings answer that is read.
type embedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Usage struct {
		PromptTokens int      `json:"prompt_tokens"`
		Cost         *float64 `json:"cost"`
	} `json:"usage"`
}

// embed sends one request and returns its vectors in the order of texts.
func (e *HTTPEmbedder) embed(ctx context.Context, texts []string) ([][]float32, error) {
	body, err := json.Marshal(struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{e.model, scrubAll(texts)})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("embeddings: %w", err)
	}
	for k, v := range e.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	res, err := e.hc.Do(req)
	if err != nil {
		e.stall.note(ctx, err)
		return nil, fmt.Errorf("embeddings: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxEmbedResponse+1))
	if err != nil {
		e.stall.note(ctx, err)
		return nil, fmt.Errorf("embeddings: reading the answer: %w", err)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		msg := provider.SanitizeText(string(raw), 300)
		if msg == "" {
			msg = http.StatusText(res.StatusCode)
		}
		return nil, fmt.Errorf("embeddings: HTTP %d: %s", res.StatusCode, msg)
	}
	if len(raw) > maxEmbedResponse {
		return nil, fmt.Errorf("embeddings: the answer is larger than %d bytes", maxEmbedResponse)
	}
	var r embedResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("embeddings: the answer is not an embeddings response: %w", err)
	}
	e.mu.Lock()
	e.usage.add(r.Usage.PromptTokens, r.Usage.Cost, e.perM)
	e.mu.Unlock()
	if len(r.Data) != len(texts) {
		return nil, fmt.Errorf("embeddings: %d vectors for %d texts", len(r.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for _, d := range r.Data {
		switch {
		case d.Index < 0 || d.Index >= len(texts):
			return nil, fmt.Errorf("embeddings: vector index %d is out of range", d.Index)
		case out[d.Index] != nil:
			return nil, fmt.Errorf("embeddings: vector index %d appears twice", d.Index)
		case len(d.Embedding) == 0:
			return nil, errors.New("embeddings: an empty vector")
		}
		out[d.Index] = d.Embedding
	}
	return out, nil
}
