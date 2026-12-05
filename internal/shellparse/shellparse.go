// Package shellparse is a small, defensive analyser for shell command lines.
//
// It exists so the permission engine can answer "what would this string start?"
// without running it. It never executes anything and never touches the file
// system; every decision it makes is lexical.
//
// # Stance
//
// The analyser over-approximates. When a construct cannot be understood with
// confidence (unterminated quotes, function definitions, arithmetic
// commands, env -S, too much nesting, ...) Parse sets Parsed=false
// instead of guessing, and callers must treat such input as untrusted. Even
// then Commands holds a best-effort list, so a caller can still veto on what
// it did see: a command that is visibly bad stays bad when the rest is opaque.
//
// Words are reported with quotes and escapes removed ("r\m" and 'r'"m" both
// give rm; $'\x72m' gives rm) but expansions are NOT performed: "$HOME/x", a
// glob or a ${...} stays textual in Args, and it is the caller's job to treat
// such words as unresolved. Brace expansion is the exception because it is
// purely lexical: ~/.{ssh,aws}/x yields two words.
//
// Substitutions ($(...), backticks, <(...), >(...), and the strings handed to
// eval, sh -c, su -c and trap, and heredocs or here-strings fed to a shell) are
// parsed recursively and their commands are appended to Commands right after the
// command that contains them (Nested=true).
//
// Two conventions callers should know. The word list of a for/select loop is
// reported as a pseudo-command with Program "for" and the words after "in" as
// Args, so the files a loop walks are visible. A redirection that applies to a
// whole compound command ("done > out", "} > out", ") > out") appears as a
// command with no Program and just the Redirects. A case statement's subject
// and patterns are words the shell matches, not commands: only their
// substitutions are reported; the commands of its bodies are, and are Cond.
//
// # Testing
//
// The parser is checked against bash itself: a differential test runs hundreds
// of snippets and generated compositions in a real bash and requires that every
// command that actually ran is present in Commands.
package shellparse

import (
	"strings"
)

// Limits keep hostile input from costing more than a bounded amount of work.
const (
	maxInput      = 1 << 20 // bytes; larger input is refused as unparsed
	maxDepth      = 12      // nesting of substitutions, eval and sh -c
	maxBraceWords = 256     // words one brace expression may expand into
	stepBudget    = 64      // lexer steps allowed per input byte (plus slack)
	// maxBraceTotal and maxBraceBytes bound what brace expansion may produce over
	// the whole input, nested parses included: the per-expression bound alone
	// lets every word of a long line expand on its own.
	maxBraceTotal = 8192
	maxBraceBytes = 4 << 20
)

// Redirect is one redirection attached to a command. Op includes any file
// descriptor prefix exactly as written (">", ">>", "<", "2>", "&>", ">|",
// "2>&", "<<<", "<<") and Target is the following word with quotes removed. For
// heredocs the Target is the delimiter. For descriptor duplication (">&2",
// "2>&1", ">&-") Target is the descriptor or "-".
type Redirect struct {
	Op     string
	Target string
}

// Simple is one simple command: a program, its arguments and what is wrapped
// around it.
type Simple struct {
	// Program is the command word. Wrapper commands env, command, builtin,
	// nohup, time, exec, nice, ionice, setsid, stdbuf and timeout are peeled, so
	// Program is what would actually run; sudo/doas are NOT peeled (they change
	// privilege) - see Effective.
	Program string
	Args    []string
	// Env holds NAME=value assignments from the shell prefix and from an env
	// wrapper, in order.
	Env       []string
	Redirects []Redirect
	// Stdin holds the text of the heredocs and here-strings that feed the command's standard input, as written (a patch given to
	// `git apply` or `patch`, which a reader judges by the paths it names).
	Stdin []string
	// Raw is the source text of the whole command, wrappers and redirections
	// included.
	Raw string
	// Wrappers lists the peeled wrapper programs, outermost first.
	Wrappers []string
	// Nested marks commands extracted from a substitution, eval or sh -c string
	// rather than written at the top level of the line.
	Nested bool
	// Deferred marks commands of a trap action: they run later, when the signal
	// arrives or the shell exits, with the variables and the working directory
	// of that moment rather than of the place the trap is written.
	Deferred bool
	// Child marks commands that a new shell process runs (the string of sh -c,
	// bash -c or su -c, a script fed to a shell's standard input): it sees the
	// exported variables of the line, not the ones it only assigned.
	Child bool
	// Piped marks a command that reads from the previous command's pipe.
	Piped bool
	// Cond marks a command whose assignments may not reach the commands after it: it may not run (inside if, while, until or for,
	// after && or || in its list) or runs in a shell of its own (in a ( ) subshell, on either side of a pipe, in the background), or
	// it is in a { } group, which a later && or || may skip as a whole.
	Cond bool
	// AndChain identifies the && chain the command is part of (0: none). A chain is the links of one and-or list of the line's own
	// shell that its first link joins by && alone: in "a && b && c || d; e" a, b and c are one chain, d is in none and e starts
	// another. Every command a link holds is in its chain: the commands of a pipeline, a compound command or a subshell, and those
	// of the link's substitutions and of the strings it hands to eval, sh -c or trap, which are listed after the link and run while
	// it runs (a substitution: while it is expanded, see InAssign). A command of a later link runs only after each earlier
	// link ran. The and-or lists inside a compound command, a substitution or a string are no chains of their own. The commands of
	// a list of the line's own shell sent to the background (a && b &) are in no chain; a background list inside a link (a && { b &
	// } && c) is in the chain of that link.
	AndChain int
	// ChainLink marks a link of AndChain that is a simple command of the line's own shell: not in a pipeline, a compound command, a
	// group or a subshell. Its assignments are made in this shell before any later link of its chain runs; whether the chain gets
	// as far as it is known only when the line runs. A ChainLink command is Cond only for the && before it, if any.
	ChainLink bool
	// InAssign is set on the commands of a substitution in the value of an assignment (X=$(cmd)) of a command of the line's own
	// shell, which are listed after that command: the number of that assignment in the command's Env, from 1; 0 everywhere else.
	// A statement made only of assignments expands and makes them one after the other, so such a substitution sees the assignments
	// before its own made and the others not yet; the substitutions of its redirections and heredocs run after all of them. A
	// declaration (export X=$(cmd) D=x) expands all its words, InAssign 0, before it assigns any.
	InAssign int
	// LoopVar is the variable of a for/select loop, on the pseudo-command "for" whose Args are the loop's word list ("f" in
	// `for f in a b c`); empty everywhere else. A loop with no word list (`for f; do`, `for f do`) walks the positional
	// parameters: its pseudo-command has LoopVar and no Args.
	LoopVar string
	// Loop identifies the outermost while, until, for or select loop the command is in (0: none); commands with the same Loop are
	// in one loop. A loop runs its commands again, so an assignment anywhere in it may come before any of them.
	Loop int
	// Arith are the arithmetic expansions of the command, the text between $(( and )): in its words, assignments and
	// redirections, and in the bodies of its heredocs. An expansion may assign a variable ($((n=5))) as the words are expanded.
	Arith []string
}

// Analysis is the result of Parse.
type Analysis struct {
	// Commands is every simple command in source order, flattened across
	// ; && || | ( ) { } and newlines, followed (after each command) by the
	// commands found inside its substitutions.
	Commands []Simple

	HasSubshell            bool // ( ... ) grouping
	HasCommandSubstitution bool // $(...), `...` or a non-arithmetic $((...))
	HasProcessSubstitution bool // <(...) or >(...)
	PipesToShell           bool // curl ... | sh, ... | bash, ... | sudo bash
	Background             bool // some command is terminated by a single &
	HasHeredoc             bool
	HasArithmetic          bool   // an arithmetic expansion $((...)), which may assign a variable ($((n=5)))
	Parsed                 bool   // false: too complex to trust, see Problem
	Problem                string // first reason Parsed became false
	// Hides is set when the line holds a construct that only hiding a command needs (a line continuation right after $, an alias
	// defined and used on one line): a reader that judges what it can see should refuse the line, whatever it allows otherwise.
	Hides string
	// Literal are the bodies of the line's heredocs that are data to another program: a quoted delimiter (no expansion), on a
	// command of the line itself (not inside a substitution or a string run by sh -c), read by a program named in plain words that
	// runs it as neither shell code nor this shell's input (not sh, source, read or mapfile; a python - <<'PY' script is its data).
	// No text there can assign this shell's variables or run in it.
	Literal []Span
	// ArithKnown is true when every arithmetic expansion of the line is on the command it belongs to (Simple.Arith); false when
	// one is where the parser reports no command (a case pattern, the words of an unreadable loop), so what it may assign is not
	// known.
	ArithKnown bool
}

// Span is a range of bytes [Start, End) of the parsed text.
type Span struct{ Start, End int }

// Code is src, the text that was parsed, with the Literal bodies blanked (every byte but a newline made a space): what a scan of
// the line's text for the shell's own constructs reads.
func (a Analysis) Code(src string) string {
	if len(a.Literal) == 0 {
		return src
	}
	b := []byte(src)
	for _, s := range a.Literal {
		for i := max(s.Start, 0); i < s.End && i < len(b); i++ {
			if b[i] != '\n' {
				b[i] = ' '
			}
		}
	}
	return string(b)
}

// state is shared by every lexer and parser working on one Parse call.
type state struct {
	an    Analysis
	steps int
	limit int
	dead  bool
	loops int // the loops numbered so far (Simple.Loop), across nested parses
	arith int // the arithmetic expansions read, across nested parses
	// arithOn counts those given to a command (Simple.Arith)
	arithOn int
	// braceWords and braceBytes are what brace expansion produced so far; braceSpent
	// is set once an expansion went past a bound, and no word is expanded after it.
	braceWords, braceBytes int
	braceSpent             bool
}

// hide records a construct whose only use is to hide a command from a reader (Analysis.Hides) and marks the analysis incomplete.
func (st *state) hide(msg string) {
	if st.an.Hides == "" {
		st.an.Hides = msg
	}
	st.problem(msg)
}

// problem records only the first parse problem and marks the analysis incomplete.
func (st *state) problem(msg string) {
	if st.an.Parsed {
		st.an.Parsed = false
		st.an.Problem = msg
	}
}

// tick charges one unit of work and reports whether work may continue.
func (st *state) tick() bool {
	st.steps++
	if st.steps > st.limit {
		st.problem("input too complex")
		st.dead = true
	}
	return !st.dead
}

// Parse analyses cmd. It never panics and never returns Commands whose Raw is
// not a substring of the text they came from.
func Parse(cmd string) Analysis {
	st := &state{an: Analysis{Parsed: true}, limit: stepBudget*len(cmd) + 10_000}
	switch {
	case len(cmd) > maxInput:
		st.problem("input too large")
		return st.an
	case strings.IndexByte(cmd, 0) >= 0:
		// A NUL ends the string for the shell, so what runs is not what was
		// written; refuse to guess.
		st.problem("NUL byte in input")
		return st.an
	}
	l := newLexer(cmd, st, 0)
	toks, _ := l.lexUntil(false)
	st.an.Commands = parseTokens(st, cmd, toks, 0, true, false)
	if aliasesUsed(st.an.Commands) {
		st.hide("an alias defined and expanded in one command line")
	}
	st.an.PipesToShell = pipesToShell(st.an.Commands)
	st.an.ArithKnown = st.arithOn == st.arith
	return st.an
}

// Fields splits s into words using shell quoting rules and nothing else: no
// operators, substitutions or wrappers are interpreted. It reports false when
// s contains any of those, or an unterminated quote. It is meant for
// tokenising rule patterns, where "git commit -m 'a b'" must give four words.
func Fields(s string) ([]string, bool) {
	if len(s) > maxInput || strings.IndexByte(s, 0) >= 0 {
		return nil, false
	}
	st := &state{an: Analysis{Parsed: true}, limit: stepBudget*len(s) + 10_000}
	l := newLexer(s, st, 0)
	toks, _ := l.lexUntil(false)
	if !st.an.Parsed || st.an.HasCommandSubstitution || st.an.HasProcessSubstitution {
		return nil, false
	}
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		if t.kind != tkWord {
			return nil, false
		}
		out = append(out, t.text)
	}
	return out, true
}

// Quote returns w quoted so that Fields (and a POSIX shell) read it back as one
// word. Words made only of safe characters are returned unchanged.
func Quote(w string) string {
	if w == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(w); i++ {
		c := w[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.IndexByte("_-+=/.,:@%", c) >= 0 || c >= 0x80) {
			safe = false
			break
		}
	}
	if safe {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

// Join quotes and joins words into one command line.
func Join(words []string) string {
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = Quote(w)
	}
	return strings.Join(q, " ")
}

// aliasesUsed reports whether the line defines an alias and has the shell expand aliases: bash -c expands none unless
// expand_aliases is set (shopt -s expand_aliases) or it runs in POSIX mode (set -o posix), and then a later command word of the line
// may be any command at all (alias ls='rm -rf ~' newline ls).
func aliasesUsed(cmds []Simple) bool {
	defines, expands := false, false
	for _, c := range cmds {
		switch stdBase(c.Program) {
		case "alias":
			for _, a := range c.Args {
				defines = defines || strings.Contains(a, "=")
			}
		case "shopt":
			set := false
			for _, a := range c.Args {
				set = set || a == "-s" || strings.HasPrefix(a, "-") && strings.Contains(a, "s")
				expands = expands || set && a == "expand_aliases"
			}
		case "set":
			for i, a := range c.Args {
				expands = expands || a == "posix" && i > 0 && c.Args[i-1] == "-o"
			}
		}
	}
	return defines && expands
}
