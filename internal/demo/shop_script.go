package demo

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// shopScript plays every agent of the shop scenario. Like the handbook's script it is the model and nothing else: the harness around
// it is real, and what it does with the script's calls (the agent tree, the worktrees and their merges, the compaction planner, the
// repetition guard) is the harness's own doing. The script is written so that the session has what the agents view and the cache view
// exist to show:
//
//	a fan-out:      three read-only scouts read the same prefix at once
//	worktrees:      four writers each work in a git worktree of their own, merged into the checkout when they report
//	a cold cache:   one writer's build takes longer than the cache lifetime, so its next request is at a cold moment and the planner folds its thread
//	a stuck agent:  one writer runs the same failing check four times until the harness tells it it is repeating itself
//	a cache break:  the provider drops its cache in the middle of the run; the next requests find nothing of the prefix they were promised
//	a send-back:    two writers each keep a rule in their own tree and break it together; the main agent's check of the merged result
//	                fails, and it sends one of them back to fix it
//
// Who does what is decided by the agent's id and the number of requests it has made, which the script counts itself (the thread is
// folded by a compaction, so its length cannot say where an agent is). The children's ids follow from the names the main agent gives
// them (sc-1, sc-2, sc-3; be-1, be-2; fe-1; ts-1; rv-1).
type shopScript struct {
	// scale stretches (>1) or squeezes (<1) the time the script takes; the cache lifetime is scaled with it.
	scale float64
	srv   *mock.Server

	mu   sync.Mutex
	step map[string]int
	// the cart's loop (be-2): the checks it has run, and the step at which it heard it was repeating itself (-1 not yet)
	cartChecks, cartFixedAt int
}

// newShopScript initializes the step map, defaulting nonpositive timing scales to one.
func newShopScript(scale float64) *shopScript {
	if scale <= 0 {
		scale = 1
	}
	return &shopScript{scale: scale, step: map[string]int{}, cartFixedAt: -1}
}

// sec converts script seconds to a duration using the configured playback scale.
func (s *shopScript) sec(n float64) time.Duration {
	return time.Duration(n * s.scale * float64(time.Second))
}

var shopUnitRe = regexp.MustCompile(`(?m)^\s+t(\d+)(?:-t(\d+))? · ([^·]*) · (.*)$`)

// respond is the model of every agent of the session.
func (s *shopScript) respond(c *mock.Call) mock.Reply {
	if strings.Contains(c.LastUser(), "<compactor-task>") {
		return s.compactor(c)
	}
	id := childID(c)
	if id == "" {
		if r, ok := rewait(c); ok {
			return r
		}
		id = session.RootAgent
	}
	s.mu.Lock()
	n := s.step[id]
	s.step[id]++
	s.mu.Unlock()
	switch {
	case id == session.RootAgent:
		return s.main(n)
	case strings.HasPrefix(id, "sc-"):
		return s.scout(id, n)
	case id == "be-1":
		return s.catalogue(n)
	case id == "be-2":
		return s.cart(n, c.LastUser())
	case id == "fe-1":
		return s.web(n)
	case id == "ts-1":
		return s.tester(n)
	case id == "rv-1":
		return s.reviewer(n)
	}
	return mock.Reply{Text: "nothing to do"}
}

// jsonCall encodes known script arguments into a mock tool call; arguments must be
// JSON-marshalable.
func jsonCall(id, name string, args any) mock.ToolCall {
	b, _ := json.Marshal(args)
	return mock.ToolCall{ID: id, Name: name, Args: string(b)}
}

// readCall constructs a scripted read-tool invocation for a path.
func readCall(id, path string) mock.ToolCall {
	return jsonCall(id, "read", map[string]any{"path": path})
}

// bashCall constructs a scripted shell-tool invocation for a command.
func bashCall(id, cmd string) mock.ToolCall {
	return jsonCall(id, "bash", map[string]any{"command": cmd})
}

// writeCall constructs a scripted file write with its complete replacement contents.
func writeCall(id, path, body string) mock.ToolCall {
	return jsonCall(id, "write", map[string]any{"path": path, "content": body})
}

// ---- the main agent ----

// main plays the main agent: surveys first, then four writers in worktrees, a check of the merged result that sends one writer
// back, and a review.
func (s *shopScript) main(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "The shop needs four pieces of work that hardly touch. Before I hand any of it out I want three surveys, read in parallel: the API, the data and the design rules.", ToolCalls: []mock.ToolCall{
			spawn("s1", "sc", "research", "Survey the API: which endpoints the shop has and what each promises (docs/api.md). Report the facts a writer needs."),
			spawn("s2", "sc", "research", "Survey the data: the items and the rules their fields keep (data/items.json, data/schema.md). Report the facts a writer needs."),
			spawn("s3", "sc", "research", "Survey the design rules: paging, money and where each rule lives (docs/design.md). Report the facts a writer needs."),
		}}
	case 1:
		return mock.Reply{Text: "Waiting for the surveys.", ToolCalls: []mock.ToolCall{wait("w1", 120)}}
	case 2:
		return mock.Reply{Text: "The surveys agree with each other. Four writers, each in a worktree of its own: the catalogue, the cart, the web handlers and the smoke tests. Their work is merged into the checkout when each reports, and I check the merged result.", ToolCalls: []mock.ToolCall{
			spawn("c1", "be", "code", "Catalogue: the items, paging by a stable cursor, and the one DefaultPort of the shop, in shop/catalogue. Run sh verify.sh before you report."),
			spawn("c2", "be", "code", "Cart: lines, and a total in whole cents rounded once at the end, in shop/cart. Run sh checks.sh until it passes."),
			spawn("c3", "fe", "code", "Web: the handlers for the catalogue and the cart, JSON with snake_case keys, in shop/web. Run sh verify.sh before you report."),
			spawn("c4", "ts", "test", "Smoke tests under tests/: start the service, fill a cart, read the total, check out. Run sh verify.sh before you report."),
		}}
	case 3:
		return mock.Reply{Text: "Waiting for the four pieces.", ToolCalls: []mock.ToolCall{wait("w2", 180)}}
	case 4:
		return mock.Reply{Text: "Every piece is merged. The shop's checks on the merged result, which no single tree had.", ToolCalls: []mock.ToolCall{bashCall("v1", "sh verify.sh")}}
	case 5:
		return mock.Reply{Text: "The merged shop has two DefaultPort definitions: the catalogue's and the web's. Each passed in its own tree. The convention is one, in shop/catalogue; the web goes back to use it.", ToolCalls: []mock.ToolCall{
			jsonCall("b1", "agent", map[string]any{"action": "send", "id": "fe-1", "sync": true,
				"prompt": "sh verify.sh fails on the merged result: shop/catalogue and shop/web both define DefaultPort. Your tree now has the catalogue's; use catalogue.DefaultPort and define no port of your own, then run sh verify.sh."})}}
	case 6:
		return mock.Reply{Text: "Waiting for the web handlers.", ToolCalls: []mock.ToolCall{wait("w3", 120)}}
	case 7:
		return mock.Reply{Text: "The checks pass on the merged result. A reviewer reads it against the conventions.", ToolCalls: []mock.ToolCall{
			bashCall("v2", "sh verify.sh"),
			spawn("r1", "rv", "review", "Review the shop in its current state against AGENTS.md: one DefaultPort, money in cents, every Go file starts with its package clause. Report what breaks a rule."),
		}}
	case 8:
		return mock.Reply{Text: "Waiting for the review.", ToolCalls: []mock.ToolCall{wait("w4", 120)}}
	}
	return mock.Reply{Text: "Done. The shop has a catalogue with paging, a cart that totals in whole cents, the web handlers for both and smoke tests; every piece was merged into the checkout, the checks pass on the result and the review found nothing against the conventions."}
}

// ---- the scouts ----

// scout returns predetermined shop survey reads and findings for the requested scout ID and script step.
func (s *shopScript) scout(id string, n int) mock.Reply {
	reads := map[string][]string{"sc-1": {"docs/api.md"}, "sc-2": {"data/items.json", "data/schema.md"}, "sc-3": {"docs/design.md"}}
	report := map[string]string{
		"sc-1": "eleven endpoints; lists are paged by limit and after; errors are {code, message}; money is integer cents",
		"sc-2": "48 items with id, name, price_cents, stock and tags; ids are sku- and three digits; no price is below one cent",
		"sc-3": "cursor paging, one rounding at the end of a total, one DefaultPort defined in the catalogue, handlers with no rules of their own",
	}
	if n == 0 {
		var calls []mock.ToolCall
		for i, p := range reads[id] {
			calls = append(calls, readCall(fmt.Sprintf("r%s%d", id, i), p))
		}
		return mock.Reply{Text: "Reading the source the survey is about, all of it, before I say anything.", ToolCalls: calls}
	}
	return mock.Reply{Text: report[id] + "."}
}

// ---- the catalogue (be-1): reads a lot, builds for longer than the cache stays warm ----

// catalogue plays the writer of the catalogue: it reads everything about it, writes it, and its build outlasts the cache.
func (s *shopScript) catalogue(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "The catalogue is the piece the others lean on, so I read everything about it first: the API, the items and their rules.", ToolCalls: []mock.ToolCall{
			readCall("r1", "docs/api.md"), readCall("r2", "data/items.json"), readCall("r3", "data/schema.md")}}
	case 1:
		return mock.Reply{Text: "The types, and the one DefaultPort of the shop.", ToolCalls: []mock.ToolCall{writeCall("w1", "shop/catalogue/items.go", catalogueItemsGo)}}
	case 2:
		return mock.Reply{Text: "The store: a mutex, the list in id order, and the page cut at the cursor.", ToolCalls: []mock.ToolCall{
			writeCall("w2", "shop/catalogue/store.go", catalogueStoreGo)}}
	case 3:
		return mock.Reply{Text: "A full build and its checks take a while on this machine.", ToolCalls: []mock.ToolCall{
			bashCall("b1", fmt.Sprintf("sleep %.1f; echo built", s.sec(7).Seconds()))}}
	case 4:
		return mock.Reply{Text: "Built. The shop's own checks before I report.", ToolCalls: []mock.ToolCall{bashCall("b2", "sh verify.sh")}}
	}
	return mock.Reply{Text: "The catalogue: items, paging by a stable cursor, and the one DefaultPort of the shop in shop/catalogue/items.go; sh verify.sh passes in my tree."}
}

// ---- the cart (be-2): a check that fails until the harness says it is going round in circles ----

// repeatNote is what the repetition guard's note says (agent.repeatGuard): the cart runs its check until it hears it.
const repeatNote = "has now failed the same way"

// cartMaxChecks bounds the loop should the guard never speak, so that the run ends and the test says so instead of hanging.
const cartMaxChecks = 10

// cart runs the cart's check until the harness tells it it is repeating itself, and only then writes the fix. The loop follows what the
// writer hears, not its step number: a request more or fewer (a retry, a turn spent otherwise on a loaded machine) does not move it.
func (s *shopScript) cart(n int, last string) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "I need the rules for totals before I write them.", ToolCalls: []mock.ToolCall{readCall("r1", "docs/design.md"), readCall("r2", "docs/api.md")}}
	case 1:
		return mock.Reply{Text: "A first version of the cart; the rounding is still to do.", ToolCalls: []mock.ToolCall{writeCall("w1", "shop/cart/cart.go", cartGoFirst)}}
	}
	s.mu.Lock()
	if s.cartFixedAt < 0 && (strings.Contains(last, repeatNote) || s.cartChecks >= cartMaxChecks) {
		s.cartFixedAt = n
	}
	fixedAt := s.cartFixedAt
	if fixedAt < 0 {
		s.cartChecks++
	}
	checks := s.cartChecks
	s.mu.Unlock()
	if fixedAt < 0 {
		if checks == 4 {
			// The provider's cache goes away for a few seconds: every request in that time finds nothing of the prefix it was promised,
			// and the harness says so (a cache anomaly per agent that had a warm cache), with what each miss cost.
			s.srv.CacheOutage(s.sec(2.5))
			return mock.Reply{Text: "Running the cart's checks again.", ToolCalls: []mock.ToolCall{bashCall("c"+strconv.Itoa(checks), "sh checks.sh")}}
		}
		return mock.Reply{Text: "Running the cart's checks.", ToolCalls: []mock.ToolCall{bashCall("c"+strconv.Itoa(checks), "sh checks.sh")}}
	}
	switch n - fixedAt {
	case 0:
		return mock.Reply{Text: "That is four times the same failure. The message says where: the total is not rounded. I will write the rounding instead of running the check again.", ToolCalls: []mock.ToolCall{writeCall("w2", "shop/cart/cart.go", cartGoFixed)}}
	case 1:
		return mock.Reply{Text: "Now the check.", ToolCalls: []mock.ToolCall{bashCall("c-fixed", "sh checks.sh")}}
	}
	return mock.Reply{Text: "The cart: lines, and a total in whole cents rounded once at the end (shop/cart/cart.go); sh checks.sh passes."}
}

// ---- the web (fe-1): keeps a rule in its own tree that it breaks together with the catalogue ----

// web plays the writer of the web handlers: it defines a port of its own, which passes in its tree; sent back after the merge, it
// uses the catalogue's.
func (s *shopScript) web(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "The handlers follow the API document to the letter.", ToolCalls: []mock.ToolCall{readCall("r1", "docs/api.md")}}
	case 1:
		return mock.Reply{Text: "The handlers, and the port they listen on.", ToolCalls: []mock.ToolCall{writeCall("w1", "shop/web/handlers.go", webHandlersFirst)}}
	case 2:
		return mock.Reply{Text: "The checks in my tree.", ToolCalls: []mock.ToolCall{bashCall("v1", "sh verify.sh")}}
	case 3:
		return mock.Reply{Text: "The web handlers in shop/web/handlers.go, listening on DefaultPort; sh verify.sh passes in my tree."}
	case 4:
		return mock.Reply{Text: "My tree has the catalogue now, and with it two DefaultPort definitions. The convention is one, in shop/catalogue. I take mine out and use the catalogue's.", ToolCalls: []mock.ToolCall{writeCall("w2", "shop/web/handlers.go", webHandlersFixed)}}
	case 5:
		return mock.Reply{Text: "The checks again.", ToolCalls: []mock.ToolCall{bashCall("v2", "sh verify.sh")}}
	}
	return mock.Reply{Text: "The web handlers listen on the catalogue's DefaultPort and define none of their own; sh verify.sh passes."}
}

// ---- the tester (ts-1) ----

// tester sequences the scripted smoke-test writer through reading, writing the script and verification.
func (s *shopScript) tester(n int) mock.Reply {
	switch n {
	case 0:
		return mock.Reply{Text: "The smoke tests need the API and the design rules in front of me.", ToolCalls: []mock.ToolCall{readCall("r1", "docs/api.md"), readCall("r2", "docs/design.md")}}
	case 1:
		return mock.Reply{Text: "The script: one cart of three, its total, a checkout.", ToolCalls: []mock.ToolCall{writeCall("w1", "tests/smoke.sh", smokeSh)}}
	case 2:
		return mock.Reply{Text: "The shop's checks on my tree.", ToolCalls: []mock.ToolCall{bashCall("v1", "sh verify.sh")}}
	}
	return mock.Reply{Text: "A smoke script in tests/smoke.sh: start, add an item, fill a cart, read the total, check out. It assumes the total of 3 at 333 cents is 999, rounded once at the end."}
}

// ---- the reviewer (rv-1) ----

// reviewer reads the conventions and the merged handlers, and reports.
func (s *shopScript) reviewer(n int) mock.Reply {
	if n == 0 {
		return mock.Reply{Text: "The conventions, and the file that broke one of them.", ToolCalls: []mock.ToolCall{readCall("r0", "AGENTS.md"), readCall("r1", "shop/web/handlers.go")}}
	}
	return mock.Reply{Text: "Reviewed: the conventions hold. One DefaultPort, money in cents, every Go file starts with its package clause."}
}

// ---- the compactor ----

// compactor answers the fork request of an agent whose thread the planner wants folded: a patch that keeps the newest units and gives
// every older one a line in the spine, written from the list of foldable units that the request itself carries.
func (s *shopScript) compactor(c *mock.Call) mock.Reply {
	units := shopUnitRe.FindAllStringSubmatch(c.LastUser(), -1)
	if len(units) == 0 {
		return mock.Reply{Text: `{"keep_from":"t1","spine":[],"mask":[],"notes":[],"promote":[]}`}
	}
	type entry struct {
		Turns string `json:"turns"`
		Line  string `json:"line"`
	}
	var spine []entry
	last := 0
	for _, u := range units {
		from, _ := strconv.Atoi(u[1])
		to := from
		if u[2] != "" {
			to, _ = strconv.Atoi(u[2])
		}
		turns := "t" + u[1]
		if to != from {
			turns += "-t" + strconv.Itoa(to)
		}
		line := strings.TrimSpace(u[4])
		if i := strings.Index(line, " → "); i > 0 {
			line = line[:i]
		}
		if len(line) > 150 {
			line = line[:150]
		}
		spine = append(spine, entry{turns, "read and digested: " + line})
		last = to
	}
	patch := map[string]any{"keep_from": "t" + strconv.Itoa(last+1), "spine": spine, "mask": []string{},
		"notes":   []map[string]string{{"op": "add", "key": "facts", "text": "docs/api.md, data/items.json and docs/design.md were read; the paging cursor is the id of the last item and there is one DefaultPort"}},
		"promote": []string{}}
	b, _ := json.Marshal(patch)
	return mock.Reply{Text: string(b)}
}

// ---- the files the writers write ----

const catalogueItemsGo = `package catalogue

// DefaultPort is the port the whole shop listens on. It is defined here and nowhere else.
const DefaultPort = 8080

// Item is something the shop sells. Money is integer cents.
type Item struct {
	ID         string   ` + "`json:\"id\"`" + `
	Name       string   ` + "`json:\"name\"`" + `
	PriceCents int      ` + "`json:\"price_cents\"`" + `
	Stock      int      ` + "`json:\"stock\"`" + `
	Tags       []string ` + "`json:\"tags\"`" + `
}

// Page is one page of items and the cursor of the next, or nil at the end.
type Page struct {
	Items []Item  ` + "`json:\"items\"`" + `
	Next  *string ` + "`json:\"next\"`" + `
}
`

const catalogueStoreGo = `package catalogue

import (
	"sort"
	"sync"
)

// Store is the catalogue held in memory, in the order of the ids.
type Store struct {
	mu    sync.Mutex
	items []Item
}

// Add puts an item in its place in the id order.
func (s *Store) Add(it Item) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := sort.Search(len(s.items), func(i int) bool { return s.items[i].ID >= it.ID })
	s.items = append(s.items, Item{})
	copy(s.items[i+1:], s.items[i:])
	s.items[i] = it
}

// List returns at most limit items after the cursor. The cursor is the id of the last item of the previous page, so an item added or
// removed while a customer pages does not make a page repeat or skip one.
func (s *Store) List(after string, limit int) Page {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	i := sort.Search(len(s.items), func(i int) bool { return s.items[i].ID > after })
	end := min(i+limit, len(s.items))
	page := Page{Items: append([]Item(nil), s.items[i:end]...)}
	if end < len(s.items) {
		next := s.items[end-1].ID
		page.Next = &next
	}
	return page
}
`

const cartGoFirst = `package cart

// Line is an item in a cart and how many of it.
type Line struct {
	ID  string
	Qty int
}

// Total is what the lines cost in cents: price times quantity, summed.
func Total(lines []Line, price func(id string) int) int {
	total := 0
	for _, l := range lines {
		total += price(l.ID) * l.Qty // TODO(rounding): round once, at the end, half up
	}
	return total
}
`

const cartGoFixed = `package cart

// Line is an item in a cart and how many of it.
type Line struct {
	ID  string
	Qty int
}

// Total is what the lines cost in whole cents: the prices are in tenths of a cent, summed exactly, and rounded half up once, at the
// end, never per line.
func Total(lines []Line, priceTenths func(id string) int) int {
	tenths := 0
	for _, l := range lines {
		tenths += priceTenths(l.ID) * l.Qty
	}
	return (tenths + 5) / 10
}
`

const webHandlersFirst = `package web

import (
	"encoding/json"
	"net/http"
)

// DefaultPort is the port the service listens on.
const DefaultPort = 8080

// Health says the process is alive and nothing else.
func Health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
`

const webHandlersFixed = `package web

import (
	"encoding/json"
	"net/http"

	"shop/catalogue"
)

// Addr is where the service listens: the catalogue's port, the only one the shop has.
func Addr() string { return ":" + itoa(catalogue.DefaultPort) }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for ; n > 0; n /= 10 {
		i--
		b[i] = byte('0' + n%10)
	}
	return string(b[i:])
}

// Health says the process is alive and nothing else.
func Health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
`

const smokeSh = `#!/bin/sh
# Smoke test: start the service on its default port, fill a cart and check out. Needs sh and curl.
set -e
base="http://127.0.0.1:8080"
curl -fsS "$base/healthz" >/dev/null
curl -fsS -X POST "$base/cart/lines" -d '{"id":"sku-001","qty":3}' >/dev/null
total=$(curl -fsS "$base/cart/total")
echo "cart total: $total"
curl -fsS -X POST "$base/checkout" -d '{"address":"1 Main Street"}' >/dev/null
echo "ok: checked out"
`
