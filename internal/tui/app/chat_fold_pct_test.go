package app

import (
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/tui/state"
	"github.com/anemos-labs/sleipnir/internal/tui/widget"
)

// A compaction's saving is rounded as the web page rounds the same compaction's row: 17,302 tokens folded to 7,518 is 56.55%
// smaller, which both interfaces say as 57%.
func TestAFoldRecordRoundsItsSavingAsTheWebDoes(t *testing.T) {
	k := newChatLook(Look{Theme: widget.DefaultTheme(), Palette: widget.DefaultPalette(), Unicode: true})
	for _, c := range []struct {
		before, after int
		want          string
	}{{17302, 7518, "−57%"}, {1000, 900, "−10%"}, {1000, 995, "−1%"}, {1000, 996, "−0%"}} {
		line := k.foldRecord(state.Compaction{Before: c.before, After: c.after}, "", 200)[0].Plain()
		if !strings.Contains(line, c.want) {
			t.Errorf("%d → %d: %q, want %s", c.before, c.after, line, c.want)
		}
	}
}

// A compaction whose compactor patch could not be used says so in the chat, as the web's row of it does; one that used it does not.
func TestAFoldRecordSaysTheHarnessFoldedIt(t *testing.T) {
	k := newChatLook(Look{Theme: widget.DefaultTheme(), Palette: widget.DefaultPalette(), Unicode: true})
	if line := k.foldRecord(state.Compaction{Before: 9000, After: 1000, Fallback: true}, "", 200)[0].Plain(); !strings.Contains(line, compactFallbackNote) {
		t.Errorf("a fallback compaction: %q", line)
	}
	if line := k.foldRecord(state.Compaction{Before: 9000, After: 1000}, "", 200)[0].Plain(); strings.Contains(line, "harness") {
		t.Errorf("a compaction the compactor wrote: %q", line)
	}
	if line := k.foldRecord(state.Compaction{Before: 9000, After: 1000, Mode: "emergency", Fallback: true}, "", 200)[0].Plain(); strings.Contains(line, "harness") {
		t.Errorf("the safety net, which asks no compactor: %q", line)
	}
}

// The compactor's summary follows the fold's line, wrapped to the width and indented under it, as the web page shows it.
func TestAFoldShowsTheCompactorsSummary(t *testing.T) {
	k := newChatLook(Look{Theme: widget.DefaultTheme(), Palette: widget.DefaultPalette(), Unicode: true})
	sum := "Added limit and offset to the users endpoint; the ordering test still fails. Next: sort by id and run the tests again."
	lines := k.foldRecord(state.Compaction{Before: 9000, After: 1000, Summary: sum}, "", 40)
	var rest []string
	for _, l := range lines[1:] {
		if !strings.HasPrefix(l.Plain(), "  ") || l.Width() > 40 {
			t.Errorf("summary line %q", l.Plain())
		}
		rest = append(rest, strings.TrimSpace(l.Plain()))
	}
	if len(lines) < 3 || strings.Join(rest, " ") != sum {
		t.Errorf("summary under the fold: %q", rest)
	}
	if n := len(k.foldRecord(state.Compaction{Before: 9000, After: 1000}, "", 40)); n != 1 {
		t.Errorf("no summary, %d lines", n)
	}
}

// A step fold names the finished plan step on its line, as the web page's row does.
func TestAStepFoldNamesItsStep(t *testing.T) {
	k := newChatLook(Look{Theme: widget.DefaultTheme(), Palette: widget.DefaultPalette(), Unicode: true})
	lines := k.foldRecord(state.Compaction{Before: 9000, After: 1000, Step: "write the parser"}, "", 200)
	if !strings.Contains(lines[0].Plain(), "step done: write the parser") {
		t.Errorf("fold line %q", lines[0].Plain())
	}
}
