package memtool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/memory"
)

// The old file's notes move once into the project's notes, without repeats; the old file stays, marked, and a second move changes
// nothing. A skipped file is marked and its notes go nowhere.
func TestMigrateLegacyOnceAndIdempotently(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "repo", ".sleipnir", "MEMORY.local.md")
	project := filepath.Join(dir, "state", "projects", "repo-0123456789ab", "MEMORY.md")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte(header+"\n- make gen regenerates the client.\n- Tests need Docker.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteNotes(project, []string{"tests need docker."}); err != nil {
		t.Fatal(err)
	}
	m, err := MigrateLegacy("", legacy, project)
	if err != nil || m.Notes != 2 || m.Moved != 1 || m.Already != 1 || m.State != "" {
		t.Fatalf("first move: %+v %v", m, err)
	}
	notes, _ := ReadNotes(project)
	if len(notes) != 2 || notes[1] != "make gen regenerates the client." {
		t.Errorf("project notes: %v", notes)
	}
	raw, _ := os.ReadFile(legacy)
	if memory.LegacyState(raw) != memory.LegacyMoved || !strings.Contains(string(raw), "- Tests need Docker.") || !strings.Contains(string(raw), "repo-0123456789ab/MEMORY.md") {
		t.Errorf("the old file after the move:\n%s", raw)
	}
	if strings.Contains(string(raw), dir) {
		t.Errorf("the old file names a machine path:\n%s", raw)
	}
	m, err = MigrateLegacy("", legacy, project)
	if err != nil || m.Moved != 0 || m.State != memory.LegacyMoved {
		t.Errorf("second move: %+v %v", m, err)
	}
	if again, _ := ReadNotes(project); len(again) != 2 {
		t.Errorf("a second move changed the notes: %v", again)
	}
	if m, _ := SkipLegacy("", legacy); m.State != memory.LegacyMoved {
		t.Errorf("a moved file was skipped: %+v", m)
	}

	other := filepath.Join(dir, "repo2", ".sleipnir", "MEMORY.local.md")
	os.MkdirAll(filepath.Dir(other), 0o755)
	os.WriteFile(other, []byte("- A note.\n"), 0o600)
	if m, err := SkipLegacy("", other); err != nil || m.Notes != 1 {
		t.Fatalf("skip: %+v %v", m, err)
	}
	raw, _ = os.ReadFile(other)
	if memory.LegacyState(raw) != memory.LegacySkipped {
		t.Errorf("not marked skipped:\n%s", raw)
	}
	if m, _ := MigrateLegacy("", other, project); m.Moved != 0 || m.State != memory.LegacySkipped {
		t.Errorf("a skipped file was moved: %+v", m)
	}
	// A link is refused.
	linked := filepath.Join(dir, "repo3", ".sleipnir")
	os.MkdirAll(filepath.Dir(linked), 0o755)
	if err := os.Symlink(filepath.Dir(legacy), linked); err == nil {
		if _, err := MigrateLegacy("", filepath.Join(linked, "MEMORY.local.md"), project); err == nil {
			t.Error("a link was followed")
		}
	}
}

// memory.Load reads an unmarked old file of a trusted project and leaves a marked one out.
func TestMarkedLegacyIsNotLoaded(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, filepath.FromSlash(memory.ProjectNotes))
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("- Old note.\n"), 0o600)
	load := func() string {
		srcs, _ := memory.Load(memory.Opts{Root: root, Cwd: root, Home: t.TempDir()})
		return memory.Render(srcs)
	}
	if !strings.Contains(load(), "Old note.") {
		t.Fatal("an unmarked old file was not loaded")
	}
	if _, err := SkipLegacy("", p); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(load(), "Old note.") {
		t.Error("a marked old file was loaded")
	}
}
