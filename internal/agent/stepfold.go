package agent

import (
	"context"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
)

// Step compaction.
//
// An agent that works through a plan finishes its steps one by one. Once a step is marked done and its work is checked (a test run
// after the last code edit passed, or the step changed no code), what the agent read and tried for it is history: the step is folded
// at the next boundary into a few lines of the history spine. The fold is an ordinary compaction with a brief that names the step,
// so everything a compaction keeps stays: what the person typed is pinned in the notes in full, and the plan and the goal live in
// layers of their own. A step fold moves a compaction that is coming anyway to the step's end, rather than adding one: a step is
// folded once the thread has reached half the soft limit the planner compacts at (at least StepFoldMinTokens), since a fold costs
// a compactor call and a cache rewrite that a thread far from its limit never needs. The usual planner still folds a step that
// grows too large on its own.

// StepFoldMinTokens is the least verbatim thread, in tokens, that a finished step is folded for, whatever the soft limit.
const StepFoldMinTokens = 4_000

// stepFolds tracks the plan steps that finished in this agent's runs.
type stepFolds struct {
	folded map[string]bool // steps already folded (or found done when they were first seen), by their key
	due    []string        // steps done and checked, waiting for the next boundary
}

// stepKey is how a step is recognized across plan calls: its text, lower case, spaces collapsed.
func stepKey(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// doneSteps are the agent's done plan steps, or nil without a plan tool.
func (a *Agent) doneSteps() []string {
	if a.cfg.DoneSteps == nil {
		return nil
	}
	return a.cfg.DoneSteps(a.cfg.ID)
}

// noteDoneSteps compares the done steps before a tool batch with those after it: each step that became done in the batch is due
// for a fold when the work is checked (the test guard's view: no code edit since the last passing test run, and the last test run
// did not fail); a step that is done but not checked is not folded later either, since a later fold takes its turns with it.
func (a *Agent) noteDoneSteps(before []string) {
	if a.cfg.DoneSteps == nil {
		return
	}
	was := make(map[string]bool, len(before))
	for _, s := range before {
		was[stepKey(s)] = true
	}
	proven := a.tests.checked()
	var unchecked []string
	defer func() {
		for _, s := range unchecked {
			a.emit(events.TypeCompactPlan, map[string]any{"decision": "step", "step": s, "reason": "step done but not checked: no passing test run after its last code edit"})
		}
	}()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.steps.folded == nil {
		a.steps.folded = map[string]bool{}
	}
	for _, s := range a.doneSteps() {
		k := stepKey(s)
		if was[k] || a.steps.folded[k] {
			continue
		}
		a.steps.folded[k] = true
		if proven {
			a.steps.due = append(a.steps.due, s)
		} else {
			unchecked = append(unchecked, s)
		}
	}
}

// stepFold starts the fold of the steps that are due, when one can start: no compaction running or held, a thread worth folding
// and something to fold. It reports whether it started one; the steps stay due while none can.
func (a *Agent) stepFold(ctx context.Context, st kv.State) bool {
	a.mu.Lock()
	due := a.steps.due
	busy := a.comp.running || a.comp.ready != nil
	a.mu.Unlock()
	if len(due) == 0 || busy {
		return false
	}
	if st.ThreadTokens < a.stepFoldAt(st) || a.foldableUnits() < 2 {
		a.emit(events.TypeCompactPlan, map[string]any{"decision": "step", "step": strings.Join(due, "; "), "thread_tokens": st.ThreadTokens,
			"fold_at": a.stepFoldAt(st), "reason": "step done and checked, but the thread is far from its compaction point: no fold is due"})
		a.mu.Lock()
		a.steps.due = nil
		a.mu.Unlock()
		return false
	}
	a.mu.Lock()
	a.steps.due = nil
	a.mu.Unlock()
	label := strings.Join(due, "; ")
	reason := "plan step done and checked: " + kv.EscapeLine(label, 200)
	a.emit(events.TypeCompactPlan, map[string]any{"decision": "start", "mode": "fork", "reason": reason, "step": label, "warm": st.Warm, "thread_tokens": st.ThreadTokens})
	a.startCompactionWith(ctx, reason, stepBrief(due), label)
	return true
}

// stepFoldAt is the thread size, in tokens, from which a finished step is folded: half the planner's soft limit for this model,
// at least StepFoldMinTokens.
func (a *Agent) stepFoldAt(st kv.State) int {
	window := st.ContextWindow
	if st.WindowGuessed {
		window = 0
	}
	return max(StepFoldMinTokens, a.cfg.Planner.LimitsFor(window).Soft/2)
}

// stepBrief is the line the compactor's brief gains for a step fold. The steps are the agent's own words (its plan), one escaped,
// bounded line each.
func stepBrief(steps []string) string {
	var b strings.Builder
	b.WriteString("\nThis compaction folds finished work: ")
	if len(steps) == 1 {
		b.WriteString("a step of the plan is done and its check passed: " + kv.EscapeLine(steps[0], 200) + ".")
	} else {
		b.WriteString("steps of the plan are done and their checks passed:")
		for _, s := range steps {
			b.WriteString(" " + kv.EscapeLine(s, 200) + ";")
		}
	}
	b.WriteString(" Fold every turn of that work into the spine as 2 to 4 lines (what was done, the files it changed, the check that passed), and keep verbatim only the turns the next step still needs.\n")
	return b.String()
}
