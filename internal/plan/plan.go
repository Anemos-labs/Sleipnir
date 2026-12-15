// Package plan is the plan an agent keeps for a task: a short list of steps, each pending, doing or done. A model writes it with the plan
// tool, the harness shows it back at the end of every request (the hot tail, which is never cached, so showing it costs the cache nothing),
// and a run that would end with steps open is asked once to finish them or to change the plan. Small models are poor at making a plan and
// worse at keeping to one; the evidence is that a plan the harness holds and repeats helps them more than any other single scaffold
// (docs/LANDSCAPE.md).
package plan

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	Pending = "pending"
	Doing   = "doing"
	Done    = "done"

	// MaxSteps and MaxStepRune are ceilings for memory only: up to 10000 steps of up to 16384 characters, each kept as the
	// agent wrote it; a plan over them is refused, not cut.
	MaxSteps    = 10000
	MaxStepRune = 1 << 14
	// MaxEffort is the largest estimate a step keeps (hours); a larger one is read as this.
	MaxEffort = 200
	// MaxMilestoneRune bounds the milestone id a step names.
	MaxMilestoneRune = 8
)

// Item is one step. Effort is the agent's estimate of the step's work in hours (0: none given); Milestone is the id of the goal
// milestone the step serves ("M3", "" for none). Both weigh the step in the plan's progress (Progress).
type Item struct {
	Step      string `json:"step"`
	Status    string `json:"status"`
	Effort    Hours  `json:"effort,omitempty"`
	Milestone string `json:"milestone,omitempty"`
}

// Hours is an effort estimate in hours. It reads a JSON number or a string a model writes for one ("3", "3h", "90m", "1.5 hours",
// "2d" for two working days of 8 hours); one it cannot read is no estimate, never a refused plan.
type Hours float64

// UnmarshalJSON implements json.Unmarshaler.
func (h *Hours) UnmarshalJSON(b []byte) error {
	*h = 0
	var n float64
	if json.Unmarshal(b, &n) == nil {
		*h = Hours(n)
		return nil
	}
	var s string
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	*h = parseHours(s)
	return nil
}

// hoursText is an estimate as a model writes it: a number and an optional unit.
var hoursText = regexp.MustCompile(`(?i)^~?\s*(\d+(?:\.\d+)?)\s*(m|min|mins|minutes?|h|hr|hrs|hours?|d|days?)?\.?$`)

func parseHours(s string) Hours {
	m := hoursText.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	switch u := strings.ToLower(m[2]); {
	case strings.HasPrefix(u, "m"):
		n /= 60
	case strings.HasPrefix(u, "d"):
		n *= 8
	}
	return Hours(n)
}

// milestoneID is a milestone id as a model writes it ("M3", "m3", "3", "Milestone 3", "**M3**").
var milestoneID = regexp.MustCompile(`(?i)^\**\s*(?:m|milestone\s*)?(\d{1,3})\b`)

// normMilestone is the id a step names, as the goal numbers its milestones ("M3"): a form ParseMilestones would number is
// rewritten, anything else kept as written (upper case, at most MaxMilestoneRune runes).
func normMilestone(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if m := milestoneID.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return "M" + strconv.Itoa(n)
	}
	s = strings.ToUpper(strings.Join(strings.Fields(s), ""))
	if r := []rune(s); len(r) > MaxMilestoneRune {
		s = string(r[:MaxMilestoneRune])
	}
	return s
}

// Normalize checks a list a model wrote and returns it cleaned: single-spaced one-line steps, a missing status taken as pending, and at
// most one step doing. The error says what to change.
func Normalize(in []Item) ([]Item, error) { return normalize(in, true) }

// NormalizeDelegated is Normalize for the plan of an agent that may hand its steps to child agents: any number of steps may be doing
// at once, one for each that a child is on. Held to one, an agent with four children on four steps could only mark finished work
// done or running work pending. A replay of a saved plan
// (resume, the web view) uses it too, since the tool already judged what it saved.
func NormalizeDelegated(in []Item) ([]Item, error) { return normalize(in, false) }

// NormalizeSaved is for a replay of a plan the tool accepted before (resume, the web view): an older version shortened a step
// over its limit and kept the plan, so a saved step over MaxStepRune is cut to it, and steps past MaxSteps are dropped, rather
// than the saved plan lost. delegated is NormalizeDelegated's rule on doing steps.
func NormalizeSaved(in []Item, delegated bool) ([]Item, error) {
	if len(in) > MaxSteps {
		in = in[:MaxSteps]
	}
	clipped := make([]Item, len(in))
	for i, it := range in {
		it.Step = cleanStep(it.Step) // as the tool counted it: leading spaces do not count toward the ceiling
		if r := []rune(it.Step); len(r) > MaxStepRune {
			it.Step = string(r[:MaxStepRune-1]) + "…"
		}
		clipped[i] = it
	}
	return normalize(clipped, !delegated)
}

// cleanStep is a step's text without control characters, its runs of space one space.
func cleanStep(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)), " ")
}

func normalize(in []Item, oneDoing bool) ([]Item, error) {
	if len(in) == 0 {
		return nil, fmt.Errorf(`the plan has no steps: give "items" as a list of {"step": "...", "status": "pending|doing|done"}`)
	}
	if len(in) > MaxSteps {
		return nil, fmt.Errorf("the plan has %d steps, over the %d-step ceiling", len(in), MaxSteps)
	}
	out := make([]Item, 0, len(in))
	doing := 0
	for i, it := range in {
		step := cleanStep(it.Step)
		if step == "" {
			return nil, fmt.Errorf("step %d is empty", i+1)
		}
		if n := utf8.RuneCountInString(step); n > MaxStepRune {
			return nil, fmt.Errorf("step %d is %d characters, over the %d-character ceiling", i+1, n, MaxStepRune)
		}
		st := strings.ToLower(strings.TrimSpace(it.Status))
		switch st {
		case "", Pending, "todo", "open":
			st = Pending
		case Doing, "in_progress", "in-progress", "active":
			st = Doing
			doing++
		case Done, "completed", "complete", "finished":
			st = Done
		default:
			return nil, fmt.Errorf("step %d has the status %q: use pending, doing or done", i+1, it.Status)
		}
		e := float64(it.Effort)
		switch {
		case math.IsNaN(e) || e < 0:
			e = 0
		case e > MaxEffort:
			e = MaxEffort
		}
		out = append(out, Item{Step: step, Status: st, Effort: Hours(math.Round(e*100) / 100), Milestone: normMilestone(it.Milestone)})
	}
	if oneDoing && doing > 1 {
		return nil, fmt.Errorf("%d steps are doing; one at a time: mark the others pending or done", doing)
	}
	return out, nil
}

// KeepDone is next with the finished steps of prev that it leaves out put back in front, in their order: a plan keeps what was
// done, so an agent that rewrites its plan cannot drop the record of finished work (a person clears a plan instead). A step of next
// with the same words as a finished one, whatever its status (an agent may reopen a step), counts as that step. kept is how many were
// put back.
func KeepDone(prev, next []Item) (merged []Item, kept int) {
	has := make(map[string]bool, len(next))
	for _, it := range next {
		has[stepKey(it.Step)] = true
	}
	var back []Item
	for _, it := range prev {
		if k := stepKey(it.Step); it.Status == Done && !has[k] {
			has[k] = true
			back = append(back, it)
		}
	}
	if len(back) == 0 {
		return next, 0
	}
	if len(back)+len(next) > MaxSteps {
		back = back[len(back)+len(next)-MaxSteps:] // the ceiling keeps the newest of what was done
		if len(back) == 0 {
			return next, 0
		}
	}
	return append(back, next...), len(back)
}

// stepKey is a step's words as KeepDone compares them: case and spacing aside.
func stepKey(s string) string { return strings.ToLower(cleanStep(s)) }

// Open is how many steps are not done.
func Open(items []Item) int {
	n := 0
	for _, it := range items {
		if it.Status != Done {
			n++
		}
	}
	return n
}

// DoneSteps are the texts of the steps that are done, in order.
func DoneSteps(items []Item) []string {
	var out []string
	for _, it := range items {
		if it.Status == Done {
			out = append(out, it.Step)
		}
	}
	return out
}

// DoneSteps are the texts of the agent's done steps.
func (s *Store) DoneSteps(agent string) []string { return DoneSteps(s.Get(agent)) }

// Lines renders every step in plan order.
func Lines(items []Item) string {
	return lines(items, 0)
}

// Reminder keeps open work visible in repeated model context. Once more than
// ten steps are done, show only the last five finished steps in plan order.
func Reminder(items []Item) string {
	done := len(items) - Open(items)
	if done <= 10 {
		return Lines(items)
	}
	return lines(items, done-5)
}

// lines skips the first omit finished steps without renumbering the rest.
func lines(items []Item, omit int) string {
	var b strings.Builder
	if omit > 0 {
		fmt.Fprintf(&b, "%d finished steps hidden. They stay in the plan.\n", omit)
	}
	for i, it := range items {
		mark := "[ ]"
		switch it.Status {
		case Done:
			if omit > 0 {
				omit--
				continue
			}
			mark = "[x]"
		case Doing:
			mark = "[>]"
		}
		fmt.Fprintf(&b, "%s %d. %s%s\n", mark, i+1, it.Step, Tag(it))
	}
	return b.String()
}

// Tag is what a line of the plan says beside a step's text: its milestone and its estimate (" (M3, 4h)"), "" for a step with
// neither.
func Tag(it Item) string {
	var parts []string
	if it.Milestone != "" {
		parts = append(parts, it.Milestone)
	}
	if it.Effort > 0 {
		parts = append(parts, FormatHours(float64(it.Effort)))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// FormatHours is an estimate as a person reads it: "45m", "3h", "1.5h".
func FormatHours(h float64) string {
	if h < 1 {
		return strconv.Itoa(int(math.Max(1, math.Round(h*60)))) + "m"
	}
	return strconv.FormatFloat(math.Round(h*10)/10, 'f', -1, 64) + "h"
}

// Mark is what the judge has ruled on one milestone of a goal: Ruled says whether it has ruled on the goal's milestones yet.
type Mark struct {
	ID    string
	Met   bool
	Ruled bool
}

// Weighed is how far a plan is, in the plan's own estimate (hours, or steps when no step has one): Done is the work of the steps
// done, Claimed the part of the steps marked done that the judge has ruled unmet (counted open), and Total all of it, with a share
// for each milestone that no step names (Missing). Hours says whether the weights are estimates in hours.
type Weighed struct {
	Done, Claimed, Total float64
	Missing              []string
	Hours                bool
}

// Pct is Done as a share of Total, from 0 to 100.
func (w Weighed) Pct() int {
	if w.Total <= 0 {
		return 0
	}
	if w.Done == w.Total {
		return 100
	}
	return int(math.Floor(100 * w.Done / w.Total))
}

// Progress weighs a plan against its goal's milestones (ms; none for a plan without a goal). Each step weighs its estimate; a
// step without one weighs the mean of those that have one (one step, when none has). A done step counts as done unless it serves a
// milestone the judge has ruled unmet: the judge's ruling wins over the agent's mark, which is the step's Claimed share. A
// milestone no step names adds an open share of the mean weight, so a plan that leaves out part of the goal does not show the goal
// nearer its end than it is.
func Progress(items []Item, ms []Mark) Weighed {
	var w Weighed
	sum, n := 0.0, 0
	for _, it := range items {
		if it.Effort > 0 {
			sum += float64(it.Effort)
			n++
		}
	}
	mean := 1.0
	if n > 0 {
		mean, w.Hours = sum/float64(n), true
	}
	byID := make(map[string]Mark, len(ms))
	for _, m := range ms {
		byID[m.ID] = m
	}
	named := map[string]bool{}
	for _, it := range items {
		e := float64(it.Effort)
		if e <= 0 {
			e = mean
		}
		w.Total += e
		named[it.Milestone] = true
		if it.Status != Done {
			continue
		}
		if m, ok := byID[it.Milestone]; ok && m.Ruled && !m.Met {
			w.Claimed += e
			continue
		}
		w.Done += e
	}
	for _, m := range ms {
		if !named[m.ID] && !m.Met {
			w.Missing = append(w.Missing, m.ID)
			w.Total += mean
		}
	}
	return w
}

// Summary is a plan's progress in one line: "3 of 14 steps done, about 20% of 41h estimated".
func Summary(items []Item, ms []Mark) string {
	w := Progress(items, ms)
	s := fmt.Sprintf("%d of %d steps done", len(items)-Open(items), len(items))
	if w.Hours {
		s += fmt.Sprintf(", about %d%% of %s estimated", w.Pct(), FormatHours(w.Total))
	}
	return s
}

// Frame is the plan as the hot tail carries it ("" for no plan): one <live plan> frame, which the agent guards like any other.
func Frame(items []Item) string {
	if len(items) == 0 {
		return ""
	}
	return "<live plan>\nYour plan (the plan tool changes it):\n" + Reminder(items) + "</live>"
}

// Store keeps each agent's plan.
type Store struct {
	mu     sync.Mutex
	by     map[string][]Item
	change func(agent string, items []Item) // called on every change, outside the lock
}

// NewStore returns an empty store.
func NewStore() *Store { return &Store{by: map[string][]Item{}} }

// OnChange registers what runs when an agent's plan changes: the session's standing-goal marker, which says the last verdict
// predates the new plan. fn may be nil (no change is announced), and is called outside the store's lock, so it may read the
// store back. Set before the store is handed to the agents.
func (s *Store) OnChange(fn func(agent string, items []Item)) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.change = fn
}

// Set replaces an agent's plan with a normalized list.
func (s *Store) Set(agent string, items []Item) {
	s.mu.Lock()
	s.by[agent] = append([]Item(nil), items...)
	fn := s.change
	s.mu.Unlock()
	if fn != nil {
		fn(agent, items)
	}
}

// Get returns a copy of an agent's plan.
func (s *Store) Get(agent string) []Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Item(nil), s.by[agent]...)
}

// Open is how many steps of the agent's plan are not done.
func (s *Store) Open(agent string) int { return Open(s.Get(agent)) }
