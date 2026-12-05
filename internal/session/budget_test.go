package session_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// A session's budget is what --budget-usd says (an older configuration's team cap does not apply), and a budget that could not stop
// anything (NaN, negative) is refused instead of quietly meaning "none"; so is a compaction share outside 10 to 90 (--compact-at).
func TestBudgetFlagAndBadValues(t *testing.T) {
	repo := newRepo(t)
	client, model := startMock(t, func(*mock.Call) mock.Reply { return mock.Reply{Text: "ok"} })
	build := func(mutate func(*session.Options, *config.Config)) (*session.Session, error) {
		cfg := config.Defaults()
		o := opts(t, repo, client, model)
		o.Config = cfg
		mutate(&o, cfg)
		return session.New(context.Background(), o)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*session.Options, *config.Config)
		want   float64
	}{
		{"no flag", func(*session.Options, *config.Config) {}, 0},
		{"the flag", func(o *session.Options, _ *config.Config) { o.BudgetUSD = 2 }, 2},
	} {
		s, err := build(tc.mutate)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := s.Budget(); got != tc.want {
			t.Errorf("%s: the session's budget is %v, want %v", tc.name, got, tc.want)
		}
		s.Close()
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), -1} {
		if _, err := build(func(o *session.Options, _ *config.Config) { o.BudgetUSD = bad }); err == nil || !strings.Contains(err.Error(), "--budget-usd must be zero") {
			t.Errorf("budget %v: %v", bad, err)
		}
	}
	// A compaction share that is not one is refused in the same way, before anything starts.
	for _, bad := range []int{-1, 5, 95} {
		if _, err := build(func(o *session.Options, _ *config.Config) { o.CompactAtPercent = bad }); err == nil || !strings.Contains(err.Error(), "--compact-at must be from 10 to 90") {
			t.Errorf("compaction share %d: %v", bad, err)
		}
	}
}
