package main

// Starting, restarting and closing the sessions of `sleipnir web`'s tabs, in process: what `sleipnir chat` does by ending its
// process and starting another (restartArgs, runAgain) is done here by closing the tab's session and building the next one from the
// same chat arguments with the same parser.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/trust"
	"github.com/anemos-labs/sleipnir/internal/web/approvals"
	"github.com/anemos-labs/sleipnir/internal/web/translate"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// startSpec says how a generation of a tab starts.
type startSpec struct {
	args     []string // chat arguments
	name     string   // a name the person gave (New session dialog)
	goalText string   // a first goal, set once the session has started
	effort   string   // a reasoning effort, set once the session has started
	note     string   // a row shown once the session has started
	restart  bool     // a restart: the new generation says so
	carry    carryOn  // what the previous generation was doing that the next one takes up again
	first    bool     // the first tab of the server: if it cannot start, it is removed
	// trusted is the footprint of the project's files that the person confirmed with this start (the New session dialog's trust
	// step); nil when there was none.
	trusted *trust.Footprint
}

// callLog keeps the tool call each agent of a tab started last (the sink's ToolStart): a question about an edit shows the change of
// that call, which the permission request itself does not carry.
type callLog struct {
	mu   sync.Mutex
	last map[string]core.Block
}

// wrap returns a sink that records the calls it is told about and passes everything on.
func (c *callLog) wrap(s agent.Sink) agent.Sink { return recordingSink{Sink: s, log: c} }

// input is the input of the call of tool that agent started last, if that is its last call.
func (c *callLog) input(agentID, tool string) (json.RawMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.last[agentID]
	if !ok || b.ToolName != tool {
		return nil, false
	}
	return b.Input, true
}

// recordingSink is a sink that records each tool call before passing it on.
type recordingSink struct {
	agent.Sink
	log *callLog
}

// ToolStart records the call and passes it on.
func (s recordingSink) ToolStart(agentID string, call core.Block) {
	s.log.mu.Lock()
	if s.log.last == nil {
		s.log.last = map[string]core.Block{}
	}
	s.log.last[agentID] = call
	s.log.mu.Unlock()
	s.Sink.ToolStart(agentID, call)
}

// Reset passes a retried request on to a sink that takes it back.
func (s recordingSink) Reset(agentID string) {
	if r, ok := s.Sink.(agent.Resetter); ok {
		r.Reset(agentID)
	}
}

// mergeOptions lays parsed chat flags over a tab's base options: what flags say comes from them, what they cannot say (an injected
// provider, a configuration, a home directory) from the base. A model other than the base's drops an injected provider.
func mergeOptions(base session.Options, f chatFlags, defaultCwd string) session.Options {
	o := f.options()
	out := base
	out.Cwd = o.Cwd
	if out.Cwd == "" {
		out.Cwd = defaultCwd
	}
	if abs, err := filepath.Abs(out.Cwd); err == nil {
		out.Cwd = abs
	}
	if base.Root != "" && out.Cwd != base.Cwd {
		out.Root = ""
	}
	if o.Model != "" && o.Model != base.Model {
		out.Provider, out.ModelInfo = nil, nil
	}
	if o.Model != "" {
		out.Model = o.Model
	}
	out.Mode, out.AgentLimits, out.TrustProject = o.Mode, o.AgentLimits, o.TrustProject || base.TrustProject
	if o.Git != "" {
		out.Git = o.Git
	}
	out.BudgetUSD, out.Resume, out.NoMCP = o.BudgetUSD, o.Resume, o.NoMCP || base.NoMCP
	out.NoMemory = o.NoMemory || base.NoMemory
	out.Sandbox = o.Sandbox
	out.TrainingLogs = o.TrainingLogs || base.TrainingLogs
	out.CompactAtPercent = o.CompactAtPercent
	out.RoleModels, out.Allow, out.Interactive = o.RoleModels, o.Allow, true
	out.ID, out.Dir = "", ""
	out.Sink, out.NewSink, out.Prompter = nil, nil, nil
	return out
}

// agentWorktree is the directory of a child agent's own worktree, as a question about it shows it ("" for an agent that works in its
// parent's directory).
func agentWorktree(s *session.Session, id string) string {
	if s == nil || s.Tree == nil || id == "" || id == session.RootAgent {
		return ""
	}
	for _, st := range s.Tree.Snapshot() {
		if st.ID == id && st.Isolation == "worktree" {
			return tildePath(st.Dir)
		}
	}
	return ""
}

// prompter is the perm.Prompter of the tab: the approvals bridge, which refuses the project's own files and tool servers while the
// session is starting; a tool server refused then is said in a row. Paths in questions are shown relative to root.
func (t *webTab) prompter(root string) perm.Prompter {
	starting := func() bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.starting
	}
	p := t.h.bridge.Prompter(t.id, root, func(agent string) string { return agentWorktree(t.session(), agent) }, starting)
	return func(ctx context.Context, r perm.Request) perm.Decision {
		d := p(ctx, r)
		if r.Tool == perm.ToolMCPServer && !d.Allow && starting() {
			t.sys("⚠", "a tool server of this project was not started: it needs your approval (Settings › Connections); it starts when the session starts again")
		}
		return d
	}
}

// rootOf is the project root of a directory: the nearest directory up with a .git or .sleipnir, else the directory itself.
func rootOf(dir string) string {
	if root, _ := config.FindRoot(dir); root != "" {
		return root
	}
	return dir
}

// startGen starts the tab's current generation (t.gen) from spec, on the calling goroutine: the translator first (its sink and the
// prompter exist before session.New), then the session. A start that fails leaves the tab without a session and says why in a row.
func (t *webTab) startGen(spec startSpec) error {
	started := time.Now()
	t.mu.Lock()
	gen := t.gen
	cwd := t.h.d.Cwd
	tr := newTranslator(translatorConfig{
		Tab: t.id, Gen: gen, StartedAt: started, Publish: t.publishGen, Now: time.Now, Session: t.session,
	})
	t.tr, t.startedAt, t.starting, t.startErr, t.args, t.resumed = tr, started, true, "", append([]string(nil), spec.args...), nil
	t.lastRoster = nil
	sum := t.summaryLocked()
	t.mu.Unlock()
	if gen > 1 {
		t.h.Publish(wire.Frame{Type: "reset", Tab: t.id, Data: wire.ResetFrame{Tab: t.id, Gen: gen}, Critical: true})
	}
	t.h.Publish(wire.Frame{Type: "tab", Data: wire.TabFrame{Op: "update", Tab: sum}, Critical: true})
	if spec.restart {
		tr.Emit(&wire.Say{Who: "sys", Glyph: "↺", Text: clip("started again: sleipnir chat "+commandLine(spec.args), 4000)})
	}
	tr.Emit(&wire.Say{Who: "sys", Glyph: "◇", Text: "starting…"})
	t.publishMeta()

	f, err := parseChatFlags(spec.args)
	var s *session.Session
	if err == nil {
		o := mergeOptions(t.base, f, cwd)
		root := o.Root
		if root == "" {
			root = rootOf(o.Cwd)
		}
		if o.TrustProject {
			// files the person confirmed are trusted while they hold what was confirmed, not whatever they hold when the session
			// loads them
			t.mu.Lock()
			if fp := spec.trusted; fp != nil {
				o.TrustDigest = fp.Digest
			} else if t.trusted != nil && t.trustedDir == cleanDir(o.Cwd) {
				o.TrustDigest = t.trusted.Digest
			}
			t.mu.Unlock()
		}
		o.Sink, o.NewSink, o.Prompter = t.calls.wrap(tr.Sink()), func(id string) agent.Sink { return t.calls.wrap(tr.NewSink(id)) }, t.prompter(root)
		if o.AskTimeout == 0 {
			o.AskTimeout = t.h.askTimeout
		}
		t.mu.Lock()
		if t.agents != nil {
			p := *t.agents
			o.Agents = &p
		}
		t.mu.Unlock()
		o.Wake = t.wakeMain // a child's report that waits while the main agent is idle runs a turn on it (web_peers.go)
		s, err = session.New(t.ctx, o)
	}
	if err == nil {
		s.EnableWriteJournal()       // the Workspace's per-line authorship covers the session from its first write
		s.SetHost(webHarnessHost{t}) // the sleipnir tool runs lines and reloads through the tab
		t.refreshView(s)             // the session takes no request yet
	}
	t.mu.Lock()
	if err == nil && t.closed {
		t.starting = false
		t.cond.Broadcast()
		reason := t.endReason
		t.mu.Unlock()
		s.SetEndReason(reason)
		s.Close()
		return context.Canceled
	}
	if err != nil {
		t.starting, t.startErr = false, err.Error()
		t.cond.Broadcast()
		t.mu.Unlock()
		tr.Emit(hintRow("the session did not start: "+err.Error(), err))
		t.publishMeta()
		t.h.Publish(wire.Frame{Type: "tab", Data: wire.TabFrame{Op: "update", Tab: t.Summary()}, Critical: true})
		return err
	}
	t.s = s
	t.mu.Unlock()
	detach := tr.Attach(s.Log, s.Dir)
	t.mu.Lock()
	t.detach = detach
	t.mu.Unlock()
	t.afterStart(s, spec)
	t.mu.Lock()
	t.cond.Broadcast()
	t.mu.Unlock()
	t.kick()
	return nil
}

// afterStart is what follows a start: the name, the goal the log kept, the resumed session's line, the effort and first goal of
// the New session dialog, and the tab's frames.
func (t *webTab) afterStart(s *session.Session, spec startSpec) {
	t.noteTrust(s, spec.trusted)
	// The name the tab had when the start began: a rename that lands while the start reads its name owns the tab's name from
	// then on, and the start does not write a name it read back over it.
	t.mu.Lock()
	before := t.name
	t.mu.Unlock()
	name := strings.TrimSpace(spec.name)
	if name != "" {
		_ = session.UpdateMeta(s.Dir, func(m *session.Meta) { m.Name = name })
	} else if m, err := session.LoadMeta(s.Dir); err == nil && m.Name != "" && s.Resumed() {
		name = m.Name
	} else {
		// No name was given and the log kept none: the tab's own name (the folder it works in, or the one given when it was made)
		// becomes the session's, kept in the sidecar so that every list that reads the recording — the sidebar's Recent, the
		// Sessions view, the resume dialog, sleipnir sessions — shows what the live tab shows, not the session's id.
		t.mu.Lock()
		name = t.name
		t.mu.Unlock()
		if name != "" && validName(name) == nil {
			_ = session.UpdateMeta(s.Dir, func(m *session.Meta) {
				if m.Name == "" {
					m.Name = name
				}
			})
		}
	}
	t.adoptName(name, before, strings.TrimSpace(spec.name) != "")
	t.notePinned(s)
	t.goals.Load(t.ctx, s) // what a judge asked here found is a notice of the session
	if g := t.goals.State(); g != nil {
		t.emit(goalWire(g))
	}
	if a := s.Main(); s.Resumed() && a != nil {
		t.note("↺", resumedLine(s, a))
		sum := session.Summarize(eventsPath(s.Dir))
		rec := wire.RecordedSession{ID: s.ID, First: clip(sum.First, 300), Model: sum.Model, Provider: sum.Provider, Cost: sum.CostUSD, Cwd: sum.Cwd, Resumable: true,
			List: sum.ListUSD, Plan: sum.Plan}
		if !sum.Started.IsZero() && !sum.Last.IsZero() {
			rec.Dur = sum.Last.Sub(sum.Started).Seconds()
			rec.LastWritten = sum.Last.UnixMilli()
		}
		t.mu.Lock()
		t.resumed = &rec
		t.mu.Unlock()
	}
	if spec.effort != "" && spec.effort != "default" {
		s.SetEffort(spec.effort)
		t.refreshView(s) // still starting: nothing else calls into the session
	}
	recordEffort(s) // the effort the session runs with goes into the sidecar: a resume runs it back
	t.mu.Lock()
	origin := t.origin
	t.origin = originLine{}
	t.mu.Unlock()
	if origin.text != "" {
		t.emit(&wire.Say{Who: "sys", Glyph: "⑂", Text: origin.text, Origin: true, Carried: origin.carried, CarriedList: origin.carriedList, CarriedFrom: origin.from, Continues: origin.continues})
		if s.Log != nil { // the history of a later resume shows the line again
			d := map[string]any{"action": translate.ActionOrigin, "detail": clip(origin.text, 300)}
			if origin.carried > 0 || origin.carriedList > 0 {
				d["carried"], d["carried_list"], d["carried_from"] = origin.carried, origin.carriedList, origin.from
			}
			if origin.continues != "" {
				d["continues"] = origin.continues
			}
			_, _ = s.Log.Emit("", "web.action", d)
		}
	}
	if spec.note != "" {
		t.sys("◇", spec.note)
	}
	// The tab starts taking requests only here: a request that ran between the session being published and the goal being loaded
	// would set a goal that the load then replaced, and a restart would not yet know which files the person trusted.
	t.mu.Lock()
	t.starting = false
	t.cond.Broadcast()
	t.mu.Unlock()
	t.mu.Lock()
	model := t.view.model
	t.mu.Unlock()
	t.note("◇", "ready: "+model+" · "+modeName(s)+" · session "+s.ID)
	t.h.Publish(wire.Frame{Type: "tab", Data: wire.TabFrame{Op: "update", Tab: t.Summary()}, Critical: true})
	t.publishMeta()
	t.publishRoster()
	if g := strings.TrimSpace(spec.goalText); g != "" {
		// shown as the words typed: the person wrote a goal into the New session dialog, not a /goal command
		if _, err := t.goalActionShown(t.ctx, s, wire.GoalRequest{Action: "set", Text: g}, true, firstGoalShown(g)); err != nil {
			t.sys("⚠", "could not start goal: "+err.Error())
		}
	}
	t.carryOn(s, spec.carry)
}

// carryOn takes up again what the previous generation was doing (a restart for a change of models): the goal that was active is
// resumed, a turn that was running is followed by one that tells the agent to go on. Nothing waits for the person to resume it.
func (t *webTab) carryOn(s *session.Session, c carryOn) {
	switch {
	case c.goal:
		if g := t.goals.State(); g == nil || g.Paused == "" {
			return
		}
		before, said := "", "the goal goes on: it was active when the models changed"
		if c.reload {
			text, why := reloadCarry(s, c.why)
			before, said = text, "the goal goes on; "+why
		}
		if err := t.resumeGoal(before); err != nil {
			t.sys("⚠", "could not resume the goal: "+err.Error())
			return
		}
		t.sys("↺", said)
	case c.turn && s.Resumed():
		text, said := carryOnText, "the session goes on: it was working when the models changed"
		if c.reload {
			text, said = reloadCarry(s, c.why)
		}
		if _, _, _, err := t.enqueue(queued{text: "go on after the restart", prompt: text}); err != nil {
			return
		}
		t.sys("↺", said)
	}
}

// carryOn is what a restart for a change of settings (a model, a role's model) takes up again in the next generation: the goal that was
// active, or the turn that was running. Any other restart leaves the goal paused and the session waiting, as a resumed session does.
type carryOn struct {
	goal   bool   // a goal was active: it is resumed
	turn   bool   // a turn or a child agent was running, with no active goal: the agent is told to go on
	reload bool   // the agent asked for the restart (the sleipnir tool's reload): it is told why it is back
	why    string // what the reload applies, in the agent's words
}

// restartCarries are the restart kinds that change only what the agents run on: the work they were doing goes on after them.
var restartCarries = map[string]bool{"model": true, "roles": true, "reload": true}

// carryOnText is the message that sends the agent on after a restart for a change of models, when no goal does.
const carryOnText = "The session was started again to change the models the agents run on, and your conversation carried over. Go on with the work you were doing."

// reloadCarry is the message that sends the agent on after the reload it asked for (why: what it said the reload applies), and the
// line the person reads about it; both name the plugins the person turned on that did not start.
func reloadCarry(s *session.Session, why string) (text, said string) {
	text, said = reloadText, "started again with the changes the agent applied"
	if why != "" {
		text += " What changed: " + why + "."
		said += ": " + why
	}
	if trouble := s.PluginTrouble(); trouble != "" {
		text += " Did not start: " + trouble + ". Fix it, install it again with replace, and reload."
		said += "; did not start: " + trouble
	}
	return text, said
}

// reloadText is the message that sends the agent on after the reload it asked for.
const reloadText = "The session was started again, as you asked (sleipnir reload), so that the plugin and configuration changes apply; your conversation carried over. Check that what you changed is there (sleipnir help, or try it), then go on with the person's request."

// restartTyped is the restart request as the flags a person would type after /restart, and whether the chat starts empty: /new and
// /clear always do; /restart, Run settings Apply and "run it again" carry the conversation unless the request says fresh.
func restartTyped(req wire.RestartRequest) (typed []string, fresh bool, err error) {
	for _, f := range req.Flags {
		if len(f) > 4000 {
			return nil, false, werr(http.StatusBadRequest, "bad_flags", "a flag is too long")
		}
	}
	switch req.Kind {
	case "new", "clear":
		return nil, true, nil
	case "restart":
		return append([]string(nil), req.Flags...), req.Fresh, nil
	case "model":
		if strings.TrimSpace(req.Model) == "" {
			return nil, false, werr(http.StatusBadRequest, "bad_flags", "a model restart names the model")
		}
		return append([]string{"--model", req.Model}, req.Flags...), req.Fresh, nil
	case "roles":
		if len(req.RoleModels) == 0 {
			return nil, false, werr(http.StatusBadRequest, "bad_flags", "a roles restart names a role and its model")
		}
		if m := strings.TrimSpace(req.Model); m != "" {
			typed = append(typed, "--model", m) // the main agent's model with the roles', in the same restart
		}
		roles := make([]string, 0, len(req.RoleModels))
		for r := range req.RoleModels {
			roles = append(roles, r)
		}
		slices.Sort(roles)
		for _, r := range roles {
			if r == "" || req.RoleModels[r] == "" {
				return nil, false, werr(http.StatusBadRequest, "bad_flags", "a role and its model are both needed")
			}
			typed = append(typed, "--role-model", r+"="+req.RoleModels[r])
		}
		return append(typed, req.Flags...), req.Fresh, nil
	}
	return nil, false, werr(http.StatusBadRequest, "bad_flags", "the kind is new, clear, restart, model or roles")
}

// Restart is the restart family (/new, /clear, /restart, a change of model or of a service role's model): it answers at once and the
// tab starts its next generation in the background.
func (t *webTab) Restart(ctx context.Context, req wire.RestartRequest) error {
	typed, fresh, err := restartTyped(req)
	if err != nil {
		return err
	}
	return t.restart(ctx, req.Kind, typed, fresh)
}

// namesFlag reports whether typed names a flag, in any of the spellings the flag package takes (restartArgs reads it so).
func namesFlag(typed []string, name string) bool {
	for _, a := range typed {
		if _, _, ok := flagIs(a, name); ok {
			return true
		}
	}
	return false
}

// withoutFlag is args without the flag name and its value, in any of the spellings namesFlag reads.
func withoutFlag(args []string, name string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		_, inline, ok := flagIs(args[i], name)
		switch {
		case ok && !inline:
			i++ // its value
		case ok:
		default:
			out = append(out, args[i])
		}
	}
	return out
}

// typedFlag returns the value of a flag in a typed argument list ("" when it is not there).
func typedFlag(typed []string, name string) string {
	for i, a := range typed {
		v, inline, ok := flagIs(a, name)
		switch {
		case ok && inline:
			return v
		case ok && i+1 < len(typed):
			return typed[i+1]
		}
	}
	return ""
}

// restart checks and authorizes the arguments the restart would start with (the staged launch flags included), then ends the current
// generation and starts the next in the background.
func (t *webTab) restart(ctx context.Context, kind string, typed []string, fresh bool) error {
	typed = append(t.stagedFlags(), typed...) // what the line says wins over what Run settings staged
	t.mu.Lock()
	s, closed, busy, prev, ref := t.s, t.closed, t.restarting || t.starting, append([]string(nil), t.args...), t.view.ref
	t.mu.Unlock()
	switch {
	case closed:
		return werr(http.StatusNotFound, "not_found", "this session was closed")
	case busy:
		return werr(http.StatusConflict, "busy", "the session is starting: try again when it has started")
	}
	var args []string
	var err error
	switch {
	case s != nil && ref != "" && !namesFlag(typed, "--model"):
		// the model the session runs on now, from the tab's view: restartArgs reads the session's own only when none is typed, and a
		// model switch may be changing it
		args, err = restartArgs(s, append(append([]string(nil), typed...), "--model", ref), fresh)
	case s != nil && namesFlag(typed, "--model"):
		args, err = restartArgs(s, typed, fresh)
	case s != nil:
		t.sessMu.Lock() // no reference to keep (a provider handed in as a value): nothing switches the model while this reads
		args, err = restartArgs(s, typed, fresh)
		t.sessMu.Unlock()
	default:
		args = launchArgs(prev, nil)
		if namesFlag(typed, "--model") {
			args = withoutFlag(args, "--model") // the model typed replaces the one the failed start had, rather than following it
		}
		args = append(args, typed...)
	}
	if err != nil {
		return werr(http.StatusBadRequest, "bad_flags", clip(err.Error(), 400))
	}
	// The session stays in its directory unless the line names another (restartArgs does not carry --cwd).
	var base baseline
	if s != nil {
		base = baselineOfSession(s)
		if typedFlag(typed, "--cwd") == "" {
			args = append(args, "--cwd", s.Cwd())
		}
	} else {
		pf, _ := parseChatFlags(launchArgs(prev, nil))
		base = baselineOfFlags(pf, cleanDir(firstNonEmpty(pf.cwd, t.h.d.Cwd)))
	}
	f, err := parseChatFlags(args)
	if err != nil {
		return werr(http.StatusBadRequest, "bad_flags", clip(err.Error(), 400))
	}
	if ref := typedFlag(typed, "--model"); ref != "" && s != nil {
		if _, err := s.CheckModel(ref); err != nil {
			return werr(http.StatusUnprocessableEntity, "model", clip(err.Error(), 400))
		}
	}
	// Authorized here, on the arguments the next generation starts with: another directory must be a project of the server, and what
	// they raise above this session needs the request's confirmation (web_authorize.go).
	dir := cleanDir(firstNonEmpty(f.cwd, base.cwd))
	unlisted := false
	if dir != cleanDir(base.cwd) {
		var err error
		if dir, unlisted, err = t.h.existingDir(ctx, dir); err != nil { // a project, named as the server names it, or a folder that exists
			return err
		}
	}
	if f.resume != "" && f.resume != "latest" && !session.ValidID(f.resume) {
		return werr(http.StatusBadRequest, "bad_flags", "--resume names a session of the server by its id, or latest")
	}
	if f.resume != "" {
		if err := t.checkResumeTarget(f.resume, dir, s); err != nil {
			return err // refused before anything is closed: the session stays
		}
	}
	p := raised(f, base, dir)
	p.NewDir = unlisted
	confirmed := t.recheckTrust(f, base, dir, &p)
	if err := authorize(ctx, restartScope(t.id, p), p.reasons()); err != nil {
		return err
	}
	var carry carryOn
	if restartCarries[kind] && !fresh && s != nil {
		g := t.goals.State()
		carry.goal = g != nil && g.Paused == ""
		carry.turn = !carry.goal && t.busy()
		if kind == "reload" {
			t.mu.Lock()
			carry.reload, carry.why, carry.turn = true, t.reloadWhy, !carry.goal
			t.reloadWhy = ""
			t.mu.Unlock()
		}
	}
	t.mu.Lock()
	if t.restarting || t.starting || t.closed {
		t.mu.Unlock()
		return werr(http.StatusConflict, "busy", "the session is starting: try again when it has started")
	}
	if confirmed != nil {
		t.trusted, t.trustedDir = confirmed, dir // the files this confirmation covered
	}
	t.restarting = true
	t.gen++
	if fresh {
		t.runKind = "" // a new chat is no research, scan or pentest
	}
	if t.staged.Agents != nil { // the policy staged for the next start is the tab's from now on
		p := treePolicyOf(*t.staged.Agents)
		t.agents = &p
	}
	t.staged = wire.LaunchPatch{}
	t.queue = nil
	t.mu.Unlock()
	webAction(s, "restart", kind+" "+commandLine(args))
	t.h.track(func() { t.doRestart(s, args, carry) })
	return nil
}

// checkResumeTarget refuses a restart that would resume (spec: an id, or latest, which --continue is) a session the tab cannot
// hold, before anything is closed: one that is not recorded (404 no_session), one that cannot be resumed (409 not_resumable), one
// another tab holds (409 hosted, with the tab), one another process uses (409 locked). The tab's own session is an ordinary restart.
func (t *webTab) checkResumeTarget(spec, dir string, s *session.Session) error {
	if s != nil && spec == s.ID {
		return nil // the conversation of the restart itself
	}
	home := ""
	if s != nil {
		home = s.Home()
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if spec != "latest" && !fileExists(eventsPath(filepath.Join(session.SessionsDir(home), spec))) {
		return werr(http.StatusNotFound, "no_session", "there is no such recorded session")
	}
	resolved, err := session.ResolveResume(home, rootOf(dir), spec)
	switch {
	case err != nil && spec == "latest":
		return werr(http.StatusNotFound, "no_session", clip(err.Error(), 400))
	case err != nil:
		return werr(http.StatusConflict, "not_resumable", clip(err.Error(), 400))
	}
	sid := filepath.Base(resolved)
	if s != nil && sid == s.ID {
		return nil
	}
	if other := t.h.holder(sid, t); other != nil {
		return &wire.Error{Status: http.StatusConflict, Code: "hosted", Msg: "that session is open in another tab: switch to it", Detail: map[string]any{"tab": other.Summary()}}
	}
	if session.Locked(resolved) {
		return werr(http.StatusConflict, "locked", "another process is using that session")
	}
	return nil
}

// doRestart ends the current generation and starts the next, which takes up again what carry says.
func (t *webTab) doRestart(old *session.Session, args []string, carry carryOn) {
	t.sys("↺", "restarting: sleipnir chat "+commandLine(args))
	t.mu.Lock()
	if t.cancel != nil {
		t.cancel()
	}
	if t.cancelOp != nil {
		t.cancelOp()
	}
	t.mu.Unlock()
	t.h.bridge.CancelTab(t.id, approvals.ByCanceled)
	t.mu.Lock()
	for t.active || t.excl > 0 {
		t.cond.Wait()
	}
	oldTr, detach := t.tr, t.detach
	t.s, t.detach = nil, nil
	if old != nil {
		t.prevSID = old.ID // still hosted until the next generation holds its session (sessionIDs)
	}
	t.mu.Unlock()
	closeSession(old, session.EndExit)
	if detach != nil {
		detach()
	}
	if oldTr != nil {
		oldTr.Close()
	}
	_ = t.startGen(startSpec{args: args, restart: true, carry: carry})
	t.mu.Lock()
	t.restarting = false
	t.cond.Broadcast()
	t.mu.Unlock()
	t.kick()
	t.publishMeta()
}

// closeSession ends a session as the chat does, with reason as its end reason.
func closeSession(s *session.Session, reason string) {
	if s == nil {
		return
	}
	s.SetEndReason(reason)
	s.Close()
}

// webCloseSession is closeSession for a tab that closes; a test makes it slow.
var webCloseSession = closeSession

// shutdown ends the tab: what runs is cancelled, its questions are refused, its turn goroutine stops, and its session is closed with
// reason as its end reason. A second call, from anywhere, waits until the first has ended.
func (t *webTab) shutdown(by, reason string) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		<-t.closedDone
		return
	}
	t.closed = true
	t.endReason = reason
	cancel, cancelOp := t.cancel, t.cancelOp
	t.mu.Unlock()
	defer close(t.closedDone)
	if cancel != nil {
		cancel()
	}
	if cancelOp != nil {
		cancelOp()
	}
	t.h.bridge.CancelTab(t.id, by)
	t.stop()
	<-t.done
	t.mu.Lock()
	for t.excl > 0 || t.restarting || t.starting {
		t.cond.Wait()
	}
	s, tr, detach := t.s, t.tr, t.detach
	t.s, t.detach = nil, nil
	t.mu.Unlock()
	webCloseSession(s, reason)
	if detach != nil {
		detach()
	}
	if tr != nil {
		tr.Close()
	}
}

// chatArgsOf are the chat arguments of the server's defaults (sleipnir web's own flags): the first tab's, and the base of the
// defaults the New session dialog shows.
func chatArgsOf(d webDefaults, resume string) []string {
	a := []string{"--cwd", d.Cwd}
	if d.Model != "" {
		a = append(a, "--model", d.Model)
	}
	if d.Mode != "" {
		a = append(a, "--mode", d.Mode)
	}
	if d.BudgetUSD > 0 {
		a = append(a, "--budget-usd", strconv.FormatFloat(d.BudgetUSD, 'f', -1, 64))
	}
	if d.CompactAtPercent > 0 {
		a = append(a, "--compact-at", strconv.Itoa(d.CompactAtPercent))
	}
	roles := make([]string, 0, len(d.RoleModels))
	for r := range d.RoleModels {
		roles = append(roles, r)
	}
	slices.Sort(roles)
	for _, r := range roles {
		a = append(a, "--role-model", r+"="+d.RoleModels[r])
	}
	a = append(a, d.Agents.Flags()...)
	for _, r := range d.Allow {
		a = append(a, "--allow", r)
	}
	if d.TrustProject {
		a = append(a, "--trust-project")
	}
	if d.NoMCP {
		a = append(a, "--no-mcp")
	}
	if d.NoMemory {
		a = append(a, "--no-memory")
	}
	if d.TrainingLogs {
		a = append(a, "--training-logs")
	}
	if resume != "" {
		a = append(a, "--resume", resume)
	}
	return a
}

// sessionTime is the session time of a moment in a tab, in seconds (0 before its start).
func (t *webTab) sessionTime(at time.Time) float64 {
	t.mu.Lock()
	start := t.startedAt
	t.mu.Unlock()
	if start.IsZero() || at.Before(start) {
		return 0
	}
	return float64(at.Sub(start).Milliseconds()) / 1000
}

// firstGoalShown is the person's message of a first goal: its text without the --research=DEPTH the dialog puts before it.
func firstGoalShown(g string) string {
	if rest, ok := strings.CutPrefix(g, "--research="); ok {
		if i := strings.IndexAny(rest, " \t\n"); i > 0 {
			return strings.TrimSpace(rest[i:])
		}
	}
	return g
}
