package main

// The standing goal (/goal) of a chat: judged after each turn, sent on while it is not met. The terminal chat (chat_tty.go,
// sessionHost) and the web interface (web_tab.go) share what is here: judging a turn, the /goal command, and for the web the loop
// that runs a turn and its continuations, which the terminal program runs itself one turn at a time.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/plan"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// judgeTurn is what a standing goal does after a turn that ended with turnErr (session.GoalJudged): the verdict becomes a note, a
// goal that is not met the message of the next turn, a goal that is met is dropped (*gp becomes nil), and the goal is saved in the
// session's log. A chat with no goal does nothing.
func judgeTurn(ctx context.Context, s *session.Session, gp **goal.State, turnErr error) (note, next string, j session.GoalJudgment) {
	if *gp == nil {
		return "", "", j
	}
	note, next, j = s.GoalJudged(ctx, *gp, turnErr)
	if g := *gp; g.Paused != "" && g.Unjudged && j.Err == nil {
		// stopped (or failed) with the work looking finished: the judge says whether it is, so a finished goal is not left
		// paused; the turn's own context may be the one the interruption cancelled
		jctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
		if n, sj := s.GoalSettle(jctx, g); n != "" {
			// the judge's word is a notice of the session: the pause note above no longer holds
			note, j = "", sj
		}
		cancel()
	}
	if (*gp).Done {
		*gp = nil
	}
	s.SaveGoal(*gp)
	return note, next, j
}

// settleTimeout bounds the judge GoalSettle asks after a turn that was stopped; loadSettleTimeout, the one asked while a session
// reopens, which its start waits for.
const (
	settleTimeout     = 3 * time.Minute
	loadSettleTimeout = 45 * time.Second
)

// loadGoal is the goal a session's log last recorded (session.LoadGoal), settled: one a restart left paused with its work looking
// finished is judged, and dropped when it is met (session.GoalSettle, whose finding is a notice of the session). note says what
// the judge found ("" when none was asked).
func loadGoal(ctx context.Context, s *session.Session) (g *goal.State, note string) {
	g = s.LoadGoal()
	if g == nil {
		return nil, ""
	}
	jctx, cancel := context.WithTimeout(ctx, loadSettleTimeout)
	defer cancel()
	if note, _ = s.GoalSettle(jctx, g); note != "" {
		if g.Done {
			g = nil
		}
		s.SaveGoal(g)
	}
	return g, note
}

// clearPlan empties the main agent's plan, finished steps included (the plan tool keeps those against the agent; the person may
// drop them), and says what it did.
func clearPlan(s *session.Session) string {
	if len(s.GoalPlan()) == 0 {
		return "there is no plan to clear"
	}
	s.ClearPlan()
	return "plan cleared: the agent writes a new one when it next plans"
}

// loopArg translates /loop into a standing objective or a goal control.
func loopArg(arg string, g *goal.State) string {
	arg = strings.TrimSpace(arg)
	switch strings.ToLower(arg) {
	case "status":
		return ""
	case "stop", "clear":
		if g == nil || !g.Loop {
			return ""
		}
		return "clear"
	case "pause", "resume":
		if g == nil || !g.Loop {
			return ""
		}
		return strings.ToLower(arg)
	case "":
		if g == nil {
			arg = "continue the current task"
		} else if !g.Loop {
			arg = g.Objective
		} else if g.Paused != "" {
			return "resume"
		} else {
			return ""
		}
	}
	return "loop forever: " + arg
}

// goalCommandTo is /goal ARG: with text it sets the goal and returns the message that starts on it; alone it writes where the goal
// stands; pause, resume and clear are what they say (resume returns the continuation to send; clear drops the goal and its plan), and
// clear-plan empties the main agent's plan and keeps the goal, with or without one. What it says goes to out, and the goal is saved
// in the session's log whatever it did.
func goalCommandTo(ctx context.Context, s *session.Session, gp **goal.State, arg string, out io.Writer) (send string) {
	g := *gp
	defer func() { s.SaveGoal(*gp) }()
	switch strings.ToLower(arg) {
	case "":
		if g == nil {
			fmt.Fprintln(out, "no goal. /goal TEXT sets one: the harness keeps the agent going until a judge finds evidence that it is met")
			return ""
		}
		state := "active"
		if g.Paused != "" {
			state = "paused: " + g.Paused
		}
		if g.Loop {
			fmt.Fprintf(out, "loop (%s): %s\ncontinuations %d · /loop stop ends it", state, tools.SanitizeForTerminal(g.Objective), g.Turns)
		} else {
			fmt.Fprintf(out, "goal (%s): %s\ncontinuations %d of %d", state, tools.SanitizeForTerminal(g.Objective), g.Turns, g.Max)
		}
		if g.Reason != "" {
			if g.Unjudged {
				fmt.Fprintf(out, "; the judge's last word predates your last plan change: %s", tools.SanitizeForTerminal(g.Reason))
			} else {
				fmt.Fprintf(out, "; the judge's last word: %s", tools.SanitizeForTerminal(g.Reason))
			}
		}
		fmt.Fprintln(out)
		if steps := s.GoalPlan(); len(steps) > 0 {
			fmt.Fprintf(out, "plan: %s\n", plan.Summary(steps, g.Marks()))
			for _, st := range steps {
				fmt.Fprintf(out, "  [%s] %s%s\n", st.Status, tools.SanitizeForTerminal(st.Step), tools.SanitizeForTerminal(plan.Tag(st)))
			}
		}
		writeMilestones(g, out)
		writeRubric(g, out)
		return ""
	case "clear":
		if g == nil {
			fmt.Fprintln(out, "no goal to clear")
			return ""
		}
		*gp = nil
		s.ClearGoalPlan() // as the web interface's clear: a goal's plan goes with it
		fmt.Fprintln(out, "goal cleared")
		return ""
	case "clear-plan":
		fmt.Fprintln(out, clearPlan(s))
		return ""
	case "pause":
		if g == nil {
			fmt.Fprintln(out, "no goal to pause")
			return ""
		}
		g.Paused = "paused by you"
		fmt.Fprintln(out, "goal paused; /goal resume goes on")
		return ""
	case "resume":
		if g == nil {
			fmt.Fprintln(out, "no goal to resume")
			return ""
		}
		note, next, _ := s.GoalResume(ctx, g)
		if note != "" {
			fmt.Fprintln(out, note)
		}
		if g.Done {
			*gp = nil
		}
		return next
	}
	arg, err := s.ResearchGoal(arg)
	if err != nil {
		fmt.Fprintln(out, "goal not set: "+tools.SanitizeForTerminal(err.Error()))
		return ""
	}
	ng, err := goal.Prepare(arg, s.Cwd(), s.Root())
	if err != nil {
		fmt.Fprintln(out, "goal not set: "+tools.SanitizeForTerminal(err.Error()))
		return ""
	}
	*gp = ng
	s.ClearGoalPlan()
	if ng.Loop {
		fmt.Fprintln(out, "loop started: Esc pauses it; /loop stop ends it")
	} else {
		fmt.Fprintln(out, "goal set: checked after each turn. Esc pauses it; /goal shows where it stands")
	}
	if len(ng.Milestones) > 0 {
		fmt.Fprintf(out, "%d milestones, each ruled on by the judge%s\n", len(ng.Milestones), specNote(ng))
	}
	writeRubric(ng, out)
	return s.GoalStart(context.Background(), *gp)
}

// specNote is ", from the goal and SPEC" for a goal with a spec file, "" otherwise.
func specNote(g *goal.State) string {
	if g.Spec == "" {
		return ""
	}
	return ", from the goal and " + tools.SanitizeForTerminal(g.Spec)
}

// writeRubric says that the judge also holds the goal to the project's rubric, when it has one.
func writeRubric(g *goal.State, out io.Writer) {
	if g.Rubric != "" {
		fmt.Fprintf(out, "rubric %s: the judge also holds the work to each of its criteria that applies\n", tools.SanitizeForTerminal(g.Rubric))
	}
}

// writeMilestones writes a goal's milestones as /goal shows them: met ones with the judge's evidence.
func writeMilestones(g *goal.State, out io.Writer) {
	if len(g.Milestones) == 0 {
		return
	}
	fmt.Fprintf(out, "milestones %d of %d met%s\n", g.MetCount(), len(g.Milestones), specNote(g))
	for _, m := range g.Milestones {
		mark := "open"
		if m.Met {
			mark = "met"
		}
		fmt.Fprintf(out, "  %s [%s] %s\n", m.ID, mark, tools.SanitizeForTerminal(m.Text))
		if m.Met && m.Evidence != "" {
			fmt.Fprintf(out, "      evidence: %s\n", tools.SanitizeForTerminal(m.Evidence))
		}
	}
}

// goalEvent is what the web's goal loop reports while it runs a turn: Kind "ran" (a run of the session returned: Result, Err),
// "judging" (the judge is asked), "judged" (Note, Judgment), "state" (the goal changed: Goal, a copy whose Done says it was met,
// or nil when there is none any more), "next" (a continuation starts: Prompt), "deferred" (a loop yields to queued input).
type goalEvent struct {
	Kind     string
	Result   *session.Result
	Err      error
	Note     string
	Judgment session.GoalJudgment
	Goal     *goal.State
	Prompt   string
}

// Errors of the goal's actions, which the routes turn into their codes.
var (
	errNoGoal     = errors.New("there is no goal: /goal TEXT sets one")
	errNotPaused  = errors.New("the goal is not paused")
	errNotActive  = errors.New("the goal is not active")
	errEmptyGoal  = errors.New("/goal needs text")
	budgetReached = "budget reached"
)

// goalLoop runs a standing goal across turns for the web: judge after each turn, continue, pause on cancel, failure, a spent budget
// or a judge that cannot be asked. Its state is safe for concurrent readers; the actions that change it run on the tab's turn
// goroutine or while no turn runs (the tab serialises them).
type goalLoop struct {
	mu   sync.Mutex
	goal *goal.State
	// yield, when set, says that the person has something waiting: a continuation is then not sent, and the goal goes on after their
	// turn (the terminal chat's rule: what was typed meanwhile goes first).
	yield func() bool
}

// cloneGoal copies a goal state (nil stays nil).
func cloneGoal(g *goal.State) *goal.State {
	if g == nil {
		return nil
	}
	c := *g
	c.Milestones = slices.Clone(g.Milestones) // the judge's rulings change them in place (goal.State.Reconcile)
	c.Lessons, c.Verdicts = slices.Clone(g.Lessons), slices.Clone(g.Verdicts)
	return &c
}

// State returns a copy of the goal, nil when there is none.
func (g *goalLoop) State() *goal.State {
	g.mu.Lock()
	defer g.mu.Unlock()
	return cloneGoal(g.goal)
}

// set saves the goal before publishing its copy, retaining the evidence boundary
// assigned by SaveGoal. Clear publishes nil before recording the removal.
func (g *goalLoop) set(s *session.Session, st *goal.State) {
	if s != nil {
		s.SaveGoal(st)
	}
	g.mu.Lock()
	g.goal = cloneGoal(st)
	g.mu.Unlock()
}

// Load takes the goal the session's log last recorded (a resumed session's, paused, unless the judge now finds it met: loadGoal),
// or none, and returns what the judge said ("" when it was not asked).
func (g *goalLoop) Load(ctx context.Context, s *session.Session) (note string) {
	st, note := loadGoal(ctx, s)
	g.mu.Lock()
	g.goal = st
	g.mu.Unlock()
	return note
}

// Set starts a goal prepared by goal.Prepare and returns the message of its first turn; its plan starts empty.
// The lesson memory, when the session has one, is asked first, so the lessons it shows are saved with the goal.
func (g *goalLoop) Set(ctx context.Context, s *session.Session, st *goal.State) (string, error) {
	if st == nil || st.Objective == "" {
		return "", errEmptyGoal
	}
	s.ClearGoalPlan()
	start := s.GoalStart(ctx, st)
	g.set(s, st)
	return start, nil
}

// Pause pauses the active goal, saying why.
func (g *goalLoop) Pause(s *session.Session, why string) error {
	st := g.State()
	switch {
	case st == nil:
		return errNoGoal
	case st.Paused != "":
		return errNotActive
	}
	st.Paused = why
	g.set(s, st)
	return nil
}

// Resume takes the pause off the goal and returns the continuation to send ("" when there is none: a goal judged met, or paused again,
// on resuming). A goal paused on a turn that was not judged is judged first (session.GoalResume), and that judgment is reported
// through emit as a turn's is, as is the note that says why it was not; the goal's state is reported
// either way.
func (g *goalLoop) Resume(ctx context.Context, s *session.Session, emit func(goalEvent)) (string, error) {
	st := g.State()
	switch {
	case st == nil:
		return "", errNoGoal
	case st.Paused == "":
		return "", errNotPaused
	}
	note, next, j := s.GoalResume(ctx, st)
	shown := cloneGoal(st)
	if st.Done {
		st = nil
	}
	g.set(s, st)
	if j.Judged || j.Err != nil || note != "" { // a note without a judgment says why none was asked
		emit(goalEvent{Kind: "judged", Note: note, Judgment: j})
	}
	emit(goalEvent{Kind: "state", Goal: shown})
	return next, nil
}

// Clear drops the goal and its plan.
func (g *goalLoop) Clear(s *session.Session) error {
	if g.State() == nil {
		return errNoGoal
	}
	// SaveGoal emits the cleared event to live subscribers. A reader acting
	// on that event must already see the goal gone, even during disk I/O.
	g.mu.Lock()
	g.goal = nil
	g.mu.Unlock()
	s.SaveGoal(nil)
	s.ClearGoalPlan()
	return nil
}

// Turn runs one turn of prompt and, while the goal continues and nothing of the person's waits, its continuations; it reports through
// emit and returns the error of the last run. A turn that ends on the budget pauses the goal with "budget reached".
func (g *goalLoop) Turn(ctx context.Context, s *session.Session, prompt string, emit func(goalEvent)) error {
	for {
		res, err := s.Run(ctx, prompt)
		emit(goalEvent{Kind: "ran", Result: res, Err: err})
		cur := g.State()
		if cur == nil || cur.Done {
			return err
		}
		if cur.Paused == "" && errors.Is(err, agent.ErrBudget) {
			cur.Paused, cur.Unjudged = budgetReached, true // the turn's work is judged on resume (session.GoalResume)
			g.set(s, cur)
			emit(goalEvent{Kind: "state", Goal: cloneGoal(cur)})
			return err
		}
		if err == nil && cur.Paused == "" && !cur.Loop {
			emit(goalEvent{Kind: "judging"})
		}
		wasPaused, prev := cur.Paused != "", cur
		note, next, j := judgeTurn(ctx, s, &cur, err)
		g.mu.Lock()
		g.goal = cloneGoal(cur)
		g.mu.Unlock()
		if !wasPaused {
			emit(goalEvent{Kind: "judged", Note: note, Judgment: j})
			shown := cur
			if shown == nil {
				shown = prev // met: judgeTurn dropped it, and prev says Done
			}
			emit(goalEvent{Kind: "state", Goal: cloneGoal(shown)})
		}
		if next == "" || ctx.Err() != nil {
			return err
		}
		if g.yield != nil && g.yield() {
			if cur != nil && cur.Loop {
				emit(goalEvent{Kind: "deferred", Prompt: next})
			}
			return err
		}
		prompt = next
		emit(goalEvent{Kind: "next", Prompt: next})
	}
}
