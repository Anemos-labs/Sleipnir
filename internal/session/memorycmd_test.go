package session_test

import (
	"context"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/memory"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
	"github.com/anemos-labs/sleipnir/internal/tools/memtool"
)

// /memory lists, adds, removes and searches the notes of each scope in the files the memory tool keeps, and searches the code.
func TestMemoryCommand(t *testing.T) {
	t.Setenv("SLEIPNIR_HOME", "")
	repo := newRepo(t)
	client, model := startMock(t, func(c *mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, repo, client, model)
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	do := func(args string) string { return s.MemoryCommand(ctx, args) }

	if got := do(""); !strings.Contains(got, "user notes, every project") || !strings.Contains(got, "project notes, this project") || !strings.Contains(got, "session notes, this session") {
		t.Errorf("list:\n%s", got)
	}
	for _, c := range []struct{ args, want string }{
		{"add Prefers tabs.", "saved to the user notes"},
		{"add project make gen regenerates the client.", "saved to the project notes"},
		{"add project make lint runs vet.", "saved to the project notes"},
		{"add session Decided: keep the v1 endpoints.", "saved to the session notes"},
		{"add project make gen regenerates the client.", "already saved"},
		{"add code x", "for search only"},
		{"remove project make", "2 project notes contain"},
		{"remove project 2", "removed from the project notes: make lint runs vet."},
		{"remove session v1 endpoints", "removed from the session notes"},
		{"remove user 7", "no note 7"},
		{"bogus", "usage: /memory"},
	} {
		if got := do(c.args); !strings.Contains(got, c.want) {
			t.Errorf("/memory %s = %q, want %q", c.args, got, c.want)
		}
	}
	files := s.MemoryFiles()
	if notes, _ := memtool.ReadNotes(files.Project); len(notes) != 1 || notes[0] != "make gen regenerates the client." {
		t.Errorf("project notes: %v", notes)
	}
	if got := do("project"); !strings.Contains(got, "1. make gen regenerates the client.") || strings.Contains(got, "user notes") {
		t.Errorf("list project:\n%s", got)
	}
	if got := do("search regenerate client"); !strings.Contains(got, "[note, project] make gen regenerates the client.") {
		t.Errorf("search:\n%s", got)
	}
	if got := do("search code starts the demo server"); !strings.Contains(got, "server/server.go:") {
		t.Errorf("search code:\n%s", got)
	}
	if got := do("migrate"); !strings.Contains(got, memory.ProjectNotes+" holds no notes") {
		t.Errorf("migrate without an old file: %q", got)
	}
}
