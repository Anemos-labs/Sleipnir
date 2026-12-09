package tree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/acp"
	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// ReadOnlyRole is the permission role of a read-only child: the session's engine holds it to plan mode.
const ReadOnlyRole = "readonly"

// clientInfo is how the tree introduces itself to its children.
var clientInfo = acp.Implementation{Name: "sleipnir-tree", Version: "1"}

// HandshakeTimeout bounds how long a child agent may take to start the protocol and open its session (a package runner such as
// npx may first download the agent).
var HandshakeTimeout = 3 * time.Minute

// connect prepares a child's directory and connection, then marks it ready. A failure is kept in connErr; the turn that
// waits for it reports it.
func (t *Tree) connect(n *Node, brief string) {
	defer close(n.ready)
	// A close ends the connection at whatever step it is: making the worktree, starting the agent's process (which may take
	// seconds on a loaded machine) or the handshake. A close that came before this point stops it at once.
	ctx, stop := context.WithCancel(t.ctx)
	defer stop()
	t.mu.Lock()
	n.stopConnect = stop
	closing := n.closing
	t.mu.Unlock()
	if closing {
		stop()
	}
	if n.Isolation == IsoWorktree {
		parentDir := t.dirOf(n.Parent)
		base, err := t.d.Trees.Base(ctx, parentDir)
		if err != nil {
			n.connErr = fmt.Errorf("could not record the parent's files for a worktree: %w", err)
			return
		}
		wt, dir, err := t.d.Trees.Create(ctx, n.ID, base)
		if err != nil {
			n.connErr = fmt.Errorf("could not make a worktree: %w", err)
			return
		}
		if wt.Base != "" {
			base = wt.Base // a reused worktree's changes are measured from the base it was made at
		}
		t.mu.Lock()
		n.wt, n.base, n.Dir = wt, base, dir
		t.mu.Unlock()
		t.emit(EventWorktree, n.ID, map[string]any{"dir": dir, "base": base})
	}
	if ctx.Err() != nil { // closed while its worktree was made: no agent is started
		n.connErr = errors.New("the child was closed while it was starting")
		return
	}
	var err error
	// the agent itself lives as long as the tree, not as long as this connection step: it is built and started with the tree's
	// context, and a close ends it through disconnect
	if n.External {
		err = t.connectExternal(t.ctx, n)
	} else {
		err = t.connectNative(t.ctx, n, brief)
	}
	if err != nil {
		n.connErr = err
		return
	}
	// An agent that never answers the handshake is given up on, and closing the child ends the wait at once (stopConnect).
	hctx, cancel := context.WithTimeout(ctx, HandshakeTimeout)
	defer cancel()
	if err := n.client.Initialize(hctx, clientInfo); err != nil {
		n.connErr = fmt.Errorf("the agent did not start the protocol: %w%s", err, n.stderr())
		return
	}
	sid, err := n.client.NewSession(hctx, n.Dir, map[string]any{acp.MetaAgent: n.ID})
	if err != nil {
		n.connErr = fmt.Errorf("the agent did not open a session: %w%s", err, n.stderr())
		return
	}
	n.session = sid
}

// stderr is the tail of an external agent's standard error, for an error message.
func (n *Node) stderr() string {
	if n.proc == nil {
		return ""
	}
	if s := strings.TrimSpace(n.proc.Stderr()); s != "" {
		return " (its stderr: " + oneLine(s, 400) + ")"
	}
	return ""
}

// emit records an event outside the lock.
func (t *Tree) emit(typ, id string, data map[string]any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emitLocked(typ, id, data)
}

// connectNative builds a Sleipnir child and serves it over an in-process pipe.
func (t *Tree) connectNative(ctx context.Context, n *Node, brief string) error {
	if t.d.Build == nil {
		return errors.New("this session cannot build agents")
	}
	sink := &nativeSink{t: t, n: n, ui: t.d.UI}
	root := t.d.RootDir
	if n.wt != nil {
		root = n.wt.Path
	}
	spec := ChildSpec{ID: n.ID, Parent: n.Parent, Name: n.Name, Work: n.Work, Depth: n.Depth, Rule: n.rule, Dir: n.Dir, Root: root,
		Tree: n.wt != nil, ReadOnly: n.Isolation == IsoReadOnly, Brief: brief, Definition: n.Definition, Restore: n.restored, Fork: n.Fork && !n.restored, Call: n.call, ForkFrom: n.forkFrom}
	t.mu.Lock()
	n.forkFrom = nil // the child's own conversation holds it from here
	t.mu.Unlock()
	ag, err := t.d.Build(ctx, spec, sink)
	if err != nil {
		return fmt.Errorf("could not build the agent: %w", err)
	}
	cr, cw, ar, aw, closeAll := acp.Pipe()
	na := &nativeAgent{ag: ag, id: n.ID, sink: sink}
	if t.d.Assignment != nil && !n.restored {
		spec.Fork = spec.Fork && ag.Forked() // the card says forked only when the build could fork it
		na.card = t.d.Assignment(spec)
	}
	conn := acp.NewAgentConn(ar, aw, acp.Implementation{Name: "sleipnir", Version: "1"}, na)
	sink.conn = conn
	n.client = acp.NewClient(cr, cw, acp.ClientHooks{})
	t.mu.Lock()
	n.ag, n.native = ag, na
	t.mu.Unlock()
	// the child is attached and reachable through AgentOf: tell the session, so a tool list a load published while this child was
	// being built (and therefore read the old one) reaches it instead of skipping a child that was not attached yet.
	if t.d.Attached != nil {
		t.d.Attached(n.ID, ag)
	}
	n.closeIO = closeAll
	go func() { _ = conn.Serve(t.ctx) }()
	go func() { _ = n.client.Serve(t.ctx) }()
	return nil
}

// connectExternal starts an external ACP agent in the child's directory.
func (t *Tree) connectExternal(ctx context.Context, n *Node) error {
	if t.d.NoExternal != nil {
		if why := t.d.NoExternal(); why != "" {
			return fmt.Errorf("%s cannot start: %s", n.rule.Ref, why)
		}
	}
	t.mu.Lock()
	n.costBase = n.cost // a new connection reports its cost from zero
	t.mu.Unlock()
	var env []string
	if t.d.ExternalEnv != nil {
		env = t.d.ExternalEnv()
	}
	if n.rule.Command == "" {
		return fmt.Errorf("%s has no command: the ACP registry could not resolve it, or agents.models gives none", n.rule.Ref)
	}
	p, err := acp.StartProcess(t.ctx, acp.ProcessSpec{Command: n.rule.Command, Args: n.rule.Args, Dir: n.Dir, Env: env})
	if err != nil {
		return fmt.Errorf("could not start %s: %w", n.rule.Ref, err)
	}
	n.proc = p
	readOnly := n.Isolation == IsoReadOnly
	n.client = acp.NewClient(p.Reader(), p.Writer(), acp.ClientHooks{
		Update: func(_ string, u acp.SessionUpdate) { t.externalUpdate(n, u) },
		Permission: func(ctx context.Context, r acp.RequestPermissionRequest) string {
			return t.externalPermission(ctx, n, r)
		},
		FsRoot: n.Dir,
		BeforeWrite: func(string) error {
			if readOnly {
				return errors.New("this agent is read-only")
			}
			return nil
		},
	})
	go func() { _ = n.client.Serve(t.ctx) }()
	return nil
}

// externalUpdate records an external agent's update and shows it.
func (t *Tree) externalUpdate(n *Node, u acp.SessionUpdate) {
	ui := t.d.UI
	switch u.Kind {
	case acp.UpdateMessageChunk:
		if u.Content == nil {
			return
		}
		t.mu.Lock()
		n.addTextLocked(u.Content.Text)
		t.mu.Unlock()
		if ui != nil {
			ui.Text(n.ID, u.Content.Text)
		}
	case acp.UpdateThoughtChunk:
		if ui != nil && u.Content != nil {
			ui.Thinking(n.ID, u.Content.Text)
		}
	case acp.UpdateToolCall:
		name := toolName(u)
		t.mu.Lock()
		n.text.Reset()
		n.last = oneLine(u.Title, 120)
		if n.toolNames == nil {
			n.toolNames = map[string]string{}
		}
		n.toolNames[u.ToolCallID] = name
		t.mu.Unlock()
		if ui != nil {
			ui.ToolStart(n.ID, core.ToolUse(u.ToolCallID, name, u.RawInput))
		}
	case acp.UpdateToolCallUpdate:
		if u.Status != acp.ToolCompleted && u.Status != acp.ToolFailed {
			return
		}
		// an update usually carries no title: the call ends under the name it started with, not as "tool"
		t.mu.Lock()
		name, started := n.toolNames[u.ToolCallID]
		delete(n.toolNames, u.ToolCallID)
		t.mu.Unlock()
		if !started || u.Title != "" || u.Meta["sleipnir/tool"] != nil {
			name = toolName(u)
		}
		if ui != nil {
			ui.ToolEnd(n.ID, core.ToolUse(u.ToolCallID, name, nil), &tools.Result{Text: clipText(u.ToolText(), 4000), IsError: u.Status == acp.ToolFailed}, 0)
		}
	case acp.UpdateUsage:
		if u.Cost > 0 {
			t.mu.Lock()
			n.cost = max(n.cost, n.costBase+u.Cost)
			running, client, sid := n.state == StateRunning, n.client, n.session
			t.mu.Unlock()
			// an external agent answers to no budget of its own: past the session's, its turn is stopped (its work stays in its
			// tree, kept or merged as any other's)
			if running && client != nil && t.broke() {
				go func() { _ = client.Cancel(sid) }()
			}
		}
	}
}

// shellQuote quotes a word for a POSIX shell when it needs it.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`;&|<>()*?[]{}~#!") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// toolName is the name an external tool call is shown under.
func toolName(u acp.SessionUpdate) string {
	if s, ok := u.Meta["sleipnir/tool"].(string); ok && s != "" {
		return s
	}
	if u.Title != "" {
		return oneLine(u.Title, 60)
	}
	if u.ToolKind != "" {
		return u.ToolKind
	}
	return "tool"
}

// externalPermission puts an external agent's question to the session's permission engine as the nearest Sleipnir tool
// call, and picks the matching option.
func (t *Tree) externalPermission(ctx context.Context, n *Node, r acp.RequestPermissionRequest) string {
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
	if t.d.Perm == nil {
		return pick(acp.RejectOnce, acp.RejectAlways)
	}
	var in map[string]any
	_ = json.Unmarshal(r.ToolCall.RawInput, &in)
	str := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := in[k].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	// As the nearest Sleipnir tool call, judged as that tool would be: what it writes is a write, its paths and directory are
	// named. A call this cannot place (another kind, an edit without a path) is a write of nothing known: it asks wherever a
	// write does, and only the modes that allow every write let it through.
	path := str("path", "file_path", "abs_path")
	if path != "" && !filepath.IsAbs(path) {
		path = filepath.Join(n.Dir, path)
	}
	req := perm.Request{Agent: n.ID, Tool: "acp_" + r.ToolCall.Kind, Summary: r.ToolCall.Title, Cwd: n.Dir, Writes: true}
	input := map[string]any{"title": r.ToolCall.Title}
	switch r.ToolCall.Kind {
	case "execute":
		cmd := str("command", "cmd")
		if argv, ok := in["command"].([]any); ok && cmd == "" { // an argv array: judged as the command line it is
			var words []string
			for _, a := range argv {
				if s, ok := a.(string); ok {
					words = append(words, shellQuote(s))
				}
			}
			cmd = strings.Join(words, " ")
		}
		if cmd != "" {
			req.Tool, req.Command, input = "bash", cmd, map[string]any{"command": cmd}
		}
	case "edit", "delete", "move":
		if path != "" {
			req.Tool, req.Paths, input = "write", []string{path}, map[string]any{"path": path}
		}
	case "read", "search":
		if path != "" {
			req.Tool, req.Paths, req.Writes, input = "read", []string{path}, false, map[string]any{"path": path}
		}
	case "fetch":
		if u := str("url"); u != "" {
			req.Tool, req.Writes, req.Network, input = "web_fetch", false, true, map[string]any{"url": u}
		}
	}
	req.Input, _ = json.Marshal(input)
	if n.Isolation == IsoReadOnly {
		req.Role = ReadOnlyRole
	}
	if d := t.d.Perm.Check(ctx, req); d.Allow {
		return pick(acp.AllowOnce, acp.AllowAlways)
	}
	return pick(acp.RejectOnce, acp.RejectAlways)
}

// nativeAgent serves a Sleipnir agent over ACP: one session, one turn at a time.
type nativeAgent struct {
	ag   *agent.Agent
	id   string
	sink *nativeSink
	// card is the assignment of the first turn; it is given once.
	card string

	mu     sync.Mutex
	cancel context.CancelFunc
	// stopped refuses new turns once the child is being disconnected; runs counts the turns still running, which the tree waits for
	// before it lets the session's files go (a cancelled caller's Prompt returns at once, while the agent may still be writing).
	stopped bool
	runs    sync.WaitGroup
}

// NativeStopGrace bounds how long a disconnect waits for a cancelled Sleipnir child's turn to end.
var NativeStopGrace = 30 * time.Second

// stop cancels the running turn, refuses new ones and waits, up to grace or until ctx ends, for the turn to end.
func (a *nativeAgent) stop(ctx context.Context, grace time.Duration) {
	a.mu.Lock()
	a.stopped = true
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
	done := make(chan struct{})
	go func() { a.runs.Wait(); close(done) }()
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	case <-ctx.Done():
	}
}

// NewSession implements acp.AgentHandler: the agent has one session, named after it.
func (a *nativeAgent) NewSession(context.Context, acp.NewSessionRequest) (string, error) {
	return a.id, nil
}

// Prompt implements acp.AgentHandler: it runs the agent on the prompt.
func (a *nativeAgent) Prompt(ctx context.Context, sid, text string, out *acp.AgentConn) (acp.PromptResponse, error) {
	if sid != a.id {
		return acp.PromptResponse{}, acp.Errorf(acp.CodeInvalidParams, "unknown session %s", sid)
	}
	ctx, cancel := context.WithCancel(ctx)
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		cancel()
		return acp.PromptResponse{StopReason: acp.StopCancelled}, nil
	}
	if a.cancel != nil {
		a.mu.Unlock()
		cancel()
		return acp.PromptResponse{}, acp.Errorf(acp.CodeInvalidRequest, "a turn is running")
	}
	a.cancel = cancel
	a.runs.Add(1)
	a.mu.Unlock()
	defer a.runs.Done()
	defer func() {
		a.mu.Lock()
		a.cancel = nil
		a.mu.Unlock()
		cancel()
	}()
	a.mu.Lock()
	card := a.card
	a.card = ""
	a.mu.Unlock()
	var res *agent.Result
	var err error
	if card != "" {
		// the card says who the child is, the parent's prompt what it is to do: both are its assignment, which a fold of its first
		// turn keeps in its notes, so the task is not reduced to a summary line
		res, err = a.ag.RunTask(ctx, "", card+"\n\nYour task:\n"+text)
	} else {
		res, err = a.ag.Run(ctx, text)
	}
	_, cost := a.ag.Usage()
	meta := map[string]any{"sleipnir/cost": cost}
	if res != nil {
		meta["sleipnir/report"] = res.Text
	}
	stop := acp.StopEndTurn
	switch {
	case ctx.Err() != nil:
		stop = acp.StopCancelled
	case errors.Is(err, agent.ErrStepLimit):
		stop = acp.StopMaxTurnRequests
		meta["sleipnir/error"] = "it reached its step limit: " + err.Error()
	case errors.Is(err, agent.ErrOutputLimit):
		stop = acp.StopMaxTokens
		meta["sleipnir/error"] = err.Error()
	case err != nil:
		meta["sleipnir/error"] = err.Error()
	}
	return acp.PromptResponse{StopReason: stop, Meta: meta}, nil
}

// Cancel implements acp.AgentHandler.
func (a *nativeAgent) Cancel(string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

// SetConfigOption implements acp.AgentHandler: a Sleipnir child's model is chosen when it starts.
func (a *nativeAgent) SetConfigOption(context.Context, string, string, string) error {
	return acp.Errorf(acp.CodeInvalidParams, "a child's options are set when it starts")
}

// nativeSink shows a Sleipnir child's activity in the interfaces, keeps what its parent reads in status, and streams it
// over the child's ACP connection.
type nativeSink struct {
	t    *Tree
	n    *Node
	ui   agent.Sink
	conn *acp.AgentConn

	mu    sync.Mutex
	tools map[string]time.Time
}

// update sends an update when the connection is up.
func (s *nativeSink) update(u acp.SessionUpdate) {
	if s.conn != nil {
		if u.Meta == nil {
			u.Meta = map[string]any{}
		}
		u.Meta[acp.MetaAgent] = s.n.ID
		_ = s.conn.Update(s.n.ID, u)
	}
}

// Text implements agent.Sink.
func (s *nativeSink) Text(agentID, delta string) {
	if s.ui != nil {
		s.ui.Text(agentID, delta)
	}
	s.t.mu.Lock()
	s.n.addTextLocked(delta)
	s.t.mu.Unlock()
	s.update(acp.SessionUpdate{Kind: acp.UpdateMessageChunk, Content: &acp.ContentBlock{Type: "text", Text: delta}})
}

// Thinking implements agent.Sink.
func (s *nativeSink) Thinking(agentID, delta string) {
	if s.ui != nil {
		s.ui.Thinking(agentID, delta)
	}
	s.update(acp.SessionUpdate{Kind: acp.UpdateThoughtChunk, Content: &acp.ContentBlock{Type: "text", Text: delta}})
}

// ToolStart implements agent.Sink.
func (s *nativeSink) ToolStart(agentID string, call core.Block) {
	if s.ui != nil {
		s.ui.ToolStart(agentID, call)
	}
	s.t.mu.Lock()
	s.n.text.Reset()
	s.n.last = strings.TrimSpace(call.ToolName + " " + gist(call.Input))
	s.t.mu.Unlock()
	s.update(acp.SessionUpdate{Kind: acp.UpdateToolCall, ToolCallID: call.ToolID, Title: oneLine(call.ToolName+" "+gist(call.Input), 200),
		ToolKind: kindOf(call.ToolName), Status: acp.ToolInProgress, RawInput: call.Input, Meta: map[string]any{"sleipnir/tool": call.ToolName}})
}

// ToolEnd implements agent.Sink.
func (s *nativeSink) ToolEnd(agentID string, call core.Block, res *tools.Result, took time.Duration) {
	if s.ui != nil {
		s.ui.ToolEnd(agentID, call, res, took)
	}
	status, text := acp.ToolCompleted, ""
	if res != nil {
		text = res.Text
		if res.IsError {
			status = acp.ToolFailed
		}
	}
	if len(text) > 4000 {
		text = text[:4000] + "…"
	}
	s.update(acp.SessionUpdate{Kind: acp.UpdateToolCallUpdate, ToolCallID: call.ToolID, Status: status,
		ToolContent: []acp.ToolCallContent{{Type: "content", Content: &acp.ContentBlock{Type: "text", Text: text}}}})
}

// Response implements agent.Sink.
func (s *nativeSink) Response(agentID string, r *provider.Response, hit float64) {
	if s.ui != nil {
		s.ui.Response(agentID, r, hit)
	}
	if s.n.ag != nil {
		_, cost := s.n.ag.Usage()
		s.t.mu.Lock()
		s.n.cost = cost
		s.t.mu.Unlock()
		s.update(acp.SessionUpdate{Kind: acp.UpdateUsage, Used: s.n.ag.PromptTokens(), Cost: cost})
	}
}

// Spent implements agent.SpendSink: a side request (a compaction) cost the child something, which the session's budget sees at once.
func (s *nativeSink) Spent(string) {
	if s.n.ag == nil {
		return
	}
	_, cost := s.n.ag.Usage()
	s.t.mu.Lock()
	s.n.cost = max(s.n.cost, cost)
	s.t.mu.Unlock()
}

// Notice implements agent.Sink.
func (s *nativeSink) Notice(agentID, level, msg string) {
	if s.ui != nil {
		s.ui.Notice(agentID, level, msg)
	}
}

// Reset implements agent.Resetter: a retried response's text is dropped from what the parent will read.
func (s *nativeSink) Reset(agentID string) {
	if r, ok := s.ui.(agent.Resetter); ok {
		r.Reset(agentID)
	}
	s.t.mu.Lock()
	s.n.text.Reset()
	s.t.mu.Unlock()
}

// lastLine is the last non-empty line of a text, clipped.
// maxMessage bounds what a child's current message keeps (its report is the end of it): an agent that streams without end holds
// no more memory than this, and each chunk costs the length of the chunk, not of the message.
const maxMessage = 1 << 20

// addTextLocked adds a chunk of a child's message, keeping its last maxMessage bytes, and its last line from the end alone. The
// tree's lock is held.
func (n *Node) addTextLocked(s string) {
	if len(s) > maxMessage {
		s = clipFront(s, maxMessage/2)
	}
	if n.text.Len()+len(s) > maxMessage {
		kept := clipFront(n.text.String(), maxMessage/2)
		n.text.Reset()
		n.text.WriteString(kept)
	}
	n.text.WriteString(s)
	all := n.text.String()
	n.last = lastLine(clipFront(all, 4096))
}

// clipFront keeps the last n bytes of s, from a rune's start.
func clipFront(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return oneLine(lines[len(lines)-1], 160)
}

// gist picks a short readable field of a tool's input.
func gist(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range []string{"command", "path", "pattern", "query", "url", "action", "name"} {
		if v, ok := m[k].(string); ok && v != "" {
			return oneLine(v, 100)
		}
	}
	return ""
}

// kindOf maps a Sleipnir tool to an ACP tool kind.
func kindOf(name string) string {
	switch name {
	case "read", "ls", "recall":
		return "read"
	case "grep", "glob":
		return "search"
	case "edit", "write", "apply_patch":
		return "edit"
	case "bash", "bash_output", "bash_kill":
		return "execute"
	case "web_fetch", "web_search":
		return "fetch"
	case "plan":
		return "think"
	}
	return "other"
}
