package memtool

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// AdoptNotes moves the notes it can and removes nothing it could not move: a file whose notes the target cannot take stays
// whole, and a file with text of its own stays after its notes moved.
func TestAdoptNotesNeverRemovesWhatItCannotMove(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a", "MEMORY.md"), filepath.Join(dir, "b", "MEMORY.md")
	if n, _, err := AdoptNotes("", from, to); n != 0 || err != nil {
		t.Fatalf("no file: %d %v", n, err)
	}

	full := make([]string, MaxNotes)
	for i := range full {
		full[i] = fmt.Sprintf("note %d", i)
	}
	if err := WriteNotes(to, full); err != nil {
		t.Fatal(err)
	}
	if err := WriteNotes(from, []string{"one more"}); err != nil {
		t.Fatal(err)
	}
	if n, _, err := AdoptNotes("", from, to); err == nil || n != 0 {
		t.Errorf("a full target took the note: %d %v", n, err)
	}
	if notes, _ := ReadNotes(from); len(notes) != 1 {
		t.Errorf("the notes that could not move are gone: %v", notes)
	}

	if err := os.Remove(to); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(from, []byte(header+"\nKept by hand.\n- one more\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, _, err := AdoptNotes("", from, to); n != 1 || err != nil {
		t.Fatalf("move: %d %v", n, err)
	}
	if _, err := os.Stat(from); err != nil {
		t.Errorf("a file with text of its own was removed: %v", err)
	}
	if notes, _ := ReadNotes(to); len(notes) != 1 || notes[0] != "one more" {
		t.Errorf("target: %v", notes)
	}

	if err := os.WriteFile(from, []byte(header+"\n- one more\n"), 0o600); err != nil { // its notes only, moved already: the file goes
		t.Fatal(err)
	}
	if n, _, err := AdoptNotes("", from, to); n != 0 || err != nil {
		t.Fatalf("again: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Dir(from)); !os.IsNotExist(err) {
		t.Errorf("the moved file and its empty folder stay: %v", err)
	}
}
