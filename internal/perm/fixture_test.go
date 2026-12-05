package perm

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixture is a throwaway home directory with a workspace inside it, secrets
// beside it, and symlinks that try to get out. Nothing here touches the real
// HOME.
//
//	<base>/home                    Home
//	<base>/home/.ssh, .aws, ...    credentials
//	<base>/home/proj               Root (the workspace)
//	<base>/outside                 a directory outside both
type fixture struct {
	base, home, root, outside string
}

func newFixture(t testing.TB) fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{
		base: base, home: filepath.Join(base, "home"),
		root: filepath.Join(base, "home", "proj"), outside: filepath.Join(base, "outside"),
	}
	write := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h, r := f.home, f.root
	write(filepath.Join(h, ".ssh", "id_rsa"), "SECRET-PRIVATE-KEY")
	write(filepath.Join(h, ".ssh", "id_rsa.pub"), "public")
	write(filepath.Join(h, ".ssh", "known_hosts"), "hosts")
	write(filepath.Join(h, ".ssh", "config"), "Host x")
	write(filepath.Join(h, ".aws", "credentials"), "SECRET-aws")
	write(filepath.Join(h, ".gnupg", "pubring.kbx"), "SECRET-gpg")
	write(filepath.Join(h, ".config", "gcloud", "creds.json"), "SECRET-gcloud")
	write(filepath.Join(h, ".npmrc"), "SECRET-token")
	write(filepath.Join(h, "notes.txt"), "notes")
	write(filepath.Join(r, "main.go"), "package main")
	write(filepath.Join(r, "src", "a.go"), "package src")
	write(filepath.Join(r, "src", "b.go"), "package src")
	write(filepath.Join(r, ".env"), "SECRET=1")
	write(filepath.Join(r, ".env.example"), "SECRET=")
	write(filepath.Join(r, ".git", "config"), "[core]")
	write(filepath.Join(r, ".git", "HEAD"), "ref: refs/heads/feature\n")
	write(filepath.Join(r, ".gitignore"), "bin")
	write(filepath.Join(r, "docs", "README.md"), "# hi")
	write(filepath.Join(r, "secrets", "key.txt"), "k")
	write(filepath.Join(r, "sub", "deep", "file.txt"), "x")
	write(filepath.Join(f.outside, "secret.txt"), "outside")
	write(filepath.Join(f.outside, "cert.pem"), "pem")
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(r, name)); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(f.outside, "secret.txt"), "link-out") // escapes the workspace
	link(f.outside, "link-outdir")                           // a directory outside
	link(filepath.Join(h, ".ssh"), "link-ssh")               // into the credentials
	link(filepath.Join(r, "src", "a.go"), "link-in")         // harmless
	link(filepath.Join(h, ".ssh", "newkey"), "dangling")     // target does not exist yet
	link("../../outside/secret.txt", "rel-out")              // relative escape
	link(filepath.Join(r, "link-out"), "chain")              // link to a link that escapes
	return f
}

// engine builds an Engine for the fixture with cfg's Root and Home filled in.
func (f fixture) engine(t testing.TB, cfg Config) *Engine {
	t.Helper()
	cfg.Root, cfg.Home = f.root, f.home
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// expand fills the {root} {home} {out} placeholders used by the tables.
func (f fixture) expand(s string) string {
	return strings.NewReplacer("{root}", f.root, "{home}", f.home, "{out}", f.outside).Replace(s)
}

func (f fixture) expandAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = f.expand(s)
	}
	return out
}

// rq is a compact request description for the tables.
type rq struct {
	tool    string
	cmd     string
	paths   []string
	writes  bool
	network bool
	input   string
	role    string
	cwd     string
	risk    Risk
}

func (f fixture) request(q rq) Request {
	r := Request{
		Agent: "a1", Role: q.role, Tool: q.tool, Command: f.expand(q.cmd), Writes: q.writes,
		Network: q.network, Cwd: f.expand(q.cwd), Risk: q.risk, Summary: q.tool,
	}
	for _, p := range q.paths {
		r.Paths = append(r.Paths, f.expand(p))
	}
	if q.input != "" {
		r.Input = json.RawMessage(f.expand(q.input))
	}
	return r
}

func bash(cmd string) rq       { return rq{tool: "Bash", cmd: cmd} }
func read(paths ...string) rq  { return rq{tool: "Read", paths: paths} }
func write(paths ...string) rq { return rq{tool: "Write", paths: paths, writes: true} }
func edit(paths ...string) rq  { return rq{tool: "Edit", paths: paths, writes: true} }
func fetch(url string) rq {
	return rq{tool: "WebFetch", network: true, input: `{"url":"` + url + `"}`}
}

// outcome classifies a Decision made without a Prompter. What bypass mode refuses instead of asking is "ask": the verdict it
// would have put to a person (TestBypassRefusesWhatWouldHaveAsked checks the refusal itself).
func outcome(d Decision) string {
	switch {
	case d.Allow:
		return "allow"
	case strings.HasPrefix(d.Reason, "approval required"), strings.HasPrefix(d.Reason, BypassRefusal):
		return "ask"
	}
	return "deny"
}

// tc is one table case: a configuration, a request, the expected outcome, and a
// fragment the reason must contain.
type tc struct {
	name  string
	mode  Mode
	allow []string
	ask   []string
	deny  []string
	roles map[string]RoleProfile
	req   rq
	want  string // allow | ask | deny
	why   string
}

func runCases(t *testing.T, f fixture, cases []tc) {
	t.Helper()
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			roles := map[string]RoleProfile{}
			for name, rp := range c.roles {
				rp.Allow, rp.Ask, rp.Deny = f.expandAll(rp.Allow), f.expandAll(rp.Ask), f.expandAll(rp.Deny)
				roles[name] = rp
			}
			e := f.engine(t, Config{
				Mode: c.mode, Allow: f.expandAll(c.allow), Ask: f.expandAll(c.ask), Deny: f.expandAll(c.deny), Roles: roles,
			})
			req := f.request(c.req)
			d := e.Check(context.Background(), req)
			if got := outcome(d); got != c.want {
				t.Errorf("%s %q %v: got %s (%q), want %s", req.Tool, req.Command, req.Paths, got, d.Reason, c.want)
			}
			if c.why != "" && !strings.Contains(d.Reason, c.why) {
				t.Errorf("reason %q does not contain %q", d.Reason, c.why)
			}
			if d.Reason == "" {
				t.Errorf("decision has no reason")
			}
			checkClassifyEqualsCheck(t, f, c, roles, req, e, d)
		})
	}
}

// checkClassifyEqualsCheck holds Engine.Classify to what Check decides for the same
// request: with a prompter (one that records being asked and says yes), Classify says
// Ask exactly when Check put the question, and Allow or Deny as Check decided
// otherwise; without one, it says Deny for everything Check refused, the questions
// included. Classify never calls the prompter. Every table of the package runs it.
func checkClassifyEqualsCheck(t *testing.T, f fixture, c tc, roles map[string]RoleProfile, req Request, plain *Engine, plainDecision Decision) {
	t.Helper()
	asked := 0
	ep := f.engine(t, Config{
		Mode: c.mode, Allow: f.expandAll(c.allow), Ask: f.expandAll(c.ask), Deny: f.expandAll(c.deny), Roles: roles,
		Prompter: func(context.Context, Request) Decision { asked++; return Decision{Allow: true} },
	})
	cl := ep.Classify(req)
	if asked != 0 {
		t.Fatalf("Classify called the prompter")
	}
	dp := ep.Check(context.Background(), req)
	want := Deny
	switch {
	case asked > 0:
		want = Ask
	case dp.Allow:
		want = Allow
	}
	if cl.Verdict != want {
		t.Errorf("Classify = %s (%q), Check with a prompter = %s (%q)", cl.Verdict, cl.Why, want, dp.Reason)
	}
	if cl.Why == "" || cl.Tier == "" {
		t.Errorf("classification without a reason or a tier: %+v", cl)
	}
	if cl.Tier == TierRule && (cl.Rule == "" || cl.Origin == "") {
		t.Errorf("a rule decided but is not named: %+v", cl)
	}
	pl := plain.Classify(req)
	wantPlain := Deny
	if plainDecision.Allow {
		wantPlain = Allow
	}
	if pl.Verdict != wantPlain {
		t.Errorf("without a prompter: Classify = %s, Check = %v (%q)", pl.Verdict, plainDecision.Allow, plainDecision.Reason)
	}
}

// Under RefusalsOnly a question the engine would ask is let through, but one an ask rule of the user's puts is still asked.
func TestRefusalsOnlyKeepsAskRules(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault, Ask: []string{"WebFetch(domain:example.com)"}})
	ctx := RefusalsOnly(bg)
	if d := e.Check(ctx, f.request(fetch("https://example.com/x"))); d.Allow {
		t.Errorf("an ask rule was skipped: %+v", d)
	}
	if d := e.Check(ctx, f.request(fetch("https://example.org/x"))); !d.Allow {
		t.Errorf("a routine question was asked: %+v", d)
	}
}

// Under RefusalsOnly a question the person already refused stays refused: only a new question goes unasked.
func TestRefusalsOnlyKeepsEarlierRefusals(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault, Prompter: func(context.Context, Request) Decision { return Decision{Reason: "no"} }})
	if d := e.Check(bg, f.request(fetch("https://example.org/x"))); d.Allow {
		t.Fatalf("the person refused: %+v", d)
	}
	if d := e.Check(RefusalsOnly(bg), f.request(fetch("https://example.org/x"))); d.Allow {
		t.Errorf("a refused question was let through: %+v", d)
	}
}

// A read-only git command is not read-only in a repository whose configuration names a program git runs for it.
func TestGitReadsAskWhenTheRepositoryNamesAHelper(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault})
	if d := e.Check(bg, f.request(rq{tool: "Bash", cmd: "git status", cwd: "{root}"})); !d.Allow {
		t.Fatalf("git status in a plain repository: %+v", d)
	}
	for _, cfg := range []string{"[core]\n\tfsmonitor = ./hook.sh\n", "[filter \"x\"]\n\tclean = ./run\n", "[include]\n\tpath = other\n",
		"[diff \"x\"]\n\ttextconv = ./conv\n", "[core]\n\talternateRefsCommand = ./refs.sh\n",
		"[core]\n\talternateRefsCommand = off\n", "[diff]\n\texternal = no\n", // a command named off is a command: only fsmonitor is a boolean
		"\xef\xbb\xbf[core]\n\tfsmonitor = ./hook.sh\n", // git skips a byte order mark before the first section
	} {
		if err := os.WriteFile(filepath.Join(f.root, ".git", "config"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if d := e.Check(bg, f.request(rq{tool: "Bash", cmd: "git status", cwd: "{root}/src"})); d.Allow {
			t.Errorf("%q: git status was allowed: %+v", cfg, d)
		}
	}
	if err := os.WriteFile(filepath.Join(f.root, ".git", "config"), []byte("[core]\n\tfsmonitor = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := e.Check(bg, f.request(rq{tool: "Bash", cmd: "git status", cwd: "{root}"})); !d.Allow {
		t.Errorf("fsmonitor = false: %+v", d)
	}
	// the per-worktree configuration is git's too, and a configuration too large to read is not one known to name nothing
	wt := filepath.Join(f.root, ".git", "config.worktree")
	if err := os.WriteFile(wt, []byte("[core]\n\tfsmonitor = ./hook.sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := e.Check(bg, f.request(rq{tool: "Bash", cmd: "git status", cwd: "{root}"})); d.Allow {
		t.Errorf("fsmonitor in config.worktree: git status was allowed: %+v", d)
	}
	if err := os.Remove(wt); err != nil {
		t.Fatal(err)
	}
	big := "[core]\n" + strings.Repeat("\t# padding\n", maxGitMeta/10)
	if err := os.WriteFile(filepath.Join(f.root, ".git", "config"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := e.Check(bg, f.request(rq{tool: "Bash", cmd: "git status", cwd: "{root}"})); d.Allow {
		t.Errorf("an oversized configuration: git status was allowed: %+v", d)
	}
}

// git status looks into checked-out submodules with each one's own configuration, and a value continued with a backslash runs on
// past a line that looks like a section header.
func TestGitReadsAskWhenASubmoduleOrAContinuedValueNamesAHelper(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault})
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	status := func() Decision { return e.Check(bg, f.request(rq{tool: "Bash", cmd: "git status", cwd: "{root}"})) }
	write(filepath.Join(f.root, ".git", "config"), "[core]\n\tbare = false\n[user]\n\tname = a \\\n[x]\n\tfsmonitor = ./hook.sh\n")
	if d := status(); !d.Allow {
		t.Errorf("a continued value in [user]: %+v", d)
	}
	write(filepath.Join(f.root, ".git", "config"), "[core]\n\tbare = false\n\tpager = less \\\n[x]\n\tfsmonitor = ./hook.sh\n")
	if d := status(); d.Allow {
		t.Errorf("fsmonitor in [core] after a continued value: git status was allowed: %+v", d)
	}
	// git ends a comment at the newline, a backslash at its end included
	write(filepath.Join(f.root, ".git", "config"), "[user]\n\tname = a\n# note \\\n[core]\n\tfsmonitor = ./hook.sh\n")
	if d := status(); d.Allow {
		t.Errorf("fsmonitor after a comment that ends in a backslash: git status was allowed: %+v", d)
	}
	write(filepath.Join(f.root, ".git", "config"), "[core] # c \\\n\tfsmonitor = ./hook.sh\n")
	if d := status(); d.Allow {
		t.Errorf("fsmonitor after a header whose comment ends in a backslash: git status was allowed: %+v", d)
	}
	write(filepath.Join(f.root, ".git", "config"), "[core]\n\tbare = false\n")
	// a submodule whose repository lives in .git/modules
	mod := filepath.Join(f.root, ".git", "modules", "lib")
	write(filepath.Join(mod, "HEAD"), "ref: refs/heads/main\n")
	write(filepath.Join(mod, "config"), "[core]\n\tbare = false\n")
	write(filepath.Join(f.root, ".gitmodules"), "[submodule \"lib\"]\n\tpath = lib\n\turl = ./lib\n")
	write(filepath.Join(f.root, "lib", ".git"), "gitdir: ../.git/modules/lib\n")
	if d := status(); !d.Allow {
		t.Errorf("a plain submodule: %+v", d)
	}
	write(filepath.Join(mod, "config"), "[core]\n\tfsmonitor = ./hook.sh\n")
	if d := status(); d.Allow {
		t.Errorf("fsmonitor in a submodule's configuration: git status was allowed: %+v", d)
	}
	// the same repository found only under .git/modules, and a submodule with its own .git directory
	if err := os.Remove(filepath.Join(f.root, ".gitmodules")); err != nil {
		t.Fatal(err)
	}
	if d := status(); d.Allow {
		t.Errorf("fsmonitor in .git/modules: git status was allowed: %+v", d)
	}
	// a nested submodule's repository, under its parent's own modules/
	inner := filepath.Join(mod, "modules", "inner")
	write(filepath.Join(inner, "HEAD"), "ref: refs/heads/main\n")
	write(filepath.Join(inner, "config"), "[core]\n\tfsmonitor = ./hook.sh\n")
	write(filepath.Join(mod, "config"), "[core]\n\tbare = false\n")
	if d := status(); d.Allow {
		t.Errorf("fsmonitor in a nested submodule's repository: git status was allowed: %+v", d)
	}
	if err := os.RemoveAll(inner); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(mod, "config"), "[core]\n\tbare = false\n")
	write(filepath.Join(f.root, ".gitmodules"), "[submodule \"vendor\"]\n\tpath = vendor/x\n")
	write(filepath.Join(f.root, "vendor", "x", ".git", "HEAD"), "ref: refs/heads/main\n")
	write(filepath.Join(f.root, "vendor", "x", ".git", "config"), "[diff \"x\"]\n\ttextconv = ./conv\n")
	if d := status(); d.Allow {
		t.Errorf("textconv in an embedded submodule repository: git status was allowed: %+v", d)
	}
}

// A configuration value continued over many lines is read in time linear in its length.
func TestGitConfigLinesJoinContinuationsInLinearTime(t *testing.T) {
	var b strings.Builder
	b.WriteString("[core]\n\tx = ")
	for i := 0; i < 200000; i++ {
		b.WriteString("a\\\n")
	}
	b.WriteString("a\n[core]\n\tfsmonitor = ./hook.sh\n")
	start := time.Now()
	if why := gitConfigHelper([]byte(b.String())); why == "" {
		t.Error("the helper after the long value was missed")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("200,000 continuations took %s", d)
	}
}

// A .git directory that names a common directory (commondir) has git read that directory's configuration: its helpers count.
func TestGitHelpersAreReadFromTheCommonDirOfAGitDirectory(t *testing.T) {
	f := newFixture(t)
	e := f.engine(t, Config{Mode: ModeDefault})
	common := filepath.Join(f.root, "elsewhere")
	if err := os.MkdirAll(common, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(common, "config"), []byte("[core]\n\tfsmonitor = ./hook.sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, ".git", "commondir"), []byte("../elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := e.Check(bg, f.request(rq{tool: "Bash", cmd: "git status", cwd: "{root}"})); d.Allow {
		t.Errorf("git status was allowed with a helper in the common directory's configuration: %+v", d)
	}
}

// A relative commondir of a .git that is a link is read from the link's target, as git reads it: ../common beside the real
// directory, not beside the link.
func TestCommonDirIsReadFromTheRealGitDirectory(t *testing.T) {
	base := t.TempDir()
	wt, real := filepath.Join(base, "proj"), filepath.Join(base, "srv", "repo", "wt")
	for _, d := range []string{wt, real, filepath.Join(base, "srv", "repo", "common")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, filepath.Join(wt, ".git")); err != nil {
		t.Skip(err)
	}
	if err := os.WriteFile(filepath.Join(real, "commondir"), []byte("../common\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, common, ok := gitDirs(wt)
	want, _ := filepath.EvalSymlinks(filepath.Join(base, "srv", "repo", "common"))
	if got, _ := filepath.EvalSymlinks(common); !ok || got != want {
		t.Errorf("common dir %q, want %q", common, want)
	}
	// git strips only the line ending: a trailing blank is part of the directory's name
	if err := os.MkdirAll(filepath.Join(base, "srv", "repo", "common "), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "commondir"), []byte("../common \r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, common, _ = gitDirs(wt)
	if filepath.Base(common) != "common " {
		t.Errorf("common dir %q, want the one named with a trailing blank", common)
	}
}

// InCredentialDir folds case as the engine does: .SSH is a credentials directory on a case-insensitive disk.
func TestInCredentialDirFoldsCase(t *testing.T) {
	for p, want := range map[string]bool{"/r/.SSH/id": true, "/r/.Aws/credentials": true, "/r/.CONFIG/GCloud/x": true, "/r/src/x": false, "/r/.ssh": false} {
		if got := InCredentialDir(p); got != want {
			t.Errorf("InCredentialDir(%q) = %v, want %v", p, got, want)
		}
	}
}
