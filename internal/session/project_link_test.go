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
// shown at the start.
func TestProjectNotesThroughALinkAreTheProjects(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	repo := newRepo(t)
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	client, model := startMock(t, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, link, client, model)
	project := session.ProjectNotesPath(o.Home, repo)
	if got := session.ProjectNotesPath(o.Home, link); got != project {
		t.Fatalf("the project through a link keeps its notes at %s, not the project's %s", got, project)
	}
	if err := memtool.WriteNotes(project, []string{"Saved at the real path."}); err != nil {
		t.Fatal(err)
	}

	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if shared := s.Shared.Text(); strings.Count(shared, "Saved at the real path.") != 1 {
		t.Errorf("the project's notes are not shown once:\n%s", shared)
	}
}
