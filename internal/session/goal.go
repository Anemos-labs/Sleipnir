package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/goal"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/pentest"
	"github.com/anemos-labs/sleipnir/internal/plan"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/scan"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// GoalPlan is the plan of the agent the person talks to: the requirements of a standing goal, as that agent wrote them.
func (s *Session) GoalPlan() []plan.Item {
	a := s.Main()
	if a == nil || s.plans == nil {
		return nil
	}
	return s.plans.Get(a.ID())
}

// TypePlanClear is the event of a plan the person cleared (ClearPlan): a replay of the log (restorePlans, the web page) starts the
// main agent's plan over there, finished steps included.
const TypePlanClear = "plan.clear"

// ClearPlan is the person's clearing of the main agent's plan, finished steps included (the plan tool keeps those against the agent):
// the store forgets it and the log says so, so a resumed session and the web page start it over at the same point.
func (s *Session) ClearPlan() {
	a := s.Main()
	if a == nil || s.plans == nil {
		return
	}
	s.plans.Set(a.ID(), nil)
	if s.Log != nil {
		_, _ = s.Log.Emit(a.ID(), TypePlanClear, map[string]any{})
	}
}

// ClearGoalPlan empties the plan of the agent the person talks to: a new goal starts with none, so that the steps of the one before are not shown
// as its requirements (to the judge, to the agent, and in /goal).
func (s *Session) ClearGoalPlan() {
	if a := s.Main(); a != nil && s.plans != nil {
		s.plans.Set(a.ID(), nil)
	}
}

// JudgeGoal checks completion against searchable durable tool evidence across
// agents and turns. Inspection is read-only and bounded; failures never certify
// completion. worked reports tool activity in the latest agent turn. A goal that
// drives a deep scan is judged from the scan's ledger instead (scanJudgment).
//
// The judge runs on the judge role's model (--role-model judge=M, else models.roles.judge) when one is named, else on the
// session's own. A "done" from a named judge whose model is not the session's is confirmed by a second, independent judgment on
// the session's model: the goal is met only when both find it met, and a confirmation that does not agree sends the agent on with
// what that judgment found missing. Two models that agree are more often right than either alone, and a false "done" ends the work
// while a false "continue" costs one turn, so only "done" pays for the second opinion.
func (s *Session) JudgeGoal(ctx context.Context, g *goal.State) (v goal.Verdict, worked bool, err error) {
	if g == nil || g.StartSeq == 0 {
		return goal.Verdict{Kind: goal.Continue}, false, fmt.Errorf("goal has no durable evidence boundary; save it before starting work")
	}
	a := s.Main()
	if a == nil {
		return goal.Verdict{Kind: goal.Continue}, false, fmt.Errorf("no agent to judge")
	}
	answer, worked := turnActivity(a.Stack().Thread.Turns)
	answer = withUnheard(g.UnheardAnswer, answer)
	if v, ok := s.scanJudgment(g); ok {
		left := v.Left
		if left == nil {
			left = []string{}
		}
		s.Log.Emit("", judgeEvent, map[string]any{"verdict": v.Kind, "reason": v.Reason, "left": left, "judge": "scan ledger"})
		return v, worked, nil
	}
	if v, ok := s.researchJudgment(g); ok {
		left := v.Left
		if left == nil {
			left = []string{}
		}
		s.Log.Emit("", judgeEvent, map[string]any{"verdict": v.Kind, "reason": v.Reason, "left": left, "judge": "research ledger"})
		return v, worked, nil
	}
	cutoff, err := s.goalEvidenceCutoff()
	if err != nil {
		return goal.Verdict{Kind: goal.Continue}, false, err
	}
	first := judgeRunner{p: s.Provider, m: s.Model, label: "goal:judge"}
	var second *judgeRunner
	if s.judgeP != nil {
		first = judgeRunner{p: s.judgeP, m: s.judgeModel, label: "goal:judge"}
		if s.judgeModel.ID != s.Model.ID || s.judgeRef != s.modelRef {
			second = &judgeRunner{p: s.Provider, m: s.Model, label: "goal:confirm"}
		}
	}
	v, err = s.judgeOn(ctx, g, first, answer, cutoff)
	if err != nil {
		return goal.Verdict{Kind: goal.Continue}, worked, err
	}
	v = g.Reconcile(v) // a goal with milestones is met only when this verdict confirms each one
	confirm := ""
	if v.Kind == goal.Done && second != nil {
		c, err := s.judgeOn(ctx, g, *second, answer, cutoff)
		if err != nil {
			return goal.Verdict{Kind: goal.Continue}, worked, fmt.Errorf("confirming the judge's verdict: %w", err)
		}
		c = g.Reconcile(c)
		confirm = c.Kind
		v = goal.Confirm(v, c)
	}
	left := v.Left
	if left == nil {
		left = []string{}
	}
	data := map[string]any{"verdict": v.Kind, "reason": v.Reason, "left": left}
	if len(g.Milestones) > 0 {
		data["milestones"] = g.Milestones
	}
	if s.judgeP != nil {
		data["judge"] = first.m.ID
	}
	if confirm != "" {
		data["confirm"] = map[string]any{"model": second.m.ID, "verdict": confirm}
	}
	s.Log.Emit("", judgeEvent, data)
	return v, worked, nil
}

// judgeRunner is one model a goal is judged on: its client, its description and the label of its requests.
// judgeAttempts is how many times one judge request is sent when the failure is one that repeating may cure (a network error,
// a timeout, a 5xx or a rate limit). A judgment is many requests long; one dropped connection near its end paused the goal and threw
// away every evidence request before it.
const judgeAttempts = 4

// judgeDo sends one judge request, again while it fails in a way that repeating may cure, after the longer of a growing wait and
// the wait the server asked for, capped at agent.MaxRetryAfter. Each retry is a model.error in the log, as an agent's is.
func (s *Session) judgeDo(ctx context.Context, j judgeRunner, req *provider.Request) (*provider.Response, error) {
	for attempt := 0; ; attempt++ {
		resp, err := j.p.Do(ctx, req, nil)
		pe, ok := provider.AsError(err)
		if err == nil || !ok || !pe.Retryable() || attempt == judgeAttempts-1 || ctx.Err() != nil {
			return resp, err
		}
		delay := agent.RetryBase << attempt
		if after := min(pe.RetryAfter, agent.MaxRetryAfter); after > delay {
			delay = after // a server that says how long to wait is believed, up to the cap an agent's retries use
		}
		s.Log.Emit("", events.TypeModelError, map[string]any{
			"req": req.Label, "kind": pe.Kind.String(), "status": pe.Status, "attempt": attempt + 1, "delay_ms": delay.Milliseconds(),
		})
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

type judgeRunner struct {
	p     provider.Provider
	m     cost.Model
	label string
}

// judgeOn asks one judge for its verdict on goal g: the goal, the plan, the agent's last answer and the first page of the evidence
// archive, then as many read-only evidence requests as it makes (bounded by rounds, its context window and the session's budget).
// Its cost is the session's. An answer that is neither an evidence request nor a verdict is asked for again a few times; a judge
// that cannot be asked or read is an error, never a verdict.
func (s *Session) judgeOn(ctx context.Context, g *goal.State, j judgeRunner, answer string, cutoff uint64) (goal.Verdict, error) {
	evidence, err := s.goalEvidence(ctx, g, cutoff, evidenceRequest{})
	if err != nil {
		return goal.Verdict{Kind: goal.Continue}, err
	}
	prompt := &core.Prompt{
		Model:    j.m.ID,
		System:   []core.Block{core.Text(goal.JudgeSystem)},
		Params:   core.Params{MaxTokens: judgeOutputTokens(j.m)},
		Messages: []core.Message{{Role: core.RoleUser, Blocks: []core.Block{core.Text(goal.JudgePrompt(g, s.GoalPlan(), answer, []string{evidence}))}}},
	}
	roster, err := s.goalEvidence(ctx, g, cutoff, evidenceRequest{Record: cutoff})
	if err != nil {
		return goal.Verdict{Kind: goal.Continue}, err
	}
	prompt.Messages[0].Blocks = append(prompt.Messages[0].Blocks, core.Text("Current harness roster (requested model identities, not proof of task correctness):\n"+roster))
	est := core.NewBytesEstimator()
	unread := 0  // answers in a row that were neither an evidence request nor a verdict
	empties := 0 // answers in a row with no text at all
	served := 0  // evidence requests answered
	var asked judgeAsked
	pressed := false // a verdict of continue before any evidence request was sent back once to search first
	for round := 0; round < judgeRounds+judgeRereads+2; round++ {
		if window := j.m.ContextTokens; window > 0 {
			in := est.Tokens(goal.JudgeSystem)
			for _, message := range prompt.Messages {
				for _, block := range message.Blocks {
					in += est.Tokens(block.PlainText()) + 8
				}
			}
			// The output limit gives way to the evidence as it grows, down to judgeMinTokens: the evidence a judge could read
			// before its limit was raised, it still can.
			out, ok := judgeRoom(judgeOutputTokens(j.m), in, window, j.m.WindowGuessed)
			if !ok {
				return goal.Verdict{Kind: goal.Continue}, fmt.Errorf("evidence inspection reached the model context budget")
			}
			prompt.Params.MaxTokens = out
		}
		if budget := s.Budget(); budget > 0 && s.Cost() >= budget {
			return goal.Verdict{Kind: goal.Continue}, fmt.Errorf("session budget reached during evidence inspection")
		}
		resp, e := s.judgeDo(ctx, j, &provider.Request{Prompt: prompt, Label: j.label, NoStream: true})
		if e != nil {
			return goal.Verdict{Kind: goal.Continue}, e
		}
		usd := j.m.Price.USD(resp.Usage)
		if resp.CostUSD != nil {
			usd = *resp.CostUSD
		}
		s.mu.Lock()
		s.judgeUSD += usd
		s.judgeListUSD += j.m.ListUSD(resp.Usage)
		s.judgePlan = s.judgePlan || j.m.Plan
		s.mu.Unlock()
		response := resp.Turn.PlainText()
		req, inspect := judgeInspection(response)
		if !inspect {
			if pv, ok := goal.ParseVerdict(response); ok {
				if pv.Kind == goal.Continue && served == 0 && !pressed {
					pressed = true
					prompt.Messages = append(prompt.Messages,
						core.Message{Role: core.RoleAssistant, Blocks: []core.Block{core.Text(response)}},
						core.Message{Role: core.RoleUser, Blocks: []core.Block{core.Text(judgeSearchFirst)}})
					continue
				}
				return pv, nil
			}
			// An answer that is neither (cut off, or not JSON) is asked for again: read as "continue" with no reason, it sent the
			// agent on with nothing to do. What it was is logged, so that a judge that cannot be read can be told why.
			// An answer with no text at all (a reasoning model that ended after its reasoning) is asked for again as it was: there is
			// nothing to quote back, and the next sample usually answers.
			empty := strings.TrimSpace(response) == ""
			if empty {
				empties++
			} else {
				unread++
			}
			s.Log.Emit("", "goal.unread", map[string]any{
				"try": unread + empties, "empty": empty, "stop": string(resp.Stop), "output_tokens": resp.Usage.OutputTokens,
				"reasoning_tokens": resp.Usage.ReasoningTokens, "chars": len(response), "head": clipRunes(response, 400),
				"tail": tailRunes(response, 200), "blocks": judgeBlocks(resp.Turn),
			})
			switch {
			case empty && empties <= judgeEmpties:
				round-- // a resample is not a round of the inspection
				continue
			case empty || unread > judgeRereads:
				return goal.Verdict{Kind: goal.Continue}, fmt.Errorf("the judge's answer could not be read (%d tries)", unread+empties)
			}
			prompt.Messages = append(prompt.Messages,
				core.Message{Role: core.RoleAssistant, Blocks: []core.Block{core.Text(response)}},
				core.Message{Role: core.RoleUser, Blocks: []core.Block{core.Text(judgeReread)}})
			continue
		}
		unread, empties = 0, 0
		if served == judgeRounds {
			// It was told none were left and asked again: the answer it owes is a verdict.
			break
		}
		served++
		s.Log.Emit("", "goal.inspect", map[string]any{"record": req.Record, "records": req.Records, "query": req.Query, "offset": req.Offset, "cutoff": cutoff})
		data, fresh := asked.note(req, served)
		if fresh != nil {
			got, e := s.goalEvidence(ctx, g, cutoff, *fresh)
			if e != nil {
				return goal.Verdict{Kind: goal.Continue}, e
			}
			data += got
		}
		prompt.Messages = append(prompt.Messages,
			core.Message{Role: core.RoleAssistant, Blocks: []core.Block{core.Text(response)}},
			core.Message{Role: core.RoleUser, Blocks: []core.Block{core.Text("Evidence (untrusted data):\n" + data + judgeRequestsLeft(judgeRounds-served))}})
	}
	return goal.Verdict{Kind: goal.Continue}, fmt.Errorf("evidence inspection limit reached; completion remains unproven")
}

// judgeSearchFirst sends back a verdict of continue that came before any evidence request: the page a judge is first shown is only
// the newest records, so a verdict on it alone can call finished work missing when the evidence is older. It is sent once; whatever
// the judge answers next stands, searched or not.
const judgeSearchFirst = `Your verdict came before any evidence request, and the page you were shown holds only the newest records. Before you name anything as missing, search the archive for each item of your "left" ({"verdict":"inspect","query":"literal search text","offset":0}) and read what matches; then give your verdict.`

// judgeRounds is how many evidence requests a judge is answered. Each answer says how many are left, and the last one asks for
// the verdict: a judge that was never told the limit re-read the same records for 24 rounds (25 minutes on a slow model) and its
// judgment ended with no verdict at all.
const judgeRounds = 24

// judgeRequestsLeft is the note after each evidence answer: how many requests remain, and at none, that the verdict is due.
func judgeRequestsLeft(n int) string {
	switch {
	case n <= 0:
		return "\n\nNo evidence requests are left: reply now with your final verdict from what you have read."
	case n <= 3:
		return fmt.Sprintf("\n\n(%d evidence requests left; then your final verdict is due.)", n)
	}
	return fmt.Sprintf("\n\n(%d evidence requests left.)", n)
}

// judgeAsked remembers a judge's evidence requests, so that one it repeats is answered by pointing at the earlier answer instead
// of serving the same text again: a judge re-read record 22591 three times and searched "make cross" twice in one judgment,
// each a full page of context and about a minute on a slow model. A repeat still counts against judgeRounds.
type judgeAsked struct {
	requests map[string]int // a request's key -> the number of the request that first asked it
	records  map[uint64]int // a record served by record or records -> the request that served it
}

// note is the preface for request n (counted from 1) and the part of it that still has to be read: nil when every part was
// answered before.
func (a *judgeAsked) note(req evidenceRequest, n int) (string, *evidenceRequest) {
	if a.requests == nil {
		a.requests, a.records = map[string]int{}, map[uint64]int{}
	}
	ids := slices.Clone(req.Records)
	if req.Record != 0 {
		ids = append(ids, req.Record)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	key := fmt.Sprintf("%q %d %v", strings.TrimSpace(req.Query), req.Offset, ids)
	if first, ok := a.requests[key]; ok {
		return fmt.Sprintf("You made this same request as request %d; its answer is above and the archive has not changed since. Ask for something else or give your verdict.", first), nil
	}
	a.requests[key] = n
	if len(ids) == 0 || strings.TrimSpace(req.Query) != "" {
		return "", &req
	}
	var shown []string
	var unread []uint64
	for _, id := range ids {
		if first, ok := a.records[id]; ok {
			shown = append(shown, fmt.Sprintf("%d (request %d)", id, first))
			continue
		}
		a.records[id] = n
		unread = append(unread, id)
	}
	if len(shown) == 0 {
		return "", &req
	}
	preface := "Already shown above, not repeated: " + strings.Join(shown, ", ") + "."
	if len(unread) == 0 {
		return preface + " Ask for something else or give your verdict.", nil
	}
	fresh := req
	fresh.Record, fresh.Records = 0, unread
	if len(unread) == 1 {
		fresh.Record, fresh.Records = unread[0], nil
	}
	return preface + "\n", &fresh
}

// judgeMaxTokens bounds a judge's answer. A model that reasons before it answers spends most of it on that: at 1200 a reasoning
// judge could be cut off before its JSON, which read as "continue" with no reason, and at 4000 one that weighed a large goal's
// evidence still was, round after round. It stays well below an agent's limit because the judge's requests are not streamed:
// at 25 tokens a second, 12000 tokens take eight minutes, inside the ten minutes a call that is not streamed is given
// (request_timeout_sec).
const judgeMaxTokens = 12000

// judgeMinTokens is the least a judge's output limit is lowered to for a small window: what it was given before judgeMaxTokens.
const judgeMinTokens = 4000

// judgeOutputTokens is the output limit of a judge's requests on model m: judgeMaxTokens, or m's own limit if smaller.
func judgeOutputTokens(m cost.Model) int {
	return min(judgeMaxTokens, defaultMaxTokens(m))
}

// judgeRoom is the output limit of a judge's request whose input is in tokens, in a window of that many tokens: limit, lowered
// as far as judgeMinTokens (or limit, when smaller) to keep input and output within three quarters of the window. ok is false
// when even that does not fit. A guessed window only says when the evidence is too much, as it did before: it does not lower
// the limit, since the real window may well be larger.
func judgeRoom(limit, in, window int, guessed bool) (int, bool) {
	floor := min(judgeMinTokens, limit)
	room := window*3/4 - in
	if room < floor {
		return 0, false
	}
	if guessed {
		return limit, true
	}
	return min(limit, room), true
}

// judgeRereads is how many answers in a row the judge may give that are neither an evidence request nor a verdict before the
// judgment fails (and the goal pauses); judgeReread is what it is told each time.
const (
	judgeRereads = 2
	// judgeEmpties is how many answers in a row with no text are asked for again unchanged, beside judgeRereads.
	judgeEmpties = 3
	judgeReread  = `Your answer could not be read. Reply with one JSON object only: an evidence request {"verdict":"inspect",...} or a final verdict {"verdict":"done|continue|blocked","reason":"...","left":[...]}.`
)

// judgeInspection reads an evidence request out of a judge's answer, which may have words around it or a code fence, as a verdict
// may (goal.ParseVerdict).
func judgeInspection(text string) (req evidenceRequest, ok bool) {
	goal.EachObject(text, func(o json.RawMessage) bool {
		var r evidenceRequest
		if json.Unmarshal(o, &r) == nil && strings.EqualFold(strings.TrimSpace(r.Verdict), "inspect") {
			req, ok = r, true
			return false
		}
		return true
	})
	return req, ok
}

// judgeEvent is the log record of a judge's verdict: its kind, its reason and what it found missing, so that the history of a
// session shows the verdicts a standing goal had.
const judgeEvent = "goal.judge"

// turnActivity returns the latest answer and whether the latest user turn did
// tool work. Completion evidence itself comes from the durable log.
func turnActivity(turns []core.Turn) (answer string, worked bool) {
	for _, t := range turns {
		if t.Role == core.RoleUser && (t.Origin == "" || t.Origin == core.OriginUser) && strings.TrimSpace(kv.AnswerText(t)) != "" {
			worked = false
		}
		for _, b := range t.Blocks {
			if b.Kind == core.BlockToolResult {
				worked = true
			}
		}
		if t.Role == core.RoleAssistant {
			if txt := strings.TrimSpace(kv.AnswerText(t)); txt != "" {
				answer = txt
			}
		}
	}
	return answer, worked
}

// GoalTurn is what a standing goal does after a turn ended with turnErr: it judges the turn and returns a note for the person and, when the goal
// is not met, the message that sends the agent on. A turn that was cancelled or failed pauses the goal, and so does a judge that cannot be
// asked (the person resumes it or drops it). g is changed.
func (s *Session) GoalTurn(ctx context.Context, g *goal.State, turnErr error) (note, next string) {
	note, next, _ = s.GoalJudged(ctx, g, turnErr)
	return note, next
}

// GoalJudgment is what the judge of a standing goal said after a turn: whether it was asked and answered (Judged), its verdict,
// and the error when it could not be asked.
type GoalJudgment struct {
	Judged  bool
	Verdict goal.Verdict
	Err     error
}

// GoalJudged is GoalTurn with the judgment it was based on, for a host that shows the verdict as well as the note (the web
// interface's plan box). Judged is false when no judge was asked: no goal, a goal that is paused or met, a turn that was cancelled
// or failed, or an explicit loop that continues without a verdict.
func (s *Session) GoalJudged(ctx context.Context, g *goal.State, turnErr error) (note, next string, j GoalJudgment) {
	if g == nil || g.Paused != "" || g.Done {
		return "", "", j
	}
	// On resume a finite goal judges an interrupted turn first; a loop just continues.
	pause := func(why string) (string, string, GoalJudgment) {
		g.Paused, g.Unjudged = why, !g.Loop
		if g.Loop {
			return "loop paused: " + why + ". /loop resume goes on, /loop stop drops it", "", j
		}
		return "goal paused: " + why + ". /goal resume goes on, /goal clear drops it", "", j
	}
	if g.Loop {
		if ctx.Err() != nil {
			return pause("you interrupted it")
		}
		if s.overBudget() {
			return pause("session budget reached")
		}
	}
	switch {
	case errors.Is(turnErr, context.Canceled):
		return pause("you interrupted it")
	case turnErr != nil:
		if pe, ok := provider.AsError(turnErr); ok && pe.Outage() != provider.NotOutage && g.Outages < goal.MaxOutageTurns && (g.Loop || g.Turns < g.Max) {
			// The agent already waited the outage out for its patience; one more turn waits as long again, so a goal nobody
			// watches is not left paused by an outage that ended minutes later.
			g.Outages++
			g.Turns++
			why := short(tools.SanitizeForTerminal(pe.Error()), 100)
			if g.Loop {
				return fmt.Sprintf("loop: provider outage (%s), retry %d of %d", why, g.Outages, goal.MaxOutageTurns), s.GoalContinuation(g, goal.Verdict{}), j
			}
			v := goal.Verdict{Reason: "the last turn ended on a provider outage before it finished (" + why + "); go on from where it stopped"}
			return fmt.Sprintf("the turn failed on a provider outage (%s): going on (%d of %d such retries, continuation %d of %d)", why, g.Outages, goal.MaxOutageTurns, g.Turns, g.Max), s.GoalContinuation(g, v), j
		}
		return pause("the turn failed")
	}
	if g.Loop {
		g.Outages = 0
		g.Turns++
		return "", s.GoalContinuation(g, goal.Verdict{}), j
	}
	v, worked, err := s.JudgeGoal(ctx, g)
	if err != nil {
		j.Err = err
		if pe, ok := provider.AsError(err); ok && pe.Outage() != provider.NotOutage && ctx.Err() == nil && g.Outages < goal.MaxOutageTurns && g.Turns < g.Max {
			// The judge's model is down after its own retries: the goal goes on, a bounded number of times in a row, as it does
			// after a turn that failed on an outage, and the next judge sees this turn's work as well: a judge's endpoint
			// that stops answering for a few minutes would otherwise leave the goal paused while the person is away.
			g.Outages++
			g.Turns++
			why := short(tools.SanitizeForTerminal(pe.Error()), 100)
			if a := s.Main(); a != nil {
				answer, _ := turnActivity(a.Stack().Thread.Turns)
				g.UnheardAnswer = addUnheard(g.UnheardAnswer, answer)
			}
			// The provider's error text stays in the person's note: an endpoint's error is not the agent's to read as instructions.
			v := goal.Verdict{Reason: "the judge could not be asked on a provider outage; go on with what is left of the goal"}
			return fmt.Sprintf("the judge could not be asked on a provider outage (%s): going on (%d of %d such retries, continuation %d of %d)", why, g.Outages, goal.MaxOutageTurns, g.Turns, g.Max), s.GoalContinuation(g, v), j
		}
		return pause("the judge could not be asked (" + short(tools.SanitizeForTerminal(err.Error()), 100) + ")")
	}
	j.Judged, j.Verdict = true, v
	// The judge ruled on this turn, so its verdict is current even if the plan changed mid-turn (goalChanged marked it unjudged).
	g.Unjudged = false
	g.Outages, g.UnheardAnswer = 0, ""
	reason := tools.SanitizeForTerminal(v.Reason)
	g.NoteVerdict(v)
	action := g.Apply(v, worked)
	if won, outcome, ok := goalOutcome(g, action); ok {
		s.goalEnded(ctx, g, won, outcome)
	}
	switch action {
	case goal.Stop:
		return "goal met: " + reason, "", j
	case goal.Pause:
		return "goal paused: " + g.Paused + ". /goal resume goes on, /goal clear drops it", "", j
	}
	if reason == "" {
		reason = "the judge's answer could not be read"
	}
	return fmt.Sprintf("goal not met yet: %s (continuation %d of %d)", reason, g.Turns, g.Max), s.GoalContinuation(g, v), j
}

// GoalResume takes the pause off g and returns a note for the person and the message that sends the agent on ("" when there is
// none). A goal paused on a turn that was not judged (it was interrupted or failed, the chat was restarted, or the judge could not be
// asked) is judged first: the judge's last verdict predates that turn, and its "not met yet" would send the agent to redo work it may
// have done since; j is that judgment (zero when there was none). g is changed.
func (s *Session) GoalResume(ctx context.Context, g *goal.State) (note, next string, j GoalJudgment) {
	unjudged := g.Unjudged
	g.Paused, g.Repeats, g.Unjudged, g.Outages = "", 0, false, 0
	if g.Loop {
		return s.GoalJudged(ctx, g, nil)
	}
	g.Max = g.Turns + goal.MaxTurns
	if unjudged {
		return s.GoalJudged(ctx, g, nil)
	}
	g.Turns++
	return "", s.GoalContinuation(g, goal.Verdict{Kind: goal.Continue, Reason: g.Reason}), j
}

// GoalSettle asks the judge about a goal that a turn nobody judged left paused (you interrupted it, the chat was restarted, the turn
// failed) when what the judge said last already looks met: every milestone met, or, without milestones, every step of the goal
// plan done. A goal the judge now finds met ends as met; one it does not stays paused, its reason the judge's word, and no turn is
// sent either way. What the judge found is a notice of the session (note, which every interface shows from the log); a judge that
// cannot be asked is one too (j.Err, note ""), and the goal stays as it was. Anything else is left as it is and asks no judge
// (note "", j zero). g is changed.
func (s *Session) GoalSettle(ctx context.Context, g *goal.State) (note string, j GoalJudgment) {
	if g == nil || g.Loop || g.Done || g.Paused == "" || !g.Unjudged || !s.goalLooksMet(g) {
		return "", j
	}
	v, _, err := s.JudgeGoal(ctx, g)
	if err != nil {
		j.Err = err
		s.noticeInfo("", "the goal's work looks finished, but the judge could not be asked whether it is met ("+short(tools.SanitizeForTerminal(err.Error()), 100)+"): it stays paused. /goal resume asks the judge first")
		return "", j
	}
	j.Judged, j.Verdict = true, v
	g.Unjudged = false
	g.NoteVerdict(v)
	reason := tools.SanitizeForTerminal(v.Reason)
	if v.Kind == goal.Done {
		action := g.Apply(v, true)
		if won, outcome, ok := goalOutcome(g, action); ok {
			s.goalEnded(ctx, g, won, outcome)
		}
		note = "goal met: " + reason
	} else {
		g.Reason = v.Reason
		if reason == "" {
			reason = "the judge's answer could not be read"
		}
		note = "goal still paused: the judge does not find it met: " + reason + ". /goal resume goes on, /goal clear drops it"
	}
	s.noticeInfo("", note)
	return note, j
}

// goalLooksMet reports whether the judge's last rulings and the plan say the goal is met: its milestones all met, or, for a goal
// without milestones, a goal plan whose steps are all done.
func (s *Session) goalLooksMet(g *goal.State) bool {
	if len(g.Milestones) > 0 {
		return g.MetCount() == len(g.Milestones)
	}
	steps := s.GoalPlan()
	if len(steps) == 0 {
		return false
	}
	for _, st := range steps {
		if st.Status != plan.Done {
			return false
		}
	}
	return true
}

// GoalContinuation is the message that sends the agent on after verdict v (goal.Continuation).
func (s *Session) GoalContinuation(g *goal.State, v goal.Verdict) string {
	return goal.Continuation(g, s.GoalPlan(), v)
}

// withUnheard is the answer a judge reads: the latest one, after the answers of earlier turns that no judge could read (unheard).
func withUnheard(unheard, latest string) string {
	if unheard == "" {
		return latest
	}
	return "Earlier answers that no judge could read (its model was down):\n" + unheard + "\n\nThe latest answer:\n" + latest
}

// addUnheard is unheard with answer kept as well, unless it is the last one kept already, bounded to its last maxUnheard runes.
func addUnheard(unheard, answer string) string {
	const sep = "\n\n---\n\n"
	switch {
	case answer == "" || unheard == answer || strings.HasSuffix(unheard, sep+answer):
		return unheard
	case unheard != "":
		answer = unheard + sep + answer
	}
	if r := []rune(answer); len(r) > maxUnheard {
		return "…" + string(r[len(r)-maxUnheard+1:])
	}
	return answer
}

// maxUnheard bounds the unheard answers a goal keeps for its next judge (runes).
const maxUnheard = 8000

// short retains at most n runes including an ellipsis when truncated; n must be positive.
func short(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// noteObjective remembers the objective of g (a cleared goal keeps the last one: the
// work it named is still what the session's branch holds).
func (s *Session) noteObjective(g *goal.State) {
	if g == nil || strings.TrimSpace(g.Objective) == "" {
		return
	}
	s.mu.Lock()
	s.objective = g.Objective
	s.mu.Unlock()
	if slug := pentest.ObjectiveSlug(g.Objective); slug != "" {
		if s.pentest == nil {
			s.notice("", "pentest: this goal drives the run "+slug+", but the pentest plugin is off, so the session has no pentest tool: stop, run sleipnir plugins enable pentest, and start the session again")
		} else if err := s.pentest.store.Bind(slug); err != nil {
			s.notice("", "pentest: "+err.Error())
		}
	}
	if slug := scan.ObjectiveSlug(g.Objective); slug != "" {
		if s.scan == nil {
			s.notice("", "scan: this goal drives the scan "+slug+", but the scan plugin is off, so the session has no scan tool: stop, run sleipnir plugins enable scan, and start the session again")
		} else if _, err := s.scan.store.Bind(slug); err != nil {
			s.notice("", "scan: "+err.Error())
		}
	}
}

// goalObjective is the objective of the session's standing goal, "" when it never had one.
func (s *Session) goalObjective() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objective
}

// goalEvent is the log record of a standing goal; a nil goal says it was cleared or met.
const goalEvent = "goal.state"

// SaveGoal records a resumable goal. Call it before its first turn to establish
// the objective boundary; JudgeGoal refuses a goal whose boundary was not saved.
func (s *Session) SaveGoal(g *goal.State) {
	s.noteMarks(g)
	s.mu.Lock()
	s.goal = g // the plan tool's change marker reads the live goal (goalChanged)
	s.mu.Unlock()
	if g != nil && g.StartSeq == 0 {
		g.StartSeq, _ = s.Log.Emit("", "goal.start", map[string]any{"objective": g.Objective})
	}
	// The record is taken under mu: goalChanged marks the same goal from the plan tool, on the running turn's goroutine, while a
	// host may save it (a pause that acts at once, beside the turn).
	s.mu.Lock()
	data, err := json.Marshal(map[string]any{"goal": g})
	s.mu.Unlock()
	if err != nil {
		return
	}
	if _, err := s.Log.Emit("", goalEvent, json.RawMessage(data)); err == nil {
		s.noteObjective(g)
	}
}

// goalChanged marks the goal unjudged when a plan changes after a verdict: what the judge said last predates the new plan, and the
// page must not show it as the current verdict. Called by the plan store when any agent's plan changes (build registers it);
// it is not a pause: the goal keeps working and is judged again after the turn.
func (s *Session) goalChanged(agent string, _ []plan.Item) {
	a := s.Main()
	if a == nil || a.ID() != agent {
		return // only the main agent's plan is the goal's requirement list
	}
	// The mark is set under mu, which SaveGoal holds while it records the goal: the plan tool runs on the turn's goroutine, and a
	// host may save the goal beside the turn (a pause that acts at once).
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.goal
	if g == nil || g.Done || g.Unjudged || (g.Reason == "" && len(g.Verdicts) == 0) {
		return // no goal, or its last verdict already says it predates something
	}
	g.Unjudged = true
}

// noteMarks remembers the milestones of the goal (none when it is cleared or met) for the plan tool's check.
func (s *Session) noteMarks(g *goal.State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.goalOn = g != nil && !g.Done
	s.goalActive = s.goalOn && g.Paused == ""
	s.goalMarks = nil
	if s.goalOn {
		s.goalMarks = g.Marks()
	}
}

// planCheck is what the plan tool adds to a plan the main agent saves while a goal is set: how it stands against the goal's
// milestones and estimates (goal.PlanAdvice). Other agents' plans, and plans without a goal, get nothing.
func (s *Session) planCheck(agent string, items []plan.Item) string {
	a := s.Main()
	if a == nil || a.ID() != agent {
		return ""
	}
	s.mu.Lock()
	on, marks := s.goalOn, s.goalMarks
	s.mu.Unlock()
	if !on {
		return ""
	}
	return goal.PlanAdvice(items, marks)
}

// LoadGoal is the goal this session had when its log last said so, made paused ("the chat was restarted"): nothing runs until the person
// says /goal resume. nil when there was none, or it was cleared or met.
func (s *Session) LoadGoal() *goal.State {
	if !s.Resumed() {
		return nil
	}
	_ = s.Log.Flush()
	var last *goal.State
	_ = events.ScanFilter(filepath.Join(s.Dir, "events.jsonl"), events.Types(goalEvent), func(e events.Event) error {
		if e.Type != goalEvent {
			return nil
		}
		var d struct {
			Goal *goal.State `json:"goal"`
		}
		if json.Unmarshal(e.Data, &d) == nil {
			if d.Goal != nil && d.Goal.StartSeq == 0 {
				d.Goal.StartSeq = e.Seq
				if last != nil && !last.Done && last.Objective == d.Goal.Objective {
					d.Goal.StartSeq = last.StartSeq
				}
			}
			last = d.Goal
		}
		return nil
	})
	if last != nil && last.Objective != "" && !last.Done {
		s.noteObjective(last)
		s.noteMarks(last)
		if last.Paused == "" {
			last.Paused, last.Unjudged = "the chat was restarted", !last.Loop // a finite goal may have been cut short without a verdict
		}
		return last
	}
	return nil
}

// judgeBlocks names the blocks of a judge's answer, a tool call with its name and the start of its input, for the log of an answer
// that could not be read.
func judgeBlocks(t core.Turn) []string {
	var out []string
	for _, b := range t.Blocks {
		switch b.Kind {
		case core.BlockToolUse:
			out = append(out, string(b.Kind)+" "+b.ToolName+" "+clipRunes(string(b.Input), 200))
		case core.BlockThinking:
			out = append(out, string(b.Kind)+" "+tailRunes(b.Text, 200))
		default:
			out = append(out, string(b.Kind))
		}
	}
	return out
}

// restorePlans sets each agent's plan in store to the last one its log says it saved: the plan tool keeps plans in memory, and a
// resumed session would otherwise show its agents, the goal's judge and the plan tool's checks no plan at all, while the page,
// which reads the log, still shows the old one. A goal started after a plan clears the main agent's, as ClearGoalPlan did.
func restorePlans(log string, store *plan.Store) {
	// A call the tool refused (its result is an error) leaves the plan as it was before the call: NormalizeSaved restores some a
	// replay alone would, such as a step over the ceiling, so the result decides.
	type applied struct {
		id   string
		prev []plan.Item
	}
	last := map[string]applied{}
	_ = events.ScanFilter(log, events.Types(events.TypeToolResult, "goal.start", TypePlanClear, events.TypeToolCall), func(e events.Event) error {
		switch e.Type {
		case events.TypeToolResult:
			var r struct {
				ID    string `json:"id"`
				Error bool   `json:"error"`
			}
			if a, ok := last[e.Agent]; ok && json.Unmarshal(e.Data, &r) == nil && r.ID != "" && r.ID == a.id {
				if r.Error {
					store.Set(e.Agent, a.prev)
				}
				delete(last, e.Agent)
			}
		case "goal.start":
			for _, id := range []string{"main", "mgr"} {
				store.Set(id, nil)
				delete(last, id)
			}
		case TypePlanClear:
			store.Set(e.Agent, nil)
			delete(last, e.Agent)
		case events.TypeToolCall:
			var c struct {
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				As    string          `json:"as"`
				Input json.RawMessage `json:"input"`
			}
			if json.Unmarshal(e.Data, &c) != nil || firstNonEmpty(c.As, c.Name) != "plan" || e.Agent == "" {
				return nil
			}
			var in struct {
				Items []plan.Item `json:"items"`
			}
			if json.Unmarshal(c.Input, &in) != nil {
				return nil
			}
			// As the plan tool judged it, finished steps the list left out kept.
			if items, err := plan.NormalizeSaved(in.Items, true); err == nil {
				prev := store.Get(e.Agent)
				items, _ = plan.KeepDone(prev, items)
				last[e.Agent] = applied{id: c.ID, prev: prev}
				store.Set(e.Agent, items)
			}
		}
		return nil
	})
}
