package catalog

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
)

// Entries a provider's catalogue leaves unpriced take the price list's price under the provider's name; a priced entry keeps
// its own; a ChatGPT plan's model takes the API's list price as its ListPrice.
func TestUnpricedEntriesTakeTheListPrice(t *testing.T) {
	listed := func(id string, in, out float64) gateway.Entry {
		return gateway.Entry{Model: cost.Model{ID: id, ContextTokens: 400_000, Price: cost.Price{InputPerM: in, OutputPerM: out, CacheReadPerM: in / 10}}}
	}
	pl := gateway.PriceList{"openai": {listed("gpt-6.2-sol", 2, 10)}, "opencode-go": {listed("glm-5.3", 0.6, 2.2)}}
	es := withListPrices(Source{Name: "openai"}, []gateway.Entry{{Model: cost.Model{ID: "gpt-6.2-sol"}, Unpriced: true}, {Model: cost.Model{ID: "gpt-x"}, Unpriced: true}}, pl)
	if es[0].Unpriced || es[0].Model.Price.OutputPerM != 10 || es[0].Model.ContextTokens != 400_000 || !es[1].Unpriced {
		t.Errorf("openai entries: %+v", es)
	}
	own := withListPrices(Source{Name: "opencode-go"}, []gateway.Entry{{Model: cost.Model{ID: "glm-5.3", Price: cost.Price{InputPerM: 1, OutputPerM: 3}}}}, pl)
	if own[0].Model.Price.OutputPerM != 3 {
		t.Errorf("a priced entry lost its own price: %+v", own[0])
	}
	plan := withListPrices(Source{Name: "chatgpt", Plan: true}, []gateway.Entry{{Model: cost.Model{ID: "gpt-6.2-sol", Plan: true, Provider: PlanProvider}}}, pl)
	if plan[0].Model.ListPrice.OutputPerM != 10 || plan[0].Model.Price != (cost.Price{}) {
		t.Errorf("plan entry: %+v", plan[0])
	}
}
