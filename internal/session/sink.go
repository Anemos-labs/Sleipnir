package session

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/checkpoint"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// TextSink renders progress for a human. The main agent's words go to out;
// everything else (tool activity, child agents' chatter, notices) goes to log, so
// `sleipnir run ... > answer.txt` captures just the answer.
type TextSink struct {
	out, log io.Writer
	// Main is the agent whose text is the answer ("" means every agent).
	Main    string
	Verbose bool

	mu      sync.Mutex
	misses  int                            // cache-miss notices seen
	midLine bool                           // out has an unterminated line
	ended   bool                           // the main agent's message that left the line open is over: another agent's line may close it
	jobs    [64]struct{ id, label string } // recent launches, bounded like the default shell history
	nextJob int
	calls   int // the calls every agent has started (ToolCalls)

	// said and lead track, per agent, how the message in progress began. Some models open a turn
	// that is all tool calls with a newline or two, and each of those left an empty line on the answer
	// stream: thirty of them before a final answer. What a message has said while
	// it is only white space is held in lead, written without its blank lines when a word arrives
	// (said is then true) and dropped when the message ends without one.
	said map[string]bool
	lead map[string]string
}

// NewTextSink builds a sink writing answers to out and progress to log. Both are
// cleaned for a terminal: what the model says, what a tool ran and what came back
// can carry escape sequences (a page or a file that talks the model into printing
// an OSC 52 clipboard write, a title change, a cursor jump), and none of it may
// reach the terminal as commands.
func NewTextSink(out, log io.Writer, main string, verbose bool) *TextSink {
	return &TextSink{out: termSafe{out}, log: termSafe{log}, Main: main, Verbose: verbose,
		said: map[string]bool{}, lead: map[string]string{}}
}

// termSafe writes what it is given after tools.SanitizeForTerminal has removed
// escape sequences and control characters (newline and tab stay).
type termSafe struct{ w io.Writer }

// Write sanitizes text for terminal display and reports the original byte count on success or zero
// on write failure.
func (t termSafe) Write(p []byte) (int, error) {
	if _, err := io.WriteString(t.w, tools.SanitizeForTerminal(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// isMain accepts every agent when no main agent is configured; otherwise it matches the configured
// ID.
func (s *TextSink) isMain(a string) bool { return s.Main == "" || a == s.Main }

// Text writes main-agent text under the sink lock, buffering leading whitespace until content
// arrives and removing leading blank lines.
func (s *TextSink) Text(a, d string) {
	if !s.isMain(a) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.said[a] {
		if strings.TrimSpace(d) == "" { // only the new piece is looked at: what was kept before is white space too
			if i := strings.LastIndexByte(d, '\n'); i >= 0 {
				s.lead[a], d = "", d[i+1:] // the lines it ends are blank, which trimBlankLines drops anyway: only the indentation after stays
			}
			if room := maxLead - len(s.lead[a]); room > 0 {
				n := min(room, len(d)) // one large piece is bounded too, at a whole character
				for n < len(d) && n > 0 && !utf8.RuneStart(d[n]) {
					n--
				}
				s.lead[a] += strings.Clone(d[:n]) // a copy: the piece kept must not hold the whole of a large one in memory
			}
			return
		}
		s.lead[a] += d
		d = trimBlankLines(s.lead[a])
		delete(s.lead, a)
		s.said[a] = true
		if s.ended {
			// the main agent's previous message (one it was sent back from to read a report, say) left its last line open: this one
			// starts on a line of its own instead of running on from it
			s.endLine()
		}
	}
	fmt.Fprint(s.out, d)
	s.midLine, s.ended = !strings.HasSuffix(d, "\n"), false
}

// maxLead bounds the white space kept before an agent's first words: past it, more of it is not kept (a response of nothing but
// white space would otherwise be copied again with every piece).
const maxLead = 4 << 10

// trimBlankLines drops the lines at the start of s that hold nothing but white space, and keeps the
// indentation of the first line that does.
func trimBlankLines(s string) string {
	for {
		i := strings.IndexByte(s, '\n')
		if i < 0 || strings.TrimSpace(s[:i]) != "" {
			return s
		}
		s = s[i+1:]
	}
}

// Thinking discards reasoning deltas in the plain text sink.
func (s *TextSink) Thinking(string, string) {}

// endLine writes a newline only when streamed output is currently mid-line and clears that state.
func (s *TextSink) endLine() {
	if s.midLine {
		fmt.Fprintln(s.out)
		s.midLine = false
	}
}

// endEnded closes the line the main agent's finished message left open, before a line of another agent or a notice: on a terminal
// both streams share the screen, and that line would run on into it. A message still streaming is left whole.
func (s *TextSink) endEnded() {
	if s.ended {
		s.endLine()
	}
}

// EndLine ends the line the answer left open, once a run is over, so that stdout ends with a newline and what is printed after it
// starts on a line of its own; with no line open it writes nothing.
func (s *TextSink) EndLine() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endLine()
}

// ToolStart counts calls across all agents.
func (s *TextSink) ToolStart(_ string, _ core.Block) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
}

// ToolCalls is how many tool calls every agent has started so far: the line a turn ends on counts those it made.
func (s *TextSink) ToolCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// ToolEnd writes the call's line to the log: its mark, what it was and how long it worked (took, which the agent gives without the
// time its questions waited for answers), and why it failed, when it did.
func (s *TextSink) ToolEnd(a string, call core.Block, res *tools.Result, took time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isMain(a) {
		s.endLine()
	} else {
		s.endEnded()
	}
	mark, how := "✓", took.Round(time.Millisecond).String()
	failed := res.CallFailed(call.ToolName)
	if failed {
		mark = "✗"
		if o := res.Outcome(); o != "" {
			how += ", " + o
		}
	}
	who := ""
	if s.Main == "" || a != s.Main {
		who = "[" + a + "] "
	}
	fmt.Fprintf(s.log, "%s%s %s (%s)\n", who, mark, s.callSummary(call, res), how)
	// A call the tool refused says why, always: a ✗ with no reason (a spawn the writer cap refused, a task not done because the verifier
	// failed) left a person reading a log unable to tell what had gone wrong. The last lines of a command that failed are for --verbose.
	if failed && (s.Verbose || res.IsError) {
		if res.IsError {
			fmt.Fprintf(s.log, "    %s\n", firstLine(res.Text, 200))
		} else {
			// a command that failed: its last lines say what went wrong
			for _, l := range tailLines(res.Text, 5, 200) {
				fmt.Fprintf(s.log, "    %s\n", l)
			}
		}
	}
}

// Reset is called when a response is being retried: the text of the attempt that failed stays on the answer stream, since it was
// printed, and the new attempt begins on a line of its own.
func (s *TextSink) Reset(a string) {
	if !s.isMain(a) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endLine()
	delete(s.said, a)
	delete(s.lead, a)
}

// Response ends the agent's message: the next one starts afresh, and white space that was all a message
// said is dropped.
func (s *TextSink) Response(a string, _ *provider.Response, _ float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.said, a)
	delete(s.lead, a)
	if s.isMain(a) {
		s.ended = true
	}
}

// Notice writes a warning (and, verbose, an informational line) to the log, on a line of its own; after three cache-miss notices it
// says once that the rest are not said.
func (s *TextSink) Notice(a, level, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if level == "info" && !s.Verbose {
		return
	}
	s.endEnded()
	if strings.HasPrefix(msg, agent.CacheMissNoticePrefix) {
		// an endpoint whose cache misses all the time: three are said, then one line that the rest are not
		s.misses++
		if s.misses > 3 {
			if s.misses == 4 {
				fmt.Fprintln(s.log, "warn: the endpoint's cache keeps missing the prompt prefix; further misses are not said here (sleipnir inspect shows each)")
			}
			return
		}
	}
	if a == "" { // the session's own, not an agent's
		fmt.Fprintf(s.log, "%s: %s\n", level, msg)
		return
	}
	fmt.Fprintf(s.log, "[%s] %s: %s\n", a, level, msg)
}

// callSummary links reads and stops to launches by the shell's confirmed job ID.
// Jobs are shared by agents; the caller holds s.mu.
func (s *TextSink) callSummary(call core.Block, res *tools.Result) string {
	var id string
	if res != nil && !res.IsError {
		id, _ = res.Meta["job"].(string)
	}
	if id != "" && (call.ToolName == "bash_output" || call.ToolName == "bash_kill") {
		for _, job := range s.jobs {
			if job.id == id {
				return call.ToolName + " " + job.label
			}
		}
		return call.ToolName + " " + id
	}
	summary := toolSummary(call, res.CallFailed(call.ToolName))
	if id != "" && call.ToolName == "bash" {
		if label, ok := strings.CutPrefix(summary, "bash "); ok {
			job := &s.jobs[s.nextJob]
			job.id, job.label = id, label
			s.nextJob = (s.nextJob + 1) % len(s.jobs)
		}
	}
	return summary
}

// toolSummary combines tool name with the first useful known input field, bounded to a single
// display line. Failed launches show the attempted command rather than a job label.
func toolSummary(call core.Block, failed bool) string {
	var in map[string]any
	_ = json.Unmarshal(call.Input, &in)
	if !failed && call.ToolName == "bash" && in["run_in_background"] == true {
		desc, _ := in["description"].(string)
		if label := strings.TrimSpace(tools.SanitizeForTerminal(desc)); label != "" {
			return call.ToolName + " " + firstLine(label, 100)
		}
	}
	for _, k := range []string{"command", "path", "file_path", "pattern", "url", "action", "title"} {
		if v, ok := in[k].(string); ok && v != "" {
			return call.ToolName + " " + firstLine(v, 100)
		}
	}
	return call.ToolName
}

// firstLine marks omitted lines and clips at a UTF-8 boundary within the byte limit.
func firstLine(s string, n int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	if len(s) > n {
		s = s[:sinkCut(s, n)] + "…"
	}
	return s
}

// tailLines is the last n non-empty lines of s, each cut to width runes.
func tailLines(s string, n, width int) []string {
	var out []string
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		l := strings.TrimRight(lines[i], " \t\r")
		if l == "" {
			continue
		}
		if r := []rune(l); len(r) > width {
			l = string(r[:width]) + "…"
		}
		out = append([]string{l}, out...)
	}
	return out
}

// JSONSink writes one JSON object per event (stream-json), for scripts and for
// other programs that drive Sleipnir.
type JSONSink struct {
	mu  sync.Mutex
	enc *json.Encoder
}

// NewJSONSink writes NDJSON to w.
func NewJSONSink(w io.Writer) *JSONSink { return &JSONSink{enc: json.NewEncoder(w)} }

// emit serializes one JSON event under the sink lock, ignoring encoder write errors.
func (s *JSONSink) emit(v map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.enc.Encode(v)
}

// Text emits an agent-tagged JSON text delta.
func (s *JSONSink) Text(a, d string) { s.emit(map[string]any{"type": "text", "agent": a, "text": d}) }

// Thinking emits an agent-tagged JSON reasoning delta.
func (s *JSONSink) Thinking(a, d string) {
	s.emit(map[string]any{"type": "thinking", "agent": a, "text": d})
}

// ToolStart emits tool identity and raw JSON input before execution.
func (s *JSONSink) ToolStart(a string, c core.Block) {
	s.emit(map[string]any{"type": "tool_start", "agent": a, "id": c.ToolID, "name": c.ToolName, "input": json.RawMessage(c.Input)})
}

// ToolEnd emits a JSON completion record with duration and, when a result exists, failure status,
// optional exit code, and bounded output.
func (s *JSONSink) ToolEnd(a string, c core.Block, r *tools.Result, took time.Duration) {
	m := map[string]any{"type": "tool_end", "agent": a, "id": c.ToolID, "name": c.ToolName, "ms": took.Milliseconds()}
	if r != nil {
		m["error"] = r.IsError
		m["failed"] = r.CallFailed(c.ToolName)
		if code, ok := r.ExitStatus(); ok {
			m["exit_code"] = code
		}
		m["output"] = clipOutput(r.Text, maxJSONOutput)
	}
	s.emit(m)
}

// maxJSONOutput bounds the output of one tool in the JSON stream. The tools keep their output within their own limits, so this
// only matters for one that does not; a script that wants more reads the session's log.
const maxJSONOutput = 64 << 10

// clipOutput retains a UTF-8-aligned prefix within n bytes and appends shown/total byte counts; n
// must be nonnegative.
func clipOutput(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := sinkCut(s, n)
	return s[:cut] + fmt.Sprintf("\n[output truncated: %d of %d bytes shown]", cut, len(s))
}

// sinkCut backs a byte index inside s up to the start of its character.
func sinkCut(s string, n int) int {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

// Reset tells a consumer of the stream that the response in progress starts over (it is being retried): the text it has seen of
// it is to be dropped.
func (s *JSONSink) Reset(a string) { s.emit(map[string]any{"type": "reset", "agent": a}) }

// Response emits provider usage, cache hit ratio, and stop reason for a completed response.
func (s *JSONSink) Response(a string, r *provider.Response, hit float64) {
	s.emit(map[string]any{"type": "response", "agent": a, "usage": r.Usage, "hit_ratio": hit, "stop": r.Stop})
}

// Notice emits a structured agent notice with its severity and message.
func (s *JSONSink) Notice(a, level, msg string) {
	s.emit(map[string]any{"type": "notice", "agent": a, "level": level, "message": msg})
}

var _ agent.Sink = (*TextSink)(nil)
var _ agent.Sink = (*JSONSink)(nil)

// TerminalPrompter asks the user on the terminal whether an action may proceed. A question
// about an action lists the answers of perm.Answers with their numbers, as the chat's dialog
// and the web page do (1 yes; 2 yes and don't ask again, when that can be remembered; 3 yes
// and allow builds and tests, when offered; no last), and takes a number, the letter of an
// answer (y, a, t, n), or any other text as the last one: no, and what to do instead. An empty
// line is a no. Requests are serialised so parallel agents never interleave questions.
//
// It reads its answers from in itself, one line per question: right for a command that
// reads nothing else from in (run, mcp test). A command that reads in for something else
// as well (chat reads its goals from it) must own the input and use LinePrompter; two
// readers of one input take each other's lines.
func TerminalPrompter(in io.Reader, out io.Writer) perm.Prompter {
	return LinePrompter(directAnswers(in), out)
}

// LinePrompter is TerminalPrompter for a caller that owns the input: answer is how it gets the
// person's reply. It is called with the question's context and with show, which puts the
// question on the screen, and it must
//
//   - start taking for itself the lines that arrive, then call show, then wait. In that order: a
//     person (or a script that waits for the question and answers at once) types as soon as the
//     question is visible, and an answer that arrives before the answer function is ready for it
//     would be taken for a line typed ahead and lost. A line that was already waiting when it
//     began is typed ahead, for whoever reads the prompt; it is not an answer;
//   - return the first line that arrives after it began;
//   - return ctx's error, having taken nothing, when ctx ends first: the turn that asked was
//     cancelled, and what the person types next is for whoever reads next;
//   - return an error when the input has ended, which is "no answer" (a refusal). An answer
//     function that fails before it shows the question shows nothing.
//
// Questions are serialised as TerminalPrompter's are.
func LinePrompter(answer func(ctx context.Context, show func()) (string, error), out io.Writer) perm.Prompter {
	var mu sync.Mutex
	out = termSafe{out} // the summary carries what the model chose: no escape sequence of it reaches the terminal
	return func(ctx context.Context, r perm.Request) perm.Decision {
		mu.Lock()
		defer mu.Unlock()
		who := r.Agent
		if who == "" {
			who = "agent"
		}
		show := sync.OnceFunc(func() {
			switch r.Tool {
			case perm.ToolMCPServer:
				// Starting a project's tool server: it runs code or reaches a host the
				// repository chose. The answer that remembers is per exact entry.
				fmt.Fprintf(out, "\nSleipnir wants to %s\n  start it? [y]es this time / [p]roject: remember this exact entry / [n]o: ", r.Summary)
			case perm.ToolProjectTrust:
				// The files that come with the project: the answer that remembers is for exactly these.
				fmt.Fprintf(out, "\nSleipnir asks: %s\n  use them? [y]es this time / [r]emember until they change / [n]o: ", indentLines(r.Summary))
			case perm.ToolPentestTarget:
				fmt.Fprintf(out, "\nSleipnir tests a live target. Confirm only what is true: %s\n  [y]es, I own it or have permission to test it / [n]o: ", r.Summary)
			default:
				fmt.Fprintf(out, "\n%s wants to: %s\n", who, r.Summary)
				if r.Command != "" && r.Command != r.Summary {
					// the summary is the model's words: what is approved is the command, shown whole
					fmt.Fprintf(out, "  $ %s\n", indentLines(tools.EscapeForTerminal(r.Command)))
				}
				// what a write, an edit or a patch is about to change, as the full chat and the web page show it
				if diff := pendingDiff(r); len(diff) > 0 {
					fmt.Fprintf(out, "  %s\n\n", strings.Join(diff, "\n  ")) // a blank line: the answers are not a line of it
				}
				for _, a := range perm.Answers(r) {
					fmt.Fprintf(out, "  %d %s\n", a.Key, a.Label)
				}
				fmt.Fprint(out, "  "+LineAnswerPrompt)
			}
		})
		line, err := answer(ctx, show)
		if err != nil {
			return perm.Decision{Allow: false, Reason: "no answer"}
		}
		said := strings.TrimSpace(line)
		switch strings.ToLower(said) {
		case "y", "yes":
			return perm.Decision{Allow: true, Reason: "allowed by user"}
		case "a", "always":
			if r.Tool == perm.ToolMCPServer || r.Tool == perm.ToolProjectTrust {
				break
			}
			if d, ok := lineAnswer(r, "a"); ok {
				return d
			}
		case "p", "project":
			if r.Tool == perm.ToolMCPServer {
				return perm.Decision{Allow: true, Reason: "approved by user for this project", Remember: perm.ScopeProject}
			}
		case "r", "remember":
			if r.Tool == perm.ToolProjectTrust {
				return perm.Decision{Allow: true, Reason: "trusted by user until the files change", Remember: perm.ScopeProject}
			}
		case "", "n", "no":
		default:
			if r.Tool == perm.ToolMCPServer || r.Tool == perm.ToolProjectTrust {
				break
			}
			if d, ok := lineAnswer(r, said); ok {
				return d
			}
			if len(said) == 1 {
				break // the number or letter of an answer this question does not offer: no
			}
			// Anything else is the last answer: no, and what to do instead, in the person's words.
			return perm.Decision{Allow: false, Reason: perm.DeclinedWith(said)}
		}
		return perm.Decision{Allow: false, Reason: "denied by user"}
	}
}

// maxAskDiffLines bounds the diff a question shows, as the full chat's dialog bounds one change: only a request that is absurd
// reaches it.
const maxAskDiffLines = 5000

// pendingDiff is the change a file tool's request asks to make, line by line, drawn against the files as they are now
// (checkpoint.ProposeOnDisk): without the header of a single file, which the question names already; at most maxAskDiffLines lines,
// the last of which then says how many more there are. Nil for another tool.
func pendingDiff(r perm.Request) []string {
	pc, ok := checkpoint.ProposeOnDisk(r.Tool, r.Input, r.Paths, r.Cwd)
	if !ok || pc.Unified == "" {
		return nil
	}
	lines := strings.Split(strings.TrimRight(pc.Unified, "\n"), "\n")
	if !strings.EqualFold(r.Tool, "apply_patch") && len(lines) >= 2 && strings.HasPrefix(lines[0], "--- ") && strings.HasPrefix(lines[1], "+++ ") {
		lines = lines[2:]
	}
	if len(lines) > maxAskDiffLines {
		more := len(lines) - (maxAskDiffLines - 1)
		lines = append(lines[:maxAskDiffLines-1:maxAskDiffLines-1], fmt.Sprintf("… %d more lines", more))
	}
	return lines
}

// LineAnswerPrompt ends the question about an action that the line prompter prints, after the numbered answers (perm.Answers).
const LineAnswerPrompt = "answer with its number (or y, a, t, n), or type what to do instead: "

// lineAnswer is the answer of perm.Answers that a typed word names: its number, or its letter. ok is false for a word that names none
// of the answers the question offers ("a" when nothing can be remembered).
func lineAnswer(r perm.Request, word string) (perm.Decision, bool) {
	for _, a := range perm.Answers(r) {
		if word == strconv.Itoa(a.Key) || strings.EqualFold(word, a.Letter) {
			return a.Decision, true
		}
	}
	return perm.Decision{}, false
}

// indentLines indents every line of s but the first (and leaves a blank one blank), so that a question that runs over several lines reads
// as one.
func indentLines(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = "  " + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

// directAnswers reads one line per call from in. The read runs in a goroutine, so that a
// question that is cancelled can stop waiting, and that goroutine is not abandoned: the read
// stays in progress until it returns, and the next call waits for that same read. What is
// typed after a cancelled question is therefore the answer to the next question (or stays
// unread, if there is none), and never the prize of a goroutine nobody waits for, which is
// what it used to be: an approval cancelled by Ctrl-C took the next line the person typed.
func directAnswers(in io.Reader) func(ctx context.Context, show func()) (string, error) {
	rd, ok := in.(*bufio.Reader)
	if !ok {
		rd = bufio.NewReader(in)
	}
	type res struct {
		s   string
		err error
	}
	var (
		mu      sync.Mutex
		pending chan res // the read in progress, if any
	)
	return func(ctx context.Context, show func()) (string, error) {
		show() // nothing else reads in: there is no typed-ahead line to tell from an answer
		mu.Lock()
		if pending == nil {
			ch := make(chan res, 1)
			pending = ch
			go func() {
				s, err := rd.ReadString('\n')
				ch <- res{s, err}
			}()
		}
		ch := pending
		mu.Unlock()
		select {
		case r := <-ch:
			mu.Lock()
			if pending == ch {
				pending = nil
			}
			mu.Unlock()
			return r.s, r.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}
