package state

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/events"
)

// ToolTarget preserves the difference between an absent id and an explicit empty or invalid one.
type ToolTarget struct {
	RawID json.RawMessage `json:"id"`
	JobID json.RawMessage `json:"job_id"`
}

// IDFor mirrors the job tools' alias precedence without changing other tools' targets.
func (t ToolTarget) IDFor(name string) string {
	raw := t.RawID
	if raw == nil && (name == "bash_output" || name == "bash_kill") {
		raw = t.JobID
	}
	var id string
	if raw != nil {
		_ = json.Unmarshal(raw, &id)
	}
	return id
}

// toolInput is the part of a tool call's input the state reads: the field each tool names its target by.
type toolInput struct {
	Description string `json:"description"`
	Background  bool   `json:"run_in_background"`
	Command     string `json:"command"`
	Path        string `json:"path"`
	FilePath    string `json:"file_path"`
	Pattern     string `json:"pattern"`
	URL         string `json:"url"`
	Query       string `json:"query"`
	Action      string `json:"action"`
	ToolTarget
	Title  string `json:"title"`
	Text   string `json:"text"`
	Name   string `json:"name"`
	Work   string `json:"work"`
	Prompt string `json:"prompt"`
	IDs    []any  `json:"ids"`
	Patch  string `json:"patch"`
}

// JobLabels tracks recent background calls across agents. Each session's event feed and
// chat sink keep their own index because the two streams can arrive in either order.
type JobLabels struct {
	recent ring[jobLabel]
}

type jobLabel struct{ id, label string }

// Remember associates a job id with its short description, or its command if omitted.
func (j *JobLabels) Remember(id, description, command string) {
	if id == "" || len(id) > textID {
		return
	}
	if j.recent.cap == 0 {
		j.recent = newRing[jobLabel](FeedCap)
	}
	j.recent.push(jobLabel{id, firstOf(clean(description, textShort), clean(command, textShort))})
}

// Lookup returns the most recent label for id, or empty if the start wasn't observed.
func (j *JobLabels) Lookup(id string) string {
	for i := j.recent.len() - 1; i >= 0; i-- {
		if entry := j.recent.at(i); entry.id == id {
			return entry.label
		}
	}
	return ""
}

// toolSummary says what a call was asked to do, in a short line: the command of bash, the path of the file tools, the pattern
// of grep, the URL of a fetch, what the agent tool was asked. It is text the model chose, made one line and cut.
func toolSummary(name string, in *toolInput) string {
	path := firstOf(in.Path, in.FilePath)
	var v string
	switch name {
	case "bash_output", "bash_kill":
		v = in.IDFor(name)
	case "bash":
		v = in.Command
		if in.Background {
			v = firstOf(clean(in.Description, textShort), v)
		}
	case "read", "write", "edit", "ls", "glob":
		v = firstOf(path, in.Pattern)
	case "grep":
		v = in.Pattern
		if path != "" {
			v += " " + path
		}
	case "apply_patch":
		v = in.Patch
	case "web_fetch":
		v = in.URL
	case "web_search":
		v = in.Query
	case "agent":
		v = agentSummary(in)
	default:
		v = firstOf(in.Command, path, in.Pattern, in.URL, in.Query, in.Action, in.Title, in.Text)
	}
	return clean(v, textShort)
}

// agentSummary is the line of a call of the agent tool: the action and what it is about ("spawn code auth-tests: write the
// tests", "wait auth-tests-1, docs-2", "send auth-tests-1: also cover the errors").
func agentSummary(in *toolInput) string {
	v := firstOf(in.Action, "agent")
	switch in.Action {
	case "spawn":
		if in.Work != "" {
			v += " " + in.Work
		}
		if in.Name != "" {
			v += " " + in.Name
		}
	case "wait", "status":
		var ids []string
		for _, x := range in.IDs {
			if id, ok := x.(string); ok && id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			v += " " + strings.Join(ids, ", ")
		}
	default:
		if id := in.IDFor("agent"); id != "" {
			v += " " + id
		}
	}
	if in.Prompt != "" {
		v += ": " + in.Prompt
	}
	return v
}

// toolStatus maps file mutations to editing and the agent tool's wait to waiting (for child agents), using generic tool activity
// otherwise.
func toolStatus(name, action string) Status {
	switch name {
	case "edit", "write", "apply_patch":
		return StatusEditing
	case "agent":
		if action == "wait" {
			return StatusWaiting
		}
	}
	return StatusTool
}

// onToolCall is tool.call: id, name (as the model wrote it), input, and as when the harness ran another tool than the name says
// (a model that leaks pieces of its chat format into the name, "read<|channel|>commentary", or qualifies it, "functions.read":
// internal/agent exec.go repairToolName). What the agent is shown doing is the tool that ran.
func (s *State) onToolCall(e events.Event, t time.Time) {
	var p struct {
		ID    string    `json:"id"`
		Name  string    `json:"name"`
		As    string    `json:"as"`
		Input toolInput `json:"input"`
	}
	if !s.decode(e.Data, maxToolPayload, &p) {
		return
	}
	name := clip(firstOf(p.As, p.Name), textID)
	if name == "" {
		s.bad()
		return
	}
	s.totals.ToolCalls++
	a := s.agent(e.Agent, t)
	if a == nil {
		return
	}
	a.ToolCalls++
	id := clip(p.ID, textID)
	if id != "" {
		a.removeTool(id) // the same call again: the later one stands
	}
	if len(a.tools) >= MaxOpenTools {
		a.tools = append(a.tools[:0], a.tools[1:]...)
	}
	a.failed = failure{}
	summary := toolSummary(name, &p.Input)
	if name == "bash_output" || name == "bash_kill" {
		job := p.Input.IDFor(name)
		summary = firstOf(s.jobs.Lookup(job), clean(job, textID))
	}
	a.tools = append(a.tools, openTool{id: id, name: name, summary: summary, t: t, seq: e.Seq, status: toolStatus(name, p.Input.Action)})
	a.Line = clean(name+" "+summary, textShort)
	if a.run == runIdle || a.run == runDone || a.run == runError {
		a.run = runThinking // it is working: whatever said it had stopped is out of date
	}
	a.active(t)
	a.refresh()
}

func (s *State) onToolResult(e events.Event, t time.Time) {
	var p struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Error bool   `json:"error"`
		Ms    int64  `json:"ms"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	if p.Error {
		s.totals.ToolErrors++
	}
	name, summary := clip(p.Name, textID), ""
	a := s.agent(e.Agent, t)
	if a != nil {
		if c, ok := a.removeTool(clip(p.ID, textID)); ok {
			name, summary = firstOf(c.name, name), c.summary // the tool that ran, not the name as the model wrote it
			if !c.t.IsZero() && p.Ms <= 0 {
				p.Ms = t.Sub(c.t).Milliseconds()
			}
		}
		if p.Error {
			a.ToolErrors++
		} else if a.Stuck.Active {
			a.Stuck.Active = false // a call succeeded: it got out of the loop
		}
		a.active(t)
		a.refresh()
	}
	glyph, kind := GlyphOK, FeedTool
	if p.Error {
		glyph, kind = GlyphFail, FeedToolErr
	}
	text := firstOf(name, "tool")
	if summary != "" {
		text += " " + summary
	}
	s.line(e.Seq, t, e.Agent, kind, glyph, text, fmtDur(p.Ms))
}

func (s *State) onToolJob(e events.Event, t time.Time) {
	var p struct {
		ID          string   `json:"id"`
		Agent       string   `json:"agent"`
		Command     string   `json:"command"`
		Description string   `json:"description"`
		Status      string   `json:"status"`
		Exit        *int     `json:"exit"`
		DurationMS  int64    `json:"duration_ms"`
		URLs        []string `json:"urls"`
	}
	if !s.decode(e.Data, maxPayload, &p) {
		return
	}
	if p.Status == "started" {
		s.jobs.Remember(p.ID, p.Description, p.Command)
		return
	}
	label := firstOf(clean(p.Description, textShort), clean(p.Command, textShort), s.jobs.Lookup(p.ID), clip(p.ID, textID))
	if p.Status == "serving" { // the newest address is the last: the earlier ones were told before
		if len(p.URLs) > 0 {
			s.line(e.Seq, t, firstOf(p.Agent, e.Agent), FeedJob, GlyphOK, "Bash · "+label+" serves "+clean(p.URLs[len(p.URLs)-1], textShort), "")
		}
		return
	}
	glyph, what := GlyphOK, "finished"
	if p.Status == "killed" {
		glyph, what = GlyphFail, "was killed"
	} else if p.Exit != nil && *p.Exit != 0 {
		glyph, what = GlyphFail, "exited "+strconv.Itoa(*p.Exit)
	}
	s.line(e.Seq, t, firstOf(p.Agent, e.Agent), FeedJob, glyph, "Bash · "+label+" · "+what, fmtDur(p.DurationMS))
}
