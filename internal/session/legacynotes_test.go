package session_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/memory"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools/memtool"
)

// An untrusted project's old notes file is pointed out and left alone until the person moves it; a trusted project's is moved
// at the start, once, the person is told, the old file stays marked, and the yes the ledger holds survives the marker.
func TestLegacyProjectNotesMigrate(t *testing.T) {
	r := newTrustRig(t)
	r.write(memory.ProjectNotes, "- the API lives in api/.\n- Run make gen after editing the schema.\n")
	legacy := filepath.Join(r.repo, filepath.FromSlash(memory.ProjectNotes))
	project := session.ProjectNotesPath(r.home, r.repo)

	st := r.start(false, nil) // not trusted
	if got := st.sink.all(); !strings.Contains(got, "/memory migrate") || !strings.Contains(got, "holds 2 project notes") {
		t.Errorf("an untrusted start does not point the old notes out: %q", got)
	}
	if notes, _ := memtool.ReadNotes(project); len(notes) != 0 {
		t.Fatalf("an untrusted start moved the notes: %v", notes)
	}
	msg, err := st.s.MigrateLegacyNotes(false) // the person's /memory migrate
	if err != nil || !strings.Contains(msg, "moved 2 project notes") {
		t.Fatalf("migrate: %q %v", msg, err)
	}
	if notes, _ := memtool.ReadNotes(project); len(notes) != 2 {
		t.Errorf("project notes after the move: %v", notes)
	}
	if msg, _ := st.s.MigrateLegacyNotes(false); !strings.Contains(msg, "moved already") {
		t.Errorf("a second move: %q", msg)
	}

	r2 := newTrustRig(t)
	r2.write(memory.ProjectNotes, "- the API lives in api/.\n")
	st2 := r2.trustedStart()
	if got := st2.sink.all(); !strings.Contains(got, "moved 1 project note ") {
		t.Errorf("a trusted start does not say it moved the notes: %q", got)
	}
	raw, _ := os.ReadFile(filepath.Join(r2.repo, filepath.FromSlash(memory.ProjectNotes)))
	if memory.LegacyState(raw) != memory.LegacyMoved {
		t.Errorf("the old file is not marked:\n%s", raw)
	}
	if shared := st2.s.Shared.Text(); !strings.Contains(shared, memory.ProjectNotesLabel) || strings.Count(shared, "the API lives in api/.") != 1 {
		t.Errorf("the moved note is not shown once, as the project's:\n%s", shared)
	}
	if !r2.trusted() {
		t.Error("the marker voided the person's yes")
	}
	_ = legacy
}
