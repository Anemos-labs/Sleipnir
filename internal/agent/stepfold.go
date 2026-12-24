package agent

import (
	"strings"

	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
)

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

// noteDoneSteps offers newly checked steps as labels for the next planner decision.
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

// takeSteps labels a model compaction the planner already chose. A plan update never starts or forces a fold.
func (a *Agent) takeSteps(st kv.State, d kv.Decision) []string {
	a.mu.Lock()
	due := a.steps.due
	a.steps.due = nil
	a.mu.Unlock()
	if len(due) > 0 && (!d.Yes || d.Mode != kv.ModeFork) {
		a.emit(events.TypeCompactPlan, map[string]any{"decision": "step", "step": strings.Join(due, "; "), "thread_tokens": st.ThreadTokens,
			"reason": "step checked; no model compaction due"})
		return nil
	}
	return due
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
