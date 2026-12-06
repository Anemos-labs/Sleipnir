package catalog

import (
	"slices"
	"sort"
	"testing"
)

// A model menu lists Heimdallm's models first, then each other provider's together in alphabetical order of provider; a favorite
// leads its own provider's models but does not take another provider's model out of its group.
func TestMenusListHeimdallmFirstAndEachProviderTogether(t *testing.T) {
	type m struct {
		ref string
		fav bool
	}
	rows := []m{{"openrouter/z-ai/glm", true}, {"anthropic/claude", false}, {"heimdallm/qwen/a", false}, {"heimdallm/b", true}, {"openrouter/a", false}, {"bare", false}}
	sort.SliceStable(rows, func(i, j int) bool { return MenuLess("", rows[i].ref, rows[i].fav, "", rows[j].ref, rows[j].fav) })
	var got []string
	for _, r := range rows {
		got = append(got, r.ref)
	}
	want := []string{"heimdallm/b", "heimdallm/qwen/a", "bare", "anthropic/claude", "openrouter/z-ai/glm", "openrouter/a"}
	if !slices.Equal(got, want) {
		t.Errorf("order %q, want %q", got, want)
	}
	if ProviderOf("heimdallm/qwen/qwen3") != "heimdallm" || ProviderOf("bare") != "" {
		t.Error("ProviderOf")
	}
}
