package settings

import (
	"net/http"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// permModes are the permission modes with the one line the Permissions page shows of each (docs/CONFIGURATION.md section 8).
// Cycle marks the modes shift+tab steps through; Danger the two that ask nothing.
var permModes = []wire.PermMode{
	{ID: string(perm.ModeDefault), Cycle: true, Text: "Reads inside the workspace and read-only shell commands are allowed; everything else asks"},
	{ID: string(perm.ModeAcceptEdits), Cycle: true, Text: "Also writes inside the workspace (file tools, redirections, mkdir, touch, cp, mv, rm, rmdir, tee on workspace paths) and the commands that build and test a project (go test, npm test, cargo build, pytest, make test… the --allow tests list), and reads public websites with web_fetch and web_search (not this machine, the local network or a cloud metadata address); ask and deny rules still win"},
	{ID: string(perm.ModePlan), Cycle: true, Text: "Read-only. Writes, network access and commands that are not provably read-only are refused with a message that says to present a plan; public websites are read (web_search, web_fetch). An allow rule still carves an exception (say Edit(docs/plan.md))"},
	{ID: string(perm.ModeBypass), Danger: true, Text: "Full control, and it never asks: the very dangerous (sudo, a recursive delete of the workspace, home or /, a forced push to a shared branch, disk tools, shutdown, and anything that would run after the session: startup files, cron jobs, services, global git hooks, printing stored tokens) and what an ask rule names are refused with the reason, so the agent finds a safer way. Hard denies, deny rules and guarded paths without an allow rule still refuse"},
	{ID: string(perm.ModeYolo), Danger: true, Text: "Never asks anything, for runs with nobody there: what bypass allows, and the high-risk class too. Hard denies, deny rules and guarded paths still refuse, and so does a rule that would have asked. For sandboxes. --continue never brings bypass or yolo back"},
}

// permOrder is the order the engine judges a request in.
var permOrder = []string{
	"hard denies (built-in protections and your deny rules)", "your ask rules", "high-risk shell commands", "your allow rules",
	"the mode's defaults",
}

// childrenText says how child agents' permissions relate to the session's (internal/session agents.go: a writing child is confined to
// its own worktree, a read-only child runs in plan mode).
const childrenText = "Child agents are judged by the same rules and mode as the main agent, and their questions come to you the same way. " +
	"A child with a worktree of its own may write only there; its changes reach the project when they are merged into its parent's " +
	"directory. A read-only child (plan, review and research work, unless its parent chose otherwise) runs in plan mode: it reads, and " +
	"anything that writes is refused."

// Origins of configuration rules, as the Permissions page names them.
var layerOrigin = map[string]string{
	"user": "user config", "project": "project config", "local": "local config", "env": "environment", "overrides": "flag",
}

// Notes shown on the first rule of a kind.
const (
	noteProjectAllow = "applied because the project's files are trusted (a security-sensitive key)"
	noteProjectDeny  = "a project can add to your deny and ask lists, never remove from them"
	noteBuiltin      = "a write into a config directory always asks, in every mode but bypass and yolo, which refuse it; so does an unattended run"
	noteFlag         = "given when the session started (--allow)"
)

// handlePermissions is GET /api/sessions/{id}/permissions: the mode, the modes, the order rules are judged in, how child agents'
// permissions relate to the session's, the tests preset, the rules in force grouped by effect with the origin of each (configuration layers and their files,
// built-in protections, the session's --allow flag) and the session's own rules.
func (s *service) handlePermissions(w http.ResponseWriter, r *http.Request) {
	tc, err := s.tabOf(r)
	if err != nil {
		reply(w, nil, err)
		return
	}
	v := wire.PermissionsView{
		Mode: string(perm.ModeDefault), Modes: permModes, Order: permOrder,
		Children:    childrenText,
		TestsPreset: wire.TestsPreset{Name: config.TestsPreset, Summary: config.TestsPresetSummary, Rules: append([]string(nil), perm.TestsAllow...)},
		Rules:       map[string][]wire.Rule{"allow": {}, "deny": {}, "ask": {}},
		Session:     []wire.Rule{},
	}
	if tc.info.Mode != "" {
		v.Mode = string(tc.info.Mode)
	}
	v.Git, v.GitSaved = perm.GitLocal, perm.GitLocal
	if cfg, rep, lerr := config.Load(s.loadOpts(tc)); lerr == nil {
		if g, gerr := perm.NormalGitMode(cfg.Permissions.Git); gerr == nil {
			v.Git, v.GitSaved = g, g
		}
		if src := sourceOf(rep, "permissions.git"); src != "" && !strings.HasPrefix(src, "env:") {
			v.GitFile = s.display(src)
		}
		v.ModeSaved = firstNonEmpty(cfg.Permissions.Mode, string(perm.ModeDefault))
		if src := sourceOf(rep, "permissions.mode"); src != "" && !strings.HasPrefix(src, "env:") {
			v.ModeFile = s.display(src)
		}
	}
	if v.ModeSaved == "" {
		v.ModeSaved = string(perm.ModeDefault)
	}
	if tc.sess != nil && tc.sess.Perm != nil {
		if g, gerr := perm.NormalGitMode(tc.sess.Perm.GitMode()); gerr == nil {
			v.Git = g
		}
	}
	origins, err := config.RuleOrigins(s.loadOpts(tc))
	if err != nil {
		origins = s.fallbackOrigins(tc)
	} else if tc.sess == nil {
		if cfg, _, lerr := config.Load(s.loadOpts(tc)); lerr == nil && cfg.Permissions.Mode != "" {
			v.Mode = cfg.Permissions.Mode
		}
	}
	noted := map[string]bool{}
	note := func(key, text string) string {
		if noted[key] {
			return ""
		}
		noted[key] = true
		return text
	}
	for _, ro := range origins {
		rule := wire.Rule{Effect: ro.Effect, Rule: ro.Rule, Origin: layerOrigin[ro.Layer], File: s.ruleFile(ro, tc), Fixed: true}
		if rule.Origin == "" {
			rule.Origin = ro.Layer
		}
		switch {
		case ro.Role != "":
			rule.Note = "for the " + ro.Role + " role"
		case (ro.Layer == "project" || ro.Layer == "local") && ro.Effect == "allow":
			rule.Note = note("project-allow", noteProjectAllow)
		case ro.Layer == "project" || ro.Layer == "local":
			rule.Note = note("project-deny", noteProjectDeny)
		}
		v.Rules[ro.Effect] = append(v.Rules[ro.Effect], rule)
	}
	for _, b := range session.ProtectedConfigRules() {
		v.Rules["ask"] = append(v.Rules["ask"], wire.Rule{Effect: "ask", Rule: b, Origin: "built-in protection", Note: note("builtin", noteBuiltin), Fixed: true})
	}
	for _, a := range tc.info.FlagAllow {
		v.Rules["allow"] = append(v.Rules["allow"], wire.Rule{Effect: "allow", Rule: a, Origin: "flag", File: "--allow", Note: note("flag", noteFlag), Fixed: true})
	}
	if rs, err := tc.tab.Rules(r.Context()); err == nil {
		for _, rule := range rs {
			if !rule.Fixed {
				v.Session = append(v.Session, rule)
			}
		}
	}
	reply(w, v, nil)
}

// ruleFile names the file of a configuration rule: a project file relative to the project root, a user file as ~/..., an
// environment variable by its name, the flags as "flags".
func (s *service) ruleFile(ro config.RuleOrigin, tc *tabCtx) string {
	switch {
	case strings.HasPrefix(ro.File, "env:"):
		return strings.TrimPrefix(ro.File, "env:")
	case ro.File == "overrides":
		return "flags"
	case (ro.Layer == "project" || ro.Layer == "local") && tc.root != "":
		if rel, ok := relUnder(tc.root, ro.File); ok {
			return rel
		}
	}
	return s.display(ro.File)
}

// fallbackOrigins lists the rules of the session's own configuration when the files cannot be read now (a file was broken after the
// session started): each list is attributed to the layer that supplied it last, as the report names it.
func (s *service) fallbackOrigins(tc *tabCtx) []config.RuleOrigin {
	cfg, rep := tc.info.Config, tc.info.Report
	if cfg == nil {
		return nil
	}
	var out []config.RuleOrigin
	for _, e := range []struct {
		effect string
		rules  []string
	}{{"deny", cfg.Permissions.Deny}, {"ask", cfg.Permissions.Ask}, {"allow", cfg.Permissions.Allow}} {
		src := ""
		if rep != nil {
			src = rep.Origins["permissions."+e.effect]
		}
		kind := rep.LayerKind(src)
		for _, r := range e.rules {
			out = append(out, config.RuleOrigin{Effect: e.effect, Rule: r, Layer: kind, File: src})
		}
	}
	return out
}

// handleGitSave is POST /api/permissions/git: keep a git mode (local, fork, github) as permissions.git in the user's configuration, for
// the sessions started afterwards. A running session keeps its mode until it starts again (the page stages the mode for that start
// with PATCH .../launch). Over names a layer above the user's file that still sets another mode.
func (s *service) handleGitSave(w http.ResponseWriter, r *http.Request) {
	var req wire.GitSave
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	g, err := perm.NormalGitMode(req.Mode)
	if err != nil || strings.TrimSpace(req.Mode) == "" {
		reply(w, nil, fail(http.StatusBadRequest, "bad_request", "a git mode is local, fork or github"))
		return
	}
	note := s.commentsNote()
	path := config.UserConfigPath(s.o.Home)
	if err := config.Save(path, map[string]any{"permissions": map[string]any{"git": g}}); err != nil {
		web.Logf(r, "git mode not saved")
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	web.Logf(r, "git mode saved")
	if s.commentsNote() != "" {
		note = ""
	}
	out := wire.GitSaved{OK: true, File: s.display(path), Saved: g, Note: note}
	var tc *tabCtx
	if s.host != nil && s.host.Active() != "" {
		tc, _ = s.tabByID(s.host.Active())
	}
	if cfg, rep, err := s.savedLoad(tc); err == nil {
		if now, nerr := perm.NormalGitMode(cfg.Permissions.Git); nerr == nil && now != g {
			out.Saved = now
			src := sourceOf(rep, "permissions.git")
			if !strings.HasPrefix(src, "env:") {
				src = s.display(src)
			}
			out.Over = "saved, but " + firstNonEmpty(src, "another layer") + " sets permissions.git to " + now + ", and it wins over your file: change or remove it there"
		}
	}
	reply(w, out, nil)
}

// handleModeSave is POST /api/permissions/mode: the permission mode a new session starts in, kept as permissions.mode in the user's
// configuration. bypass and yolo, which ask nothing, are kept only with a confirmation (mode.default:<mode>), as a session's own
// change to them is; a new session then starts in that mode without asking again.
func (s *service) handleModeSave(w http.ResponseWriter, r *http.Request) {
	var req wire.ModeSave
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	m := strings.TrimSpace(req.Mode)
	path := config.UserConfigPath(s.o.Home)
	switch perm.Mode(m) {
	case perm.ModeDefault, perm.ModeAcceptEdits, perm.ModePlan:
	case perm.ModeBypass, perm.ModeYolo:
		scope := "mode.default:" + m
		if r.Header.Get(web.ConfirmHeader) == "" {
			w.Header().Set("X-Confirm-Scope", scope)
			web.ErrorDetail(w, http.StatusPreconditionRequired, "confirm_required", "this action needs a confirmation: obtain an id for the scope and send it as X-Confirm",
				map[string]any{"scope": scope, "reasons": []string{"permission mode " + m, "the default of every new session, kept as permissions.mode in " + s.display(path)}})
			return
		}
		if !s.srv.RequireConfirm(w, r, scope) {
			return
		}
	default:
		reply(w, nil, fail(http.StatusBadRequest, "bad_request", "the default mode is default, accept-edits, plan, bypass or yolo"))
		return
	}
	note := s.commentsNote()
	if err := config.Save(path, map[string]any{"permissions": map[string]any{"mode": m}}); err != nil {
		web.Logf(r, "permission mode not saved")
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	web.Logf(r, "permission mode saved")
	if s.commentsNote() != "" {
		note = ""
	}
	out := wire.GitSaved{OK: true, File: s.display(path), Saved: m, Note: note}
	var tc *tabCtx
	if s.host != nil && s.host.Active() != "" {
		tc, _ = s.tabByID(s.host.Active())
	}
	if cfg, rep, err := s.savedLoad(tc); err == nil && cfg.Permissions.Mode != "" && cfg.Permissions.Mode != m {
		out.Saved = cfg.Permissions.Mode
		src := sourceOf(rep, "permissions.mode")
		if !strings.HasPrefix(src, "env:") {
			src = s.display(src)
		}
		out.Over = "saved, but " + firstNonEmpty(src, "another layer") + " sets permissions.mode to " + cfg.Permissions.Mode + ", and it wins over your file: change or remove it there"
	}
	reply(w, out, nil)
}
