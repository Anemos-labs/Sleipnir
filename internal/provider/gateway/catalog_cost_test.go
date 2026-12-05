package gateway

import "testing"

// A catalogue in the models.dev style prices its entries: opencode's nested per-modality cost and models.dev's flat one, with
// the window and output limit from limit; a cost of another shape leaves the entry unpriced, not the catalogue refused.
func TestModelsDevStyleCostsArePrices(t *testing.T) {
	body := []byte(`{"data":[
	 {"id":"deepseek-v4.1-flash","limit":{"context":1000000,"output":384000},"capabilities":{"tools":{"supported":true},"reasoning":{"supported":true}},
	  "cost":{"text":{"input":{"price":0.15,"cache":{"read":0.003}},"output":{"price":0.6}}}},
	 {"id":"flat-model","limit":{"context":200000,"output":64000},"cost":{"input":5,"output":25,"cache_read":0.5,"cache_write":6.25}},
	 {"id":"odd-model","cost":"free"}
	]}`)
	es, rejected, err := ParseDetailed(body)
	if err != nil || len(rejected) != 0 {
		t.Fatalf("parse: %v, rejected %+v", err, rejected)
	}
	by := map[string]Entry{}
	for _, e := range es {
		by[e.Model.ID] = e
	}
	d := by["deepseek-v4.1-flash"]
	if d.Unpriced || d.Model.Price.InputPerM != 0.15 || d.Model.Price.OutputPerM != 0.6 || d.Model.Price.CacheReadPerM != 0.003 ||
		d.Model.ContextTokens != 1_000_000 || d.Model.MaxOutput != 384_000 {
		t.Errorf("opencode entry: %+v", d)
	}
	if !d.SupportsTools() || !d.SupportsReasoning() {
		t.Errorf("opencode capabilities not read: %v", d.Supported)
	}
	f := by["flat-model"]
	if f.Unpriced || f.Model.Price.InputPerM != 5 || f.Model.Price.CacheWrite5mPerM != 6.25 || f.Model.ContextTokens != 200_000 {
		t.Errorf("flat entry: %+v", f)
	}
	if o, ok := by["odd-model"]; !ok || !o.Unpriced {
		t.Errorf("an entry with a cost of another shape: %+v (listed %v)", o, ok)
	}
}
