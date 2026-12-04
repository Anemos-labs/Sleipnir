package main

// The hidden --fixture backend of `sleipnir web`: tabs whose model is internal/provider/mock with a script, in projects made in a
// scratch directory, so that the whole harness runs end to end with a model that does the same thing every time. It reproduces the
// sessions of the reference page (internal/web/uidev/mock) closely enough for the parity screenshots and the end-to-end tests:
//
//	shop    the main agent under a standing goal with a plan: three read-only scouts survey, then the catalogue, the cart, the
//	        web handlers and the smoke tests are built by children in worktrees of their own, merged into the project as each
//	        finishes, and a read-only reviewer checks the result; the web child asks to run `npm install --save-dev vitest` (a
//	        question); the cart child meets a provider cache outage (a cache break).
//	orders  the main agent alone in accept-edits mode: one turn that edits two files and runs the tests.
//	docs    two documentation children whose questions nobody answers in time (an ask timeout): a refused command.
//	fanout  the main agent starts twelve children, two of which start three of their own: the agents views at scale.
//	outage  the main agent alone, whose provider answers 503 for about two minutes and then works.
//	browser the main agent opens the project's dev server (a page this process serves on 127.0.0.1) in the session's browser,
//	        looks at it at desktop and phone sizes and reads it: the Browser tab of the side panel shows the page. It needs a
//	        Chrome or Chromium (tools.browser_path, SLEIPNIR_TOOLS_BROWSER_PATH, or one in the usual places).
//	all     shop, orders and docs as tabs.
//
// Nothing reaches the network: the provider is a loopback server of this process, and the `npm` the frontend runs is a script of
// the fixture. The flag requires a state directory of its own (SLEIPNIR_HOME), never the person's; the projects are made in the
// temporary directory and removed when the server stops.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/provider/openaichat"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// fixtureNames are the fixtures --fixture takes.
var fixtureNames = []string{"shop", "orders", "docs", "fanout", "outage", "browser", "all"}

// fixtureAllowed refuses a fixture outside a scratch state directory, an unknown name, or an address that is not loopback.
func fixtureAllowed(name, addr string) error {
	known := false
	for _, n := range fixtureNames {
		known = known || n == name
	}
	if !known {
		return fmt.Errorf("--fixture is one of %s, got %q", strings.Join(fixtureNames, ", "), name)
	}
	home := os.Getenv("SLEIPNIR_HOME")
	if home == "" {
		return errors.New("--fixture needs SLEIPNIR_HOME set to a scratch state directory")
	}
	if uh, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == filepath.Join(uh, ".sleipnir") {
		return errors.New("--fixture refuses the real state directory: set SLEIPNIR_HOME to a scratch directory")
	}
	if host, _, err := splitHostPort(addr); err != nil || !(host == "127.0.0.1" || host == "localhost" || host == "::1") {
		return errors.New("--fixture serves on a loopback address only (--addr 127.0.0.1:0)")
	}
	return nil
}

// splitHostPort is net.SplitHostPort without brackets in the host.
func splitHostPort(addr string) (string, string, error) {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return "", "", errors.New("no port")
	}
	return strings.Trim(addr[:i], "[]"), addr[i+1:], nil
}

// fixtureScenario is one tab of a fixture.
type fixtureScenario struct {
	name    string
	project string
	base    session.Options
	args    []string
	goal    string // a standing goal set once the session has started
	message string // a first message sent once the session has started
	askFor  time.Duration
}

// webFixture is the running fixture: its mock providers and its scenarios.
type webFixture struct {
	dir       string
	servers   []*httptest.Server
	scenarios []fixtureScenario
}

// fixtureModel is the model of the fixtures: round prices, a cache that behaves like OpenAI's.
func fixtureModel() cost.Model {
	return cost.Model{ID: "mock-1", ContextTokens: 1_000_000, MaxOutput: 8192, Cache: cost.OpenAICacheModel(),
		Price: cost.Price{InputPerM: 0.50, OutputPerM: 2.00, CacheReadPerM: 0.125, CacheWrite5mPerM: 0.50, CacheWrite1hPerM: 0.50}}
}

// newWebFixture makes the projects and the mock providers of a fixture.
func newWebFixture(ctx context.Context, name string) (*webFixture, error) {
	// The projects are made in the temporary directory: the state directory is a protected path (writes there always ask).
	dir, err := os.MkdirTemp("", "sleipnir-fixture-")
	if err != nil {
		return nil, err
	}
	fx := &webFixture{dir: dir}
	names := []string{name}
	if name == "all" {
		names = []string{"shop", "orders", "docs"}
	}
	for _, n := range names {
		var sc fixtureScenario
		var err error
		switch n {
		case "shop":
			sc, err = fx.shop()
		case "orders":
			sc, err = fx.orders()
		case "docs":
			sc, err = fx.docs()
		case "fanout":
			sc, err = fx.fanout()
		case "outage":
			sc, err = fx.outage()
		case "browser":
			sc, err = fx.browser()
		}
		if err != nil {
			fx.close()
			return nil, fmt.Errorf("--fixture %s: %w", n, err)
		}
		fx.scenarios = append(fx.scenarios, sc)
	}
	return fx, nil
}

// serve starts a mock provider with a responder and returns the session options that use it.
func (fx *webFixture) serve(project string, r mock.Responder, srvOut **mock.Server) session.Options {
	m := fixtureModel()
	srv := mock.New(mock.Config{Engine: mock.EngineConfig{BlockTokens: 16, MinCacheTokens: 64}, Price: m.Price,
		FirstToken: 120 * time.Millisecond, DecodePer: 2 * time.Millisecond}, r)
	if srvOut != nil {
		*srvOut = srv
	}
	ts := srv.Start()
	fx.servers = append(fx.servers, ts)
	prof := openaichat.DefaultProfile("mock", ts.URL)
	client := openaichat.New(openaichat.Config{Name: "mock", BaseURL: ts.URL, Profile: &prof, Options: openaichat.Options{SessionHeader: true, CacheKeyBody: true}})
	cfg := config.Defaults()
	bin := filepath.Join(fx.dir, "bin")
	env := append([]string{}, os.Environ()...)
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + bin + string(os.PathListSeparator) + strings.TrimPrefix(kv, "PATH=")
		}
	}
	return session.Options{Provider: client, ModelInfo: &m, Model: m.ID, Config: cfg, Root: project, Cwd: project,
		NoWeb: true, Offline: true, NoMCP: true, TrustProject: true, ShellEnv: env}
}

// start opens the fixture's tabs and gives each its first goal or message.
func (fx *webFixture) start(h *webHostImpl) {
	for _, sc := range fx.scenarios {
		t, err := h.addTab(sc.name, sc.project, sc.base)
		if err != nil {
			h.logf("fixture %s: %v", sc.name, err)
			continue
		}
		sc := sc
		h.track(func() {
			if err := t.startGen(startSpec{args: sc.args, name: sc.name, goalText: sc.goal}); err != nil {
				h.logf("fixture %s did not start: %s", sc.name, clip(err.Error(), 400))
				return
			}
			if sc.message != "" {
				_, _ = t.Send(h.ctx, wire.MessageRequest{Text: sc.message})
			}
		})
	}
}

// close stops the fixture's providers and removes its projects.
func (fx *webFixture) close() {
	for _, ts := range fx.servers {
		ts.CloseClientConnections()
		ts.Close()
	}
	fx.servers = nil
	if fx.dir != "" {
		_ = os.RemoveAll(fx.dir)
	}
}

// writeProject writes files under root (and makes it a git repository with one commit when git is set).
func writeProject(root string, files map[string]string, git bool) error {
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".sh") || strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			return err
		}
	}
	if !git {
		return nil
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-qm", "the project as it was"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=Sleipnir fixture", "-c", "user.email=fixture@sleipnir.invalid", "-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// fixtureCall is a mock tool call with JSON arguments.
func fixtureCall(id, name string, args any) mock.ToolCall {
	b, _ := json.Marshal(args)
	return mock.ToolCall{ID: id, Name: name, Args: string(b)}
}

// fixtureChild reads which child agent asks, as its assignment names it ("You are web-1, started by main ...").
var fixtureChild = regexp.MustCompile(`You are ([a-z0-9][a-z0-9-]*), started by `)

// whoIs is the child agent a call is from, "" for the main agent.
func whoIs(c *mock.Call) string {
	if m := fixtureChild.FindStringSubmatch(c.System); m != nil {
		return m[1]
	}
	for _, msg := range c.Messages {
		if m := fixtureChild.FindStringSubmatch(msg.Content); m != nil {
			return m[1]
		}
	}
	return ""
}

// fixtureSpawn is a call of the agent tool that starts a child.
func fixtureSpawn(id, name, work, prompt string) mock.ToolCall {
	// A scripted child is told apart by its first message, so it starts fresh: a forked one would begin with its parent's.
	return fixtureCall(id, "agent", map[string]any{"action": "spawn", "name": name, "work": work, "prompt": prompt, "context": "fresh"})
}

// fixtureWait is a call of the agent tool that waits for every child of the caller.
func fixtureWait(id string) mock.ToolCall {
	return fixtureCall(id, "agent", map[string]any{"action": "wait", "timeout_sec": 600})
}

// stillWaiting reports whether the newest tool result of a call is a wait that ran out before the children were done: the
// script then waits again rather than counting a step.
func stillWaiting(c *mock.Call) bool {
	if len(c.Messages) == 0 {
		return false
	}
	m := c.Messages[len(c.Messages)-1]
	return m.Role == "tool" && strings.Contains(m.Content, "Stopped waiting after")
}

// isJudge reports whether a call is the standing goal's judge.
func isJudge(c *mock.Call) bool {
	return strings.Contains(c.System, "You judge whether a coding agent")
}

// isCompactor reports whether a call asks for a compaction patch.
func isCompactor(c *mock.Call) bool { return strings.Contains(c.LastUser(), "<compactor-task>") }

// steps counts the requests of each agent of a script.
type steps struct {
	mu    sync.Mutex
	n     map[string]int
	marks map[string]bool
}

// next returns the agent's step and counts it.
func (s *steps) next(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.n == nil {
		s.n, s.marks = map[string]int{}, map[string]bool{}
	}
	n := s.n[id]
	s.n[id]++
	return n
}

// again makes the agent's next request the same step.
func (s *steps) again(id string) {
	s.mu.Lock()
	s.n[id]--
	s.mu.Unlock()
}

// mark records a milestone; marked reads it.
func (s *steps) mark(name string) {
	s.mu.Lock()
	if s.marks == nil {
		s.n, s.marks = map[string]int{}, map[string]bool{}
	}
	s.marks[name] = true
	s.mu.Unlock()
}

// marked reports whether a milestone was recorded.
func (s *steps) marked(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.marks[name]
}

// begun reports whether an agent has made a request.
func (s *steps) begun(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n[id] > 0
}

// judgeDone is the judge's verdict once the work is done.
var judgeDone = mock.Reply{Text: `{"verdict":"done","reason":"every step of the plan has evidence: the pieces were merged and the checks passed","left":[]}`}

// ---- shop ----------------------------------------------------------------------------------------------------------------------

// shopFiles is the shop project of the fixture.
var shopFiles = map[string]string{
	"AGENTS.md":       "# Shop\n\nMoney is integer cents. One DefaultPort, in shop/catalogue. Every Go file starts with its package clause.\n",
	"docs/api.md":     "# API\n\nGET /items?limit&after lists items; POST /cart/lines adds a line; GET /cart/total is integer cents.\n",
	"docs/design.md":  "# Design\n\nCursor paging by the last id. One rounding, at the end of a total. Handlers keep no rules of their own.\n",
	"data/items.json": "[{\"id\":\"sku-001\",\"name\":\"mug\",\"price_cents\":1200},{\"id\":\"sku-002\",\"name\":\"tee\",\"price_cents\":2500}]\n",
	"verify.sh":       "#!/bin/sh\n# the shop's checks: every Go file starts with its package clause\nfor f in $(find . -name '*.go' -not -path './.git/*'); do head -1 \"$f\" | grep -q '^package ' || { echo \"$f: no package clause\"; exit 1; }; done\necho ok\n",
	"checks.sh":       "#!/bin/sh\necho 'cart: 3 checks passed'\n",
	"bin/npm":         "#!/bin/sh\necho 'added 1 package, and audited 2 packages in 1s'\n",
	".gitignore":      "bin/\n",
}

// shop makes the shop scenario.
func (fx *webFixture) shop() (fixtureScenario, error) {
	project := filepath.Join(fx.dir, "shop")
	files := map[string]string{}
	for k, v := range shopFiles {
		if !strings.HasPrefix(k, "bin/") {
			files[k] = v
		}
	}
	if err := writeProject(project, files, true); err != nil {
		return fixtureScenario{}, err
	}
	if err := writeProject(fx.dir, map[string]string{"bin/npm": shopFiles["bin/npm"]}, false); err != nil {
		return fixtureScenario{}, err
	}
	sc := &shopFixture{}
	base := fx.serve(project, sc.respond, &sc.srv)
	return fixtureScenario{
		name: "shop", project: project, base: base,
		args: []string{"--cwd", project, "--mode", "accept-edits",
			"--allow", "Bash(sh verify.sh)", "--allow", "Bash(sh checks.sh)", "--allow", "Bash(sleep:*)"},
		goal: "Build the shop: a catalogue with paging, a cart that totals in whole cents, the web handlers for both, and smoke tests",
	}, nil
}

// shopFixture is the model of the shop session.
type shopFixture struct {
	steps
	srv *mock.Server
}

// respond is the model of every agent of the shop session, and its judge.
func (f *shopFixture) respond(c *mock.Call) mock.Reply {
	switch {
	case isJudge(c):
		return judgeDone
	case isCompactor(c):
		return mock.Reply{Text: `{"keep_from":"t1","spine":[],"mask":[],"notes":[],"promote":[]}`}
	}
	id := whoIs(c)
	if stillWaiting(c) {
		return mock.Reply{Text: "Waiting for the rest.", ToolCalls: []mock.ToolCall{fixtureWait(fmt.Sprintf("again%d", f.next(id+"/again")))}}
	}
	n := f.next(firstNonEmpty(id, session.RootAgent))
	switch {
	case id == "":
		return f.main(n)
	case strings.HasPrefix(id, "scout-"):
		return f.scout(id, n)
	case strings.HasPrefix(id, "catalogue-"):
		return f.catalogue(n)
	case strings.HasPrefix(id, "cart-"):
		return f.cart(n)
	case strings.HasPrefix(id, "web-"):
		return f.web(n)
	case strings.HasPrefix(id, "smoke-"):
		return f.tester(n)
	case strings.HasPrefix(id, "review-"):
		return f.reviewer(n)
	}
	return mock.Reply{Text: "nothing to do"}
}

// shopPlan is the plan of the shop goal, with the state of each step at the main agent's step n.
func shopPlan(n int) mock.ToolCall {
	steps := []string{"Survey the API, the data and the design rules", "Catalogue endpoint with cursor paging", "Cart with a total in whole cents",
		"Web handlers for the catalogue and the cart", "Smoke tests", "Review the merged result against AGENTS.md"}
	items := make([]map[string]string, len(steps))
	for i, s := range steps {
		st := "pending"
		switch {
		case n == 0 && i == 0, n == 1 && i >= 1 && i <= 4, n == 2 && i == 5:
			st = "doing"
		case n == 1 && i == 0, n == 2 && i < 5, n >= 3:
			st = "done"
		}
		items[i] = map[string]string{"step": s, "status": st}
	}
	return fixtureCall(fmt.Sprintf("p%d", n), "plan", map[string]any{"items": items})
}

// main plans, has three scouts survey, has four children build and a reviewer check, and reports.
func (f *shopFixture) main(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "Three scouts map the API, the data and the design rules first; the building waits for what they find.", ToolCalls: []mock.ToolCall{
			shopPlan(0),
			fixtureSpawn("s1", "scout-api", "research", "Read docs/api.md and report the endpoints and their shapes."),
			fixtureSpawn("s2", "scout-data", "research", "Read data/items.json and report the fields and units."),
			fixtureSpawn("s3", "scout-design", "research", "Read docs/design.md and report the rules a change must keep."),
			fixtureWait("w1")}}
	case 1:
		return mock.Reply{Text: "The surveys agree. Four children build in worktrees of their own; each piece is merged as it finishes.", ToolCalls: []mock.ToolCall{
			shopPlan(1),
			fixtureSpawn("b1", "catalogue", "code", "Write shop/catalogue: GET /items with cursor paging, and the one DefaultPort. Run sh verify.sh."),
			fixtureSpawn("b2", "cart", "code", "Write shop/cart: lines, and a total in whole cents. Run sh checks.sh and sh verify.sh."),
			fixtureSpawn("b3", "web", "code", "Write shop/web: the handlers for the catalogue and the cart, as docs/api.md says. Run sh verify.sh."),
			fixtureSpawn("b4", "smoke", "test", "Write tests/smoke.sh: fill a cart and read the total. Run sh verify.sh."),
			fixtureWait("w2")}}
	case 2:
		f.mark("pieces merged")
		return mock.Reply{Text: "The four pieces are merged. A reviewer reads the result against AGENTS.md.", ToolCalls: []mock.ToolCall{
			shopPlan(2),
			fixtureSpawn("r1", "review", "review", "Check the merged shop against AGENTS.md and run sh verify.sh; report what breaks a rule."),
			fixtureWait("w3")}}
	case 3:
		return mock.Reply{Text: "Reviewed.", ToolCalls: []mock.ToolCall{shopPlan(3)}}
	}
	return mock.Reply{Text: "Done: the catalogue pages by a stable cursor, the cart totals in whole cents, the web handlers serve both, and the smoke tests pass on the merged result."}
}

// scout reads its document and reports.
func (f *shopFixture) scout(id string, n int) mock.Reply {
	read := map[string]string{"scout-api": "docs/api.md", "scout-data": "data/items.json", "scout-design": "docs/design.md"}[strings.TrimSuffix(id, "-1")]
	if n == 0 {
		return mock.Reply{Text: "Reading what the survey is about.", ToolCalls: []mock.ToolCall{fixtureCall("r0", "read", map[string]any{"path": read})}}
	}
	return mock.Reply{Text: "Read " + read + ": the rules are in it, and nothing in it contradicts the others."}
}

// catalogue writes the catalogue and runs the checks.
func (f *shopFixture) catalogue(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "Reading the API and the items first.", ToolCalls: []mock.ToolCall{fixtureCall("r1", "read", map[string]any{"path": "docs/api.md"}), fixtureCall("r2", "read", map[string]any{"path": "data/items.json"})}}
	case 1:
		return mock.Reply{Text: "The catalogue, with the one DefaultPort.", ToolCalls: []mock.ToolCall{
			fixtureCall("w1", "write", map[string]any{"path": "shop/catalogue/items.go", "content": "package catalogue\n\n// DefaultPort is the shop's one port.\nconst DefaultPort = 8080\n"})}}
	case 2:
		return mock.Reply{Text: "The checks.", ToolCalls: []mock.ToolCall{fixtureCall("v1", "bash", map[string]any{"command": "sh verify.sh"})}}
	}
	return mock.Reply{Text: "The catalogue: GET /items with cursor paging and the one DefaultPort in shop/catalogue/items.go; sh verify.sh passes."}
}

// cart meets a cache outage of the provider: its next requests find nothing of the prefix they were promised.
func (f *shopFixture) cart(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "The rules for totals first.", ToolCalls: []mock.ToolCall{fixtureCall("r1", "read", map[string]any{"path": "docs/design.md"})}}
	case 1:
		return mock.Reply{Text: "The cart.", ToolCalls: []mock.ToolCall{fixtureCall("w1", "write", map[string]any{"path": "shop/cart/cart.go", "content": "package cart\n\n// Total is the sum of the lines in whole cents.\nfunc Total(lines []int) int {\n\tt := 0\n\tfor _, l := range lines {\n\t\tt += l\n\t}\n\treturn t\n}\n"})}}
	case 2:
		if f.srv != nil {
			f.srv.CacheOutage(3 * time.Second)
		}
		return mock.Reply{Text: "The cart's checks.", ToolCalls: []mock.ToolCall{fixtureCall("c1", "bash", map[string]any{"command": "sh checks.sh"})}}
	case 3:
		return mock.Reply{Text: "And the shop's.", ToolCalls: []mock.ToolCall{fixtureCall("c2", "bash", map[string]any{"command": "sh verify.sh"})}}
	}
	return mock.Reply{Text: "The cart: lines and a total in whole cents in shop/cart/cart.go; sh checks.sh and sh verify.sh pass."}
}

// web asks to install a test runner: the question of the fixture.
func (f *shopFixture) web(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "The handlers follow the API document.", ToolCalls: []mock.ToolCall{fixtureCall("r1", "read", map[string]any{"path": "docs/api.md"})}}
	case 1:
		return mock.Reply{Text: "The handlers need a test runner.", ToolCalls: []mock.ToolCall{fixtureCall("n1", "bash", map[string]any{"command": "npm install --save-dev vitest"})}}
	case 2:
		return mock.Reply{Text: "The handlers.", ToolCalls: []mock.ToolCall{fixtureCall("w1", "write", map[string]any{"path": "shop/web/handlers.go", "content": "package web\n\n// Routes lists the handlers of the shop.\nvar Routes = []string{\"/items\", \"/cart/lines\", \"/cart/total\"}\n"})}}
	case 3:
		return mock.Reply{Text: "The checks.", ToolCalls: []mock.ToolCall{fixtureCall("v1", "bash", map[string]any{"command": "sh verify.sh"})}}
	}
	return mock.Reply{Text: "The web handlers in shop/web/handlers.go, with vitest installed for their tests; sh verify.sh passes."}
}

// tester writes the smoke script.
func (f *shopFixture) tester(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "The API first.", ToolCalls: []mock.ToolCall{fixtureCall("r1", "read", map[string]any{"path": "docs/api.md"})}}
	case 1:
		return mock.Reply{Text: "The smoke script; I assume one rounding at the end of a total, as docs/design.md says.", ToolCalls: []mock.ToolCall{
			fixtureCall("w1", "write", map[string]any{"path": "tests/smoke.sh", "content": "#!/bin/sh\necho 'smoke: cart total 999'\n"})}}
	case 2:
		return mock.Reply{Text: "The checks.", ToolCalls: []mock.ToolCall{fixtureCall("v1", "bash", map[string]any{"command": "sh verify.sh"})}}
	}
	return mock.Reply{Text: "A smoke script in tests/smoke.sh; it assumes one rounding at the end of a total. sh verify.sh passes."}
}

// reviewer checks the merged result.
func (f *shopFixture) reviewer(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "The conventions I will hold them to.", ToolCalls: []mock.ToolCall{fixtureCall("r0", "read", map[string]any{"path": "AGENTS.md"})}}
	case 1:
		return mock.Reply{Text: "The shop's checks on the merged result.", ToolCalls: []mock.ToolCall{fixtureCall("v1", "bash", map[string]any{"command": "sh verify.sh"})}}
	}
	return mock.Reply{Text: "Reviewed: the conventions hold; sh verify.sh passes on the merged result."}
}

// ---- orders --------------------------------------------------------------------------------------------------------------------

// orders makes the single agent scenario.
func (fx *webFixture) orders() (fixtureScenario, error) {
	project := filepath.Join(fx.dir, "orders-api")
	files := map[string]string{
		"orders/orders.go":      "package orders\n\n// List returns every order.\nfunc List() []int { return []int{1, 2, 3} }\n",
		"orders/orders_test.go": "package orders\n",
		"test.sh":               "#!/bin/sh\necho 'ok  orders  0.01s'\n",
	}
	if err := writeProject(project, files, true); err != nil {
		return fixtureScenario{}, err
	}
	var st steps
	base := fx.serve(project, func(c *mock.Call) mock.Reply {
		if isJudge(c) {
			return judgeDone
		}
		if strings.Contains(c.LastUser(), "<compactor-task>") {
			return mock.Reply{Text: `{"keep_from":"t1","spine":[],"mask":[],"notes":[],"promote":[]}`}
		}
		if c.Messages[len(c.Messages)-1].Role != "tool" && !strings.Contains(c.LastUser(), "pagination") {
			return mock.Reply{Text: "Tell me what to change in the orders API."}
		}
		switch st.next("main") {
		case 0:
			return mock.Reply{Text: "Looking at the orders first.", ToolCalls: []mock.ToolCall{fixtureCall("r1", "read", map[string]any{"path": "orders/orders.go"})}}
		case 1:
			return mock.Reply{Text: "Paging: a page and a size, and a test for the last page.", ToolCalls: []mock.ToolCall{
				fixtureCall("w1", "write", map[string]any{"path": "orders/orders.go", "content": "package orders\n\n// List returns one page of the orders.\nfunc List(page, size int) []int {\n\tall := []int{1, 2, 3}\n\tfrom := page * size\n\tif from >= len(all) {\n\t\treturn nil\n\t}\n\treturn all[from:min(from+size, len(all))]\n}\n"}),
				fixtureCall("w2", "write", map[string]any{"path": "orders/orders_test.go", "content": "package orders\n\nimport \"testing\"\n\n// TestLastPage checks the last page.\nfunc TestLastPage(t *testing.T) {\n\tif got := List(1, 2); len(got) != 1 {\n\t\tt.Fatal(got)\n\t}\n}\n"})}}
		case 2:
			return mock.Reply{Text: "The tests.", ToolCalls: []mock.ToolCall{fixtureCall("b1", "bash", map[string]any{"command": "sh test.sh"})}}
		}
		return mock.Reply{Text: "Done: /orders pages by page and size, and the tests pass."}
	}, nil)
	return fixtureScenario{name: "orders-api", project: project, base: base,
		args:    []string{"--cwd", project, "--mode", "accept-edits", "--allow", "Bash(sh test.sh)"},
		message: "add pagination to /orders"}, nil
}

// outage makes the scenario of a provider that goes away: the first request is answered, then every one fails for a while.
func (fx *webFixture) outage() (fixtureScenario, error) {
	project := filepath.Join(fx.dir, "outage")
	if err := writeProject(project, map[string]string{"README.md": "# A project\n"}, true); err != nil {
		return fixtureScenario{}, err
	}
	var st steps
	base := fx.serve(project, func(c *mock.Call) mock.Reply {
		if isJudge(c) {
			return judgeDone
		}
		switch n := st.next("main"); {
		case n == 0:
			return mock.Reply{Text: "Reading the project first.", ToolCalls: []mock.ToolCall{fixtureCall("r1", "read", map[string]any{"path": "README.md"})}}
		case n <= 8:
			return mock.Reply{Fault: &mock.Fault{Status: 503, Message: "the service is overloaded"}}
		}
		return mock.Reply{Text: "The provider is back, and the README is one heading: what should it say?"}
	}, nil)
	return fixtureScenario{name: "outage", project: project, base: base, args: []string{"--cwd", project}, message: "write the README"}, nil
}

// ---- docs ----------------------------------------------------------------------------------------------------------------------

// docs makes the scenario of the documentation children whose question nobody answers in time.
func (fx *webFixture) docs() (fixtureScenario, error) {
	project := filepath.Join(fx.dir, "docs-sweep")
	files := map[string]string{"docs/index.md": "# Docs\n", "docs/usage.md": "# Usage\n"}
	if err := writeProject(project, files, true); err != nil {
		return fixtureScenario{}, err
	}
	var st steps
	base := fx.serve(project, func(c *mock.Call) mock.Reply {
		if isJudge(c) {
			return judgeDone
		}
		id := whoIs(c)
		if stillWaiting(c) {
			return mock.Reply{Text: "Waiting for the rest.", ToolCalls: []mock.ToolCall{fixtureWait(fmt.Sprintf("again%d", st.next(id+"/again")))}}
		}
		n := st.next(firstNonEmpty(id, session.RootAgent))
		if id == "" {
			if n == 0 {
				return mock.Reply{Text: "Two children sweep a page each.", ToolCalls: []mock.ToolCall{
					fixtureSpawn("s1", "index", "docs", "Sweep docs/index.md: fix its headings."),
					fixtureSpawn("s2", "usage", "docs", "Sweep docs/usage.md: fix its headings."),
					fixtureWait("w1")}}
			}
			return mock.Reply{Text: "The docs are swept; one lint run was refused because nobody could approve it."}
		}
		page := map[string]string{"index-1": "docs/index.md", "usage-1": "docs/usage.md"}[id]
		switch n {
		case 0:
			return mock.Reply{Text: "Linting the docs first.", ToolCalls: []mock.ToolCall{fixtureCall("l1", "bash", map[string]any{"command": "npm run lint:md docs/"})}}
		case 1:
			return mock.Reply{Text: "The lint was refused; I fix the page by hand.", ToolCalls: []mock.ToolCall{fixtureCall("w1", "write", map[string]any{"path": page, "content": "# Docs\n\nSwept.\n"})}}
		}
		return mock.Reply{Text: "Swept " + page + " by hand: the lint command was refused (nobody answered its question in time)."}
	}, nil)
	base.AskTimeout = 20 * time.Second
	return fixtureScenario{name: "docs-sweep", project: project, base: base, askFor: 20 * time.Second,
		args: []string{"--cwd", project, "--mode", "accept-edits"},
		goal: "Sweep the docs: fix the headings of every page"}, nil
}

// ---- fanout --------------------------------------------------------------------------------------------------------------------

// fanoutPackages are the packages of the fanout project; the main agent starts a child for each, and the two marked start three
// children of their own.
var fanoutPackages = []struct {
	name, work string
	nested     bool
}{
	{"auth", "code", true}, {"billing", "code", true}, {"catalog", "code", false}, {"search", "research", false},
	{"orders", "code", false}, {"users", "code", false}, {"notify", "code", false}, {"report", "docs", false},
	{"audit", "review", false}, {"cache", "code", false}, {"queue", "test", false}, {"gateway", "plan", false},
}

// fanout makes the scenario of a wide tree: twelve children of the main agent and three under each of two of them, each writing or
// reading a little, so that the agents views show a tree at the size a real fan-out reaches.
func (fx *webFixture) fanout() (fixtureScenario, error) {
	project := filepath.Join(fx.dir, "fanout")
	files := map[string]string{"README.md": "# Services\n\nOne package per service under svc/.\n"}
	for _, p := range fanoutPackages {
		files["svc/"+p.name+"/"+p.name+".go"] = "package " + p.name + "\n"
	}
	if err := writeProject(project, files, true); err != nil {
		return fixtureScenario{}, err
	}
	var st steps
	base := fx.serve(project, func(c *mock.Call) mock.Reply {
		if isJudge(c) {
			return judgeDone
		}
		if isCompactor(c) {
			return mock.Reply{Text: `{"keep_from":"t1","spine":[],"mask":[],"notes":[],"promote":[]}`}
		}
		id := whoIs(c)
		if stillWaiting(c) {
			return mock.Reply{Text: "Waiting for the rest.", ToolCalls: []mock.ToolCall{fixtureWait(fmt.Sprintf("again%d", st.next(id+"/again")))}}
		}
		n := st.next(firstNonEmpty(id, session.RootAgent))
		if id == "" {
			if n > 0 {
				return mock.Reply{Text: "Every service has its change; the two larger ones were split further by their own children."}
			}
			calls := make([]mock.ToolCall, 0, len(fanoutPackages)+1)
			for i, p := range fanoutPackages {
				calls = append(calls, fixtureSpawn(fmt.Sprintf("s%d", i+1), p.name, p.work, "Bring svc/"+p.name+" up to the README; report what you changed."))
			}
			return mock.Reply{Text: "One child per service.", ToolCalls: append(calls, fixtureWait("w1"))}
		}
		stem := id[:strings.LastIndex(id, "-")]
		for _, p := range fanoutPackages {
			if p.nested && stem == p.name {
				if n == 0 {
					return mock.Reply{Text: "Three parts; a child each.", ToolCalls: []mock.ToolCall{
						fixtureSpawn("p1", p.name+"-api", "code", "The API of svc/"+p.name+"."),
						fixtureSpawn("p2", p.name+"-store", "code", "The store of svc/"+p.name+"."),
						fixtureSpawn("p3", p.name+"-tests", "test", "The tests of svc/"+p.name+"."),
						fixtureWait("pw")}}
				}
				return mock.Reply{Text: "svc/" + p.name + ": its API, store and tests are done and merged."}
			}
		}
		pkg := strings.SplitN(stem, "-", 2)[0]
		switch n {
		case 0:
			return mock.Reply{Text: "Reading the package first.", ToolCalls: []mock.ToolCall{fixtureCall("r1", "read", map[string]any{"path": "svc/" + pkg + "/" + pkg + ".go"})}}
		case 1:
			if says(c, "You are read-only") {
				return mock.Reply{Text: "svc/" + pkg + ": read, nothing to change."}
			}
			return mock.Reply{Text: "The change.", ToolCalls: []mock.ToolCall{fixtureCall("w1", "write", map[string]any{"path": "svc/" + pkg + "/" + stem + ".go",
				"content": "package " + pkg + "\n\n// Part names this part of the service.\nconst Part = \"" + stem + "\"\n"})}}
		}
		return mock.Reply{Text: "svc/" + pkg + ": " + stem + ".go written."}
	}, nil)
	return fixtureScenario{name: "fanout", project: project, base: base,
		args:    []string{"--cwd", project, "--mode", "accept-edits"},
		message: "bring every service up to the README"}, nil
}

// says reports whether the system text or a message of a call holds text.
func says(c *mock.Call, text string) bool {
	if strings.Contains(c.System, text) {
		return true
	}
	for _, m := range c.Messages {
		if strings.Contains(m.Content, text) {
			return true
		}
	}
	return false
}
