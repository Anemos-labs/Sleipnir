package widget

import (
	"testing"
	"time"
)

// A turn's time is said in whole seconds, as the web page's line under a turn says it (U.elapsed, elapsed.test.mjs holds the same
// table): a time rounded to the second is not then written with tenths.
func TestElapsedIsWholeSeconds(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"}, {400 * time.Millisecond, "0s"}, {1200 * time.Millisecond, "1s"}, {9600 * time.Millisecond, "10s"}, {45 * time.Second, "45s"},
		{125 * time.Second, "2m05s"}, {3599 * time.Second, "59m59s"}, {3780 * time.Second, "1h03m"},
	} {
		if got := Elapsed(c.d); got != c.want {
			t.Errorf("Elapsed(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
