package translate

import (
	"encoding/json"
	"strings"
	"testing"
)

// The arguments a call's detail shows say when they were cut to DetailMaxInput bytes, counted in bytes: a write of multibyte text
// that is fewer characters than the limit but more bytes is cut and says so, so a page does not mistake it for whole arguments.
func TestADetailSaysWhenItsArgumentsWereCut(t *testing.T) {
	small, _ := json.Marshal(map[string]any{"path": "a.go", "content": "package a\n"})
	if s, cut := indentInput(small); cut || !strings.Contains(s, `"content"`) {
		t.Errorf("small arguments: cut %v, %q", cut, s)
	}
	text := strings.Repeat("ж", 140_000) // 140,000 characters, 280,000 bytes: past the limit in bytes only
	big, _ := json.Marshal(map[string]any{"path": "big.txt", "content": text})
	s, cut := indentInput(big)
	if !cut {
		t.Fatalf("arguments of %d bytes were not said to be cut", len(big))
	}
	if len(s) > DetailMaxInput+200 {
		t.Errorf("shown %d bytes, past the limit", len(s))
	}
}
