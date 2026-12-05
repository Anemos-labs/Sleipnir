package perm

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/shellparse"
)

// Publish is one command that sends something to a code host, as Config.PublishCheck is asked about it.
type Publish struct {
	// Request is the request the command is part of.
	Request Request
	// Program is "git", "gh" or "mcp" (a tool of a code host's MCP server); Args are its arguments as the shell passes them (quotes
	// removed, variables not expanded), or the texts of the tool's input.
	Program string
	Args    []string
	// What names the command: "git push", "gh pr create", "gh api POST", ...
	What string
	// Dirs are the directories the command may run in: the request's directory, or where the line's cd commands led. Dirs
	// Unknown is set when a cd could not be followed, so the command may run somewhere else as well.
	Dirs        []string
	DirsUnknown bool
	// Stdin is the text fed to the command by its heredocs and here-strings (gh pr create --body-file - <<EOF).
	Stdin []string
}

// publishRefusal is why Config.PublishCheck refuses the command u, or "" when it allows it, has nothing to say, or is not asked:
// only a command that publishes, in the fork or github git mode (local refuses publishing outright, gitModeRefusal).
func (ev *evaluator) publishRefusal(u *unit) string {
	check := ev.e.cfg.PublishCheck
	if check == nil || ev.e.cfg.Git == GitLocal {
		return ""
	}
	if u.tool {
		if what, ok := mcpPublishes(ev.r.Tool); ok {
			if why := check(Publish{Request: ev.r, Program: "mcp", What: what, Args: jsonStrings(ev.r.Input), Dirs: []string{ev.startDir()}}); why != "" {
				return "publish guard: " + why
			}
		}
		return ""
	}
	if u.simple == nil {
		return ""
	}
	prog := programBase(u.simple.Program)
	var what string
	var ok bool
	switch prog {
	case "git":
		var g gitCall
		g, ok = ev.gitPublishes(u, u.simple.Args)
		what = g.what
	case "gh":
		what, ok = ghWrites(u.simple.Args)
	}
	if !ok {
		return ""
	}
	dirs := u.dirs
	if len(dirs) == 0 && !u.dirsUnknown {
		dirs = []string{ev.startDir()}
	}
	p := Publish{Request: ev.r, Program: prog, Args: append([]string(nil), u.simple.Args...), What: what, Dirs: dirs,
		DirsUnknown: u.dirsUnknown, Stdin: stdinTexts(ev.r.Command, u.simple)}
	if why := check(p); why != "" {
		return "publish guard: " + why
	}
	return ""
}

// jsonStrings are the strings in a JSON value, in order.
func jsonStrings(raw json.RawMessage) []string {
	var out []string
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		t, err := dec.Token()
		if err != nil {
			return out
		}
		if s, ok := t.(string); ok {
			out = append(out, s)
		}
	}
}

// stdinTexts returns what the heredocs and here-strings of s feed it: a here-string's word, and the body of each heredoc found in
// line, the command line s was parsed from (the lines after the operator up to the delimiter).
func stdinTexts(line string, s *shellparse.Simple) []string {
	var out []string
	from := 0
	if i := strings.Index(line, s.Raw); s.Raw != "" && i >= 0 {
		from = i // the heredoc of an earlier command on the line is not this one's
	}
	for _, r := range s.Redirects {
		switch r.Op {
		case "<<<":
			out = append(out, r.Target)
		case "<<", "<<-":
			if body, next, ok := heredocBody(line, from, r.Target, r.Op == "<<-"); ok {
				out = append(out, body)
				from = next
			}
		}
	}
	return out
}

// heredocBody finds, at or after from in line, the body of a heredoc whose delimiter is delim: the text from the line after the
// first "<<" that names it to the line that is the delimiter alone (leading tabs stripped with dash). It returns the body and where
// the search for a later heredoc continues.
func heredocBody(line string, from int, delim string, dash bool) (string, int, bool) {
	if delim == "" || from >= len(line) {
		return "", from, false
	}
	at := strings.Index(line[from:], "<<")
	if at < 0 {
		return "", from, false
	}
	at += from
	nl := strings.IndexByte(line[at:], '\n')
	if nl < 0 {
		return "", from, false
	}
	start := at + nl + 1
	var body strings.Builder
	for pos := start; pos < len(line); {
		end := strings.IndexByte(line[pos:], '\n')
		var ln string
		next := len(line)
		if end < 0 {
			ln = line[pos:]
		} else {
			ln = line[pos : pos+end]
			next = pos + end + 1
		}
		cmp := ln
		if dash {
			cmp = strings.TrimLeft(cmp, "\t")
		}
		if cmp == delim {
			return body.String(), next, true
		}
		body.WriteString(ln)
		body.WriteByte('\n')
		pos = next
	}
	return body.String(), len(line), true
}
