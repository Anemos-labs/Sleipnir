package session_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/perm"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// What starts a session again keeps the git mode it runs in and the budget it has now; a Sleipnir that a session's command starts
// publishes no more than that session.
func TestStartFlagsKeepGitModeAndBudget(t *testing.T) {
	client, model := startMock(t, func(*mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, newRepo(t), client, model)
	o.Git, o.BudgetUSD = perm.GitHub, 1
	t.Setenv(session.GitModeVar, perm.GitFork)
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetBudget(5); err != nil {
		t.Fatal(err)
	}
	f := s.StartFlags()
	for _, want := range [][2]string{{"--git", perm.GitFork}, {"--budget-usd", "5"}} {
		if i := slices.Index(f, want[0]); i < 0 || f[i+1] != want[1] {
			t.Errorf("%v: the flags are %q", want, f)
		}
	}
}

// A fork runs in the git mode its source has now, not the one at the point it was made from, when no flag names one.
func TestForkTakesTheGitModeOfNow(t *testing.T) {
	client, model := startMock(t, func(*mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, newRepo(t), client, model)
	if err := os.MkdirAll(filepath.Join(o.Home, ".sleipnir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(o.Home, ".sleipnir", "config.json"), []byte(`{"permissions":{"git":"github"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	turn := func() *session.Session {
		t.Helper()
		s, err := session.New(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Run(context.Background(), "hello"); err != nil {
			t.Fatal(err)
		}
		s.Close()
		return s
	}
	first := turn() // in the github mode
	b, err := os.ReadFile(filepath.Join(first.Dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	point := uint64(strings.Count(string(b), "\n")) // the last event of the first run
	o.Resume, o.Git = first.Dir, perm.GitLocal
	turn()
	_, dir, _, err := session.ForkLog(o.Home, first.Dir, point)
	if err != nil {
		t.Fatal(err)
	}
	o.Resume, o.Git = dir, ""
	f, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := f.Perm.GitMode(); got != perm.GitLocal {
		t.Errorf("the fork runs in the git mode %s", got)
	}
}

// A session resumed without a git mode named keeps the one it ran in, though the configuration names none; a git mode the
// configuration names bounds it.
func TestResumeKeepsTheGitModeItRanIn(t *testing.T) {
	client, model := startMock(t, func(*mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	o := opts(t, newRepo(t), client, model)
	o.Git = perm.GitFork
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	resume := func() string {
		t.Helper()
		r := o
		r.Resume, r.Git = s.Dir, ""
		rs, err := session.New(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		defer rs.Close()
		return rs.Perm.GitMode()
	}
	if got := resume(); got != perm.GitFork {
		t.Errorf("resumed with no git mode named, the session runs in %s", got)
	}
	if err := os.MkdirAll(filepath.Join(o.Home, ".sleipnir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(o.Home, ".sleipnir", "config.json"), []byte(`{"permissions":{"git":"local"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resume(); got != perm.GitLocal {
		t.Errorf("with permissions.git local, the resumed session runs in %s", got)
	}
}
