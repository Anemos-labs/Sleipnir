package tools_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/tools"
)

// A long output without a line break near the cut (minified code, CJK text, one long grep line) is cut between characters, never
// inside one: a broken byte sequence would reach the prompt.
func TestTruncateNeverSplitsACharacter(t *testing.T) {
	for _, s := range []string{strings.Repeat("é", 1000), strings.Repeat("日本語", 500), strings.Repeat("a😀", 400)} {
		for max := 50; max < 120; max++ {
			out, cut := tools.Truncate(s, max)
			if !cut || !utf8.ValidString(out) {
				t.Fatalf("Truncate(%q…, %d) = %q (cut %v)", s[:6], max, out, cut)
			}
		}
	}
}
