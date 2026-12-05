package catalog

import (
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
)

// withListPrices prices the entries of src that its catalogue leaves unpriced (OpenAI's and Anthropic's lists give ids only, a
// ChatGPT plan's none) from the public price list, under the provider's name there; an entry the list does not know stays unpriced.
func withListPrices(src Source, es []gateway.Entry, pl gateway.PriceList) []gateway.Entry {
	if len(pl) == 0 || src.Name == "" {
		return es
	}
	name := src.Name
	if src.Plan || name == PlanProvider {
		name = "openai"
	}
	listed := pl[name]
	if len(listed) == 0 {
		return es
	}
	byID := make(map[string]gateway.Entry, len(listed))
	byNorm := make(map[string]gateway.Entry, len(listed))
	for _, e := range listed {
		byID[e.Model.ID] = e
		if _, ok := byNorm[cost.Normalize(e.Model.ID)]; !ok {
			byNorm[cost.Normalize(e.Model.ID)] = e
		}
	}
	out := make([]gateway.Entry, len(es))
	for i, e := range es {
		out[i] = e
		l, ok := byID[e.Model.ID]
		if !ok {
			l, ok = byNorm[cost.Normalize(e.Model.ID)]
		}
		if !ok {
			continue
		}
		if e.Model.Plan {
			out[i].Model.ListPrice = l.Model.Price // the list's current price over the built-in table's
			continue
		}
		if !e.Unpriced && e.Model.Price != (cost.Price{}) {
			continue // the provider's own price stands
		}
		out[i].Model.Price, out[i].Unpriced = l.Model.Price, false
		if out[i].Model.ContextTokens == 0 {
			out[i].Model.ContextTokens = l.Model.ContextTokens
		}
		if out[i].Model.MaxOutput == 0 {
			out[i].Model.MaxOutput = l.Model.MaxOutput
		}
	}
	return out
}
