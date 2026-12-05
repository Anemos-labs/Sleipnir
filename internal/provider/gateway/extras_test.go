package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A marketplace's live endpoint report and benchmark results are read; a provider that publishes neither gives nothing.
func TestEndpointAndBenchmarks(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models/inclusionai/ling-3.2-air/endpoints", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"endpoints":[{"capacity":{"current":4,"total":24},"throughput_last_30m":{"p50":36.4},"ttft_last_30m":{"p50":2.1},"uptime_last_1d":98.9,"health":"healthy","capability_qualification":[{"capability":"input:image","status":"verified"}]}]}}`))
	})
	mux.HandleFunc("/v1/benchmarks", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"variants":[{"model_id":"inclusionai/ling-3.2-air","results":[{"suite_id":"gpqa-diamond","setting":"default","score":0.4975},{"suite_id":"gpqa-diamond","setting":"reasoning-high","score":0.51},{"suite_id":"bfcl-v4","setting":"default","score":0.818},{"suite_id":"mrcr-128k","setting":"default","score":0.974},{"suite_id":"x","score":7}]}]}}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ep, ok := FetchEndpoint(t.Context(), srv.Client(), srv.URL+"/v1", "inclusionai/ling-3.2-air")
	if !ok || ep.SlotsUsed != 4 || ep.SlotsTotal != 24 || ep.TokensPerSecond != 36.4 || !ep.ImagesVerified || !ep.Healthy {
		t.Fatalf("endpoint: %+v %v", ep, ok)
	}
	if _, ok := FetchEndpoint(t.Context(), srv.Client(), srv.URL+"/v1", "other/model"); ok {
		t.Error("a model with no report gave one")
	}
	b, ok := FetchBenchmarks(t.Context(), srv.Client(), srv.URL+"/v1")
	if !ok {
		t.Fatal("no benchmarks")
	}
	if line := BenchmarkLine(b["inclusionai/ling-3.2-air"]); line != "GPQA 50, tools BFCL 82, long-context MRCR 97" {
		t.Errorf("benchmark line %q", line)
	}
}
