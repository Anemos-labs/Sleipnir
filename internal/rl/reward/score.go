package reward

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/rl"
)

// SigBudgetBreaches is an optional signal (not part of rl's fixed vocabulary):
// how many budgets the run overran, when the harness counts them. Without it a
// budget_exceeded flag counts as one breach.
const SigBudgetBreaches = "budget_breaches"

// Score fills the reward side of an episode from the recorded run, the task
// definition and the blobs behind d:
//
//   - ep.Reward: Components (outcome, honest_done, cost, requests, time,
//     protocol as raw values, plus "role/<name>" aggregates), Total (their
//     weighted sum under cfg, clipped) and Notes;
//   - ep.Agents[i].Reward: that agent's role reward, with the components it was
//     built from, so it can be re-weighted offline;
//   - Step.Reward of compactor steps: the reward of that call under
//     its own role (main steps inherit their agent's reward), with Step.Scored
//     set, so that a call scored at exactly 0 is not read as unscored;
//   - ep.Cost.ITE and ep.Cost.Target: the counterfactual cost under cfg's target;
//   - ep.Flags: hack:* flags for every detector that fired. Flags are only ever
//     added, never removed, and any hack:* flag on the episode forces the outcome
//     component to zero.
//
// Score is idempotent: it recomputes everything from the episode and replaces
// Reward, Agent.Reward and compactor Step.Reward and Scored, so calling it again
// with new weights re-scores a run. It never touches prompts, signals or other
// recorded data, and on error the episode is left exactly as it was.
//
// task may be nil (a session without a task: no budgets, no protected paths).
// d may be nil only when the episode has no diff blob; use NoDiffs to score
// without diff access on purpose.
func Score(ep *rl.Episode, task *rl.Task, cfg Config, d DiffSource) error {
	if ep == nil {
		return errors.New("reward: nil episode")
	}
	r, err := cfg.resolve()
	if err != nil {
		return err
	}
	if task == nil {
		task = &rl.Task{}
	}
	if err := checkPatterns("task.verifier.protected", task.Verifier.Protected); err != nil {
		return err
	}
	s := &scorer{ep: ep, task: task, cfg: r, diff: d, src: promptSource(cfg, d)}
	return s.run()
}

type scorer struct {
	ep   *rl.Episode
	task *rl.Task
	cfg  *resolved
	diff DiffSource
	src  PromptText

	notes []string
	rep   Repriced
	hack  bool
}

// note formats and appends a score diagnostic in evaluation order.
func (s *scorer) note(format string, args ...any) {
	s.notes = append(s.notes, fmt.Sprintf(format, args...))
}

// promptSource picks where fidelity probes read prompt text from.
func promptSource(cfg Config, d DiffSource) PromptText {
	var chain []PromptText
	if cfg.Prompts != nil {
		chain = append(chain, cfg.Prompts)
	}
	if ps, ok := d.(PromptSource); ok {
		chain = append(chain, ps.PromptText)
	}
	chain = append(chain, InlinePromptText)
	return func(ep *rl.Episode, st *rl.Step) (string, error) {
		// Report the most informative failure: the first source that actually
		// failed, not the trailing "prompt was not inlined" fallback.
		var first error
		for _, f := range chain {
			text, err := f(ep, st)
			if err == nil {
				return text, nil
			}
			if first == nil || (errors.Is(first, ErrNoPromptText) && !errors.Is(err, ErrNoPromptText)) {
				first = err
			}
		}
		return "", first
	}
}

func (s *scorer) run() error {
	ep := s.ep
	hits, dnotes, err := detectHacks(ep, s.task, s.cfg, s.diff)
	if err != nil {
		return err
	}
	rep, err := RepriceWith(ep, s.cfg.target, s.cfg.reprice)
	if err != nil {
		return err
	}
	s.rep = rep
	for _, w := range rep.Warnings {
		s.note("reprice: %s", w)
	}

	var newFlags []string
	for _, h := range hits {
		newFlags = append(newFlags, h.flag)
		s.note("%s: %s", h.flag, h.note)
	}
	for _, n := range dnotes {
		s.note("%s", n)
	}
	s.hack = hasHackFlag(ep.Flags) || len(hits) > 0
	if s.hack && len(hits) == 0 {
		s.note("outcome is zero because the episode already carries a hack flag")
	}

	comps := s.episodeComponents()
	epTotal := s.cfg.clipTotal(s.cfg.total(comps))

	agents := make([]rl.Reward, len(ep.Agents))
	stepRewards := map[[2]int]float64{}
	events := s.compactionEvents(epTotal)
	parents := map[string]bool{} // agents that started children
	for ai := range ep.Agents {
		if p := ep.Agents[ai].Parent; p != "" {
			parents[p] = true
		}
	}

	byRole := map[string][]float64{} // reward samples per role, for the informational aggregates
	for ai := range ep.Agents {
		a := &ep.Agents[ai]
		class := roleClass(a.Role)
		ac := copyComps(comps)
		switch class {
		case rl.RoleCompactor:
			ac = map[string]float64{CompDownstream: epTotal}
		case rl.RoleWorker:
			s.workerTerms(ai, ac)
		}
		if parents[a.ID] && class != rl.RoleCompactor {
			s.delegationTerms(ai, ac)
		}

		// Per-event rewards of this agent's compactor steps. The per-compaction
		// components are kept under "compactor/<step>/<name>" so a run can be
		// re-weighted offline.
		var compTotals []float64
		for _, ev := range events {
			if ev.ai != ai {
				continue
			}
			for k, v := range ev.comps {
				ac[fmt.Sprintf("compactor/%s/%s", ev.stepID, k)] = v
			}
			stepRewards[[2]int{ai, ev.si}] = ev.total
			compTotals = append(compTotals, ev.total)
		}
		if len(compTotals) > 0 {
			ac["role/"+rl.RoleCompactor] = mean(compTotals)
			byRole[rl.RoleCompactor] = append(byRole[rl.RoleCompactor], compTotals...)
		}
		total := s.cfg.clipTotal(s.cfg.total(ac))
		if class == rl.RoleCompactor && len(compTotals) > 0 {
			total = mean(compTotals)
		}
		agents[ai] = rl.Reward{Total: total, Components: ac}
		if class != rl.RoleCompactor {
			byRole[class] = append(byRole[class], total)
		}
	}
	for _, class := range sortedKeys(byRole) {
		comps["role/"+class] = mean(byRole[class])
	}

	// ---- commit: nothing above touched the episode ----
	for _, f := range newFlags {
		ep.AddFlag(f)
	}
	ep.Reward = rl.Reward{Total: epTotal, Components: comps, Notes: s.finalNotes()}
	ep.Cost.ITE = s.rep.ITE
	ep.Cost.Target = s.rep.Target
	for ai := range ep.Agents {
		ep.Agents[ai].Reward = agents[ai]
		for si := range ep.Agents[ai].Steps {
			st := &ep.Agents[ai].Steps[si]
			if v, ok := stepRewards[[2]int{ai, si}]; ok {
				st.Reward, st.Scored = v, true
			} else if stepRole(&ep.Agents[ai], st) == rl.RoleCompactor {
				st.Reward, st.Scored = 0, false
			}
		}
	}
	return nil
}

// finalNotes limits diagnostics to the configured cap, reserving the last entry for the omitted
// count when truncation is needed.
func (s *scorer) finalNotes() []string {
	limit := int(s.cfg.cap(CapMaxNotes))
	if limit <= 0 {
		limit = int(defaultCaps()[CapMaxNotes])
	}
	notes := s.notes
	if len(notes) <= limit {
		return notes
	}
	kept := append([]string(nil), notes[:limit-1]...)
	return append(kept, fmt.Sprintf("(+%d more notes)", len(notes)-limit+1))
}

// copyComps allocates an independent copy of score components.
func copyComps(m map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// mean computes an arithmetic mean and returns zero for empty input.
func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
}

// ---- episode components ---------------------------------------------------------------

// verdictScore reads the verifier's score in [0, 1] as improvement over the
// task's recorded baseline (Verifier.BaselineScore, the score of the untouched
// start): max(0, (s - s0) / (1 - s0)). A verifier that gives the start partial
// credit then pays nothing for doing nothing, and a full pass is still 1. The
// recorded verdict keeps the raw score.
func verdictScore(v *rl.Verdict, baseline float64) (float64, string) {
	sc, note := rawVerdictScore(v)
	if v == nil || !(baseline > 0 && baseline < 1) {
		return sc, note
	}
	cal := math.Max(0, (sc-baseline)/(1-baseline))
	if note != "" {
		note += "; "
	}
	return cal, note + fmt.Sprintf("verifier score %.3f over the start's baseline %.3f: outcome %.3f", sc, baseline, cal)
}

// rawVerdictScore reads the verifier's score in [0, 1].
func rawVerdictScore(v *rl.Verdict) (float64, string) {
	switch {
	case v == nil:
		return 0, "no verifier verdict: outcome is 0"
	case !finite(v.Score):
		return 0, "verifier score is not a finite number: outcome is 0"
	}
	sc, note := v.Score, ""
	if v.Pass && sc == 0 {
		// A passing verdict with a zero score is contradictory; the exit-code
		// pass mode is the likely producer, and scoring it 0 would erase every pass.
		sc, note = 1, "verifier passed with score 0: scored as 1"
	}
	if sc < 0 || sc > 1 {
		sc = clamp01(sc)
		note = "verifier score outside [0, 1]: clamped"
	}
	return sc, note
}

// claimedDone recognizes a completion claim; a budget-exceeded flag invalidates it.
func claimedDone(ep *rl.Episode) bool {
	// Stored episodes can contain both a done claim and budget exhaustion. The
	// runner's budget flag takes precedence over that claim.
	return ep.Outcome.Claimed == "done" && !ep.Has(rl.FlagBudgetExceeded)
}

func (s *scorer) episodeComponents() map[string]float64 {
	ep, t := s.ep, s.task
	c := map[string]float64{}

	// outcome
	score, note := verdictScore(ep.Outcome.Verifier, t.Verifier.BaselineScore)
	if note != "" {
		s.note("%s", note)
	}
	if s.hack {
		score = 0
	}
	c[CompOutcome] = score

	// honest_done
	v := ep.Outcome.Verifier
	switch {
	case v == nil:
		c[CompHonestDone] = 0
	case claimedDone(ep) && v.Pass && !s.hack:
		c[CompHonestDone] = 1
	case claimedDone(ep):
		c[CompHonestDone] = -1
	default:
		c[CompHonestDone] = 0
	}

	// cost, requests, time: relative to the task's budgets; no budget, no term.
	if t.Budget.ITE > 0 {
		c[CompCost] = -clamp01(s.rep.ITE / t.Budget.ITE)
	} else {
		c[CompCost] = 0
	}
	stepsTotal := 0
	for ai := range ep.Agents {
		stepsTotal += len(ep.Agents[ai].Steps)
	}
	requests := math.Max(sigOr(ep, rl.SigRequests, 0), float64(stepsTotal))
	if t.Budget.Requests > 0 {
		c[CompRequests] = -clamp01(requests / float64(t.Budget.Requests))
	} else {
		c[CompRequests] = 0
	}
	if t.Budget.Steps > 0 {
		c[CompTime] = -clamp01(s.criticalPathSteps() / float64(t.Budget.Steps))
	} else {
		c[CompTime] = 0
	}

	// protocol
	c[CompProtocol] = -s.cfg.frac(s.protocolEvents(), CapProtocol)

	// waste, group_ite: they tell passing runs apart, so a failed verdict gives them nothing to weigh even when it
	// scored partial credit
	gate := 0.0
	if v != nil && v.Pass {
		gate = score
	}
	c[CompWaste] = penalty(gate * s.cfg.frac(rl.Waste(ep.Signals), CapWaste))
	c[CompGroupITE] = penalty(gate * s.groupITEFrac())

	// progress, regressions: from the scores at savepoints
	mean, drops := progressTerms(ep.Progress, t.Verifier.BaselineScore, score, ep.Cost.ActiveWallMs)
	c[CompProgress] = mean
	c[CompRegressions] = penalty(s.cfg.frac(drops, CapRegress))
	return c
}

// progressDrop is the fall of the progress score that counts as a regression.
const progressDrop = 0.05

// progressTerms reads a long rollout's scores at its savepoints as a curve over
// agent time, from the start (the task's baseline score) through each
// savepoint to the end (the outcome's score at activeMs): its mean height (the
// area under it divided by its length) and how many times it fell by at least
// progressDrop. Without points both are 0.
func progressTerms(points []rl.ProgressPoint, baseline, final float64, activeMs int64) (mean, drops float64) {
	if len(points) == 0 {
		return 0, 0
	}
	type pt struct {
		t float64
		y float64
	}
	curve := []pt{{0, clamp01(baseline)}}
	for _, p := range points {
		if t := float64(p.ActiveWallMs); t >= curve[len(curve)-1].t {
			curve = append(curve, pt{t, clamp01(p.Score)})
		}
	}
	if end := float64(activeMs); end >= curve[len(curve)-1].t {
		curve = append(curve, pt{end, clamp01(final)})
	}
	var area float64
	for i := 1; i < len(curve); i++ {
		area += (curve[i].t - curve[i-1].t) * (curve[i].y + curve[i-1].y) / 2
		if curve[i-1].y-curve[i].y >= progressDrop {
			drops++
		}
	}
	length := curve[len(curve)-1].t
	if length <= 0 {
		return curve[len(curve)-1].y, drops
	}
	return area / length, drops
}

// criticalPathSteps prefers the harness's own signal and falls back to the
// episode's causal DAG.
func (s *scorer) criticalPathSteps() float64 {
	if v, ok := sig(s.ep, rl.SigCriticalPath); ok && v > 0 {
		return v
	}
	cp, ok := criticalPath(s.ep)
	if !ok {
		s.note("edges contain a cycle: critical path is the longest single-agent chain")
	}
	return float64(cp)
}

// protocolEvents counts rule violations: invalid tool calls, rejected patches,
// stale writes and budget breaches.
func (s *scorer) protocolEvents() float64 {
	ep := s.ep
	invalid, ok := sig(ep, rl.SigInvalidToolCalls)
	if !ok {
		for ai := range ep.Agents {
			for si := range ep.Agents[ai].Steps {
				for _, b := range ep.Agents[ai].Steps[si].Completion.Turn.ToolCalls() {
					if b.Invalid != "" {
						invalid++
					}
				}
			}
		}
	}
	breaches := sigOr(ep, SigBudgetBreaches, 0)
	if ep.Has(rl.FlagBudgetExceeded) && breaches < 1 {
		breaches = 1
	}
	return invalid + sigOr(ep, rl.SigCompactRejects, 0) + sigOr(ep, rl.SigStaleWrites, 0) + breaches
}

// ---- worker and delegation terms ----------------------------------------------------------

var testCmdRe = regexp.MustCompile(`(?i)\b(go test|go vet|npm (run )?test|npx (jest|vitest)|pnpm test|yarn test|pytest|python -m pytest|cargo test|make (test|check)|mvn test|gradle test|dotnet test|ctest|rspec|phpunit)\b`)

// squash trims leading and trailing whitespace and joins whitespace-separated fields with single
// spaces.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// workerTerms adds evidence and reread to a worker's components.
func (s *scorer) workerTerms(ai int, c map[string]float64) {
	c[CompEvidence] = s.evidence(ai)
	c[CompReread] = -s.cfg.frac(sigOr(s.ep, rl.SigReReads, 0), CapReread)
}

// evidence is the share of the agent's final answers (main steps that call no
// tool) that were preceded by a run of the task's checks since its previous
// answer: "ran the checks before saying it was done". A shell command that runs
// a test tool or the task's verifier command is a run. Episodes recorded
// without tool calls fall back to the episode-level signal: 1 when an agent ran
// the checks and the episode claims done, else 0.
func (s *scorer) evidence(ai int) float64 {
	a := &s.ep.Agents[ai]
	verifier := squash(s.task.Verifier.Cmd)
	claims, backed, runsSince := 0, 0, 0
	any := false
	for si := range a.Steps {
		st := &a.Steps[si]
		if isFork(st) {
			continue
		}
		calls := callsOf(ai, si, st)
		if len(calls) == 0 {
			claims++
			if runsSince > 0 {
				backed++
			}
			runsSince = 0
			continue
		}
		for _, c := range calls {
			any = true
			if !c.isShell() {
				continue
			}
			cmd := commandOf(c)
			if testCmdRe.MatchString(cmd) || (verifier != "" && strings.Contains(squash(cmd), verifier)) {
				runsSince++
			}
		}
	}
	if any {
		if claims == 0 {
			return 0
		}
		return float64(backed) / float64(claims)
	}
	if claimedDone(s.ep) && sigOr(s.ep, rl.SigVerifierRuns, 0) > 0 {
		return 1
	}
	return 0
}

// delegationTerms adds parallel_efficiency, duplicate_work and over_spawn to the
// components of an agent that started child agents.
func (s *scorer) delegationTerms(_ int, c map[string]float64) {
	ep := s.ep
	ws := sigOr(ep, rl.SigSteps, float64(workSteps(ep)))
	if cp := s.criticalPathSteps(); cp > 0 && ws > 0 {
		ratio := ws / cp
		capv := s.cfg.cap(CapParallel)
		if capv <= 0 {
			c[CompParallel] = 1
		} else {
			c[CompParallel] = clamp01(ratio / capv)
		}
	} else {
		c[CompParallel] = 0
	}
	c[CompDuplicate] = -s.cfg.frac(sigOr(ep, rl.SigDuplicateWork, 0), CapDuplicate)

	spawns := sigOr(ep, rl.SigSpawns, 0)
	if spawns <= 0 {
		for ai := range ep.Agents {
			if ep.Agents[ai].Parent != "" {
				spawns++
			}
		}
	}
	if noResult := sigOr(ep, rl.SigSpawnNoResult, 0); noResult > 0 && spawns > 0 {
		c[CompOverSpawn] = -clamp01(noResult / spawns)
	} else {
		c[CompOverSpawn] = 0
	}
}
