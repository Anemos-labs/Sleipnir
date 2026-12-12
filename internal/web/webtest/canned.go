package webtest

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// The canned session: the main agent and four child agents building a shop, 38 seconds into the run.
const (
	// TabID is the id of the canned tab.
	TabID = "shop"
	// SID is the harness session id of the canned tab.
	SID = "20261009-221530-a91c3e"
	// Cwd is the project directory of the canned tab.
	Cwd = "/home/me/projects/shop"
	// Model is the session's model: the main agent's.
	Model = "anthropic/claude-sonnet-5-5"
	// Small is the model the policy gives research and test work.
	Small = "anthropic/claude-haiku-5-5"
	// StartedAt is when the canned run began, in epoch milliseconds (2025-10-09 22:15:30 UTC).
	StartedAt int64 = 1760048130000
	// Now is the session time of the snapshot, in seconds.
	Now = 38.0
	// Boot is the boot id the fake server reports.
	Boot = "fakeboot"
	// Goal is the standing goal of the canned session.
	Goal = "Build the shop: a catalogue endpoint, a cart screen and tests"
)

// Scenario is a canned session: what a late joiner sees (Keyframe, History, Questions at Now) and what happens next (Live).
type Scenario struct {
	// Tab is the tab as lists show it.
	Tab wire.TabSummary
	// Meta is the tab's meta at Now.
	Meta wire.MetaPatch
	// Roster is the agents, in tree order.
	Roster []wire.RosterEntry
	// Keyframe is the state folded from events that are no longer retained, as synthetic events (seq 0).
	Keyframe []wire.Event
	// History is the retained events up to Now, in seq order from 1.
	History []wire.Event
	// Live is what happens after Now, in seq order following History.
	Live []wire.Event
	// Questions are the questions open at Now.
	Questions []wire.Question
	// Hist is the composer's history, oldest first.
	Hist []string
	// Now is the session time of the snapshot, in seconds.
	Now float64
}

// timeline collects events with their times; the sequence numbers are given when a tab journals them.
type timeline struct{ evs []wire.Event }

// at adds an event at session time t and returns it.
func (tl *timeline) at(t float64, e wire.Event) {
	wire.Stamp(e, t, 0)
	tl.evs = append(tl.evs, e)
}

// worktreeOf is the directory of a canned child's worktree.
func worktreeOf(id string) string { return "/home/me/.sleipnir/worktrees/" + SID + "/" + id }

// Roster returns the canned agents in tree order: the main agent; survey (research, read-only); catalogue (code, in a worktree) and
// its own child tests (test, in catalogue's directory); cart (code, in a worktree).
func Roster() []wire.RosterEntry {
	return []wire.RosterEntry{
		{ID: "main", Depth: 0, Model: Model, Spawn: 0},
		{ID: "survey", Parent: "main", Depth: 1, Name: "survey", Work: "research", Model: Small, Isolation: "readonly", Spawn: 2.6},
		{ID: "catalogue", Parent: "main", Depth: 1, Name: "catalogue", Work: "code", Model: Model, Isolation: "worktree", Spawn: 8.6},
		{ID: "tests", Parent: "catalogue", Depth: 2, Name: "tests", Work: "test", Model: Small, Isolation: "shared", Spawn: 20.0},
		{ID: "cart", Parent: "main", Depth: 1, Name: "cart", Work: "code", Model: Model, Isolation: "worktree", Spawn: 8.6},
	}
}

// ShopQuestion is the question that is open in the snapshot: the cart child wants to install a package.
func ShopQuestion() wire.Question {
	return wire.Question{
		ID: "q_k3m5w2c7x4b7d2f5h6j3n2p4r7", Agent: "cart", Cmd: "npm install --save-dev vitest", Cwd: "web/",
		Why:   "installs a package from the network and edits web/package.json; it is not a build or test command",
		Scope: "cwd web/ (in cart's worktree " + worktreeOf("cart") + ")", What: "this command", Rule: "Bash(npm install --save-dev vitest)",
		Kind: "command", Tool: "bash",
	}
}

// LaterQuestion is the question the continuation opens: the main agent wants to run the merged catalogue's tests.
func LaterQuestion() wire.Question {
	return wire.Question{
		ID: "q_b5t7x2m4c3d3f4h2j6k3n2p4rw", Agent: "main", Cmd: "go test ./api/catalog/...", Cwd: "api/catalog/",
		Why:   "runs the package's tests; the tests preset would allow every build and test command",
		Scope: "cwd api/catalog/", What: `"go test" commands`, Rule: "Bash(go test:*)",
		Kind: "command", Tool: "bash", OffersTests: true,
	}
}

// Shop returns the canned session. Every call returns an independent value.
func Shop() *Scenario {
	h := &timeline{}
	steps := []string{"Survey the API and the seed data", "Catalogue endpoint", "Cart screen", "Tests for both"}
	surveyBrief, surveyPrompt := "You survey code and report facts; you change nothing.", "Map the API and the seed data: the endpoints, their shapes, how paging works."
	catBrief, catPrompt := "You own api/catalog. Keep the page size under 50.", "Write GET /items?page&size in api/catalog, with tests. Run go test ./api/catalog/... before you report."
	cartBrief, cartPrompt := "You own web/cart.", "Write the cart screen in web/cart: lines, a total in cents. Run npm test before you report."
	testsPrompt := "Write table tests for catalogue.List: empty input, the last page, a page past the end."
	h.at(0.0, &wire.Say{Who: "you", Text: "/goal " + Goal})
	h.at(0.1, &wire.Say{Who: "sys", Glyph: "◇", Text: "goal set; plan:", Plan: true})
	h.at(0.1, &wire.Goal{S: "active", Objective: Goal, Turns: 0, Max: 20})
	h.at(0.1, &wire.Plan{Steps: steps, St: []string{"act", "pending", "pending", "pending"}})
	h.at(0.2, &wire.Verdict{Text: "not yet: no work is done", Kind: "continue", Left: []string{"the catalogue merged", "the cart merged", "go test ./... passes"}})
	h.at(0.3, &wire.Turn{S: "start"})
	h.at(0.3, &wire.State{ID: "main", S: "think", Doing: "plans the build"})
	h.at(1.0, &wire.Say{Who: "main", Text: "I'll have a child survey the API and the seed data, then start two children in worktrees of their own: one for the catalogue, one for the cart.", Stream: true, Rate: 240, Mid: "@plan"})
	h.at(2.5, &wire.Tool{ID: "main", Name: "Agent", Arg: "spawn survey (research)", Out: "Started survey (research work on " + Small + ", read-only).", OK: true, TID: "toolu_00"})
	h.at(2.6, &wire.Agent{ID: "survey", S: "queued", Brief: surveyBrief, Prompt: surveyPrompt})
	h.at(2.6, &wire.Sys{Ch: "main", Glyph: "+", Text: "started survey (research, " + Small + ") · " + surveyPrompt, Ag: "survey"})
	h.at(2.6, &wire.Agent{ID: "survey", S: "running", Turns: 1, Brief: surveyBrief, Prompt: surveyPrompt})
	h.at(2.7, &wire.State{ID: "survey", S: "tool", Doing: "Read api/server.go"})
	h.at(2.8, &wire.Stream{ID: "survey", Text: "Reading the server first, then the seed data.", Rate: 240, Mid: "@survey"})
	h.at(3.0, &wire.Tool{ID: "survey", Name: "Read", Arg: "api/server.go", Out: "212 lines", OK: true, TID: "toolu_01"})
	h.at(3.1, &wire.State{ID: "survey", S: "think", Doing: "reads the seed data"})
	h.at(3.5, &wire.Req{ID: "survey", Ratio: 0, P: 3100, O: 180})
	h.at(3.5, &wire.Use{ID: "survey", Rd: 0, Un: 3100, Out: 180, Wr: 3100, Cost: 0.0113, Saved: 0})
	h.at(3.5, &wire.Warm{TTL: 300})
	h.at(3.6, &wire.Layers{ID: "survey", Toks: [6]int{900, 1200, 300, 0, 700, 0}})
	h.at(5.5, &wire.More{Mid: "@survey", Text: " The API pages by page and size; the seed data has 40 items.", End: true})
	survey := "API: GET /items?page&size -> {items[], page}; seed data: 40 items; paging by page and size"
	h.at(6.2, &wire.Agent{ID: "survey", S: "idle", Turns: 1, Stop: "end_turn", Report: survey, Brief: surveyBrief, Prompt: surveyPrompt})
	h.at(6.2, &wire.Sys{Ch: "main", Glyph: "✓", Text: "survey finished · " + survey, Ag: "survey"})
	h.at(6.3, &wire.State{ID: "survey", S: "idle", Doing: survey})
	h.at(8.5, &wire.Tool{ID: "main", Name: "Agent", Arg: "spawn catalogue (code)", Out: "Started catalogue (code work on " + Model + ", in a worktree of its own).", OK: true, TID: "toolu_02"})
	h.at(8.5, &wire.Tool{ID: "main", Name: "Agent", Arg: "spawn cart (code)", Out: "Started cart (code work on " + Model + ", in a worktree of its own).", OK: true, TID: "toolu_03"})
	h.at(8.6, &wire.Agent{ID: "catalogue", S: "queued", Brief: catBrief, Prompt: catPrompt})
	h.at(8.6, &wire.Sys{Ch: "main", Glyph: "+", Text: "started catalogue (code, " + Model + ") · " + catPrompt, Ag: "catalogue"})
	h.at(8.6, &wire.Agent{ID: "cart", S: "queued", Brief: cartBrief, Prompt: cartPrompt})
	h.at(8.6, &wire.Sys{Ch: "main", Glyph: "+", Text: "started cart (code, " + Model + ") · " + cartPrompt, Ag: "cart"})
	h.at(8.6, &wire.Agent{ID: "catalogue", S: "running", Turns: 1, Brief: catBrief, Prompt: catPrompt, Worktree: worktreeOf("catalogue"), Commit: "4f2a9c1e"})
	h.at(8.6, &wire.Agent{ID: "cart", S: "running", Turns: 1, Brief: cartBrief, Prompt: cartPrompt, Worktree: worktreeOf("cart"), Commit: "4f2a9c1e"})
	h.at(8.7, &wire.Plan{Steps: steps, St: []string{"done", "act", "act", "pending"}})
	h.at(9.0, &wire.State{ID: "catalogue", S: "edit", Doing: "Write api/catalog/items.go +31"})
	h.at(9.1, &wire.Stream{ID: "catalogue", Text: strings.SplitN(itemsC01, "// Page is", 2)[0], Rate: 400, Code: true, File: "api/catalog/items.go", Mid: "@items"})
	h.at(12.0, &wire.Tool{ID: "catalogue", Name: "Write", Arg: "api/catalog/items.go", Out: "wrote 31 lines", OK: true, File: "api/catalog/items.go", Add: 31, TID: "toolu_04"})
	h.at(12.1, &wire.Diff{File: "api/catalog/items.go", Done: true})
	h.at(12.2, &wire.Ckpt{CID: "c01", TS: "22:15:42", Files: 0, Note: "turn 1: build the shop", Skipped: true})
	h.at(13.0, &wire.State{ID: "cart", S: "edit", Doing: "Write web/cart/Cart.tsx +54"})
	h.at(15.0, &wire.Tool{ID: "cart", Name: "Write", Arg: "web/cart/Cart.tsx", Out: "wrote 54 lines", OK: true, File: "web/cart/Cart.tsx", Add: 54, TID: "toolu_05"})
	h.at(15.1, &wire.Diff{File: "web/cart/Cart.tsx", Done: true})
	h.at(16.0, &wire.Req{ID: "catalogue", Ratio: 0.91, P: 6200, O: 400})
	h.at(16.0, &wire.Use{ID: "catalogue", Rd: 5642, Un: 558, Out: 400, Wr: 558, Cost: 0.0261, Saved: 0.0148})
	h.at(16.1, &wire.Layers{ID: "catalogue", Toks: [6]int{900, 1200, 400, 300, 800, 2600}})
	h.at(16.5, &wire.Req{ID: "cart", Ratio: 0.88, P: 5900, O: 520})
	h.at(16.5, &wire.Use{ID: "cart", Rd: 5192, Un: 708, Out: 520, Wr: 708, Cost: 0.0298, Saved: 0.0131})
	h.at(18.0, &wire.Gov{RPM: 31, R429: 0, Retries: 0})
	h.at(19.5, &wire.Tool{ID: "catalogue", Name: "Agent", Arg: "spawn tests (test)", Out: "Started tests (test work on " + Small + ", in your directory).", OK: true, TID: "toolu_06"})
	h.at(20.0, &wire.Agent{ID: "tests", S: "queued", Prompt: testsPrompt})
	h.at(20.0, &wire.Sys{Ch: "main", Glyph: "+", Text: "started tests (test, " + Small + ") for catalogue · " + testsPrompt, Ag: "tests"})
	h.at(20.0, &wire.Agent{ID: "tests", S: "running", Turns: 1, Prompt: testsPrompt})
	h.at(20.0, &wire.Break{ID: "catalogue", Kind: "drift", Read: 1200, Expected: 5900, Why: "the tool list changed between two requests"})
	h.at(20.1, &wire.State{ID: "tests", S: "think", Doing: "reads the new code"})
	h.at(22.0, &wire.Stream{ID: "tests", Text: "List sorts in place; I will test it with a copy so the caller's slice is not reordered.", Rate: 240, Mid: "@tests"})
	h.at(22.5, &wire.More{Mid: "@tests", End: true})
	h.at(24.0, &wire.Refuse{ID: "tests", Name: "Bash", Arg: "rm -rf build", Reason: "needs approval and nobody can answer: headless run"})
	h.at(29.0, &wire.Compact{ID: "main", From: 41000, To: 12000, Pct: -71, Summary: "The catalogue endpoint lists products with paging and its tests pass; the cart handler is half written. Next: finish the cart and its tests."})
	h.at(30.0, &wire.Steer{To: "catalogue", Text: "keep the page size under 50"})
	h.at(33.0, &wire.Ask{Q: ShopQuestion()})
	h.at(33.0, &wire.State{ID: "cart", S: "ask", Doing: "wants to run `npm install --save-dev vitest`"})
	h.at(35.0, &wire.Req{ID: "main", Ratio: 0.95, P: 9100, O: 310})
	h.at(35.0, &wire.Use{ID: "main", Rd: 8645, Un: 455, Out: 310, Wr: 455, Cost: 0.0419, Saved: 0.0213})
	h.at(37.0, &wire.Warm{TTL: 300})
	h.at(38.0, &wire.Gov{RPM: 44, R429: 0, Retries: 0})

	l := &timeline{}
	testsReport := "3 table tests for catalogue.List pass (go test ./api/catalog/...)"
	catReport := "GET /items?page&size in api/catalog, page size 48; go test ./api/catalog/... passes"
	l.at(39.5, &wire.State{ID: "catalogue", S: "tool", Doing: "Bash go test ./api/catalog/..."})
	l.at(41.0, &wire.Tool{ID: "catalogue", Name: "Bash", Arg: "go test ./api/catalog/...", Out: "ok  shop/api/catalog 0.4s", OK: true, TID: "toolu_07"})
	l.at(41.2, &wire.Agent{ID: "tests", S: "idle", Turns: 1, Stop: "end_turn", Report: testsReport, Prompt: testsPrompt})
	l.at(41.2, &wire.Sys{Ch: "main", Glyph: "✓", Text: "tests finished · " + testsReport, Ag: "tests"})
	l.at(41.3, &wire.State{ID: "tests", S: "idle", Doing: testsReport})
	l.at(41.5, &wire.Req{ID: "catalogue", Ratio: 0.93, P: 7000, O: 210})
	l.at(41.5, &wire.Use{ID: "catalogue", Rd: 12142, Un: 1058, Out: 610, Wr: 1058, Cost: 0.0466, Saved: 0.0279})
	merge := &wire.AgentMerge{Into: "main", At: 46.9, Applied: []string{"api/catalog/items.go", "api/catalog/items_test.go"}, Files: 2}
	l.at(46.9, &wire.Agent{ID: "catalogue", S: "running", Turns: 1, Brief: catBrief, Prompt: catPrompt, Worktree: worktreeOf("catalogue"), Commit: "4f2a9c1e", Merge: merge})
	l.at(46.9, &wire.Sys{Ch: "main", Glyph: "▸", Text: "merged 2 files of catalogue into main · api/catalog/items.go, api/catalog/items_test.go", Ag: "catalogue"})
	l.at(47.0, &wire.Agent{ID: "catalogue", S: "idle", Turns: 1, Stop: "end_turn", Report: catReport, Brief: catBrief, Prompt: catPrompt, Worktree: worktreeOf("catalogue"), Commit: "4f2a9c1e", Merge: merge})
	l.at(47.0, &wire.Sys{Ch: "main", Glyph: "✓", Text: "catalogue finished · " + catReport, Ag: "catalogue"})
	l.at(47.1, &wire.Ckpt{CID: "c01", TS: "22:15:42", Files: 2, Note: "turn 1: build the shop", Agents: []string{"catalogue"}, Add: 52})
	l.at(47.5, &wire.State{ID: "catalogue", S: "idle", Doing: catReport})
	l.at(48.0, &wire.Ask{Q: LaterQuestion()})
	l.at(48.0, &wire.State{ID: "main", S: "ask", Doing: "wants to run `go test ./api/catalog/...`"})
	l.at(50.0, &wire.Gov{RPM: 52, R429: 1, Retries: 1})
	l.at(52.0, &wire.Plan{Steps: steps, St: []string{"done", "done", "act", "pending"}})
	l.at(60.0, &wire.Say{Who: "main", Text: "The catalogue is merged and its tests pass. The cart is still running.", Stream: true, Rate: 240, Mid: "@wait"})
	l.at(61.0, &wire.More{Mid: "@wait", Text: " I will wait for the cart's question to be answered.", End: true})
	l.at(62.0, &wire.State{ID: "main", S: "idle", Doing: "waits at the prompt"})
	l.at(62.0, &wire.Final{})
	l.at(62.0, &wire.Turn{S: "end"})

	frame := []wire.Event{
		&wire.Req{ID: "main", Ratio: 0.95, Hist: true}, &wire.Req{ID: "main", Ratio: 0.96, Hist: true},
		&wire.Layers{ID: "main", Toks: [6]int{900, 1200, 400, 600, 1100, 5200}},
	}
	for _, e := range frame {
		wire.Stamp(e, 0, 0)
	}
	resolveMids(h.evs, l.evs)
	return &Scenario{
		Tab: wire.TabSummary{ID: TabID, SID: SID, Name: "shop", Cwd: Cwd, Gen: 1, CreatedAt: StartedAt, Order: 0},
		Meta: func() wire.MetaPatch {
			s, m, e := Cwd, "default", "default"
			model, launch, ask := Model, "sleipnir chat", "off"
			b, tr, no, run, started := 5.0, true, false, true, StartedAt
			gt := Goal
			rm := map[string]string{"default": Model, "compactor": Small}
			agents := ShopPolicy()
			rules := []wire.Rule{
				{Effect: "allow", Rule: "Bash(go test:*)", Origin: "--allow flag"},
				{Effect: "deny", Rule: "Read(./.env)", Origin: "project config", File: ".sleipnir/config.json"},
			}
			q := []wire.QueuedLine{}
			return wire.MetaPatch{Cwd: &s, Model: &model, Mode: &m, Effort: &e, Budget: &b, Agents: &agents,
				TrustProject: &tr, NoMcp: &no, RoleModels: &rm, Rules: &rules, GoalText: &gt, Launch: &launch, StartedAt: &started,
				AskTimeout: &ask, Queued: &q, Running: &run}
		}(),
		Roster: Roster(), Keyframe: frame, History: h.evs, Live: l.evs, Questions: []wire.Question{ShopQuestion()},
		Hist: []string{"/goal " + Goal, "/permissions", "keep the page size under 50"}, Now: Now,
	}
}

// ShopPolicy is the canned session's delegation policy: the session's model for planning, code and review, the small model for
// research and tests, at most eight children at once.
func ShopPolicy() wire.AgentPolicy {
	return wire.AgentPolicy{Models: []wire.AgentModel{
		{Model: Model, Work: []string{"plan", "code", "review", "docs"}},
		{Model: Small, Work: []string{"research", "test"}, MaxConcurrent: 4},
	}, MaxConcurrent: 8, MaxTotal: 1000, MaxDepth: 3, MaxChildren: 32}
}

// resolveMids gives the messages their ids: "m" and the sequence number of the event that opened them. The
// timelines name a message "@name" where it opens and where it continues; the events are journaled in order from seq 1, history
// first.
func resolveMids(parts ...[]wire.Event) {
	ids := map[string]string{}
	seq := 0
	for _, part := range parts {
		for _, e := range part {
			seq++
			var mid *string
			switch v := e.(type) {
			case *wire.Say:
				mid = &v.Mid
			case *wire.Stream:
				mid = &v.Mid
			}
			if mid != nil && strings.HasPrefix(*mid, "@") {
				ids[*mid] = "m" + strconv.Itoa(seq)
				*mid = ids[*mid]
			}
		}
	}
	for _, part := range parts {
		for _, e := range part {
			if m, ok := e.(*wire.More); ok && strings.HasPrefix(m.Mid, "@") {
				m.Mid = ids[m.Mid]
			}
		}
	}
}

// raw encodes an event as the journal keeps it.
func raw(e wire.Event) json.RawMessage {
	b, err := json.Marshal(e)
	if err != nil {
		panic("webtest: encoding " + wire.KindOf(e) + ": " + err.Error()) // the types are those of package wire: a failure is a bug here
	}
	return b
}

// Classifier assigns the hub class of a frame (docs/WEB-API.md lists the classes). It remembers the checkpoints it has seen: the
// first ckpt of an id is critical, later ones coalesce.
type Classifier struct{ seen map[string]bool }

// EvFrame wraps a UI event of a tab in its "ev" frame with its class and key.
func (c *Classifier) EvFrame(tab string, e wire.Event) wire.Frame {
	f := wire.Frame{Type: "ev", Tab: tab, Data: wire.EvFrame{Tab: tab, Ev: raw(e)}, Critical: true}
	coalesce := func(key string) { f.Critical, f.Coalescable, f.Key = false, true, key }
	switch v := e.(type) {
	case *wire.Use:
		coalesce("use/" + tab + "/" + v.ID)
	case *wire.Layers:
		coalesce("layers/" + tab + "/" + v.ID)
	case *wire.Gov, *wire.Warm, *wire.Plan, *wire.Verdict:
		coalesce(wire.KindOf(e) + "/" + tab)
	case *wire.Diff:
		coalesce("diff/" + tab + "/" + v.File)
	case *wire.Ckpt:
		if c.seen == nil {
			c.seen = map[string]bool{}
		}
		if c.seen[tab+"/"+v.CID] {
			coalesce("ckpt/" + tab + "/" + v.CID)
		}
		c.seen[tab+"/"+v.CID] = true
	case *wire.More:
		f.Critical = false
	}
	return f
}

// Frames wraps control data in a frame of the given type with its class (tab, reset, roster, meta, bye are
// critical; ping coalesces under "ping"; recorded, run and toast are ordinary).
func Frames(typ, tab string, data any) wire.Frame {
	f := wire.Frame{Type: typ, Tab: tab, Data: data}
	switch typ {
	case "tab", "reset", "roster", "meta", "bye":
		f.Critical = true
	case "ping":
		f.Coalescable, f.Key = true, "ping"
	}
	return f
}
