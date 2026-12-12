package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
)

// ResolveResume finds the session directory a resume request names: "latest" is
// the newest session of this project that has something to resume, anything with
// a path separator is a directory, and anything else is a session id under the
// state directory.
func ResolveResume(home, root, spec string) (string, error) {
	spec = strings.TrimSpace(spec)
	sessions := filepath.Join(stateRoot(home), "sessions")
	switch {
	case spec == "" || spec == "latest":
		ents, err := os.ReadDir(sessions)
		if err != nil {
			return "", fmt.Errorf("no sessions to resume (%s)", sessions)
		}
		names := make([]string, 0, len(ents))
		for _, e := range ents {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(names))) // ids start with a timestamp
		for _, n := range names {
			d := filepath.Join(sessions, n)
			li := inspectLog(d)
			if li.root != root {
				continue
			}
			if li.resumable() {
				return d, nil
			}
		}
		return "", fmt.Errorf("no session of %s has anything to resume from: none got as far as a finished step", root)
	case strings.ContainsAny(spec, `/\`):
		if !hasLog(spec) {
			return "", fmt.Errorf("%s is not a session directory (no events.jsonl)", spec)
		}
		return checkResumable(spec)
	default:
		// spec has no separator here; what is left to refuse is a name that is not one session directory's (".." and,
		// on Windows, a drive or a reserved device name).
		if !filepath.IsLocal(spec) {
			return "", fmt.Errorf("no session %q (looked in %s)", spec, sessions)
		}
		d := filepath.Join(sessions, spec)
		if !hasLog(d) {
			return "", fmt.Errorf("no session %q (looked in %s)", spec, sessions)
		}
		return checkResumable(d)
	}
}

// LastStart is what the latest session.start of the session in dir says it ran with. A /restart that changes it starts the session
// again in the same log, so the latest record, not the first, is what a resume continues.
type LastStart struct {
	// Sandbox is the container the session's commands ran in (--sandbox, as Spec.String gives it), "" for none.
	Sandbox        string
	SandboxNetwork bool
	// Git is the git mode the session ran in ("" in logs that do not record it).
	Git string
}

// LatestStart reads the latest session.start of the session log in dir, and the git mode of the latest permission state (the zero LastStart when there is none).
func LatestStart(dir string) LastStart {
	var ls LastStart
	scanHead(dir, func(e events.Event) bool {
		if e.Type == events.TypeSessionStart {
			var d struct {
				Sandbox        string `json:"sandbox"`
				SandboxNetwork bool   `json:"sandbox_network"`
				Git            string `json:"git"`
			}
			_ = json.Unmarshal(e.Data, &d)
			ls = LastStart{Sandbox: d.Sandbox, SandboxNetwork: d.SandboxNetwork, Git: d.Git}
		}
		if e.Type == events.TypePermState { // a fork's log ends with the permissions its source has now
			var d struct {
				Git string `json:"git"`
			}
			if json.Unmarshal(e.Data, &d) == nil && d.Git != "" {
				ls.Git = d.Git
			}
		}
		return true
	}, events.TypeSessionStart, events.TypePermState)
	return ls
}

// checkResumable refuses a session that cannot be continued, in words that say why.
func checkResumable(dir string) (string, error) {
	if !inspectLog(dir).resumable() {
		return "", fmt.Errorf("%s has no snapshot of its agent: it ended before its first step was done, so there is nothing to resume from", dir)
	}
	return dir, nil
}

// Resumable reports whether a session has a snapshot of the agent the person talks to.
func Resumable(dir string) bool { return inspectLog(dir).resumable() }

// hasLog reports whether events.jsonl exists and is not a directory in a session directory.
func hasLog(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "events.jsonl"))
	return err == nil && !st.IsDir()
}

// errStopHead ends scanHead early.
var errStopHead = errors.New("session: stop")

// scanHead calls fn for the events of the given types in a log, in order, until it returns false. Only those lines are decoded
// (events.ScanFilter): a resume reads the log this way more than once before the session opens, and a long log is mostly turns.
func scanHead(dir string, fn func(events.Event) bool, types ...string) {
	_ = events.ScanFilter(filepath.Join(dir, "events.jsonl"), events.Types(types...), func(e events.Event) error {
		if !fn(e) {
			return errStopHead
		}
		return nil
	})
}

// logInfo is what a resume decision needs to know about a session log.
type logInfo struct {
	id       string          // original session id of a worktree record, independent of a custom log directory
	root     string          // project root the session was started in ("" when unknown)
	recovery bool            // the log holds a worktree record (readIsolation)
	snaps    map[string]bool // the agents that saved a snapshot
}

// resumable requires a snapshot of the agent the person talks to.
func (l logInfo) resumable() bool { return l.snaps[RootAgent] }

// inspectLog reads the head of a session log: session.start (the first one
// decides root), a worktree record and which agents saved a snapshot.
func inspectLog(dir string) logInfo {
	li := logInfo{snaps: map[string]bool{}}
	started := false
	scanHead(dir, func(e events.Event) bool {
		switch e.Type {
		case isolationEvent:
			li.recovery = true
			li.id = e.Session
		case events.TypeSessionStart:
			if !started {
				started = true
				var d struct {
					Root string `json:"root"`
				}
				_ = json.Unmarshal(e.Data, &d)
				li.root = d.Root
			}
		case events.TypeAgentSnapshot:
			li.snaps[e.Agent] = true
		}
		return !(started && li.resumable())
	}, isolationEvent, events.TypeSessionStart, events.TypeAgentSnapshot)
	return li
}

// restore recovers the conversation of the agent the person talks to from its newest snapshot. The children of the session's
// tree are restored by the tree itself (restoredChildren), each from its own snapshot when it next runs.
func (s *Session) restore() error {
	a := s.Agent
	snap, err := s.latestSnapshot(a.ID())
	if err != nil {
		return err
	}
	if err := a.Restore(*snap); err != nil {
		return err
	}
	s.resumedNote = resumedNote(afterSnapshot(s.Dir, a.ID()))
	s.carrySpend()
	// What the restored thread points at must still resolve: folded turns (recall
	// turns=...) and truncated output (recall handle=...) live in the blob store,
	// their indexes in memory.
	s.deferArchive("", a.ID(), "resume: the archive could not be re-indexed, so recall of folded turns may miss: ")
	if _, err := agent.RebuildHandles(s.Dir, s.handles); err != nil {
		s.notice("", "resume: recall handles could not be restored: "+err.Error())
	}
	return nil
}

// snapshotRead is what agent.LatestSnapshot returned.
type snapshotRead struct {
	snap *agent.Snapshot
	err  error
}

// readSnapshotAhead starts reading the main agent's newest snapshot from the log in dir, for restore. It is the one read of a
// resume that decodes much of the log (every request and response of the main agent), and nothing that runs before restore writes
// what it reads (the main agent's turns, requests, responses and snapshots): it runs while the session is built, instead of after.
func readSnapshotAhead(dir string) chan snapshotRead {
	ch := make(chan snapshotRead, 1)
	go func() {
		snap, err := agent.LatestSnapshot(dir, RootAgent)
		ch <- snapshotRead{snap, err}
	}()
	return ch
}

// latestSnapshot is agent.LatestSnapshot of the session's log, taken from readSnapshotAhead for the main agent.
func (s *Session) latestSnapshot(id string) (*agent.Snapshot, error) {
	if ch := s.snapAhead; ch != nil {
		s.snapAhead = nil
		if r := <-ch; id == RootAgent {
			return r.snap, r.err
		}
	}
	return agent.LatestSnapshot(s.Dir, id)
}

// waitSnapshotAhead waits for a readSnapshotAhead that restore will not take (the session failed to open).
func (s *Session) waitSnapshotAhead() {
	if ch := s.snapAhead; ch != nil {
		s.snapAhead = nil
		<-ch
	}
}

// deferArchive re-indexes the turns the log holds for agentID when its archive is first read (kv.Archive.Defer), not now: the
// re-index decodes every turn of a long session, which made a resume take seconds for a recall that may never come. A failure
// is a notice to who, starting with failure.
func (s *Session) deferArchive(who, agentID, failure string) {
	dir, ar := s.Dir, s.archive
	ar.Defer(agentID, func() {
		if _, err := agent.RebuildArchive(dir, agentID, ar); err != nil {
			s.notice(who, failure+err.Error())
		}
	})
}

// carrySpend keeps what a resumed session had spent before: the restored agent and the children that come back carry their own
// spend, but a child that was closed, a goal's judge, the lessons and the memory's embeddings and reranks do not, and without this
// the budget and every figure of the session would start lower than what was spent. The difference to the total the log records
// (Summarize: the last run's total, and the responses after it of a run that never ended) is the session's own spend.
func (s *Session) carrySpend() {
	known := Summarize(filepath.Join(s.Dir, "events.jsonl"))
	carried := known.CostUSD - s.cost()
	list, _ := s.listCost()
	carriedList := known.ListUSD - list
	s.mu.Lock()
	defer s.mu.Unlock()
	if carried > 1e-9 {
		s.judgeUSD += carried
	}
	if carriedList > 1e-9 {
		s.judgeListUSD += carriedList
	}
}

// afterSnapshot reads what an agent's log holds past its newest snapshot: the messages it was given and how many tool calls it made.
// A session that stopped unexpectedly (a crash, a kill, a power loss) did that work, but its restored conversation does not hold it.
func afterSnapshot(dir, agentID string) (msgs []string, calls int) {
	_ = events.ScanFilter(filepath.Join(dir, "events.jsonl"), events.AgentTypes(agentID, events.TypeAgentSnapshot, events.TypeToolCall, events.TypeUserInput), func(e events.Event) error {
		if e.Agent != agentID {
			return nil
		}
		switch e.Type {
		case events.TypeAgentSnapshot:
			msgs, calls = nil, 0
		case events.TypeToolCall:
			calls++
		case events.TypeUserInput:
			var d struct{ Text, Origin string }
			if json.Unmarshal(e.Data, &d) == nil && strings.TrimSpace(d.Text) != "" && (d.Origin == "" || d.Origin == string(core.OriginUser)) {
				msgs = append(msgs, d.Text)
			}
		}
		return nil
	})
	return msgs, calls
}

// ResumedNoteStart opens the note that heads the first message after a resume whose conversation lacks work (resumedNote).
const ResumedNoteStart = "[This session stopped unexpectedly and was resumed."

// resumedNote is what heads the first message after a resume whose log holds work past the restored conversation, "" when it holds
// none: how many tool calls the conversation lacks, with the person's messages it lacks quoted, so that the model checks what is
// done before it repeats a commit, a push or a message.
func resumedNote(msgs []string, calls int) string {
	if len(msgs) == 0 && calls == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(ResumedNoteStart + " Your conversation is restored from an earlier point")
	if calls > 0 {
		fmt.Fprintf(&b, ": %d tool call(s) made after it are not in it, and their effects (file changes, commits, pushes, messages, child agents) may already be there", calls)
	}
	b.WriteString(". Check the current state (git status, git log, the files) before you repeat any of it.")
	if len(msgs) > 0 {
		b.WriteString(" The person's messages after that point, which your conversation does not hold:")
		for _, m := range msgs {
			b.WriteString("\n> " + strings.ReplaceAll(clipRunes(m, 2000), "\n", "\n> "))
		}
	}
	b.WriteString("]\n\n")
	return b.String()
}

// EarlierSessions are the directories of the sessions of this project that can be continued, newest first, at most n; the session itself
// is not among them. It reads only the head of a log, and only of the newest few hundred sessions.
func (s *Session) EarlierSessions(n int) []string {
	sessions := filepath.Join(stateRoot(s.opts.Home), "sessions")
	ents, err := os.ReadDir(sessions)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() && e.Name() != s.ID {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names))) // ids start with a timestamp
	names = names[:min(len(names), 300)]
	var out []string
	for _, name := range names {
		d := filepath.Join(sessions, name)
		if li := inspectLog(d); li.root == s.opts.Root && li.resumable() {
			if out = append(out, d); len(out) == n {
				break
			}
		}
	}
	return out
}

// CheckResume says whether a resume request (what /resume was given: "" or "latest", an id, a directory) names something that can be
// resumed, so that a chat can say so and stay open instead of ending in the error of a start that cannot happen.
func (s *Session) CheckResume(spec string) error {
	_, err := ResolveResume(s.opts.Home, s.opts.Root, spec)
	return err
}
