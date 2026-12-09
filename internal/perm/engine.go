package perm

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Config configures an Engine.
type Config struct {
	// Mode is the session's posture; empty means ModeDefault.
	Mode Mode
	// Root is the workspace: reads inside it are ordinary, and relative paths
	// in rules and commands are relative to it. Home is the user's home for
	// "~" and the credential protections; empty means the current user's.
	Root string
	Home string
	// StateDir is the harness's own directory when it is not ~/.sleipnir (the caller lists that one itself, with the other places that
	// steer a later session): what the person trusted, their settings and skills and the record of every session are in it. A write
	// there asks, in every mode, as a write to ~/.sleipnir does; an unattended session refuses it.
	StateDir string
	// ShippedDirs are directories of code the harness itself ships and keeps under StateDir (the built-in skills). Running a script
	// directly inside one, or reading a file there, is not a write to the state directory and does not ask because of where the
	// file was unpacked; a write there still does.
	ShippedDirs []string
	// RecordDirs are further directories the harness keeps its own record in (a session recorded outside StateDir): a later
	// resume reads what was approved from them, so a write there asks as one to StateDir does.
	RecordDirs []string
	// Tmp is the session's private scratch directory: a workspace root, and what $TMPDIR and ${TMPDIR} stand for in a command
	// (the shell tool sets TMPDIR to it).
	Tmp string
	// ExtraRoots are further directories treated as part of the workspace
	// (per-agent git worktrees, scratch directories).
	ExtraRoots []string
	// TreeParents are directories whose immediate subdirectories are per-agent trees
	// (git worktrees) of the project. They are workspace roots, and every rule that is
	// relative to the workspace (Edit(./.sleipnir/**), Deny(Read(./secrets/**)),
	// Allow(Edit(src/**))) applies inside each of those trees exactly as it does inside
	// Root: an agent that works in its own copy of the project is held to the project's
	// rules, not to none. (Its work reaches the person's checkout by a merge, and a rule
	// that only guarded the checkout would guard nothing.)
	TreeParents []string
	// StateWorkspace is a project folder inside StateDir (sleipnir web's default workspace) when the session works in it: the state
	// directory's write protection does not reach into it, and the project's own rules (Edit(./.sleipnir/**) and the rest) apply
	// there as in any workspace. Everything else of the state directory stays protected.
	StateWorkspace string
	// Ignored, when set, says whether a resolved path inside Root is one the project's version control does not track (ignored or
	// untracked): per-agent trees are made from the commits, so such a file may have no copy in them, and an agent confined to its tree
	// (Engine.Confine) may still read it in Root. It is asked only about a read that confinement would otherwise refuse, and must be
	// safe for concurrent use.
	Ignored func(path string) bool

	// Git is what the session may publish to a code host (GitLocal, the default when empty; GitFork; GitHub), enforced for every
	// agent in every mode.
	Git string
	// PublishCheck, when set, is asked about every command that publishes (git push, git send-email, a gh command that changes
	// something on the host) when Git is GitFork or GitHub, after the git mode allowed it: it returns why the command may not run,
	// or "" to let the rest of the policy judge it. Its refusal holds in every mode, as the git mode's does. The session sets it,
	// because the session knows what is private (the person's words, their home and their ids). It is called outside any engine
	// lock, once for every rule set the request is judged against, and must be safe for concurrent use.
	PublishCheck func(Publish) string

	// Allow, Ask and Deny are rule strings in the form ParseRule accepts.
	Allow, Ask, Deny []string

	// Roles maps Request.Role to a profile that can only tighten the session.
	Roles map[string]RoleProfile
	// runOnly makes the allow rules a read-only posture's (crule.runOnly): set by PlanOnly.
	runOnly bool

	// Prompter is asked when a request needs a human decision. With no
	// Prompter such requests are denied ("approval required").
	Prompter Prompter
	// AskTimeout, when positive, is how long a question may wait for its answer, counted from the moment the Prompter is given it (a
	// question that waited its turn behind another is not charged for that). One that nobody answers is refused, by "no one" as when
	// there is no Prompter, and the refusal says so: an agent held at a question for hours, with the person away, is held for nothing.
	// Zero waits for ever, which is right where the person is at the keys.
	AskTimeout time.Duration
	// Persist is called (outside any engine lock) when a project-scope rule is
	// added, so the caller can write it to the project's settings.
	Persist func(Scope, Rule)
	// Audit hears of every question the engine has to put and every refusal, for the event log: what was asked and why,
	// and what came of it. Plain allows are not reported (there is one per tool call). It is called outside any engine
	// lock and must not block.
	Audit func(Audit)
	// RuleOrigin, when set, names where a rule of Allow, Ask or Deny came from (a configuration file, a flag, a
	// built-in list), for Classify; "" keeps the default, OriginConfig.
	RuleOrigin func(action Action, rule string) string
}

// Audit is one step of a request that was not simply allowed.
type Audit struct {
	// Kind is "ask" when the engine is about to put a question (Decision is empty), and "decide" for its outcome, or for
	// a refusal that needed no question.
	Kind    string
	Request Request
	// Reason is why it was asked, or why it was decided.
	Reason   string
	Decision Decision
	// By says who decided: "user" (the prompter), "no one" (there was nobody to ask: a run, a rollout), "policy" (a
	// deny rule, a built-in protection or the mode) or "canceled" (the request was cancelled while it waited).
	By string
}

// audit forwards a permission decision to the optional audit callback.
func (e *Engine) audit(a Audit) {
	if e.cfg.Audit != nil {
		e.cfg.Audit(a)
	}
}

// RoleProfile overlays a stricter posture for one role. The role is judged
// twice, under the session and under the overlay, and gets the more severe
// outcome; a profile can therefore add denials and questions and choose a
// stricter mode, but never grant what the session would not.
//
// The overlay inherits the session's rules. If Mode is stricter than the
// session's, the session's Allow rules are left out (the role is read-only,
// say, whatever the session has allowed) and only the profile's own Allow rules
// carve exceptions, for example letting a plan-mode reviewer run "go test" -
// still never beyond what the session itself permits.
type RoleProfile struct {
	Mode             Mode
	Allow, Ask, Deny []string
	// Also are further restrictions of the same role from other sources (a role's configuration entry and its definition), each
	// judged on its own beside this one: the most severe answer stands, so no source's denials or mode are lost to another's.
	Also []RoleProfile
}

type profile struct {
	mode             Mode
	allow, ask, deny []*crule
	also             []*profile
}

// Engine decides permission requests. It is safe for concurrent use.
type Engine struct {
	cfg Config
	rs  *resolver
	pr  prompts

	mu                sync.RWMutex
	mode              Mode
	allow, ask, deny  []*crule
	tests, allowEdits []*crule // tests: the build and test commands (TestsAllow): allowed while the mode is accept-edits, as an edit inside the project is; allowEdits: allow + tests, what accept-edits judges by
	roles             map[string]*profile
	persisted         map[Rule]bool // rules already handed to Config.Persist
	granted           []string      // the allow rules added while the session ran (what the person said yes to), in order
	confined          map[string]rootPair

	readOnlyOnce  sync.Once
	readOnly      *Engine      // PlanOnly(ReadOnlyAllow...), built on the first ReadOnly check
	readOnlyHolds atomic.Int32 // HoldReadOnly calls not yet released
}

// Confine binds an agent to one directory of the workspace (a git worktree of its
// own): from now on whatever it reads or writes inside a workspace root (the shared
// checkout, the roots of other agents' trees) must lie inside dir, whatever the mode
// and the rules say. The check is on resolved paths, so a link inside dir that leads
// into another tree is another tree, and it covers shell commands as well as the file
// tools, because it sits where every access of a request is judged. Paths outside all
// workspace roots (the system, the home directory) are not affected: the ordinary
// rules keep deciding those. A path that cannot be resolved statically is left to the
// mode, as everywhere else.
func (e *Engine) Confine(agent, dir string) {
	if agent == "" || dir == "" {
		return
	}
	l := cleanAbs(dir)
	rp := rootPair{lex: l, real: realPath(l)}
	e.mu.Lock()
	if e.confined == nil {
		e.confined = map[string]rootPair{}
	}
	e.confined[agent] = rp
	e.mu.Unlock()
}

// Unconfine lifts Confine (the agent's tree is gone).
func (e *Engine) Unconfine(agent string) {
	e.mu.Lock()
	delete(e.confined, agent)
	e.mu.Unlock()
}

// confinement reads an agent's registered root pair under a read lock; an empty agent ID is never
// confined.
func (e *Engine) confinement(agent string) (rootPair, bool) {
	if agent == "" {
		return rootPair{}, false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	rp, ok := e.confined[agent]
	return rp, ok
}

var _ Requester = (*Engine)(nil)

// modeRank orders modes by permissiveness.
func modeRank(m Mode) int {
	switch m {
	case ModePlan:
		return 0
	case ModeDefault:
		return 1
	case ModeAcceptEdits:
		return 2
	case ModeBypass:
		return 3
	case ModeYolo:
		return 4
	}
	return -1
}

// free says whether a mode lets everything through without a question (bypass and yolo); bypass still asks about the high-risk class, which
// is the one thing the two differ in besides how a rule that asks is treated.
func free(m Mode) bool { return m == ModeBypass || m == ModeYolo }

// validMode reports whether the permission mode has a defined ordering rank.
func validMode(m Mode) bool { return modeRank(m) >= 0 }

// stricter selects the more restrictive ranked permission mode, ignoring an empty or unrecognized
// second mode.
func stricter(a, b Mode) Mode {
	if b == "" || modeRank(b) < 0 {
		return a
	}
	if modeRank(b) < modeRank(a) {
		return b
	}
	return a
}

// compileList parses and compiles permission rules in order, returning the first failure without a
// partial rule list. origin says where each rule came from.
func compileList(action Action, list []string, rs *resolver, origin func(string) string) ([]*crule, error) {
	out := make([]*crule, 0, len(list))
	for _, s := range list {
		r, err := ParseRule(action, s)
		if err != nil {
			return nil, err
		}
		c, err := compileRule(r, rs)
		if err != nil {
			return nil, err
		}
		if origin != nil {
			c.origin = origin(s)
		}
		out = append(out, c)
	}
	return out, nil
}

// markStateWide marks the rules of list that cover exactly what the state directory's own rule covers (the person's
// Edit(~/.sleipnir/**) for the default state directory) as that rule is marked: they do not reach into the agents' trees kept
// below it. A rule about something narrower or wider (Edit(~/**)) is left as it is.
func markStateWide(list []*crule, state *crule) {
	for _, c := range list {
		if c.class == classWrite && !c.blanket && sameGlobs(c.globs, state.globs) {
			c.outsideTrees = true
		}
	}
}

// sameGlobs reports whether two compiled rules match through the same set of patterns.
func sameGlobs(a, b []*pathGlob) bool {
	key := func(gs []*pathGlob) map[string]bool {
		m := map[string]bool{}
		for _, g := range gs {
			m[strings.Join(g.segs, "/")] = true
		}
		return m
	}
	ka, kb := key(a), key(b)
	if len(ka) != len(kb) {
		return false
	}
	for k := range ka {
		if !kb[k] {
			return false
		}
	}
	return true
}

// fixedOrigin names the same origin for every rule of a list.
func fixedOrigin(o string) func(string) string { return func(string) string { return o } }

// NewEngine validates cfg and returns an engine. Every rule and role profile is
// parsed up front, so a typo in a rule fails at start-up rather than silently
// not matching.
func NewEngine(cfg Config) (*Engine, error) {
	mode := cfg.Mode
	if mode == "" {
		mode = ModeDefault
	}
	if !validMode(mode) {
		return nil, fmt.Errorf("perm: unknown mode %q", cfg.Mode)
	}
	if cfg.Git == "" {
		cfg.Git = unsetGitMode
	} else if git, gerr := NormalGitMode(cfg.Git); gerr != nil {
		return nil, fmt.Errorf("perm: %w", gerr)
	} else {
		cfg.Git = git
	}
	home := cfg.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	rs := newResolver(home, cfg.Root, append(append([]string(nil), cfg.ExtraRoots...), cfg.TreeParents...))
	if cfg.Tmp != "" {
		rs.tmp = cleanAbs(cfg.Tmp)
		rs.tmpReal = realPath(rs.tmp)
		rs.projectRoots = len(rs.roots)
		rs.roots = append(rs.roots, rootPair{lex: rs.tmp, real: rs.tmpReal})
	}
	rs.addTreeParents(cfg.TreeParents)
	if cfg.StateWorkspace != "" {
		l := cleanAbs(cfg.StateWorkspace)
		rs.stateWork, rs.stateWorkReal = l, realPath(l)
	}
	for _, d := range cfg.ShippedDirs {
		rs.shipped = append(rs.shipped, realPath(cleanAbs(d)))
	}
	e := &Engine{cfg: cfg, rs: rs, mode: mode, roles: map[string]*profile{}, persisted: map[Rule]bool{}}
	configured := func(action Action) func(string) string {
		return func(rule string) string {
			if cfg.RuleOrigin != nil {
				if o := cfg.RuleOrigin(action, rule); o != "" {
					return o
				}
			}
			return OriginConfig
		}
	}
	var err error
	if e.allow, err = compileList(Allow, cfg.Allow, rs, configured(Allow)); err != nil {
		return nil, err
	}
	if cfg.runOnly {
		runOnly(e.allow)
	}
	if e.tests, err = compileList(Allow, TestsAllow, rs, fixedOrigin(OriginTests)); err != nil {
		return nil, err
	}
	e.allowEdits = withTests(e.allow, e.tests)
	if e.ask, err = compileList(Ask, cfg.Ask, rs, configured(Ask)); err != nil {
		return nil, err
	}
	for i, dir := range append([]string{cfg.StateDir}, cfg.RecordDirs...) {
		if dir == "" {
			continue
		}
		state, err := compileList(Ask, []string{"Edit(" + escapeGlob(cleanAbs(dir)) + "/**)"}, rs, fixedOrigin(OriginBuiltIn))
		if err != nil {
			return nil, err
		}
		if i == 0 {
			// The state directory holds the agents' trees (TreeParents) as well: its protection is about what steers a later
			// session, and an agent's own copy of the project is its workspace, held to the project's rules instead.
			for _, c := range state {
				c.outsideTrees = true
			}
			markStateWide(e.ask, state[0])
		}
		e.ask = append(e.ask, state...)
	}
	if e.deny, err = compileList(Deny, cfg.Deny, rs, configured(Deny)); err != nil {
		return nil, err
	}
	for name, rp := range cfg.Roles {
		p, err := compileProfile(name, rp, rs)
		if err != nil {
			return nil, err
		}
		e.roles[name] = p
	}
	e.pr.init()
	return e, nil
}

// compileProfile compiles the restriction rp of role name and the ones it carries in Also.
func compileProfile(name string, rp RoleProfile, rs *resolver) (*profile, error) {
	if rp.Mode != "" && !validMode(rp.Mode) {
		return nil, fmt.Errorf("perm: role %q: unknown mode %q", name, rp.Mode)
	}
	p := &profile{mode: rp.Mode}
	roleOrigin := fixedOrigin("role " + name)
	var err error
	if p.allow, err = compileList(Allow, rp.Allow, rs, roleOrigin); err != nil {
		return nil, fmt.Errorf("role %q: %w", name, err)
	}
	if rp.Mode == ModePlan {
		runOnly(p.allow)
	}
	if p.ask, err = compileList(Ask, rp.Ask, rs, roleOrigin); err != nil {
		return nil, fmt.Errorf("role %q: %w", name, err)
	}
	if p.deny, err = compileList(Deny, rp.Deny, rs, roleOrigin); err != nil {
		return nil, fmt.Errorf("role %q: %w", name, err)
	}
	for _, a := range rp.Also {
		ap, err := compileProfile(name, a, rs)
		if err != nil {
			return nil, err
		}
		p.also = append(p.also, ap)
	}
	return p, nil
}

// runOnly marks rules as a read-only posture's (crule.runOnly).
func runOnly(rules []*crule) {
	for _, r := range rules {
		r.runOnly = true
	}
}

// Mode returns the session mode.
func (e *Engine) Mode() Mode {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.mode
}

// SetMode changes the session mode. An unknown mode is ignored. A change of mode
// lets the questions refused or left unanswered earlier be asked again.
func (e *Engine) SetMode(m Mode) {
	if !validMode(m) {
		return
	}
	e.mu.Lock()
	changed := e.mode != m
	e.mode = m
	e.mu.Unlock()
	if changed {
		e.pr.forget()
	}
}

// AddRule adds a rule for the rest of the session (ScopeSession) or, for
// ScopeProject, also hands it to Config.Persist (once per distinct rule, outside
// the engine's locks). ScopeOnce adds nothing. A rule that does not compile is
// ignored. A rule added this way lets the questions refused or left unanswered
// earlier be asked again.
func (e *Engine) AddRule(scope Scope, rule Rule) {
	origin := OriginSession
	if scope == ScopeProject {
		origin = OriginProject
	}
	e.addRule(scope, rule, origin)
	if scope != ScopeOnce {
		e.pr.forget()
	}
}

// addRule is AddRule with the origin Classify reports for the rule.
func (e *Engine) addRule(scope Scope, rule Rule, origin string) {
	if scope == ScopeOnce {
		return
	}
	c, err := compileRule(rule, e.rs)
	if err != nil {
		return
	}
	c.origin, c.runtime = origin, true
	e.mu.Lock()
	var list *[]*crule
	switch rule.Action {
	case Allow:
		list = &e.allow
	case Ask:
		list = &e.ask
	case Deny:
		list = &e.deny
	default:
		e.mu.Unlock()
		return
	}
	dup := false
	for _, x := range *list {
		dup = dup || x.Rule == rule
	}
	if !dup {
		// Copy on write: evaluations in flight keep reading the old slice.
		*list = append(append(make([]*crule, 0, len(*list)+1), *list...), c)
		if rule.Action == Allow {
			e.granted = append(e.granted, rule.String())
			e.allowEdits = withTests(e.allow, e.tests)
		}
	}
	// A rule is persisted once, even if it was first added for the session and
	// is promoted to the project later; repeats would only duplicate settings.
	persist := scope == ScopeProject && e.cfg.Persist != nil && !e.persisted[rule]
	if persist {
		e.persisted[rule] = true
	}
	e.mu.Unlock()
	if persist {
		e.cfg.Persist(scope, rule)
	}
}

// snapshot captures the session view and, for a configured role, the role's
// stricter overlays (its profile and the profiles in its Also).
func (e *Engine) snapshot(role string) (sess *view, profs []*view) { return e.snapshotWith(role, nil) }

// snapshotWith is snapshot with extra allow rules added to the session's, as if they had been added for the session (settles).
func (e *Engine) snapshotWith(role string, extra []*crule) (sess *view, profs []*view) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	allow, allowEdits := e.allow, e.allowEdits
	if len(extra) > 0 {
		allow = append(append(make([]*crule, 0, len(allow)+len(extra)), allow...), extra...)
		allowEdits = withTests(allow, e.tests)
	}
	sess = &view{mode: e.mode, deny: e.deny, ask: e.ask, allow: allow}
	if e.mode == ModeAcceptEdits { // accept-edits lets the builds and tests of the project through, as it does the edits: Deny and Ask rules still win
		sess.allow = allowEdits
	}
	top, ok := e.roles[role]
	if !ok || role == "" {
		return sess, nil
	}
	all := []*profile{top}
	for i := 0; i < len(all); i++ {
		all = append(all, all[i].also...)
	}
	for _, p := range all {
		cat := func(a, b []*crule) []*crule {
			return append(append(make([]*crule, 0, len(a)+len(b)), a...), b...)
		}
		prof := &view{
			mode: stricter(e.mode, p.mode), role: role,
			deny: cat(e.deny, p.deny), ask: cat(e.ask, p.ask), allow: cat(allow, p.allow),
			// A read-only role in a session that reads anywhere: its profile keeps it from writing, not from reading a toolchain's
			// source or a module cache the session itself would read without asking.
			readFree: p.mode == ModePlan && free(e.mode),
		}
		if modeRank(prof.mode) < modeRank(e.mode) {
			// A role that takes a stricter posture is judged from scratch under
			// it: the session's allow rules do not carve exceptions out of the
			// role's mode, only the role's own Allow rules do.
			prof.allow = append([]*crule(nil), p.allow...)
		}
		if prof.mode == ModeAcceptEdits {
			prof.allow = withTests(prof.allow, e.tests)
		}
		profs = append(profs, prof)
	}
	return sess, profs
}

// Check implements Requester.
func (e *Engine) Check(ctx context.Context, r Request) Decision {
	if reason, refused := e.refusedReadOnly(ctx, r); refused {
		d := Decision{Reason: "read-only turn: " + reason}
		e.audit(Audit{Kind: "decide", Request: r, Reason: d.Reason, Decision: d, By: "policy"})
		return d
	}
	judge := func() verdict {
		sess, profs := e.snapshot(r.Role)
		v := e.evaluate(sess, r)
		for _, prof := range profs {
			v = withRole(v, e.evaluate(prof, r), r.Role)
		}
		return v
	}
	v := judge()
	switch v.kind {
	case vAllow:
		return Decision{Allow: true, Reason: v.reason}
	case vDeny:
		d := Decision{Reason: v.reason}
		e.audit(Audit{Kind: "decide", Request: r, Reason: v.reason, Decision: d, By: "policy"})
		return d
	}
	if e.Mode() == ModeBypass && !v.reviewed {
		// bypass asks nothing: what would have been a question is refused, with what flagged it, so the agent finds a safer way. The
		// command reviewer's question is the exception: it is put to the person (refused where nobody can answer)
		d := Decision{Reason: bypassRefusal(v.reason)}
		e.audit(Audit{Kind: "decide", Request: r, Reason: d.Reason, Decision: d, By: "policy"})
		return d
	}
	// A question the person refused, or that nobody answered, earlier in the session is answered with that: the person's no wins,
	// and nobody is asked. That holds where only a refusal applies, too.
	if d, ok := e.pr.earlier(settledKey(r, v)); ok {
		e.audit(Audit{Kind: "decide", Request: r, Reason: d.Reason, Decision: d, By: "policy"})
		return d
	}
	if refusalsOnly(ctx) && !v.askRule {
		return Decision{Allow: true, Reason: "not asked (only a refusal applies): " + v.reason}
	}
	e.audit(Audit{Kind: "ask", Request: r, Reason: v.reason})
	defer addAskWait(ctx, time.Now()) // from here the call waits for an answer, in line behind other questions or at its own
	d := e.resolveAsk(ctx, r, v, judge)
	by := "user"
	switch {
	case strings.HasPrefix(d.Reason, settledEarlier), strings.HasPrefix(d.Reason, askedEarlier):
		by = "policy"
	case e.cfg.Prompter == nil, !d.Allow && strings.Contains(d.Reason, askTimedOut):
		by = "no one"
	case !d.Allow && strings.HasPrefix(d.Reason, "approval canceled"):
		by = "canceled"
	case d.by != "":
		by = d.by
	}
	d.by = ""
	if d.Allow {
		if reason, refused := e.refusedReadOnly(ctx, r); refused { // a hold that began while the person was asked
			d, by = Decision{Reason: "read-only turn: " + reason}, "policy"
		}
	}
	e.audit(Audit{Kind: "decide", Request: r, Reason: d.Reason, Decision: d, By: by})
	return d
}

// DeniedWrite returns the deny rule of the session that a write to one of paths (absolute) meets, "" when none does. It asks about
// deny rules alone: the harness writes these files itself, on the session's behalf, so no mode, protection or question is at stake,
// and a rule that names a file refuses the harness as it refuses an agent.
func (e *Engine) DeniedWrite(paths []string) string {
	sess, _ := e.snapshot("")
	ev := &evaluator{e: e, v: sess, rs: e.rs, r: Request{Tool: "write", Writes: true, Paths: paths}, globBudget: 20000}
	u := &unit{tool: true, req: &ev.r, label: "write"}
	cw := &cwdSet{dirs: []string{ev.startDir()}}
	for _, p := range paths {
		u.accesses = append(u.accesses, ev.resolve(pathUse{raw: p, write: true, literal: true}, cw)...)
	}
	if r := ev.restrictMatch(sess.deny, u, u.allAccesses()); r != nil {
		return r.String()
	}
	return ""
}

// Granted are the allow rules added while the session ran (/allow, and "don't ask again"), in the order they were given: what a session that
// starts again in its place has to be told, or the person is asked what they have already answered.
func (e *Engine) Granted() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return append([]string(nil), e.granted...)
}

// Rules returns the active rules of one action as text, sorted; it is for
// diagnostics and tests.
func (e *Engine) Rules(a Action) []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var src []*crule
	switch a {
	case Allow:
		src = e.allow
	case Ask:
		src = e.ask
	case Deny:
		src = e.deny
	}
	out := make([]string, len(src))
	for i, c := range src {
		out[i] = c.Rule.String()
	}
	sort.Strings(out)
	return out
}

// AskRulesFor is Rules(Ask) with the ask rules of the role's profiles, those of every source the role is restricted by: what a
// request of that role is asked about.
func (e *Engine) AskRulesFor(role string) []string {
	out := e.Rules(Ask)
	e.mu.RLock()
	defer e.mu.RUnlock()
	top, ok := e.roles[role]
	if !ok || role == "" {
		return out
	}
	all := []*profile{top}
	for i := 0; i < len(all); i++ {
		all = append(all, all[i].also...)
	}
	for _, p := range all {
		for _, c := range p.ask {
			out = append(out, c.Rule.String())
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// Added returns the rules of one action added while the session ran (AddRule), as text in the order they were added: what a
// resumed session must get back, the restrictions with the grants.
func (e *Engine) Added(a Action) []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var src []*crule
	switch a {
	case Ask:
		src = e.ask
	case Deny:
		src = e.deny
	default:
		return append([]string(nil), e.granted...)
	}
	var out []string
	for _, c := range src {
		if c.runtime {
			out = append(out, c.Rule.String())
		}
	}
	return out
}

// withTests is the allow list and the build and test rules in one new slice.
func withTests(allow, tests []*crule) []*crule {
	return append(append(make([]*crule, 0, len(allow)+len(tests)), allow...), tests...)
}

// readOnlyKey marks a context made by ReadOnly.
type readOnlyKey struct{}

// ReadOnly is a context under which Engine.Check allows a request only when plan mode with nothing but ReadOnlyAllow, less the web
// (readOnlyTurnAllow), allows it too
// (PlanOnly): whatever the session's mode and the rules the person added (Edit(src/**), Bash(make:*)), what may change the workspace
// is refused, and the session's own judgment still applies on top. It holds one turn to reading, such as the assessment of an
// outside review when auto-fix is off, without touching the session's mode, which the person may change while the turn runs.
func ReadOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, readOnlyKey{}, true)
}

// HoldReadOnly holds every check of the engine to what ReadOnly allows until release is called, whatever context it comes with: the
// work a read-only turn hands on (child agents run under their own contexts) is held as well. Holds nest; the mode is untouched.
func (e *Engine) HoldReadOnly() (release func()) {
	e.readOnlyHolds.Add(1)
	var once sync.Once
	return func() { once.Do(func() { e.readOnlyHolds.Add(-1) }) }
}

// refusedReadOnly reports whether ctx was made by ReadOnly, or a HoldReadOnly is in force, and plan mode with ReadOnlyAllow alone
// refuses r, and why.
func (e *Engine) refusedReadOnly(ctx context.Context, r Request) (string, bool) {
	if on, _ := ctx.Value(readOnlyKey{}).(bool); !on && e.readOnlyHolds.Load() == 0 {
		return "", false
	}
	e.readOnlyOnce.Do(func() { e.readOnly = e.PlanOnly(readOnlyTurnAllow()...) })
	if e.readOnly == nil {
		return "the permission rules could not be built again", true
	}
	d := e.readOnly.Check(context.WithValue(ctx, readOnlyKey{}, false), r)
	return d.Reason, !d.Allow
}

// readOnlyTurnAllow is ReadOnlyAllow without the web: a read-only turn is steered by text someone else wrote (an outside
// review), and a fetch or a search would be a way out for what it read. A reviewer role keeps the web; this turn does not.
func readOnlyTurnAllow() []string {
	out := make([]string, 0, len(ReadOnlyAllow))
	for _, r := range ReadOnlyAllow {
		if r != "WebFetch" && r != "WebSearch" {
			out = append(out, r)
		}
	}
	return out
}

// refusalsOnlyKey marks a context made by RefusalsOnly.
type refusalsOnlyKey struct{}

// RefusalsOnly is a context under which Engine.Check never asks: a request it would put
// to a person (or refuse only because nobody can be asked) is let through, and only a
// refusal stands (a deny rule, a protection, the mode), and so does a question an ask rule
// of the user's puts, which is asked as usual. It is for a step that follows
// from a request already approved, such as a redirect that stays on the site the fetch
// was allowed to reach, which must still honour a rule that refuses where it leads.
func RefusalsOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, refusalsOnlyKey{}, true)
}

// refusalsOnly reports whether ctx was made by RefusalsOnly.
func refusalsOnly(ctx context.Context) bool {
	on, _ := ctx.Value(refusalsOnlyKey{}).(bool)
	return on
}
