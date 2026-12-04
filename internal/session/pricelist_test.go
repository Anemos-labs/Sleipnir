package session

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/provider/gateway"
)

// A model the provider does not price takes the list's price under its provider's name (a ChatGPT plan's under openai's), with
// the list's window when its own is a guess; a model the list does not know is left as it was.
func TestFromPriceList(t *testing.T) {
	pl := gateway.PriceList{"openai": {{Model: cost.Model{ID: "gpt-6.2-sol", ContextTokens: 400_000, MaxOutput: 128_000, Price: cost.Price{InputPerM: 2, OutputPerM: 10, CacheReadPerM: 0.2}}}}}
	m, ok := fromPriceList(pl, "openai", cost.Model{ID: "gpt-6.2-sol", Provider: "unknown", ContextTokens: 200_000, WindowGuessed: true})
	if !ok || m.Price.OutputPerM != 10 || m.ContextTokens != 400_000 || m.WindowGuessed || m.Provider != "openai" {
		t.Errorf("priced: %+v %v", m, ok)
	}
	if _, ok := fromPriceList(pl, "chatgpt", cost.Model{ID: "gpt-6.2-sol"}); !ok {
		t.Error("a ChatGPT plan's model is not looked up under openai")
	}
	if m, ok := fromPriceList(pl, "openai", cost.Model{ID: "gpt-unknown", Price: cost.Price{InputPerM: 9}}); ok || m.Price.InputPerM != 9 {
		t.Errorf("an unlisted model changed: %+v %v", m, ok)
	}
}

// A price list that cannot be downloaded is not asked again at every session start for an hour: a network that drops the
// connection would hold up each start by the download's timeout.
func TestPriceListFailureIsNotRetriedAtOnce(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()
	old := gateway.PriceListURL
	gateway.PriceListURL = srv.URL
	defer func() { gateway.PriceListURL = old }()
	dir := t.TempDir()
	for range 3 {
		if pl := LoadPriceList(context.Background(), dir, false); pl != nil {
			t.Fatalf("a list from a failing server: %v", pl)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("the list was asked for %d times; want once", n)
	}
	// A failure an hour old is tried again.
	stamp := filepath.Join(dir, "pricelist.json.failed")
	past := time.Now().Add(-2 * priceListRetry)
	if err := os.Chtimes(stamp, past, past); err != nil {
		t.Fatal(err)
	}
	LoadPriceList(context.Background(), dir, false)
	if n := hits.Load(); n != 2 {
		t.Fatalf("an old failure stopped the download: %d asks", n)
	}
}
