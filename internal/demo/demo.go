// Package demo runs a scripted session through the real harness against the
// built-in cache-faithful mock endpoint, so anyone can see the layered cache at
// work without an API key.
//
// Everything except the model is real: the session assembly, the tools, the
// permission engine, the shared and role layers, the agent tree (child agents,
// their worktrees and merges), the compaction planner and the cost accounting.
// The model is a script: the main agent splits the work and starts child agents
// with the agent tool; scouts read, writers write, a reviewer checks. It
// demonstrates the mechanics and the bill, not intelligence, and it says so.
package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/provider/openaichat"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tree"
)

// Options configures a demo run.
type Options struct {
	// Scenario is what the session is asked to do: "handbook" (the default: survey a handbook and summarise it, a second or two)
	// or "shop" (build a small shop: about twenty seconds, with children in worktrees of their own, a stuck agent, a cold cache and
	// a compaction, a cache break and a child sent back to fix a merged result; see shop_script.go).
	Scenario string
	// Scale stretches (above 1) or squeezes (below 1) the time the shop takes, and the lifetime of its cache with it (default 1).
	Scale float64
	// Topics is the number of documents to survey (default 8, at least 2, even); the handbook scenario only.
	Topics int
	// Dir is where the workspace and the recorded session go; empty makes a
	// directory under the system's temporary directory.
	Dir string
	// Out receives the report; nil discards it.
	Out io.Writer
	// Timeout bounds the run (default 2 minutes).
	Timeout time.Duration
}

// Report is what a demo run measured.
type Report struct {
	Dir, Workspace string
	// Agents counts the agents that made a model request: the main agent and its children.
	Agents   int
	Requests int
	// Children counts the child agents started, and ChildrenDone those whose last turn ended well.
	Children, ChildrenDone int
	// FirstRequests counts the children's first requests, and FirstReads how many of
	// those were served mostly from cache: the shared prefix paid for by others.
	FirstRequests, FirstReads int
	Usage                     struct{ Input, CacheRead, CacheWrite, Output int }
	// CostUSD is what the run cost at the demo's prices. NoShareUSD is the same
	// run if every agent had kept a private cache (each first request pays full
	// price for the prefix the agents shared), NoCacheUSD if nothing were cached.
	CostUSD, NoShareUSD, NoCacheUSD float64
	HitRatio                        float64
	Elapsed                         time.Duration
	Summaries                       []string
	// Scale is the scale the shop scenario ran at (zero for the handbook).
	Scale float64
}

// Prices used by the demo. They are round numbers in the range of current
// low-cost models, printed with the report so nobody mistakes them for a quote.
var (
	prices = cost.Price{InputPerM: 0.50, OutputPerM: 2.00, CacheReadPerM: 0.125, CacheWrite5mPerM: 0.50, CacheWrite1hPerM: 0.50}
	model  = cost.Model{ID: "demo-model", ContextTokens: 1_000_000, MaxOutput: 8192, Cache: cost.OpenAICacheModel(), Price: prices}
)

// Run executes the demo and prints its report to o.Out.
func Run(ctx context.Context, o Options) (*Report, error) {
	switch o.Scenario {
	case "", "handbook":
	case "shop":
		return runShop(ctx, o)
	default:
		return nil, fmt.Errorf("demo: unknown scenario %q (handbook or shop)", o.Scenario)
	}
	if o.Topics < 2 {
		o.Topics = 8
	}
	if o.Topics%2 == 1 {
		o.Topics++
	}
	if o.Timeout <= 0 {
		o.Timeout = 2 * time.Minute
	}
	out := o.Out
	if out == nil {
		out = io.Discard
	}
	dir := o.Dir
	if dir == "" {
		d, err := os.MkdirTemp("", "sleipnir-demo-")
		if err != nil {
			return nil, err
		}
		dir = d
	}
	if err := freshDirs(dir, "handbook", "home", "session"); err != nil {
		return nil, err
	}
	ws := filepath.Join(dir, "handbook")
	if err := writeWorkspace(ws, o.Topics); err != nil {
		return nil, err
	}

	script := newScript(o.Topics)
	srv := mock.New(mock.Config{Engine: mock.EngineConfig{BlockTokens: 16, MinCacheTokens: 64}, Price: prices}, script.respond)
	ts := srv.Start()
	defer ts.Close()
	prof := openaichat.DefaultProfile("demo", ts.URL)
	client := openaichat.New(openaichat.Config{Name: "demo", BaseURL: ts.URL, Profile: &prof,
		Options: openaichat.Options{SessionHeader: true, CacheKeyBody: true}})

	sdir := filepath.Join(dir, "session")
	m := model
	s, err := session.New(ctx, session.Options{
		Cwd: ws, Root: ws, Home: filepath.Join(dir, "home"), Dir: sdir,
		Provider: client, ModelInfo: &m, Model: m.ID,
		Mode: perm.ModeYolo, NoWeb: true, TrustProject: true, Offline: true,
		Agents: &tree.Policy{MaxChildren: o.Topics + maxWriters + 1},
	})
	if err != nil {
		return nil, err
	}
	defer s.Close()

	fmt.Fprintf(out, "Sleipnir demo: an agent and its children write a handbook of %d topics, against a cache-faithful mock endpoint.\n", o.Topics)
	fmt.Fprintf(out, "Everything but the model is real: tools, permissions, layers, the agent tree, accounting.\n\n")

	rctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	start := time.Now()
	res, err := s.Run(rctx, "The handbook has one document per topic in docs/. Survey every topic, write a short summary of each into summaries/, and have the result reviewed.")
	if err != nil {
		return nil, fmt.Errorf("demo run: %w", err)
	}
	rep := &Report{Dir: sdir, Workspace: ws, Elapsed: time.Since(start)}
	if err := s.Close(); err != nil {
		return nil, err
	}
	if err := analyse(sdir, rep); err != nil {
		return nil, err
	}
	if files, err := filepath.Glob(filepath.Join(ws, "summaries", "*.md")); err == nil {
		for _, f := range files {
			rep.Summaries = append(rep.Summaries, filepath.Base(f))
		}
		sort.Strings(rep.Summaries)
	}
	rep.print(out, res.Text)
	return rep, nil
}

// freshDirs creates each of names in dir, none of which may exist yet. The demo trusts its workspace (its configuration, hooks
// and MCP servers), runs git in it and keeps its approvals in its home: a tree someone else prepared under --dir could supply
// all of that, or links that send the demo's writes elsewhere, so the demo only ever works in directories it made itself.
func freshDirs(dir string, names ...string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.Mkdir(p, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("demo: %s exists already: the demo builds its workspace in fresh directories; remove it or choose another --dir", p)
			}
			return err
		}
	}
	return nil
}

// writeWorkspace creates the handbook the agents work on.
func writeWorkspace(root string, topics int) error {
	files := map[string]string{
		"README.md": "# Handbook\n\nOne document per topic under docs/. Summaries go to summaries/, one file per topic.\n",
		"AGENTS.md": "# Conventions\n\n- A summary is three bullet points, present tense, no marketing words.\n- Never edit docs/; write only under summaries/.\n",
	}
	for i := 1; i <= topics; i++ {
		files[fmt.Sprintf("docs/topic-%d.md", i)] = fmt.Sprintf("# Topic %d\n\nTopic %d explains how area %d of the system works: its inputs, its guarantees and the mistakes people make.\n\n%s\n", i, i, i, filler(i))
	}
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}
	return os.MkdirAll(filepath.Join(root, "summaries"), 0o755)
}

// filler generates deterministic synthetic rules for demo prompt volume; the text is fixture
// content.
func filler(i int) string {
	var b strings.Builder
	for j := 1; j <= 6; j++ {
		fmt.Fprintf(&b, "Rule %d.%d: callers of area %d must handle case %d explicitly, and must not assume the previous call succeeded.\n", i, j, i, j)
	}
	return b.String()
}

// ---- the script ----

var (
	childRe   = regexp.MustCompile(`You are ([a-z0-9][a-z0-9-]*), started by `)
	docRe     = regexp.MustCompile(`docs/topic-(\d+)\.md`)
	topicsRe  = regexp.MustCompile(`\[topics: ([0-9 ]+)\]`)
	numbersRe = regexp.MustCompile(`\d+`)
	// maxWriters bounds the children that write summaries; each takes a share of the topics.
	maxWriters = 4
)

type script struct {
	topics int
	mu     sync.Mutex
}

// newScript creates a demo script with the requested number of work topics.
func newScript(topics int) *script { return &script{topics: topics} }

// call JSON-encodes known demo arguments into a mock tool call; arguments must be
// JSON-marshalable.
func call(id, name string, args any) mock.ToolCall {
	b, _ := json.Marshal(args)
	return mock.ToolCall{ID: id, Name: name, Args: string(b)}
}

// assistantTurns counts assistant-role messages in a mock request.
func assistantTurns(c *mock.Call) int {
	n := 0
	for _, m := range c.Messages {
		if m.Role == "assistant" {
			n++
		}
	}
	return n
}

// childID is the id of the child agent that sent a request, as its assignment says ("" for the main agent), read the way a
// model would read it.
func childID(c *mock.Call) string {
	if m := childRe.FindStringSubmatch(c.System); m != nil {
		return m[1]
	}
	for _, msg := range c.Messages {
		if msg.Role == "tool" {
			continue
		}
		if m := childRe.FindStringSubmatch(msg.Content); m != nil {
			return m[1]
		}
	}
	return ""
}

// firstUser is the first user message of a request: a child's prompt from its parent.
func firstUser(c *mock.Call) string {
	for _, m := range c.Messages {
		if m.Role == "user" {
			return m.Content
		}
	}
	return ""
}

// stoppedWaiting is what the agent tool says when a wait ran out before the children it waited for were done.
const stoppedWaiting = "Stopped waiting after"

// rewait is the reply of a scripted agent whose last wait ran out while children were still working: the same wait again,
// with an id that rewaits counts. ok is false when the newest tool result is no such wait.
func rewait(c *mock.Call) (r mock.Reply, ok bool) {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		m := c.Messages[i]
		if m.Role == "tool" {
			if !strings.Contains(m.Content, stoppedWaiting) {
				return mock.Reply{}, false
			}
			continue
		}
		if m.Role != "assistant" {
			return mock.Reply{}, false
		}
		for j := len(m.ToolCalls) - 1; j >= 0; j-- {
			if tc := m.ToolCalls[j]; tc.Name == "agent" && strings.Contains(tc.Args, `"wait"`) {
				return mock.Reply{Text: "Waiting for the rest.", ToolCalls: []mock.ToolCall{{ID: strings.TrimSuffix(tc.ID, againSuffix) + againSuffix, Name: "agent", Args: tc.Args}}}, true
			}
		}
		return mock.Reply{}, false
	}
	return mock.Reply{}, false
}

// againSuffix marks the id of a repeated wait.
const againSuffix = "-again"

// rewaits counts the repeated waits of a scripted agent's thread, for a script that counts its steps by its turns.
func rewaits(c *mock.Call) int {
	n := 0
	for _, m := range c.Messages {
		if m.Role == "assistant" && len(m.ToolCalls) == 1 && strings.HasSuffix(m.ToolCalls[0].ID, againSuffix) {
			n++
		}
	}
	return n
}

// spawn is a call of the agent tool that starts a child.
func spawn(id, name, work, prompt string) mock.ToolCall {
	// A scripted child is told apart by its first message, so it starts fresh: a forked one would begin with its parent's.
	return call(id, "agent", map[string]any{"action": "spawn", "name": name, "work": work, "prompt": prompt, "context": "fresh"})
}

// wait is a call of the agent tool that waits for every child of the caller.
func wait(id string, sec int) mock.ToolCall {
	return call(id, "agent", map[string]any{"action": "wait", "timeout_sec": sec})
}

// respond plays whichever agent is asking: the main agent, or a child known by the id its role text names.
func (s *script) respond(c *mock.Call) mock.Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := childID(c)
	n := assistantTurns(c)
	switch {
	case id == "":
		return s.main(c, n)
	case strings.HasPrefix(id, "scout-"):
		return s.scout(n, id, firstUser(c))
	case strings.HasPrefix(id, "writer-"):
		return s.writer(n, id, firstUser(c))
	case strings.HasPrefix(id, "reviewer-"):
		return s.reviewer(n, id)
	}
	return mock.Reply{Text: "nothing to do"}
}

// chunks splits the topics 1..n among the writers, in order.
func chunks(n, writers int) [][]int {
	out := make([][]int, writers)
	for t := 1; t <= n; t++ {
		w := (t - 1) * writers / n
		out[w] = append(out[w], t)
	}
	return out
}

// writers assigns one writer per two topics, bounded by maxWriters.
func (s *script) writers() int { return min(maxWriters, s.topics/2) }

// main plays the main agent: it starts a read-only scout per topic, then writers that share the topics, then a reviewer,
// waiting for each group's reports before it starts the next.
func (s *script) main(c *mock.Call, n int) mock.Reply {
	if r, ok := rewait(c); ok {
		return r
	}
	n -= rewaits(c)
	switch n {
	case 0: // survey every topic in parallel: scouts are read-only
		var calls []mock.ToolCall
		for i := 1; i <= s.topics; i++ {
			calls = append(calls, spawn(fmt.Sprintf("s%d", i), "scout", "research",
				fmt.Sprintf("Survey docs/topic-%d.md: read it and report its rules in one line.", i)))
		}
		return mock.Reply{Text: fmt.Sprintf("Splitting the survey among %d read-only children.", s.topics), ToolCalls: calls}
	case 2: // hand each writer its own topics and its own files
		var calls []mock.ToolCall
		for j, topics := range chunks(s.topics, s.writers()) {
			var nums []string
			for _, t := range topics {
				nums = append(nums, strconv.Itoa(t))
			}
			calls = append(calls, spawn(fmt.Sprintf("c%d", j+1), "writer", "docs",
				fmt.Sprintf("Write the summaries for topics %s [topics: %s]: one file per topic under summaries/, as AGENTS.md says.", strings.Join(nums, ", "), strings.Join(nums, " "))))
		}
		return mock.Reply{Text: "The surveys are in; starting the writers.", ToolCalls: calls}
	case 4:
		return mock.Reply{Text: "The summaries are written; asking for a review.", ToolCalls: []mock.ToolCall{
			spawn("rv", "reviewer", "review", "Review every summary under summaries/ against the conventions in AGENTS.md.")}}
	case 1, 3, 5:
		return mock.Reply{Text: "Waiting for their reports.", ToolCalls: []mock.ToolCall{wait(fmt.Sprintf("w%d", n), 120)}}
	}
	return mock.Reply{Text: fmt.Sprintf("Done: %d topics surveyed and summarised, and the summaries were reviewed.", s.topics)}
}

// scout reads the topic its prompt names and reports on it.
func (s *script) scout(n int, id, prompt string) mock.Reply {
	topic := "1"
	if m := docRe.FindStringSubmatch(prompt); m != nil {
		topic = m[1]
	}
	if n == 0 {
		return mock.Reply{Text: "reading", ToolCalls: []mock.ToolCall{call("r"+id, "read", map[string]any{"path": "docs/topic-" + topic + ".md"})}}
	}
	return mock.Reply{Text: "topic " + topic + ": six rules, each about handling one case explicitly"}
}

// writer reads the sources of its topics, writes a summary of each, checks them and reports.
func (s *script) writer(n int, id, prompt string) mock.Reply {
	var topics []string
	if m := topicsRe.FindStringSubmatch(prompt); m != nil {
		topics = numbersRe.FindAllString(m[1], -1)
	}
	switch n {
	case 0:
		var calls []mock.ToolCall
		for _, t := range topics {
			calls = append(calls, call("r"+id+t, "read", map[string]any{"path": "docs/topic-" + t + ".md"}))
		}
		return mock.Reply{Text: "reading the sources", ToolCalls: calls}
	case 1:
		var calls []mock.ToolCall
		for _, t := range topics {
			body := fmt.Sprintf("# Topic %s\n\n- Area %s has inputs, guarantees and known mistakes.\n- Callers handle each case explicitly.\n- Never assume the previous call succeeded.\n", t, t)
			calls = append(calls, call("w"+id+t, "write", map[string]any{"path": "summaries/topic-" + t + ".md", "content": body}))
		}
		return mock.Reply{Text: "writing", ToolCalls: calls}
	case 2:
		return mock.Reply{Text: "checking", ToolCalls: []mock.ToolCall{call("l"+id, "bash", map[string]any{"command": "wc -l summaries/*.md"})}}
	}
	return mock.Reply{Text: "wrote the summaries for topics " + strings.Join(topics, ", ")}
}

// reviewer reads a summary against the conventions and reports.
func (s *script) reviewer(n int, id string) mock.Reply {
	if n == 0 {
		return mock.Reply{Text: "looking", ToolCalls: []mock.ToolCall{call("l"+id, "read", map[string]any{"path": "summaries/topic-1.md"})}}
	}
	return mock.Reply{Text: "every summary has three bullets"}
}

// ---- measurement ----

// analyse reads the recorded session and totals what the run cost, at the demo's
// prices (the mock's own price table is irrelevant to the comparison), and which
// children were started and how their last turns ended.
func analyse(dir string, rep *Report) error {
	agents := map[string]bool{}
	seenFirst := map[string]bool{}
	children := map[string]string{} // child id: its last state
	var firstReads float64
	err := events.Scan(filepath.Join(dir, "events.jsonl"), func(e events.Event) error {
		switch e.Type {
		case tree.EventSpawn:
			children[e.Agent] = tree.StateQueued
			return nil
		case tree.EventState:
			var st struct {
				State string `json:"state"`
			}
			if json.Unmarshal(e.Data, &st) == nil {
				if _, ok := children[e.Agent]; ok {
					children[e.Agent] = st.State
				}
			}
			return nil
		case events.TypeModelResponse:
		default:
			return nil
		}
		var m struct {
			Req   string     `json:"req"`
			Hit   float64    `json:"hit_ratio"`
			Usage core.Usage `json:"usage"`
		}
		if err := json.Unmarshal(e.Data, &m); err != nil {
			return err
		}
		u := m.Usage
		rep.Requests++
		rep.Usage.Input += u.InputTokens
		rep.Usage.CacheRead += u.CacheReadTokens
		rep.Usage.CacheWrite += u.CacheWrite5mTokens + u.CacheWrite1hTokens
		rep.Usage.Output += u.OutputTokens
		rep.CostUSD += prices.USD(u)
		total := u.InputTokens + u.CacheReadTokens + u.CacheWrite5mTokens + u.CacheWrite1hTokens
		rep.NoCacheUSD += (float64(total)*prices.InputPerM + float64(u.OutputTokens)*prices.OutputPerM) / 1e6
		agents[e.Agent] = true
		if strings.HasSuffix(m.Req, ".1") && e.Agent != "" && !seenFirst[e.Agent] {
			seenFirst[e.Agent] = true
			if e.Agent != session.RootAgent {
				rep.FirstRequests++
				if m.Hit >= 0.5 {
					rep.FirstReads++
				}
			}
			// Without a shared prefix this request would have found nothing to read.
			firstReads += float64(u.CacheReadTokens) * (prices.InputPerM - prices.CacheReadPerM) / 1e6
		}
		return nil
	})
	if err != nil {
		return err
	}
	rep.Agents = len(agents)
	rep.Children = len(children)
	for _, st := range children {
		if st == tree.StateIdle {
			rep.ChildrenDone++
		}
	}
	rep.NoShareUSD = rep.CostUSD + firstReads
	if t := rep.Usage.Input + rep.Usage.CacheRead + rep.Usage.CacheWrite; t > 0 {
		rep.HitRatio = float64(rep.Usage.CacheRead) / float64(t)
	}
	return nil
}

// print renders demo outcomes, synthetic cache costs, stated pricing assumptions, and replay
// locations.
func (r *Report) print(w io.Writer, final string) {
	fmt.Fprintf(w, "main agent: %s\n\n", strings.TrimSpace(final))
	fmt.Fprintf(w, "  agents             %d (the main agent and %d children)\n", r.Agents, r.Agents-1)
	fmt.Fprintf(w, "  children           %d of %d finished their work\n", r.ChildrenDone, r.Children)
	fmt.Fprintf(w, "  summaries written  %d\n", len(r.Summaries))
	fmt.Fprintf(w, "  model requests     %d in %s\n", r.Requests, r.Elapsed.Round(time.Millisecond))
	fmt.Fprintf(w, "  input tokens       %d read from cache, %d written, %d uncached (hit ratio %.0f%%)\n", r.Usage.CacheRead, r.Usage.CacheWrite, r.Usage.Input, 100*r.HitRatio)
	fmt.Fprintf(w, "  children's first requests served from the shared prefix   %d of %d\n", r.FirstReads, r.FirstRequests)
	fmt.Fprintf(w, "  cost               $%.4f\n", r.CostUSD)
	fmt.Fprintf(w, "    if every agent kept a private cache   $%.4f (%.0f%% less with the shared prefix)\n", r.NoShareUSD, pctLess(r.CostUSD, r.NoShareUSD))
	fmt.Fprintf(w, "    with no caching at all                $%.4f (%.0f%% less)\n", r.NoCacheUSD, pctLess(r.CostUSD, r.NoCacheUSD))
	fmt.Fprintf(w, "\nPrices are round demo numbers ($%.2f/M input, $%.3f/M cached, $%.2f/M output); the model is a script.\n", prices.InputPerM, prices.CacheReadPerM, prices.OutputPerM)
	fmt.Fprintf(w, "Workspace: %s\nRecorded session: %s\nSee it again: sleipnir replay %s\n", r.Workspace, r.Dir, r.Dir)
}

// pctLess computes percentage reduction from a positive baseline, returning zero for nonpositive
// baselines.
func pctLess(actual, base float64) float64 {
	if base <= 0 {
		return 0
	}
	return 100 * (1 - actual/base)
}
