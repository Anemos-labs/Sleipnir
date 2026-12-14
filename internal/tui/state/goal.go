package state

import (
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// Log event types this package folds that internal/events does not name: the standing goal (internal/session/goal.go), the
// checkpoint store's records and the web host's audit trail (written through the session log by sleipnir web).
const (
	TypeGoalState         = "goal.state"
	TypeGoalJudge         = "goal.judge"
	TypeCheckpoint        = "checkpoint"
	TypeCheckpointRestore = "checkpoint.restore"
	TypeWebAction         = "web.action"
)

// CheckpointLog is the number of checkpoints kept, the newest.
const CheckpointLog = 64

// Goal is the standing goal as the log last described it: the latest goal.state and the latest goal.judge after it.
type Goal struct {
	Objective string `json:"objective,omitempty"`
	Turns     int    `json:"turns,omitempty"`
	Max       int    `json:"max,omitempty"`
	Loop      bool   `json:"loop,omitempty"`
	// Paused says why the goal is paused ("" while it is active); Reason is what the judge said last.
	Paused  string `json:"paused,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Repeats int    `json:"repeats,omitempty"`
	Done    bool   `json:"done,omitempty"`
	// Cleared is true when the log recorded no goal after one: it was cleared, or met and dropped.
	Cleared bool      `json:"cleared,omitempty"`
	T       time.Time `json:"t,omitzero"`
	// Verdict is the kind of the judge's latest verdict (done, continue, blocked), VerdictReason its reason and Left what it found
	// still missing (at most 8 items).
	Verdict       string    `json:"verdict,omitempty"`
	VerdictReason string    `json:"verdict_reason,omitempty"`
	Left          []string  `json:"left,omitempty"`
	JudgedAt      time.Time `json:"judged_at,omitzero"`
}

// State is the goal's state word: met, paused, cleared or active.
func (g Goal) State() string {
	switch {
	case g.Cleared:
		return "cleared"
	case g.Done:
		return "met"
	case g.Paused != "":
		return "paused"
	}
	return "active"
}

// Checkpoint is a checkpoint of the project's files as the log recorded it (the "checkpoint" event of the session's checkpoint store).
type Checkpoint struct {
	Seq   uint64 `json:"seq"`
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	// Files counts the files the checkpoint holds; Agents names who wrote them (at most MaxFiles).
	Files  int       `json:"files"`
	Agents []string  `json:"agents,omitempty"`
	Safety bool      `json:"safety,omitempty"`
	T      time.Time `json:"t,omitzero"`
	// Restored counts the times the files were put back as the checkpoint holds them (checkpoint.restore).
	Restored int `json:"restored,omitempty"`
}

// goalState is what the State keeps of the standing goal and the checkpoints.
type goalState struct {
	goal  *Goal
	ckpts ring[Checkpoint]
}

// newGoalState initializes the bounded ring of checkpoints.
func newGoalState() goalState { return goalState{ckpts: newRing[Checkpoint](CheckpointLog)} }

// goalWire is internal/goal.State as goal.state carries it: the struct has no JSON tags, so its keys are the Go field names.
type goalWire struct {
	Objective string
	Turns     int
	Max       int
	Loop      bool
	Paused    string
	Reason    string
	Repeats   int
	Done      bool
}

// onGoalState is goal.state (internal/session/goal.go SaveGoal): the standing goal after a change; a null goal says it was cleared or met
// and dropped.
func (s *State) onGoalState(e events.Event, t time.Time) {
	var p struct {
		Goal *goalWire `json:"goal"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	sv := &s.goals
	if p.Goal == nil {
		if sv.goal != nil {
			g := *sv.goal
			g.Cleared, g.T = true, t
			sv.goal = &g
		}
		return
	}
	g := Goal{Objective: clean(p.Goal.Objective, textLong), Turns: clampInt(p.Goal.Turns), Max: clampInt(p.Goal.Max), Paused: clean(p.Goal.Paused, textLine),
		Reason: clean(p.Goal.Reason, textLong), Repeats: clampInt(p.Goal.Repeats), Done: p.Goal.Done, Loop: p.Goal.Loop, T: t}
	if old := sv.goal; old != nil && !old.Cleared && old.Objective == g.Objective {
		g.Verdict, g.VerdictReason, g.Left, g.JudgedAt = old.Verdict, old.VerdictReason, old.Left, old.JudgedAt
	}
	sv.goal = &g
}

// onGoalJudge is goal.judge (internal/session/goal.go JudgeGoal): the judge's verdict on the turn that just ended.
func (s *State) onGoalJudge(e events.Event, t time.Time) {
	var p struct {
		Verdict string   `json:"verdict"`
		Reason  string   `json:"reason"`
		Left    []string `json:"left"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	sv := &s.goals
	g := Goal{}
	if sv.goal != nil {
		g = *sv.goal
	}
	g.Verdict, g.VerdictReason, g.JudgedAt = clip(p.Verdict, textID), clean(p.Reason, textLong), t
	g.Left = nil
	for i, l := range p.Left {
		if i >= 8 {
			break
		}
		g.Left = append(g.Left, clean(l, textLine))
	}
	sv.goal = &g
}

// onCheckpoint is checkpoint (a checkpoint began or its file set changed: the session's checkpoint store, through the log) and
// checkpoint.restore (the files were put back as a checkpoint holds them).
func (s *State) onCheckpoint(e events.Event, t time.Time) {
	var p struct {
		ID     string   `json:"id"`
		Label  string   `json:"label"`
		Files  []string `json:"files"` // logs that listed every file
		Count  int      `json:"count"` // logs that count them
		Agents []string `json:"agents"`
		Safety bool     `json:"safety"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	id := clip(p.ID, textID)
	if id == "" {
		s.bad()
		return
	}
	r := &s.goals.ckpts
	var cur *Checkpoint
	for i := r.len() - 1; i >= 0; i-- {
		if c := r.at(i); c.ID == id {
			cur = c
			break
		}
	}
	if e.Type == "checkpoint.restore" {
		if cur != nil {
			cur.Restored++
		}
		s.line(e.Seq, t, e.Agent, FeedSession, GlyphEpoch, "files restored to checkpoint "+id, "")
		return
	}
	if cur == nil {
		r.push(Checkpoint{ID: id, T: t})
		cur = r.at(r.len() - 1)
	}
	cur.Seq, cur.Label, cur.Files, cur.Safety = e.Seq, clean(p.Label, textLine), min(max(len(p.Files), p.Count, 0), smallCount), p.Safety
	cur.Agents = clipList(p.Agents, MaxFiles, textID)
}

// goalSnapshot copies the goal, nil when the log has none.
func (s *State) goalSnapshot() *Goal {
	if s.goals.goal == nil {
		return nil
	}
	g := *s.goals.goal
	g.Left = copyOf(g.Left)
	return &g
}

// checkpointsSnapshot copies the checkpoints, oldest first.
func (s *State) checkpointsSnapshot() []Checkpoint {
	out := s.goals.ckpts.slice()
	for i := range out {
		out[i].Agents = copyOf(out[i].Agents)
	}
	return out
}
