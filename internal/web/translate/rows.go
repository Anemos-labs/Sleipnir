package translate

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/inspect"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The rows of this file are the system lines, notices, compactions, goal states and checkpoints of a session.

// sysRow sends a system line of a channel (the main agent's when ch is empty) about agent ag.
func (t *Translator) sysRow(ch, glyph, txt, ag string, ts float64, at int64) {
	t.put(sysOf(ch, glyph, txt, ag), ts, at, nil)
}

// sysOf is a system line of a channel (the main agent's when ch is empty) about agent ag.
func sysOf(ch, glyph, txt, ag string) *wire.Sys {
	if ch == "" {
		ch = mainID
	}
	return &wire.Sys{Ch: ch, Glyph: glyph, Text: line(txt, capReason), Ag: ag}
}

// noticeRow sends a notice's system line within the rate limit of notices; past it the line is kept for the row that counts the
// held-back ones.
func (t *Translator) noticeRow(r *wire.Sys, ts float64, at int64) {
	if t.pass(ts) {
		t.put(r, ts, at, nil)
		return
	}
	if g := &t.d.gate; len(g.held) < heldMax {
		g.held = append(g.held, wire.SysLine{Glyph: r.Glyph, Text: r.Text, Ag: r.Ag})
	}
}

// noticeGate is the rate limit of the notice rows: at most gateMax per gateWindow seconds; the rest are counted into one row, which
// carries the first heldMax of them.
type noticeGate struct {
	start   float64
	n       int
	skipped int
	held    []wire.SysLine
}

// The notice rate limit: at most gateMax gated rows in each window of gateWindow seconds; the row that counts the rest lists at most
// heldMax of them.
const (
	gateMax    = 20
	gateWindow = 10.0
	heldMax    = 100
)

// pass reports whether one more gated row may be sent now.
func (t *Translator) pass(ts float64) bool {
	if t.d.history {
		return true
	}
	g := &t.d.gate
	if ts-g.start >= gateWindow {
		t.gateSummary(ts)
		g.start, g.n = ts, 0
	}
	if g.n < gateMax {
		g.n++
		return true
	}
	g.skipped++
	return false
}

// gateSummary sends the row that counts the rows the gate held back.
func (t *Translator) gateSummary(ts float64) {
	g := &t.d.gate
	if g.skipped == 0 {
		return
	}
	n, held := g.skipped, g.held
	g.skipped, g.held = 0, nil
	word := "notices"
	if n == 1 {
		word = "notice"
	}
	if rest := n - len(held); rest > 0 {
		held = append(held, wire.SysLine{Glyph: "◇", Text: fmt.Sprintf("%d more: the session's log keeps them", rest)})
	}
	t.put(&wire.Sys{Ch: mainID, Glyph: "◇", Text: fmt.Sprintf("%d more %s", n, word), More: held}, ts, 0, nil)
}

// noticeDedupe pairs the notices the session gives both to the sink and to the log, so that each is one row.
type noticeDedupe struct {
	n map[string]*dedupeEntry
}

// dedupeEntry counts the notices of one text seen from one side and not yet from the other.
type dedupeEntry struct {
	sink, log int
	at        float64
}

// dedupeKeep is how long a notice waits for its twin from the other side (session.New can take this long with MCP servers).
const dedupeKeep = 60.0

// twin reports whether the notice was already shown from the other side (and consumes that), else records it.
func (t *Translator) twin(uid, msg string, fromSink bool, ts float64) bool {
	if t.d.logOnly {
		return false
	}
	d := &t.d.dedupe
	k := uid + "|" + msg
	e := d.n[k]
	if e == nil {
		if len(d.n) >= 512 {
			d.n = map[string]*dedupeEntry{}
		}
		e = &dedupeEntry{}
		d.n[k] = e
	}
	e.at = ts
	if fromSink {
		if e.log > 0 {
			e.log--
			return true
		}
		e.sink++
		return false
	}
	if e.sink > 0 {
		e.sink--
		return true
	}
	e.log++
	return false
}

// expireTwins forgets the notices that waited too long for a twin.
func (t *Translator) expireTwins(ts float64) {
	for k, e := range t.d.dedupe.n {
		if ts-e.at >= dedupeKeep {
			delete(t.d.dedupe.n, k)
		}
	}
}

// notice is a notice of the sink.
func (t *Translator) notice(uid, level, msg string, ts float64, fromSink bool) {
	t.noticeAt(uid, level, msg, ts, 0, fromSink)
}

// noticeAt sends a notice as a sys row of the agent's channel (the main agent's for the session's own), once whichever side it came
// from, within the rate limit (past it, the row that counts the held-back notices lists it).
func (t *Translator) noticeAt(uid, level, msg string, ts float64, at int64, fromSink bool) {
	if msg == "" {
		return
	}
	if level == "info" && strings.HasPrefix(msg, agent.CacheMissNoticePrefix) {
		return // the endpoint's own miss: the log's cache.anomaly is its break, with the same numbers and whether it is said (wire.Break.Quiet)
	}
	if t.twin(uid, msg, fromSink, ts) {
		return
	}
	glyph := "◇"
	if level == "warn" || level == "error" {
		glyph = "⚠"
	}
	ag := ""
	if uid != mainID {
		ag = uid
	}
	t.noticeRow(sysOf(uid, glyph, msg, ag), ts, at)
}

// compact is compact.commit: an agent's thread folded, in tokens before and after.
func (t *Translator) compact(e events.Event, ts float64, at int64) {
	var p struct {
		RemovedTokens  int    `json:"removed_tokens"`
		RetainedTokens int    `json:"retained_tokens"`
		SnapTokens     int    `json:"snap_tokens"`
		SpineAdded     int    `json:"spine_added"`
		Summary        string `json:"summary"`
		Step           string `json:"step"`
	}
	if json.Unmarshal(e.Data, &p) != nil || nonAgent(e.Agent) {
		return
	}
	from := max(p.SnapTokens, 0)
	if from == 0 {
		from = max(p.RemovedTokens, 0) + max(p.RetainedTokens, 0)
	}
	to := max(p.SpineAdded, 0) + max(p.RetainedTokens, 0)
	pct := 0
	if from > 0 {
		pct = int(roundHalfAway(float64(to-from) / float64(from) * 100))
	}
	moment, mode, fallback, hitWorth := t.compactFacts(e)
	x := &CompactX{Compact: wire.Compact{ID: uiID(e.Agent), From: from, To: to, Pct: pct, Summary: line(p.Summary, 900), Step: line(p.Step, 300)}, Moment: moment, Mode: mode, Fallback: fallback}
	if moment == "cold" && !hitWorth {
		f := false
		x.HitWorth = &f
	}
	t.put(x, ts, at, nil)
}

// compactFacts are what the State knows of the compaction the log event commits, as it worked them out for the terminal: whether the
// cache was warm or cold when the planner decided on it ("warm", "cold"; "" for a compaction that had no plan, whose moment nobody
// chose), how the thread was folded ("fork", "mask", "emergency"; "" when the State has no such commit), whether the harness's
// own patch replaced the compactor's, and whether the previous request's cache hit was big enough to make a free rewrite worth a
// note (false when it was below 5%; true when the plan predates that evidence).
func (t *Translator) compactFacts(e events.Event) (moment, mode string, fallback, hitWorth bool) {
	c, ok := t.st.LastCompaction(e.Agent)
	if !ok || (e.Seq != 0 && c.Seq != e.Seq) {
		return "", "", false, true
	}
	hitWorth = c.HitWorth == nil || *c.HitWorth
	fallback = c.Fallback && c.Mode == "fork" // the safety net and a mask fold without a compactor: no patch of its failed
	switch c.Moment {
	case "warm", "cold":
		moment = c.Moment
	}
	switch c.Mode {
	case "fork", "mask", "emergency":
		mode = c.Mode
	}
	return moment, mode, fallback, hitWorth
}

// roundHalfAway rounds to the nearest integer, halves away from zero.
func roundHalfAway(f float64) float64 {
	if f < 0 {
		return -float64(int64(-f + 0.5))
	}
	return float64(int64(f + 0.5))
}

// anomalyWhy is the one-line explanation of a cache anomaly's kind.
func anomalyWhy(kind string) string { return inspect.AnomalyTitle(kind) }

// goalKey is the identity of a goal event, for sending each state once whichever of the host and the log says it.
func goalKey(g *wire.Goal) string {
	k := g.S + "\x00" + g.Objective + "\x00" + strconv.FormatBool(g.Loop) + "\x00" + strconv.Itoa(g.Turns) + "\x00" + strconv.Itoa(g.Max) + "\x00" + g.Paused + "\x00" + g.Reason + "\x00" + g.Spec + "\x00" + g.Rubric
	for _, m := range g.Milestones {
		k += "\x00" + m.ID + "\x01" + m.Text + "\x01" + strconv.FormatBool(m.Met) + "\x01" + m.Evidence
	}
	return k
}

// verdictKey is the identity of a verdict event.
func verdictKey(v *wire.Verdict) string {
	return v.Kind + "\x00" + v.Text + "\x00" + strings.Join(v.Left, "\x00")
}

// goalState translates goal.state into a goal event: the standing goal after a change (active, paused, met or cleared).
func (t *Translator) goalState(e events.Event, ts float64, at int64) {
	var p struct {
		Goal *struct {
			Objective string
			Loop      bool
			Turns     int
			Max       int
			Paused    string
			Reason    string
			Done      bool
			Spec      string
			Rubric    string
			// Milestones are goal.Milestone, keyed by its Go field names like the rest.
			Milestones []struct {
				ID, Text, Evidence string
				Met                bool
			}
		} `json:"goal"`
	}
	if json.Unmarshal(e.Data, &p) != nil {
		return
	}
	var g *wire.Goal
	if p.Goal == nil {
		gs := t.st.Goal()
		if gs == nil {
			return
		}
		g = &wire.Goal{S: "cleared", Objective: line(gs.Objective, capReason)}
	} else {
		s := "active"
		switch {
		case p.Goal.Done:
			s = "met"
		case p.Goal.Paused != "":
			s = "paused"
		}
		g = &wire.Goal{S: s, Objective: line(p.Goal.Objective, capReason), Loop: p.Goal.Loop, Turns: max(p.Goal.Turns, 0), Max: max(p.Goal.Max, 0),
			Paused: line(p.Goal.Paused, capReason), Reason: line(p.Goal.Reason, capReason), Spec: line(p.Goal.Spec, capReason), Rubric: line(p.Goal.Rubric, capReason)}
		for i, m := range p.Goal.Milestones {
			if i >= capMilestones {
				break
			}
			g.Milestones = append(g.Milestones, wire.GoalMilestone{ID: line(m.ID, 8), Text: line(m.Text, capMilestone), Met: m.Met, Evidence: line(m.Evidence, capReason)})
		}
	}
	if k := goalKey(g); k != t.d.goalKey {
		t.d.goalKey = k
		t.put(g, ts, at, nil)
	}
}

// goalJudge translates goal.judge into a verdict event: the judge's verdict on a turn.
func (t *Translator) goalJudge(e events.Event, ts float64, at int64) {
	var p struct {
		Verdict string   `json:"verdict"`
		Reason  string   `json:"reason"`
		Left    []string `json:"left"`
	}
	if json.Unmarshal(e.Data, &p) != nil {
		return
	}
	v := verdictOf(p.Verdict, p.Reason, p.Left)
	if k := verdictKey(v); k != t.d.verdKey {
		t.d.verdKey = k
		t.put(v, ts, at, nil)
	}
}

// verdictOf is the verdict event of a judge's verdict: "not yet: ", "met: " or "blocked: " and the reason, its kind and what is left.
func verdictOf(kind, reason string, left []string) *wire.Verdict {
	head := "not yet: "
	switch kind {
	case "done":
		head = "met: "
	case "blocked":
		head = "blocked: "
	default:
		kind = "continue"
	}
	v := &wire.Verdict{Text: line(head+reason, capReason), Kind: kind}
	for i, l := range left {
		if i >= 8 {
			break
		}
		v.Left = append(v.Left, line(l, capNote))
	}
	return v
}

// ckptOut is a checkpoint as last sent, and an update held back by the debounce.
type ckptOut struct {
	lastT float64
	pend  *wire.Ckpt
	at    int64
}

// ckptGap is the debounce of a checkpoint's updates, in seconds.
const ckptGap = 1.0

// cidOf is the id of a checkpoint as the page shows it: c and the store's number, at least two digits (cp_0007 is c07).
func cidOf(id string) string {
	num, ok := strings.CutPrefix(id, "cp_")
	if !ok {
		return line(id, capID)
	}
	n, err := strconv.Atoi(num)
	if err != nil || n < 0 {
		return line(id, capID)
	}
	return fmt.Sprintf("c%02d", n)
}

// checkpoint is the checkpoint event: a checkpoint began (no file yet) or its file set changed. The first event of a checkpoint is
// sent at once; its updates at most once a second.
func (t *Translator) checkpoint(e events.Event, ts float64, at int64) {
	var p struct {
		ID      string   `json:"id"`
		Label   string   `json:"label"`
		Files   []string `json:"files"` // logs that listed every file
		Count   int      `json:"count"` // logs that count them
		Agents  []string `json:"agents"`
		Time    string   `json:"time"`
		Safety  bool     `json:"safety"`
		Added   int      `json:"added"`
		Removed int      `json:"removed"`
	}
	if json.Unmarshal(e.Data, &p) != nil || p.ID == "" {
		return
	}
	tm := e.TS
	if v, err := time.Parse(time.RFC3339Nano, p.Time); err == nil {
		tm = v
	}
	cid := cidOf(p.ID)
	n := max(len(p.Files), p.Count, 0)
	ev := &wire.Ckpt{CID: cid, TS: tm.Local().Format("15:04:05"), Files: n, Note: line(p.Label, capNote), Skipped: n == 0,
		Safety: p.Safety, Add: max(p.Added, 0), Del: max(p.Removed, 0)}
	for _, a := range p.Agents {
		if len(ev.Agents) < 16 {
			ev.Agents = append(ev.Agents, uiID(line(a, capID)))
		}
	}
	atMs := tm.UnixMilli()
	c := t.d.ckpts[cid]
	switch {
	case c == nil:
		if len(t.d.ckpts) >= 1024 {
			t.d.ckpts = map[string]*ckptOut{}
		}
		t.d.ckpts[cid] = &ckptOut{lastT: ts}
		t.put(ev, ts, atMs, nil)
	case ts-c.lastT >= ckptGap && !t.d.history:
		c.lastT, c.pend = ts, nil
		t.put(ev, ts, atMs, nil)
	default:
		c.pend, c.at = ev, atMs
	}
	_ = at
}

// flushCkpts sends the held-back checkpoint updates whose debounce passed (all of them, with all).
func (t *Translator) flushCkpts(ts float64, all bool) {
	for _, cid := range sortedKeys(t.d.ckpts) {
		c := t.d.ckpts[cid]
		if c.pend != nil && (all || ts-c.lastT >= ckptGap) {
			ev := c.pend
			c.pend, c.lastT = nil, ts
			t.put(ev, ts, c.at, nil)
		}
	}
}
