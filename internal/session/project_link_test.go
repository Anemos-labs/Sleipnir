package session_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools/memtool"
)

// A project opened through a symbolic link has the notes of the project: they are kept under the key of its resolved path, and
// the notes an earlier version kept under the key of the linked path as typed are moved there at the start and shown.
func TestProjectNotesThroughALinkAreTheProjects(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	repo := newRepo(t)
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	client, model := startMock(t, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, link, client, model)
	sink := &noticeSink{}
	o.Sink = sink
	project := session.ProjectNotesPath(o.Home, repo)
	if got := session.ProjectNotesPath(o.Home, link); got != project {
		t.Fatalf("the project through a link keeps its notes at %s, not the project's %s", got, project)
	}
	earlier := session.EarlierProjectNotesPath(o.Home, link)
	if earlier == "" || earlier == project || session.EarlierProjectNotesPath(o.Home, project) != "" {
		t.Fatalf("earlier notes path %q for the link", earlier)
	}
	if err := memtool.WriteNotes(project, []string{"Saved at the real path."}); err != nil {
		t.Fatal(err)
	}
	if err := memtool.WriteNotes(earlier, []string{"Saved through the link.", "saved at the real path."}); err != nil {
		t.Fatal(err)
	}

	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if shared := s.Shared.Text(); !strings.Contains(shared, "Saved through the link.") || strings.Count(strings.ToLower(shared), "saved at the real path.") != 1 {
		t.Errorf("the project's notes are not shown once each:\n%s", shared)
	}
	if notes, _ := memtool.ReadNotes(project); len(notes) != 2 {
		t.Errorf("the project's notes after the move: %q", notes)
	}
	if _, err := os.Stat(earlier); !os.IsNotExist(err) {
		t.Errorf("the moved file is still there: %v", err)
	}
	if !strings.Contains(sink.all(), "1 project note saved when the project was opened through a link") {
		t.Errorf("the start does not say what moved: %q", sink.all())
	}
}
