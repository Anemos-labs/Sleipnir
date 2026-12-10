package agent

import (
	"testing"
	"time"
)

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
