package gateway

import "testing"

// The price list prices a provider's models from either cost shape, keeps window and output limit, and leaves out a model with no
// usable price.
func TestParsePriceList(t *testing.T) {
	pl, err := ParsePriceList([]byte(`{
	 "openai": {"models": {"gpt-6.2-sol": {"limit": {"context": 400000, "output": 128000}, "cost": {"input": 2, "output": 10, "cache_read": 0.2}},
	                      "text-embedding-3-small": {"cost": {"input": 0.02}}}},
	 "OpenCode-Go": {"models": {"glm-5.3": {"cost": {"text": {"input": {"price": 0.6, "cache": {"read": 0.1}}, "output": {"price": 2.2}}}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(pl["openai"]) != 1 || pl["openai"][0].Model.ID != "gpt-6.2-sol" {
		t.Fatalf("openai: %+v", pl["openai"])
	}
	g := pl["openai"][0].Model
	if g.Price.InputPerM != 2 || g.Price.OutputPerM != 10 || g.Price.CacheReadPerM != 0.2 || g.ContextTokens != 400_000 || g.MaxOutput != 128_000 {
		t.Errorf("gpt-6.2-sol: %+v", g)
	}
	if o := pl["opencode-go"]; len(o) != 1 || o[0].Model.Price.OutputPerM != 2.2 {
		t.Errorf("opencode-go (names are lower-cased): %+v", o)
	}
}
