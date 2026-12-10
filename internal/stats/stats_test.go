package stats

import (
	"math"
	"testing"
)

func near(a, b, eps float64) bool { return math.Abs(a-b) <= eps }

func TestWilsonKnownValues(t *testing.T) {
	cases := []struct {
		k, n   int
		lo, hi float64
		why    string
	}{
		{7, 10, 0.3968, 0.8922, "the textbook example"},
		{0, 10, 0, 0.2775, "no successes still allow a few percent"},
		{10, 10, 0.7225, 1, "all successes are not certainty"},
		{50, 100, 0.4038, 0.5962, "a fair coin, a hundred flips"},
		{1, 1, 0.2065, 1, "one trial says little"},
	}
	for _, c := range cases {
		lo, hi := Wilson(c.k, c.n, Z95)
		if !near(lo, c.lo, 0.0005) || !near(hi, c.hi, 0.0005) {
			t.Errorf("Wilson(%d, %d) = [%.4f, %.4f], want [%.4f, %.4f] (%s)", c.k, c.n, lo, hi, c.lo, c.hi, c.why)
		}
	}
	if lo, hi := Wilson(0, 0, Z95); lo != 0 || hi != 1 {
		t.Errorf("no trials: [%v, %v], want [0, 1]", lo, hi)
	}
	// Out-of-range counts are clamped, never NaN.
	if lo, hi := Wilson(12, 10, Z95); math.IsNaN(lo) || math.IsNaN(hi) || hi > 1 {
		t.Errorf("clamping: [%v, %v]", lo, hi)
	}
}

func TestWilsonNarrowsWithMoreTrials(t *testing.T) {
	prev := 2.0
	for _, n := range []int{10, 40, 160, 640} {
		lo, hi := Wilson(n/2, n, Z95)
		if w := hi - lo; w >= prev {
			t.Errorf("n=%d: width %.4f did not shrink from %.4f", n, w, prev)
		} else {
			prev = w
		}
		if !(lo < 0.5 && 0.5 < hi) {
			t.Errorf("n=%d: [%v, %v] must contain the observed rate", n, lo, hi)
		}
	}
}
