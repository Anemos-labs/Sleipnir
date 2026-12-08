package session_test

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/provider/mock"
	"github.com/anemos-labs/sleipnir/internal/session"
)

// A rerun goes through the same door as a new scan: the deep group loads before the run starts, so the agents that drive
// it hold the scan tool from their first request, not only after a rebuild would have picked the group up.
func TestRerunScanLoadsTheDeepGroupBeforeTheFirstRequest(t *testing.T) {
	repo := newRepo(t)
	var mu sync.Mutex
	var first []string
	client, model := startMock(t, func(c *mock.Call) mock.Reply {
		mu.Lock()
		if first == nil {
			first = c.Tools
		}
		mu.Unlock()
		return mock.Reply{Text: "done"}
	})
	o := opts(t, repo, client, model)
	cfg := config.Defaults()
	cfg.Plugins.Enabled = map[string]bool{"scan": true}
	o.Config = cfg
	s, err := session.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.StartScan(ctx, "survey", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RerunScan(ctx, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Run(ctx, "say ok"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := first
	mu.Unlock()
	if !slices.Contains(got, "scan") {
		t.Errorf("the first request after the rerun carries %d tools without scan: %v", len(got), got)
	}
}
