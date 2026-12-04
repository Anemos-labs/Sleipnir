package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/sched"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// splitArgs splits a line the way a shell would, for the quotes only: words are separated by spaces, "double" and 'single' quotes keep
// theirs together, and there is no other syntax (no variables, no escapes, no operators).
func splitArgs(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	started := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, started = r, true
		case r == ' ' || r == '\t':
			if started {
				out = append(out, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	if started {
		out = append(out, cur.String())
	}
	return out
}

// restartArgs are the arguments to start `sleipnir chat` again with, from the flags a person typed after /restart: what they did not say
// stays as it is now (the model, the permission mode, the delegation limits), and the conversation comes along (--resume) unless the
// person selected another session or requested a fresh conversation with /new.
func restartArgs(s *session.Session, typed []string, fresh bool) ([]string, error) {
	has := func(name string) bool { return namesFlag(typed, name) }
	for _, a := range typed {
		if !strings.HasPrefix(a, "-") && !looksLikeFlagValue(typed, a) {
			return nil, errors.New("only flags go after /restart, like --no-mcp or --agents-max 8 (a goal is typed at the prompt)")
		}
	}
	if name := missingValue(typed); name != "" {
		return nil, fmt.Errorf("%s needs a value, like %s %s", name, name, flagExample(name))
	}
	typed = splitRoleModels(typed)
	args := append([]string(nil), typed...)
	// What the session was started with stays, unless the line says otherwise: a restart changes one thing and keeps the rest.
	flags := s.StartFlags()
	for i := 0; i < len(flags); i++ {
		name := strings.SplitN(flags[i], "=", 2)[0]
		takesValue := !strings.Contains(flags[i], "=") && i+1 < len(flags) && !strings.HasPrefix(flags[i+1], "-")
		switch {
		case name == "--role-model" && takesValue: // repeatable: the line's own role wins over the same role named before
			if role, _, _ := strings.Cut(flags[i+1], "="); !roleNamed(typed, role) {
				args = append(args, flags[i], flags[i+1])
			}
		case !has(name): // --agent-model too: the line's models replace the whole list
			args = append(args, flags[i])
			if takesValue {
				args = append(args, flags[i+1])
			}
		}
		if takesValue {
			i++
		}
	}
	if !has("--model") && s.ModelRef() != "" {
		args = append(args, "--model", s.ModelRef())
	}
	// What the person allowed while the session ran goes with it: it is the same session that continues, and asked for the same go test again.
	for _, rule := range s.Perm.Granted() {
		if !slices.Contains(args, rule) {
			args = append(args, "--allow", rule)
		}
	}
	if !has("--mode") {
		args = append(args, "--mode", string(s.Perm.Mode()))
	}
	if !fresh && !has("--resume") && !has("--continue") && session.Resumable(s.Dir) {
		args = append(args, "--resume", s.ID)
	}
	// The chat that follows would refuse what does not parse (a flag typed without its value takes the next flag as one) and end: the
	// line is refused here, and the session stays.
	if _, err := parseChatFlags(args); err != nil {
		return nil, err
	}
	return args, nil
}

// missingValue is the first flag of typed that takes a value and is given none (it ends the line, or a flag follows it), "" when there
// is none: started with it, the chat would take the next flag for its value.
func missingValue(typed []string) string {
	fs := flag.NewFlagSet("chat", flag.ContinueOnError)
	registerChatFlags(fs)
	for i, a := range typed {
		name := strings.TrimLeft(a, "-")
		if !strings.HasPrefix(a, "-") || strings.Contains(name, "=") {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if i+1 == len(typed) || strings.HasPrefix(typed[i+1], "-") {
			return a
		}
	}
	return ""
}

// flagExample is a value of the chat flag name for a message: the choices of the ones that have few.
func flagExample(name string) string {
	switch strings.TrimLeft(name, "-") {
	case "git":
		return "local|fork|github"
	case "mode":
		return "default|accept-edits|plan|bypass|yolo"
	}
	return "VALUE"
}

// splitRoleModels writes each --role-model=v (or -role-model=v) the line holds as --role-model v, the one form the role handling reads.
func splitRoleModels(typed []string) []string {
	out := make([]string, 0, len(typed))
	for i := 0; i < len(typed); i++ {
		a := typed[i]
		if (a == "--role-model" || a == "-role-model") && i+1 < len(typed) {
			// the next word is the value, whatever it looks like: read as an option it would shift every word after it
			out = append(out, "--role-model", typed[i+1])
			i++
			continue
		}
		if v, ok := strings.CutPrefix(strings.TrimPrefix(a, "-"), "-role-model="); ok {
			out = append(out, "--role-model", v)
			continue
		}
		out = append(out, a)
	}
	return out
}

// roleNamed reports whether typed already names a role's model (--role-model role=...).
func roleNamed(typed []string, role string) bool {
	for i, a := range typed {
		if a == "--role-model" && i+1 < len(typed) && strings.HasPrefix(typed[i+1], role+"=") {
			return true
		}
	}
	return false
}

// looksLikeFlagValue reports whether word is the value of the flag before it in typed (a number, a quoted command): anything that is not
// itself a flag and follows one.
func looksLikeFlagValue(typed []string, word string) bool {
	for i, a := range typed {
		if a == word && i > 0 && strings.HasPrefix(typed[i-1], "-") && !strings.Contains(typed[i-1], "=") {
			return true
		}
	}
	return false
}

// runAgain starts `sleipnir chat` with args as a child that has this process's terminal, waits for it, and ends this process with its
// status. first, when there is one, is a command run the same way before it (`login`): what it says, and a Ctrl-C at its prompt, are its
// own, and the chat comes back either way. draft, when there is one, is what the new chat's prompt holds (draftEnv). The children get the provider keys this process holds through sched.PassKeys: on a pipe on
// Unix, in their environment on Windows.
// Ctrl-C is theirs: it is ignored here.
func runAgain(args, first []string, draft string) {
	self, err := os.Executable()
	if err != nil {
		reportError(os.Stderr, err)
		os.Exit(1)
	}
	signal.Ignore(os.Interrupt)
	code, err := runChildren(self, args, first, draft)
	if err != nil {
		reportError(os.Stderr, err)
	}
	os.Exit(code)
}

// draftEnv carries the message a rewind of the conversation put back from the chat that is left to the one that starts (runAgain), which
// takes it out of its environment before anything else reads it.
const draftEnv = "SLEIPNIR_CHAT_DRAFT"

// runChildren runs first (when there is one) and then `chat args` with the program at self, the chat's prompt holding draft, and returns
// the chat's exit status.
func runChildren(self string, args, first []string, draft string) (int, error) {
	child := func(args []string) error {
		cmd := exec.Command(self, args...)
		if draft != "" && args[0] == "chat" {
			cmd.Env = append(os.Environ(), draftEnv+"="+draft)
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		started := sched.PassKeys(cmd) // on a pipe the child reads at its start (in its environment on Windows)
		err := cmd.Start()
		started(err)
		if err != nil {
			return err
		}
		return cmd.Wait()
	}
	if first != nil {
		_ = child(first)
	}
	if err := child(append([]string{"chat"}, args...)); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

// flagIs reports whether the argument a is the flag name (given with or without its dashes) in any spelling the flag package takes:
// one dash or two, with "=value" or not; value is the inline value when inline is set.
func flagIs(a, name string) (value string, inline, ok bool) {
	if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
		return "", false, false
	}
	bare := strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-")
	n, v, has := strings.Cut(bare, "=")
	if n == "" || n != strings.TrimLeft(name, "-") {
		return "", false, false
	}
	return v, has, true
}
