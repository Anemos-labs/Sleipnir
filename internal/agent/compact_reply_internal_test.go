package agent

import (
	"testing"

	"github.com/anemos-labs/sleipnir/internal/core"
)

// A patch that the endpoint filed under reasoning is read from there, and only when the reply says nothing else and the reasoning is
// the object itself.
func TestPatchText(t *testing.T) {
	think, text := func(s string) core.Block { return core.Block{Kind: core.BlockThinking, Text: s} }, core.Text
	for _, c := range []struct {
		blocks []core.Block
		want   string
	}{
		{[]core.Block{think(`{"keep_from":"t3"}`)}, `{"keep_from":"t3"}`},
		{[]core.Block{think(`{"keep_from":"t3"}`), text(`{"keep_from":"t9"}`)}, `{"keep_from":"t9"}`},
		{[]core.Block{think(`Perhaps {"keep_from":"t3"}?`)}, ""},
	} {
		if got := patchText(core.Turn{Blocks: c.blocks}); got != c.want {
			t.Errorf("%v: %q", c.blocks, got)
		}
	}
}
