package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/provider"
)

// Some marketplaces (Heimdallm) publish more than a catalogue: each model's endpoints with their live capacity, speed and verified
// input modalities (<base>/models/<id>/endpoints), and benchmark results per model (<base>/benchmarks). These readers return
// nothing, without error, from an endpoint that publishes neither.

// maxExtrasBytes bounds an endpoint or benchmark response.
const maxExtrasBytes = 16 << 20

// Endpoint is what a marketplace reports live about a model's serving: the slots in use and in all (requests it serves at once),
// output speed, time to first token and the day's uptime, all from its first endpoint, and whether image input was verified.
type Endpoint struct {
	SlotsUsed, SlotsTotal int
	TokensPerSecond       float64 // median over the last 30 minutes
	FirstTokenSeconds     float64 // median over the last 30 minutes
	UptimeDay             float64 // percent
	ImagesVerified        bool    // the marketplace checked that the endpoint takes images
	Healthy               bool
}

// FetchEndpoint reads the live report of model id at baseURL; ok is false when the marketplace publishes none.
func FetchEndpoint(ctx context.Context, hc *http.Client, baseURL, id string) (e Endpoint, ok bool) {
	var doc struct {
		Data struct {
			Endpoints []struct {
				Capacity *struct {
					Current int `json:"current"`
					Total   int `json:"total"`
				} `json:"capacity"`
				Throughput *struct {
					P50 float64 `json:"p50"`
				} `json:"throughput_last_30m"`
				TTFT *struct {
					P50 float64 `json:"p50"`
				} `json:"ttft_last_30m"`
				Uptime        float64 `json:"uptime_last_1d"`
				Health        string  `json:"health"`
				Qualification []struct {
					Capability string `json:"capability"`
					Status     string `json:"status"`
				} `json:"capability_qualification"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	if !getJSON(ctx, hc, strings.TrimRight(baseURL, "/")+"/models/"+escapeID(id)+"/endpoints", &doc) || len(doc.Data.Endpoints) == 0 {
		return Endpoint{}, false
	}
	ep := doc.Data.Endpoints[0]
	if ep.Capacity != nil && ep.Capacity.Total > 0 && ep.Capacity.Current >= 0 {
		e.SlotsUsed, e.SlotsTotal = min(ep.Capacity.Current, ep.Capacity.Total), ep.Capacity.Total
	}
	if ep.Throughput != nil && ep.Throughput.P50 > 0 && ep.Throughput.P50 < 1e6 {
		e.TokensPerSecond = ep.Throughput.P50
	}
	if ep.TTFT != nil && ep.TTFT.P50 > 0 && ep.TTFT.P50 < 1e5 {
		e.FirstTokenSeconds = ep.TTFT.P50
	}
	if ep.Uptime >= 0 && ep.Uptime <= 100 {
		e.UptimeDay = ep.Uptime
	}
	e.Healthy = ep.Health == "" || ep.Health == "healthy"
	for _, q := range ep.Qualification {
		if q.Capability == "input:image" && q.Status == "verified" {
			e.ImagesVerified = true
		}
	}
	return e, true
}

// Benchmarks are a marketplace's benchmark results: per model id, per suite (its default setting), a score from 0 to 1.
type Benchmarks map[string]map[string]float64

// FetchBenchmarks reads the benchmark results at baseURL; ok is false when the marketplace publishes none.
func FetchBenchmarks(ctx context.Context, hc *http.Client, baseURL string) (Benchmarks, bool) {
	var doc struct {
		Data struct {
			Variants []struct {
				ModelID string `json:"model_id"`
				Results []struct {
					Suite   string   `json:"suite_id"`
					Setting string   `json:"setting"`
					Score   *float64 `json:"score"`
				} `json:"results"`
			} `json:"variants"`
		} `json:"data"`
	}
	if !getJSON(ctx, hc, strings.TrimRight(baseURL, "/")+"/benchmarks", &doc) {
		return nil, false
	}
	out := Benchmarks{}
	for _, v := range doc.Data.Variants {
		id := provider.SanitizeText(v.ModelID, 200)
		for _, r := range v.Results {
			if r.Score == nil || *r.Score < 0 || *r.Score > 1 || (r.Setting != "" && r.Setting != "default") {
				continue
			}
			if out[id] == nil {
				out[id] = map[string]float64{}
			}
			out[id][provider.SanitizeText(r.Suite, 60)] = *r.Score
		}
	}
	return out, len(out) > 0
}

// escapeID escapes each segment of a model id for a URL path, keeping its slashes.
func escapeID(id string) string {
	segs := strings.Split(id, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// getJSON GETs u into v; false on any failure (no answer, a status other than 200, a body that is not v).
func getJSON(ctx context.Context, hc *http.Client, u string, v any) bool {
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second, Transport: provider.ProxyTransport()}
	}
	hc = provider.HardenClient(hc)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	b, err := provider.ReadCapped(resp.Body, maxExtrasBytes)
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// BenchmarkLine is a model's benchmark results in a few words for a prompt: the suites agents choose by, as whole percentages,
// in a fixed order ("" when none is known).
func BenchmarkLine(scores map[string]float64) string {
	var parts []string
	for _, s := range benchmarkSuites {
		if v, ok := scores[s.id]; ok {
			parts = append(parts, fmt.Sprintf("%s %d", s.label, int(v*100+0.5)))
		}
	}
	return strings.Join(parts, ", ")
}

// benchmarkSuites are the suites a prompt shows, by what an agent picks a model for: reasoning, instruction following, tool
// calling, long context, puzzles.
var benchmarkSuites = []struct{ id, label string }{
	{"gpqa-diamond", "GPQA"}, {"ifbench", "IFBench"}, {"bfcl-v4", "tools BFCL"}, {"mrcr-128k", "long-context MRCR"}, {"reasoning-gym", "Reasoning Gym"},
}
