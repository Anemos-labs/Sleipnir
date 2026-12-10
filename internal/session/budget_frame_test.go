package session

import (
	"math"
	"strings"
	"testing"
)

// An agent sees the session's budget in its live view, in tenths, so it can plan around the limit that ends its run; a session
// with no budget, or a cost that is not a number, shows nothing.
func TestBudgetFrameShowsTheShareSpentInTenths(t *testing.T) {
	for _, c := range []struct {
		budget, spent float64
		want          string
	}{
		{0, 3, ""},
		{5, math.NaN(), ""},
		{5, 0, "about 0% of it is spent"},
		{5, 1.99, "about 30% of it is spent"},
		{5, 2.0, "about 40% of it is spent"},
		{5, 9, "about 100% of it is spent"},
	} {
		got := budgetFrame(c.budget, c.spent)
		if c.want == "" {
			if got != "" {
				t.Errorf("budgetFrame(%v, %v) = %q, want none", c.budget, c.spent, got)
			}
			continue
		}
		if !strings.Contains(got, c.want) || !strings.Contains(got, "$5.00") || !strings.HasPrefix(got, "<live budget>\n") || !strings.HasSuffix(got, "\n</live>") {
			t.Errorf("budgetFrame(%v, %v) = %q, want it to say %q", c.budget, c.spent, got, c.want)
		}
	}
	// Spending within one tenth leaves the block byte for byte the same, so it is not sent again.
	if budgetFrame(10, 4.1) != budgetFrame(10, 4.9) {
		t.Error("the block changed within one tenth of the budget")
	}
}
