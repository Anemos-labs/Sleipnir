package main

// /rewind in the terminal's chat: back to before one of the person's messages, as the web page's Rewind does (web_rewind.go): the code by
// restoring the first checkpoint taken after it, the conversation by starting the chat again on a copy of the log up to it. The session
// that is left stays recorded, so a rewind of the conversation is also the terminal's fork: /resume reaches the other one again.

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/anemos-labs/sleipnir/internal/checkpoint"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools"
	"github.com/anemos-labs/sleipnir/internal/tui/app"
	"github.com/anemos-labs/sleipnir/internal/tui/input"
	"github.com/anemos-labs/sleipnir/internal/web/translate"
)

// saidMessage is a message of the person in a session's log: its point (the first event that belongs to it), its text on one line, and
// the whole of it.
type saidMessage struct {
	point uint64
	text  string
	full  string
}

// saidMessages lists the person's messages of s, oldest first.
func saidMessages(s *session.Session) (out []saidMessage) {
	_ = s.Log.Flush()
	var mark translate.MessageMark
	_ = events.Scan(filepath.Join(s.Dir, "events.jsonl"), func(e events.Event) error {
		mark.See(e)
		if e.Type != events.TypeUserInput || e.Agent != session.RootAgent {
			return nil
		}
		point := mark.Point(e)
		var p struct {
			Text   string `json:"text"`
			Origin string `json:"origin"`
		}
		if json.Unmarshal(e.Data, &p) == nil && (p.Origin == "" || p.Origin == "user") {
			out = append(out, saidMessage{point, oneLineCLI(tools.SanitizeForTerminal(p.Text), 120), p.Text})
		}
		return nil
	})
	return out
}

// rewindPoints is what `/rewind ` completes to: the person's messages by number, newest first, then the checkpoints that changed files.
// The log is read again only when it has grown.
func rewindPoints(s *session.Session) func() []input.Choice {
	var mu sync.Mutex
	var at uint64
	var list []input.Choice
	return func() []input.Choice {
		mu.Lock()
		defer mu.Unlock()
		if seq := s.Log.Seq(); seq != at || at == 0 {
			at, list = seq, nil
			said := saidMessages(s)
			for i := len(said) - 1; i >= 0; i-- {
				list = append(list, input.Choice{Text: strconv.Itoa(i + 1), Detail: "before “" + said[i].text + "”"})
			}
			cps := s.Ckpt.List()
			for i := len(cps) - 1; i >= 0; i-- {
				if c := cps[i]; len(c.Files) > 0 {
					list = append(list, input.Choice{Text: c.ID, Detail: fmt.Sprintf("files only: %s, %s", c.Time.Format("15:04:05"), plural(len(c.Files), "1 file", fmt.Sprintf("%d files", len(c.Files))))})
				}
			}
		}
		return list
	}
}

// rewindTo is what can go back to before the message numbered point; a checkpoint has no choice.
func rewindTo(point string) []input.Choice {
	if _, err := strconv.Atoi(point); err != nil {
		return nil
	}
	return []input.Choice{
		{Text: "both", Detail: "the files and the conversation go back to before the message"},
		{Text: "conversation", Detail: "the conversation goes on from before it; the files stay as they are"},
		{Text: "code", Detail: "the files go back to before it; the conversation stays"},
	}
}

// shownRewind is a rewind of files whose plan the person was shown: /rewind yes does it.
type shownRewind struct {
	args []string // what /rewind was given
	plan string
}

// shownRewinds holds the last plan each session's person was shown, by session id.
var shownRewinds sync.Map

// takeShown is the rewind /rewind yes confirms; ok is false when no plan was shown since the last one.
func takeShown(w io.Writer, s *session.Session) (r shownRewind, ok bool) {
	v, ok := shownRewinds.LoadAndDelete(s.ID)
	if !ok {
		fmt.Fprintln(w, "rewind: there is nothing to confirm; /rewind ID shows what it would change first")
		return r, false
	}
	return v.(shownRewind), true
}

// rewindWords says what a rewind does to a file.
var rewindWords = map[checkpoint.Action]string{checkpoint.ActionDelete: "remove", checkpoint.ActionRmdir: "remove if empty"}

// filesPlan is the plan of a restore of checkpoint cp, a line for each file; n counts the files it changes and refused those that stop
// it: they cannot be put back, or someone else changed them.
func filesPlan(s *session.Session, cp string) (lines []string, n, refused int, err error) {
	rep, err := s.Ckpt.Restore(cp, checkpoint.RestoreOpts{DryRun: true, Captured: true})
	if err != nil {
		return nil, 0, 0, err
	}
	for _, f := range rep.Files {
		word := firstNonEmpty(rewindWords[f.Action], "put back")
		switch f.Outcome {
		case checkpoint.OutcomeUnchanged:
			continue
		case checkpoint.OutcomePlanned:
			if f.Action != checkpoint.ActionRmdir {
				n++
			}
		case checkpoint.OutcomeKept:
			word = "leave"
		default:
			refused++
			word = "cannot put back"
		}
		line := "  " + word + "  " + f.Path
		if f.Detail != "" && f.Action != checkpoint.ActionRmdir {
			line += "  (" + f.Detail + ")"
		}
		lines = append(lines, tools.SanitizeForTerminal(line))
	}
	return lines, n, refused, nil
}

// rewindFiles puts the files back as they were before checkpoint cp. The first time it only shows the plan, which args ask for; with
// shown, the plan the person has seen and confirmed, it does it, unless the plan is another by now. done reports that the files are as
// they were then.
func rewindFiles(w io.Writer, s *session.Session, cp string, args []string, shown string) (done bool) {
	lines, n, refused, err := filesPlan(s, cp)
	plan := strings.Join(lines, "\n")
	switch {
	case err != nil:
		fmt.Fprintln(w, "rewind:", err)
		return false
	case refused > 0:
		fmt.Fprintf(w, "%s\nnothing is put back while a file cannot be: keep what you need of it, then try again\n", plan)
		return false
	case n == 0:
		if plan != "" {
			fmt.Fprintln(w, plan)
		}
		fmt.Fprintln(w, "no file to put back")
		return true
	case plan != shown:
		if shown != "" {
			fmt.Fprintln(w, "the files changed since: this is the plan now")
		}
		shownRewinds.Store(s.ID, shownRewind{args, plan})
		fmt.Fprintf(w, "to before %s:\n%s\n/rewind yes does it; /rewind undo takes it back afterwards\n", cp, plan)
		return false
	}
	return restoreFiles(w, s, cp)
}

// agentsAtWork says so when child agents are at work: files are not put back under them.
func agentsAtWork(w io.Writer, s *session.Session) bool {
	if s.Tree == nil || s.Tree.Running("") == 0 {
		return false
	}
	fmt.Fprintln(w, "rewind: child agents are at work; try again when they are done, or stop them (/agents stop all)")
	return true
}

// restoreFiles restores checkpoint cp, with everything it overwrites saved first, and tells the agent.
func restoreFiles(w io.Writer, s *session.Session, cp string) (done bool) {
	if agentsAtWork(w, s) {
		return false
	}
	rep, undo, err := s.Ckpt.RestoreWithUndo(cp)
	if n := rewindNote(rep); n != "" {
		s.Send(n)
	}
	if err != nil {
		fmt.Fprintln(w, "rewind:", err)
		return false
	}
	fmt.Fprintln(w, rep.Summary())
	if undo != "" {
		fmt.Fprintln(w, "/rewind undo takes it back")
	}
	if err := rep.Err(); err != nil {
		fmt.Fprintln(w, tools.SanitizeForTerminal(err.Error()))
		return false
	}
	return true
}

// undoRewind takes the last restore of files back, unless one of them changed since.
func undoRewind(w io.Writer, s *session.Session) {
	u, cp, ok := s.Ckpt.LatestRestore()
	if !ok {
		fmt.Fprintln(w, "rewind: there is nothing to undo")
		return
	}
	if agentsAtWork(w, s) {
		return
	}
	rep, err := s.Ckpt.RestoreUndo(u.ID)
	if n := checkpoint.UndoNote(rep, cp); n != "" {
		s.Send(n)
	}
	if err != nil {
		fmt.Fprintln(w, "rewind:", err)
	}
	for _, f := range rep.Files {
		switch f.Outcome {
		case checkpoint.OutcomeConflict, checkpoint.OutcomeUnrestorable, checkpoint.OutcomeKept, checkpoint.OutcomeFailed:
			fmt.Fprintln(w, tools.SanitizeForTerminal("  "+f.Path+"  ("+f.Detail+")"))
		}
	}
	if err == nil {
		fmt.Fprintf(w, "the rewind to before %s is undone\n", cp)
	}
}

// rewind is /rewind with no argument (the checkpoints that changed files), a checkpoint (what restoring it changes), yes (does that) or
// undo.
func rewind(w io.Writer, s *session.Session, args []string) {
	if len(args) == 0 {
		n := 0
		for _, c := range s.Ckpt.List() {
			if len(c.Files) == 0 { // a checkpoint that touched nothing has nothing to put back
				continue
			}
			fmt.Fprintf(w, "  %s  %s  %s  %s\n", c.ID, c.Time.Format("15:04:05"), plural(len(c.Files), "1 file", fmt.Sprintf("%d files", len(c.Files))), c.Label)
			n++
		}
		if n == 0 {
			fmt.Fprintln(w, "no checkpoints yet (one is kept for each turn that changes a file)")
		} else {
			fmt.Fprintln(w, "/rewind ID shows what putting the files back as they were changes; /diff ID shows what changed")
		}
		return
	}
	if args[0] == "undo" {
		undoRewind(w, s)
		return
	}
	shown := ""
	if args[0] == "yes" {
		r, ok := takeShown(w, s)
		if !ok {
			return
		}
		args, shown = r.args, r.plan
	}
	if _, err := strconv.Atoi(args[0]); err == nil {
		fmt.Fprintln(w, "rewind: going back to before a message needs the full chat (without --plain); here /rewind takes a checkpoint's id")
		return
	}
	rewindFiles(w, s, args[0], args, shown)
}

// rewind is /rewind of the chat on a terminal. A number is a message of the person; anything else is the plain chat's /rewind.
func (h *sessionHost) rewind(args []string, out io.Writer) app.CommandResult {
	shown := ""
	if len(args) > 0 && args[0] == "yes" {
		r, ok := takeShown(out, h.s)
		if !ok {
			return app.CommandResult{}
		}
		args, shown = r.args, r.plan
	}
	n, err := 0, error(nil)
	if len(args) > 0 {
		n, err = strconv.Atoi(args[0])
	}
	if shown != "" && err != nil {
		rewindFiles(out, h.s, args[0], args, shown)
		return app.CommandResult{}
	}
	if len(args) == 0 || err != nil {
		rewind(out, h.s, args)
		return app.CommandResult{}
	}
	said := saidMessages(h.s)
	if n < 1 || n > len(said) {
		fmt.Fprintf(out, "rewind: there is no message %d (the session has %d)\n", n, len(said))
		return app.CommandResult{}
	}
	m, what := said[n-1], strings.Join(args[1:], " ")
	code := what == "code" || what == "both"
	if !code && what != "conversation" {
		fmt.Fprintf(out, "message %d: “%s”\nsay what goes back to before it: /rewind %d both | conversation | code\n", n, m.text, n)
		return app.CommandResult{}
	}
	if code {
		if ckpt := checkpointFrom(h.s, m.point); ckpt == "" {
			fmt.Fprintln(out, "no file changed since that message")
		} else if !rewindFiles(out, h.s, ckpt, args, shown) {
			return app.CommandResult{}
		}
		if what == "code" {
			return app.CommandResult{}
		}
	}
	id, _, fresh, err := forkAt(h.s, m.point)
	if err != nil {
		fmt.Fprintln(out, "rewind:", tools.SanitizeForTerminal(err.Error()))
		return app.CommandResult{}
	}
	restart, err := restartArgs(h.s, []string{"--resume", id}, false)
	if err != nil {
		fmt.Fprintln(out, "rewind:", err)
		return app.CommandResult{}
	}
	fmt.Fprintf(out, "rewound to before “%s”", m.text)
	if fresh {
		fmt.Fprint(out, ": it was the first message, so the conversation starts empty")
	}
	fmt.Fprintf(out, "\nwhat was said after it is kept: /resume %s; the message is back in the prompt to change and send again\n", h.s.ID)
	h.draft = m.full
	return app.CommandResult{Restart: restart}
}

// checkpointFrom is the checkpoint whose restore puts back every file changed since point: the first with files of those that began at
// or after it, "" when there is none. A checkpoint the log names earlier began earlier, whatever it says of it later.
func checkpointFrom(s *session.Session, point uint64) string {
	first := ""
	earlier := map[string]bool{}
	_ = events.Scan(filepath.Join(s.Dir, "events.jsonl"), func(e events.Event) error {
		var p struct {
			ID string `json:"id"`
		}
		if first != "" || e.Type != "checkpoint" || json.Unmarshal(e.Data, &p) != nil {
			return nil
		}
		if e.Seq < point {
			earlier[p.ID] = true
		} else if !earlier[p.ID] {
			first = p.ID
		}
		return nil
	})
	return s.Ckpt.FirstChanged(first)
}
