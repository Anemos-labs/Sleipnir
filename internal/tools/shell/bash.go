// Package shell provides the command-execution tools: bash (foreground or
// background), bash_output and bash_kill.
//
// One Manager is shared by every agent of a session. It owns what must outlive
// a single tool call: background jobs, each agent's remembered working
// directory and the process groups that have to be killed at shutdown. The tool
// values themselves are stateless and safe to call from many agent goroutines.
package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/machine"
	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// maxCommandBytes keeps a command inside what execve accepts as one argument
// (128 KiB on Linux) with room for the wrapper. Larger scripts belong in a file.
const maxCommandBytes = 100_000

// Register adds bash, bash_output and bash_kill to r. A nil Manager gets a
// fresh one, which is only sensible in tests: callers that need Shutdown must
// keep the Manager they pass.
func Register(r *tools.Registry, m *Manager) {
	if m == nil {
		m = NewManager()
	}
	r.Register(&bashTool{m: m})
	r.Register(&outputTool{m: m})
	r.Register(&killTool{m: m})
}

type bashTool struct{ m *Manager }

func (*bashTool) Spec() core.ToolSpec {
	return core.ToolSpec{
		Name: "bash",
		Description: "Run a command in the shell identified by the shared runtime context and return its combined stdout and stderr followed by the exit code. " +
			"Each agent's working directory persists between calls. stdin is empty, so never run anything that waits for input. " +
			"Long output is truncated and the result names a handle for paging through the rest. " +
			"Set run_in_background for servers, watchers and long jobs: it returns a job id for bash_output and bash_kill. " +
			"Use the dedicated tools for reading, searching and editing files.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"command":{"type":"string","description":"Shell command to run"},` +
			`"timeout":{"type":"number","description":"Seconds before the command is killed; omit for the default"},` +
			`"description":{"type":"string","description":"Short summary of what the command does"},` +
			`"run_in_background":{"type":"boolean","description":"Start the command as a job and return its id immediately"}},` +
			`"required":["command"]}`),
	}
}

func (t *bashTool) Run(ctx context.Context, c *tools.Call) (*tools.Result, error) {
	if c.Env == nil {
		c.Env = &tools.Env{}
	}
	env := c.Env.Defaults()

	a, err := parseArgs(c.Input)
	if err != nil {
		return fail(env, "bash: %v", err), nil
	}
	known := []string{"command", "timeout", "description", "run_in_background"}
	command, present, err := a.str("command")
	switch {
	case err != nil:
		return fail(env, "bash: %v", err), nil
	case !present:
		return fail(env, "bash: %v", a.missing("command", known...)), nil
	case strings.TrimSpace(command) == "":
		return fail(env, "bash: the command is empty"), nil
	case len(command) > maxCommandBytes:
		return fail(env, "bash: the command is %d bytes; the limit is %d. Write it to a script file and run that instead", len(command), maxCommandBytes), nil
	case strings.IndexByte(command, 0) >= 0:
		return fail(env, "bash: the command contains a NUL byte"), nil
	}
	timeoutSec, hasTimeout, err := a.num("timeout")
	if err != nil {
		return fail(env, "bash: %v", err), nil
	}
	if hasTimeout && timeoutSec < 0 {
		return fail(env, "bash: field \"timeout\" must be positive seconds, got %v", timeoutSec), nil
	}
	millis := ""
	if hasTimeout && timeoutSec >= millisTimeout {
		// Models used to shell tools that take milliseconds send 120000 for two minutes; read as seconds it is thirty-three hours
		// (cut to the cap), and a command that hangs holds the agent for the whole cap. No foreground command is meant to run for
		// 2.8 hours or more.
		millis = fmt.Sprintf("[timeout %s was read as milliseconds (%s): the field is in seconds]", strconv.FormatFloat(timeoutSec, 'f', -1, 64),
			strconv.FormatFloat(timeoutSec/1000, 'f', -1, 64)+"s")
		timeoutSec /= 1000
	}
	description, _, err := a.str("description")
	if err != nil {
		return fail(env, "bash: %v", err), nil
	}
	background, _, err := a.boolean("run_in_background")
	if err != nil {
		return fail(env, "bash: %v", err), nil
	}

	m := t.m
	base, err := baseDir(env)
	if err != nil {
		return fail(env, "bash: %v", err), nil
	}
	sh, err := m.shell()
	if err != nil {
		return fail(env, "bash: %v", err), nil
	}

	if what := endsHarness(command, os.Getpid(), selfLine(), selfName()); what != "" {
		return fail(env, "bash: not run: %s also matches the harness's own process (pid %d), and ending it ends every agent of the "+
			"session. End the processes you started by their pid (the one a background job reports, or $! after starting one), "+
			"or with a pattern only they match", what, os.Getpid()), nil
	}
	if count := m.opts.Children; count != nil && sleepPoll(command) {
		if n := count(env.Agent); n > 0 {
			return fail(env, "bash: %s", pollNote(n)), nil
		}
	}
	if msg := missingLeadingCd(command, m.startDir(env, base), env.Root); msg != "" {
		return fail(env, "bash: %s", msg), nil
	}

	// The permission engine resolves relative paths in the command against the
	// directory it will actually run in (the agent's tracked cwd, which persists
	// across calls), not against the session root. It reads the command as POSIX
	// shell; PowerShell and cmd.exe quote, escape and expand otherwise, so a command
	// for them that holds anything but plain words, or that starts with a name they
	// read otherwise (samePosixMeaning), is not taken to be what the engine read: it is high risk, asked about unless a rule allows it by name,
	// and refused in plan mode.
	var risk perm.Risk
	if !sh.posix && (!plainWords(command) || !samePosixMeaning(command)) {
		risk = perm.RiskHigh
	}
	req := perm.Request{
		Risk:    risk,
		Agent:   env.Agent,
		Role:    env.Role,
		Tool:    "bash",
		Input:   c.Input,
		Summary: summary(description, command),
		Command: command,
		Cwd:     m.startDir(env, base),
		Writes:  true,
	}
	// The reviewer's flag only turns an allowed command into a question: a command the rules refuse or ask about already is not
	// sent to it (no request to pay for, no wait).
	if m.opts.Review != nil && len(m.opts.Wrap) == 0 && risk != perm.RiskHigh && rulesAllow(env.Perm, req) {
		if flag, why := m.opts.Review(ctx, env.Agent, command); flag {
			req.Risk, req.RiskWhy = perm.RiskHigh, why
		}
		if ctx.Err() != nil { // canceled while the reviewer read it: the command had not started, and does not
			return fail(env, "[cancelled] bash: not run: the call was canceled while the command was reviewed"), nil
		}
	}
	dec := env.Perm.Check(ctx, req)
	if !dec.Allow {
		if dec.Reason != "" {
			return fail(env, "permission denied: %s", dec.Reason), nil
		}
		return fail(env, "permission denied"), nil
	}

	if err := m.begin(); err != nil {
		return fail(env, "bash: %v", err), nil
	}
	if background {
		// The job starts where the agent currently is (but its own `cd` never
		// moves the agent), and its supervisor owns the wait-group slot from here on.
		return withNote(m.startJob(env, sh, command, m.startDir(env, base), backgroundTimeout(timeoutSec, hasTimeout)), millis), nil
	}
	defer m.end()
	return m.runForeground(ctx, env, sh, command, base, foregroundTimeout(timeoutSec, hasTimeout, env.Limits), millis), nil
}

// millisTimeout is the smallest timeout that is read as milliseconds (10 s), not seconds (2.8 hours).
const millisTimeout = 10000

// withNote puts note on its own line after a background job's result text ("" leaves the result as it is).
func withNote(res *tools.Result, note string) *tools.Result {
	if note == "" || res == nil {
		return res
	}
	if res.Text == "" {
		res.Text = note
	} else {
		res.Text += "\n" + note
	}
	return res
}

// fail builds a model-visible error result through Finish, so even an
// unexpectedly long reason is bounded like every other output.
func fail(env *tools.Env, format string, args ...any) *tools.Result {
	return env.Finish(fmt.Sprintf(format, args...), true)
}

// summary is the one line humans see when asked to approve the command.
func summary(description, command string) string {
	s := firstLine(description)
	if s == "" {
		s = firstLine(command)
	}
	if utf8.RuneCountInString(s) > 200 {
		s = string([]rune(s)[:200]) + "…"
	}
	return s
}

// firstLine returns the first nonblank shell-output line with surrounding whitespace removed.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// foregroundTimeout applies the default and the cap. Zero limits (a partially
// filled Env.Limits) fall back to the package defaults rather than meaning
// "no timeout".
func foregroundTimeout(sec float64, has bool, lim tools.Limits) time.Duration {
	def := tools.DefaultLimits()
	if lim.DefaultTimeout <= 0 {
		lim.DefaultTimeout = def.DefaultTimeout
	}
	if lim.MaxTimeout <= 0 {
		lim.MaxTimeout = def.MaxTimeout
	}
	d := lim.DefaultTimeout
	if has && sec > 0 {
		d = secondsToDuration(sec, lim.MaxTimeout)
	}
	return min(d, lim.MaxTimeout)
}

// timeoutAdvice says what to do about a command that needed longer. Told only "timed out", a model runs the same command
// again, or asks for a timeout the cap quietly lowers.
func timeoutAdvice(ran time.Duration, lim tools.Limits) string {
	limit := lim.MaxTimeout
	if limit <= 0 {
		limit = tools.DefaultLimits().MaxTimeout
	}
	if ran < limit {
		return "[it needs longer: pass timeout (at most " + fmtSeconds(limit) + ") or start it with run_in_background and read its output with bash_output]"
	}
	return "[it needs longer than the limit of " + fmtSeconds(limit) + ": start it with run_in_background and read its output with bash_output]"
}

// backgroundTimeout is 0 (no deadline) unless the model asked for one: a dev
// server that dies after the foreground default would be useless.
func backgroundTimeout(sec float64, has bool) time.Duration {
	if !has || sec <= 0 {
		return 0
	}
	return secondsToDuration(sec, 24*time.Hour)
}

// secondsToDuration converts seconds while capping values at the supplied duration ceiling.
func secondsToDuration(sec float64, ceiling time.Duration) time.Duration {
	if sec >= ceiling.Seconds() {
		return ceiling
	}
	return time.Duration(sec * float64(time.Second))
}

// fmtSeconds formats a duration as decimal seconds with an s suffix and no unnecessary trailing
// digits.
func fmtSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "s"
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30 && n%(1<<30) == 0:
		return fmt.Sprintf("%d GiB", n>>30)
	case n >= 1<<20:
		return fmt.Sprintf("%d MiB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KiB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// runForeground runs the command to completion (or death) and builds the
// result; note, when not "", is a line of its own among the result's marks, before
// the exit code. The caller holds a Manager wait-group slot for the duration.
func (m *Manager) runForeground(ctx context.Context, env *tools.Env, sh shellInfo, command, base string, timeout time.Duration, note string) *tools.Result {
	dir := m.startDir(env, base)

	script := command
	var cwdFile string
	if sh.posix {
		if f, err := os.CreateTemp("", "sleipnir-cwd-*"); err == nil {
			cwdFile = f.Name()
			f.Close()
			defer os.Remove(cwdFile)
			script = wrapScript(command, cwdFile)
		}
	}

	// A build or a test run waits for its share of the machine; the wait is not part of its timeout.
	wctx, stopWait := context.WithCancel(ctx)
	go func() {
		select {
		case <-m.stop: // Shutdown waits for this command: it must not wait for a slot
			stopWait()
		case <-wctx.Done():
		}
	}()
	adm, err := m.opts.Machine.AdmitAs(wctx, machine.Heavy(command), slotHolder(env.Agent, command), func(why string) {
		if env.Out != nil {
			env.Out("stderr", "[sleipnir: "+why+"]\n")
		}
	})
	stopWait()
	if err != nil {
		if ctx.Err() == nil {
			return env.Finish("[cancelled while waiting to start: the harness is shutting down]", true)
		}
		return env.Finish("[cancelled while waiting to start]", true)
	}
	defer adm.Release()
	if adm.Note != "" {
		note = strings.TrimSpace(note + "\n" + adm.Note)
	}

	if w, ok := env.Snap.(tools.CommandWatcher); ok {
		defer w.WatchCommand(env.Agent)() // what the command creates is recorded, so that a rewind removes it
	}
	sk := newFGSink(env.Out, m.opts.CaptureBytes)
	began := env.Now()
	p, err := m.startProc(procSpec{
		path:    sh.path,
		args:    append(append([]string(nil), sh.flags...), script),
		dir:     dir,
		env:     m.env(env.Agent, dir),
		sink:    sk,
		maxOut:  m.opts.MaxOutputBytes,
		merge:   m.opts.MergeStreams,
		agent:   env.Agent,
		command: command,
	})
	if err != nil {
		return fail(env, "bash: could not start the command: %v", err)
	}

	reason := p.supervise(ctx, timeout)
	p.waitPumps(m.opts.DrainGrace)
	// Whatever is still writing now is a leftover background process; it keeps
	// running (EndAgent or Shutdown will end it) but must not touch this result or the UI.
	sk.detach()
	body := sk.snapshot()
	st, exited := p.status()

	var cwdNote string
	final := dir
	if cwdFile != "" && reason != killTimeout && reason != killCancel && reason != killShutdown {
		final, cwdNote = m.recordCwd(env, base, dir, cwdFile)
	}

	raw, ctrl := p.raw.Load(), p.ctrl.Load()
	var text string
	if raw >= 64 && ctrl*20 >= raw {
		text = fmt.Sprintf("[binary output suppressed: %d bytes]", raw)
	} else {
		text = strings.TrimRight(tidyOutput(body), "\n")
	}

	var marks []string
	for _, n := range []string{note, cwdNote} {
		if n != "" {
			marks = append(marks, n)
		}
	}
	switch reason {
	case killTimeout:
		marks = append(marks, "[timed out after "+fmtSeconds(timeout)+"]", timeoutAdvice(timeout, env.Limits))
	case killCancel:
		marks = append(marks, "[cancelled]")
	case killShutdown:
		marks = append(marks, "[cancelled: the harness is shutting down]")
	case killOutput:
		marks = append(marks, "[killed: output exceeded "+humanBytes(m.opts.MaxOutputBytes)+"]")
	case killMemory:
		if n := p.memNote.Load(); n != nil {
			marks = append(marks, *n)
		}
	}
	if exited {
		marks = append(marks, fmt.Sprintf("[exit code %d]", st.code))
		if st.code == 0 && noTestsRan(text) {
			marks = append(marks, noTestsNote)
		}
		if st.code != 0 && networkUnreachable(text) {
			marks = append(marks, offlineNote)
		}
		if n := selfKillNote(command, st.signal, reason); n != "" {
			marks = append(marks, n)
		}
		if (st.signal == 9 || st.code == 137) && reason == killNone { // SIGKILL: of the command itself, or of a program its shell ran
			// killed by nobody of the harness's: under the hard memory ceiling the kernel kills a command over its limit
			if n := m.opts.Machine.MemoryKilledNote(); n != "" {
				marks = append(marks, n)
			}
		}
	} else {
		marks = append(marks, "[exit code unknown: the process did not exit after SIGKILL]")
	}
	full := strings.Join(marks, "\n")
	if text != "" {
		full = text + "\n" + full
	}

	res := env.Finish(full, reason == killCancel || reason == killShutdown)
	res.Meta = map[string]any{
		"exit_code":   st.code,
		"timed_out":   reason == killTimeout,
		"cwd":         final,
		"duration_ms": env.Now().Sub(began).Milliseconds(),
		"pid":         p.pid,
	}
	if st.signal != 0 {
		res.Meta["signal"] = st.signal
	}
	if reason != killCancel && reason != killShutdown {
		recordShown(env, dir, command, res.Text)
	}
	return res
}

// plainWords reports whether command is only words of letters, digits and
// "-_./:=" separated by spaces: text every shell splits and reads the same way,
// with nothing to quote, escape, expand, redirect or chain.
func plainWords(command string) bool {
	for _, r := range command {
		switch {
		case r == ' ', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("-_./:=", r):
		default:
			return false
		}
	}
	return true
}

// windowsOwnMeaning are command names that PowerShell or cmd.exe run as something other than what the POSIX reading of
// the engine assumes: "type" prints a file there (a shell builtin that reads nothing here), "r" repeats the last command,
// "start" launches a program, and the aliases of PowerShell's item and content cmdlets read, write or delete files.
var windowsOwnMeaning = map[string]bool{
	"type": true, "gc": true, "sc": true, "ac": true, "ni": true, "ri": true, "rni": true, "mi": true, "cpi": true,
	"iex": true, "icm": true, "r": true, "h": true, "start": true, "saps": true, "call": true,
	"iwr": true, "irm": true, "curl": true, "wget": true,
	"del": true, "erase": true, "rd": true, "copy": true, "move": true, "ren": true, "md": true,
}

// samePosixMeaning reports whether a plain-words command means for PowerShell and cmd.exe what it means for a POSIX
// shell: its command name is not one they give a meaning of their own (windowsOwnMeaning), and no word is a
// colon-bound parameter.
func samePosixMeaning(command string) bool {
	f := strings.Fields(command)
	for _, w := range f {
		// -Path:secret is a POSIX flag the engine reads no file in, and a parameter bound to a path for PowerShell (cat,
		// ls and the rest name cmdlets there)
		if name, _, _ := strings.Cut(w, "="); strings.HasPrefix(w, "-") && strings.Contains(name, ":") {
			return false
		}
	}
	return len(f) == 0 || !windowsOwnMeaning[strings.ToLower(f[0])]
}

// slotHolder is how a heavy command is named to one that waits for its slot: the agent and the command's tool and verb, each
// only from a fixed list ("parser-2: go test", "web-1: npm run build", "api-3: python -m pytest"). The waiting command belongs
// to another agent, and any word it wrote may be a secret (a flag's value, a header, credentials in a URL, a path or a
// script's name), so nothing it wrote is copied: a tool or verb not on the list is left out, and a command with neither is
// "a command". Only the line before its first quote, backslash or "$" is read, and leading KEY=value assignments are skipped.
func slotHolder(agent, command string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	if i := strings.IndexAny(line, "\"'`\\$"); i >= 0 {
		line = line[:i]
	}
	fields := strings.Fields(line)
	for len(fields) > 0 && strings.Contains(fields[0], "=") {
		fields = fields[1:]
	}
	label := "a command"
	if len(fields) > 0 && (knownTools[fields[0]] || pythonName(fields[0])) {
		words := []string{fields[0]}
		switch {
		case len(fields) > 2 && fields[1] == "-m" && pythonName(fields[0]) && knownTools[fields[2]]: // python -m pytest
			words = append(words, "-m", fields[2])
		case len(fields) > 2 && fields[1] == "run" && scriptRunners[fields[0]] && knownVerbs[fields[2]]: // npm run build
			words = append(words, "run", fields[2])
		case len(fields) > 1 && knownVerbs[fields[1]]:
			words = append(words, fields[1])
		}
		label = strings.Join(words, " ")
	}
	if agent == "" {
		return label
	}
	return agent + ": " + label
}

// knownTools are the build, test and install programs a slot holder may be named by.
var knownTools = map[string]bool{
	"go": true, "cargo": true, "rustc": true, "npm": true, "pnpm": true, "yarn": true, "bun": true, "npx": true, "node": true,
	"deno": true, "tsc": true, "jest": true, "vitest": true, "pytest": true, "pip": true, "pip3": true, "uv": true, "poetry": true,
	"tox": true, "mypy": true, "unittest": true, "make": true, "cmake": true, "ninja": true, "bazel": true, "mvn": true,
	"gradle": true, "dotnet": true, "docker": true, "gcc": true, "clang": true, "swift": true, "mix": true, "bundle": true,
	"rake": true, "composer": true, "zig": true,
}

// scriptRunners run a named script from the project's manifest: "npm run build".
var scriptRunners = map[string]bool{"npm": true, "pnpm": true, "yarn": true, "bun": true}

// knownVerbs are the subcommands and script names a slot holder may be named by besides its tool.
var knownVerbs = map[string]bool{
	"build": true, "test": true, "check": true, "vet": true, "install": true, "ci": true, "lint": true, "run": true,
	"compile": true, "package": true, "verify": true, "bench": true, "clippy": true, "sync": true, "restore": true,
	"typecheck": true, "e2e": true, "coverage": true,
}

// pythonName reports whether w names a Python interpreter (python, python3, python3.12), whose -m names the program run.
func pythonName(w string) bool {
	rest, ok := strings.CutPrefix(w, "python")
	return ok && strings.Trim(rest, "0123456789.") == ""
}

// rulesAllow reports whether the requester would let r through without asking anyone; a requester that cannot say so without asking
// is taken to allow it, so that the command reviewer still reads the command.
func rulesAllow(p perm.Requester, r perm.Request) bool {
	c, ok := p.(interface {
		Classify(perm.Request) perm.Classification
	})
	return !ok || c.Classify(r).Verdict == perm.Allow
}
