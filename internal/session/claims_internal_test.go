package session

import "testing"

// Without agents to ask about, a claim holds.
func TestAClaimHoldsWithoutATree(t *testing.T) {
	if !(&Session{}).holdsClaim("a-1", "b-1") {
		t.Error("a claim was released in a session without a tree")
	}
}
