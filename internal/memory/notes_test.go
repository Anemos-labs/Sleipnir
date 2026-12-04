package memory

import (
	"path/filepath"
	"strings"
	"testing"
)

// The harness's notes of the project and of the session are read last, from wherever the state directory is, under a label that
// names their scope and no machine path; they import nothing, count as the user's (an untrusted project keeps them) and are left
// out without the notes.
func TestHarnessNotesFiles(t *testing.T) {
	w := newWorld(t)
	state := filepath.Join(w.base, "state")
	proj := filepath.Join(state, "projects", "proj-0123456789ab", "MEMORY.md")
	sess := filepath.Join(state, "sessions", "s1", "MEMORY.md")
	tree(w.t, w.root, map[string]string{"AGENTS.md": "rules"})
	tree(w.t, filepath.Dir(proj), map[string]string{"MEMORY.md": "- make dist releases\n@secret.md\n"})
	tree(w.t, filepath.Dir(proj), map[string]string{"secret.md": "never read"})
	tree(w.t, filepath.Dir(sess), map[string]string{"MEMORY.md": "- the race is in the token cache\n"})

	srcs, err := Load(Opts{Root: w.root, Home: w.home, ProjectNotes: proj, SessionNotes: sess})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(paths(srcs), "\n")
	want := "AGENTS.md|project\n" + ProjectNotesLabel + "|project notes\n" + SessionNotesLabel + "|session notes"
	if got != want {
		t.Fatalf("sources:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range srcs[1:] {
		if !s.FromUser() {
			t.Errorf("%s is not the user's: an untrusted project would drop it", s.Path)
		}
	}
	r := Render(srcs)
	if strings.Contains(r, "never read") || strings.Contains(r, state) {
		t.Errorf("an import or a machine path reached the prompt:\n%s", r)
	}
	if !strings.Contains(r, "### "+ProjectNotesLabel+"\n- make dist releases") || strings.Contains(r, ProjectNotesLabel+" (") {
		t.Errorf("the project notes are not shown under their label alone:\n%s", r)
	}

	srcs, _ = Load(Opts{Root: w.root, Home: w.home, ProjectNotes: proj, SessionNotes: sess, NoNotes: true})
	if len(srcs) != 1 {
		t.Errorf("without the notes: %v", paths(srcs))
	}
	srcs, _ = Load(Opts{Root: w.root, Home: w.home, ProjectNotes: filepath.Join(state, "missing", "MEMORY.md")})
	if len(srcs) != 1 {
		t.Errorf("a missing notes file: %v", paths(srcs))
	}
}
