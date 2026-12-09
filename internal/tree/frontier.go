package tree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/acp"
	"github.com/anemos-labs/sleipnir/internal/perm"
)

// Frontier help: the agents of a session, which run on the models the person chose (often open-weight ones), may ask an external
// frontier agent (Claude Code, Codex, any ACP agent the person names) one question at a time, when the person allowed it for the
// session. It is off unless turned on: while off, no agent can reach a frontier agent by itself, whatever its tool list holds. A
// question is cheap where a delegated task is not, and it carries only what the asking agent wrote: by default the frontier agent
// starts in an empty folder, gets no file access from Sleipnir, and has every tool it asks for refused. The frontier agent is a host
// process with the person's own permissions, which Sleipnir does not confine: these limits hold for what it asks Sleipnir for.

// Frontier access levels.
const (
	// AccessQuestion gives the frontier agent the question alone: an empty folder, no file access, every tool request refused.
	AccessQuestion = "question"
	// AccessRead lets it read the asking agent's directory to answer (plan from a few files, critique a design): it may not change a
	// file or run a command.
	AccessRead = "read"
)

// DefaultFrontierCalls is how many questions a session may ask in all when the person sets no number.
const DefaultFrontierCalls = 5

// FrontierPreset is a ready-made answer to "when should the agents ask", which the person may pick and then edit.
type FrontierPreset struct {
	ID, Name, Text string
}

// FrontierPresets are the ways of using frontier help the interfaces offer, the first the default. They follow how people split work
// between strong and cheap models: escalate on observed failure, a strong architect with cheap editors, a strong critic of cheap
// work, and short knowledge questions.
var FrontierPresets = []FrontierPreset{
	{"stuck", "When stuck", "Ask a frontier agent only when the models you have hit a wall: a task that failed several times across different " +
		"models, an error you cannot explain after trying, or a loop of fixes that do not hold. Describe what was tried and how it failed, " +
		"and ask for the cause and the next step. Do not hand it work to do."},
	{"architect", "Architect", "Before a large or risky change (a new module, a migration, a concurrency or security design), ask a frontier " +
		"agent for the plan: give it the goal, the constraints and the interfaces involved, and ask for the steps, the risks and how to " +
		"test them. The models you have implement the plan; ask again only when it does not hold."},
	{"critic", "Critic", "The models you have plan and build. At a milestone (a finished plan, a change ready to merge), ask a frontier agent " +
		"to critique it: give it the plan or a summary of the change and the parts that worry you, and ask what is wrong or missing. " +
		"Fix what holds; do not ask it to rewrite the work."},
	{"knowledge", "Knowledge", "Ask a frontier agent short questions of knowledge the models you have get wrong or are unsure of: how a " +
		"library or API behaves, what an error message means, which of two approaches is sound. One question per ask, with the few " +
		"lines it is about."},
}

// DefaultFrontierGuidance is when the agents are told to ask, when the person writes nothing else: the first preset's text.
var DefaultFrontierGuidance = FrontierPresets[0].Text

// Frontier is what a session allows its agents to ask of frontier agents. The zero value is off.
type Frontier struct {
	// Agents are the external agents that may be asked (ExternalPrefix refs with their commands); empty: frontier help is off.
	Agents []ModelRule
	// Access is AccessQuestion (the default, also for "") or AccessRead.
	Access string
	// MaxCalls bounds the questions of the session (0: DefaultFrontierCalls).
	MaxCalls int
	// Guidance says when to ask ("" : DefaultFrontierGuidance).
	Guidance string
}

// On reports whether any frontier agent may be asked.
func (f Frontier) On() bool { return len(f.Agents) > 0 }

// calls is the session's limit of questions.
func (f Frontier) calls() int {
	if f.MaxCalls > 0 {
		return f.MaxCalls
	}
	return DefaultFrontierCalls
}

// read reports whether the frontier agent may read the asking agent's directory.
func (f Frontier) read() bool { return strings.EqualFold(strings.TrimSpace(f.Access), AccessRead) }

// guidance is the text that says when to ask: the person's words, or the text of the preset they name by its id.
func (f Frontier) guidance() string {
	g := strings.TrimSpace(f.Guidance)
	if g == "" {
		return DefaultFrontierGuidance
	}
	for _, p := range FrontierPresets {
		if strings.EqualFold(g, p.ID) {
			return p.Text
		}
	}
	return g
}

// Context is what every agent of the session is told about frontier help: that it is off, or who may be asked, how often, what the
// frontier agent sees, and when to ask.
func (f Frontier) Context() string {
	if !f.On() {
		return "# Frontier help\n\nAsking an external frontier agent is off in this session (agent action ask is refused): work it out with the models you have."
	}
	var names []string
	for _, r := range f.Agents {
		names = append(names, strings.TrimPrefix(r.Ref, ExternalPrefix))
	}
	var b strings.Builder
	b.WriteString("# Frontier help\n\n")
	fmt.Fprintf(&b, "You may ask a frontier agent (%s) one question at a time with agent action ask (prompt: the question; model: which one). ", strings.Join(names, ", "))
	fmt.Fprintf(&b, "The whole session may ask %d questions; each is costly and leaves this machine, so ask sparingly and never rely on it. ", f.calls())
	if f.read() {
		b.WriteString("It may read the files of your directory to answer, and may change nothing and run nothing. ")
	} else {
		b.WriteString("It sees only the text of your question, no file of the project: put in what it needs (the error, the few lines, the options) and nothing more. ")
	}
	b.WriteString("Never put a secret, a key, a token, personal data or a whole file in a question.\n\n")
	b.WriteString("When to ask: " + f.guidance())
	return b.String()
}

// Limits of a question and its answer.
const (
	maxQuestion = 16000 // characters (code points) of a question: a question, not a project
	maxAnswer   = 30000 // characters (code points) of an answer kept for the asking agent
	askTimeout  = 10 * time.Minute
	askPreamble = "Another coding agent, which works with weaker models, consults you. Answer its question below concisely and concretely: what to do, and why. "
	askNoFiles  = "You have no access to its project: answer from the question alone. Do not use tools, and do not read, list or search " +
		"any file or folder on this machine, in your working directory or outside it; every tool request will be refused.\n\n"
	askReadFiles = "You may read the files of your working directory, which is its project, and nothing outside it: do not read, list or " +
		"search any other folder of this machine (the home folder, other projects, configuration, credentials). You may not change " +
		"anything or run commands.\n\n"
)

// AskTool is the tool name of a question to a frontier agent in a permission request: it leaves this machine, so the session's
// permissions judge it as network access before the frontier agent starts.
const AskTool = "frontier_ask"

// Ask puts one question from caller to a frontier agent (model: its name, with or without the acp: prefix; "": the one asked least)
// and returns the answer. It is refused while frontier help or delegation is off, once the session's questions are used up, for a
// question that is empty or too long, and when the session's permissions refuse it (Deps.Perm, asked before anything starts).
func (t *Tree) Ask(ctx context.Context, caller, model, question string) (string, error) {
	f := t.d.Frontier
	if !f.On() || t.pol.Off {
		return "", errors.New("asking a frontier agent is off in this session; the person turns it on for a session (Frontier help in New session, or agents.frontier.enabled). Work it out with the models you have")
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return "", errors.New("ask needs a prompt: the question, with what the frontier agent needs to answer it")
	}
	if n := utf8.RuneCountInString(question); n > maxQuestion {
		return "", fmt.Errorf("the question has %d characters; at most %d: ask a question, not a project, and put in only what it needs", n, maxQuestion)
	}
	if t.d.NoExternal != nil {
		if why := t.d.NoExternal(); why != "" {
			return "", fmt.Errorf("a frontier agent cannot start: %s", why)
		}
	}
	t.mu.Lock()
	if t.asked >= f.calls() {
		t.mu.Unlock()
		return "", fmt.Errorf("this session has asked its %d questions; the person allows more in the session's settings. Work it out with the models you have", f.calls())
	}
	rule, err := t.frontierLocked(model)
	if err != nil {
		t.mu.Unlock()
		return "", err
	}
	if rule.Command == "" {
		// no agent can start: the question is refused before the person is asked to let it leave the machine
		t.mu.Unlock()
		return "", noCommand(rule)
	}
	dir, role := "", "" // the main agent has the session's own permissions; a child those of its role as well
	n := t.nodes[caller]
	if n != nil {
		role = n.role()
	}
	if f.read() {
		if n != nil {
			dir = n.Dir
		} else {
			dir = t.d.RootDir
		}
	}
	t.mu.Unlock()
	if err := t.askAllowed(ctx, caller, role, rule, question, dir); err != nil {
		return "", err
	}
	t.mu.Lock()
	if t.asked >= f.calls() { // another agent asked while this one waited for the answer to its permission request
		t.mu.Unlock()
		return "", fmt.Errorf("this session has asked its %d questions; the person allows more in the session's settings. Work it out with the models you have", f.calls())
	}
	// The question is reserved now, so concurrent askers cannot pass the limit together, and spent (recorded in the log, where
	// the session's limit holds across a resume) only once it is sent. A frontier agent that could not start or begin a
	// conversation never received it: the reservation is given back.
	t.asked++
	if t.askedBy == nil {
		t.askedBy = map[string]int{}
	}
	t.askedBy[rule.Ref]++
	t.mu.Unlock()
	sent := false
	answer, err := t.consult(ctx, rule, question, dir, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		sent = true
		t.emitLocked(EventAsk, caller, map[string]any{"frontier": rule.Ref})
	})
	if !sent {
		t.mu.Lock()
		t.asked--
		t.askedBy[rule.Ref]--
		t.mu.Unlock()
	}
	return answer, err
}

// noCommand is the refusal of a question to a frontier agent the ACP registry could not resolve to a command.
func noCommand(rule ModelRule) error {
	return fmt.Errorf("%s has no command: the ACP registry could not resolve it; install it or give its command in agents.frontier", rule.Ref)
}

// askAllowed puts a question to the session's permissions before the frontier agent starts: network access of tool AskTool, with
// the agent asked, what it may read and the question as its input, under the caller's role (a child's role profile judges it too).
// With no permissions (Deps.Perm nil) it is refused.
func (t *Tree) askAllowed(ctx context.Context, caller, role string, rule ModelRule, question, dir string) error {
	name := strings.TrimPrefix(rule.Ref, ExternalPrefix)
	if t.d.Perm == nil {
		return fmt.Errorf("asking %s is refused: this session has no permissions to ask", name)
	}
	access := AccessQuestion
	if dir != "" {
		access = AccessRead
	}
	in, _ := json.Marshal(map[string]string{"agent": name, "access": access, "question": question})
	req := perm.Request{Agent: caller, Role: role, Tool: AskTool, Summary: "ask the frontier agent " + name + " a question (" + access + " access)",
		Input: in, Network: true, Cwd: dir}
	if d := t.d.Perm.Check(ctx, req); !d.Allow {
		why := strings.TrimSpace(d.Reason)
		if why == "" {
			why = "the session's permissions refuse it"
		}
		return fmt.Errorf("asking %s is refused: %s. Work it out with the models you have", name, why)
	}
	return nil
}

// frontierLocked is the frontier agent named (with or without the acp: prefix), or the one asked least so far, the first on a tie.
func (t *Tree) frontierLocked(model string) (ModelRule, error) {
	f := t.d.Frontier
	want := strings.TrimPrefix(strings.TrimSpace(model), ExternalPrefix)
	if want != "" && !noPreference[strings.ToLower(want)] {
		var names []string
		for _, r := range f.Agents {
			name := strings.TrimPrefix(r.Ref, ExternalPrefix)
			if strings.EqualFold(name, want) {
				return r, nil
			}
			names = append(names, name)
		}
		return ModelRule{}, fmt.Errorf("%s is not a frontier agent of this session; ask one of: %s", want, strings.Join(names, ", "))
	}
	best := f.Agents[0]
	for _, r := range f.Agents[1:] {
		if t.askedBy[r.Ref] < t.askedBy[best.Ref] {
			best = r
		}
	}
	return best, nil
}

// consult starts rule's agent, asks it question and returns its answer. dir is the directory it may read ("": it gets an empty
// folder of its own, no file access, and every tool request refused). sending is called once, when the frame carrying the question
// has been written to the agent: an error returned without that call means the question never left this machine (a connection
// that closed before the prompt was written among them), while an answer that fails after the write keeps the question spent.
func (t *Tree) consult(ctx context.Context, rule ModelRule, question, dir string, sending func()) (string, error) {
	if rule.Command == "" {
		return "", noCommand(rule)
	}
	read := dir != ""
	if !read {
		tmp, err := os.MkdirTemp("", "sleipnir-ask-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmp)
		dir = tmp
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	var env []string
	if t.d.ExternalEnv != nil {
		env = t.d.ExternalEnv()
	}
	p, err := acp.StartProcess(ctx, acp.ProcessSpec{Command: rule.Command, Args: rule.Args, Dir: dir, Env: env})
	if err != nil {
		return "", fmt.Errorf("could not start %s: %w", rule.Ref, err)
	}
	defer p.Close(2 * time.Second)
	// the answer grows in the client's reader while Prompt may return on a cancellation: the builder is read and written under mu
	var (
		mu     sync.Mutex
		answer strings.Builder
	)
	got := func() string {
		mu.Lock()
		defer mu.Unlock()
		return answer.String()
	}
	hooks := acp.ClientHooks{
		Update: func(_ string, u acp.SessionUpdate) {
			if u.Kind != acp.UpdateMessageChunk || u.Content == nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if answer.Len() < 4*maxAnswer { // bytes: room for maxAnswer characters of any script
				answer.WriteString(u.Content.Text)
			}
		},
		Permission: func(_ context.Context, r acp.RequestPermissionRequest) string { return askPermission(r, read, dir) },
		BeforeWrite: func(string) error {
			return errors.New("a frontier agent that is asked a question changes nothing")
		},
	}
	if read {
		hooks.FsRoot = dir
	}
	w := &promptWrites{w: p.Writer()}
	c := acp.NewClient(p.Reader(), w, hooks)
	go func() { _ = c.Serve(ctx) }()
	if err := c.Initialize(ctx, acp.Implementation{Name: "sleipnir", Version: "1"}); err != nil {
		return "", fmt.Errorf("%s did not start a conversation: %w%s", rule.Ref, err, stderrTail(p))
	}
	sid, err := c.NewSession(ctx, dir, nil)
	if err != nil {
		return "", fmt.Errorf("%s did not start a conversation: %w%s", rule.Ref, err, stderrTail(p))
	}
	pre := askPreamble + askNoFiles
	if read {
		pre = askPreamble + askReadFiles
	}
	w.arm(sending)
	_, perr := c.Prompt(ctx, sid, pre+question)
	if perr != nil && strings.TrimSpace(got()) == "" {
		return "", fmt.Errorf("%s gave no answer: %w%s", rule.Ref, perr, stderrTail(p))
	}
	return answerText(got(), perr, rule.Ref)
}

// promptWrites passes a client's frames to the agent and reports the first session/prompt request it wrote whole: the moment a
// question leaves this machine. A request the connection refused before writing it (closed, or a failed write) is not reported.
// The ACP connection writes each frame with one Write, and a JSON string escapes its quotes, so the method marker is matched
// only where it names the request's method.
type promptWrites struct {
	w       io.Writer
	mu      sync.Mutex
	sending func()
}

// promptMarker is how the method of a session/prompt request appears in its encoded frame.
var promptMarker = []byte(`"method":"` + acp.MethodSessionPrompt + `"`)

// arm makes the next whole write of a session/prompt request call sending, once.
func (p *promptWrites) arm(sending func()) {
	p.mu.Lock()
	p.sending = sending
	p.mu.Unlock()
}

// Write writes b and, when it was a session/prompt request written in full while armed, calls the armed function.
func (p *promptWrites) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	if err == nil && n == len(b) && bytes.Contains(b, promptMarker) {
		p.mu.Lock()
		sending := p.sending
		p.sending = nil
		p.mu.Unlock()
		if sending != nil {
			sending()
		}
	}
	return n, err
}

// answerText is the answer kept for the asking agent: at most maxAnswer characters, cut between characters, and marked as unfinished
// when the conversation failed after part of it arrived (perr: the frontier agent stopped, or ran out of time).
func answerText(got string, perr error, ref string) (string, error) {
	text := strings.TrimSpace(got)
	if text == "" {
		return "", fmt.Errorf("%s gave no answer", ref)
	}
	if r := []rune(text); len(r) > maxAnswer {
		text = string(r[:maxAnswer]) + "\n[the answer was longer and is cut here]"
	}
	if perr != nil {
		text += "\n[the answer is unfinished: " + oneLine(perr.Error(), 200) + "]"
	}
	return text, nil
}

// askPermission answers a frontier agent's tool request: with read access a read or a search of dir is allowed once, and refused when a
// path it names (its locations, or a path argument of its input) is outside dir; everything else (an edit, a command, a fetch, any
// tool with no read access) is refused. A read or search that names no path works in the agent's working directory, dir.
func askPermission(r acp.RequestPermissionRequest, read bool, dir string) string {
	pick := func(kinds ...string) string {
		for _, k := range kinds {
			for _, o := range r.Options {
				if o.Kind == k {
					return o.OptionID
				}
			}
		}
		return ""
	}
	if read && (r.ToolCall.Kind == "read" || r.ToolCall.Kind == "search") && withinDir(dir, toolPaths(r.ToolCall)) {
		return pick(acp.AllowOnce)
	}
	return pick(acp.RejectOnce, acp.RejectAlways)
}

// stderrTail is the end of what an agent printed on its error stream, as a clause ("" when it printed nothing).
func stderrTail(p *acp.Process) string {
	s := strings.TrimSpace(p.Stderr())
	if s == "" {
		return ""
	}
	if len(s) > 400 {
		s = s[len(s)-400:]
	}
	return " (it said: " + oneLine(s, 400) + ")"
}

// RestoreAsked counts the questions a resumed session spent before (the frontier agent of each, from the agent.ask events of its log)
// against the session's limit, and in the spread over frontier agents.
func (t *Tree) RestoreAsked(frontiers []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ref := range frontiers {
		t.asked++
		if t.askedBy == nil {
			t.askedBy = map[string]int{}
		}
		t.askedBy[ref]++
	}
}

// toolPaths are the paths a tool call may name: its locations and every string of its input, at any depth. A frontier agent's
// tools name their paths under arguments of their own choosing (path, root, folder, include, a glob pattern), so no list of
// argument names can be complete: every string is judged as a path, and one that would leave the directory refuses the call. A
// string that is no path (a search term) resolves inside the directory and costs nothing.
func toolPaths(tc acp.ToolCallRef) []string {
	var out []string
	for _, l := range tc.Locations {
		out = append(out, l.Path)
	}
	var in any
	if json.Unmarshal(tc.RawInput, &in) != nil {
		return out
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(in)
	return out
}

// withinDir reports whether every path lies inside dir (a relative path is taken from dir; links are followed where they exist).
func withinDir(dir string, paths []string) bool {
	if dir == "" {
		return false
	}
	root := realOrClean(dir)
	for _, p := range paths {
		p = strings.TrimPrefix(p, "file://")
		if p == "" {
			continue
		}
		// a path with blanks at its ends, or with a .. in it, is refused rather than interpreted: trimmed or cleaned it could name
		// another file than the one opened (a sibling "dir ", a link followed by ..)
		// a path that starts with ~ is the home folder to a tool that expands it, whatever it means as a relative path
		if strings.HasPrefix(p, "~") || strings.TrimSpace(p) != p || slices.Contains(strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == filepath.Separator }), "..") {
			return false
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		if rel, err := filepath.Rel(root, realOrClean(p)); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false
		}
	}
	return true
}

// realOrClean is p with its links followed, or cleaned where it does not exist (the nearest existing folder above it resolved).
func realOrClean(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	if parent := filepath.Dir(p); parent != p {
		return filepath.Join(realOrClean(parent), filepath.Base(p))
	}
	return p
}
