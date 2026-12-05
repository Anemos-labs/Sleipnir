package translate

import (
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/tui/state"
)

// Some events have no row of their own in the page's vocabulary but a line in the terminal's feed: a child agent started, finished,
// failed, was cancelled or closed, its worktree merged into its parent's directory (or not), a compaction that was rejected, the
// shared prefix re-written, a panic of an output sink, the budget spent or nearly spent, and a background job that ended. The State
// writes that line for the terminal; the translator reads the lines an event wrote from the same State and sends them as system rows,
// so the page says what the terminal says and the two cannot drift.

// feedRows sends the lines the State's feed received for the log event being applied as system rows of the main agent's channel. A
// child agent's start, end and merge are part of the conversation and are always sent (there are as many as the tree's agent events,
// which are bounded by its limits); the other lines are held to the rate limit of notices (past it the rows are counted into one that
// lists them). Each row carries the line's agent, and its small print after the text.
func (t *Translator) feedRows(_ events.Event, ts float64, at int64) {
	for _, l := range t.d.fed {
		who := ""
		if !nonAgent(l.Agent) {
			who = uiID(l.Agent)
		}
		r := sysOf(mainID, feedGlyph(l.Glyph), feedText(l), who)
		if lifecycle(l.Kind) {
			t.put(r, ts, at, nil)
		} else {
			t.noticeRow(r, ts, at)
		}
	}
}

// lifecycle reports whether a feed line is a child agent's start, end or merge.
func lifecycle(k state.FeedKind) bool {
	return k == state.FeedSpawn || k == state.FeedEnd || k == state.FeedMerge
}

// feedText is the text of a feed line with its small print after it.
func feedText(l state.FeedLine) string {
	if l.Detail == "" {
		return l.Text
	}
	return l.Text + " · " + l.Detail
}

// feedGlyph is the mark of a system row for a feed line's glyph: the line's own, and the page's mark for a plain note (the
// terminal's middle dot) in its place.
func feedGlyph(g string) string {
	if g == "" || g == state.GlyphInfo {
		return "◇"
	}
	return g
}
