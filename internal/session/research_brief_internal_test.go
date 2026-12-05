package session

import (
	"path/filepath"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/research"
)

// A research-first goal names its brief where the agent can read it: relative to the session's directory when the brief is below it,
// else by its absolute path in the checkout.
func TestBriefSpecNamesAPathTheAgentsCanRead(t *testing.T) {
	root := filepath.FromSlash("/work/app")
	r := &research.Run{Slug: "booking-pages"}
	for _, c := range []struct {
		name string
		cwd  string
		want string
	}{
		{"checkout", root, ".sleipnir/research/booking-pages/BRIEF.md"},
		{"subdirectory", filepath.Join(root, "web"), "/work/app/.sleipnir/research/booking-pages/BRIEF.md"},
	} {
		s := &Session{opts: Options{Root: root, Cwd: c.cwd}}
		if got := s.briefSpec(r); got != filepath.ToSlash(c.want) {
			t.Errorf("%s: brief named %q, want %q", c.name, got, c.want)
		}
	}
}
