package checkpoint

import "testing"

// The person edits a file between two of an agent's turns that both wrote it. A rewind to before the first turn would undo the
// person's edit as well: it is a conflict, and the file keeps the person's line.
func TestARewindDoesNotUndoAnEditMadeBetweenTwoRecordedWrites(t *testing.T) {
	e := newEnv(t)
	e.write("f.txt", "original\n")
	cp1 := e.s.Begin("turn 1")
	if err := e.s.Before("root", e.abs("f.txt")); err != nil {
		t.Fatal(err)
	}
	e.write("f.txt", "agent turn 1\n")
	e.s.After("root", e.abs("f.txt"))
	e.write("f.txt", "agent turn 1\nPERSON EDIT\n")
	e.s.Begin("turn 2")
	if err := e.s.Before("root", e.abs("f.txt")); err != nil {
		t.Fatal(err)
	}
	e.write("f.txt", "agent turn 1\nPERSON EDIT\nagent turn 2\n")
	e.s.After("root", e.abs("f.txt"))

	rep, err := e.s.Restore(cp1, RestoreOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.read("f.txt"); got != "agent turn 1\nPERSON EDIT\nagent turn 2\n" {
		t.Fatalf("the rewind overwrote the person's edit: %q (%s)", got, rep.Summary())
	}
	found := false
	for _, f := range rep.Files {
		found = found || f.Outcome == OutcomeConflict
	}
	if !found {
		t.Errorf("no conflict reported: %+v", rep.Files)
	}
}
