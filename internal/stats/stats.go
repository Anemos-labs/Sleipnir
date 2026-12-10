// Package stats holds the few statistics a benchmark report needs: an interval on a proportion, quantiles, the mean and the
// spread of a sample. Everything is deterministic and uses the standard library only.
package stats

import (
	"math"
)

// Z95 is the normal quantile of a two-sided 95% interval.
const Z95 = 1.959963984540054

// Wilson returns the Wilson score interval for k successes in n trials, z the normal quantile (Z95 for 95%). Unlike the
// textbook interval it is sane at the ends: 0 of 10 still allows a few percent, 10 of 10 is not certainty. With no
// trials nothing is known, and the interval is [0, 1].
func Wilson(k, n int, z float64) (lo, hi float64) {
	if n <= 0 {
		return 0, 1
	}
	k = max(0, min(k, n))
	p, nf, z2 := float64(k)/float64(n), float64(n), z*z
	denom := 1 + z2/nf
	center := (p + z2/(2*nf)) / denom
	half := z * math.Sqrt(p*(1-p)/nf+z2/(4*nf*nf)) / denom
	return math.Max(0, center-half), math.Min(1, center+half)
}
