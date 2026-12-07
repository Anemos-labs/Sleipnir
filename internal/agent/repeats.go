package agent

import (
	"strconv"
	"strings"
)

// The looped-answer guard.
//
// A model that is stuck (a small one, or one facing a refusal it cannot get round) stops calling tools and says the same thing
// over and over: the same answer, turn after turn, word for word. The failed-call guard (repeat.go) only sees repeated calls;
// this guard sees the answers themselves. An answer that is the same as the last one (or the one before it, so a repeat next
// to its predecessor still counts) extends the run; at answerRepeatNudge in a row the model is told so, with a bounded number
// of nudges per run, and the run goes on. The guard never ends a run for looping: the nudge is the harness's way out, never
// its verdict.

const (
	// answerRepeatNudge is how many answers in a row that are the same as the last one (or one before it) trip the nudge.
	answerRepeatNudge = 3
	// maxAnswerRepeatNudges is how many times one Run sends the nudge: the answer is then taken as the run's answer, as it
	// always was. A model that will not stop saying the same thing is not asked for ever, and the note is not a loop to keep.
	maxAnswerRepeatNudges = 3
)

// answerRepeatGuard counts the model's successive answers and says when the same one comes back.
type answerRepeatGuard struct {
	last   string // the last answer, normalized
	prev   string // the one before it
	streak int    // how many of the last answers are the same as the last one (at least 1 once an answer has been seen)
}

// reset clears the guard between runs.
func (g *answerRepeatGuard) reset() { *g = answerRepeatGuard{} }

// observe records an answer and returns how many answers in a row are the same as the last one (or one before it): the
// caller nudges at answerRepeatNudge and resets, so a model that repeats after being told is nudged again only after it
// has repeated the same answer answerRepeatNudge times since. An empty answer is nothing to loop on: it resets the count
// (a tool-only turn says nothing, and is the narrate note's business).
func (g *answerRepeatGuard) observe(text string) int {
	n := normalizeAnswer(text)
	if n == "" {
		g.last, g.prev, g.streak = "", "", 0
		return 0
	}
	if n == g.last || n == g.prev {
		g.streak++
	} else {
		g.prev, g.streak = g.last, 1
	}
	g.last = n
	return g.streak
}

// resetStreak clears the run count after a nudge: the model is told again only after it has repeated the same answer
// answerRepeatNudge times since.
func (g *answerRepeatGuard) resetStreak() { g.streak = 0 }

// normalizeAnswer is an answer as a loop is measured on: trimmed, its runs of space and line breaks one space, case-folded.
// Whitespace and case differences are the model re-saying the same thing; a prefix that grew is a different answer.
func normalizeAnswer(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// answerRepeatNote is what the model reads when its answers are the same over and over.
func answerRepeatNote(n int) string {
	return "[harness] You have said the same thing " + strconv.Itoa(n) + " times in a row. Repeating it is not progress: try a different approach — " +
		"check what you have already tried, and do the next step with a tool call (read a file, run a command, write the file) instead of " +
		"saying what you would do. If you are blocked, say what blocks you and stop."
}
