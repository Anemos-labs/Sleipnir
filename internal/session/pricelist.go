package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
)

// sourcePriceList is where a model's prices came from when the public price list gave them (gateway.PriceListURL).
const sourcePriceList = "price list"

// priceListTTL is how long a downloaded price list is trusted before it is downloaded again, and priceListRetry how long after a
// download failed none is tried again (a failure is noted in pricelist.json.failed under the cache directory).
const (
	priceListTTL   = 24 * time.Hour
	priceListRetry = time.Hour
)

// priceListMu serializes the price list's download and cache file across the sessions of one process.
var priceListMu sync.Mutex

// LoadPriceList is the public price list: the copy kept under cacheDir (pricelist.json) when it is younger than priceListTTL (any
// age when offline), else a download of ten seconds at most, which is then kept; an older copy stands in for a download that fails.
// A download that failed is not tried again for priceListRetry, in this process or another. nil when there is neither.
func LoadPriceList(ctx context.Context, cacheDir string, offline bool) gateway.PriceList {
	priceListMu.Lock()
	defer priceListMu.Unlock()
	path := filepath.Join(cacheDir, "pricelist.json")
	var kept gateway.PriceList
	if st, err := os.Stat(path); err == nil {
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &kept) == nil {
			kept = kept.Vet()
			if offline || time.Since(st.ModTime()) < priceListTTL {
				return kept
			}
		}
	}
	if offline || cacheDir == "" {
		return kept
	}
	failed := path + ".failed"
	if st, err := os.Stat(failed); err == nil && time.Since(st.ModTime()) < priceListRetry {
		return kept
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pl, err := gateway.FetchPriceList(cctx, nil)
	if err != nil || len(pl) == 0 {
		if ctx.Err() == nil && os.MkdirAll(cacheDir, 0o700) == nil && os.WriteFile(failed, nil, 0o600) == nil { // the caller's own end is not the list's failure
			now := time.Now()
			_ = os.Chtimes(failed, now, now)
		}
		return kept
	}
	_ = os.Remove(failed)
	if b, err := json.Marshal(pl); err == nil {
		unlock := config.WriteLock(path)
		if os.MkdirAll(cacheDir, 0o700) == nil {
			tmp := path + ".tmp"
			if os.WriteFile(tmp, b, 0o600) == nil {
				_ = os.Rename(tmp, path)
			}
		}
		unlock()
	}
	return pl
}

// priceListNames maps a provider's name in Sleipnir to its name in the price list where they differ: a ChatGPT plan's models
// are the API's.
var priceListNames = map[string]string{"chatgpt": "openai"}

// fromPriceList prices m from the price list entry of its provider, keeping m's cache behaviour and the window m knows when the
// entry gives none; ok is false when the list does not price the model.
func fromPriceList(pl gateway.PriceList, providerName string, m cost.Model) (cost.Model, bool) {
	name := providerName
	if n, ok := priceListNames[name]; ok {
		name = n
	}
	e, ok := findEntry(pl[name], m.ID)
	if !ok || e.Unpriced {
		return m, false
	}
	m.Price = e.Model.Price
	if m.Cache.Explicit {
		// An explicit-breakpoint cache bills writes at a premium the list states only as a 5-minute write; the 1-hour one is twice
		// the input price, as the providers publish it.
		m.Price.CacheWrite1hPerM = 2 * m.Price.InputPerM
	}
	if m.Provider == "unknown" {
		m.Provider = name
	}
	if e.Model.ContextTokens > 0 && (m.WindowGuessed || m.ContextTokens == 0) {
		m.ContextTokens, m.WindowGuessed = e.Model.ContextTokens, false
	}
	if e.Model.MaxOutput > 0 && m.MaxOutput == 0 {
		m.MaxOutput = e.Model.MaxOutput
	}
	return m, true
}

// priceList is the session's price list, loaded once.
func (s *Session) priceList(ctx context.Context) gateway.PriceList {
	s.priceListOnce.Do(func() { s.prices = LoadPriceList(ctx, s.cacheDir(), s.opts.Offline) })
	return s.prices
}
