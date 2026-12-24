package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/kv"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// maxParallelTools bounds concurrent read-only tool calls from one turn.
const maxParallelTools = 8

// runTools executes a turn's tool calls and returns tool_result blocks in call
// order. Consecutive read-only calls run concurrently; anything that writes is a
// barrier and runs alone, in order, so a model's sequence of edits keeps its
// meaning while its searches and reads fan out.
//
// A turn is bounded twice (S24). Only the first MaxToolCallsPerTurn calls run; every
// other call is answered with an error that tells the model to issue fewer, so each
// call still has its result and the thread stays valid. And the results together
// may put at most MaxTurnResultChars into the next request: see budgetResults.
func (a *Agent) runTools(ctx context.Context, calls []core.Block) (results []core.Block, exitFailed, unchanged []bool, jobs []string) {
	jobs = make([]string, len(calls))
	results = make([]core.Block, len(calls))
	exitFailed = make([]bool, len(calls))
	unchanged = make([]bool, len(calls))
	run := len(calls)
	if limit := a.cfg.MaxToolCallsPerTurn; limit > 0 && run > limit {
		run = limit
	}
	// The calls over the cap are refused whatever the others do, so a savepoint taken while the batch runs records
	// them refused rather than interrupted.
	for i := run; i < len(calls); i++ {
		a.notePending(i, core.ToolResult(calls[i].ToolID, true, core.Text(refusalText(len(calls), run))))
	}
	for i := 0; i < run; {
		if a.readOnly(calls[i]) {
			j := i
			for j < run && a.readOnly(calls[j]) {
				j++
			}
			var wg sync.WaitGroup
			sem := make(chan struct{}, maxParallelTools)
			for k := i; k < j; k++ {
				wg.Add(1)
				sem <- struct{}{}
				go func(k int) {
					defer wg.Done()
					defer func() { <-sem }()
					results[k], exitFailed[k], unchanged[k], jobs[k] = a.runOne(ctx, calls[k])
					a.notePending(k, results[k])
				}(k)
			}
			wg.Wait()
			i = j
			continue
		}
		results[i], exitFailed[i], unchanged[i], jobs[i] = a.runOne(ctx, calls[i])
		a.notePending(i, results[i])
		i++
	}
	for i := run; i < len(calls); i++ {
		results[i] = a.refuseCall(calls[i], len(calls), run)
	}
	a.budgetResults(results, len(calls)-run)
	return results, exitFailed, unchanged, jobs
}

// refusalText is the result text of a call that was not run because its turn asked for asked calls and at most limit are run.
func refusalText(asked, limit int) string {
	return fmt.Sprintf("Not run: this turn asked for %d tool calls and at most %d are run per turn. Issue fewer calls (a grep or a glob instead of many reads, several edits in one apply_patch) and call this one again if you still need it.", asked, limit)
}

// refuseCall answers a call that was not run because its turn asked for too many.
func (a *Agent) refuseCall(call core.Block, asked, limit int) core.Block {
	msg := refusalText(asked, limit)
	res := tools.Errorf("%s", msg)
	res.Meta = withErrorKind(res.Meta, ErrKindTooManyCalls)
	a.emit(events.TypeToolResult, map[string]any{
		"id": call.ToolID, "name": call.ToolName, "error": true, "chars": len(msg), "refused": true, "meta": res.Meta,
	})
	return core.ToolResult(call.ToolID, true, core.Text(msg))
}

// spillFloor is the most a result that does not fit keeps as its floor when its turn is
// over budget: enough to see what it was and to decide whether to page through the rest.
// With many results the floor shrinks (spillFloorFor) to no less than minSpillFloor, so
// that the floors of a turn of a hundred results do not add up to more than the budget.
const (
	spillFloor    = 1500
	minSpillFloor = 300
	// spillNoteRoom is about what the note naming a handle adds to an excerpt: a result
	// hardly longer than its floor is kept whole, since cutting it would not make it
	// shorter.
	spillNoteRoom = 200
)

// spillFloorFor is the floor for a turn of n results under budget characters: a quarter
// of the budget shared out between them, between minSpillFloor and spillFloor.
func spillFloorFor(budget, n int) int {
	return min(spillFloor, max(minSpillFloor, budget/(4*max(n, 1))))
}

// budgetResults keeps one turn's tool output within about MaxTurnResultChars. Results
// are taken in call order and kept whole while they fit; one that does not fit keeps a
// head-and-tail excerpt (at least the floor, so no result vanishes) and its full text
// goes to the blob store behind a recall handle that the result names. Nothing is lost,
// the model is told what it is looking at, and one turn cannot put hundreds of
// kilobytes into every later request. The budget is exceeded only by the floors of the
// results after it ran out, which are small (spillFloorFor) and, with the notes that
// name the handles, come to at most about half of the budget again at the default call
// cap.
func (a *Agent) budgetResults(results []core.Block, refused int) {
	budget := a.cfg.MaxTurnResultChars
	spilled, chars := 0, 0
	if budget > 0 {
		floor := spillFloorFor(budget, len(results))
		used := 0
		for i := range results {
			b := results[i]
			var text strings.Builder
			var other []core.Block
			for _, c := range b.Result {
				if c.Kind == core.BlockText {
					text.WriteString(c.Text)
				} else {
					other = append(other, c)
				}
			}
			full := text.String()
			remaining := budget - used
			if len(full) <= remaining || len(full) <= floor+spillNoteRoom {
				used += len(full)
				continue
			}
			keep := max(remaining, floor)
			shown, _ := tools.Truncate(full, keep)
			note := fmt.Sprintf("\n[this turn's tool output exceeded %d characters, so %d of this result's %d are shown", budget, len(shown), len(full))
			if h, err := a.cfg.Blobs.Put([]byte(full)); err == nil {
				handle := a.cfg.Handles.Add(h, len(full))
				// Recorded so that a resumed session can mint the same handle again.
				a.emit("tool.spill", map[string]any{"id": b.ToolID, "handle": handle, "ref": h, "chars": len(full)})
				note += fmt.Sprintf("; the whole result is saved as %s: recall(handle=%q) pages through it]", handle, handle)
			} else {
				note += "; the rest could not be saved, so re-run the call with a narrower request]"
			}
			results[i] = core.ToolResult(b.ToolID, b.IsError, append([]core.Block{core.Text(shown + note)}, other...)...)
			used += len(shown) + len(note)
			spilled++
		}
		chars = used
	}
	if spilled > 0 || refused > 0 {
		a.emit("tool.budget", map[string]any{
			"calls": len(results), "refused": refused, "spilled": spilled, "chars": chars, "budget_chars": budget,
			"max_calls": a.cfg.MaxToolCallsPerTurn,
		})
	}
}

// readOnly resolves a tool's runtime name and reads its declared mutability; unknown tools are
// treated as side-effect-free failures.
func (a *Agent) readOnly(c core.Block) bool {
	name := a.callTool(c)
	if name == "plan" {
		return false // permission-free, but updates to the same plan must run in order
	}
	t, ok := a.cfg.Tools.Get(name)
	if !ok {
		return true // errors are cheap and side-effect free
	}
	return t.Spec().ReadOnly
}

// env builds a defaulted tool environment from agent configuration with a no-op output callback.
func (a *Agent) env() *tools.Env {
	return (&tools.Env{
		RequestCompact: a.requestCompact,
		Agent:          a.cfg.ID, Role: a.cfg.Role, Cwd: a.cfg.Workdir, Root: a.cfg.Root, Tmp: a.cfg.Tmp,
		Files: a.cfg.Files, Guard: a.cfg.Guard, Perm: a.cfg.Perm, Snap: a.cfg.Snap,
		Blobs: a.cfg.Blobs, Emit: a.cfg.Events, Handles: a.cfg.Handles,
		Limits: a.cfg.Limits, Now: a.cfg.Now, Blind: a.cfg.Model.NoImages && a.cfg.Images.Describer == nil,
		Out: func(stream, text string) {},
	}).Defaults()
}

// runOne executes one call, never panicking and never returning an empty result. unchanged reports a call that succeeded
// and changed nothing (tools.Result.Unchanged), which the repeat guard counts when it is repeated.
func (a *Agent) runOne(ctx context.Context, call core.Block) (out core.Block, exitFailed, unchanged bool, job string) {
	start := time.Now()
	ctx, asked := perm.WithAskWait(ctx) // the time its questions wait for answers is not the tool's
	name := a.toolNameFor(call.ToolName, call.Input)
	if tool, in, ok := actionCall(a.cfg.Tools.Get, call.ToolName, call.Input); ok {
		name, call.Input = tool, in // "task.get": the task tool with action get (see actionCall)
	}
	a.cfg.Sink.ToolStart(a.cfg.ID, a.shownCall(call))
	callEvent := map[string]any{"id": call.ToolID, "name": call.ToolName, "input": json.RawMessage(call.Input)}
	if name != call.ToolName {
		callEvent["as"] = name // what the model wrote is kept as it wrote it; this is the tool that ran
	}
	a.emit(events.TypeToolCall, callEvent)

	var res *tools.Result
	defer func() {
		if r := recover(); r != nil {
			res = tools.Errorf("tool %s crashed: %v", call.ToolName, r)
			a.emit("tool.panic", map[string]any{"name": call.ToolName, "stack": string(debug.Stack())})
		}
		out = a.finishResult(call, res, max(time.Since(start)-asked.Waited(), 0), asked.Waited())
		// a command that failed is not a tool error: the model reads what it printed, and the repeat guard counts it
		exitFailed = res != nil && !res.IsError && res.Failed()
		unchanged = res != nil && !res.IsError && res.Unchanged
		// Only forward launches and terminal observations, never partial output.
		if res != nil && !res.IsError {
			if _, exited := res.ExitStatus(); name == "bash" || exited {
				job, _ = res.Meta["job"].(string)
			}
		}
	}()

	switch {
	case call.Invalid != "":
		res = tools.Errorf("The arguments for %s were not valid JSON (%s), most likely cut off by the output limit. Send a smaller call.", call.ToolName, call.Invalid)
		res.Meta = withErrorKind(res.Meta, ErrKindInvalidInput)
		return
	case ctx.Err() != nil:
		res = tools.Errorf("interrupted before %s ran", call.ToolName)
		return
	}
	t, ok := a.cfg.Tools.Get(name)
	if !ok {
		res = tools.Errorf("%s", a.unknownToolError(call.ToolName))
		res.Meta = withErrorKind(res.Meta, ErrKindUnknownTool)
		return
	}
	if in, ok := tools.CoerceLists(t.Spec().InputSchema, call.Input); ok {
		call.Input = in // a list of one sent as the item, or as its JSON text (see tools.CoerceLists)
	}
	hc := ToolHookCall{Agent: a.cfg.ID, Role: a.cfg.Role, Tool: name, Input: call.Input, Env: a.env()}
	var hookText []string
	if h := a.cfg.Hooks; h != nil {
		o := h.BeforeTool(ctx, hc)
		hc.Dir = o.Dir
		if o.Veto {
			res = tools.Errorf("A hook blocked this call: %s", o.Reason)
			res.Meta = withErrorKind(res.Meta, ErrKindHook)
			return
		}
		if len(o.UpdatedInput) > 0 {
			call.Input = o.UpdatedInput
			hc.Input = o.UpdatedInput
		}
		if o.Context != "" {
			hookText = append(hookText, o.Context)
		}
	}
	var err error
	tctx, stopClock := a.toolContext(ctx)
	res, err = t.Run(tctx, &tools.Call{ID: call.ToolID, Name: name, Input: call.Input, Env: a.env()})
	timedOut := tctx.Err() == context.DeadlineExceeded && ctx.Err() == nil
	stopClock()
	if err != nil {
		res = tools.Errorf("%s failed: %v", call.ToolName, err)
	}
	if res == nil {
		res = tools.Errorf("%s returned nothing", call.ToolName)
	}
	if timedOut && res.IsError {
		// The tool came back because the deadline passed, not of its own accord. A result
		// that is not an error is kept: the work finished, if late.
		was := res.Text
		res = tools.Errorf("%s ran longer than %s and was stopped (%s). Ask for less, or split the work up.", call.ToolName, a.cfg.ToolTimeout, kv.EscapeLine(was, 200))
		res.Meta = withErrorKind(res.Meta, ErrKindTimeout)
		a.emit("tool.timeout", map[string]any{"id": call.ToolID, "name": call.ToolName, "limit_ms": a.cfg.ToolTimeout.Milliseconds()})
	}
	if h := a.cfg.Hooks; h != nil {
		o := h.AfterTool(ctx, hc, res)
		if o.Reason != "" {
			hookText = append(hookText, o.Reason)
		}
		if o.Context != "" {
			hookText = append(hookText, o.Context)
		}
	}
	if len(hookText) > 0 {
		res.Text += "\n[hook] " + strings.Join(hookText, "\n[hook] ")
	}
	return
}

// toolContext is the context of one tool call: the run's, with the per-call deadline if
// there is one. stop releases its timer.
func (a *Agent) toolContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if d := a.cfg.ToolTimeout; d > 0 {
		return context.WithTimeout(ctx, d)
	}
	return ctx, func() {}
}

// seeable is the blocks of a tool result as the agent's model can take them: a model that takes text only (cost.Model.NoImages)
// gets a note in place of each image, which its endpoint would refuse, so that it knows a picture was there and that it did
// not see it rather than answer about it.
func (a *Agent) seeable(blocks []core.Block) []core.Block {
	if !a.cfg.Model.NoImages || a.cfg.Images.Describer != nil {
		// With a model that describes images (ImagePolicy.Describer), the image is kept: it is replaced by its description
		// before any request carries it (imageKeep is 0 for this model).
		return blocks
	}
	out := make([]core.Block, 0, len(blocks))
	for _, b := range blocks {
		if b.Kind == core.BlockImage {
			b = core.Text(fmt.Sprintf("[an image (%s) is not shown: model %s takes text only. Ask a model that sees images to look at it, or read what produced it.]", b.MediaType, a.cfg.Model.ID))
		}
		out = append(out, b)
	}
	return out
}

// imageRefs are the blob references of the images among blocks, in order: the pictures a tool returned, which an interface
// shows beside its row whatever the model is later given in their place.
func imageRefs(blocks []core.Block) []string {
	var out []string
	for _, b := range blocks {
		if b.Kind == core.BlockImage && b.MediaRef != "" {
			out = append(out, b.MediaRef)
		}
	}
	return out
}

// perResultCap bounds a single result even if a tool forgot to truncate; the whole result stays readable through recall when
// the agent has the recall tool and the result could be saved.
const perResultCap = 60_000

// finishResult makes the result block of a call that has ended, tells the sink and writes tool.result: took is the time the tool worked
// and waited the time its permission questions waited for answers (in line behind other questions included), which took leaves out.
func (a *Agent) finishResult(call core.Block, res *tools.Result, took, waited time.Duration) core.Block {
	if res == nil {
		res = tools.Errorf("no result")
	}
	text := res.Text
	if len(text) > perResultCap {
		full := text
		text, _ = tools.Truncate(text, perResultCap)
		if res.Handle == "" {
			// A tool that did not save its own whole output (Env.Finish does) gets it saved here, so what the cut leaves out
			// can still be read with recall instead of being lost. The tool.result event carries the handle, so a resumed
			// session mints it again (RebuildHandles). Without the recall tool, or when saving fails, the note says to narrow
			// the call instead.
			var h core.Hash
			err := errors.New("no recall tool")
			if _, ok := a.cfg.Tools.Get("recall"); ok {
				h, err = a.cfg.Blobs.Put([]byte(full))
			}
			switch {
			case err == nil:
				res.Truncated, res.FullRef, res.FullChars = true, h, len(full)
				res.Handle = a.cfg.Handles.Add(h, len(full))
				text += fmt.Sprintf("\n[full output saved as %s (%d chars); use recall to read a range]", res.Handle, len(full))
			default:
				res.Truncated = true
				text += fmt.Sprintf("\n[the output was %d chars and is cut to %d; re-run the call with a narrower request to see the rest]", len(full), perResultCap)
			}
		}
	}
	if strings.TrimSpace(text) == "" && len(res.Blocks) == 0 {
		text = "(no output)"
	}
	content := []core.Block{core.Text(text)}
	content = append(content, a.seeable(res.Blocks)...)
	if res.IsError {
		if _, ok := res.Meta["error_kind"]; !ok {
			res.Meta = withErrorKind(res.Meta, classifyToolError(res.Text))
		}
	}
	a.cfg.Sink.ToolEnd(a.cfg.ID, a.shownCall(call), res, took)
	result := map[string]any{
		"id": call.ToolID, "name": call.ToolName, "error": res.IsError, "chars": len(res.Text),
		"truncated": res.Truncated, "handle": res.Handle, "ref": res.FullRef, "full_chars": res.FullChars, "ms": took.Milliseconds(), "meta": res.Meta,
	}
	if waited > 0 {
		result["waited_ms"] = waited.Milliseconds() // ms leaves it out; a reader of an older log, whose ms has it in, finds no waited_ms
	}
	if refs := imageRefs(res.Blocks); len(refs) > 0 {
		result["images"] = refs // the blobs of the pictures the tool returned (a read image, a screenshot): what an interface shows
	}
	a.emit(events.TypeToolResult, result)
	return core.ToolResult(call.ToolID, res.IsError, content...)
}

var _ = fmt.Sprintf

// shownCall is a call as the person is shown it: the tool it meant, not its name with a piece of the model's chat format stuck to it.
func (a *Agent) shownCall(c core.Block) core.Block {
	c.ToolName = a.callTool(c)
	return c
}

// toolNameFor is the tool a call's name means: the name once the pieces of a chat format are cut off it (repairToolName), else the
// tool another harness's spelling of it names (resolveToolName).
func (a *Agent) toolNameFor(name string, input json.RawMessage) string {
	return resolveToolName(a.cfg.Tools.Get, a.cfg.Tools.Names, name, input)
}

// callTool is the tool a call runs as: the tool of an unambiguous "tool.action" call (actionCall), else toolNameFor its name.
// runOne runs it, and the person is shown it and the scheduler orders by it.
func (a *Agent) callTool(c core.Block) string {
	if tool, _, ok := actionCall(a.cfg.Tools.Get, c.ToolName, c.Input); ok {
		return tool
	}
	return a.toolNameFor(c.ToolName, c.Input)
}

// dottedAction reads a call name written as "tool.action" ("agent.spawn", "functions.agent.spawn"): some models address an
// action of a tool as a tool of its own. ok is false unless tool is a tool whose input schema lists action among the values of its
// "action" property; nothing else is guessed.
func dottedAction(get func(string) (tools.Tool, bool), name string) (tool, action string, ok bool) {
	n := strings.TrimSpace(name)
	for _, ns := range []string{"functions.", "function.", "tools.", "tool."} {
		n = strings.TrimPrefix(n, ns)
	}
	tool, action, found := strings.Cut(n, ".")
	if !found || tool == "" || action == "" {
		return "", "", false
	}
	t, has := get(tool)
	if !has {
		return "", "", false
	}
	var schema struct {
		Properties struct {
			Action struct {
				Enum []string `json:"enum"`
			} `json:"action"`
		} `json:"properties"`
	}
	if json.Unmarshal(t.Spec().InputSchema, &schema) != nil {
		return "", "", false
	}
	for _, v := range schema.Properties.Action.Enum {
		if v == action {
			return tool, action, true
		}
	}
	return "", "", false
}

// actionCall is the call a "tool.action" name means (dottedAction): the tool, with the action put in its input. It applies only
// when the input is an object that names no action or the same one; a call whose input names another action is ambiguous and is
// left as it was (an unknown tool, whose answer lists the tools). The call is unambiguous otherwise, and refusing it costs the
// model a step: a model that wrote task.get three times in a run's first half hour was refused each time.
func actionCall(get func(string) (tools.Tool, bool), name string, input json.RawMessage) (tool string, in json.RawMessage, ok bool) {
	if _, has := get(name); has {
		return "", nil, false
	}
	tool, action, ok := dottedAction(get, name)
	if !ok {
		return "", nil, false
	}
	obj := map[string]any{}
	if len(strings.TrimSpace(string(input))) > 0 && json.Unmarshal(input, &obj) != nil {
		return "", nil, false
	}
	if obj == nil {
		obj = map[string]any{}
	}
	if v, has := obj["action"]; has && v != action && v != "" {
		return "", nil, false
	}
	obj["action"] = action
	b, err := json.Marshal(obj)
	if err != nil {
		return "", nil, false
	}
	return tool, b, true
}

// repairToolName maps a tool name that a model wrote with pieces of its own chat format still attached to the tool it means. Some
// models served through gateways leak their format into the name ("read<|channel|>commentary": the harmony format of gpt-oss),
// or qualify it with a namespace ("functions.read"). The call is unambiguous and refusing it costs the model a step, and a small
// model may not recover at all, so the dispatcher runs the tool the name obviously means. The name is returned unchanged when it
// already is a tool, or when no tool results from the repair; nothing is guessed beyond cutting what is not a name.
func repairToolName(has func(string) bool, name string) string {
	if has(name) {
		return name
	}
	if cand := BareToolName(name); cand != "" && cand != name && has(cand) {
		return cand
	}
	return name
}

// BareToolName is a tool name with what repairToolName cuts cut away: a model's chat format after the name, the punctuation around it,
// and a namespace before it. It is the name the dispatcher runs when that is a tool.
func BareToolName(name string) string {
	if i := strings.Index(name, "<|"); i >= 0 {
		name = name[:i]
	}
	name = strings.Trim(name, " \t\r\n.:;,\"'`")
	for _, ns := range []string{"functions.", "function.", "tools.", "tool."} {
		name = strings.TrimPrefix(name, ns)
	}
	return name
}

// unknownToolMessage says what the tools are and, when the name is close to one of them or a usual alias of one, which it was.
func unknownToolMessage(names []string, name string) string {
	msg := fmt.Sprintf("unknown tool %q. The tools are: %s.", name, strings.Join(names, ", "))
	if s := suggestTool(names, name); s != "" {
		msg += fmt.Sprintf(" Did you mean %q?", s)
	}
	return msg
}

// unknownToolError answers a call whose name is no tool of this agent: what the tools are, a suggestion when the name is close to
// one, and — when the session holds the named tool aside in an on-demand group — the load that brings it into the list, so the
// model loads the group instead of retrying the name.
func (a *Agent) unknownToolError(name string) string {
	msg := unknownToolMessage(a.cfg.Tools.Names(), name)
	if a.cfg.HeldGroup != nil {
		// The held lookup uses the bare name: a model that writes the tool's name with a namespace prefix (functions.research)
		// still names a tool of a held group, and the refusal must say so (the original name stays in the message above).
		if g := a.cfg.HeldGroup(BareToolName(name)); g != "" {
			msg += fmt.Sprintf(" It is held aside in the %q group: load it with the tools tool ({\"action\": \"load\", \"group\": %q}) first.", g, g)
		}
	}
	return msg
}

func suggestTool(names []string, name string) string {
	has := map[string]bool{}
	for _, n := range names {
		has[n] = true
	}
	low := strings.ToLower(strings.TrimSpace(name))
	if i := strings.Index(low, "<|"); i >= 0 {
		low = low[:i]
	}
	if t := foldedTool(names, low); t != "" {
		return t
	}
	if has[low] {
		return low
	}
	if t, ok := toolAliases[foldToolName(low)]; ok && has[t] {
		return t
	}
	limit := 2 // edits; a short name is not close to anything at two
	if len(low) < 4 {
		limit = 1
	}
	best, bestD := "", limit+1
	for _, n := range names {
		if d := editDistance(low, n); d < bestD {
			best, bestD = n, d
		}
	}
	return best
}

// editDistance is the Levenshtein distance of two short strings.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
