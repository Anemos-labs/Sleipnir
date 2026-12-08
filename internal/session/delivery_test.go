package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/delivery"
)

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
