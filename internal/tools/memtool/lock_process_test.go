package memtool

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// notesPerProcess is how many notes each process of TestNotesSavedByTwoProcessesAtOnceAreAllKept adds.
const notesPerProcess = 80

// TestNotesSavedByTwoProcessesAtOnceAreAllKept runs two processes (this test binary again) that add notes to one notes file at
// the same time, as two terminal chats or a chat and the web server do: every note of both is kept, none lost to the other's write.
func TestNotesSavedByTwoProcessesAtOnceAreAllKept(t *testing.T) {
	dir := t.TempDir()
	notes, state := filepath.Join(dir, "home", "MEMORY.md"), filepath.Join(dir, "state")
	var cmds []*exec.Cmd
	for _, who := range []string{"a", "b"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestNotesHelperProcess$", "-test.count=1")
		cmd.Env = append(os.Environ(), "MEMTOOL_HELPER_NOTES="+notes, "MEMTOOL_HELPER_STATE="+state, "MEMTOOL_HELPER_WHO="+who)
		var out strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if t.Failed() {
				t.Logf("process %s:\n%s", who, out.String())
			}
		})
		cmds = append(cmds, cmd)
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("helper: %v", err)
		}
	}
	got, err := ReadNotes(notes)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2*notesPerProcess {
		t.Fatalf("%d notes kept of the %d both processes saved: a write of one process replaced the other's", len(got), 2*notesPerProcess)
	}
	if _, err := os.Stat(filepath.Join(state, "locks")); err != nil {
		t.Errorf("the lock files are kept under the state directory: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(notes)); len(ents) != 1 {
		t.Errorf("nothing but the notes file is written beside it: %v", ents)
	}
}

// TestNotesHelperProcess is one process of TestNotesSavedByTwoProcessesAtOnceAreAllKept; it does nothing when run by itself.
func TestNotesHelperProcess(t *testing.T) {
	notes := os.Getenv("MEMTOOL_HELPER_NOTES")
	if notes == "" {
		t.Skip("a helper of TestNotesSavedByTwoProcessesAtOnceAreAllKept")
	}
	tool := NewFiles(Files{User: notes, State: os.Getenv("MEMTOOL_HELPER_STATE")})
	allow := &recording{allow: true}
	for i := 0; i < notesPerProcess; i++ {
		text := fmt.Sprintf("process %s saved note %s", os.Getenv("MEMTOOL_HELPER_WHO"), strconv.Itoa(i))
		for try := 0; ; try++ {
			r := run(t, tool, allow, map[string]any{"action": "add", "text": text})
			if !r.IsError {
				if strings.Contains(r.Text, "notice:") {
					t.Fatalf("the lock was not had: %s", r.Text)
				}
				break
			}
			if !strings.Contains(r.Text, "changed meanwhile") || try > 1000 {
				t.Fatalf("add: %s", r.Text)
			}
		}
	}
}
