package session_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// fileRequest is the question about a file tool's call: tool on the file at path, with the call's input.
func fileRequest(tool, path string, input map[string]any) perm.Request {
	in, _ := json.Marshal(input)
	return perm.Request{Agent: "main", Tool: tool, Input: in, Paths: []string{path}, Summary: tool + " " + filepath.Base(path), Writes: true}
}

// The line chat shows what an edit is about to change before it asks, as the full chat and the web page do: the person approves the
// change, not the file's name.
func TestLineQuestionShowsTheChangeFirst(t *testing.T) {
	p := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(p, []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	session.TerminalPrompter(strings.NewReader("n\n"), &out)(context.Background(),
		fileRequest("edit", p, map[string]any{"path": p, "old_string": "two", "new_string": "TWO"}))
	got := out.String()
	change := strings.Index(got, "\n  -two\n  +TWO\n")
	if change < 0 || change > strings.Index(got, "  1 Yes") {
		t.Fatalf("the change is not shown before the answers:\n%s", got)
	}
	if strings.Contains(got, "--- ") || strings.Contains(got, "+++ ") {
		t.Errorf("the diff of one file repeats its name, which the question says:\n%s", got)
	}
}

// A change too long to be worth reading whole is cut where the full chat cuts it, and says how much more there is.
func TestLineQuestionBoundsTheChange(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.txt")
	var content strings.Builder
	for i := range 6000 {
		fmt.Fprintf(&content, "line %d\n", i)
	}
	var out strings.Builder
	session.TerminalPrompter(strings.NewReader("n\n"), &out)(context.Background(),
		fileRequest("write", p, map[string]any{"path": p, "content": content.String()}))
	got := out.String()
	// the hunk's header and 6000 lines, of which 4999 are shown and the rest counted
	if n := strings.Count(got, "\n  +line "); n != 4998 || !strings.Contains(got, "\n  … 1002 more lines\n") {
		t.Fatalf("%d lines of the change shown; the question ends %q", n, got[max(0, len(got)-300):])
	}
}
