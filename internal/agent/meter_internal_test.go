package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/provider"
)

func TestMeterPaybackEligibility(t *testing.T) {
	a := &Agent{}
	a.cfg.Model = cost.Model{Price: cost.Price{InputPerM: 2, OutputPerM: 10, CacheReadPerM: .2}}
	st := kv.State{ThreadTokens: 20_000, W: a.cfg.Model.Price.Weights(), Write: 1}
	if n := a.breakEvenLocked(st); n <= 0 {
		t.Fatal("missing estimate for priced automatic cache")
	}
	st.Explicit = true
	if a.breakEvenLocked(st) != 0 {
		t.Fatal("missing effective write rate")
	}
	st.Explicit = false
	a.cfg.Compactor = struct{ provider.Provider }{}
	a.cfg.CompactorModel = cost.Fallback("unlisted")
	if a.breakEvenLocked(st) != 0 {
		t.Fatal("placeholder compactor price exposed as payback")
	}
}

func TestMeterCacheEconomics(t *testing.T) {
	a := &Agent{promptTokens: 1000, reportsCache: true, lastReadRatio: .825}
	a.cfg.Now = time.Now
	a.comp.breakEven = 37
	a.cfg.Model = cost.Model{Provider: "anthropic", Cache: cost.CacheModel{Explicit: true}, Price: cost.Price{
		InputPerM: 2, CacheReadPerM: .2, OutputPerM: 10, CacheWrite5mPerM: 2.5, CacheWrite1hPerM: 4,
	}}
	got := a.meter(2, 0)
	for _, want := range []string{"last input cached 82.5%", "est USD/M tokens: input 2, read 0.2, output 10, write5m 2.5, write1h 4"} {
		if !strings.Contains(got, want) {
			t.Errorf("meter %q missing %q", got, want)
		}
	}
	if !strings.Contains(got, "est compaction break-even: 37 cached requests") {
		t.Errorf("missing planner estimate: %q", got)
	}
	a.comp.running = true
	if strings.Contains(a.meter(2, 0), "break-even") {
		t.Error("estimated a second compaction while one is running")
	}
	a.comp.running = false
	a.lastReadRatio = 0
	if strings.Contains(a.meter(2, 0), "break-even") {
		t.Error("estimated warm payback without cache hits")
	}
	a.cfg.Model = cost.Fallback("unlisted")
	if got := a.meter(3, 0); !strings.Contains(got, "no cache reads reported") || strings.Contains(got, "USD/M") {
		t.Errorf("expected no reported reads without fallback prices: %q", got)
	}
	a.lastReadRatio = -1
	a.cfg.Model = cost.Model{Price: cost.Price{InputPerM: .5, OutputPerM: 2}}
	if got := a.meter(4, 0); strings.Contains(got, "cached") || strings.Contains(got, "read ") || !strings.Contains(got, "input 0.5, output 2") {
		t.Errorf("missing usage or cache rates must not look like zero: %q", got)
	}
	a.cfg.Model.Price.CacheReadPerM = .5
	if got := a.meter(5, 0); strings.Contains(got, "read ") {
		t.Errorf("gateway input-rate fallback presented as a published read rate: %q", got)
	}
}

func TestMeterContextCapacity(t *testing.T) {
	a := &Agent{promptTokens: 32_000}
	a.cfg.Now = time.Now
	for _, tc := range []struct {
		window  int
		guessed bool
		want    string
	}{
		{128_000, false, "context 32000/128000 tokens (25%)"},
		{200_000, true, "context 32k tokens"},
		{0, false, "context 32k tokens"},
	} {
		a.cfg.Model.ContextTokens = tc.window
		a.cfg.Model.WindowGuessed = tc.guessed
		if got := a.meter(1, 0); !strings.Contains(got, tc.want+" · ") {
			t.Errorf("meter %q, want %q", got, tc.want)
		}
	}
}

func TestMeterFormats(t *testing.T) {
	for n, want := range map[int]string{850: "850 tokens", 48_400: "48k tokens", 1_234_000: "1.2M tokens"} {
		if got := meterTokens(n); got != want {
			t.Errorf("meterTokens(%d) = %q, want %q", n, got, want)
		}
	}
	for d, want := range map[time.Duration]string{30 * time.Second: "under a minute", 7 * time.Minute: "7 min", 65 * time.Minute: "1 h 05 min"} {
		if got := meterElapsed(d); got != want {
			t.Errorf("meterElapsed(%v) = %q, want %q", d, got, want)
		}
	}
}
