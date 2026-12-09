package perm

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/shellparse"
	"github.com/anemos-labs/sleipnir/internal/weburl"
)

// vkind orders outcomes by severity: when several things are judged together
// the most severe wins.
type vkind int

const (
	vAllow vkind = iota
	vAsk
	vDeny
)

type verdict struct {
	kind   vkind
	reason string
	// explicit marks an allow granted by a specific (non-blanket) user rule;
	// only that may override the tool's own high-risk marker.
	explicit bool
	// askRule marks an ask caused by a user ask rule; remembering an answer
	// would not change it, so Decision.Remember is not honoured for it.
	askRule bool
	// rem are allow rules to add when the user chooses to remember an answer.
	rem []Rule
	// rule is the rule that decided ("" when a protection or the mode did), origin
	// where it came from, tier what kind of decision it is (Classification.Tier;
	// "" is the mode's).
	rule, origin, tier string
	// index marks a request that installs packages into a virtual environment of the workspace: it reaches the package index.
	index bool
	// reviewed marks a question the command reviewer raised alone (Request.RiskWhy): bypass mode puts it to the person as well,
	// rather than refusing it as it refuses the questions of the rules.
	reviewed bool
	// tests marks a question about a command the tests preset covers that its exact rule does not name (a venv install): the
	// question offers the preset as an answer.
	tests bool
	// host is the host of a question that is only about network access to it (a fetch tool's URL): a refusal of it, or a question
	// nobody answered, is remembered for that host rather than for the exact request (settledKey).
	host string
}

// by marks a verdict as decided by a rule.
func (v verdict) by(r *crule) verdict {
	v.rule, v.origin, v.tier = r.String(), r.origin, TierRule
	return v
}

// protected marks a verdict as decided by a built-in protection of a tier.
func (v verdict) protected(tier string) verdict {
	v.origin, v.tier = OriginBuiltIn, tier
	return v
}

// allow constructs an allowed verdict carrying the policy explanation.
func allow(reason string) verdict { return verdict{kind: vAllow, reason: reason} }

// deny constructs a denied verdict carrying the policy explanation.
func deny(reason string) verdict { return verdict{kind: vDeny, reason: reason} }

// ask constructs an approval verdict and retains the rules eligible for remembering the answer.
func ask(reason string, rem []Rule) verdict {
	return verdict{kind: vAsk, reason: reason, rem: rem}
}

// planReason is what a model is told when plan mode refuses something.
func planReason(detail string) string {
	return planModeRefusal + detail + ". Present a plan instead of acting"
}

// combine merges two verdicts on the same request: the more severe wins, the
// first wins a tie; asks pool their remember rules.
func combine(a, b verdict) verdict {
	switch {
	case b.kind > a.kind:
		return b
	case b.kind < a.kind:
		return a
	case a.kind == vAllow:
		a.explicit = a.explicit && b.explicit
	case a.kind == vAsk:
		a.rem = mergeRules(a.rem, b.rem)
		a.askRule = a.askRule || b.askRule
		a.tests = a.tests || b.tests
		a.index = a.index || b.index
		a.reviewed = a.reviewed && b.reviewed // a rule's question with it is a question bypass refuses
		if tierRank(b.tier) > tierRank(a.tier) {
			a.tier, a.origin, a.rule = b.tier, b.origin, b.rule
		}
		if a.host != b.host { // a question about more than one host's network access is not one host's question
			a.host = ""
		}
	}
	return a
}

// tierRank orders verdict tiers by how much authority settling them takes.
func tierRank(t string) int {
	switch t {
	case TierHard:
		return 3
	case TierGuarded:
		return 2
	case TierRule:
		return 1
	}
	return 0
}

// withRole merges the verdict of a role's view (pv) into the session's (v): the
// more severe wins, and when both ask, the question keeps the restrictions of
// both (an ask rule of either, the higher tier).
func withRole(v, pv verdict, role string) verdict {
	switch {
	case pv.kind > v.kind:
		pv.reason = "role " + role + ": " + pv.reason
		return pv
	case pv.kind == vAsk && v.kind == vAsk:
		if pv.askRule && !v.askRule {
			v.reason = "role " + role + ": " + pv.reason
		}
		rem := v.rem
		v = combine(v, pv)
		v.rem = rem // the session's own remember rules; settles checks they answer both views
		return v
	}
	return v
}

// mergeRules appends the rules of b that a does not already hold. Many
// operands of one command ask for the same remembered rule; keeping the list
// duplicate-free keeps merging linear.
func mergeRules(a, b []Rule) []Rule {
	for _, r := range b {
		dup := false
		for _, x := range a {
			if x == r {
				dup = true
				break
			}
		}
		if !dup {
			a = append(a[:len(a):len(a)], r)
		}
	}
	return a
}

// view is the mode and rule set a request is judged under: the session's, or
// a role's stricter overlay of it.
type view struct {
	mode  Mode
	deny  []*crule
	ask   []*crule
	allow []*crule
	role  string
	// readFree marks a plan-mode role inside a bypass or yolo session: the role is read-only, so it writes nothing, but where it may
	// read is the session's to say, and the session reads anywhere a protection or a rule does not guard.
	readFree bool
}

// allAccesses returns an independent slice of command accesses followed by redirection accesses.
func (u *unit) allAccesses() []access {
	all := make([]access, 0, len(u.accesses)+len(u.redirs)+len(u.envAcc))
	all = append(all, u.accesses...)
	all = append(all, u.envAcc...)
	return append(all, u.redirs...)
}

// judge applies the precedence: built-in protections and user deny rules,
// then user ask rules, then allow rules and the mode's defaults.
func (ev *evaluator) judge(u *unit) verdict {
	// The operands past the bound were never resolved, so no protection, rule or
	// confinement saw them: no mode may run the command.
	if u.tooMany != "" {
		return deny(u.tooMany).protected(TierHard)
	}
	if why := ev.gitModeRefusal(u); why != "" {
		return deny(why).protected(TierHard)
	}
	if why := ev.publishRefusal(u); why != "" {
		return deny(why).protected(TierHard)
	}
	all := u.allAccesses()
	for _, a := range all {
		if a.invalid != "" {
			return deny(a.invalid + ": " + a.raw).protected(TierHard)
		}
		if a.dynamic {
			if why := dynamicSuspect(a.raw, a.write); why != "" {
				return deny("built-in protection: " + why).protected(TierHard)
			}
			if !a.prefix {
				continue
			}
			// Judge a hypothetical file inside the directory the known prefix
			// names: if that is protected, so is whatever the variable spells.
			a.lex, a.real = strings.TrimSuffix(a.lex, "/")+"/x", strings.TrimSuffix(a.real, "/")+"/x"
		}
		switch p := ev.rs.protect(a); p.tier {
		case tierHard:
			return deny("built-in protection: " + p.why).protected(TierHard)
		case tierGuarded:
			if ev.explicitAllowAccess(a) == nil {
				return deny("built-in protection: " + p.why).protected(TierGuarded)
			}
		}
	}
	if c, ok := ev.e.confinement(ev.r.Agent); ok {
		for _, a := range all {
			if why := ev.rs.leavesConfinement(c, a, ev.r.Agent, ev.e.cfg.Ignored); why != "" {
				v := deny("isolation: " + why)
				v.origin, v.tier = OriginIsolation, TierHard
				return v
			}
		}
		if why := ev.movesQueuedBranch(u); why != "" {
			v := deny("isolation: " + why)
			v.origin, v.tier = OriginIsolation, TierHard
			return v
		}
	}
	if r := ev.restrictMatch(ev.v.deny, u, all); r != nil {
		return deny("denied by rule " + r.String()).by(r)
	}
	if r, hit := ev.restrictHit(ev.v.ask, u, ev.askAccesses(all)); r != nil {
		why, unknown := ev.askRuleReason(r, hit)
		if ev.v.mode == ModeYolo { // yolo never asks: a rule that would have asked refuses instead
			return deny("yolo mode never asks, and " + why + "; allow it with an Allow rule or leave yolo").by(r)
		}
		if !unknown {
			why += "; an answer to it is not remembered"
		}
		v := ask(why, nil).by(r)
		v.askRule = true
		return v
	}
	mode := ev.v.mode
	if mode != ModeYolo { // persistence (persist.go): an Allow rule that names the file lets it through
		for _, a := range all {
			if why := ev.rs.persists(a); why != "" && ev.explicitAllowAccess(a) == nil {
				if mode == ModePlan {
					return deny(planReason(why))
				}
				return ask("persistence: "+why, ev.rememberAccess(a, u)).protected(TierGuarded)
			}
		}
	}
	if u.high != nil && mode != ModeYolo && !ev.overridesRisk(u) {
		if mode == ModePlan {
			return deny(planReason(u.high.why))
		}
		return ask("high risk: "+u.high.why, ev.remember(u)).protected(TierGuarded)
	}
	if u.tool {
		return ev.decideTool(u)
	}
	return ev.decideCommand(u)
}

// askAccesses are the accesses the ask rules are judged against: those outside the session's scratch directory (outsideTmp), and, in
// bypass mode, a word that only might be a file (an unlisted program's operand: node script.mjs .) as the path it names rather than
// as the whole tree below it. Bypass asks only about the very dangerous: a program handed "." does not write .sleipnir/ because the
// project holds it (in bypass it may run anyway), while a write that names .sleipnir/ itself still asks, and so does a known read of a
// tree that a rule of the person's asks about. Deny rules still see whole trees.
func (ev *evaluator) askAccesses(all []access) []access {
	out := ev.rs.outsideTmp(all)
	if ev.v.mode != ModeBypass {
		return out
	}
	var cp []access
	for i, a := range out {
		if a.guess && a.tree {
			if cp == nil {
				cp = slices.Clone(out)
			}
			cp[i].tree = false
		}
	}
	if cp == nil {
		return out
	}
	return cp
}

// quote renders a value as a Go-escaped quoted string for permission diagnostics.
func quote(s string) string { return strconv.Quote(s) }

// leavesConfinement says why an access breaks an agent's confinement to its own
// tree: it lands in a workspace root (the shared checkout, another agent's tree)
// but not in the agent's own directory. Accesses that cannot be pinned down, and
// accesses outside every workspace root, are not this check's business.
//
// A read of a file the checkout's version control does not track (ignored, Config.Ignored) is not a breach: the tree is made from
// the commits, so such a file (a data set, a game's assets, a local configuration, a file written into the checkout during the run)
// may have no copy in the tree, and its place in the checkout is the only place it is. Writing it still is: nothing written outside the tree reaches the person's checkout by the merge.
//
// The reason is what the model reads, and a model told only "use relative paths" retried the same directory sixteen times, spelled
// with $HOME, ~ and a cd first. So it says where the path is, why it is out of reach, and what to do instead: for a file of the
// project, the same file in the agent's own tree.
func (rs *resolver) leavesConfinement(c rootPair, a access, agent string, ignored func(string) bool) string {
	if a.dynamic || a.real == "" {
		return ""
	}
	// A recursive access (grep -r, cp -r) of a directory outside the workspace
	// roots still reaches every root below it: the ancestor is judged by what its
	// tree holds, not by where it starts.
	if a.tree && !inside(c.real, a.real) && !rs.inWorkspace(a.real) && !rs.inTmp(a.real) {
		covered := func(p string) bool { return inside(a.real, p) && !inside(c.real, p) }
		reaches := false
		for _, r := range rs.roots {
			reaches = reaches || covered(r.real)
		}
		for _, p := range rs.treeParents {
			reaches = reaches || covered(p)
		}
		if reaches {
			return agent + " works only inside its own tree (" + c.lex + "); " + clipText(a.raw, 80) +
				" is a directory whose tree holds the person's checkout or other agents' trees. Search or copy inside your working directory instead"
		}
	}
	if inside(c.real, a.real) || !rs.inWorkspace(a.real) || rs.inTmp(a.real) {
		return "" // the session's scratch directory ($TMPDIR) is every agent's, as /tmp would be
	}
	head := agent + " works only inside its own tree (" + c.lex + "); " + clipText(a.raw, 80)
	if len(rs.roots) > 0 && inside(rs.roots[0].real, a.real) {
		checkout := rs.roots[0].real
		if ignored != nil && ignored(a.real) {
			if !a.write {
				return ""
			}
			return head + " is not tracked by git in the person's checkout (" + checkout + "), so your tree may have no copy of it. " +
				"You may read it where it is, but not change it: a change outside your tree never reaches the checkout. " +
				"Write what you produce inside your tree, and do not retry this write another way"
		}
		mirror := c.lex
		if rel, ok := relUnder(checkout, a.real); ok && rel != "" {
			mirror = c.lex + "/" + rel
		}
		return head + " is in the person's checkout (" + checkout + "), which you do not work in: your tree is your copy of the project, " +
			"with the same files at the same relative paths, and your work reaches the checkout when it is merged. Use " + clipText(mirror, 160) +
			" (or the relative path) instead; the checkout path is refused however it is spelled ($HOME, ~, a cd first, a script)"
	}
	for _, p := range rs.treeParents {
		if !inside(p, a.real) {
			continue
		}
		// Name what the path is: the directory of every tree, or one tree by its name. The advice holds for whoever reads it,
		// the parent of the tree's agent included.
		rel, err := filepath.Rel(p, a.real)
		name, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if err != nil || name == "" || name == "." {
			return head + " is the directory that holds every agent's worktree, which is not yours to read. Your own tree is the project; " +
				"work from the other trees reaches it once it is merged. Do not retry this path another way"
		}
		return head + " is in another worktree (" + clipText(name, 40) + "), which only its owner may touch. Its work reaches your tree once it is merged; " +
			"if you need something from it sooner, say so in your report to the agent that started you instead of reading it. Do not retry this path another way"
	}
	return head + " is elsewhere in the workspace, outside your tree. Use paths inside your working directory; this path is refused however it is spelled"
}

// relUnder is p relative to dir in slash form when p lies at or below it ("" for dir itself).
func relUnder(dir, p string) (string, bool) {
	if p == dir {
		return "", true
	}
	pre := strings.TrimSuffix(dir, "/") + "/"
	if !strings.HasPrefix(p, pre) {
		return "", false
	}
	return p[len(pre):], true
}

// outsideTmp drops the accesses inside the session's scratch directory, for the Ask rules: $TMPDIR is made for the session's commands,
// and a rule that asks before a write to the harness's own directory (where the scratch directory of a session lives) is not about it.
// Deny rules and the built-in protections still see every access.
func (rs *resolver) outsideTmp(all []access) []access {
	if rs.tmpReal == "" {
		return all
	}
	out := all[:0:0]
	for _, a := range all {
		if a.dynamic || !rs.inTmp(a.real) {
			out = append(out, a)
		}
	}
	return out
}

// scratchOnly reports whether a command's accesses include a write and every write is a static path in the scratch
// directory (isScratch).
func (rs *resolver) scratchOnly(all []access) bool {
	wrote := false
	for _, a := range all {
		if !a.write {
			continue
		}
		if a.dynamic || !rs.isScratch(a.real) {
			return false
		}
		wrote = true
	}
	return wrote
}

// scratchMaker reports whether a file-writing command only makes new directories: mkdir. Other commands write paths they do not
// name or follow links: cp into a directory writes a child that may be a link into the project, touch follows a link, and a link
// a command makes (ln, mv of a link, cp -s) would let a later write in the same command, judged before the link exists, reach
// through the scratch directory into the project. A read-only agent writes its scratch files with a redirection, whose target is
// resolved before it is judged.
func scratchMaker(u *unit) bool {
	return u.simple != nil && u.name == "mkdir"
}

// clipText retains at most n runes and appends an ellipsis when needed; n must be nonnegative.
func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func (ev *evaluator) decideCommand(u *unit) verdict {
	mode := ev.v.mode
	if !free(mode) {
		// A file whose name is only known when the command runs and that a deny rule may cover is refused here as bypass mode refuses
		// it below: before anything asks about the command or an allow rule lets it through, since a deny rule beats both.
		if v, ok := ev.unknownRefusal(u); ok {
			return v
		}
		switch {
		case u.envBad != "":
			r := "environment assignment " + u.envBad + " can change what runs, so no allow rule applies to " + quote(u.label)
			if mode == ModePlan {
				return deny(planReason(r))
			}
			return ask(r, nil)
		case u.dyn != "":
			if mode == ModePlan {
				return deny(planReason(u.dyn))
			}
			return ask(u.dyn, nil)
		}
	}
	rule := ev.commandAllowRule(u)
	var res verdict
	switch {
	case u.class == cmdNoop:
		res = allow("assignments and redirections only")
	case rule != nil:
		res = allow("allowed by rule " + rule.String()).by(rule)
		res.explicit = !rule.blanket
	case free(mode):
		res = allow(string(mode) + " mode")
	case u.class == cmdSafe:
		res = allow(ev.modeReason(genericSafe))
	case u.class == cmdFSWrite && mode == ModeAcceptEdits:
		res = allow(ev.modeReason(genericFSWrite))
	case mode == ModePlan && u.class == cmdFSWrite && scratchMaker(u) && ev.rs.scratchOnly(u.accesses):
		// mkdir "$TMPDIR/out", cp a fixture there: the access checks below allow each write in the scratch directory.
		res = allow("writes only in the session's scratch directory ($TMPDIR)")
	case mode == ModePlan:
		res = deny(planReason(u.label + " is not a read-only command"))
	case u.class == cmdFSWrite:
		res = ask(ev.modeReason(u.label+": changes files; it asks before every change, and accept-edits mode allows changes inside the workspace"+ev.scratchHint(u)), ev.remember(u))
	default:
		res = ask(ev.unlistedReason(u), ev.remember(u))
		res.tests = ev.testsCover(u)
	}
	if res.kind == vDeny {
		return res
	}
	if rule == nil && !free(mode) && (u.class == cmdSafe || u.class == cmdFSWrite) {
		for _, a := range u.accesses {
			res = combineAccess(res, ev.accessVerdict(a, u))
		}
	}
	if rule != nil && rule.runOnly && mode == ModePlan {
		// A read-only posture's rule (Bash(go test:*) of a reviewer) lets a check run in plan mode, not write the files it is told to:
		// an output the command certainly names (go test -o bin, -coverprofile c.out, -c, pytest --junitxml) is still judged, and plan
		// mode refuses it. A word that only might name a file (an unlisted program's operand) is left to the rule.
		for _, a := range u.accesses {
			if a.write && !a.guess {
				res = combineAccess(res, ev.accessVerdict(a, u))
			}
		}
	}
	if mode == ModeBypass {
		// bypass mode judges the files a command certainly names (above, only the rules and protections a file it can name could
		// meet were applied); a file name that is only known when the command runs may be one they guard (accessVerdict)
		for _, a := range u.accesses {
			if a.dynamic && u.namesFile(a) {
				res = combineAccess(res, ev.accessVerdict(a, u))
			}
		}
	}
	for _, a := range u.envAcc {
		res = combineAccess(res, ev.accessVerdict(a, u))
	}
	for _, a := range u.redirs {
		res = combineAccess(res, ev.accessVerdict(a, u))
	}
	return res
}

// Generic reasons of a command-level allow; an access-level reason says more.
const (
	genericSafe    = "read-only command"
	genericFSWrite = "file operation inside the workspace"
)

// modeReason names the mode a verdict rests on.
func (ev *evaluator) modeReason(s string) string { return string(ev.v.mode) + " mode: " + s }

// combineAccess is combine, except that an access-level reason replaces the
// generic reason of a command-level allow.
func combineAccess(res, av verdict) verdict {
	if res.kind == vAllow && av.kind == vAllow && !strings.HasPrefix(av.reason, "bypass") && !strings.HasPrefix(av.reason, "yolo") {
		out := combine(res, av)
		if strings.HasSuffix(res.reason, genericSafe) || strings.HasSuffix(res.reason, genericFSWrite) {
			out.reason = av.reason
			out.rule, out.origin, out.tier = av.rule, av.origin, av.tier
		}
		return out
	}
	return combine(res, av)
}

func (ev *evaluator) decideTool(u *unit) verdict {
	r := *u.req
	mode := ev.v.mode
	if !free(mode) { // as bypass mode refuses it in accessVerdict
		if v, ok := ev.unknownRefusal(u); ok {
			return v
		}
	}
	if u.dyn != "" && !free(mode) { // too many paths to judge one by one
		if mode == ModePlan {
			return deny(planReason(u.dyn))
		}
		return ask(u.dyn, nil)
	}
	rule := ev.toolAllowRule(r)
	var res verdict
	have := true
	switch {
	case rule != nil:
		res = allow("allowed by rule " + rule.String()).by(rule)
		res.explicit = !rule.blanket
	case u.network:
		what := "network access"
		if h := urlHost(r); h != "" {
			what += " to " + h
		}
		switch mode {
		case ModeBypass, ModeYolo:
			res = allow(string(mode) + " mode")
		case ModePlan:
			// reading the public web changes nothing, and a plan is better for what it finds; the browser can click and submit,
			// and this machine, the local network and a metadata service are never a plan's to reach
			// A read-only turn (ReadOnly, HoldReadOnly: the posture PlanOnly builds) reaches no network at all: it is steered by text
			// someone else wrote, such as an outside review, and a fetch is a way out for what it read.
			if ev.e.cfg.runOnly {
				res = deny(planReason(what + " is not allowed in a read-only turn"))
			} else if normTool(r.Tool) != "browser" && publicWebRead(r) == "" {
				res = allow(ev.modeReason("reading a public website"))
			} else {
				res = deny(planReason(what + " is not allowed: plan mode reads public websites with web_search and web_fetch only"))
			}
		case ModeAcceptEdits:
			if why := publicWebRead(r); why != "" {
				res = ask(what+" needs approval: "+why, ev.remember(u))
			} else {
				res = allow(ev.modeReason("reading a public website"))
			}
		default:
			res = ask(what+" needs approval", ev.remember(u))
			res.host = urlHost(r)
		}
	case len(u.accesses) == 0 && r.Writes:
		switch mode {
		case ModeBypass, ModeYolo:
			res = allow(string(mode) + " mode")
		case ModePlan:
			res = deny(planReason(r.Tool + " changes state"))
		default:
			res = ask(r.Tool+" changes state outside the file system; approval needed", ev.remember(u))
		}
	case len(u.accesses) == 0 && r.Tool == ToolMemory && mode == ModePlan:
		// The memory tool names no path (its file is its own, and the protection of .sleipnir is not asked about it), but it
		// replaces a notes file, and a project's notes and .gitignore are the project's files: plan mode changes nothing.
		res = deny(planReason("memory changes the saved notes"))
	case len(u.accesses) == 0 && strings.HasPrefix(normTool(r.Tool), "mcp"):
		switch mode {
		case ModeBypass, ModeYolo:
			res = allow(string(mode) + " mode")
		case ModePlan:
			res = deny(planReason("the effects of " + r.Tool + " are unknown"))
		default:
			res = ask("the effects of "+r.Tool+" cannot be checked; approval needed", ev.remember(u))
		}
	case len(u.accesses) == 0:
		res = allow("touches no files and no network")
	default:
		have = false
	}
	if rule != nil || res.kind == vDeny {
		return res
	}
	for _, a := range u.accesses {
		av := ev.accessVerdict(a, u)
		if !have {
			res, have = av, true
		} else {
			res = combine(res, av)
		}
	}
	return res
}

// publicWebRead returns "" when accept-edits mode lets a network request through without asking: a read of the built-in web
// tools (web_fetch, the browser, or web_search, which names no host) whose URL names a public internet host, or the browser
// opening a page of this machine (127.0.0.1, localhost, [::1]: a dev server), judged lexically by
// weburl.LocalHost with no DNS lookup. Otherwise it returns why the request still asks: a tool that writes, any other tool that
// reaches the network (an MCP tool, a generic HTTP tool), a URL that names no host the tool would fetch, or a host on this
// machine, the local network or a cloud metadata service.
func publicWebRead(r Request) string {
	if r.Writes {
		return "the request changes state"
	}
	browser := false
	switch normTool(r.Tool) {
	case "websearch":
		return ""
	case "webfetch":
	case "browser":
		browser = true
	default:
		return "accept-edits mode reads public websites only with the web fetch, web search and browser tools"
	}
	h := urlHost(r)
	if h == "" {
		return "no host the tool would fetch"
	}
	if browser && loopbackHosts[strings.Trim(h, "[]")] {
		return "" // a dev server of the project, as the tests preset lets curl reach this machine
	}
	if why := weburl.LocalHost(h); why != "" {
		return h + " is " + why + "; accept-edits mode reads public websites only"
	}
	return ""
}

// denyMayCover is a deny rule of the view that may cover an access whose file is only known when the command runs: any Read rule for
// a read, any Edit rule for a write (the name may be any file, and even one with a known directory may lead out of it). nil when there
// is none.
func (ev *evaluator) denyMayCover(a access) *crule {
	for _, r := range ev.v.deny {
		if r.class == classRead && a.read || r.class == classWrite && a.write {
			return r
		}
	}
	return nil
}

// unknownMayBeGuarded says why a file whose name is only known when the command runs may be one that a built-in protection, a deny rule
// or an ask rule guards. It always may: a name with no known beginning ("$F") may be any file, and the unknown part of one with a known
// directory ("docs/$X") may hold a "../" that leads out of it.
func (ev *evaluator) unknownMayBeGuarded(a access) string {
	if !a.prefix || a.real == "" {
		return "it may be any file"
	}
	return "its unknown part may lead out of " + ev.rs.display(a.real) + " (a ../ in it)"
}

// namesFile reports whether a command certainly names the file of one of its operands, the files whose name, when it is only known as
// the command runs, a deny rule that may cover it refuses (unknownRefusal): not a word that only might be a file (an unlisted program's
// operand), not a name that is only listed (ls, stat, find: names are not what is guarded), and not the directory cd enters (cd reads
// nothing).
func (u *unit) namesFile(a access) bool {
	return !a.guess && !a.nameOnly && u.name != "cd"
}

// unknownDenied refuses an access whose file name is only known when the command runs when a deny rule of the view may cover it
// (denyMayCover): the name cannot be checked against the rule, and a deny rule beats every allow rule and every question, so the
// refusal does not depend on the mode. Yolo mode, which lets such a name pass, does not call it. A word that only might be a file (an
// unlisted program's operand, an assignment's value) is not refused. ok is false when the access is not refused.
func (ev *evaluator) unknownDenied(a access) (verdict, bool) {
	if !a.dynamic || a.guess {
		return verdict{}, false
	}
	r := ev.denyMayCover(a)
	if r == nil {
		return verdict{}, false
	}
	return deny(quote(a.raw) + " is a file name that is only known when the command runs (" + unknownWords(a.raw) + "), and " +
		"the deny rule " + r.String() + " may cover it (" + ev.unknownMayBeGuarded(a) + "): write the path out, or set the variable " +
		"earlier in the same command").by(r), true
}

// unknownRefusal is unknownDenied for the first access of a unit it refuses: a file the unit names (namesFile), an assignment's value
// or a redirection. These are the accesses bypass mode judges this way (decideCommand, accessVerdict), so a name it refuses is refused
// in the modes that ask as well. ok is false when nothing is refused.
func (ev *evaluator) unknownRefusal(u *unit) (verdict, bool) {
	for _, a := range u.accesses {
		if u.namesFile(a) {
			if v, ok := ev.unknownDenied(a); ok {
				return v, true
			}
		}
	}
	for _, as := range [][]access{u.envAcc, u.redirs} {
		for _, a := range as {
			if v, ok := ev.unknownDenied(a); ok {
				return v, true
			}
		}
	}
	return verdict{}, false
}

// accessVerdict applies allow rules and the mode's defaults to one file access.
func (ev *evaluator) accessVerdict(a access, u *unit) verdict {
	mode := ev.v.mode
	rem := func() []Rule { return ev.rememberAccess(a, u) } // only needed when it asks
	if a.dynamic {
		switch {
		case mode == ModeBypass || ev.v.readFree && !a.write:
			// Bypass asks only about the very dangerous (the high-risk class). A file whose name is only known when the command runs
			// cannot be checked against the rules: a deny rule of the person's that may cover it refuses it, and nothing asks.
			if v, ok := ev.unknownDenied(a); ok {
				return v
			}
			if mode == ModeBypass {
				return allow("bypass mode")
			}
			return allow("a read the session's mode allows")
		case free(mode):
			return allow(string(mode) + " mode")
		case mode == ModePlan && a.write:
			return deny(planReason("cannot tell which file " + quote(a.raw) + " is"))
		}
		if a.unresolved {
			return ask("Go resolves package "+quote(a.raw)+" through module configuration; use a local package path such as ./... or approve the command", nil)
		}
		return ask(quote(a.raw)+" is a file name that is only known when the command runs ("+unknownWords(a.raw)+"), so it cannot be "+
			"checked beforehand; write the path out, or set the variable earlier in the same command", nil)
	}
	if a.write && !a.read && harmlessDevice(fold(a.real)) {
		return allow("harmless device")
	}
	if r := ev.accessAllowRule(a); r != nil {
		v := allow("allowed by rule " + r.String()).by(r)
		v.explicit = !r.blanket
		return v
	}
	if !a.write && ev.rs.isShipped(a) {
		return allow("a file the harness ships")
	}
	switch mode {
	case ModeBypass, ModeYolo:
		return allow(string(mode) + " mode")
	case ModePlan:
		if a.write && !a.dynamic && ev.rs.isScratch(a.real) {
			// The session's scratch directory is outside the project: a read-only agent that writes a check's input there (a
			// config to validate, a fixture to diff against) changes nothing it was told to leave alone.
			return allow("write to the session's scratch directory ($TMPDIR)")
		}
		if a.write {
			return deny(planReason("it would write " + a.raw))
		}
		if ev.v.readFree && !ev.rs.inWorkspace(a.real) {
			return allow("read outside the workspace, which the session's mode allows")
		}
	case ModeAcceptEdits:
		if a.write {
			if ev.rs.inWorkspace(a.real) {
				return allow(ev.modeReason("write inside the workspace"))
			}
			return ask(ev.modeReason("writes "+a.raw+" "+ev.outsideWorkspace(true)+"; approval needed"), rem())
		}
	default:
		if a.write && ev.rs.inWorkspace(a.real) {
			return ask(ev.modeReason("writing "+a.raw+" needs approval; accept-edits mode allows writes inside the workspace"), rem())
		}
		if a.write {
			return ask(ev.modeReason("writes "+a.raw+" "+ev.outsideWorkspace(true)+"; approval needed"), rem())
		}
	}
	if ev.rs.inWorkspace(a.real) {
		return allow(ev.modeReason("read inside the workspace"))
	}
	return ask(ev.modeReason("reads "+a.raw+" "+ev.outsideWorkspace(false)+"; approval needed"), rem())
}

// scratchHint is the advice for a file command that writes outside the workspace: scratch files go in the session's $TMPDIR, which
// is a workspace root. It is "" when the session has no scratch directory or every write is inside the workspace.
func (ev *evaluator) scratchHint(u *unit) string {
	if ev.rs.tmp == "" {
		return ""
	}
	for _, a := range u.accesses {
		if a.write && !a.dynamic && a.real != "" && !ev.rs.inWorkspace(a.real) {
			return "; " + quote(a.raw) + " is outside the workspace, and scratch files go in $TMPDIR (" + ev.rs.tmp + ")"
		}
	}
	return ""
}

// outsideWorkspace is the phrase for a path that is not under the workspace. It names the workspace: a model that guessed
// a path ("/root/repo") learns from the refusal where it is working, instead of guessing again.
func (ev *evaluator) outsideWorkspace(write bool) string {
	out := "outside the workspace"
	if r := ev.rs.root(); r.lex != "" {
		out += " (" + r.lex + ")"
	}
	if write && ev.rs.tmp != "" {
		out += "; scratch files go in $TMPDIR (" + ev.rs.tmp + ")"
	}
	return out
}

// ruleHits reports whether a path rule covers the access. Deny and ask rules
// (restrict) look at the lexical and the resolved path so nothing slips through
// either way; an allow rule needs the resolved path to match, so a symlink
// cannot borrow the permission of the place it looks like.
func ruleHits(r *crule, a access, restrict bool) bool {
	if r.blanket || restrict && a.unresolved {
		return true
	}
	for _, g := range r.globs {
		matches := g.matches
		if restrict && a.tree && !a.format {
			matches = g.overlapsTree
		}
		if restrict && a.lex != "" && matches(a.lex) {
			return true
		}
		if a.real != "" && matches(a.real) {
			return true
		}
	}
	return false
}

func (ev *evaluator) restrictMatch(rules []*crule, u *unit, all []access) *crule {
	r, _ := ev.restrictHit(rules, u, all)
	return r
}

// restrictHit is restrictMatch that also returns the access a Read or Edit rule matched (nil for a rule about the command or the
// tool).
func (ev *evaluator) restrictHit(rules []*crule, u *unit, all []access) (*crule, *access) {
	for _, r := range rules {
		switch r.class {
		case classBash:
			if r.venv && u.venv != nil && (!r.venvTests || u.venv.testRun()) || u.simple != nil && r.matchCommand(*u.simple, true) {
				return r, nil
			}
		case classRead:
			for i, a := range all {
				if a.read && ruleHits(r, a, true) {
					return r, &all[i]
				}
			}
		case classWrite:
			for i, a := range all {
				if a.write && !(r.outsideTrees && ev.rs.inTree(a)) && ruleHits(r, a, true) {
					return r, &all[i]
				}
			}
		case classWeb:
			if u.tool && r.matchWeb(*u.req, true) {
				return r, nil
			}
		default:
			if u.tool && r.matchOther(*u.req) {
				return r, nil
			}
		}
	}
	return nil, nil
}

// askRuleReason says why an Ask rule asks: the rule and the path it covers. A path in $TMPDIR whose rest is only known when the
// command runs is said to be that (unknown), since it is the unknown part that brings the rule in (a "../" in it would leave $TMPDIR
// for the state directory around it), and the fix is the model's. An answer to a question an Ask rule puts is never remembered.
func (ev *evaluator) askRuleReason(r *crule, hit *access) (why string, unknown bool) {
	if hit != nil && hit.dynamic && hit.prefix && ev.rs.inTmp(hit.real) {
		return quote(hit.raw) + " is in $TMPDIR, but " + unknownWords(hit.raw) + " is only known when the command runs, so it could " +
			"lead out of $TMPDIR, into what rule " + r.String() + " covers; write to a fixed name in $TMPDIR, or set the variable " +
			"earlier in the same command", true
	}
	what := ""
	if hit != nil {
		what = " for " + quote(hit.raw)
	}
	return "rule " + r.String() + " requires approval" + what, false
}

// unknownWords names the variables of a word that the engine does not know ("$X", "$X and $Y"), or "a part of it" when the unknown
// part is not a variable (a substitution, ~user).
func unknownWords(raw string) string {
	var names []string
	for i := 0; i < len(raw); i++ {
		if raw[i] != '$' || i+1 >= len(raw) {
			continue
		}
		j, name := i+1, ""
		switch {
		case raw[j] == '{': // ${X}, ${X:-d}: the name is what comes first
			k := j + 1
			for k < len(raw) && isNameByte(raw[k]) {
				k++
			}
			name = raw[j+1 : k]
		default:
			k := j
			for k < len(raw) && isNameByte(raw[k]) {
				k++
			}
			name = raw[j:k]
		}
		if name == "" || name == "HOME" || name == "TMPDIR" || name == "PWD" {
			continue
		}
		if _, special := fragmentParams[name]; special {
			continue
		}
		if n := "$" + name; !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	switch len(names) {
	case 0:
		return "a part of it"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// accessAllowRule returns the first matching allow rule of the access's read or write class.
func (ev *evaluator) accessAllowRule(a access) *crule {
	for _, r := range ev.v.allow {
		if (a.write && r.class == classWrite || !a.write && r.class == classRead) && ruleHits(r, a, false) {
			return r
		}
	}
	return nil
}

// explicitAllowAccess finds a user allow rule that names the access (blanket
// rules do not count): the only thing that lifts a guarded built-in protection.
func (ev *evaluator) explicitAllowAccess(a access) *crule {
	for _, r := range ev.v.allow {
		if r.blanket || !ruleHits(r, a, false) {
			continue
		}
		if r.class == classWrite || (r.class == classRead && !a.write) {
			return r
		}
	}
	return nil
}

// commandAllowRule rejects unresolved command context and prefers a matching specific Bash allow
// rule over blanket rules.
func (ev *evaluator) commandAllowRule(u *unit) *crule {
	if u.simple == nil || u.envBad != "" || u.dyn != "" {
		return nil
	}
	var blanket *crule
	for _, r := range ev.v.allow {
		switch {
		case r.class != classBash:
			continue
		case r.venv:
			if !u.venv.ok() || r.venvTests && !u.venv.testRun() || !ev.accessesInWorkspace(u) {
				continue
			}
		case !r.matchCommand(*u.simple, false), r.workspace && !ev.withinWorkspace(u, r):
			continue
		case !r.coversRunner(*u.simple):
			continue // the rule named the runner, not a program the runner is told to run (runnerRefused)
		}
		if !r.blanket {
			return r
		}
		blanket = r
	}
	return blanket
}

// withinWorkspace is the condition of a ":workspace" rule: none of the rule's refused options is given, a compiler of files names the
// files it compiles (compiledFiles), and every file the command names (operands and option values, judged as an unlisted command's
// are) resolves inside the workspace (accessesInWorkspace).
func (ev *evaluator) withinWorkspace(u *unit, r *crule) bool {
	if r.fileList && (len(u.simple.Args) < len(r.argv)-1 || compiledFiles(u.simple.Args[len(r.argv)-1:]) != "") {
		return false
	}
	return refusedOption(u.simple.Args, r.refused) == "" && ev.accessesInWorkspace(u)
}

// accessesInWorkspace reports whether every file a command names resolves inside the workspace. An allow rule that is more than a
// command's words (":workspace", "python:venv") holds to it, since a command it allows is not judged file by file
// (pytest --basetemp=/elsewhere, --junitxml=/elsewhere/x.xml).
func (ev *evaluator) accessesInWorkspace(u *unit) bool {
	for _, a := range u.accesses {
		if a.dynamic || a.invalid != "" || a.real == "" || !ev.rs.inWorkspace(a.real) {
			return false
		}
	}
	return true
}

// overridesRisk reports whether an allow rule speaks specifically enough to
// permit a command flagged high risk.
func (ev *evaluator) overridesRisk(u *unit) bool {
	if u.simple == nil || u.envBad != "" || u.dyn != "" {
		return false
	}
	for _, r := range ev.v.allow {
		if r.class != classBash || r.blanket || r.venv || r.workspace || !r.matchCommand(*u.simple, false) {
			continue
		}
		// An exact rule names the very command, and a risk without markers is the
		// program's own (sudo:*). Otherwise a prefix rule (git push:*) speaks for
		// the risk only when one of its own words is the risky option: a word that
		// begins with a marker (of=/dev/sda for of=/dev), not one that merely holds it.
		if !r.anyArgs || len(u.high.markers) == 0 {
			return true
		}
		for _, m := range u.high.markers {
			for _, t := range r.argv[1:] {
				if strings.HasPrefix(t, m) {
					return true
				}
			}
		}
	}
	return false
}

// toolAllowRule prefers a matching specific web or other-tool allow rule, falling back to a
// matching blanket rule.
func (ev *evaluator) toolAllowRule(r Request) *crule {
	var blanket *crule
	for _, cr := range ev.v.allow {
		if !(cr.class == classWeb && cr.matchWeb(r, false) || cr.class == classOther && cr.matchOther(r)) {
			continue
		}
		if !cr.blanket {
			return cr
		}
		blanket = cr
	}
	return blanket
}

// remember builds the allow rules that would make a repeat of the unit's
// request pass: an exact command for shell commands, exact paths or the host
// for tools. It returns nil when no rule could ever match (dynamic pieces).
func (ev *evaluator) remember(u *unit) []Rule {
	if !u.remDone {
		u.rem, u.remDone = ev.buildRemember(u), true
	}
	return u.rem
}

func (ev *evaluator) buildRemember(u *unit) []Rule {
	if u.tool {
		var rules []Rule
		seen := map[string]bool{}
		for _, a := range u.accesses {
			if r, ok := pathRule(a); ok && !seen[r.String()] {
				seen[r.String()] = true
				rules = append(rules, r)
			}
		}
		if u.network {
			if h := urlHost(*u.req); h != "" {
				return append(rules, Rule{Action: Allow, Tool: "WebFetch", Pattern: "domain:" + h})
			}
			return nil
		}
		if len(rules) == 0 && u.req.Tool != "" {
			rules = append(rules, Rule{Action: Allow, Tool: u.req.Tool})
		}
		return rules
	}
	s := u.simple
	if s == nil || u.envBad != "" || u.dyn != "" || s.Program == "" {
		return nil
	}
	// A rule is the command's words. One with a variable in it would match whatever the variable holds the next time, and a program
	// that reads its code from standard input (python3 - <<'PY') would be allowed with any code: neither is remembered.
	// Both are judged on the program a wrapper runs as well (sudo python3 -, env X=1 node -), the one that reads the input.
	inner, innerArgs := s.EffectiveCommand()
	if shellparse.ReadsCodeFromStdin(programBase(s.Program), s.Args) || shellparse.ReadsCodeFromStdin(programBase(inner), innerArgs) {
		return nil
	}
	// Nor is an interpreter whose standard input is fed and whose words have a long option with its value not attached: whether
	// the next word is that value or the script, and so whether the input is a program or data, is the interpreter's grammar,
	// which the parser may not know, and a rule binds the words, not what arrives on the input.
	if stdinFed(s) && (shellparse.InterpreterName(programBase(s.Program)) != "" && slices.ContainsFunc(s.Args, detachedLongOption) ||
		shellparse.InterpreterName(programBase(inner)) != "" && slices.ContainsFunc(innerArgs, detachedLongOption)) {
		return nil
	}
	argv := append([]string{s.Program}, s.Args...)
	for _, w := range argv {
		if strings.ContainsAny(w, "$`") {
			return nil
		}
	}
	for _, w := range argv {
		if strings.Contains(w, "*") {
			// It would become a wildcard in the rule. A test run with a glob (node --test test/*.test.js) is remembered as its runner alone:
			// the exact line cannot be a rule, and a person who said "don't ask again" must not be asked for the next spelling.
			if p, ok := RunnerPrefix(argv); ok {
				return []Rule{{Action: Allow, Tool: "Bash", Pattern: p}}
			}
			return nil
		}
	}
	pat := shellparse.Join(argv)
	if strings.HasSuffix(pat, ":*") || strings.HasSuffix(pat, " *") {
		return nil
	}
	return []Rule{{Action: Allow, Tool: "Bash", Pattern: pat}}
}

// rememberAccess creates a path-specific approval for static tool or redirection access and
// otherwise delegates to command approval generation.
func (ev *evaluator) rememberAccess(a access, u *unit) []Rule {
	if a.dynamic {
		return nil
	}
	if u.tool || a.redir {
		if r, ok := pathRule(a); ok {
			return []Rule{r}
		}
		return nil
	}
	return ev.remember(u)
}

// pathRule is the exact-path allow rule for an access.
func pathRule(a access) (Rule, bool) {
	if a.real == "" {
		return Rule{}, false
	}
	tool := "Read"
	if a.write {
		tool = "Edit"
	}
	return Rule{Action: Allow, Tool: tool, Pattern: escapeGlob(a.real)}, true
}

// escapeGlob makes a literal path safe to use as a glob pattern.
func escapeGlob(p string) string {
	if !strings.ContainsAny(p, `*?[\`) {
		return p
	}
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(p)
}

// stdinFed reports whether s reads its standard input from a pipe, a heredoc, a here-string or a file redirected to it.
func stdinFed(s *shellparse.Simple) bool {
	if s.Piped {
		return true
	}
	for _, r := range s.Redirects {
		op := strings.TrimLeft(r.Op, "0123456789")
		if fd := r.Op[:len(r.Op)-len(op)]; fd != "" && strings.TrimLeft(fd, "0") != "" {
			continue // another descriptor than standard input
		}
		if strings.HasPrefix(op, "<") {
			return true
		}
	}
	return false
}

// detachedLongOption reports whether a is a long option (--name) without an attached value (--name=value).
func detachedLongOption(a string) bool {
	return len(a) > 2 && strings.HasPrefix(a, "--") && !strings.Contains(a, "=")
}
