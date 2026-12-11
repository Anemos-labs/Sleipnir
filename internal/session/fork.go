package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/anemos-labs/sleipnir/internal/agent"
	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/events"
)

// ForkLog makes a new session directory under home's state root (SessionsDir) from the session in srcDir as it was before the
// event whose sequence number is before: the log's events up to that one (excluded), the blobs they may refer to (hard links where
// the file system allows them, else copies), and a snapshot of the agent the person talks to that holds its conversation up to that
// point, so that a resume of the new id continues from there. The copy ends with a session.end (EndFork) at what it had spent. An agent keeps only its newest snapshot, so the one written here is
// that snapshot with the turns from the point on taken away (or, when it no longer holds the turn the point starts, the turns the
// log recorded before the point, unless a compaction folded them). fresh reports a point before the first turn: the snapshot's
// conversation is empty.
//
// Two things are as they are now, not as they were at the point. The file checkpoints all come along, linked, so the code can go back
// as far as it can in the source, and a restore made there can be undone here. The permissions are the newest the source's log holds,
// so no rule taken back returns and no denial is lost.
//
// The source is not changed. The caller saves its permissions and flushes its log first. A before just past the log's last event
// copies the whole log (a fork of the session as it is); any other before that no event of the log reaches is refused: the point is
// not in this log.
func ForkLog(home, srcDir string, before uint64) (id, dir string, fresh bool, err error) {
	if before == 0 {
		return "", "", false, errors.New("fork: no point in the log")
	}
	src, err := os.Open(filepath.Join(srcDir, "events.jsonl"))
	if err != nil {
		return "", "", false, fmt.Errorf("fork: %w", err)
	}
	defer src.Close()
	sessions := SessionsDir(home)
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		return "", "", false, fmt.Errorf("fork: %w", err)
	}
	for range 5 { // a fresh id: the random part makes a collision rare, and Mkdir refuses one
		id = newID(time.Now())
		dir = filepath.Join(sessions, id)
		if err = os.Mkdir(dir, 0o700); err == nil {
			break
		}
	}
	if err != nil {
		return "", "", false, fmt.Errorf("fork: %w", err)
	}
	made, done := dir, false
	defer func() {
		if !done {
			_ = os.RemoveAll(made) // made, not dir: a failed return has cleared the named results
		}
	}()
	out, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", "", false, fmt.Errorf("fork: %w", err)
	}
	w := bufio.NewWriter(out)
	rd := bufio.NewReader(src)
	reached, last := false, uint64(0)
	for {
		line, rerr := rd.ReadBytes('\n')
		if len(line) > 0 {
			var e struct {
				Seq uint64 `json:"seq"`
			}
			if line[len(line)-1] != '\n' || json.Unmarshal(line, &e) != nil {
				break // a torn or unreadable last line is not copied (the log's own reader skips it too)
			}
			if e.Seq >= before {
				reached = true
				break
			}
			last = e.Seq
			if _, err := w.Write(line); err != nil {
				out.Close()
				return "", "", false, fmt.Errorf("fork: %w", err)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			return "", "", false, fmt.Errorf("fork: %w", rerr)
		}
	}
	if err := w.Flush(); err != nil {
		out.Close()
		return "", "", false, fmt.Errorf("fork: %w", err)
	}
	if err := out.Close(); err != nil {
		return "", "", false, fmt.Errorf("fork: %w", err)
	}
	if !reached && (last == 0 || before != last+1) {
		return "", "", false, fmt.Errorf("fork: the log has no event at %d", before)
	}
	// before the blobs: a manifest is written after the contents it names
	if err := linkTree(filepath.Join(srcDir, "checkpoints"), filepath.Join(dir, "checkpoints")); err != nil {
		return "", "", false, fmt.Errorf("fork: checkpoints: %w", err)
	}
	if err := linkTree(filepath.Join(srcDir, "blobs"), filepath.Join(dir, "blobs")); err != nil {
		return "", "", false, fmt.Errorf("fork: blobs: %w", err)
	}
	if err := copyPermissions(srcDir, dir); err != nil {
		return "", "", false, fmt.Errorf("fork: permissions: %w", err)
	}
	fresh, err = snapshotAt(srcDir, dir, before)
	if err != nil {
		return "", "", false, fmt.Errorf("fork: %w", err)
	}
	// The copy holds the start of the run it was cut from, not its end: it ends here, at what it had spent, so that a copy nobody
	// went on with is not listed as a run that was interrupted.
	sum := Summarize(filepath.Join(dir, "events.jsonl"))
	end := map[string]any{"cost_usd": sum.CostUSD, "reason": EndFork}
	if sum.Plan {
		end["list_usd"], end["plan"] = sum.ListUSD, true
	}
	if err := appendEvent(dir, "", events.TypeSessionEnd, end); err != nil {
		return "", "", false, fmt.Errorf("fork: %w", err)
	}
	done = true
	return id, dir, fresh, nil
}

// snapshotAt appends to the log in dir (the copy of srcDir's up to before) an agent.snapshot of the agent the person talks to
// that holds its conversation before the point, its blob written to dir's blobs; fresh when that conversation is empty.
func snapshotAt(srcDir, dir string, before uint64) (fresh bool, err error) {
	var (
		latest   core.Hash         // the newest snapshot of the root agent in the whole source log
		at       core.TurnID       // the first turn of the root agent at or after the point
		found    bool              // at is set
		turns    []json.RawMessage // the root agent's turns the log recorded before the point
		compacts bool              // a compaction of the root agent before the point rewrote its thread
	)
	err = events.Scan(filepath.Join(srcDir, "events.jsonl"), func(e events.Event) error {
		if e.Agent != RootAgent {
			return nil
		}
		switch e.Type {
		case events.TypeAgentSnapshot:
			var d struct {
				Blob core.Hash `json:"blob"`
			}
			if json.Unmarshal(e.Data, &d) == nil && d.Blob != "" {
				latest = d.Blob
			}
		case events.TypeTurnAppend:
			var t struct {
				ID core.TurnID `json:"id"`
			}
			if json.Unmarshal(e.Data, &t) != nil {
				return nil
			}
			if e.Seq < before {
				turns = append(turns, e.Data)
			} else if !found {
				at, found = t.ID, true
			}
		case events.TypeCompactCommit:
			if e.Seq < before {
				compacts = true
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	blobs, err := events.NewDirBlobs(filepath.Join(dir, "blobs"))
	if err != nil {
		return false, err
	}
	// save writes the snapshot of n turns and the event that names it.
	save := func(snap any, n, requests int) error {
		b, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		h, err := blobs.Put(b)
		if err != nil {
			return err
		}
		return appendEvent(dir, RootAgent, events.TypeAgentSnapshot, map[string]any{"blob": h, "turns": n, "bytes": len(b), "requests": requests, "forked": true})
	}
	if len(turns) == 0 && !compacts {
		return true, save(agent.EmptySnapshot(RootAgent), 0, 0)
	}
	var snap map[string]json.RawMessage
	if latest != "" {
		// read from the source: a snapshot written while the blobs were being linked is in its store, not yet in the copy's
		b, gerr := blobs.Get(latest)
		if src, err := events.NewDirBlobs(filepath.Join(srcDir, "blobs")); err == nil {
			if sb, serr := src.Get(latest); serr == nil {
				b, gerr = sb, nil
			}
		}
		if gerr == nil {
			_ = json.Unmarshal(b, &snap)
		}
	}
	kept, ok := truncatedTurns(snap, at, found)
	if !found && snap != nil { // no turn from the point on (the whole session): the newest snapshot, compacted or not, and what came after it
		kept, ok = withLaterTurns(snap, turns)
	}
	if !ok {
		if compacts || snap == nil {
			return false, errors.New("the conversation was compacted since that message, so it cannot be taken back to before it: choose a later message")
		}
		kept = turns
	}
	if len(kept) == 0 {
		return true, save(agent.EmptySnapshot(RootAgent), 0, 0)
	}
	var next core.TurnID
	for _, raw := range kept {
		var t struct {
			ID core.TurnID `json:"id"`
		}
		if json.Unmarshal(raw, &t) == nil {
			next = max(next, t.ID+1)
		}
	}
	tb, err := json.Marshal(kept)
	if err != nil {
		return false, err
	}
	nb, _ := json.Marshal(next)
	snap["turns"], snap["next_turn"] = tb, nb
	var requests int
	_ = json.Unmarshal(snap["requests"], &requests)
	return false, save(snap, len(kept), requests)
}

// copyPermissions appends the newest permission state of srcDir's log to the log in dir.
func copyPermissions(srcDir, dir string) error {
	var last json.RawMessage
	err := events.Scan(filepath.Join(srcDir, "events.jsonl"), func(e events.Event) error {
		if e.Type == events.TypePermState {
			last = e.Data
		}
		return nil
	})
	if err != nil || last == nil {
		return err
	}
	return appendEvent(dir, "", events.TypePermState, last)
}

// appendEvent adds an event to the end of the log in dir, which no session has open.
func appendEvent(dir, agentID, typ string, data any) error {
	path := filepath.Join(dir, "events.jsonl")
	e := events.Event{TS: time.Now().UTC(), Agent: agentID, Type: typ}
	err := events.Scan(path, func(l events.Event) error {
		e.Seq, e.Session = l.Seq, l.Session
		return nil
	})
	if err != nil {
		return err
	}
	e.Seq++
	if e.Data, err = json.Marshal(data); err != nil {
		return err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// truncatedTurns is the turns of a snapshot (its JSON fields) before the turn at, which it must hold; ok is false when it does not
// (no snapshot, or a compaction folded that turn).
func truncatedTurns(snap map[string]json.RawMessage, at core.TurnID, found bool) ([]json.RawMessage, bool) {
	if snap == nil || !found {
		return nil, false
	}
	var turns []json.RawMessage
	if json.Unmarshal(snap["turns"], &turns) != nil {
		return nil, false
	}
	for i, raw := range turns {
		var t struct {
			ID core.TurnID `json:"id"`
		}
		if json.Unmarshal(raw, &t) == nil && t.ID == at {
			return turns[:i], true
		}
	}
	return nil, false
}

// withLaterTurns is the conversation of snap with the turns of logTurns it does not hold yet (those after its newest turn) after it:
// the conversation as the log has it at its end. A snapshot holds the conversation as a compaction left it, which the log's turns do
// not, so it is the base. It reports false when snap's turns cannot be read.
func withLaterTurns(snap map[string]json.RawMessage, logTurns []json.RawMessage) ([]json.RawMessage, bool) {
	var turns []json.RawMessage
	if json.Unmarshal(snap["turns"], &turns) != nil {
		return nil, false
	}
	var top core.TurnID
	for _, raw := range turns {
		var t struct {
			ID core.TurnID `json:"id"`
		}
		if json.Unmarshal(raw, &t) == nil {
			top = max(top, t.ID)
		}
	}
	for _, raw := range logTurns {
		var t struct {
			ID core.TurnID `json:"id"`
		}
		if json.Unmarshal(raw, &t) == nil && t.ID > top {
			turns = append(turns, raw)
			top = t.ID
		}
	}
	return turns, true
}

// linkTree makes dst a copy of the regular files under src, each a hard link when the file system allows it; a missing src is an
// empty tree, and a file removed meanwhile (a running session replaces its own) is left out. Only a tree whose files are replaced,
// never written in place, may be linked. Symbolic links and other special files are not followed nor copied.
func linkTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0o700)
		case !d.Type().IsRegular():
			return nil
		}
		if os.Link(p, to) == nil {
			return nil
		}
		if err := copyFile(p, to); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

// copyFile copies the regular file src to a new file dst.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
