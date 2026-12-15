package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/delivery"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/perm"
)

func TestDeliveryResumeAfterMergeSkipsImplementation(t *testing.T) {
	s := switchSession(t)
	saved := `{"autoMerge":true,"objective":"ship","repo":"owner/repo","pr":"7","phase":"paused","releaseCommit":"merged-sha"}`
	if err := os.WriteFile(filepath.Join(s.Dir, "delivery.json"), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	engine, err := perm.NewEngine(perm.Config{Root: s.opts.Cwd, Git: perm.GitHub})
	if err != nil {
		t.Fatal(err)
	}
	s.Perm = engine
	stop := errors.New("PR recheck")
	s.deliveryCommand = func(string) delivery.Exec {
		return func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "gh" || len(args) < 2 || args[0] != "pr" || args[1] != "view" {
				t.Fatalf("unexpected command: %s %v", name, args)
			}
			return nil, stop
		}
	}
	if got := s.DeliveryCommand("resume"); !strings.Contains(got, "delivery restored") {
		t.Fatal(got)
	}
	result, err := s.Run(context.Background(), "continue")
	if !errors.Is(err, stop) || result != nil {
		t.Fatalf("want PR recheck before any model turn, got result=%v err=%v", result != nil, err)
	}
}

func TestDeliveryReviewIsNotAPersonMessage(t *testing.T) {
	s := switchSession(t)
	ctx := context.Background()
	const request = "keep the preferred language available when the next visit begins"
	const url = "https://github.com/example/project/pull/123"
	if _, err := s.runTurn(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := s.runPlanTurn(ctx, "Inspect PR "+url+" at the current head"); err != nil {
		t.Fatal(err)
	}
	if why := s.publishCheck(perm.Publish{Program: "gh", Args: []string{"pr", "merge", url, "--auto"}}); why != "" {
		t.Fatalf("generated review URL counted as human input: %s", why)
	}
	if why := s.publishCheck(perm.Publish{Program: "gh", Args: []string{"pr", "comment", url, "--body", request}}); why == "" {
		t.Fatal("original request lost its protection")
	}
}

// The opening bound counts discovery failures inside one run. A workflow that paused on the bound and is explicitly
// resumed earns a fresh budget: the resumed run asks for the pull request again instead of pausing on its first
// discovery with the saved count.
func TestDeliveryResumeGivesAFreshOpeningBudget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "delivery.json")
	exhausted := `{"autoFix":true,"autoMerge":true,"objective":"ship","repo":"owner/repo","phase":"opening","openAttempts":4}`
	if err := os.WriteFile(path, []byte(exhausted), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Session{Dir: dir}
	if got := s.DeliveryCommand("resume"); !strings.Contains(got, "delivery restored") {
		t.Fatalf("resume refused: %q", got)
	}
	if s.delivery == nil {
		t.Fatal("the workflow was not restored")
	}
	if s.delivery.State.OpenAttempts != 0 {
		t.Fatalf("the resumed workflow kept the saved count: %+v", s.delivery.State)
	}
	// The reset is checkpointed: a restart reads the fresh count, not the exhausted one.
	back, err := delivery.Load(path, nil)
	if err != nil || back.State.OpenAttempts != 0 {
		t.Fatalf("the checkpoint kept the exhausted count: %+v %v", back, err)
	}
	// The fresh budget is real: discovery that still finds nothing asks for the pull request instead of pausing.
	s.delivery.Exec = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "git" && len(args) > 0 && args[0] == "symbolic-ref" {
			return []byte("codex/fresh\n"), nil
		}
		if name == "gh" && len(args) > 1 && args[0] == "pr" && args[1] == "list" {
			return nil, nil
		}
		return nil, nil
	}
	d, err := s.delivery.Step(context.Background())
	if err != nil || d.Phase != "opening" || d.Prompt == "" {
		t.Fatalf("the resumed run did not get a fresh opening round: %+v %v", d, err)
	}
}

// A message sent while an objective's delivery is paused and unfinished runs without delivery and says so; the saved objective
// is never replaced by the new message. /delivery off lets it go, and the next authorized message starts its own objective.
func TestAPausedDeliveryIsNotReplacedByTheNextMessage(t *testing.T) {
	for _, phase := range []string{"paused", "checking"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "delivery.json")
			saved := `{"autoFix":true,"objective":"ship the parser","repo":"owner/repo","pr":"https://github.com/owner/repo/pull/7","phase":"` + phase + `"}`
			if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
				t.Fatal(err)
			}
			log, err := events.Open(dir, "paused-delivery")
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs()}
			c, objective, err := s.claimDelivery(context.Background(), "write the docs", delivery.Options{AutoFix: true}, false)
			if err != nil || c != nil || objective != "write the docs" {
				t.Fatalf("the message did not run without delivery: %v %q %v", c, objective, err)
			}
			back, err := delivery.Load(path, nil)
			if err != nil || back.State.Objective != "ship the parser" || back.State.PR == "" || back.State.Phase != "paused" {
				t.Fatalf("the saved objective was not kept paused: %+v %v", back.State, err)
			}
			if err := log.Flush(); err != nil {
				t.Fatal(err)
			}
			var said strings.Builder
			_ = events.Scan(filepath.Join(dir, "events.jsonl"), func(e events.Event) error {
				if e.Type == "notice" {
					said.Write(e.Data)
				}
				return nil
			})
			if !strings.Contains(said.String(), "/delivery resume") {
				t.Fatalf("no notice said how to resume: %s", said.String())
			}

			if got := s.DeliveryCommand("off"); !strings.Contains(got, "off") {
				t.Fatalf("/delivery off: %q", got)
			}
			c, objective, err = s.claimDelivery(context.Background(), "write the docs", delivery.Options{AutoFix: true}, false)
			if err != nil || c == nil || objective != "write the docs" || c.State.Objective != "write the docs" {
				t.Fatalf("after /delivery off the next objective did not start: %v %q %v", c, objective, err)
			}
		})
	}
}

// A delivery state chosen after the pause (/delivery fix, a switch flipped) starts the next objective over the paused one; the
// state left as it was does not, and setting it again to what it already is changes nothing.
func TestADeliveryChosenAfterThePauseStartsAFreshObjective(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "delivery.json")
	saved := `{"autoMerge":true,"objective":"ship the parser","repo":"owner/repo","phase":"paused"}`
	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := events.Open(dir, "fresh-delivery")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs(), deliveryIntent: delivery.Options{AutoMerge: true}}
	s.SetDelivery(false, true) // the standing state, set again as it is
	if s.deliveryChanged {
		t.Fatal("setting the standing state to what it is counted as a change")
	}
	s.SetDelivery(true, false)
	if !s.deliveryChanged {
		t.Fatal("a new delivery state was not recorded as a change")
	}
	c, objective, err := s.claimDelivery(context.Background(), "write the docs", delivery.Options{AutoFix: true}, true)
	if err != nil || c == nil || objective != "write the docs" || c.State.Objective != "write the docs" {
		t.Fatalf("a state chosen after the pause did not start the new objective: %v %q %v", c, objective, err)
	}
}

// A message whose delivery was chosen after the pause, but whose claim failed (the paused objective's merge request could not be
// revoked), keeps that change: the retry with the same switches starts the new objective instead of keeping the paused one.
func TestAFailedClaimKeepsTheChangeMadeAfterThePause(t *testing.T) {
	dir := t.TempDir()
	saved := `{"autoMerge":true,"objective":"ship the parser","repo":"owner/repo","pr":"7","phase":"paused","mergeEnabled":true}`
	if err := os.WriteFile(filepath.Join(dir, "delivery.json"), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := events.Open(dir, "failed-claim")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	revoke := false
	s := &Session{Dir: dir, Log: log, Blobs: events.NewMemBlobs(), deliveryIntent: delivery.Options{AutoMerge: true}}
	s.deliveryCommand = func(string) delivery.Exec {
		return func(_ context.Context, name string, args ...string) ([]byte, error) {
			if !revoke {
				return nil, errors.New("gh: network unreachable")
			}
			if name == "gh" && len(args) > 1 && args[1] == "view" {
				return []byte("PR_1"), nil
			}
			if name == "gh" && len(args) > 1 && args[1] == "graphql" {
				return []byte(`{"id":"PR_1","state":"OPEN","isInMergeQueue":false,"autoMergeRequest":null}`), nil
			}
			return nil, nil
		}
	}
	s.SetDelivery(true, false)
	if _, err := s.Run(context.Background(), "write the docs"); err == nil {
		t.Fatal("the run went on although the merge request could not be revoked")
	}
	if !s.deliveryChanged {
		t.Fatal("the failed claim spent the change made after the pause")
	}
	revoke = true
	c, objective, err := s.claimDelivery(context.Background(), "write the docs", delivery.Options{AutoFix: true}, s.deliveryChanged)
	if err != nil || c == nil || objective != "write the docs" || c.State.Objective != "write the docs" {
		t.Fatalf("the retry kept the paused objective: %v %q %v", c, objective, err)
	}
}
