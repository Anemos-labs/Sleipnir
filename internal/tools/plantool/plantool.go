// Package plantool is the model's plan: it sets the list of steps that the harness shows back at the end of every request.
package plantool

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/plan"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// Tool sets the calling agent's plan in a store.
type Tool struct {
	store *plan.Store
	check func(agent string, items []plan.Item) string
}

// New returns the tool over a store.
func New(s *plan.Store) *Tool { return &Tool{store: s} }

// WithCheck has the tool add what check says about a plan it saved to its result (a goal's milestones that no step names, say):
// advice to the agent, never a refusal, since a refused plan costs a turn and keeps no plan at all.
func (t *Tool) WithCheck(check func(agent string, items []plan.Item) string) *Tool {
	t.check = check
	return t
}

const schema = `{"type":"object","properties":{"items":{"type":"array","description":"the whole plan, in order","items":{"type":"object","properties":{` +
	`"step":{"type":"string","description":"one concrete step, in one short sentence"},` +
	`"status":{"type":"string","enum":["pending","doing","done"]},` +
	`"effort":{"type":"number","description":"your estimate of the step's work in hours"},` +
	`"milestone":{"type":"string","description":"the id of the goal milestone the step serves, such as M3"}},"required":["step","status"]}}},"required":["items"]}`

// Spec implements tools.Tool. The tool changes nothing but the plan, so it is read-only for the permission engine.
func (*Tool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name: "plan",
		Description: "Your plan for the task: send the whole list each time. Keep open step titles unchanged; omitted finished steps stay in the plan. For any task of three steps or more, make the plan first: concrete steps, " +
			"the last one always checking the result (run the tests, run the program). Mark the step you are on doing and finished steps done; one step doing at a time. " +
			"The plan is shown to you again at the end of every request, so you keep to it; a task is not finished while a step is open. " +
			"Give each step an effort estimate in hours and, for a goal with milestones, the milestone it serves: progress is weighed by the estimates, so cover all of the work, split a step of more than a few hours, " +
			"add steps for work you discover, and mark a step done only when its work is finished and checked, not when it is handed to someone.",
		InputSchema: json.RawMessage(schema),
		ReadOnly:    true,
	}
}

var (
	// brokenTail is what is left at the end of a step when a model writes its list as Python and the endpoint reads it as JSON.
	brokenTail = regexp.MustCompile(`'\s*,\s*'(?:step|status|effort|milestone)'\s*:\s*'?$`)
	// doneInText and doingInText are a status a model writes into the step's text: a mark before it, or "— done: what came of it"
	// after it.
	doneInText  = regexp.MustCompile(`(?i)^\s*(?:\[x\]|✓|✔|✅)\s*|\s+[—–-]+\s*(?:done|completed)(?:\s*[:.]|$)|\s*\((?:done|completed)\)\s*$`)
	doingInText = regexp.MustCompile(`(?i)^\s*\[(?:~|>|/)\]\s*|\s+[—–-]+\s*(?:doing|in progress)(?:\s*[:.]|$)|\s*\((?:doing|in progress)\)\s*$`)
)

// takeStatus reads a step's status from its text when the model gave none: without it the plan of a model that leaves the field out
// never moves. The text keeps its words.
func takeStatus(it *plan.Item, text string) {
	if strings.TrimSpace(it.Status) != "" {
		return
	}
	switch {
	case doneInText.MatchString(text):
		it.Status = plan.Done
	case doingInText.MatchString(text):
		it.Status = plan.Doing
	}
}

// effortInText is an estimate at the end of a step's text, as the plan is shown back ("~0.5h") or in brackets ("(2h)", "(~30 min)").
var effortInText = regexp.MustCompile(`(?i)[\s,;:–—-]*(?:~\s*(\d+(?:\.\d+)?\s*(?:h|hrs?|hours?|m|mins?|minutes?|d|days?))|\(\s*~?\s*(\d+(?:\.\d+)?\s*(?:h|hrs?|hours?|m|mins?|minutes?|d|days?))\s*\))\.?\s*$`)

// takeEffort fills missing effort and returns the text before the estimate for
// status detection, even when explicit effort keeps the original title intact.
func takeEffort(it *plan.Item) string {
	m := effortInText.FindStringSubmatchIndex(it.Step)
	if m == nil || m[0] == 0 {
		return it.Step
	}
	if it.Effort > 0 {
		return it.Step[:m[0]]
	}
	from, to := m[2], m[3]
	if from < 0 {
		from, to = m[4], m[5]
	}
	b, _ := json.Marshal(it.Step[from:to])
	var h plan.Hours
	if json.Unmarshal(b, &h) == nil && h > 0 {
		it.Effort, it.Step = h, it.Step[:m[0]]
	}
	return it.Step
}

// pick is one when cond holds, else other.
func pick(cond bool, one, other string) string {
	if cond {
		return one
	}
	return other
}

// Run implements tools.Tool.
func (t *Tool) Run(_ context.Context, c *tools.Call) (*tools.Result, error) {
	var in struct {
		Items []plan.Item `json:"items"`
	}
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return tools.Errorf(`invalid arguments (%v): send {"items": [{"step": "...", "status": "pending"}, ...]}`, err), nil
	}
	for i := range in.Items {
		it := &in.Items[i]
		it.Step = brokenTail.ReplaceAllString(it.Step, "")
		text := takeEffort(it)
		takeStatus(it, text)
	}
	// Any agent may hand steps to child agents, so several steps may be doing at once.
	items, err := plan.NormalizeDelegated(in.Items)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	prev := t.store.Get(c.Env.Agent)
	// A copied display tag would make KeepDone retain a second, finished
	// copy of a reopened step. Prefer literal titles over inferred matches.
	prior := make(map[string]bool, len(prev))
	tags := make(map[string]bool, len(prev))
	for _, it := range prev {
		key := strings.ToLower(it.Step)
		prior[key] = true
		if tag := plan.Tag(it); tag != "" {
			tags[key+strings.ToLower(tag)] = true
		}
	}
	for i, it := range items {
		key := strings.ToLower(it.Step)
		if prior[key] || !tags[key] {
			continue
		}
		if at := strings.LastIndex(it.Step, " ("); at > 0 {
			items[i].Step = it.Step[:at]
		}
	}
	// Count occurrences so a single row cannot erase two open tasks with the same title.
	listed := make(map[string]int, len(items))
	for _, it := range items {
		listed[strings.ToLower(it.Step)]++
	}
	for _, it := range prev {
		if it.Status != plan.Done {
			key := strings.ToLower(it.Step)
			if listed[key] == 0 {
				return tools.Errorf("Plan unchanged: missing open step %q. Keep its title, add subtasks as needed, and mark it done only after checking the work.\n%s", it.Step, plan.Reminder(prev)), nil
			}
			listed[key]--
		}
	}
	items, kept := plan.KeepDone(prev, items)
	if len(items) > 0 && slices.Equal(items, prev) {
		// Advice about a plan (the check's) was given when it was saved; given again for the same plan, it has a model send the
		// plan over and over instead of doing the work.
		return &tools.Result{Text: "this is the plan you already have (" + plan.Summary(items, nil) + "): nothing changed. Go on with the work, and send the plan again when a step's status changes."}, nil
	}
	t.store.Set(c.Env.Agent, items)
	text := fmt.Sprintf("plan saved (%s):\n%s", plan.Summary(items, nil), plan.Reminder(items))
	if kept > 0 {
		text += fmt.Sprintf("Your list left out %d finished %s; %s kept: finished steps stay in the plan as the record of what was done.\n", kept, pick(kept == 1, "step", "steps"), pick(kept == 1, "it is", "they are"))
	}
	if t.check != nil {
		if note := t.check(c.Env.Agent, items); note != "" {
			text += "\n" + note
		}
	}
	return &tools.Result{Text: text}, nil
}
