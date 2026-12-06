//go:build unix

package shell

import (
	"context"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
)

// classifyingPerm is a requester that can say what it would decide without asking: verdict for every request.
type classifyingPerm struct {
	verdict perm.Action
	checks  int
}

func (p *classifyingPerm) Check(context.Context, perm.Request) perm.Decision {
	p.checks++
	return perm.Decision{Allow: p.verdict == perm.Allow}
}

func (p *classifyingPerm) Classify(perm.Request) perm.Classification {
	return perm.Classification{Verdict: p.verdict}
}

// The command reviewer reads only a command the rules would let through: one they refuse or ask about already costs no review.
func TestTheReviewerSkipsACommandTheRulesDoNotAllow(t *testing.T) {
	for _, tc := range []struct {
		verdict perm.Action
		reviews int
	}{{perm.Deny, 0}, {perm.Ask, 0}, {perm.Allow, 1}} {
		reviews := 0
		h := newHarness(t, Options{Review: func(context.Context, string, string) (bool, string) {
			reviews++
			return false, ""
		}})
		p := &classifyingPerm{verdict: tc.verdict}
		env := h.env("a")
		env.Perm = p
		h.tryCall(context.Background(), env, "bash", map[string]any{"command": "rm -rf ./x"})
		if reviews != tc.reviews || p.checks != 1 {
			t.Errorf("%v: %d reviews (want %d), %d checks (want 1)", tc.verdict, reviews, tc.reviews, p.checks)
		}
	}
}
