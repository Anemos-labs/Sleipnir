package agent

import (
	"strings"
	"testing"
	"time"
)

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
