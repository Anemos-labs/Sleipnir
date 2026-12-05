package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/provider"
)

// PriceListURL is the public price list (models.dev, the community catalogue opencode maintains): per provider, each model's
// prices in dollars per million tokens, context window and output limit. It prices the models whose own provider publishes
// none (OpenAI's and Anthropic's APIs list ids only), so that no price is written into the harness. Tests point it elsewhere.
var PriceListURL = "https://models.dev/api.json"

func init() {
	if testing.Testing() {
		// A test binary never reaches the public list: a test that needs one serves it and sets PriceListURL.
		PriceListURL = ""
	}
}

// MaxPriceListBytes bounds a price list download (the full list is a few megabytes).
const MaxPriceListBytes = 64 << 20

// PriceList is the public price list: each provider's priced entries, by the provider's name as the list spells it
// ("openai", "anthropic", "opencode", "opencode-go").
type PriceList map[string][]Entry

// FetchPriceList downloads and parses the price list at PriceListURL.
func FetchPriceList(ctx context.Context, hc *http.Client) (PriceList, error) {
	if PriceListURL == "" {
		return nil, errors.New("price list: no address")
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second, Transport: provider.ProxyTransport()}
	}
	hc = provider.HardenClient(hc)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, PriceListURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("price list: http %d", resp.StatusCode)
	}
	b, err := provider.ReadCapped(resp.Body, MaxPriceListBytes)
	if err != nil {
		return nil, fmt.Errorf("price list: %s", provider.SanitizeText(err.Error(), 200))
	}
	return ParsePriceList(b)
}

// ParsePriceList reads a models.dev-shaped list: {"<provider>": {"models": {"<id>": {"limit": {...}, "cost": {...}}}}}. A model
// without a usable price is left out (the list prices what its provider does not); every entry passes the checks a catalogue's do.
func ParsePriceList(body []byte) (PriceList, error) {
	var raw map[string]struct {
		Models map[string]struct {
			ID    string          `json:"id"`
			Limit json.RawMessage `json:"limit"`
			Cost  json.RawMessage `json:"cost"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("price list: %s", provider.SanitizeText(err.Error(), 200))
	}
	out := PriceList{}
	n := 0
	for name, p := range raw {
		name = strings.ToLower(provider.SanitizeText(name, 80))
		for id, m := range p.Models {
			if n++; n > MaxCatalogueEntries {
				return nil, errors.New("price list: too many models")
			}
			if _, ok := costOf(m.Cost); !ok {
				continue
			}
			rm := rawModel{ID: id, Cost: m.Cost}
			if len(bytes.TrimSpace(m.Limit)) > 0 {
				_ = json.Unmarshal(m.Limit, &rm.Limit)
			}
			e, err := entryOf(rm)
			if err != nil || e.Unpriced {
				continue
			}
			out[name] = append(out[name], e)
		}
		sort.Slice(out[name], func(i, j int) bool { return out[name][i].Model.ID < out[name][j].Model.ID })
	}
	return out, nil
}

// Vet keeps the entries of every provider that pass the checks of a fresh download (a copy kept on disk is not trusted more).
func (pl PriceList) Vet() PriceList {
	out := PriceList{}
	for name, es := range pl {
		if es = Vet(es); len(es) > 0 {
			out[name] = es
		}
	}
	return out
}
