package checkpoint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// command runs what a shell command of agent does, as the bash tool does.
func (e *testEnv) command(agent string, do func()) {
	done := e.s.WatchCommand(agent)
	do()
	done()
}

// A rewind removes the files the agents' commands made, with their folders, and leaves what others made at another time, and what is
// in a folder of dependencies. A file a tool wrote and a command changed afterwards is no one else's edit: it is rewound without force.
func TestRestoreRemovesWhatACommandMade(t *testing.T) {
	e := newEnv(t)
	e.write("keep.txt", "kept\n")
	e.write("code.go", "package a\n")
	id := e.s.Begin("turn 1")
	e.editAfter("main", "code.go", "package  b\n")
	e.write("mine.txt", "the person's, before the command\n")
	e.command("main", func() {
		e.write("gen/src/made.txt", "made\n")
		e.write("node_modules/dep/index.js", "a dependency\n")
		e.write("code.go", "package b // formatted\n")
	})
	e.write("gen/notes.txt", "the person's, after the command\n")
	rep := mustRestore(t, e.s, id, RestoreOpts{})
	if !rep.OK() || e.read("code.go") != "package a\n" {
		t.Fatalf("restore: %+v", rep)
	}
	if e.exists("gen/src") {
		t.Error("the command's file or its folder is still there")
	}
	for _, kept := range []string{"keep.txt", "mine.txt", "gen/notes.txt", "node_modules/dep/index.js"} {
		if !e.exists(kept) {
			t.Errorf("%s was removed", kept)
		}
	}
}

// With a capture first, a file the agents made is deleted though a person changed it since, and the undo brings their version back.
func TestRestoreWithUndoDeletesACreatedFileThatChangedSince(t *testing.T) {
	e := newEnv(t)
	id := e.s.Begin("turn 1")
	e.editAfter("main", "new.txt", "the agent's")
	e.write("new.txt", "the agent's, and the person's work")
	rep, undo, err := e.s.RestoreWithUndo(id)
	if err != nil || !rep.OK() || undo == "" || e.exists("new.txt") {
		t.Fatalf("restore: %v %+v", err, rep)
	}
	if _, err := e.s.RestoreUndo(undo); err != nil || e.read("new.txt") != "the agent's, and the person's work" {
		t.Fatalf("undo: %v", err)
	}
}

// A command in a project that holds the sessions' state, or one with a folder that could not be read, records no file of either.
func TestCommandRecordsNeitherStateNorAnUnreadableFolder(t *testing.T) {
	e := newEnv(t)
	s, err := New(filepath.Join(e.root, "state", "sessions", "x", "cp"), e.blobs, e.root)
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	id := e.s.Begin("turn 1")
	e.command("main", func() { e.write("state/sessions/x/events.jsonl", "{}\n") })
	if got := e.s.planned(id); got != 0 {
		t.Errorf("%d files of the session's own state were recorded", got)
	}
	e.write("locked/old.txt", "was there before")
	if err := os.Chmod(e.abs("locked"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(e.abs("locked"), 0o755) })
	if _, err := os.ReadDir(e.abs("locked")); err == nil {
		t.Skip("permissions do not hold here")
	}
	e.command("main", func() { _ = os.Chmod(e.abs("locked"), 0o755) })
	if got := e.s.planned(id); got != 0 {
		t.Errorf("%d files of a folder that became readable were recorded as new", got)
	}
}

// planned counts the files a rewind to id would look at.
func (s *Store) planned(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.planLocked(s.indexLocked(id)))
}

// A file a command moved, with its folder or alone, goes back where it was, and the undo moves it again.
func TestRewindPutsBackWhatACommandMoved(t *testing.T) {
	e := newEnv(t)
	e.write("notes/plan.txt", "the person's")
	e.writeMode("run.sh", "#!/bin/sh\n", 0o755)
	id := e.s.Begin("turn 1")
	e.command("main", func() {
		must(t, os.Rename(e.abs("notes"), e.abs("docs")))
		must(t, os.Rename(e.abs("run.sh"), e.abs("start.sh")))
		e.write("made.txt", "made")
	})
	rep, undo, err := e.s.RestoreWithUndo(id)
	if err != nil || !rep.OK() || e.read("notes/plan.txt") != "the person's" || e.exists("docs") || e.exists("start.sh") || e.exists("made.txt") {
		t.Fatalf("restore: %v %+v", err, rep)
	}
	if fi, err := os.Stat(e.abs("run.sh")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("run.sh came back as %v, %v", fi, err)
	}
	if _, err := e.s.RestoreUndo(undo); err != nil || e.read("docs/plan.txt") != "the person's" || e.exists("notes/plan.txt") {
		t.Fatalf("undo: %v", err)
	}
}

// A new file that may hold what was there before the command, and that nothing else holds, is left and named; the rest is rewound.
func TestRewindKeepsWhatMayHoldOlderContent(t *testing.T) {
	for name, do := range map[string]func(*testEnv){
		"moved and changed": func(e *testEnv) {
			must(e.t, os.Rename(e.abs("a.txt"), e.abs("new.txt")))
			must(e.t, os.Chmod(e.abs("new.txt"), 0o600))
		},
		"from outside the project": func(e *testEnv) { must(e.t, os.Rename(filepath.Join(e.base, "far.txt"), e.abs("new.txt"))) },
		"from a folder not looked into": func(e *testEnv) {
			must(e.t, os.Rename(e.abs("build/b.txt"), e.abs("new.txt")))
		},
		"packed":                      func(e *testEnv) { e.write("new.txt", "packed"); must(e.t, os.Remove(e.abs("a.txt"))) },
		"a copy before an overwrite":  func(e *testEnv) { e.write("new.txt", e.read("a.txt")); e.write("a.txt", "x") },
		"more than is saved of moves": func(e *testEnv) { maxMovedBytes = 1; must(e.t, os.Rename(e.abs("a.txt"), e.abs("new.txt"))) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func(n int64) { maxMovedBytes = n }(maxMovedBytes)
			e := newEnv(t)
			e.write("a.txt", "the person's")
			e.write("build/b.txt", "the person's")
			e.write("edited.txt", "before")
			e.write(filepath.Join(e.base, "far.txt"), "the person's")
			old := time.Now().Add(-time.Hour)
			for _, p := range []string{"a.txt", "build/b.txt", filepath.Join(e.base, "far.txt")} {
				must(t, os.Chtimes(e.abs(p), old, old))
			}
			id := e.s.Begin("turn 1")
			e.editAfter("main", "edited.txt", "after")
			e.command("main", func() { do(e) })
			held := e.read("new.txt")
			rep, _, err := e.s.RestoreWithUndo(id)
			if err != nil || !rep.OK() || e.read("edited.txt") != "before" {
				t.Fatalf("restore: %v %+v", err, rep)
			}
			if r := result(t, rep, "new.txt"); r.Outcome != OutcomeKept || r.Detail == "" || e.read("new.txt") != held {
				t.Errorf("new.txt: %+v", r)
			}
		})
	}
}

// A command that outlives its turn does not make the files of that turn look made in the next one.
func TestCommandAcrossTurnsRecordsWhereItStarted(t *testing.T) {
	e := newEnv(t)
	first := e.s.Begin("turn 1")
	done := e.s.WatchCommand("child")
	e.editAfter("main", "tool.txt", "of turn 1")
	e.write("command.txt", "of the command")
	second := e.s.Begin("turn 2")
	done()
	mustRestore(t, e.s, second, RestoreOpts{})
	if !e.exists("tool.txt") || !e.exists("command.txt") {
		t.Fatal("a rewind to turn 2 removed a file of turn 1")
	}
	mustRestore(t, e.s, first, RestoreOpts{})
	if e.exists("tool.txt") || e.exists("command.txt") {
		t.Error("a rewind to turn 1 left its files")
	}
}

// What cannot be saved first is neither overwritten nor removed, and the undo of the rest works.
func TestRewindLeavesWhatItCannotSave(t *testing.T) {
	e := newEnv(t)
	e.s.maxBytes = 100
	e.write("a.txt", "before")
	e.write("b.txt", "before")
	id := e.s.Begin("turn 1")
	for _, p := range []string{"a.txt", "b.txt", "data.csv"} {
		e.editAfter("main", p, "after")
	}
	big := strings.Repeat("x", 200)
	e.command("main", func() { e.write("a.txt", big); e.write("data.csv", big) })
	rep, undo, err := e.s.RestoreWithUndo(id)
	if err != nil || rep.Count(OutcomeKept) != 2 || e.read("a.txt") != big || e.read("data.csv") != big || e.read("b.txt") != "before" {
		t.Fatalf("restore: %v %+v", err, rep)
	}
	if _, err := e.s.RestoreUndo(undo); err != nil || e.read("b.txt") != "after" {
		t.Errorf("undo: %v", err)
	}
}

// The undo of a rewind brings back files outside the project too; after a restart it names those it cannot.
func TestUndoOfARewindOutsideTheProject(t *testing.T) {
	e := newEnv(t)
	out := filepath.Join(e.base, "out.txt")
	e.write(out, "before")
	rewind := func() string {
		id := e.s.Begin("turn")
		e.editAfter("main", out, "after")
		_, undo, err := e.s.RestoreWithUndo(id)
		if err != nil || e.read(out) != "before" {
			t.Fatalf("restore: %v, %q", err, e.read(out))
		}
		return undo
	}
	if _, err := e.s.RestoreUndo(rewind()); err != nil || e.read(out) != "after" {
		t.Fatalf("undo: %v, %q", err, e.read(out))
	}
	e.write(out, "before")
	undo := rewind()
	s, err := New(e.dir, e.blobs, e.root)
	must(t, err)
	if rep, err := s.RestoreUndo(undo); err != nil || rep.Count(OutcomeKept) != 1 || e.read(out) != "before" {
		t.Errorf("undo after a restart: %v %+v", err, rep)
	}
}

// must fails the test on an error.
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
